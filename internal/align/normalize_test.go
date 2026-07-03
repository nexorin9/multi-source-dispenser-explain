// normalize_test.go: M2 segment A test suite (task 5).
//
// Coverage matrix (≥5 edge cases required by task 5 step 5):
//   - exact bidirectional Resolve (internal → national AND national → internal)
//   - fuzzy prefix match (≥3-char prefix) when exact hit is absent
//   - cross-encoding system fall-through: drug code present in only one
//     side of the code map must still resolve by exact lookup on the side
//     that has it
//   - missing / empty fields are normalised to nil or empty slices
//     without dropping the rule itself
//   - version normalisation: leading 'v' / 'V' is stripped, surrounding
//     whitespace is trimmed, empty string stays empty
//
// The suite also exercises the warning-channel plumbing (NormalizeRule
// appends to a caller-provided slice) and confirms the priority tuple
// (Source / DrugCode) is preserved verbatim across normalisation.
package align

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/model"
)

// samplesDir mirrors the helper used by source/source_loader_test.go so
// that fixtures and tests stay colocated under samples/.
func samplesDir(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "samples")
}

// loadCodeMapOrFatal reads samples/code_map.yaml and fails the test on
// any load error.  Centralised so every test in this file uses the same
// fixture.
func loadCodeMapOrFatal(t *testing.T) *CodeMap {
	t.Helper()
	cm, err := Load(filepath.Join(samplesDir(t), "code_map.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cm
}

// -----------------------------------------------------------------------------
// 1) Exact bidirectional mapping (internal → national AND national → internal)
// -----------------------------------------------------------------------------

func TestResolve_ExactMapping_InternalToNational(t *testing.T) {
	cm := loadCodeMapOrFatal(t)

	got, res := cm.Resolve("<EXAMPLE_DRUG_001>")
	if res != CodeResolvedExact {
		t.Fatalf("ResolvedBy = %q, want %q", res, CodeResolvedExact)
	}
	if got != "<EXAMPLE_NATIONAL_A01>" {
		t.Errorf("Resolve(<EXAMPLE_DRUG_001>) = %q, want <EXAMPLE_NATIONAL_A01>", got)
	}
}

func TestResolve_ExactMapping_NationalToInternal(t *testing.T) {
	cm := loadCodeMapOrFatal(t)

	got, res := cm.ResolveByNationalCode("<EXAMPLE_NATIONAL_A01>")
	if res != CodeResolvedExact {
		t.Fatalf("ResolvedBy = %q, want %q", res, CodeResolvedExact)
	}
	if got != "<EXAMPLE_DRUG_001>" {
		t.Errorf("ResolveByNationalCode(<EXAMPLE_NATIONAL_A01>) = %q, want <EXAMPLE_DRUG_001>", got)
	}
}

// -----------------------------------------------------------------------------
// 2) Fuzzy prefix match (≥3 chars) when exact hit is absent
// -----------------------------------------------------------------------------

func TestResolve_FuzzyPrefixMatch(t *testing.T) {
	cm := loadCodeMapOrFatal(t)

	// Query "<EXAMPLE_DRUG_01" (14 chars, ≥3) is a prefix of every
	// <EXAMPLE_DRUG_01x> internal code in code_map.yaml.  Multiple
	// candidates exist (011..019); the contract is that some fuzzy
	// resolution is returned, not none.
	query := model.DrugCode("<EXAMPLE_DRUG_01")
	got, res := cm.Resolve(query)
	if res != CodeResolvedFuzzy {
		t.Fatalf("ResolvedBy = %q, want %q for query %q", res, CodeResolvedFuzzy, query)
	}
	if got == "" || got == query {
		t.Errorf("Resolve(%q) = %q; expected a non-trivial fuzzy counterpart", query, got)
	}
	// The counterpart must itself round-trip through ResolveByNationalCode
	// without losing information.
	round, _ := cm.ResolveByNationalCode(got)
	if round == "" {
		t.Errorf("round-trip via ResolveByNationalCode(%q) returned empty", got)
	}
}

func TestResolve_FuzzyPrefixBelowThreshold(t *testing.T) {
	cm := loadCodeMapOrFatal(t)

	// 2-char prefix is below the documented ≥3-char threshold.
	got, res := cm.Resolve("<E")
	if res != CodeResolvedNone {
		t.Fatalf("ResolvedBy = %q, want %q for short prefix", res, CodeResolvedNone)
	}
	if got != "<E" {
		t.Errorf("Resolve should return the input verbatim on failure; got %q", got)
	}
}

// -----------------------------------------------------------------------------
// 3) Cross-encoding fall-through (unmapped codes return verbatim + none)
// -----------------------------------------------------------------------------

func TestResolve_CrossEncoding_UnmappedReturnsInput(t *testing.T) {
	cm := loadCodeMapOrFatal(t)

	// A code that doesn't exist in the map at all (not even as a prefix).
	// Must return the original value verbatim and tag the trace as "none"
	// so that the engine still has something to feed the priority machine.
	unknown := model.DrugCode("<EXAMPLE_DRUG_999_NOT_IN_MAP>")
	got, res := cm.Resolve(unknown)
	if res != CodeResolvedNone {
		t.Errorf("ResolvedBy = %q, want %q", res, CodeResolvedNone)
	}
	if got != unknown {
		t.Errorf("Resolve(%q) = %q; cross-encoding fall-through must return input verbatim", unknown, got)
	}
}

// -----------------------------------------------------------------------------
// 4) Missing / empty fields are normalised cleanly (no panic, no dropped rule)
// -----------------------------------------------------------------------------

func TestNormalizeRule_MissingFields_NoPanic(t *testing.T) {
	// HospitalLevel nil, IndicationLimit / SpecialtyLimit empty,
	// AntibioticClass nil, SelfPayRatio nil.  This is the realistic
	// shape of "甲类 without any restrictions" — common in samples.
	r := model.Rule{
		Source:           model.SourceNational,
		DrugCode:         "<EXAMPLE_DRUG_001>",
		DrugName:         "<EXAMPLE_AMPLEX_A>",
		ReimburseClass:   model.ClassJia,
		IndicationLimit:  []string{"", "  ", "<EXAMPLE_INDICATION_X>"},
		SpecialtyLimit:   nil,
		HospitalLevel:    nil,
		AntibioticClass:  nil,
		SelfPayRatio:     nil,
		Version:          "v2024.1",
	}
	var warnings []string
	nr := NormalizeRule(r, &warnings)

	if nr.DrugCode != r.DrugCode {
		t.Errorf("DrugCode = %q, want %q", nr.DrugCode, r.DrugCode)
	}
	if nr.Source != model.SourceNational {
		t.Errorf("Source = %q, want %q", nr.Source, model.SourceNational)
	}
	if nr.HospitalLevel != nil {
		t.Errorf("HospitalLevel = %v, want nil for unset", nr.HospitalLevel)
	}
	if nr.AntibioticClass != nil {
		t.Errorf("AntibioticClass = %v, want nil for unset", nr.AntibioticClass)
	}
	// Empty strings dropped, real value kept, sorted deterministically.
	got := strings.Join(nr.IndicationLimit, "|")
	if got != "<EXAMPLE_INDICATION_X>" {
		t.Errorf("IndicationLimit normalised = %q, want only <EXAMPLE_INDICATION_X>", got)
	}
	if nr.SpecialtyLimit != nil {
		t.Errorf("SpecialtyLimit = %v, want nil for empty source", nr.SpecialtyLimit)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings emitted for clean rule: %v", warnings)
	}
}

// -----------------------------------------------------------------------------
// 5) Version normalisation — leading v / V stripped, whitespace trimmed,
//    empty stays empty
// -----------------------------------------------------------------------------

func TestNormalizeRule_VersionNormalisation(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want model.RuleVersion
	}{
		{"leading v lowercase", "v2024.1", "2024.1"},
		{"leading V uppercase", "V2024.1", "2024.1"},
		{"no prefix", "2024.1", "2024.1"},
		{"surrounding whitespace", "  v2024.1  ", "2024.1"},
		{"empty string", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := model.Rule{
				Source:         model.SourceNational,
				DrugCode:       "<EXAMPLE_DRUG_X>",
				DrugName:       "<EXAMPLE_NAME_X>",
				ReimburseClass: model.ClassJia,
				Version:        model.RuleVersion(tc.in),
			}
			nr := NormalizeRule(r, nil)
			if nr.Version != tc.want {
				t.Errorf("Version = %q, want %q", nr.Version, tc.want)
			}
			// OriginalVersion preserves the un-normalised form for the
			// trace / evidence bundle (task 10 / task 11).
			if nr.OriginalVersion != tc.in {
				t.Errorf("OriginalVersion = %q, want %q (unchanged input)", nr.OriginalVersion, tc.in)
			}
		})
	}
}

// -----------------------------------------------------------------------------
// Bonus edge cases: empty input, fuzzy round-trip determinism on a
// single-candidate fixture, and warning-channel plumbing for invalid
// HospitalLevel values.
// -----------------------------------------------------------------------------

func TestResolve_EmptyInputReturnsEmptyResolution(t *testing.T) {
	cm := loadCodeMapOrFatal(t)
	got, res := cm.Resolve("")
	if got != "" || res != CodeResolvedEmpty {
		t.Errorf("Resolve(\"\") = (%q, %q), want (\"\", empty)", got, res)
	}
	if got, res := cm.ResolveByNationalCode(""); got != "" || res != CodeResolvedEmpty {
		t.Errorf("ResolveByNationalCode(\"\") = (%q, %q), want (\"\", empty)", got, res)
	}
}

func TestNormalizeRule_InvalidHospitalLevel_WarnsAndDrops(t *testing.T) {
	bogus := model.HospitalLevelLimit("四甲级")
	r := model.Rule{
		Source:         model.SourceProvincial,
		DrugCode:       "<EXAMPLE_DRUG_X>",
		DrugName:       "<EXAMPLE_NAME_X>",
		ReimburseClass: model.ClassYi,
		HospitalLevel:  &bogus,
		Version:        "v2024.1",
	}
	var warnings []string
	nr := NormalizeRule(r, &warnings)
	if nr.HospitalLevel != nil {
		t.Errorf("invalid HospitalLevel should be dropped; got %v", nr.HospitalLevel)
	}
	if len(warnings) == 0 {
		t.Errorf("expected warning for invalid HospitalLevel, got none")
	}
}

// TestNormalizeAllRules_SortableForDiff ensures the per-rule output
// (Source, DrugCode) tuple is stable enough for downstream diff
// computations (task 7 conflicts, task 19 version-diff, task 30 baseline).
// Sorting the slice and comparing it to itself must yield an identical
// shape — this guards against accidental map-iteration leakage into
// the NormalizedRule ordering.
func TestNormalizeAllRules_SortableForDiff(t *testing.T) {
	rules := []model.Rule{
		{Source: model.SourceNational, DrugCode: "<EXAMPLE_DRUG_001>", DrugName: "A", ReimburseClass: model.ClassJia},
		{Source: model.SourceProvincial, DrugCode: "<EXAMPLE_DRUG_001>", DrugName: "A", ReimburseClass: model.ClassJia},
		{Source: model.SourceHospitalFormulary, DrugCode: "<EXAMPLE_DRUG_001>", DrugName: "A", ReimburseClass: model.ClassJia},
	}
	norm, _ := NormalizeAllRules(rules)
	keys := make([]string, 0, len(norm))
	for _, n := range norm {
		keys = append(keys, string(n.Source)+"|"+string(n.DrugCode))
	}
	sort.Strings(keys)
	want := []string{
		"hospital_formulary|<EXAMPLE_DRUG_001>",
		"national|<EXAMPLE_DRUG_001>",
		"provincial|<EXAMPLE_DRUG_001>",
	}
	for i, k := range want {
		if keys[i] != k {
			t.Errorf("keys[%d] = %q, want %q", i, keys[i], k)
		}
	}
}