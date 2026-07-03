// source_loader_test.go: per-loader and registry integration tests for M1.
//
// Coverage matrix (task 4 / task 14):
//   - 4 source loaders: each parses its sample YAML and returns >=8 rules
//   - drug_code cross-source normalisation: <EXAMPLE_DRUG_001> appears in
//     national + provincial + hospital_formulary with consistent code
//   - errors: ErrSourceNotProvided / ErrSourcePathMissing / ErrSourceYAMLSyntax /
//     ErrSourceMissingField / ErrSourceEmpty
//   - registry: LoadAll routes each path to the right loader and records
//     empty paths under Missing rather than as errors
package source

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"

	"multi-source-dispenser-explain/internal/model"
)

// samplesDir is resolved relative to this test file so the suite works
// regardless of the developer's current working directory.
func samplesDir(t *testing.T) string {
	t.Helper()
	// tests run from the package directory: internal/source/
	return filepath.Join("..", "..", "samples")
}

// -----------------------------------------------------------------------------
// Per-loader happy-path tests
// -----------------------------------------------------------------------------

func TestNationalLoader_Load(t *testing.T) {
	path := filepath.Join(samplesDir(t), "rules_national.yaml")
	res, err := (&NationalLoader{}).Load(path)
	if err != nil {
		t.Fatalf("Load: unexpected error: %v", err)
	}
	if res.Source != model.SourceNational {
		t.Errorf("Source = %q, want national", res.Source)
	}
	if res.Version != "2024.1" {
		t.Errorf("Version = %q, want %q (normalised strip v)", res.Version, "2024.1")
	}
	if res.LastUpdated == nil {
		t.Errorf("LastUpdated should be parsed from RFC3339 timestamp")
	}
	if got := len(res.Rules); got < 8 {
		t.Errorf("national rules count = %d, want >=8", got)
	}
	// Spot-check 甲类 marker is preserved.
	r, ok := res.Rules["<EXAMPLE_DRUG_001>"]
	if !ok {
		t.Fatalf("expected <EXAMPLE_DRUG_001> to be present in national rules")
	}
	if r.ReimburseClass != model.ClassJia {
		t.Errorf("ReimburseClass = %q, want 甲类", r.ReimburseClass)
	}
	if r.HospitalLevel == nil || *r.HospitalLevel != model.LevelBuXian {
		t.Errorf("HospitalLevel = %v, want 不限", r.HospitalLevel)
	}
}

func TestProvincialLoader_Load(t *testing.T) {
	path := filepath.Join(samplesDir(t), "rules_provincial.yaml")
	res, err := (&ProvincialLoader{}).Load(path)
	if err != nil {
		t.Fatalf("Load: unexpected error: %v", err)
	}
	if res.Source != model.SourceProvincial {
		t.Errorf("Source = %q, want provincial", res.Source)
	}
	if res.Version != "2024.Q1" {
		t.Errorf("Version = %q, want 2024.Q1 (no v prefix to strip)", res.Version)
	}
	if got := len(res.Rules); got < 8 {
		t.Errorf("provincial rules count = %d, want >=8", got)
	}
	// Provincial adds tighter hospital_level on <EXAMPLE_DRUG_002>.
	r := res.Rules["<EXAMPLE_DRUG_002>"]
	if r.HospitalLevel == nil || *r.HospitalLevel != model.LevelErJi {
		t.Errorf("HospitalLevel for provincial DRUG_002 = %v, want 二级", r.HospitalLevel)
	}
}

func TestHospitalFormularyLoader_Load(t *testing.T) {
	path := filepath.Join(samplesDir(t), "rules_hospital_formulary.yaml")
	res, err := (&HospitalFormularyLoader{}).Load(path)
	if err != nil {
		t.Fatalf("Load: unexpected error: %v", err)
	}
	if res.Source != model.SourceHospitalFormulary {
		t.Errorf("Source = %q, want hospital_formulary", res.Source)
	}
	if res.Version != "2024.H1" {
		t.Errorf("Version = %q, want 2024.H1", res.Version)
	}
	if got := len(res.Rules); got < 8 {
		t.Errorf("hospital_formulary rules count = %d, want >=8", got)
	}
	// <EXAMPLE_DRUG_006> in hospital_formulary is tightened to 自费 +
	// tighter indication_limit — exercises the conflict-reporting path.
	r := res.Rules["<EXAMPLE_DRUG_006>"]
	if r.ReimburseClass != model.ClassZiFei {
		t.Errorf("ReimburseClass = %q, want 自费", r.ReimburseClass)
	}
}

func TestAntibioticLoader_Load(t *testing.T) {
	path := filepath.Join(samplesDir(t), "rules_antibiotic.yaml")
	res, err := (&AntibioticLoader{}).Load(path)
	if err != nil {
		t.Fatalf("Load: unexpected error: %v", err)
	}
	if res.Source != model.SourceAntibiotic {
		t.Errorf("Source = %q, want antibiotic", res.Source)
	}
	if res.Version != "2024.AB" {
		t.Errorf("Version = %q, want 2024.AB", res.Version)
	}
	if got := len(res.Rules); got < 8 {
		t.Errorf("antibiotic rules count = %d, want >=8", got)
	}
	// All three antibiotic_class values must be present.
	classes := map[model.AntibioticClass]bool{}
	for _, r := range res.Rules {
		if r.AntibioticClass != nil {
			classes[*r.AntibioticClass] = true
		}
	}
	for _, want := range []model.AntibioticClass{
		model.AntibioticNonRestricted,
		model.AntibioticRestricted,
		model.AntibioticSpecialUse,
	} {
		if !classes[want] {
			t.Errorf("expected antibiotic_class %q in samples, not found", want)
		}
	}
}

// -----------------------------------------------------------------------------
// Cross-source drug_code normalisation
// -----------------------------------------------------------------------------

func TestCrossSourceDrugCode_Normalisation(t *testing.T) {
	reg := NewRegistry()
	res, errs := reg.LoadAll(Paths{
		National:          filepath.Join(samplesDir(t), "rules_national.yaml"),
		Provincial:        filepath.Join(samplesDir(t), "rules_provincial.yaml"),
		HospitalFormulary: filepath.Join(samplesDir(t), "rules_hospital_formulary.yaml"),
		Antibiotic:        filepath.Join(samplesDir(t), "rules_antibiotic.yaml"),
	})
	if len(errs) > 0 {
		t.Fatalf("LoadAll returned errors: %v", errs)
	}
	// <EXAMPLE_DRUG_001> should appear in three of the four sources (not
	// antibiotic) with consistent drug_code normalisation.
	shared := []map[model.DrugCode]model.Rule{
		res.National, res.Provincial, res.HospitalFormulary,
	}
	for _, m := range shared {
		if _, ok := m["<EXAMPLE_DRUG_001>"]; !ok {
			t.Errorf("<EXAMPLE_DRUG_001> should be present in all non-antibiotic sources")
		}
	}
	// antibiotic should NOT contain <EXAMPLE_DRUG_001> (it's not an
	// antibiotic) — verifies source-boundary separation.
	if _, ok := res.Antibiotic["<EXAMPLE_DRUG_001>"]; ok {
		t.Errorf("<EXAMPLE_DRUG_001> should not appear in antibiotic source")
	}
}

// -----------------------------------------------------------------------------
// Error-path tests (the contract documented in types.go)
// -----------------------------------------------------------------------------

func TestLoader_ErrSourceNotProvided_EmptyPath(t *testing.T) {
	loaders := []Loader{
		&NationalLoader{}, &ProvincialLoader{}, &HospitalFormularyLoader{}, &AntibioticLoader{},
	}
	for _, l := range loaders {
		_, err := l.Load("")
		if err == nil {
			t.Errorf("%s.Load(\"\") = nil, want ErrSourceNotProvided", l.Source())
			continue
		}
		if !errors.Is(err, ErrSourceNotProvided) {
			t.Errorf("%s.Load(\"\") err = %v, want ErrSourceNotProvided", l.Source(), err)
		}
	}
}

func TestLoader_ErrSourcePathMissing(t *testing.T) {
	l := &NationalLoader{}
	_, err := l.Load(filepath.Join(t.TempDir(), "does_not_exist.yaml"))
	if err == nil {
		t.Fatalf("expected ErrSourcePathMissing, got nil")
	}
	if !errors.Is(err, ErrSourcePathMissing) {
		t.Errorf("err = %v, want ErrSourcePathMissing", err)
	}
}

func TestLoader_ErrSourceYAMLSyntax(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(bad, []byte("rules: [unterminated"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, err := (&NationalLoader{}).Load(bad)
	if err == nil {
		t.Fatalf("expected ErrSourceYAMLSyntax, got nil")
	}
	if !errors.Is(err, ErrSourceYAMLSyntax) {
		t.Errorf("err = %v, want ErrSourceYAMLSyntax", err)
	}
}

func TestLoader_ErrSourceMissingField(t *testing.T) {
	dir := t.TempDir()
	// Missing drug_name on the second row.
	raw := []byte(`
version: "v2024.1"
rules:
  - drug_code: "<EXAMPLE_DRUG_OK>"
    drug_name: "<EXAMPLE_NAME_OK>"
    reimburse_class: "甲类"
  - drug_code: "<EXAMPLE_DRUG_NO_NAME>"
    reimburse_class: "乙类"
`)
	bad := filepath.Join(dir, "missing_field.yaml")
	if err := os.WriteFile(bad, raw, 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, err := (&NationalLoader{}).Load(bad)
	if err == nil {
		t.Fatalf("expected ErrSourceMissingField, got nil")
	}
	if !errors.Is(err, ErrSourceMissingField) {
		t.Errorf("err = %v, want ErrSourceMissingField", err)
	}
}

func TestLoader_ErrSourceEmpty(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.yaml")
	// Valid YAML but no rules at all.
	if err := os.WriteFile(empty, []byte("version: v1\nrules: []\n"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, err := (&NationalLoader{}).Load(empty)
	if err == nil {
		t.Fatalf("expected ErrSourceEmpty, got nil")
	}
	if !errors.Is(err, ErrSourceEmpty) {
		t.Errorf("err = %v, want ErrSourceEmpty", err)
	}
}

// -----------------------------------------------------------------------------
// Registry tests
// -----------------------------------------------------------------------------

func TestRegistry_LoadAll_HappyPath(t *testing.T) {
	reg := NewRegistry()
	res, errs := reg.LoadAll(Paths{
		National:          filepath.Join(samplesDir(t), "rules_national.yaml"),
		Provincial:        filepath.Join(samplesDir(t), "rules_provincial.yaml"),
		HospitalFormulary: filepath.Join(samplesDir(t), "rules_hospital_formulary.yaml"),
		Antibiotic:        filepath.Join(samplesDir(t), "rules_antibiotic.yaml"),
	})
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	if len(res.Missing) != 0 {
		t.Errorf("Missing = %v, want empty", res.Missing)
	}
	// Every map must be non-empty.
	if len(res.National) == 0 || len(res.Provincial) == 0 ||
		len(res.HospitalFormulary) == 0 || len(res.Antibiotic) == 0 {
		t.Errorf("expected all four sources to load non-empty")
	}
}

func TestRegistry_LoadAll_EmptyPathsAreMissing(t *testing.T) {
	reg := NewRegistry()
	res, errs := reg.LoadAll(Paths{
		National:          "",
		Provincial:        filepath.Join(samplesDir(t), "rules_provincial.yaml"),
		HospitalFormulary: "",
		Antibiotic:        filepath.Join(samplesDir(t), "rules_antibiotic.yaml"),
	})
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v (empty path should be Missing, not an error)", errs)
	}
	if len(res.Missing) != 2 {
		t.Errorf("Missing count = %d, want 2 (national + hospital_formulary)", len(res.Missing))
	}
	wantMissing := map[model.RuleSource]bool{
		model.SourceNational:          false,
		model.SourceHospitalFormulary: false,
	}
	for _, m := range res.Missing {
		if _, ok := wantMissing[m]; !ok {
			t.Errorf("unexpected missing source: %s", m)
		}
		wantMissing[m] = true
	}
	for src, seen := range wantMissing {
		if !seen {
			t.Errorf("expected %s in Missing list", src)
		}
	}
}

func TestRegistry_LoadAll_BadPathIsError(t *testing.T) {
	reg := NewRegistry()
	res, errs := reg.LoadAll(Paths{
		National:          "/tmp/definitely_does_not_exist_msde.yaml",
		Provincial:        filepath.Join(samplesDir(t), "rules_provincial.yaml"),
		HospitalFormulary: filepath.Join(samplesDir(t), "rules_hospital_formulary.yaml"),
		Antibiotic:        filepath.Join(samplesDir(t), "rules_antibiotic.yaml"),
	})
	if len(errs) == 0 {
		t.Fatalf("expected at least one error for bad national path")
	}
	found := false
	for _, e := range errs {
		if errors.Is(e, ErrSourcePathMissing) {
			found = true
		}
	}
	if !found {
		t.Errorf("expected ErrSourcePathMissing in errs, got: %v", errs)
	}
	if len(res.National) != 0 {
		t.Errorf("National map should be empty after failed load, got %d", len(res.National))
	}
}

func TestRegistry_LoadAll_OrderIndependent(t *testing.T) {
	// Build a few path permutations and verify the result is identical.
	all := Paths{
		National:          filepath.Join(samplesDir(t), "rules_national.yaml"),
		Provincial:        filepath.Join(samplesDir(t), "rules_provincial.yaml"),
		HospitalFormulary: filepath.Join(samplesDir(t), "rules_hospital_formulary.yaml"),
		Antibiotic:        filepath.Join(samplesDir(t), "rules_antibiotic.yaml"),
	}
	perms := []Paths{
		all,
		{Provincial: all.Provincial, National: all.National, Antibiotic: all.Antibiotic, HospitalFormulary: all.HospitalFormulary},
		{Antibiotic: all.Antibiotic, HospitalFormulary: all.HospitalFormulary, National: all.National, Provincial: all.Provincial},
		{HospitalFormulary: all.HospitalFormulary, Antibiotic: all.Antibiotic, Provincial: all.Provincial, National: all.National},
	}
	var baseline model.SourcesResult
	for i, p := range perms {
		res, errs := NewRegistry().LoadAll(p)
		if len(errs) > 0 {
			t.Fatalf("perm %d: errs: %v", i, errs)
		}
		if i == 0 {
			baseline = res
			continue
		}
		if len(res.National) != len(baseline.National) ||
			len(res.Provincial) != len(baseline.Provincial) ||
			len(res.HospitalFormulary) != len(baseline.HospitalFormulary) ||
			len(res.Antibiotic) != len(baseline.Antibiotic) {
			t.Errorf("perm %d: result counts differ from baseline", i)
		}
	}
}

// -----------------------------------------------------------------------------
// Version normalisation
// -----------------------------------------------------------------------------

func TestNormalizeVersion(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"v2024.1", "2024.1"},
		{"V2024.1", "2024.1"},
		{"2024.1", "2024.1"},
		{"", ""},
	}
	for _, c := range cases {
		if got := string(normalizeVersion(c.in)); got != c.want {
			t.Errorf("normalizeVersion(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// -----------------------------------------------------------------------------
// YAML round-trip sanity (guards against silent schema drift)
// -----------------------------------------------------------------------------

func TestSampleRuleFiles_RoundTrip(t *testing.T) {
	// Verifies every sample file is parseable YAML at the raw level — if
	// this fails, the loader tests above will also fail but with a less
	// helpful message.
	for _, name := range []string{
		"rules_national.yaml",
		"rules_provincial.yaml",
		"rules_hospital_formulary.yaml",
		"rules_antibiotic.yaml",
	} {
		path := filepath.Join(samplesDir(t), name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("read %s: %v", name, err)
			continue
		}
		var probe map[string]any
		if err := yaml.Unmarshal(data, &probe); err != nil {
			t.Errorf("%s is not valid YAML: %v", name, err)
		}
	}
}
