// property_test.go: M2 deep-dive L — 属性测试 harness (task 26).
//
// 目标：用 testing/quick 跑 4 个 invariant，每个 invariant 跑 100 个随机用例，
// 把整个 M2 裁决链路钉在「数学意义上不漂移」的水平上，避免任何单测遗漏
// 的边界情况导致 silent regression。
//
// 4 个 invariant：
//
//	(1) DecisionReproducibility  — 同一份输入（Drug + Context + SourcesResult）
//	    多次 Evaluate → JSON 序列化字节完全一致（同 hash）；含 CodeMap 解析
//	    顺序、map 迭代顺序、缺失源排序等所有非确定性来源都被钉死。
//
//	(2) MissingSourceMonotonic  — 同一份输入，在缺失源从 k 个增长到 k+1 个时，
//	    risk rank 严格不下降（none → yellow → red 单调）。这是 fallback.go
//	    升级策略 + escalation.go 4 档升级规则 的"不变量"形式断言。
//
//	(3) PriorityTupleInvariance — 优先级四元组「医保 > 院内药事 > 抗菌药 > 限制用药」
//	    在任何输入下都不会被违反：
//	      a) 院内药事只能收紧 报销 class，不能放宽（research.md "院内收紧原则"）。
//	      b) 抗菌药 / 限制用药源不能改变 报销 class，只能添加 限xx 后缀。
//
//	(4) ReasonZhLengthBudget    — reason_zh 长度恒 ≤ 40 字（paths.go 模板
//	    + truncateForLength 已经实现；本测试断言 DecideForPath / Evaluate 在
//	    任何随机 Context 下都不超长）。
//
// 100 次 / 项 是 spec.md §M2 deep-dive L 明确规定的次数；如需更大样本，把
// propertyIterations 改大即可。所有生成函数均用 rand.New(rand.NewSource(seed))
// 而非全局 rand，保证 quick.Check 在不同 seed 下可重现（testing/quick 本身
// 也喂种子）。
//
// 反拟真纪律：所有 drug_code / indication / dept 占位均使用 <EXAMPLE_*>。
// 详见 docs/data_contract.md（task 38）。
package align

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"multi-source-dispenser-explain/internal/model"
)

// propertyIterations is the per-invariant run count.  The task contract
// requires 100; kept as a constant so increasing it for stress runs is a
// one-line edit.
const propertyIterations = 100

// reasonZhMaxRunes is the documented 40-rune budget (matches paths.go
// truncateForLength's cap and reasonMaxLen in paths_test.go).
const reasonZhMaxRunes = 40

// ---------------------------------------------------------------------------
// Random input generators (deterministic per seed)
// ---------------------------------------------------------------------------

// randRuneInSet returns one rune from the given set.  Used by the
// generator helpers to build <EXAMPLE_*> placeholders.
func randRuneInSet(rng *rand.Rand, set string) rune {
	rs := []rune(set)
	return rs[rng.Intn(len(rs))]
}

func randPlaceholder(rng *rand.Rand, prefix string) string {
	// 8-char hex tail so two random placeholders never collide.
	tail := make([]byte, 4)
	for i := range tail {
		tail[i] = byte(randRuneInSet(rng, "0123456789abcdef"))
	}
	return prefix + "_" + string(tail) + ">"
}

// randDrugCode produces a deterministic <EXAMPLE_DRUG_*> string.
func randDrugCode(rng *rand.Rand) model.DrugCode {
	return model.DrugCode(randPlaceholder(rng, "<EXAMPLE_DRUG"))
}

func randInternalCode(rng *rand.Rand) model.DrugCode {
	return model.DrugCode(randPlaceholder(rng, "<EXAMPLE_INTERNAL"))
}

func randNationalCode(rng *rand.Rand) model.DrugCode {
	return model.DrugCode(randPlaceholder(rng, "<EXAMPLE_NATIONAL"))
}

func randDept(rng *rand.Rand) string {
	pool := []string{
		"<EXAMPLE_SPECIALTY_INNER>",
		"<EXAMPLE_SPECIALTY_OUTER>",
		"<EXAMPLE_SPECIALTY_OUT_001>",
		"<EXAMPLE_SPECIALTY_OUT_002>",
	}
	return pool[rng.Intn(len(pool))]
}

func randIndication(rng *rand.Rand) []string {
	pool := []string{
		"<EXAMPLE_INDICATION_HYP>",
		"<EXAMPLE_INDICATION_DM>",
		"<EXAMPLE_INDICATION_COPD>",
		"<EXAMPLE_INDICATION_RA>",
	}
	n := 1 + rng.Intn(2)
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, pool[rng.Intn(len(pool))])
	}
	return out
}

func randPatientLevel(rng *rand.Rand) model.PatientLevel {
	levels := []model.PatientLevel{
		model.PatientSanJi,
		model.PatientErJi,
		model.PatientYiJi,
	}
	return levels[rng.Intn(len(levels))]
}

func randReimburseClass(rng *rand.Rand) model.ReimburseClass {
	classes := []model.ReimburseClass{
		model.ClassJia,
		model.ClassYi,
		model.ClassZiFei,
	}
	return classes[rng.Intn(len(classes))]
}

func randAntibioticClass(rng *rand.Rand) *model.AntibioticClass {
	pool := []model.AntibioticClass{
		model.AntibioticNonRestricted,
		model.AntibioticRestricted,
		model.AntibioticSpecialUse,
		model.AntibioticNotApplicable,
	}
	ac := pool[rng.Intn(len(pool))]
	return &ac
}

func randHospitalLevel(rng *rand.Rand) *model.HospitalLevelLimit {
	pool := []model.HospitalLevelLimit{
		model.LevelSanJi,
		model.LevelErJi及以上,
		model.LevelErJi,
		model.LevelBuXian,
	}
	hl := pool[rng.Intn(len(pool))]
	return &hl
}

// randVersion returns a deterministic version string ("v2024.X").
func randVersion(rng *rand.Rand) model.RuleVersion {
	return model.RuleVersion(fmt.Sprintf("v2024.%d", 1+rng.Intn(6)))
}

// randRule synthesizes one source's rule.  An empty drugCode flags the
// rule as "missing for this drug" (the documented loader behaviour).
func randRule(rng *rand.Rand, source model.RuleSource, missing bool) model.Rule {
	if missing {
		return model.Rule{Source: source}
	}
	hl := randHospitalLevel(rng)
	r := model.Rule{
		Source:            source,
		DrugCode:          randDrugCode(rng),
		DrugName:          model.DrugName(randPlaceholder(rng, "<EXAMPLE_DRUGNAME")),
		ReimburseClass:    randReimburseClass(rng),
		HospitalLevel:     hl,
		IndicationLimit:   randIndication(rng),
		SpecialtyLimit:    []string{randDept(rng)},
		Version:           randVersion(rng),
	}
	if source == model.SourceAntibiotic {
		r.AntibioticClass = randAntibioticClass(rng)
	}
	return r
}

// randSourcesResult builds a 4-source SourcesResult where the patient drug
// appears in every source.  missingCount controls how many of the four
// are stubbed-out (DrugCode empty).
func randSourcesResult(rng *rand.Rand, drug model.DrugCode, missingCount int) model.SourcesResult {
	return randSourcesResultWithLimits(rng, drug, missingCount, true)
}

// randSourcesResultWithLimits is the explicit limit-aware variant.
// When randomiseLimits=false, every present rule's HospitalLevel /
// IndicationLimit / SpecialtyLimit is configured so a 三级 patient
// context (no missing-indication / no missing-specialty) passes every
// limit check, AND all four sources' ReimburseClass is pinned to 甲类
// so the cascade does not trip detectReimburseClassConflict.  This
// pins the limit-failure axis AND the 报销-class axis at zero so
// property tests can isolate the missing-source escalation axis
// (invariant 2) without conflict noise.
//
// When randomiseLimits=true, behaviour matches randSourcesResult —
// fields are randomised, so limit failures and class conflicts are
// possible.
func randSourcesResultWithLimits(rng *rand.Rand, drug model.DrugCode, missingCount int, randomiseLimits bool) model.SourcesResult {
	all := model.AllRuleSources()
	missing := make(map[model.RuleSource]bool)
	for i := 0; i < missingCount && i < len(all); i++ {
		missing[all[i]] = true
	}
	sources := model.SourcesResult{
		National:          map[model.DrugCode]model.Rule{},
		Provincial:        map[model.DrugCode]model.Rule{},
		HospitalFormulary: map[model.DrugCode]model.Rule{},
		Antibiotic:        map[model.DrugCode]model.Rule{},
	}
	missingNames := make([]model.RuleSource, 0, len(missing))
	for s := range missing {
		missingNames = append(missingNames, s)
	}
	sort.Slice(missingNames, func(i, j int) bool { return string(missingNames[i]) < string(missingNames[j]) })
	sources.Missing = missingNames

	for _, src := range all {
		if missing[src] {
			continue
		}
		r := randRule(rng, src, false)
		r.DrugCode = drug
		if !randomiseLimits {
			// Pin everything to a known-clean baseline so the cascade
			// never trips a 限xx limit or a 报销类别 conflict:
			//   - HospitalLevel = 三级 (passes for 三级 patient)
			//   - IndicationLimit / SpecialtyLimit = nil (no restriction)
			//   - ReimburseClass = 甲类 (every source agrees → no
			//     detectReimburseClassConflict, no 收紧 → cascade path
			//     stays "甲类")
			r.HospitalLevel = func() *model.HospitalLevelLimit { l := model.LevelSanJi; return &l }()
			r.IndicationLimit = nil
			r.SpecialtyLimit = nil
			r.ReimburseClass = model.ClassJia
		}
		switch src {
		case model.SourceNational:
			sources.National[drug] = r
		case model.SourceProvincial:
			sources.Provincial[drug] = r
		case model.SourceHospitalFormulary:
			sources.HospitalFormulary[drug] = r
		case model.SourceAntibiotic:
			sources.Antibiotic[drug] = r
		}
	}
	return sources
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// decisionHash returns a stable SHA-256 hex digest of the JSON-encoded
// Decision.  The Decision struct's json.Marshal order is fixed by the
// struct field order, so two equal Decisions hash to the same value
// regardless of map iteration order or pointer chasing in the engine.
func decisionHash(d model.Decision) (string, error) {
	// Round-trip through Marshal/Unmarshal to strip any pointer aliasing
	// (the engine sorts SourceFieldTrace / MissingSources internally, so
	// two equal runs should produce byte-identical JSON — but we hash
	// anyway so reordering in the future won't break the invariant).
	b, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// riskRank converts a RiskLevel into an integer ladder 0 < 1 < 2 so the
// monotonicity check is a simple >= comparison.
func riskRank(r model.RiskLevel) int {
	switch r {
	case model.RiskNone:
		return 0
	case model.RiskYellow:
		return 1
	case model.RiskRed:
		return 2
	}
	return -1
}

// classRank converts a ReimburseClass into a strictness ladder 0 < 1 < 2.
// Empty / unknown classes return -1 (caller can choose to skip).
func classRank(c model.ReimburseClass) int {
	switch c {
	case model.ClassJia:
		return 0
	case model.ClassYi:
		return 1
	case model.ClassZiFei:
		return 2
	}
	return -1
}

// patientLevelRank is the strictness ladder 三级 > 二级 > 一级.
func patientLevelRank(p model.PatientLevel) int {
	switch p {
	case model.PatientSanJi:
		return 2
	case model.PatientErJi:
		return 1
	case model.PatientYiJi:
		return 0
	}
	return -1
}

// ---------------------------------------------------------------------------
// Invariant 1 — Decision reproducibility
// ---------------------------------------------------------------------------

// TestProperty_DecisionReproducibility runs the M2 Evaluate function on
// the same input twice and asserts the resulting JSON serialisations
// hash identically.  This catches any future change that introduces a
// non-deterministic ordering, a time-derived field, or a map iteration
// without sort, before it ships.
//
// Run count: propertyIterations (100).
func TestProperty_DecisionReproducibility(t *testing.T) {
	f := func(seed int64) bool {
		rng := rand.New(rand.NewSource(seed))
		drug := randDrugCode(rng)
		sources := randSourcesResult(rng, drug, rng.Intn(4))
		ctx := model.Context{
			PatientLevel: randPatientLevel(rng),
			Indication:   randIndication(rng),
			Dept:         randDept(rng),
		}
		record := model.DispenseRecord{
			RecordID: "REC-" + randPlaceholder(rng, "<EXAMPLE_REC"),
			DrugCode: drug,
			Quantity: 1 + rng.Intn(5),
			Context:  ctx,
			// DispensedAt is informational; leave zero.
		}

		d1 := Evaluate(record, sources, nil)
		d2 := Evaluate(record, sources, nil)

		h1, err := decisionHash(d1)
		if err != nil {
			t.Errorf("hash1: %v", err)
			return false
		}
		h2, err := decisionHash(d2)
		if err != nil {
			t.Errorf("hash2: %v", err)
			return false
		}
		if h1 != h2 {
			t.Errorf("decision not reproducible: hash1=%s hash2=%s decision=%+v", h1, h2, d1)
			return false
		}
		return true
	}

	cfg := &quick.Config{
		MaxCount: propertyIterations,
		Rand:     rand.New(rand.NewSource(0xC0FFEE)),
	}
	if err := quick.Check(f, cfg); err != nil {
		t.Fatalf("DecisionReproducibility: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Invariant 2 — Missing-source monotonicity
// ---------------------------------------------------------------------------

// TestProperty_MissingSourceMonotonic verifies that adding a missing
// source (going from k missing → k+1 missing) never *decreases* the
// risk rank of the resulting Decision.
//
// Construction:
//   - Use randSourcesResultWithLimits(..., randomiseLimits=false) so
//     every limit check passes for a 三级 patient context — this
//     isolates the missing-source axis from the limit-failure axis
//     (which can independently drive risk up to red).
//   - The patient level is fixed to 三级 (highest) and indication /
//     dept are synthetic placeholders that satisfy empty rule limits.
//   - The missing sources are the first N in canonical order
//     (national, provincial, hospital_formulary, antibiotic); this
//     exercises the 0 → 1 → 2 → 3 → 4 ladder documented in
//     research.md and the 4-step escalation policy of escalation.go.
//
// The monotonicity holds because:
//   0 missing → baseRisk none  (cascade ran on all 4 sources, no limits failed)
//   1 missing → escalate +1 → yellow
//   2 missing → escalate +2 → red
//   3 missing → degrade to manual + escalate → red (rank 2)
//   4 missing → fallback      → red (rank 2)
// So the rank sequence is 0, 1, 2, 2, 2 — monotonically non-decreasing.
//
// Run count: propertyIterations (100).
func TestProperty_MissingSourceMonotonic(t *testing.T) {
	f := func(seed int64) bool {
		rng := rand.New(rand.NewSource(seed))
		drug := randDrugCode(rng)
		// Patient context pinned so every limit check passes when the
		// rules have empty IndicationLimit / SpecialtyLimit.  三级
		// satisfies any HospitalLevel cascade enum.
		ctx := model.Context{
			PatientLevel: model.PatientSanJi,
			Indication:   randIndication(rng),
			Dept:         randDept(rng),
		}
		record := model.DispenseRecord{
			RecordID: "REC-" + randPlaceholder(rng, "<EXAMPLE_REC"),
			DrugCode: drug,
			Quantity: 1,
			Context:  ctx,
		}

		var prevRank int
		var prevDecision model.Decision
		for k := 0; k <= 4; k++ {
			// Use the limits-pinned variant so the only axis varying
			// across iterations is the missing-source count.
			sources := randSourcesResultWithLimits(rng, drug, k, false)
			d := Evaluate(record, sources, nil)
			r := riskRank(d.RiskLevel)
			if k > 0 {
				if r < prevRank {
					t.Errorf(
						"risk decreased when missing sources grew: k=%d risk=%s rank=%d  vs k-1=%d risk=%s rank=%d  decision=%+v",
						k, d.RiskLevel, r,
						k-1, prevDecision.RiskLevel, prevRank,
						d,
					)
					return false
				}
			}
			prevRank = r
			prevDecision = d
		}
		return true
	}

	cfg := &quick.Config{
		MaxCount: propertyIterations,
		Rand:     rand.New(rand.NewSource(0xBADCAFE)),
	}
	if err := quick.Check(f, cfg); err != nil {
		t.Fatalf("MissingSourceMonotonic: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Invariant 3 — Priority-tuple invariance
// ---------------------------------------------------------------------------

// TestProperty_PriorityTupleInvariance_TightenOnly asserts the priority
// tuple's "tighten-only" direction.  We build four-source rule bundles
// where the 医保 class is set to one of {甲类, 乙类, 自费}, and the
// 院内药事 (hospital_formulary) class is set to one of {甲类, 乙类, 自费}.
// In every case, the resulting Decision's 报销 class (derived from
// Decision.Path) must be >= the strictness of the 医保 class — i.e.,
// hospital_formulary may tighten (e.g., 医保=甲 → 院内=乙 → final=乙),
// but may never loosen (医保=自费 → 院内=甲 is illegal and must not
// produce a final class of 甲/乙).
//
// We test the strictness via Decision.Path: paths starting with "甲类"
// have class rank 0, "乙类_*" have rank 1, "自费_*" / "冲突_*" / "缺源_*"
// have rank 2.  Pure-Conflict paths (口径冲突 / 多源冲突 / 待人工) are
// excluded from the comparison — they reflect a different failure
// mode, not a class decision.
func TestProperty_PriorityTupleInvariance_TightenOnly(t *testing.T) {
	type tuple struct {
		medClass   model.ReimburseClass
		hospClass  model.ReimburseClass
	}
	pairs := []tuple{
		{model.ClassJia, model.ClassJia},
		{model.ClassJia, model.ClassYi},
		{model.ClassJia, model.ClassZiFei},
		{model.ClassYi, model.ClassJia},
		{model.ClassYi, model.ClassYi},
		{model.ClassYi, model.ClassZiFei},
		{model.ClassZiFei, model.ClassJia}, // hospital trying to loosen — must NOT happen
		{model.ClassZiFei, model.ClassYi},
		{model.ClassZiFei, model.ClassZiFei},
	}

	for _, p := range pairs {
		p := p
		t.Run(fmt.Sprintf("med=%s_hosp=%s", p.medClass, p.hospClass), func(t *testing.T) {
			rng := rand.New(rand.NewSource(0xFEE15EED))
			drug := randDrugCode(rng)
			sources := model.SourcesResult{
				National:          map[model.DrugCode]model.Rule{},
				Provincial:        map[model.DrugCode]model.Rule{},
				HospitalFormulary: map[model.DrugCode]model.Rule{},
				Antibiotic:        map[model.DrugCode]model.Rule{},
			}
			now := time.Now()
			baseRule := func(src model.RuleSource, cls model.ReimburseClass) model.Rule {
				return model.Rule{
					Source:          src,
					DrugCode:        drug,
					DrugName:        model.DrugName(randPlaceholder(rng, "<EXAMPLE_DRUGNAME")),
					ReimburseClass:  cls,
					HospitalLevel:   randHospitalLevel(rng),
					IndicationLimit: randIndication(rng),
					SpecialtyLimit:  []string{randDept(rng)},
					Version:         randVersion(rng),
					LastUpdated:     &now,
				}
			}
			// National and provincial both use medClass (医保 tightens to the stricter one).
			nR := baseRule(model.SourceNational, p.medClass)
			pR := baseRule(model.SourceProvincial, p.medClass)
			hR := baseRule(model.SourceHospitalFormulary, p.hospClass)
			aR := baseRule(model.SourceAntibiotic, model.ClassYi)
			ac := model.AntibioticNonRestricted
			aR.AntibioticClass = &ac
			sources.National[drug] = nR
			sources.Provincial[drug] = pR
			sources.HospitalFormulary[drug] = hR
			sources.Antibiotic[drug] = aR

			// 100 random patient contexts.
			for i := 0; i < propertyIterations; i++ {
				ctx := model.Context{
					PatientLevel: randPatientLevel(rng),
					Indication:   randIndication(rng),
					Dept:         randDept(rng),
				}
				record := model.DispenseRecord{
					RecordID: "REC-" + randPlaceholder(rng, "<EXAMPLE_REC"),
					DrugCode: drug,
					Quantity: 1,
					Context:  ctx,
				}
				d := Evaluate(record, sources, nil)

				// Skip pure-conflict paths — they reflect different failure modes.
				if isConflictPath(d.Path) {
					continue
				}

				finalClass, ok := pathClass(d.Path)
				if !ok {
					// Unknown path (shouldn't happen) — fail loud.
					t.Errorf("unknown path %q (med=%s, hosp=%s, ctx=%+v)", d.Path, p.medClass, p.hospClass, ctx)
					continue
				}
				if classRank(finalClass) < classRank(p.medClass) {
					t.Errorf(
						"hospital loosened 报销 class: med=%s hosp=%s final=%s path=%s ctx=%+v",
						p.medClass, p.hospClass, finalClass, d.Path, ctx,
					)
				}
			}
		})
	}
}

// TestProperty_PriorityTupleInvariance_AntibioticDoesNotChangeClass
// asserts that antibiotic's appearance (regardless of class) cannot
// itself change the 报销 class — it only adds 限xx suffix per task 6.
//
// We compare two Evaluate runs that differ only in the antibiotic source:
// one with a rule, one with the source stubbed out.  The 报销 class
// component of Decision.Path (extracted by pathClass) must match; the
// only allowed differences are the trailing limit-failure suffix and
// the risk level (which is allowed to drop because fewer restrictions
// = lower risk).
//
// Both runs use randSourcesResultWithLimits(..., randomiseLimits=false)
// so every present rule has IndicationLimit / SpecialtyLimit = nil —
// the cascade therefore cannot trip a 限适应症 / 限专科 suffix, and the
// only path-suffix difference between "with antibiotic" and "without
// antibiotic" must be… none.  This pins the test on the exact axis
// the invariant cares about.
func TestProperty_PriorityTupleInvariance_AntibioticDoesNotChangeClass(t *testing.T) {
	f := func(seed int64) bool {
		rng := rand.New(rand.NewSource(seed))
		drug := randDrugCode(rng)
		// Patient pinned so HospitalLevel 三级 passes — same reasoning
		// as invariant 2.
		ctx := model.Context{
			PatientLevel: model.PatientSanJi,
			Indication:   randIndication(rng),
			Dept:         randDept(rng),
		}
		record := model.DispenseRecord{
			RecordID: "REC-" + randPlaceholder(rng, "<EXAMPLE_REC"),
			DrugCode: drug,
			Quantity: 1,
			Context:  ctx,
		}

		// Both runs start from the limits-pinned baseline so no limit
		// failures can occur; "withAb" then attaches a randomised
		// antibiotic_class (the documented "limit-tag" axis) so we
		// know the cascade has access to antibiotic-side signals.
		withAb := randSourcesResultWithLimits(rng, drug, 0, false)
		withoutAb := randSourcesResultWithLimits(rng, drug, 0, false)
		// Force the antibiotic rule in "withAb" to look realistic.
		ab := withAb.Antibiotic[drug]
		ab.AntibioticClass = randAntibioticClass(rng)
		withAb.Antibiotic[drug] = ab
		// In withoutAb, the antibiotic source is stubbed (missing).
		withoutAb.Antibiotic = map[model.DrugCode]model.Rule{}
		withoutAb.Missing = append(withoutAb.Missing, model.SourceAntibiotic)

		dWith := Evaluate(record, withAb, nil)
		dWithout := Evaluate(record, withoutAb, nil)

		// Compare only the 报销 class component of the path (drop suffix).
		clsWith, ok1 := pathClass(dWith.Path)
		clsWithout, ok2 := pathClass(dWithout.Path)
		if !ok1 || !ok2 {
			// Conflict paths are exempt (4-source vs 3-source is a
			// different setup, not the "antibiotic" axis we're testing).
			return true
		}
		if clsWith != clsWithout {
			t.Errorf(
				"antibiotic changed 报销 class: with=%s (path=%s) vs without=%s (path=%s)",
				clsWith, dWith.Path, clsWithout, dWithout.Path,
			)
			return false
		}
		return true
	}

	cfg := &quick.Config{
		MaxCount: propertyIterations,
		Rand:     rand.New(rand.NewSource(0xA1B2C3D4)),
	}
	if err := quick.Check(f, cfg); err != nil {
		t.Fatalf("AntibioticDoesNotChangeClass: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Invariant 4 — reason_zh length ≤ 40 runes
// ---------------------------------------------------------------------------

// TestProperty_ReasonZhLengthBudget asserts that for any 12-class
// DecisionPath and any random DecideContext, DecideForPath returns a
// ReasonZh whose rune count is ≤ reasonZhMaxRunes.  paths.go's
// truncateForLength is the safety net; the property test makes sure
// future template edits don't accidentally drop the call.
//
// Run count: 12 paths × propertyIterations contexts each.
func TestProperty_ReasonZhLengthBudget(t *testing.T) {
	allPaths := []model.DecisionPath{
		model.PathJia,
		model.PathYi,
		model.PathYiLimitErJi,
		model.PathYiLimitIndication,
		model.PathYiLimitSpecialty,
		model.PathZiFeiLimitLevel,
		model.PathZiFeiLimitIndication,
		model.PathZiFeiLimitSpecialty,
		model.PathConflictCaiKou,
		model.PathConflictDuoYuan,
		model.PathConflictManual,
		model.PathFallback,
	}

	rng := rand.New(rand.NewSource(0xCAFE0001))
	for _, p := range allPaths {
		p := p
		for i := 0; i < propertyIterations; i++ {
			ctx := DecideContext{
				StrictestSource: model.RuleSource(randPlaceholder(rng, "<EXAMPLE_SRC")),
				Ctx: model.Context{
					PatientLevel: randPatientLevel(rng),
					Indication:   randIndication(rng),
					Dept:         randDept(rng),
				},
			}
			d := DecideForPath(p, ctx)
			n := len([]rune(d.ReasonZh))
			if n > reasonZhMaxRunes {
				t.Errorf(
					"reason_zh too long for path=%s (iteration %d): got %d runes, want ≤ %d — %q",
					p, i, n, reasonZhMaxRunes, d.ReasonZh,
				)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Helpers for Invariant 3
// ---------------------------------------------------------------------------

// pathClass returns the leading 报销 class of a DecisionPath.
// Returns ("", false) for paths that don't encode a 报销 class (pure
// conflict / fallback).
func pathClass(p model.DecisionPath) (model.ReimburseClass, bool) {
	switch {
	case strings.HasPrefix(string(p), "甲类"):
		return model.ClassJia, true
	case strings.HasPrefix(string(p), "乙类"):
		return model.ClassYi, true
	case strings.HasPrefix(string(p), "自费"):
		return model.ClassZiFei, true
	}
	return "", false
}

// isConflictPath reports whether p is one of the conflict-only paths
// (no 报销 class component).  Used by the priority-tuple invariance
// test to skip rows where the cascade emitted a conflict verdict for
// reasons unrelated to the (med, hosp) class pair.
func isConflictPath(p model.DecisionPath) bool {
	switch p {
	case model.PathConflictCaiKou, model.PathConflictDuoYuan, model.PathConflictManual:
		return true
	}
	return false
}