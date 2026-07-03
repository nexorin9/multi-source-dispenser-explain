// conflict_detail.go: M2 字段级冲突详情报告（task 20 — deep-dive F）。
//
// Conflicts() in task 7 emits one Conflict record per disagreeing
// (drug, field, source-pair) triple — useful for the audit trail, but
// not ideal for the UI / CLI surface, which wants a "field-level
// comparison table" view: for each contested field, show every source's
// value and version in one row.
//
// ConflictDetail() aggregates all per-pair Conflict records for one
// drug into a list of FieldConflict records.  Each FieldConflict
// carries:
//
//   - Field                  — which field is contested
//   - ValuesBySource         — each participating source's value of the
//                              field (stringified; nil/missing render
//                              as "")
//   - VersionsBySource       — the rule version each source provides
//                              (so the UI can show "province v2024.Q1
//                              vs national v2024.1 disagree")
//   - IsCritical             — propagated from the per-pair Conflict
//                              (any critical pair ⇒ the field report
//                              is critical)
//
// drugCode selects which drug to inspect; pass "" to inspect every
// drug and get one big flat list (the CLI's baseline-dump mode).
//
// This module is pure: it does not write to disk and does not call into
// the priority state machine.  The output is suitable for direct
// json.Marshal into the audit JSON / 飞检 evidence package (task 35).
package align

import (
	"sort"

	"multi-source-dispenser-explain/internal/model"
)

// FieldConflict is the per-field aggregation of cross-source
// disagreements for a single drug code.  When N≥2 sources provide
// different values for the same Field, every source with a non-empty
// value is recorded in ValuesBySource.
//
// The "missing source" sentinel is rendered as the literal string "" in
// ValuesBySource (so JSON serialisation is unambiguous) and is also
// recorded in VersionsBySource as "" if the source did not provide a
// rule for this drug at all.
type FieldConflict struct {
	DrugCode        model.DrugCode                  `json:"drug_code"         yaml:"drug_code"`
	Field           ConflictField                   `json:"field"             yaml:"field"`
	ValuesBySource  map[model.RuleSource]string     `json:"values_by_source"  yaml:"values_by_source"`
	VersionsBySource map[model.RuleSource]model.RuleVersion `json:"versions_by_source" yaml:"versions_by_source"`
	IsCritical      bool                            `json:"is_critical"       yaml:"is_critical"`
	// SourceCount is the number of sources that contributed a value
	// (used by the UI to render "2/4 sources disagree" badges — not
	// derivable from len(ValuesBySource) alone because that map only
	// has entries for sources that were scanned, not for the four
	// canonical sources).
	SourceCount int `json:"source_count" yaml:"source_count"`
}

// ConflictDetail aggregates the per-source-pair Conflict records from
// task 7's Conflicts() into a per-field report for one drug code.
//
// Behavior:
//   - When drugCode == "" the function emits FieldConflict records for
//     every drug present in rules (with stable ordering by
//     drug_code then field).
//   - When drugCode != "" the function only considers rules whose
//     DrugCode matches verbatim and only emits FieldConflict records
//     for that drug.
//   - Rules with empty DrugCode are ignored (they are stubs from the
//     loader registry and not the subject of field-level comparison).
//   - Fields whose values are unanimous across the matching sources
//     are not emitted.
//   - The output is sorted by (DrugCode, Field) so downstream consumers
//     (audit JSON, evidence package) get byte-stable output across runs.
//
// ConflictDetail is independent of the priority state machine and
// source-field trace generator — it consumes the same NormalizedRule
// slice that Evaluate() (task 28) consumes, and emits JSON that the
// audit trail renders as the "字段冲突源对照表".
func ConflictDetail(rules []NormalizedRule, drugCode string) []FieldConflict {
	if len(rules) == 0 {
		return []FieldConflict{}
	}
	// Build a per-drug index of NormalizedRule (skipping stubs).
	byDrug := make(map[model.DrugCode][]NormalizedRule)
	for _, r := range rules {
		if r.DrugCode == "" {
			continue
		}
		if drugCode != "" && r.DrugCode != model.DrugCode(drugCode) {
			continue
		}
		byDrug[r.DrugCode] = append(byDrug[r.DrugCode], r)
	}
	if len(byDrug) == 0 {
		return []FieldConflict{}
	}
	// Stable drug-code ordering for deterministic output.
	drugCodes := make([]string, 0, len(byDrug))
	for dc := range byDrug {
		drugCodes = append(drugCodes, string(dc))
	}
	sort.Strings(drugCodes)

	var out []FieldConflict
	for _, dc := range drugCodes {
		drugRules := byDrug[model.DrugCode(dc)]
		// Run Conflicts() against this drug's slice and group by field.
		// The two-record Conflict set for the same (drug, field, sourceA)
		// vs (drug, field, sourceB) and (drug, field, sourceB) vs
		// (drug, field, sourceA) (because CompareAllPairs yields both
		// orderings) collapses into one FieldConflict here.
		pairConflicts := Conflicts(drugRules)
		fieldReport := aggregateFieldConflicts(model.DrugCode(dc), drugRules, pairConflicts)
		if len(fieldReport) > 0 {
			out = append(out, fieldReport...)
		}
	}
	if out == nil {
		return []FieldConflict{}
	}
	return out
}

// aggregateFieldConflicts turns the per-pair Conflict slice into the
// per-field FieldConflict list for one drug.  The drug's NormalizedRule
// slice is used to fill in ValuesBySource / VersionsBySource for every
// participating source (including the silent side of a one-nil pair).
func aggregateFieldConflicts(drug model.DrugCode, drugRules []NormalizedRule, pairs []Conflict) []FieldConflict {
	if len(pairs) == 0 {
		return nil
	}
	// Build (field → list of conflicts) — Conflicts() emits one record
	// per disagreeing (field, source-pair) triple, so multi-source
	// disagreements generate ≥2 records under the same Field key.
	byField := make(map[ConflictField][]Conflict)
	for _, c := range pairs {
		byField[c.Field] = append(byField[c.Field], c)
	}
	// Build drug-rule-by-source for fast lookup of silent-side values.
	ruleBySource := make(map[model.RuleSource]NormalizedRule, len(drugRules))
	for _, r := range drugRules {
		ruleBySource[r.Source] = r
	}

	var fields []ConflictField
	for f := range byField {
		fields = append(fields, f)
	}
	sort.Slice(fields, func(i, j int) bool { return string(fields[i]) < string(fields[j]) })

	var out []FieldConflict
	for _, f := range fields {
		// IsCritical is propagated from any pair-conflict for this field.
		critical := false
		for _, p := range byField[f] {
			if p.IsCritical {
				critical = true
				break
			}
		}
		// Per-source value/version come straight from the underlying
		// rules (not from the synthetic ValueA/ValueB strings in
		// Conflicts(), which use "未限" sentinels for nil-vs-non-nil
		// pairs).  nil rule fields render as "" — that matches the
		// JSON contract: "this source did not provide a limit for
		// this field".  Versions are the per-source rule versions.
		values := make(map[model.RuleSource]string)
		versions := make(map[model.RuleSource]model.RuleVersion)
		for src, r := range ruleBySource {
			values[src] = valueForField(f, r)
			versions[src] = r.Version
		}
		out = append(out, FieldConflict{
			DrugCode:         drug,
			Field:            f,
			ValuesBySource:   values,
			VersionsBySource: versions,
			IsCritical:       critical,
			SourceCount:      len(values),
		})
	}
	return out
}

// valueForField returns the stringified value of one field on one rule,
// or "" when the field is nil / missing.  This is used to surface
// "sources that did not participate" (sources that supplied a value
// matching everyone else) in the per-field report.
func valueForField(f ConflictField, r NormalizedRule) string {
	switch f {
	case FieldReimburseClass:
		return string(r.ReimburseClass)
	case FieldHospitalLevel:
		if r.HospitalLevel == nil {
			return ""
		}
		return string(*r.HospitalLevel)
	case FieldIndicationLimit:
		return joinFieldSlice(r.IndicationLimit)
	case FieldSpecialtyLimit:
		return joinFieldSlice(r.SpecialtyLimit)
	case FieldSelfPayRatio:
		if r.SelfPayRatio == nil {
			return ""
		}
		return formatFloat(*r.SelfPayRatio)
	case FieldAntibioticClass:
		if r.AntibioticClass == nil {
			return ""
		}
		return string(*r.AntibioticClass)
	}
	return ""
}
