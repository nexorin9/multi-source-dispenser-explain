// specialty_test.go: M2 deep-dive segment C (task 17) test suite.
//
// Coverage matrix (4 cases required by task 17 step 3):
//   1) 精确匹配 — the rule-side specialty tag is an exact member
//      of the patient's dept tag set (e.g. rule="<TAG_心血管内科>"
//      and dept exposes "<TAG_心血管内科>").  MatchType=MatchExact,
//      Matched=true.
//   2) 父级标签匹配 — the rule-side specialty tag is the parent of
//      one of the patient's dept tags (e.g. rule="<TAG_内科>" and
//      dept="<EXAMPLE_DEPT_CARDIOVASCULAR>" exposes
//      "<TAG_心血管内科>", which has the parent "<TAG_内科>").
//      MatchType=MatchParentTag, Matched=true.
//   3) 多 tag 覆盖 — the rule lists several allowed tags and the
//      patient dept covers at least one.  The resolver reports the
//      first matching tag in TagsCovered and the full patient tag
//      set so the trace can show multi-tag coverage.
//   4) 空 ruleSpecialtyLimits (不限) — when the rule has no
//      specialty limit, the resolver returns Matched=true,
//      MatchType=MatchExact, Reason="本规则不限专科" (vacuous
//      satisfaction).
//
// The suite builds an in-memory DeptHierarchy (not the YAML fixture)
// to keep tests deterministic and free of file-IO noise; task 14's
// integration test exercises the YAML loader separately.
package align

import (
	"path/filepath"
	"reflect"
	"testing"
)

// makeTestDeptHierarchy builds a deterministic DeptHierarchy with the
// rows needed to exercise the four required cases plus a few
// negative-control entries (missing dept, dept with no overlap).
// All identifiers use <EXAMPLE_*> / <TAG_*> placeholders (反拟真).
func makeTestDeptHierarchy() *DeptHierarchy {
	h := NewDeptHierarchy()
	h.byDept["<example_dept_cardiovascular>"] = []string{
		"<TAG_心血管内科>", "<TAG_内科>",
	}
	h.byDept["<example_dept_cardiology_rehab>"] = []string{
		"<TAG_心血管康复>", "<TAG_心血管内科>", "<TAG_内科>",
	}
	h.byDept["<example_dept_respiratory>"] = []string{
		"<TAG_呼吸内科>", "<TAG_内科>",
	}
	h.byDept["<example_dept_neurosurgery>"] = []string{
		"<TAG_神经外科>", "<TAG_外科>", "<TAG_ICU>",
	}
	h.byDept["<example_dept_internist_general>"] = []string{
		"<TAG_普内科>", "<TAG_内科>",
	}
	h.byDept["<example_dept_oncology>"] = []string{
		"<TAG_肿瘤内科>", "<TAG_内科>",
	}
	h.byDept["<example_dept_icu>"] = []string{
		"<TAG_ICU>",
	}
	return h
}

// ---------------------------------------------------------------------------
// Case 1 — 精确匹配
// ---------------------------------------------------------------------------

func TestSpecialtyResolve_Exact(t *testing.T) {
	// Rule restricts prescribing to <TAG_心血管内科>; the patient's
	// dept <EXAMPLE_DEPT_CARDIOVASCULAR> exposes that exact tag,
	// alongside its parent <TAG_内科>.  The resolver must return
	// MatchType=MatchExact, Matched=true, with TagsCovered carrying
	// exactly the matched tag (the rule-side one, not both).
	h := makeTestDeptHierarchy()
	res := SpecialtyResolve(
		"<EXAMPLE_DEPT_CARDIOVASCULAR>",
		[]string{"<TAG_心血管内科>"},
		h,
	)
	if !res.Matched {
		t.Fatalf("matched: want true, got false (reason=%q, tags=%v)",
			res.Reason, res.TagsCovered)
	}
	if res.MatchType != SpecialtyMatchExact {
		t.Fatalf("match_type: want %q, got %q",
			SpecialtyMatchExact, res.MatchType)
	}
	if !reflect.DeepEqual(res.TagsCovered, []string{"<TAG_心血管内科>"}) {
		t.Fatalf("TagsCovered: want [<TAG_心血管内科>], got %v", res.TagsCovered)
	}
	if len(res.PatientTags) != 2 {
		t.Fatalf("PatientTags: want 2 entries, got %d (%v)",
			len(res.PatientTags), res.PatientTags)
	}
	if res.Reason == "" {
		t.Fatalf("Reason: want non-empty Chinese clause, got empty")
	}
}

func TestSpecialtyResolve_ExactWithCaseAndWhitespace(t *testing.T) {
	// Verifies that case + whitespace normalisation bridges the
	// "<TAG_心血管内科>" vs "<tag_心血管内科>" gap that cross-source
	// rule sets routinely produce.  This is a sub-case of the
	// exact-match requirement.
	h := NewDeptHierarchy()
	h.byDept["<example_dept_cardiovascular>"] = []string{"<tag_心血管内科>"}

	res := SpecialtyResolve(
		"  <EXAMPLE_DEPT_CARDIOVASCULAR>  ",
		[]string{"<TAG_心血管内科>"},
		h,
	)
	if res.MatchType != SpecialtyMatchExact {
		t.Fatalf("match_type: want %q, got %q (case/whitespace normalisation failed)",
			SpecialtyMatchExact, res.MatchType)
	}
	if !res.Matched {
		t.Fatalf("matched: want true, got false (reason=%q)", res.Reason)
	}
}

// ---------------------------------------------------------------------------
// Case 2 — 父级标签匹配
// ---------------------------------------------------------------------------

func TestSpecialtyResolve_ParentTag(t *testing.T) {
	// Rule restricts prescribing to <TAG_内科>; the patient's dept
	// <EXAMPLE_DEPT_CARDIOVASCULAR_PARENT_ONLY> exposes
	// "<TAG_心血管内科>" but NOT "<TAG_内科>" — so a flat
	// exact-match lookup against the dept's tag set would miss, and
	// the resolver must fall through to the parent-tag fallback
	// (HasSuffix("<TAG_心血管内科>", "<TAG_内科>") == true).
	h := makeTestDeptHierarchyParentFallback()
	res := SpecialtyResolve(
		"<EXAMPLE_DEPT_CARDIOVASCULAR_PARENT_ONLY>",
		[]string{"<TAG_内科>"},
		h,
	)
	if !res.Matched {
		t.Fatalf("matched: want true (parent tag fallback), got false (reason=%q)",
			res.Reason)
	}
	if res.MatchType != SpecialtyMatchParentTag {
		t.Fatalf("match_type: want %q, got %q",
			SpecialtyMatchParentTag, res.MatchType)
	}
	if !reflect.DeepEqual(res.TagsCovered, []string{"<TAG_内科>"}) {
		t.Fatalf("TagsCovered: want [<TAG_内科>], got %v", res.TagsCovered)
	}
}

func TestSpecialtyResolve_ParentTag_DisabledByDefaultFalse(t *testing.T) {
	// When the caller opts out of the parent-tag fallback (resolve
	// parent=false), the same input must fall through to a miss.
	// This guards against a future refactor that accidentally
	// couples the two code paths.
	h := makeTestDeptHierarchyParentFallback()
	res := SpecialtyResolveWithParent(
		"<EXAMPLE_DEPT_CARDIOVASCULAR_PARENT_ONLY>",
		[]string{"<TAG_内科>"},
		h,
		false, // disable parent fallback
	)
	if res.Matched {
		t.Fatalf("matched: want false (parent fallback disabled), got true (reason=%q)",
			res.Reason)
	}
	if res.MatchType != SpecialtyMatchNone {
		t.Fatalf("match_type: want %q, got %q",
			SpecialtyMatchNone, res.MatchType)
	}
}

// makeTestDeptHierarchyParentFallback returns a dept hierarchy where
// the cardiovascular dept exposes only "<TAG_心血管内科>" (without
// also exposing its parent "<TAG_内科>") — necessary to exercise the
// parent-tag fallback path rather than the exact-match path.
func makeTestDeptHierarchyParentFallback() *DeptHierarchy {
	h := NewDeptHierarchy()
	h.byDept["<example_dept_cardiovascular_parent_only>"] = []string{
		"<TAG_心血管内科>",
	}
	h.byDept["<example_dept_respiratory_parent_only>"] = []string{
		"<TAG_呼吸内科>",
	}
	return h
}

// ---------------------------------------------------------------------------
// Case 3 — 多 tag 覆盖
// ---------------------------------------------------------------------------

func TestSpecialtyResolve_MultiTagCoverage(t *testing.T) {
	// Rule allows either <TAG_ICU> or <TAG_外科>; the patient dept
	// <EXAMPLE_DEPT_NEUROSURGERY> exposes both "<TAG_神经外科>",
	// "<TAG_外科>", "<TAG_ICU>".  The resolver must report Matched=true
	// (via either exact or parent-tag path), and PatientTags must show
	// every dept tag in declaration order.  TagsCovered must contain
	// at least one of the rule-side tags.
	h := makeTestDeptHierarchy()
	res := SpecialtyResolve(
		"<EXAMPLE_DEPT_NEUROSURGERY>",
		[]string{"<TAG_ICU>", "<TAG_外科>"},
		h,
	)
	if !res.Matched {
		t.Fatalf("matched: want true (multi-tag coverage), got false (reason=%q)",
			res.Reason)
	}
	if len(res.TagsCovered) == 0 {
		t.Fatalf("TagsCovered: want at least one matched tag, got empty")
	}
	// Verify the matched tag is one of the rule-side tags.
	covered := res.TagsCovered[0]
	if covered != "<TAG_ICU>" && covered != "<TAG_外科>" {
		t.Fatalf("TagsCovered[0]: want one of <TAG_ICU>/<TAG_外科>, got %q",
			covered)
	}
	if !reflect.DeepEqual(res.PatientTags, []string{
		"<TAG_神经外科>", "<TAG_外科>", "<TAG_ICU>",
	}) {
		t.Fatalf("PatientTags: want full dept tag set in order, got %v",
			res.PatientTags)
	}
}

// ---------------------------------------------------------------------------
// Case 4 — 空 ruleSpecialtyLimits（不限）
// ---------------------------------------------------------------------------

func TestSpecialtyResolve_EmptyRuleSpecialtyLimits(t *testing.T) {
	// Vacuous satisfaction: when the rule has no specialty
	// restriction, every dept (even unknown ones) must match.  The
	// resolver returns MatchType=MatchExact, Matched=true,
	// Reason="本规则不限专科", and surfaces the patient's tag set
	// when available so the trace can show context.
	h := makeTestDeptHierarchy()
	res := SpecialtyResolve(
		"<EXAMPLE_DEPT_CARDIOVASCULAR>",
		nil,
		h,
	)
	if !res.Matched {
		t.Fatalf("matched: want true (vacuous satisfaction), got false")
	}
	if res.MatchType != SpecialtyMatchExact {
		t.Fatalf("match_type: want %q, got %q",
			SpecialtyMatchExact, res.MatchType)
	}
	if res.Reason != "本规则不限专科" {
		t.Fatalf("Reason: want %q, got %q", "本规则不限专科", res.Reason)
	}
	if len(res.TagsCovered) != 0 {
		t.Fatalf("TagsCovered: want empty (vacuous satisfaction), got %v",
			res.TagsCovered)
	}
	if !reflect.DeepEqual(res.PatientTags, []string{
		"<TAG_心血管内科>", "<TAG_内科>",
	}) {
		t.Fatalf("PatientTags: want dept tag set, got %v", res.PatientTags)
	}
}

func TestSpecialtyResolve_EmptyRuleSpecialtyLimits_NoHierarchy(t *testing.T) {
	// Even when the hierarchy is nil, an empty ruleSpecialtyLimits
	// must still be vacuously satisfied.  This is the safety net
	// for environments without a hierarchy table on disk yet.
	res := SpecialtyResolve(
		"<EXAMPLE_DEPT_ANY>",
		nil,
		nil,
	)
	if !res.Matched {
		t.Fatalf("matched: want true (vacuous satisfaction without hierarchy), got false")
	}
	if res.MatchType != SpecialtyMatchExact {
		t.Fatalf("match_type: want %q, got %q",
			SpecialtyMatchExact, res.MatchType)
	}
}

// ---------------------------------------------------------------------------
// Negative / edge cases
// ---------------------------------------------------------------------------

func TestSpecialtyResolve_UnknownDept(t *testing.T) {
	// Dept is on the dispense record but not in the hierarchy; the
	// resolver must report Matched=false and surface a short
	// Chinese reason so the verifier (task 35) can flag it.
	h := makeTestDeptHierarchy()
	res := SpecialtyResolve(
		"<EXAMPLE_DEPT_UNKNOWN>",
		[]string{"<TAG_心血管内科>"},
		h,
	)
	if res.Matched {
		t.Fatalf("matched: want false for unknown dept, got true (reason=%q)",
			res.Reason)
	}
	if res.MatchType != SpecialtyMatchNone {
		t.Fatalf("match_type: want %q, got %q",
			SpecialtyMatchNone, res.MatchType)
	}
	if res.Reason == "" {
		t.Fatalf("Reason: want non-empty diagnostic message, got empty")
	}
}

func TestSpecialtyResolve_EmptyDept(t *testing.T) {
	// Empty dept + non-empty rule → must NOT panic; must return
	// MatchType=MatchNone with a short diagnostic reason.
	h := makeTestDeptHierarchy()
	res := SpecialtyResolve(
		"",
		[]string{"<TAG_心血管内科>"},
		h,
	)
	if res.Matched {
		t.Fatalf("matched: want false for empty dept, got true")
	}
	if res.MatchType != SpecialtyMatchNone {
		t.Fatalf("match_type: want %q, got %q",
			SpecialtyMatchNone, res.MatchType)
	}
	if res.Reason == "" {
		t.Fatalf("Reason: want non-empty diagnostic message, got empty")
	}
}

func TestSpecialtyResolve_NoOverlap(t *testing.T) {
	// Rule restricts to <TAG_ICU>; the patient dept is
	// <EXAMPLE_DEPT_INTERNIST_GENERAL> (no ICU tag).  Must return
	// Matched=false with the canonical "开方科室 X 不在限专科范围内"
	// reason so the priority state machine (task 6) keys off of it.
	h := makeTestDeptHierarchy()
	res := SpecialtyResolve(
		"<EXAMPLE_DEPT_INTERNIST_GENERAL>",
		[]string{"<TAG_ICU>"},
		h,
	)
	if res.Matched {
		t.Fatalf("matched: want false for non-overlapping dept, got true")
	}
	if res.MatchType != SpecialtyMatchNone {
		t.Fatalf("match_type: want %q, got %q",
			SpecialtyMatchNone, res.MatchType)
	}
	if len(res.TagsCovered) != 0 {
		t.Fatalf("TagsCovered: want empty for miss, got %v", res.TagsCovered)
	}
}

// ---------------------------------------------------------------------------
// Enum / structural smoke tests
// ---------------------------------------------------------------------------

func TestAllSpecialtyMatchTypes(t *testing.T) {
	got := AllSpecialtyMatchTypes()
	want := []SpecialtyMatch{SpecialtyMatchExact, SpecialtyMatchParentTag, SpecialtyMatchNone}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AllSpecialtyMatchTypes: want %v, got %v", want, got)
	}
	for _, mt := range got {
		if !IsValidSpecialtyMatch(mt) {
			t.Fatalf("IsValidSpecialtyMatch(%q): want true, got false", mt)
		}
	}
	if IsValidSpecialtyMatch("bogus") {
		t.Fatalf("IsValidSpecialtyMatch(bogus): want false, got true")
	}
}

func TestLoadDeptHierarchyFromYAML(t *testing.T) {
	// Smoke test the YAML loader against the committed fixture.
	// Confirms the 18-row fixture is well-formed and produces a
	// non-empty hierarchy.
	h, err := LoadDeptHierarchy(filepath.Join("..", "..", "samples", "dept_hierarchy.yaml"))
	if err != nil {
		t.Fatalf("LoadDeptHierarchy: %v", err)
	}
	if h == nil {
		t.Fatal("LoadDeptHierarchy: nil hierarchy")
	}
	if got := h.Size(); got < 15 {
		t.Fatalf("dept_hierarchy.yaml row count: want ≥15, got %d", got)
	}
	// Spot-check: the cardiovascular dept resolves to two tags.
	tags := h.Lookup("<EXAMPLE_DEPT_CARDIOVASCULAR>")
	if len(tags) != 2 {
		t.Fatalf("Lookup(<EXAMPLE_DEPT_CARDIOVASCULAR>): want 2 tags, got %d (%v)",
			len(tags), tags)
	}
}

func TestLoadDeptHierarchyErrorsOnEmptyPath(t *testing.T) {
	if _, err := LoadDeptHierarchy(""); err == nil {
		t.Fatal("LoadDeptHierarchy(\"\"): want error, got nil")
	}
}
