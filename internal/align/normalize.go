// normalize.go: field-level cross-source normalisation for rules + drugs.
//
// The bidirectional drug-code mapping (CodeMap / Resolve /
// ResolveByNationalCode) has been moved to code_map.go (task 15
// deep-dive segment A).  This file keeps the field-level normalisers
// that consume a CodeMap and emit NormalizedRule / NormalizedDrug:
//
//   - NormalizeRule: one model.Rule → one NormalizedRule with every
//     field validated / canonicalised / dropped when empty.
//   - NormalizeDrug: take a raw drug-code + drug-name, consult the code
//     map, and emit a NormalizedDrug.
//   - NormalizeAllRules: convenience for the engine integration (task 28).
//
// All operations are pure and side-effect-free apart from the warnings
// the normaliser appends to the caller-provided slice (used by the
// engine / trace writer for the verification bundle — task 11).
package align

import (
	"fmt"
	"sort"
	"strings"

	"multi-source-dispenser-explain/internal/model"
)

// ---------------------------------------------------------------------------
// Field normalisation
// ---------------------------------------------------------------------------

// NormalizeRule converts one model.Rule (output of a Loader) into one
// NormalizedRule.  Field-level invariants:
//
//   - HospitalLevel is preserved iff model.IsValidHospitalLevelLimit says so;
//     otherwise it is dropped with a warning.
//   - IndicationLimit / SpecialtyLimit are trimmed, empty strings dropped,
//     resulting slice re-sorted (stable order) so conflict detection
//     (task 7) sees a deterministic shape.
//   - AntibioticClass is preserved only when model.IsValidAntibioticClass
//     accepts it; non-antibiotic sources do not set it.
//   - Version has any leading 'v' / 'V' stripped (matches task 4).
//
// Warnings are appended to a shared slice so the caller (engine or CLI)
// can fan them into logs / trace.
func NormalizeRule(r model.Rule, warnings *[]string) NormalizedRule {
	nr := NormalizedRule{
		Source:          r.Source,
		DrugCode:        r.DrugCode,
		DrugName:        r.DrugName,
		ReimburseClass:  r.ReimburseClass,
		SelfPayRatio:    r.SelfPayRatio,
		Version:         normalizeVersionString(string(r.Version)),
		OriginalVersion: string(r.Version),
	}

	if r.HospitalLevel != nil {
		if model.IsValidHospitalLevelLimit(*r.HospitalLevel) {
			hl := *r.HospitalLevel
			nr.HospitalLevel = &hl
		} else if warnings != nil {
			*warnings = append(*warnings, fmt.Sprintf(
				"normalize: %s/%s hospital_level %q is not a recognised enum value; dropped",
				r.Source, r.DrugCode, *r.HospitalLevel))
		}
	}

	indic := trimAndDropEmpty(r.IndicationLimit)
	if len(indic) > 0 {
		sort.Strings(indic)
		nr.IndicationLimit = indic
	}
	spec := trimAndDropEmpty(r.SpecialtyLimit)
	if len(spec) > 0 {
		sort.Strings(spec)
		nr.SpecialtyLimit = spec
	}

	if r.AntibioticClass != nil {
		if model.IsValidAntibioticClass(*r.AntibioticClass) {
			ac := *r.AntibioticClass
			nr.AntibioticClass = &ac
		} else if warnings != nil {
			*warnings = append(*warnings, fmt.Sprintf(
				"normalize: %s/%s antibiotic_class %q is not a recognised enum value; dropped",
				r.Source, r.DrugCode, *r.AntibioticClass))
		}
	}

	return nr
}

// NormalizeDrug takes a raw drug-code + name, consults the code map, and
// emits a NormalizedDrug.  When the drug code is empty, ErrNormalizeEmptyInput
// is returned so callers can fail fast (CSV importers usually mean a
// truncated row, which we want to surface rather than silently mis-route).
func NormalizeDrug(code model.DrugCode, name model.DrugName, cm *CodeMap) (NormalizedDrug, error) {
	if code == "" {
		return NormalizedDrug{}, ErrNormalizeEmptyInput
	}
	national, resolution := cm.Resolve(code)
	return NormalizedDrug{
		InternalCode: code,
		NationalCode: national,
		Name:         name,
		ResolvedBy:   resolution,
	}, nil
}

// normalizeVersionString is the version-string canonicalisation used by
// the normalize step.  It deliberately strips both 'v' and 'V' prefixes,
// matching source/types.go (task 4).
func normalizeVersionString(v string) model.RuleVersion {
	v = strings.TrimSpace(v)
	if len(v) > 0 && (v[0] == 'v' || v[0] == 'V') {
		return model.RuleVersion(v[1:])
	}
	return model.RuleVersion(v)
}

// NormalizeAllRules is a convenience that runs NormalizeRule across a
// slice of model.Rules and returns the normalised equivalents plus a
// shared warning slice.  Used by the engine integration (task 28).
func NormalizeAllRules(in []model.Rule) ([]NormalizedRule, []string) {
	var warnings []string
	out := make([]NormalizedRule, 0, len(in))
	for _, r := range in {
		out = append(out, NormalizeRule(r, &warnings))
	}
	return out, warnings
}
