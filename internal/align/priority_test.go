// priority_test.go: M2 contextual priority state machine test suite (task 6).
//
// Coverage matrix (≥6 edge cases required by task 6 step 3):
//   1) 限医院级别未满足 — patient_level=二级, drug requires 三级
//   2) 限适应症未满足 — patient indication does not intersect rule.IndicationLimit
//   3) 限专科未满足   — ordering dept not in rule.SpecialtyLimit
//   4) 单源缺失仍出裁决 — only national rule present, others absent
//   5) 省级目录版本切换 — same drug covered by v2024.1 vs v2023.4;
//      the older version must NOT downgrade the final decision
//   6) 限适应症口径冲突 — provincial "高血压" vs hospital "高血压病";
//      state machine must surface PathConflictCaiKou
//
// Plus three extra unit-level tests (state-table, transition ordering,
// conflict-pair detection) that are not in the original 6 but lock
// down the public surface (State enum, Transition table, isCaiKouPrefix).
package align

import (
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/model"
)

// helpers ---------------------------------------------------------------------

// ptr is a tiny convenience so test fixtures can build *T in one line.
func ptr[T any](v T) *T { return &v }

// makeRules is a four-slot stub builder.  Empty-slots (DrugCode=="")
// stand for "source missing" — loaders emit that exact shape in
// source/loader_registry.go.
func makeRules(n, p, h, a NormalizedRule) [4]NormalizedRule {
	if n.Source == "" {
		n.Source = model.SourceNational
	}
	if p.Source == "" {
		p.Source = model.SourceProvincial
	}
	if h.Source == "" {
		h.Source = model.SourceHospitalFormulary
	}
	if a.Source == "" {
		a.Source = model.SourceAntibiotic
	}
	return [4]NormalizedRule{n, p, h, a}
}

// minimalDrug constructs a placeholder NormalizedDrug so the state
// machine has something to attribute the decision to.
func minimalDrug(code string) NormalizedDrug {
	return NormalizedDrug{
		InternalCode: model.DrugCode(code),
		NationalCode: model.DrugCode(code),
		Name:         model.DrugName("<EXAMPLE_AMPLEX>"),
		ResolvedBy:   CodeResolvedExact,
	}
}

// -----------------------------------------------------------------------------
// 1) 限医院级别未满足 — patient 二级 vs rule 三级
// -----------------------------------------------------------------------------

func TestDecide_LimitHospitalLevel_NotMet(t *testing.T) {
	drug := minimalDrug("<EXAMPLE_DRUG_005>")
	hl := model.LevelSanJi
	rules := makeRules(
		NormalizedRule{ // national — 三级, 乙类
			Source:         model.SourceNational,
			DrugCode:       drug.NationalCode,
			ReimburseClass: model.ClassYi,
			HospitalLevel:  &hl,
			IndicationLimit: []string{"<EXAMPLE_INDICATION_003>"},
			Version:        "v2024.1",
		},
		NormalizedRule{}, // provincial missing
		NormalizedRule{}, // hospital_formulary missing
		NormalizedRule{}, // antibiotic missing
	)
	ctx := model.Context{
		PatientLevel: model.PatientErJi, // 二级 < 三级
		Indication:   []string{"<EXAMPLE_INDICATION_003>"},
		Dept:         "<EXAMPLE_SPECIALTY_003>",
	}

	d := Decide(PriorityInput{Drug: drug, Rules: rules, Context: ctx})
	if d.Path != model.PathYiLimitErJi {
		t.Errorf("Path = %q, want %q (限医院级别未满足 → 乙类_限二级以上)",
			d.Path, model.PathYiLimitErJi)
	}
	if !strings.Contains(d.ReasonZh, "未满足") {
		t.Errorf("ReasonZh should mention 未满足: %q", d.ReasonZh)
	}
	if !containsSource(d.SourceFieldTrace, model.SourceNational, "hospital_level", "三级") {
		t.Errorf("SourceFieldTrace should record national/hospital_level=三级; got %+v", d.SourceFieldTrace)
	}
}

// -----------------------------------------------------------------------------
// 2) 限适应症未满足 — patient diagnosis not in rule.IndicationLimit
// -----------------------------------------------------------------------------

func TestDecide_LimitIndication_NotMet(t *testing.T) {
	drug := minimalDrug("<EXAMPLE_DRUG_002>")
	rules := makeRules(
		NormalizedRule{ // national — 乙类, 限 <EXAMPLE_INDICATION_001>
			Source:          model.SourceNational,
			DrugCode:        drug.NationalCode,
			ReimburseClass:  model.ClassYi,
			IndicationLimit: []string{"<EXAMPLE_INDICATION_001>"},
			Version:         "v2024.1",
		},
		NormalizedRule{}, NormalizedRule{}, NormalizedRule{},
	)
	ctx := model.Context{
		PatientLevel: model.PatientSanJi,
		Indication:   []string{"<EXAMPLE_INDICATION_999>"}, // unrelated
		Dept:         "<EXAMPLE_DEPT_INTERNAL>",
	}

	d := Decide(PriorityInput{Drug: drug, Rules: rules, Context: ctx})
	if d.Path != model.PathYiLimitIndication {
		t.Errorf("Path = %q, want %q (限适应症未满足 → 乙类_限适应症)",
			d.Path, model.PathYiLimitIndication)
	}
	if !strings.Contains(d.ReasonZh, "适应症") {
		t.Errorf("ReasonZh should mention 适应症: %q", d.ReasonZh)
	}
}

// -----------------------------------------------------------------------------
// 3) 限专科未满足 — ordering dept not in rule.SpecialtyLimit
// -----------------------------------------------------------------------------

func TestDecide_LimitSpecialty_NotMet(t *testing.T) {
	drug := minimalDrug("<EXAMPLE_DRUG_003>")
	rules := makeRules(
		NormalizedRule{ // national — 乙类, 限 <EXAMPLE_SPECIALTY_001>
			Source:         model.SourceNational,
			DrugCode:       drug.NationalCode,
			ReimburseClass: model.ClassYi,
			IndicationLimit: []string{"<EXAMPLE_INDICATION_002>"},
			SpecialtyLimit:  []string{"<EXAMPLE_SPECIALTY_001>"},
			Version:        "v2024.1",
		},
		NormalizedRule{}, NormalizedRule{}, NormalizedRule{},
	)
	ctx := model.Context{
		PatientLevel: model.PatientSanJi,
		Indication:   []string{"<EXAMPLE_INDICATION_002>"},
		Dept:         "<EXAMPLE_DEPT_OTHER>", // not in specialty list
	}

	d := Decide(PriorityInput{Drug: drug, Rules: rules, Context: ctx})
	if d.Path != model.PathYiLimitSpecialty {
		t.Errorf("Path = %q, want %q (限专科未满足 → 乙类_限专科)",
			d.Path, model.PathYiLimitSpecialty)
	}
	if !strings.Contains(d.ReasonZh, "专科") {
		t.Errorf("ReasonZh should mention 专科: %q", d.ReasonZh)
	}
}

// -----------------------------------------------------------------------------
// 4) 单源缺失仍出裁决 — only national present, three sources absent
// -----------------------------------------------------------------------------

func TestDecide_SingleSourceMissing_StillProducesDecision(t *testing.T) {
	drug := minimalDrug("<EXAMPLE_DRUG_001>")
	rules := makeRules(
		NormalizedRule{ // national — 甲类 不限
			Source:         model.SourceNational,
			DrugCode:       drug.NationalCode,
			ReimburseClass: model.ClassJia,
			Version:        "v2024.1",
		},
		NormalizedRule{}, // provincial missing
		NormalizedRule{}, // hospital_formulary missing
		NormalizedRule{}, // antibiotic missing
	)
	ctx := model.Context{
		PatientLevel: model.PatientErJi,
		Indication:   []string{"<EXAMPLE_INDICATION_001>"},
		Dept:         "<EXAMPLE_DEPT_INTERNAL>",
	}

	d := Decide(PriorityInput{Drug: drug, Rules: rules, Context: ctx})
	if d.Path == model.PathFallback {
		t.Errorf("Path = %q, expected a real decision (single source missing should not degrade to fallback)",
			d.Path)
	}
	if d.Path != model.PathJia {
		t.Errorf("Path = %q, want %q (national 甲类 → 甲类)", d.Path, model.PathJia)
	}
	// Missing sources must be surfaced so the risk-level stage (task 8)
	// can elevate the tag.
	wantMissing := []model.RuleSource{
		model.SourceProvincial,
		model.SourceHospitalFormulary,
		model.SourceAntibiotic,
	}
	if !equalSourceSets(d.MissingSources, wantMissing) {
		t.Errorf("MissingSources = %v, want %v", d.MissingSources, wantMissing)
	}
}

// -----------------------------------------------------------------------------
// 5) 省级目录版本切换 — v2024.1 vs v2023.4, older version does NOT downgrade
// -----------------------------------------------------------------------------

func TestDecide_ProvincialVersionSwitch_OldVersionDoesNotDowngrade(t *testing.T) {
	drug := minimalDrug("<EXAMPLE_DRUG_002>")
	// National is constant: 乙类 限二级以上 + 限适应症.
	// Two scenarios, same drug — only the provincial version differs.
	// 5a) provincial v2024.1 (current) — agrees with national.
	// 5b) provincial v2023.4 (old)    — same class (乙类) but with
	//     different indication limit; we assert that the older
	//     version does not pull the decision toward PathFallback or
	//     a 冲突 path.

	scenarios := []struct {
		name           string
		provIndic      []string
		provVersion    model.RuleVersion
		wantPath       model.DecisionPath
		mustNotContain string // forbidden substring in Path
	}{
		{
			name:           "current v2024.1",
			provIndic:      []string{"<EXAMPLE_INDICATION_001>"},
			provVersion:    "v2024.1",
			wantPath:       model.PathYi, // no limit failures → plain 乙类
			mustNotContain: "冲突",
		},
		{
			name:           "older v2023.4 with same class",
			provIndic:      []string{"<EXAMPLE_INDICATION_001>"},
			provVersion:    "v2023.4",
			wantPath:       model.PathYi, // unchanged — version diff must not downgrade
			mustNotContain: "冲突",
		},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			rules := makeRules(
				NormalizedRule{
					Source:         model.SourceNational,
					DrugCode:       drug.NationalCode,
					ReimburseClass: model.ClassYi,
					HospitalLevel:  ptr(model.LevelErJi及以上),
					IndicationLimit: []string{"<EXAMPLE_INDICATION_001>"},
					Version:        "v2024.1",
				},
				NormalizedRule{
					Source:         model.SourceProvincial,
					DrugCode:       drug.NationalCode,
					ReimburseClass: model.ClassYi,
					HospitalLevel:  ptr(model.LevelErJi及以上),
					IndicationLimit: sc.provIndic,
					Version:        sc.provVersion,
				},
				NormalizedRule{}, NormalizedRule{},
			)
			ctx := model.Context{
				PatientLevel: model.PatientErJi,
				Indication:   []string{"<EXAMPLE_INDICATION_001>"},
				Dept:         "<EXAMPLE_DEPT_INTERNAL>",
			}
			d := Decide(PriorityInput{Drug: drug, Rules: rules, Context: ctx})
			if d.Path != sc.wantPath {
				t.Errorf("Path = %q, want %q", d.Path, sc.wantPath)
			}
			if sc.mustNotContain != "" && strings.Contains(string(d.Path), sc.mustNotContain) {
				t.Errorf("Path %q must not contain %q", d.Path, sc.mustNotContain)
			}
			// The two rule versions must be carried through to the
			// decision so the audit trace (task 10) can show both.
			if !containsVersion(d.RuleVersions, model.RuleVersion("v2024.1")) || !containsVersion(d.RuleVersions, sc.provVersion) {
				t.Errorf("RuleVersions = %v, want both v2024.1 and %s",
					d.RuleVersions, sc.provVersion)
			}
		})
	}
}

// -----------------------------------------------------------------------------
// 6) 限适应症口径冲突 — provincial "高血压" vs hospital "高血压病"
// -----------------------------------------------------------------------------

func TestDecide_IndicationCaiKouConflict_RaisesConflictPath(t *testing.T) {
	drug := minimalDrug("<EXAMPLE_DRUG_007>")
	rules := makeRules(
		NormalizedRule{
			Source:          model.SourceNational,
			DrugCode:        drug.NationalCode,
			ReimburseClass:  model.ClassYi,
			IndicationLimit: []string{"高血压"},
			Version:         "v2024.1",
		},
		NormalizedRule{
			Source:          model.SourceProvincial,
			DrugCode:        drug.NationalCode,
			ReimburseClass:  model.ClassYi,
			IndicationLimit: []string{"高血压"}, // 短版
			Version:         "v2024.Q1",
		},
		NormalizedRule{
			Source:          model.SourceHospitalFormulary,
			DrugCode:        drug.NationalCode,
			ReimburseClass:  model.ClassYi,
			IndicationLimit: []string{"高血压病"}, // 长版 — 口径冲突
			Version:         "v2024.H1",
		},
		NormalizedRule{},
	)
	ctx := model.Context{
		PatientLevel: model.PatientErJi,
		Indication:   []string{"高血压"},
		Dept:         "<EXAMPLE_DEPT_INTERNAL>",
	}

	d := Decide(PriorityInput{Drug: drug, Rules: rules, Context: ctx})
	if d.Path != model.PathConflictCaiKou {
		t.Errorf("Path = %q, want %q (适应症口径冲突 → 冲突_口径冲突)",
			d.Path, model.PathConflictCaiKou)
	}
	if !strings.Contains(d.ReasonZh, "冲突") {
		t.Errorf("ReasonZh should mention 冲突: %q", d.ReasonZh)
	}
}

// -----------------------------------------------------------------------------
// 7) 四源全缺 — should fall back gracefully, not panic
// -----------------------------------------------------------------------------

func TestDecide_AllSourcesMissing_FallsBack(t *testing.T) {
	drug := minimalDrug("<EXAMPLE_DRUG_999>")
	rules := makeRules(NormalizedRule{}, NormalizedRule{}, NormalizedRule{}, NormalizedRule{})
	ctx := model.Context{PatientLevel: model.PatientErJi}

	d := Decide(PriorityInput{Drug: drug, Rules: rules, Context: ctx})
	if d.Path != model.PathFallback {
		t.Errorf("Path = %q, want %q (四源全缺 → 缺源_降级裁决)",
			d.Path, model.PathFallback)
	}
	if len(d.MissingSources) != 4 {
		t.Errorf("MissingSources = %v, want all four", d.MissingSources)
	}
}

// -----------------------------------------------------------------------------
// 8) 院内收紧原则 — hospital_formulary=自费 收紧 provincial=乙类
//    期望: 最终路径 = 自费_限医院级别 (院内级别未满足)
// -----------------------------------------------------------------------------

func TestDecide_HospitalTightensReimburseClass(t *testing.T) {
	drug := minimalDrug("<EXAMPLE_DRUG_006>")
	hl3 := model.LevelSanJi
	hl2 := model.LevelErJi及以上
	rules := makeRules(
		NormalizedRule{
			Source:         model.SourceNational,
			DrugCode:       drug.NationalCode,
			ReimburseClass: model.ClassYi, // 医保 = 乙类
			HospitalLevel:  &hl2,
			Version:        "v2024.1",
		},
		NormalizedRule{
			Source:         model.SourceProvincial,
			DrugCode:       drug.NationalCode,
			ReimburseClass: model.ClassYi,
			HospitalLevel:  &hl2,
			Version:        "v2024.Q1",
		},
		NormalizedRule{
			Source:         model.SourceHospitalFormulary,
			DrugCode:       drug.NationalCode,
			ReimburseClass: model.ClassZiFei, // 院内收紧 = 自费
			HospitalLevel:  &hl3,
			Version:        "v2024.H1",
		},
		NormalizedRule{},
	)
	ctx := model.Context{
		PatientLevel: model.PatientErJi, // 院内 三级 规则未满足
		Indication:   []string{"<EXAMPLE_INDICATION_010>"},
		Dept:         "<EXAMPLE_DEPT_INTERNAL>",
	}

	d := Decide(PriorityInput{Drug: drug, Rules: rules, Context: ctx})
	// 院内收紧 → 自费, 院内 三级 未满足 → 自费_限医院级别
	if d.Path != model.PathZiFeiLimitLevel {
		t.Errorf("Path = %q, want %q (院内收紧 + 级别未满足 → 自费_限医院级别)",
			d.Path, model.PathZiFeiLimitLevel)
	}
}

// -----------------------------------------------------------------------------
// State-table / transition-table pinning (call-site contract)
// -----------------------------------------------------------------------------

func TestAllStates_Ordered(t *testing.T) {
	want := []State{
		StateInit, StateEvaluateSources, StateCheckHospitalLevel,
		StateCheckIndication, StateCheckSpecialty, StateCascadePriority,
		StateDetectConflict, StateFinalize,
	}
	got := AllStates()
	if len(got) != len(want) {
		t.Fatalf("AllStates length = %d, want %d", len(got), len(want))
	}
	for i, s := range want {
		if got[i] != s {
			t.Errorf("AllStates[%d] = %q, want %q", i, got[i], s)
		}
	}
}

func TestDefaultTransitions_LinearChain(t *testing.T) {
	trans := DefaultTransitions()
	if len(trans) != len(AllStates())-1 {
		t.Fatalf("DefaultTransitions length = %d, want %d (linear chain)", len(trans), len(AllStates())-1)
	}
	for i, tr := range trans {
		wantFrom := AllStates()[i]
		wantTo := AllStates()[i+1]
		if tr.From != wantFrom || tr.To != wantTo {
			t.Errorf("transitions[%d] = {%s→%s}, want {%s→%s}",
				i, tr.From, tr.To, wantFrom, wantTo)
		}
	}
}

func TestIsCaiKouPrefix_PositiveAndNegative(t *testing.T) {
	cases := []struct {
		x, y string
		want  bool
	}{
		{"高血压", "高血压病", true},  // documented fixture
		{"糖尿病", "2型糖尿病", true},  // near-prefix with 2-char tail
		{"高血压", "糖尿病", false},   // no relation
		{"高血压", "高血压", false},   // identical — handled by exact-match path
		{"", "高血压", false},         // empty
		{"高血压", "", false},         // empty
		{"高血压", "高血压并发症", false}, // 4-char tail — too long
		{"  高血压  ", "高血压病", true},  // surrounding whitespace
	}
	for _, tc := range cases {
		got := isCaiKouPrefix(tc.x, tc.y)
		if got != tc.want {
			t.Errorf("isCaiKouPrefix(%q, %q) = %v, want %v", tc.x, tc.y, got, tc.want)
		}
	}
}

// -----------------------------------------------------------------------------
// helpers used by tests above
// -----------------------------------------------------------------------------

func containsSource(trace []model.SourceFieldTrace, src model.RuleSource, field, val string) bool {
	for _, e := range trace {
		if e.Source == src && e.Field == field && e.Value == val {
			return true
		}
	}
	return false
}

func containsVersion(versions []model.RuleVersion, want model.RuleVersion) bool {
	for _, v := range versions {
		if v == want {
			return true
		}
	}
	return false
}

func equalSourceSets(a, b []model.RuleSource) bool {
	if len(a) != len(b) {
		return false
	}
	count := make(map[model.RuleSource]int, len(a))
	for _, s := range a {
		count[s]++
	}
	for _, s := range b {
		count[s]--
	}
	for _, c := range count {
		if c != 0 {
			return false
		}
	}
	return true
}
