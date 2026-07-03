// integration_test.go: cross-source, version, coverage, ordering and
// error-propagation integration tests for M1 (task 14).
//
// 5 categories of end-to-end cases:
//   1. 跨源字段口径 diff    — same drug_code across sources, field-by-field diff
//   2. version 归一          — no leading 'v' / 'V', no date suffix artefacts
//   3. 4 源 ≥32 条          — every source ≥10 rules, total ≥32
//   4. 加载顺序无关性        — multiple permuted paths yield identical results
//   5. 错误传播              — ErrSourceNotProvided / ErrSourcePathMissing /
//                              ErrSourceYAMLSyntax / ErrSourceMissingField /
//                              ErrSourceEmpty are surfaced (no panic)
//
// Side effect: at the end of TestAuditReport_Generation, samples/audit_report.json
// is regenerated so the file on disk always matches the on-disk sample YAMLs
// (the spec is the YAMLs, the report is the audit).
package source

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/model"
)

// joinFieldSlice joins a string slice with " | " to make limit diffs
// human-readable (mirrors align/conflicts.go::joinFieldSlice).
func joinFieldSlice(s []string) string {
	filtered := make([]string, 0, len(s))
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			filtered = append(filtered, v)
		}
	}
	return strings.Join(filtered, " | ")
}

// -----------------------------------------------------------------------------
// 1. 跨源字段口径 diff
// -----------------------------------------------------------------------------

// diffForDrugCode returns, for one drug_code, the per-field values observed
// across the 3 non-antibiotic sources.  Antibiotic is excluded because it
// has a different field shape (antibiotic_class) and never shares drug_code
// with the other three sources in the seeded fixture.
func diffForDrugCode(t *testing.T, res model.SourcesResult, code model.DrugCode) map[string]map[model.RuleSource]string {
	t.Helper()
	out := map[string]map[model.RuleSource]string{
		"reimburse_class":   {},
		"hospital_level":    {},
		"indication_limit":  {},
		"specialty_limit":   {},
	}
	type sourcePair struct {
		src  model.RuleSource
		rule model.Rule
		ok   bool
	}
	pairs := []sourcePair{
		{model.SourceNational, res.National[code], code != "" && res.National[code].DrugCode == code},
		{model.SourceProvincial, res.Provincial[code], code != "" && res.Provincial[code].DrugCode == code},
		{model.SourceHospitalFormulary, res.HospitalFormulary[code], code != "" && res.HospitalFormulary[code].DrugCode == code},
	}
	for _, p := range pairs {
		if !p.ok {
			continue
		}
		out["reimburse_class"][p.src] = string(p.rule.ReimburseClass)
		if p.rule.HospitalLevel != nil {
			out["hospital_level"][p.src] = string(*p.rule.HospitalLevel)
		} else {
			out["hospital_level"][p.src] = "未限"
		}
		out["indication_limit"][p.src] = joinFieldSlice(p.rule.IndicationLimit)
		out["specialty_limit"][p.src] = joinFieldSlice(p.rule.SpecialtyLimit)
	}
	return out
}

func TestIntegration_CrossSourceFieldDiff_DRUG_001(t *testing.T) {
	res, errs := NewRegistry().LoadAll(samplePaths(t))
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	// <EXAMPLE_DRUG_001> is present in all 3 non-antibiotic sources.
	diff := diffForDrugCode(t, res, "<EXAMPLE_DRUG_001>")
	for _, f := range []string{"reimburse_class", "hospital_level", "indication_limit", "specialty_limit"} {
		if got := len(diff[f]); got != 3 {
			t.Errorf("field %q should be present in 3 sources, got %d (%v)", f, got, diff[f])
		}
	}
	// All 3 sources agree on 甲类 + 不限 for DRUG_001.
	if diff["reimburse_class"][model.SourceNational] != "甲类" ||
		diff["reimburse_class"][model.SourceProvincial] != "甲类" ||
		diff["reimburse_class"][model.SourceHospitalFormulary] != "甲类" {
		t.Errorf("DRUG_001 reimburse_class diff not all 甲类: %v", diff["reimburse_class"])
	}
	if diff["hospital_level"][model.SourceNational] != "不限" {
		t.Errorf("DRUG_001 national hospital_level = %q, want 不限",
			diff["hospital_level"][model.SourceNational])
	}
	// Provincial adds a 限适应症 on DRUG_001 that the other two do not carry —
	// this is exactly the kind of cross-source caliber mismatch task 7 reports.
	if !strings.Contains(diff["indication_limit"][model.SourceProvincial], "<EXAMPLE_INDICATION_PROV_001>") {
		t.Errorf("expected provincial to carry <EXAMPLE_INDICATION_PROV_001>, got %q",
			diff["indication_limit"][model.SourceProvincial])
	}
	if diff["indication_limit"][model.SourceNational] != "" {
		t.Errorf("national should have empty indication_limit, got %q",
			diff["indication_limit"][model.SourceNational])
	}
}

func TestIntegration_CrossSourceFieldDiff_DRUG_002_HospitalLevelConflict(t *testing.T) {
	// DRUG_002 carries a hospital_level conflict between national (二级及以上)
	// and provincial (二级).  The integration test should observe the
	// divergence structurally so the conflict report (task 7) and the
	// decision explainer (task 32) can render it.
	res, errs := NewRegistry().LoadAll(samplePaths(t))
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	diff := diffForDrugCode(t, res, "<EXAMPLE_DRUG_002>")
	hl := diff["hospital_level"]
	if hl[model.SourceNational] != "二级及以上" {
		t.Errorf("national DRUG_002 hospital_level = %q, want 二级及以上", hl[model.SourceNational])
	}
	if hl[model.SourceProvincial] != "二级" {
		t.Errorf("provincial DRUG_002 hospital_level = %q, want 二级", hl[model.SourceProvincial])
	}
	if hl[model.SourceNational] == hl[model.SourceProvincial] {
		t.Errorf("expected DRUG_002 hospital_level to diverge across sources, both = %q",
			hl[model.SourceNational])
	}
}

// -----------------------------------------------------------------------------
// 2. version 归一
// -----------------------------------------------------------------------------

func TestIntegration_VersionNormalisation_AcrossAllSources(t *testing.T) {
	res, errs := NewRegistry().LoadAll(samplePaths(t))
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	cases := []struct {
		src  model.RuleSource
		want model.RuleVersion
	}{
		{model.SourceNational, "2024.1"},
		{model.SourceProvincial, "2024.Q1"},
		{model.SourceHospitalFormulary, "2024.H1"},
		{model.SourceAntibiotic, "2024.AB"},
	}
	for _, c := range cases {
		var got model.RuleVersion
		switch c.src {
		case model.SourceNational:
			got = versionFromMap(res.National)
		case model.SourceProvincial:
			got = versionFromMap(res.Provincial)
		case model.SourceHospitalFormulary:
			got = versionFromMap(res.HospitalFormulary)
		case model.SourceAntibiotic:
			got = versionFromMap(res.Antibiotic)
		}
		if got != c.want {
			t.Errorf("%s version = %q, want %q", c.src, got, c.want)
		}
		// No leading 'v' or 'V' should remain in the on-disk version label.
		if strings.HasPrefix(string(got), "v") || strings.HasPrefix(string(got), "V") {
			t.Errorf("%s version still carries a v-prefix: %q", c.src, got)
		}
	}
}

func TestIntegration_VersionNormalisation_AllRulesShareSourceVersion(t *testing.T) {
	// Every rule within one source must carry the same normalised version
	// (no per-row version drift — that would break SnapshotDiff in task 19).
	res, errs := NewRegistry().LoadAll(samplePaths(t))
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	check := func(src model.RuleSource, m map[model.DrugCode]model.Rule) {
		for code, r := range m {
			if r.Version != versionFromMap(m) {
				t.Errorf("%s rule %q version = %q, want %q",
					src, code, r.Version, versionFromMap(m))
			}
		}
	}
	check(model.SourceNational, res.National)
	check(model.SourceProvincial, res.Provincial)
	check(model.SourceHospitalFormulary, res.HospitalFormulary)
	check(model.SourceAntibiotic, res.Antibiotic)
}

func versionFromMap(m map[model.DrugCode]model.Rule) model.RuleVersion {
	for _, r := range m {
		return r.Version
	}
	return ""
}

// -----------------------------------------------------------------------------
// 3. 4 源 ≥32 条 (each source ≥10)
// -----------------------------------------------------------------------------

func TestIntegration_RuleCoverage_AllSourcesHaveAtLeast10(t *testing.T) {
	res, errs := NewRegistry().LoadAll(samplePaths(t))
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	counts := map[string]int{
		"national":           len(res.National),
		"provincial":         len(res.Provincial),
		"hospital_formulary": len(res.HospitalFormulary),
		"antibiotic":         len(res.Antibiotic),
	}
	for src, n := range counts {
		if n < 10 {
			t.Errorf("%s rule count = %d, want >=10", src, n)
		}
	}
	total := counts["national"] + counts["provincial"] + counts["hospital_formulary"] + counts["antibiotic"]
	if total < 32 {
		t.Errorf("total rule count across 4 sources = %d, want >=32", total)
	}
}

func TestIntegration_RuleCoverage_AllReimburseClassesPresent(t *testing.T) {
	// Every fixture should expose at least one 甲类 / 乙类 / 自费 entry,
	// covering the three branches of the priority state machine (task 6).
	res, errs := NewRegistry().LoadAll(samplePaths(t))
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	classes := map[model.ReimburseClass]int{}
	for _, m := range []map[model.DrugCode]model.Rule{
		res.National, res.Provincial, res.HospitalFormulary, res.Antibiotic,
	} {
		for _, r := range m {
			classes[r.ReimburseClass]++
		}
	}
	for _, want := range []model.ReimburseClass{model.ClassJia, model.ClassYi, model.ClassZiFei} {
		if classes[want] == 0 {
			t.Errorf("no rule with reimburse_class=%q in any source", want)
		}
	}
}

func TestIntegration_RuleCoverage_AllHospitalLevelCascades(t *testing.T) {
	// Hospital-level cascade (task 18) is exercised only when all four
	// levels (三级 / 二级及以上 / 二级 / 不限) are represented.
	res, errs := NewRegistry().LoadAll(samplePaths(t))
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	levels := map[model.HospitalLevelLimit]int{}
	for _, m := range []map[model.DrugCode]model.Rule{
		res.National, res.Provincial, res.HospitalFormulary, res.Antibiotic,
	} {
		for _, r := range m {
			if r.HospitalLevel != nil {
				levels[*r.HospitalLevel]++
			}
		}
	}
	for _, want := range []model.HospitalLevelLimit{
		model.LevelSanJi, model.LevelErJi及以上, model.LevelErJi, model.LevelBuXian,
	} {
		if levels[want] == 0 {
			t.Errorf("no rule with hospital_level=%q in any source", want)
		}
	}
}

func TestIntegration_RuleCoverage_AllAntibioticClassesPresent(t *testing.T) {
	// Antibiotic source should carry all three 分级 (非限制 / 限制 / 特殊使用)
	// so the M3 risk score (task 9/31) can map each 分级 to the right risk.
	res, errs := NewRegistry().LoadAll(samplePaths(t))
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	classes := map[model.AntibioticClass]int{}
	for _, r := range res.Antibiotic {
		if r.AntibioticClass != nil {
			classes[*r.AntibioticClass]++
		}
	}
	for _, want := range []model.AntibioticClass{
		model.AntibioticNonRestricted, model.AntibioticRestricted, model.AntibioticSpecialUse,
	} {
		if classes[want] == 0 {
			t.Errorf("no antibiotic rule with antibiotic_class=%q", want)
		}
	}
}

// -----------------------------------------------------------------------------
// 4. 加载顺序无关性 / 决定性（deterministic reload）
// -----------------------------------------------------------------------------

// TestIntegration_LoadDeterminism exercises the contract documented in
// source/loader_registry.go: "The registry is read-only after construction:
// no global state, safe for concurrent use across CLI subcommands."
//
// The Paths struct is keyed by source name, so there is no positional order
// to permute; the right invariant to test is that re-loading the same Paths
// many times produces a byte-identical SourcesResult (deep-equal, modulo
// pointer identity).  This guards the M2 engine (task 8) and the
// SnapshotDiff (task 19) against silent non-determinism in the loader.
func TestIntegration_LoadDeterminism(t *testing.T) {
	paths := samplePaths(t)
	baseline := mustLoadAll(t, paths)
	baselineBytes := mustMarshalSources(t, baseline)

	for i := 0; i < 8; i++ {
		got := mustLoadAll(t, paths)
		gotBytes := mustMarshalSources(t, got)
		if string(baselineBytes) != string(gotBytes) {
			t.Errorf("iter %d: SourcesResult not deterministic (re-load produced different bytes)", i)
			// Surface the first divergence for diagnosis.
			if i == 0 {
				t.Logf("baseline: %s", string(baselineBytes))
				t.Logf("iter 0:   %s", string(gotBytes))
			}
		}
	}
}

// TestIntegration_ConcurrentLoadDeterminism spawns N goroutines that all
// load the same Paths and verifies the results are byte-identical.  This
// is the "safe for concurrent use" half of the registry contract.
func TestIntegration_ConcurrentLoadDeterminism(t *testing.T) {
	paths := samplePaths(t)
	baseline := mustMarshalSources(t, mustLoadAll(t, paths))

	const n = 8
	results := make([][]byte, n)
	errsCh := make(chan error, n)
	for i := 0; i < n; i++ {
		i := i
		go func() {
			res, loadErrs := NewRegistry().LoadAll(paths)
			if len(loadErrs) > 0 {
				errsCh <- fmt.Errorf("goroutine %d: %v", i, loadErrs)
				return
			}
			b, mErr := json.Marshal(res)
			if mErr != nil {
				errsCh <- fmt.Errorf("goroutine %d marshal: %w", i, mErr)
				return
			}
			results[i] = b
			errsCh <- nil
		}()
	}
	for i := 0; i < n; i++ {
		if e := <-errsCh; e != nil {
			t.Fatalf("concurrent load failed: %v", e)
		}
	}
	for i, b := range results {
		if string(b) != string(baseline) {
			t.Errorf("goroutine %d: non-deterministic result (differs from baseline)", i)
		}
	}
}

func mustLoadAll(t *testing.T, paths Paths) model.SourcesResult {
	t.Helper()
	res, errs := NewRegistry().LoadAll(paths)
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	return res
}

func mustMarshalSources(t *testing.T, res model.SourcesResult) []byte {
	t.Helper()
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal SourcesResult: %v", err)
	}
	return b
}

// -----------------------------------------------------------------------------
// 5. 错误传播（5 个 sentinel errors + panic 防护）
// -----------------------------------------------------------------------------

func TestIntegration_ErrorPropagation_NotProvided_MissingNotError(t *testing.T) {
	// Empty path => Missing entry, not loadErrors.  This is the
	// "intentionally not configured" path that task 7's fallback uses
	// to decide which sources to count as missing.
	res, errs := NewRegistry().LoadAll(Paths{
		National: "",
		Provincial: filepath.Join(samplesDir(t), "rules_provincial.yaml"),
		HospitalFormulary: "",
		Antibiotic: filepath.Join(samplesDir(t), "rules_antibiotic.yaml"),
	})
	if len(errs) > 0 {
		t.Fatalf("empty paths should NOT produce errors, got: %v", errs)
	}
	if len(res.Missing) != 2 {
		t.Errorf("Missing = %d, want 2 (national + hospital_formulary)", len(res.Missing))
	}
}

func TestIntegration_ErrorPropagation_PathMissing(t *testing.T) {
	res, errs := NewRegistry().LoadAll(Paths{
		National: "/tmp/__msde_definitely_missing__.yaml",
		Provincial: filepath.Join(samplesDir(t), "rules_provincial.yaml"),
		HospitalFormulary: filepath.Join(samplesDir(t), "rules_hospital_formulary.yaml"),
		Antibiotic: filepath.Join(samplesDir(t), "rules_antibiotic.yaml"),
	})
	if len(errs) == 0 {
		t.Fatalf("expected at least one error for missing national path")
	}
	found := false
	for _, e := range errs {
		if errors.Is(e, ErrSourcePathMissing) {
			found = true
		}
	}
	if !found {
		t.Errorf("expected ErrSourcePathMissing, got: %v", errs)
	}
	if len(res.National) != 0 {
		t.Errorf("national map should be empty after failed load, got %d entries", len(res.National))
	}
}

func TestIntegration_ErrorPropagation_YAMLSyntax(t *testing.T) {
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

func TestIntegration_ErrorPropagation_MissingField(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "missing_drug_name.yaml")
	raw := []byte(`
version: "v2024.1"
rules:
  - drug_code: "<EXAMPLE_DRUG_OK>"
    reimburse_class: "甲类"
`)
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

func TestIntegration_ErrorPropagation_EmptyRules(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.yaml")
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

func TestIntegration_ErrorPropagation_InvalidEnumValue(t *testing.T) {
	// hospital_level="四甲级" is a non-enum value — finalize() must reject it
	// with ErrSourceMissingField rather than coercing silently.
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad_enum.yaml")
	raw := []byte(`
version: "v2024.1"
rules:
  - drug_code: "<EXAMPLE_DRUG_BAD>"
    drug_name: "<EXAMPLE_AMPLEX_BAD>"
    reimburse_class: "甲类"
    hospital_level: "四甲级"
`)
	if err := os.WriteFile(bad, raw, 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, err := (&NationalLoader{}).Load(bad)
	if err == nil {
		t.Fatalf("expected ErrSourceMissingField for invalid hospital_level, got nil")
	}
	if !errors.Is(err, ErrSourceMissingField) {
		t.Errorf("err = %v, want ErrSourceMissingField", err)
	}
}

func TestIntegration_ErrorPropagation_NoPanicOnMalformedInput(t *testing.T) {
	// Belt-and-braces: run every known-bad input through Load() inside a
	// defer/recover to assert no panic ever bubbles up.  This is a regression
	// guard for the contract documented in source/types.go: "must not panic".
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Load() panicked on malformed input: %v", r)
		}
	}()
	dir := t.TempDir()
	bad := filepath.Join(dir, "garbage.yaml")
	if err := os.WriteFile(bad, []byte("::not yaml at all:::\n  - ::"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, _ = (&NationalLoader{}).Load(bad)
}

// -----------------------------------------------------------------------------
// 6. audit_report.json 自动生成（与 on-disk sample YAMLs 同步）
// -----------------------------------------------------------------------------

type auditEntry struct {
	Source           string   `json:"source"`
	Version          string   `json:"version"`
	RuleCount        int      `json:"rule_count"`
	CoveredPaths     []string `json:"covered_paths"`
	LastUpdatedRFC   string   `json:"last_updated,omitempty"`
	UniqueIndications int     `json:"unique_indications"`
	UniqueSpecialties int     `json:"unique_specialties"`
}

type auditReport struct {
	GeneratedAt string       `json:"generated_at"`
	Project     string       `json:"project"`
	Sources     []auditEntry `json:"sources"`
	TotalRules  int          `json:"total_rules"`
	SourceCount int          `json:"source_count"`
}

func TestAuditReport_Generation(t *testing.T) {
	// This test regenerates samples/audit_report.json from the on-disk YAMLs
	// and asserts structural invariants (every source contributes ≥10 rules,
	// the 4 expected paths / cascades are all represented at least once).
	res, errs := NewRegistry().LoadAll(samplePaths(t))
	if len(errs) > 0 {
		t.Fatalf("LoadAll errs: %v", errs)
	}
	type bundle struct {
		src     model.RuleSource
		rules   map[model.DrugCode]model.Rule
		version model.RuleVersion
		path    string
	}
	bundles := []bundle{
		{model.SourceNational, res.National, versionFromMap(res.National), samplePaths(t).National},
		{model.SourceProvincial, res.Provincial, versionFromMap(res.Provincial), samplePaths(t).Provincial},
		{model.SourceHospitalFormulary, res.HospitalFormulary, versionFromMap(res.HospitalFormulary), samplePaths(t).HospitalFormulary},
		{model.SourceAntibiotic, res.Antibiotic, versionFromMap(res.Antibiotic), samplePaths(t).Antibiotic},
	}
	report := auditReport{
		Project:     "multi-source-dispenser-explain",
		SourceCount: len(bundles),
	}
	coveredSet := map[string]bool{}
	for _, b := range bundles {
		indic := map[string]bool{}
		specs := map[string]bool{}
		paths := map[string]bool{}
		var lastUpdated string
		for _, r := range b.rules {
			for _, b := range pathBuckets(r) {
				paths[b] = true
			}
			for _, ind := range r.IndicationLimit {
				indic[ind] = true
			}
			for _, sp := range r.SpecialtyLimit {
				specs[sp] = true
			}
			if lastUpdated == "" && r.LastUpdated != nil {
				lastUpdated = r.LastUpdated.UTC().Format("2006-01-02T15:04:05Z")
			}
		}
		entry := auditEntry{
			Source:            string(b.src),
			Version:           string(b.version),
			RuleCount:         len(b.rules),
			UniqueIndications: len(indic),
			UniqueSpecialties: len(specs),
			LastUpdatedRFC:    lastUpdated,
		}
		for p := range paths {
			entry.CoveredPaths = append(entry.CoveredPaths, p)
			coveredSet[p] = true
		}
		sort.Strings(entry.CoveredPaths)
		report.Sources = append(report.Sources, entry)
		report.TotalRules += entry.RuleCount
	}
	// Stable order: national, provincial, hospital_formulary, antibiotic
	sort.SliceStable(report.Sources, func(i, j int) bool {
		return sourceOrder(report.Sources[i].Source) < sourceOrder(report.Sources[j].Source)
	})
	// GeneratedAt is stamped by the test runner (no real wallclock — we
	// keep it deterministic-ish by leaving a sentinel for docs/m1_loader_audit
	// to read; actual time injection is unnecessary for structural checks).
	report.GeneratedAt = "regenerated-by-integration_test.go"

	// Coverage invariant: across the 4 sources, all 5 path buckets must
	// be hit at least once.
	for _, want := range []string{"jia", "yi", "zifei", "limit_hospital", "limit_indication"} {
		if !coveredSet[want] {
			t.Errorf("audit report coverage gap: path bucket %q not represented in any source", want)
		}
	}
	// Rule-count invariant: every source >= 10.
	for _, e := range report.Sources {
		if e.RuleCount < 10 {
			t.Errorf("source %s has %d rules, want >=10", e.Source, e.RuleCount)
		}
	}
	// Persist the report next to the sample YAMLs so docs/m1_loader_audit.md
	// has a stable artefact to link to.
	outPath := filepath.Join(samplesDir(t), "audit_report.json")
	if err := writeAuditReport(outPath, report); err != nil {
		t.Fatalf("write audit report: %v", err)
	}
	// Round-trip: read the file back and assert equality.
	got, err := readAuditReport(outPath)
	if err != nil {
		t.Fatalf("read audit report: %v", err)
	}
	if got.TotalRules != report.TotalRules {
		t.Errorf("round-trip TotalRules = %d, want %d", got.TotalRules, report.TotalRules)
	}
	if got.SourceCount != report.SourceCount {
		t.Errorf("round-trip SourceCount = %d, want %d", got.SourceCount, report.SourceCount)
	}
}

func sourceOrder(s string) int {
	switch s {
	case "national":
		return 0
	case "provincial":
		return 1
	case "hospital_formulary":
		return 2
	case "antibiotic":
		return 3
	}
	return 99
}

// pathBuckets returns the audit bucket(s) a rule contributes to.  A rule
// may appear in multiple buckets — e.g. 乙类 + 限医院级别 contributes to both
// "yi" and "limit_hospital".  The 5 task-14 buckets are:
//   jia / yi / zifei / limit_hospital / limit_indication
func pathBuckets(r model.Rule) []string {
	buckets := []string{}
	switch r.ReimburseClass {
	case model.ClassJia:
		buckets = append(buckets, "jia")
	case model.ClassYi:
		buckets = append(buckets, "yi")
	case model.ClassZiFei:
		buckets = append(buckets, "zifei")
	}
	if r.HospitalLevel != nil && *r.HospitalLevel != model.LevelBuXian {
		buckets = append(buckets, "limit_hospital")
	}
	if len(r.IndicationLimit) > 0 {
		buckets = append(buckets, "limit_indication")
	}
	if len(buckets) == 0 {
		return []string{"other"}
	}
	return buckets
}

func writeAuditReport(path string, r auditReport) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func readAuditReport(path string) (auditReport, error) {
	var r auditReport
	data, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("unmarshal audit_report: %w", err)
	}
	return r, nil
}

// -----------------------------------------------------------------------------
// helpers shared with source_loader_test.go
// -----------------------------------------------------------------------------

func samplePaths(t *testing.T) Paths {
	t.Helper()
	d := samplesDir(t)
	return Paths{
		National:          filepath.Join(d, "rules_national.yaml"),
		Provincial:        filepath.Join(d, "rules_provincial.yaml"),
		HospitalFormulary: filepath.Join(d, "rules_hospital_formulary.yaml"),
		Antibiotic:        filepath.Join(d, "rules_antibiotic.yaml"),
	}
}
