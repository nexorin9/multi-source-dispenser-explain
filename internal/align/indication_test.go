// indication_test.go: M2 deep-dive segment B (task 16) test suite.
//
// Coverage matrix (4 cases required by task 16 step 3):
//   1) 精确匹配 — rule indication and patient indication are
//      byte-identical after whitespace + case normalisation; the
//      matcher must return MatchExact with Score=1.0 and an empty
//      MissingIndications slice.
//   2) 子串匹配 — the rule-side indication is a substring of the
//      patient-side indication (or vice-versa) but not exact; the
//      matcher must return MatchSubstring with Score=0.85 and record
//      the unmatched rule indications in MissingIndications.
//   3) 标签匹配 — neither side is a substring of the other, but both
//      sides share at least one tag in the IndicationTagTable; the
//      matcher must return MatchTag with Score=0.7 and populate
//      SharedTags with the intersection.
//   4) 缺失归因 — none of the three modes match; the matcher must
//      return MatchNone with Score=0.0 and MissingIndications listing
//      every rule-side indication verbatim.  This is the path task 6's
//      priority state machine uses to flip the decision to
//      "限适应症未满足" and emit the red-flag reason_zh string.
//
// The suite builds an in-memory IndicationTagTable (not the YAML
// fixture) to keep tests deterministic and free of file-IO noise;
// task 14's integration test exercises the YAML loader separately.
package align

import (
	"path/filepath"
	"reflect"
	"testing"
)

// makeTestIndicationTagTable builds a deterministic tag table with
// 6 rows covering the chronic-disease and inpatient cohorts the
// matcher needs for the four required cases.  All identifiers use
// <EXAMPLE_*> placeholders (反拟真) and the tags are stored in their
// canonical upper-case form so the lookup output matches the YAML
// fixture (samples/indication_tags.yaml) and the SharedTags field in
// the MatchResult.
func makeTestIndicationTagTable() *IndicationTagTable {
	tbl := NewIndicationTagTable()
	tbl.byIndication["<example_indication_hypertension>"] = []string{
		"<TAG_HYPERTENSION>", "<TAG_CARDIOVASCULAR>", "<TAG_CHRONIC>",
	}
	tbl.byIndication["<example_indication_diabetes_t2>"] = []string{
		"<TAG_DIABETES>", "<TAG_ENDOCRINE>", "<TAG_CHRONIC>",
	}
	tbl.byIndication["<example_indication_pneumonia>"] = []string{
		"<TAG_RESPIRATORY>", "<TAG_ANTIBIOTIC_INDICATED>", "<TAG_ACUTE>",
	}
	tbl.byIndication["<example_indication_atrial_fib>"] = []string{
		"<TAG_ANTICOAGULATION>", "<TAG_CARDIOVASCULAR>",
	}
	tbl.byIndication["<example_indication_chf>"] = []string{
		"<TAG_HEART_FAILURE>", "<TAG_CARDIOVASCULAR>", "<TAG_CHRONIC>",
	}
	tbl.byIndication["<example_indication_dialysis>"] = []string{
		"<TAG_RENAL>", "<TAG_CHRONIC>",
	}
	return tbl
}

// ---------------------------------------------------------------------------
// Case 1 — 精确匹配
// ---------------------------------------------------------------------------

func TestIndicationMatch_Exact(t *testing.T) {
	// Rule requires 高血压; patient is diagnosed with 高血压.  The
	// surface forms are byte-identical after case normalisation, so
	// the matcher must return MatchExact with Score=1.0 and an empty
	// MissingIndications slice.
	tbl := makeTestIndicationTagTable()
	res := IndicationMatch(
		[]string{"<EXAMPLE_INDICATION_HYPERTENSION>"},
		[]string{"<EXAMPLE_INDICATION_HYPERTENSION>"},
		tbl,
	)
	if res.Type != MatchExact {
		t.Fatalf("type: want %q, got %q (score=%v, missing=%v)",
			MatchExact, res.Type, res.Score, res.MissingIndications)
	}
	if res.Score != 1.0 {
		t.Fatalf("score: want 1.0, got %v", res.Score)
	}
	if res.MatchedIndication != "<EXAMPLE_INDICATION_HYPERTENSION>" {
		t.Fatalf("MatchedIndication: want %q, got %q",
			"<EXAMPLE_INDICATION_HYPERTENSION>", res.MatchedIndication)
	}
	if res.MatchedPatientIndication != "<EXAMPLE_INDICATION_HYPERTENSION>" {
		t.Fatalf("MatchedPatientIndication: want %q, got %q",
			"<EXAMPLE_INDICATION_HYPERTENSION>", res.MatchedPatientIndication)
	}
	if len(res.MissingIndications) != 0 {
		t.Fatalf("MissingIndications: want empty, got %v", res.MissingIndications)
	}
	if len(res.SharedTags) != 0 {
		t.Fatalf("SharedTags: want empty for exact match, got %v", res.SharedTags)
	}
}

// TestIndicationMatch_ExactWithCaseAndWhitespace verifies that the
// matcher's case + whitespace normalisation is sufficient to bridge
// the "高血压" vs "  高血压  " gap that 省目录 vs 院内药事目录 often
// produces.  This is a sub-case of the exact-match requirement and
// is asserted by the same code path.
func TestIndicationMatch_ExactWithCaseAndWhitespace(t *testing.T) {
	tbl := makeTestIndicationTagTable()
	res := IndicationMatch(
		[]string{"  <EXAMPLE_INDICATION_HYPERTENSION>  "},
		[]string{"<example_indication_hypertension>"},
		tbl,
	)
	if res.Type != MatchExact {
		t.Fatalf("type: want %q, got %q (case/whitespace normalisation failed)",
			MatchExact, res.Type)
	}
	if res.Score != 1.0 {
		t.Fatalf("score: want 1.0, got %v", res.Score)
	}
	if len(res.MissingIndications) != 0 {
		t.Fatalf("MissingIndications: want empty, got %v", res.MissingIndications)
	}
}

// TestIndicationMatch_ExactWithMultipleRuleIndications verifies that
// the matcher reports the unmatched rule indications in
// MissingIndications even when at least one rule indication matched
// exactly.  This is the "some-rule-satisfied / some-not" case the
// 缺失归因 logic is built for.
func TestIndicationMatch_ExactWithMultipleRuleIndications(t *testing.T) {
	tbl := makeTestIndicationTagTable()
	res := IndicationMatch(
		[]string{"<EXAMPLE_INDICATION_HYPERTENSION>"},
		[]string{
			"<EXAMPLE_INDICATION_HYPERTENSION>",
			"<EXAMPLE_INDICATION_DIABETES_T2>",
		},
		tbl,
	)
	if res.Type != MatchExact {
		t.Fatalf("type: want %q, got %q", MatchExact, res.Type)
	}
	if !reflect.DeepEqual(res.MissingIndications, []string{"<EXAMPLE_INDICATION_DIABETES_T2>"}) {
		t.Fatalf("MissingIndications: want [DIABETES_T2], got %v", res.MissingIndications)
	}
}

// ---------------------------------------------------------------------------
// Case 2 — 子串匹配
// ---------------------------------------------------------------------------

func TestIndicationMatch_Substring(t *testing.T) {
	// Rule requires the short form
	//   <EXAMPLE_INDICATION_HYPERTENSION>
	// patient is diagnosed with the longer form
	//   <EXAMPLE_INDICATION_HYPERTENSION>_DISEASE
	// which contains the rule's text as a contiguous prefix
	// substring.  The matcher must fall through to MatchSubstring
	// with Score=0.85 and capture the longer patient-side indication
	// in MatchedPatientIndication.
	//
	// The placeholder scheme uses <NAME> as a terminator so the rule
	// text appears verbatim inside the patient text (rather than
	// the awkward "<X>Y" vs "<XY>" collision that earlier drafts
	// tripped over).
	tbl := makeTestIndicationTagTable()
	tbl.byIndication["<example_indication_hypertension>_disease"] = []string{
		"<TAG_HYPERTENSION>", "<TAG_CARDIOVASCULAR>", "<TAG_CHRONIC>",
	}

	res := IndicationMatch(
		[]string{"<EXAMPLE_INDICATION_HYPERTENSION>_DISEASE"},
		[]string{"<EXAMPLE_INDICATION_HYPERTENSION>"},
		tbl,
	)
	if res.Type != MatchSubstring {
		t.Fatalf("type: want %q, got %q (score=%v, missing=%v)",
			MatchSubstring, res.Type, res.Score, res.MissingIndications)
	}
	if res.Score != 0.85 {
		t.Fatalf("score: want 0.85, got %v", res.Score)
	}
	if res.MatchedIndication != "<EXAMPLE_INDICATION_HYPERTENSION>" {
		t.Fatalf("MatchedIndication: want the short rule form, got %q",
			res.MatchedIndication)
	}
	if res.MatchedPatientIndication != "<EXAMPLE_INDICATION_HYPERTENSION>_DISEASE" {
		t.Fatalf("MatchedPatientIndication: want the long patient form, got %q",
			res.MatchedPatientIndication)
	}
	if len(res.MissingIndications) != 0 {
		t.Fatalf("MissingIndications: want empty, got %v", res.MissingIndications)
	}
}

// TestIndicationMatch_SubstringWithMissingRules verifies the
// substring-mode 缺失归因 path: rule side carries two indications, the
// patient matches one via substring, the other is reported in
// MissingIndications.
func TestIndicationMatch_SubstringWithMissingRules(t *testing.T) {
	tbl := makeTestIndicationTagTable()
	tbl.byIndication["<example_indication_hypertension>_disease"] = []string{
		"<TAG_HYPERTENSION>", "<TAG_CARDIOVASCULAR>", "<TAG_CHRONIC>",
	}

	res := IndicationMatch(
		[]string{"<EXAMPLE_INDICATION_HYPERTENSION>_DISEASE"},
		[]string{
			"<EXAMPLE_INDICATION_HYPERTENSION>",
			"<EXAMPLE_INDICATION_DIABETES_T2>",
		},
		tbl,
	)
	if res.Type != MatchSubstring {
		t.Fatalf("type: want %q, got %q", MatchSubstring, res.Type)
	}
	if !reflect.DeepEqual(res.MissingIndications, []string{"<EXAMPLE_INDICATION_DIABETES_T2>"}) {
		t.Fatalf("MissingIndications: want [DIABETES_T2], got %v", res.MissingIndications)
	}
}

// ---------------------------------------------------------------------------
// Case 3 — 标签匹配
// ---------------------------------------------------------------------------

func TestIndicationMatch_Tag(t *testing.T) {
	// Neither side is a substring of the other.  The rule requires
	// <EXAMPLE_INDICATION_CHF>; the patient is diagnosed with
	// <EXAMPLE_INDICATION_ATRIAL_FIB>.  Both share the
	// <TAG_CARDIOVASCULAR> tag (plus rule has <TAG_HEART_FAILURE> +
	// <TAG_CHRONIC>; patient has <TAG_ANTICOAGULATION> +
	// <TAG_CARDIOVASCULAR>).  Only <TAG_CARDIOVASCULAR> intersects.
	// The matcher must return MatchTag with Score=0.7 and SharedTags
	// containing exactly that one tag.
	tbl := makeTestIndicationTagTable()
	res := IndicationMatch(
		[]string{"<EXAMPLE_INDICATION_ATRIAL_FIB>"},
		[]string{"<EXAMPLE_INDICATION_CHF>"},
		tbl,
	)
	if res.Type != MatchTag {
		t.Fatalf("type: want %q, got %q (score=%v, shared=%v)",
			MatchTag, res.Type, res.Score, res.SharedTags)
	}
	if res.Score != 0.7 {
		t.Fatalf("score: want 0.7, got %v", res.Score)
	}
	if res.MatchedIndication != "<EXAMPLE_INDICATION_CHF>" {
		t.Fatalf("MatchedIndication: want %q, got %q",
			"<EXAMPLE_INDICATION_CHF>", res.MatchedIndication)
	}
	if !reflect.DeepEqual(res.SharedTags, []string{"<TAG_CARDIOVASCULAR>"}) {
		t.Fatalf("SharedTags: want [<TAG_CARDIOVASCULAR>], got %v", res.SharedTags)
	}
	// Note: SharedTags preserves the patient-side iteration order; the
	// <TAG_CARDIOVASCULAR> entry was inserted in the order
	//   rule  : [<TAG_HEART_FAILURE>, <TAG_CARDIOVASCULAR>, <TAG_CHRONIC>]
	//   patient: [<TAG_ANTICOAGULATION>, <TAG_CARDIOVASCULAR>]
	// and the matcher intersects by patient-side walk, so the result
	// is the canonical one-tag list.  This invariant is checked
	// explicitly here so future refactors do not silently flip the
	// ordering or add phantom tags.
	if len(res.MissingIndications) != 0 {
		t.Fatalf("MissingIndications: want empty (the rule's only indication matched via tag), got %v",
			res.MissingIndications)
	}
}

// TestIndicationMatch_TagFallsBackToNoneWhenNoTagTable verifies the
// safety net: with a nil tag table, tag-mode matching is skipped and
// unmatched cases fall straight through to MatchNone.
func TestIndicationMatch_TagFallsBackToNoneWhenNoTagTable(t *testing.T) {
	res := IndicationMatch(
		[]string{"<EXAMPLE_INDICATION_ATRIAL_FIB>"},
		[]string{"<EXAMPLE_INDICATION_CHF>"},
		nil, // no tag table
	)
	if res.Type != MatchNone {
		t.Fatalf("type: want %q, got %q", MatchNone, res.Type)
	}
	if !reflect.DeepEqual(res.MissingIndications, []string{"<EXAMPLE_INDICATION_CHF>"}) {
		t.Fatalf("MissingIndications: want [<EXAMPLE_INDICATION_CHF>], got %v", res.MissingIndications)
	}
}

// TestIndicationMatch_TagFallsBackToNoneWhenNoTagHits verifies the
// case where the table is present but neither side has any shared
// tag.  The matcher must return MatchNone with the full rule-side
// list in MissingIndications.
func TestIndicationMatch_TagFallsBackToNoneWhenNoTagHits(t *testing.T) {
	tbl := makeTestIndicationTagTable()
	// Patient indication <EXAMPLE_INDICATION_DIALYSIS> is in the
	// table but its tags (<TAG_RENAL>, <TAG_CHRONIC>) do not overlap
	// with rule indication <EXAMPLE_INDICATION_ATRIAL_FIB>'s tags
	// (<TAG_ANTICOAGULATION>, <TAG_CARDIOVASCULAR>).
	res := IndicationMatch(
		[]string{"<EXAMPLE_INDICATION_DIALYSIS>"},
		[]string{"<EXAMPLE_INDICATION_ATRIAL_FIB>"},
		tbl,
	)
	if res.Type != MatchNone {
		t.Fatalf("type: want %q, got %q", MatchNone, res.Type)
	}
	if !reflect.DeepEqual(res.MissingIndications, []string{"<EXAMPLE_INDICATION_ATRIAL_FIB>"}) {
		t.Fatalf("MissingIndications: want [<EXAMPLE_INDICATION_ATRIAL_FIB>], got %v", res.MissingIndications)
	}
}

// ---------------------------------------------------------------------------
// Case 4 — 缺失归因
// ---------------------------------------------------------------------------

func TestIndicationMatch_None_NoOverlap(t *testing.T) {
	// No exact, substring, or tag match; the matcher must return
	// MatchNone with Score=0.0 and MissingIndications listing every
	// rule-side indication verbatim.  This is the "限适应症未满足"
	// path the priority state machine (task 6) keys off of.
	tbl := makeTestIndicationTagTable()
	res := IndicationMatch(
		[]string{"<EXAMPLE_INDICATION_DIALYSIS>"},
		[]string{
			"<EXAMPLE_INDICATION_PNEUMONIA>",
			"<EXAMPLE_INDICATION_ATRIAL_FIB>",
		},
		tbl,
	)
	if res.Type != MatchNone {
		t.Fatalf("type: want %q, got %q", MatchNone, res.Type)
	}
	if res.Score != 0.0 {
		t.Fatalf("score: want 0.0, got %v", res.Score)
	}
	if !reflect.DeepEqual(res.MissingIndications, []string{
		"<EXAMPLE_INDICATION_PNEUMONIA>",
		"<EXAMPLE_INDICATION_ATRIAL_FIB>",
	}) {
		t.Fatalf("MissingIndications: want both rule indications, got %v", res.MissingIndications)
	}
}

// TestIndicationMatch_None_EmptyPatientIndications verifies the
// short-circuit path: an empty patient-side list cannot satisfy any
// rule indication, so the matcher must return MatchNone with the
// full rule-side list in MissingIndications and NOT panic.
func TestIndicationMatch_None_EmptyPatientIndications(t *testing.T) {
	tbl := makeTestIndicationTagTable()
	res := IndicationMatch(
		nil,
		[]string{"<EXAMPLE_INDICATION_HYPERTENSION>"},
		tbl,
	)
	if res.Type != MatchNone {
		t.Fatalf("type: want %q, got %q", MatchNone, res.Type)
	}
	if res.Score != 0.0 {
		t.Fatalf("score: want 0.0, got %v", res.Score)
	}
	if !reflect.DeepEqual(res.MissingIndications, []string{"<EXAMPLE_INDICATION_HYPERTENSION>"}) {
		t.Fatalf("MissingIndications: want [<EXAMPLE_INDICATION_HYPERTENSION>], got %v",
			res.MissingIndications)
	}
}

// TestIndicationMatch_None_EmptyRuleIndications verifies the
// "vacuous satisfaction" path: an empty rule-side list means
// "不限适应症", so the matcher must return MatchNone with
// Score=0.0 AND an empty MissingIndications slice.  Task 6's
// priority state machine reads Type=MatchNone + empty
// MissingIndications as the green light to skip the "限适应症"
// branch entirely.
func TestIndicationMatch_None_EmptyRuleIndications(t *testing.T) {
	tbl := makeTestIndicationTagTable()
	res := IndicationMatch(
		[]string{"<EXAMPLE_INDICATION_HYPERTENSION>"},
		nil,
		tbl,
	)
	if res.Type != MatchNone {
		t.Fatalf("type: want %q, got %q", MatchNone, res.Type)
	}
	if res.Score != 0.0 {
		t.Fatalf("score: want 0.0, got %v", res.Score)
	}
	if len(res.MissingIndications) != 0 {
		t.Fatalf("MissingIndications: want empty (vacuous satisfaction), got %v",
			res.MissingIndications)
	}
}

// ---------------------------------------------------------------------------
// Enum / structural smoke tests
// ---------------------------------------------------------------------------

func TestAllMatchTypes(t *testing.T) {
	got := AllMatchTypes()
	want := []MatchType{MatchExact, MatchSubstring, MatchTag, MatchNone}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AllMatchTypes: want %v, got %v", want, got)
	}
	for _, mt := range got {
		if !IsValidMatchType(mt) {
			t.Fatalf("IsValidMatchType(%q): want true, got false", mt)
		}
	}
	if IsValidMatchType("bogus") {
		t.Fatalf("IsValidMatchType(bogus): want false, got true")
	}
}

func TestLoadIndicationTagsFromYAML(t *testing.T) {
	// Smoke test the YAML loader against the committed fixture.
	// Confirms the 12-row fixture is well-formed and produces a
	// non-empty table.
	tbl, err := LoadIndicationTags(filepath.Join("..", "..", "samples", "indication_tags.yaml"))
	if err != nil {
		t.Fatalf("LoadIndicationTags: %v", err)
	}
	if tbl == nil {
		t.Fatal("LoadIndicationTags: nil table")
	}
	if got := len(tbl.byIndication); got < 10 {
		t.Fatalf("indication_tags.yaml row count: want ≥10, got %d", got)
	}
	// Spot-check: hypertension row resolves to the chronic tag.
	tags := tbl.Lookup("<EXAMPLE_INDICATION_HYPERTENSION>")
	if len(tags) == 0 {
		t.Fatal("Lookup(<EXAMPLE_INDICATION_HYPERTENSION>): want tags, got empty")
	}
	hasChronic := false
	for _, tg := range tags {
		if tg == "<TAG_CHRONIC>" {
			hasChronic = true
			break
		}
	}
	if !hasChronic {
		t.Fatalf("Lookup(<EXAMPLE_INDICATION_HYPERTENSION>) tags: want to include <TAG_CHRONIC>, got %v", tags)
	}
}

func TestLoadIndicationTagsErrorsOnEmptyPath(t *testing.T) {
	if _, err := LoadIndicationTags(""); err == nil {
		t.Fatal("LoadIndicationTags(\"\"): want error, got nil")
	}
}
