// Package align implements the M2 multi-source rule alignment engine.
//
// Task 5 (DrugCode 归一 + 字段归一) ships the first slice of this engine:
//   - CodeMapEntry / CodeMap: bidirectional mapping between 院内码 and
//     国家码, with fuzzy-prefix fallback (≥3 chars) — implemented in
//     code_map.go (task 15 deep-dive A).
//   - NormalizedRule / NormalizedDrug: cross-source field-normalised shapes
//     that downstream stages (priority, conflicts, escalation) consume
//   - NormalizeRule: one rule in → one NormalizedRule out, with field
//     normalisation applied to HospitalLevel / IndicationLimit /
//     SpecialtyLimit / AntibioticClass / Version
//
// All identifiers in samples use <EXAMPLE_*> placeholders (反拟真).  See
// docs/data_contract.md (task 38).
package align

import (
	"errors"
	"strings"

	"multi-source-dispenser-explain/internal/model"
)

// ---------------------------------------------------------------------------
// Normalized cross-source shapes
// ---------------------------------------------------------------------------

// NormalizedDrug is the patient-side view after drug-code normalisation.
//   - InternalCode is the original 院内码 from the dispense record
//   - NationalCode is the resolved 国家码 (may equal InternalCode when the
//     mapping was not found — the engine then proceeds with the internal
//     code as both sides, which is the documented behaviour of the
//     contextual priority state machine)
//   - ResolvedBy captures how the mapping was found (exact / fuzzy / none)
//     for the source_field_trace required by task 10 / task 20
type NormalizedDrug struct {
	InternalCode model.DrugCode `json:"internal_code" yaml:"internal_code"`
	NationalCode model.DrugCode `json:"national_code" yaml:"national_code"`
	Name         model.DrugName `json:"name"          yaml:"name"`
	ResolvedBy   CodeResolution `json:"resolved_by"   yaml:"resolved_by"`
}

// NormalizedRule is the cross-source, field-normalised rule shape produced
// by NormalizeRule.  Every source's Rule (see internal/model) becomes one
// of these; the M2 priority state machine (task 6) consumes the four
// NormalizedRules per drug.
//
// Field normalisation invariants (verified by normalize_test.go):
//   - HospitalLevel is non-nil iff the source provided a valid enum value
//   - IndicationLimit / SpecialtyLimit are trimmed; empty strings dropped;
//     nil treated as empty slice
//   - AntibioticClass is nil for non-antibiotic sources
//   - Version has no leading 'v' / 'V'
//   - IsCritical is a placeholder flag for the conflict-detail report
//     (task 20); NormalizeRule always sets it to false here — task 7's
//     conflicts detector flips it on field conflicts.
type NormalizedRule struct {
	Source          model.RuleSource          `json:"source"             yaml:"source"`
	DrugCode        model.DrugCode            `json:"drug_code"          yaml:"drug_code"`
	DrugName        model.DrugName            `json:"drug_name"          yaml:"drug_name"`
	ReimburseClass  model.ReimburseClass      `json:"reimburse_class"    yaml:"reimburse_class"`
	HospitalLevel   *model.HospitalLevelLimit `json:"hospital_level,omitempty"   yaml:"hospital_level,omitempty"`
	IndicationLimit []string                  `json:"indication_limit,omitempty" yaml:"indication_limit,omitempty"`
	SpecialtyLimit  []string                  `json:"specialty_limit,omitempty"  yaml:"specialty_limit,omitempty"`
	AntibioticClass *model.AntibioticClass    `json:"antibiotic_class,omitempty" yaml:"antibiotic_class,omitempty"`
	SelfPayRatio    *float64                  `json:"self_pay_ratio,omitempty"    yaml:"self_pay_ratio,omitempty"`
	Version         model.RuleVersion         `json:"version"            yaml:"version"`
	OriginalVersion string                    `json:"original_version,omitempty" yaml:"original_version,omitempty"`
	IsCritical      bool                      `json:"is_critical,omitempty"        yaml:"is_critical,omitempty"`
}

// Sentinel errors.  Callers use errors.Is for actionable error messages
// in CLI / verifier (task 12 / task 35).
var (
	ErrNormalizeUnknownDrug = errors.New("align: drug code not present in any of the four sources")
	ErrNormalizeEmptyInput  = errors.New("align: empty drug code cannot be normalised")
)

// normalisation helpers exposed for tests in the same package.

func trimAndDropEmpty(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
