// priority.go: M2 contextual priority state machine (task 6).
//
// The state machine consumes (Drug, [4 NormalizedRule], Context) and
// emits a model.Decision.  It is implemented as an explicit State enum
// + Transition table so that the call-site tests (priority_test.go) can
// pin the contract and downstream stages (conflict detection task 7,
// risk-level task 8, explanation rendering task 9) can re-use the same
// State names in their log lines.
//
// The cascade mirrors research.md §多源规则对齐 / spec.md §M2:
//
//	医保 (national ∪ provincial)   >  院内药事  >  抗菌药  >  限制用药
//
// Concretely:
//   1. EVALUATE_SOURCES — partition the four rules into "present" and
//      "missing".  A rule is present iff DrugCode is non-empty
//      (loaders emit a stub NormalizedRule with empty DrugCode when the
//      source has no entry for this drug; see source/loader_registry.go).
//   2. CHECK_HOSPITAL_LEVEL — for each present rule, decide whether
//      patient_level satisfies the rule's HospitalLevel cascade
//      (三级 > 二级及以上 > 二级 > 不限).  This is the first filter
//      that drives 限医院级别未满足.
//   3. CHECK_INDICATION — intersect rule.IndicationLimit with
//      Context.Indication.  A mismatch is recorded per source so the
//      decision path can be tagged 乙类_限适应症 or 自费_限适应症.
//   4. CHECK_SPECIALTY — same shape, against Context.Dept.
//   5. CASCADE_PRIORITY — pick the strictest 报销 class
//      (甲类 < 乙类 < 自费) across national / provincial / hospital,
//      then let hospital_formulary override the class if it tightens
//      it (research.md calls this "院内收紧" — the
//      hospital_formulary < provincial/national 收紧原则).
//   6. DETECT_CONFLICT — flag 适应症 口径冲突 when two sources cover
//      the same drug with materially-different indication lists
//      (e.g. "高血压" vs "高血压病") even though they are semantically
//      the same — see conflict_kind "适应症口径".
//   7. FINALIZE — assemble model.Decision and return.
//
// Failure handling: when ALL four sources are missing the state machine
// short-circuits to a PathFallback decision with the missing-sources
// list attached.  When one or two sources are missing, the cascade
// still runs; the missing-sources list is carried through to the
// risk-level stage (task 8) for elevation.
package align

import (
	"fmt"
	"sort"
	"strings"

	"multi-source-dispenser-explain/internal/model"
)

// ---------------------------------------------------------------------------
// State enum + transition table
// ---------------------------------------------------------------------------

// State is a closed enum of contextual-priority state-machine states.
// The names are part of the public surface because the JSONL trace
// (task 10) and conflict report (task 20) quote them verbatim, and the
// call-site tests assert on them.
type State string

const (
	StateInit               State = "init"
	StateEvaluateSources    State = "evaluate_sources"
	StateCheckHospitalLevel State = "check_hospital_level"
	StateCheckIndication    State = "check_indication"
	StateCheckSpecialty     State = "check_specialty"
	StateCascadePriority    State = "cascade_priority"
	StateDetectConflict     State = "detect_conflict"
	StateFinalize           State = "finalize"
)

// AllStates returns the canonical state ordering.  Used by the
// priority_test.go to assert that a run touched every expected state.
func AllStates() []State {
	return []State{
		StateInit,
		StateEvaluateSources,
		StateCheckHospitalLevel,
		StateCheckIndication,
		StateCheckSpecialty,
		StateCascadePriority,
		StateDetectConflict,
		StateFinalize,
	}
}

// Transition is one (from, to) edge in the state machine.  The full
// happy-path table is exported for tests + future audit-log wiring.
type Transition struct {
	From State
	To   State
}

// DefaultTransitions lists the edges the state machine traverses on a
// non-error run.  Tests assert on this exact ordering.
func DefaultTransitions() []Transition {
	all := AllStates()
	out := make([]Transition, 0, len(all)-1)
	for i := 0; i < len(all)-1; i++ {
		out = append(out, Transition{From: all[i], To: all[i+1]})
	}
	return out
}

// ---------------------------------------------------------------------------
// Decision inputs / outputs
// ---------------------------------------------------------------------------

// PriorityInput is the state-machine's input bundle.  Rules is a length-4
// array in canonical source order (national, provincial,
// hospital_formulary, antibiotic); see AllRuleSources in model/types.go.
// Empty DrugCode marks a missing source — loaders emit a stub rule in
// that position so callers can pass a fixed-shape bundle.
type PriorityInput struct {
	Drug    NormalizedDrug
	Rules   [4]NormalizedRule
	Context model.Context
}

// ConflictKind is the closed enum of conflict kinds the state machine
// can flag.  The same enum is used by task 7's conflict detector and
// task 20's conflict report.
type ConflictKind string

const (
	ConflictNone               ConflictKind = "none"
	ConflictCaiKou             ConflictKind = "适应症口径冲突"
	ConflictReimburseClass     ConflictKind = "报销类别冲突"
	ConflictMissingCriticalSrc ConflictKind = "关键源缺失"
)

// Internal decision envelope used by the state machine.  Public-facing
// callers (CLI / engine integration task 28) only see model.Decision.
type priorityDecision struct {
	Path            model.DecisionPath
	RuleVersions    []model.RuleVersion
	MissingSources  []model.RuleSource
	Conflict        ConflictKind
	ConflictDetail  string
	LimitFailures   []limitFailure
	SourceFieldTraces []model.SourceFieldTrace
	ReasonZh        string
}

// limitFailure records that a single source's restriction was not
// satisfied by the patient context.  Aggregated in the decision and
// surfaced in the explanation (task 9) and conflict report (task 20).
type limitFailure struct {
	Source  model.RuleSource
	Limit   string // "hospital_level" | "indication" | "specialty"
	Reason  string
}

// ---------------------------------------------------------------------------
// Main entry point: Decide
// ---------------------------------------------------------------------------

// Decide runs the contextual-priority state machine and returns the
// final model.Decision.  Always returns a non-nil Decision; on total
// source absence the Path is PathFallback and MissingSources contains
// all four RuleSources.
func Decide(in PriorityInput) model.Decision {
	pd := runStateMachine(in)
	return pdToModelDecision(pd, in)
}

// runStateMachine is the actual state-machine implementation.  The state
// transitions are linear; each step delegates to a pure function so
// that tests can call them in isolation.
func runStateMachine(in PriorityInput) priorityDecision {
	// State 1: EVALUATE_SOURCES — partition into present / missing.
	present, missing := evaluateSources(in.Rules)
	if len(present) == 0 {
		// All four sources absent — fall back without further work.
		return priorityDecision{
			Path:           model.PathFallback,
			MissingSources: missing,
			Conflict:       ConflictMissingCriticalSrc,
			ReasonZh:       "四源规则均缺失 v" + versionsOf(in.Rules) + "；降级裁决",
		}
	}

	// State 2-4: CHECK_HOSPITAL_LEVEL / CHECK_INDICATION / CHECK_SPECIALTY.
	var failures []limitFailure
	hlOK := checkHospitalLevels(present, in.Context, &failures)
	indOK := checkIndications(present, in.Context, &failures)
	spOK := checkSpecialties(present, in.Context, &failures)
	_ = hlOK
	_ = indOK
	_ = spOK // currently informational; surfaced via failures slice

	// State 5: CASCADE_PRIORITY.
	path, strictestSource, ruleVers, traces := cascadePriority(present, missing, failures)

	// State 6: DETECT_CONFLICT.
	conflict, detail := detectConflict(present, in.Context)

	// State 7: FINALIZE.
	reason := buildReasonZh(path, strictestSource, present, missing, failures, conflict)

	// If DETECT_CONFLICT raised, override the path to one of the
	// conflict paths.  research.md §失败模式与降级: 口径冲突仍出裁决,
	// 但路径走 PathConflictCaiKou, 便于药师一眼识别.
	if conflict != ConflictNone {
		path = conflictToDecisionPath(conflict)
	}

	return priorityDecision{
		Path:              path,
		RuleVersions:      ruleVers,
		MissingSources:    missing,
		Conflict:          conflict,
		ConflictDetail:    detail,
		LimitFailures:     failures,
		SourceFieldTraces: traces,
		ReasonZh:          reason,
	}
}

// ---------------------------------------------------------------------------
// State 1: EVALUATE_SOURCES
// ---------------------------------------------------------------------------

// evaluateSources partitions the four rules into "present" (DrugCode
// non-empty) and "missing" (stub rule emitted by loader_registry.go).
// The present list is sorted by canonical source order for determinism.
func evaluateSources(rules [4]NormalizedRule) (present []NormalizedRule, missing []model.RuleSource) {
	for _, r := range rules {
		if r.DrugCode == "" {
			missing = append(missing, r.Source)
			continue
		}
		present = append(present, r)
	}
	return present, missing
}

// versionsOf joins the (possibly empty) versions of the four rules into
// a comma-separated string for trace / reason text.  Empty values are
// rendered as "-" so the trace is unambiguous.
func versionsOf(rules [4]NormalizedRule) string {
	parts := make([]string, 0, 4)
	for _, r := range rules {
		if string(r.Version) == "" {
			parts = append(parts, "-")
		} else {
			parts = append(parts, string(r.Version))
		}
	}
	return strings.Join(parts, ",")
}

// ---------------------------------------------------------------------------
// State 2: CHECK_HOSPITAL_LEVEL
// ---------------------------------------------------------------------------

// checkHospitalLevels walks every present rule and reports whether the
// patient_level satisfies the rule's HospitalLevel cascade
// (三级 > 二级及以上 > 二级 > 不限).  Failures are appended to the
// shared failure slice; the function returns true iff every present
// rule's hospital-level restriction is satisfied.
func checkHospitalLevels(present []NormalizedRule, ctx model.Context, failures *[]limitFailure) bool {
	allOK := true
	for _, r := range present {
		if r.HospitalLevel == nil {
			continue
		}
		ok := hospitalLevelAllows(*r.HospitalLevel, ctx.PatientLevel)
		if !ok {
			allOK = false
			*failures = append(*failures, limitFailure{
				Source: r.Source,
				Limit:  "hospital_level",
				Reason: fmt.Sprintf("规则要求 %s，本院 %s，未满足",
					*r.HospitalLevel, ctx.PatientLevel),
			})
		}
	}
	return allOK
}

// hospitalLevelAllows is the cascade comparator.  Order is
// 三级 > 二级及以上 > 二级 > 不限 (per model.HospitalLevelLimit and
// the spec.md cascade note).  We treat a missing PatientLevel as
// 二级 (the most common hospital tier in our sample set) — this
// matches the documented behaviour in spec.md §缺源降级.
func hospitalLevelAllows(rule model.HospitalLevelLimit, patient model.PatientLevel) bool {
	p := patient
	if p == "" {
		p = model.PatientErJi
	}
	switch rule {
	case model.LevelBuXian:
		return true
	case model.LevelErJi:
		return p == model.PatientErJi || p == model.PatientSanJi
	case model.LevelErJi及以上:
		return p == model.PatientErJi || p == model.PatientSanJi
	case model.LevelSanJi:
		return p == model.PatientSanJi
	default:
		// Unknown enum — treat as unrestrictive so we don't over-flag.
		return true
	}
}

// ---------------------------------------------------------------------------
// State 3: CHECK_INDICATION
// ---------------------------------------------------------------------------

// checkIndications intersects each rule's IndicationLimit with
// ctx.Indication.  A rule with an empty IndicationLimit imposes no
// constraint and is always satisfied.  A failure is recorded per
// (source, indication) so the explanation can show "省目录要求
// <EXAMPLE_INDICATION_001>，病历诊断缺".
func checkIndications(present []NormalizedRule, ctx model.Context, failures *[]limitFailure) bool {
	allOK := true
	for _, r := range present {
		if len(r.IndicationLimit) == 0 {
			continue
		}
		matched := false
		for _, want := range r.IndicationLimit {
			for _, have := range ctx.Indication {
				if strings.EqualFold(strings.TrimSpace(want), strings.TrimSpace(have)) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			allOK = false
			*failures = append(*failures, limitFailure{
				Source: r.Source,
				Limit:  "indication",
				Reason: fmt.Sprintf("规则要求适应症之一 %v，病历诊断 %v，未满足",
					r.IndicationLimit, ctx.Indication),
			})
		}
	}
	return allOK
}

// ---------------------------------------------------------------------------
// State 4: CHECK_SPECIALTY
// ---------------------------------------------------------------------------

// checkSpecialties intersects each rule's SpecialtyLimit with
// ctx.Dept.  Same shape as checkIndications, with one tweak: the
// comparison is case-insensitive AND trims whitespace so that
// "<EXAMPLE_SPECIALTY_001>" matches the user-supplied "感染科" as well
// as "  感染科  ".
func checkSpecialties(present []NormalizedRule, ctx model.Context, failures *[]limitFailure) bool {
	allOK := true
	for _, r := range present {
		if len(r.SpecialtyLimit) == 0 {
			continue
		}
		matched := false
		for _, want := range r.SpecialtyLimit {
			if strings.EqualFold(strings.TrimSpace(want), strings.TrimSpace(ctx.Dept)) {
				matched = true
				break
			}
		}
		if !matched {
			allOK = false
			*failures = append(*failures, limitFailure{
				Source: r.Source,
				Limit:  "specialty",
				Reason: fmt.Sprintf("规则要求专科之一 %v，开单科室 %s，未满足",
					r.SpecialtyLimit, ctx.Dept),
			})
		}
	}
	return allOK
}

// ---------------------------------------------------------------------------
// State 5: CASCADE_PRIORITY
// ---------------------------------------------------------------------------

// cascadePriority picks the strictest 报销 class across the present
// rules, then lets hospital_formulary tighten the class further.
//
// Strictness ladder:
//
//	甲类 < 乙类 < 自费
//
// If hospital_formulary is present, its class is the "tightest in scope"
// — research.md calls this 院内收紧原则.  We layer it on top of the
// national/provincial base class:
//
//   - 院内 = 自费  → final 自费_*
//   - 院内 = 乙类  → final 乙类_* (or 乙类_限...) depending on
//     limit-failure aggregation
//   - 院内 = 甲类  → base 报销 class wins (national/provincial
//     may be more restrictive)
//
// Returns the chosen DecisionPath, the source whose class actually
// drove the final class, the rule versions, and the per-field trace
// rows that downstream tasks (task 10) splice into the JSONL log.
func cascadePriority(present []NormalizedRule, missing []model.RuleSource, failures []limitFailure) (
	model.DecisionPath, model.RuleSource, []model.RuleVersion, []model.SourceFieldTrace,
) {
	// Step 5a — collect rule versions in canonical source order.
	versions := make([]model.RuleVersion, 0, len(present))
	for _, r := range present {
		versions = append(versions, r.Version)
	}

	// Step 5b — pick the 报销 class for 医保 (national / provincial).
	medClass, medSource := pickMedClass(present)

	// Step 5c — let hospital_formulary override / tighten.
	finalClass, finalSource := applyHospitalOverride(present, medClass, medSource)

	// Step 5d — limit failures from states 2-4 drive the
	// "限xx" suffix on the path.
	hlFail := hasLimitKind(failures, "hospital_level")
	indFail := hasLimitKind(failures, "indication")
	spFail := hasLimitKind(failures, "specialty")

	// Step 5e — assemble the path.
	path := assembleDecisionPath(finalClass, hlFail, indFail, spFail)

	// Step 5f — per-field trace rows: one per (source, field) that
	// drove the decision.  Trim to the four most-relevant fields to
	// keep the JSONL line compact (task 10 size budget).
	traces := make([]model.SourceFieldTrace, 0, 4*4)
	for _, r := range present {
		traces = append(traces, model.SourceFieldTrace{
			Source:  r.Source,
			Field:   "reimburse_class",
			Value:   string(r.ReimburseClass),
			Version: r.Version,
		})
		if r.HospitalLevel != nil {
			traces = append(traces, model.SourceFieldTrace{
				Source:  r.Source,
				Field:   "hospital_level",
				Value:   string(*r.HospitalLevel),
				Version: r.Version,
			})
		}
	}
	return path, finalSource, versions, traces
}

// pickMedClass returns the strictest 报销 class among the
// national + provincial rules.  When both are present and agree, the
// class is that value.  When both are present and disagree, we lean
// 收紧 (strictest) — the same principle as the hospital override,
// applied at the 医保 level.  Returns (class, source).
func pickMedClass(present []NormalizedRule) (model.ReimburseClass, model.RuleSource) {
	var national, provincial *NormalizedRule
	for i := range present {
		switch present[i].Source {
		case model.SourceNational:
			national = &present[i]
		case model.SourceProvincial:
			provincial = &present[i]
		}
	}
	a, sa := classOf(national), model.SourceNational
	b, sb := classOf(provincial), model.SourceProvincial
	if national == nil {
		return b, sb
	}
	if provincial == nil {
		return a, sa
	}
	// Both present: pick the strictest.
	if stricter(a, b) == a {
		return a, sa
	}
	return b, sb
}

// classOf returns the rule's 报销 class or "" when rule is nil.
func classOf(r *NormalizedRule) model.ReimburseClass {
	if r == nil {
		return ""
	}
	return r.ReimburseClass
}

// stricter returns whichever of two ReimburseClass values is "tighter"
// in the strictness ladder: 自费 > 乙类 > 甲类.  When the two are equal
// it returns a (no-op for the caller).  Empty inputs sort below every
// non-empty class.
func stricter(a, b model.ReimburseClass) model.ReimburseClass {
	rank := func(c model.ReimburseClass) int {
		switch c {
		case model.ClassZiFei:
			return 3
		case model.ClassYi:
			return 2
		case model.ClassJia:
			return 1
		}
		return 0
	}
	if rank(a) >= rank(b) {
		return a
	}
	return b
}

// applyHospitalOverride returns the final 报销 class after
// hospital_formulary has had a chance to tighten the 医保 base class.
//
// Rules (research.md §多源规则对齐):
//
//   - hospital_formulary absent → final = 医保 base class
//   - hospital_formulary = 自费 → final = 自费 (院内收紧原则)
//   - hospital_formulary = 乙类 → final = max(乙类, 医保 base)
//   - hospital_formulary = 甲类 → final = 医保 base (甲类 is less
//     restrictive, so it doesn't tighten)
func applyHospitalOverride(present []NormalizedRule, base model.ReimburseClass, baseSource model.RuleSource) (model.ReimburseClass, model.RuleSource) {
	var hosp *NormalizedRule
	for i := range present {
		if present[i].Source == model.SourceHospitalFormulary {
			hosp = &present[i]
			break
		}
	}
	if hosp == nil {
		return base, baseSource
	}
	hospClass := hosp.ReimburseClass
	if stricter(hospClass, base) == hospClass {
		return hospClass, hosp.Source
	}
	return base, baseSource
}

// hasLimitKind reports whether any limitFailure in fs has the given
// Limit tag (e.g. "hospital_level").  Used to drive the
// "限xx" suffix on the DecisionPath.
func hasLimitKind(fs []limitFailure, kind string) bool {
	for _, f := range fs {
		if f.Limit == kind {
			return true
		}
	}
	return false
}

// assembleDecisionPath maps (final 报销 class, three boolean
// limit-failure flags) to a DecisionPath.  Precedence for the
// "限xx" suffix: indication > specialty > hospital_level (the
// "intrusive" limit wins first per spec.md §M2 example paths).
func assembleDecisionPath(class model.ReimburseClass, hlFail, indFail, spFail bool) model.DecisionPath {
	switch class {
	case model.ClassJia:
		// 甲类 is not annotated with "限xx" — the rest of the
		// hospital pipeline handles 限适应症 of 甲类 as a yellow/red
		// risk tag (task 8) rather than a path suffix.
		return model.PathJia
	case model.ClassYi:
		if indFail {
			return model.PathYiLimitIndication
		}
		if spFail {
			return model.PathYiLimitSpecialty
		}
		if hlFail {
			return model.PathYiLimitErJi
		}
		return model.PathYi
	case model.ClassZiFei:
		if indFail {
			return model.PathZiFeiLimitIndication
		}
		if spFail {
			return model.PathZiFeiLimitSpecialty
		}
		if hlFail {
			return model.PathZiFeiLimitLevel
		}
		return model.PathConflictManual // 自费 without explicit limit
	default:
		// Empty / unknown class — treat as 冲突_待人工.
		return model.PathConflictManual
	}
}

// ---------------------------------------------------------------------------
// State 6: DETECT_CONFLICT
// ---------------------------------------------------------------------------

// detectConflict flags 适应症 口径冲突 when two sources cover the same
// drug with materially-different indication lists.  "Materially
// different" here is a textual prefix-overlap check:
//
//	both lists non-empty AND no exact (case-insensitive, trimmed)
//	intersection AND one list contains an element that is a strict
//	prefix of an element in the other list (e.g. "高血压" vs "高血压病")
//	OR one list is a non-empty subset of the other by character overlap.
//
// The detection is deliberately conservative — false positives in a
// 摆药 production loop are worse than false negatives.  When in
// doubt, detectConflict returns ConflictNone.
func detectConflict(present []NormalizedRule, ctx model.Context) (ConflictKind, string) {
	// Reimburse-class conflict: 医保 (national+provincial) is 甲类 but
	// 院内 (hospital) is 自费 — research.md flags this as a 收紧
	// (not a conflict) so we don't surface it as 冲突_待人工.  We
	// therefore check 报销类别冲突 only when national vs hospital
	// DIFFER in a way that is not 收紧, i.e. hospital is less
	// restrictive than national.
	conf, detail := detectReimburseClassConflict(present)
	if conf != ConflictNone {
		return conf, detail
	}
	// 适应症 口径冲突.
	return detectIndicationCaiKouConflict(present)
}

func detectReimburseClassConflict(present []NormalizedRule) (ConflictKind, string) {
	var national, hosp *NormalizedRule
	for i := range present {
		if present[i].Source == model.SourceNational {
			national = &present[i]
		}
		if present[i].Source == model.SourceHospitalFormulary {
			hosp = &present[i]
		}
	}
	if national == nil || hosp == nil {
		return ConflictNone, ""
	}
	// 收紧 (hospital tighter) is the documented policy, not a
	// conflict.  We only flag when hospital is LESS restrictive than
	// national — that means the 院内 rulebook lags behind the
	// national rulebook and the pharmacist is operating on stale
	// data.
	if rankClass(hosp.ReimburseClass) < rankClass(national.ReimburseClass) {
		return ConflictReimburseClass, fmt.Sprintf(
			"院内目录 %s 较国家目录 %s 宽松，请药事委员会复核",
			hosp.ReimburseClass, national.ReimburseClass)
	}
	return ConflictNone, ""
}

// rankClass is the local strictness ladder; duplicated from stricter
// so the conflict detector doesn't depend on the cascade module.
func rankClass(c model.ReimburseClass) int {
	switch c {
	case model.ClassZiFei:
		return 3
	case model.ClassYi:
		return 2
	case model.ClassJia:
		return 1
	}
	return 0
}

func detectIndicationCaiKouConflict(present []NormalizedRule) (ConflictKind, string) {
	// Collect per-source IndicationLimit lists.
	type srcIndic struct {
		source model.RuleSource
		indic  []string
	}
	var lists []srcIndic
	for _, r := range present {
		if len(r.IndicationLimit) > 0 {
			lists = append(lists, srcIndic{source: r.Source, indic: r.IndicationLimit})
		}
	}
	if len(lists) < 2 {
		return ConflictNone, ""
	}
	// Compare each pair.  If they share at least one canonical
	// element (case-insensitive, trimmed, exact equality) then the
	// lists agree and there's no conflict.  Otherwise, check for
	// the 口径 conflict pattern: one list is a strict-prefix
	// variant of the other (e.g. "高血压" vs "高血压病").
	for i := 0; i < len(lists); i++ {
		for j := i + 1; j < len(lists); j++ {
			if indicationListsAgree(lists[i].indic, lists[j].indic) {
				continue
			}
			if indicationListsCaiKouConflict(lists[i].indic, lists[j].indic) {
				return ConflictCaiKou, fmt.Sprintf(
					"%s 适应症口径 %v 与 %s 适应症口径 %v 不一致，请人工复核",
					lists[i].source, lists[i].indic, lists[j].source, lists[j].indic)
			}
		}
	}
	return ConflictNone, ""
}

// indicationListsAgree returns true iff the two lists share at least
// one canonical (trimmed, case-insensitive) element.
func indicationListsAgree(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if strings.EqualFold(strings.TrimSpace(x), strings.TrimSpace(y)) {
				return true
			}
		}
	}
	return false
}

// indicationListsCaiKouConflict returns true iff the two lists have no
// exact intersection AND at least one element of a is a textual prefix
// (or near-prefix) of an element of b — the documented 适应症 口径冲突
// pattern (e.g. "高血压" vs "高血压病", "糖尿病" vs "2型糖尿病").
//
// Near-prefix: we accept a 1-2 char tail-extension (Unicode-aware via
// simple rune count) so that "高血压" vs "高血压病" (1 char appended)
// and "糖尿病" vs "2型糖尿病" (prefix is 2 chars) both match.
func indicationListsCaiKouConflict(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if isCaiKouPrefix(x, y) {
				return true
			}
		}
	}
	return false
}

// isCaiKouPrefix reports whether one of x/y is a textual substring
// (with at most 2 chars tail difference) of the other, ignoring
// leading/trailing whitespace and case.  This catches both
// documented 适应症 口径 conflict patterns:
//
//	"高血压" vs "高血压病"          (1-char suffix extension)
//	"糖尿病" vs "2型糖尿病"         (substring containment)
//
// Both args must be non-empty.  We require a SMALL length difference
// (≤2 runes) so unrelated concepts like "高血压" vs "高血压并发症"
// (3-char tail = different concept) are not flagged.
func isCaiKouPrefix(x, y string) bool {
	x = strings.TrimSpace(x)
	y = strings.TrimSpace(y)
	if x == "" || y == "" {
		return false
	}
	lower := func(s string) string { return strings.ToLower(s) }
	a, b := lower(x), lower(y)
	if len(a) > len(b) {
		a, b = b, a
	}
	if !strings.Contains(b, a) {
		return false
	}
	// Length difference must be small (≤2 runes) — that's the
	// 适应症 口径 difference pattern, not "no relation at all".
	diff := len([]rune(b)) - len([]rune(a))
	return diff > 0 && diff <= 2
}

// conflictToDecisionPath maps a ConflictKind to the corresponding
// DecisionPath.  Used in runStateMachine to override the cascade
// result.
func conflictToDecisionPath(c ConflictKind) model.DecisionPath {
	switch c {
	case ConflictCaiKou:
		return model.PathConflictCaiKou
	case ConflictReimburseClass:
		return model.PathConflictDuoYuan
	case ConflictMissingCriticalSrc:
		return model.PathConflictManual
	}
	return model.PathConflictManual
}

// ---------------------------------------------------------------------------
// State 7: FINALIZE
// ---------------------------------------------------------------------------

// buildReasonZh assembles the one-line Chinese explanation the
// 飞检 evidence package and the 拟人化解释 (task 9) both consume.
// The format is intentionally short ("按乙类，限二级以上医院使用")
// to keep the 药师-visible message scannable.
func buildReasonZh(path model.DecisionPath, source model.RuleSource, present []NormalizedRule, missing []model.RuleSource, failures []limitFailure, conflict ConflictKind) string {
	parts := make([]string, 0, 4)
	parts = append(parts, fmt.Sprintf("按%s", path))
	if conflict != ConflictNone {
		parts = append(parts, fmt.Sprintf("冲突=%s", conflict))
	}
	if len(failures) > 0 {
		// Show the first failure in the reason for brevity.
		parts = append(parts, "未满足="+failures[0].Reason)
	}
	if len(missing) > 0 {
		missingNames := make([]string, 0, len(missing))
		for _, m := range missing {
			missingNames = append(missingNames, string(m))
		}
		sort.Strings(missingNames)
		parts = append(parts, fmt.Sprintf("缺源=%s", strings.Join(missingNames, "/")))
	}
	parts = append(parts, fmt.Sprintf("主裁决源=%s", source))
	return strings.Join(parts, "；")
}

// pdToModelDecision converts the internal priorityDecision to the
// public model.Decision.  Reasons are surfaced verbatim; risk level
// is left at RiskNone here (task 8 computes it from the same fields).
func pdToModelDecision(pd priorityDecision, in PriorityInput) model.Decision {
	d := model.Decision{
		Path:             pd.Path,
		RuleVersions:     pd.RuleVersions,
		RiskLevel:        model.RiskNone,
		ReasonZh:         pd.ReasonZh,
		SourceFieldTrace: pd.SourceFieldTraces,
	}
	if len(pd.MissingSources) > 0 {
		d.MissingSources = pd.MissingSources
	}
	return d
}
