// conflicts.go: M2 cross-source field-level conflict detection (task 7).
//
// Conflicts() groups a slice of NormalizedRule by drug_code and emits one
// Conflict record per (drug, field, source-pair) triple where two
// sources disagree on the same field.  The set of fields covered is
// the three "limit" fields that drive the contextual priority state
// machine (task 6): hospital_level, indication_limit, specialty_limit.
// reimburse_class disagreements are also reported because they directly
// flip the 报销 category, which is the most patient-visible effect.
//
// Each Conflict is annotated with IsCritical=true when the disagreement
// changes a decision path or risk level — the audit trail (task 20)
// uses this flag to colour the per-source conflict table.
//
// This module is pure: it does not touch the priority state machine
// (the cascade already detected 适应症口径 conflict as a side effect of
// state 6).  Conflict records emitted here are suitable for offline
// re-analysis (e.g. feeding the priority matrix in task 24).
package align

import (
	"sort"
	"strings"

	"multi-source-dispenser-explain/internal/model"
)

// ConflictField enumerates the field names that Conflicts() can flag.
// The string values are part of the public surface (consumed by the
// conflict-detail report in task 20, the audit JSON, and the verifier
// in task 35).
type ConflictField string

const (
	FieldReimburseClass   ConflictField = "reimburse_class"
	FieldHospitalLevel    ConflictField = "hospital_level"
	FieldIndicationLimit  ConflictField = "indication_limit"
	FieldSpecialtyLimit   ConflictField = "specialty_limit"
	FieldSelfPayRatio     ConflictField = "self_pay_ratio"
	FieldAntibioticClass  ConflictField = "antibiotic_class"
)

// Conflict is one (drug, field, source-pair) disagreement between two
// NormalizedRule records.
//
// ValueA / ValueB are the JSON-friendly serialised forms of the field
// for the two sources — slices are joined with " | " so the conflict
// table renders cleanly in the 飞检 evidence package.  IsCritical
// reflects whether the disagreement is a true policy conflict (different
// enforceable restriction) or just an informational difference
// (e.g. self-pay ratio).
type Conflict struct {
	DrugCode   model.DrugCode  `json:"drug_code"   yaml:"drug_code"`
	Field      ConflictField   `json:"field"       yaml:"field"`
	SourceA    model.RuleSource `json:"source_a"    yaml:"source_a"`
	SourceB    model.RuleSource `json:"source_b"    yaml:"source_b"`
	ValueA     string          `json:"value_a"     yaml:"value_a"`
	ValueB     string          `json:"value_b"     yaml:"value_b"`
	IsCritical bool            `json:"is_critical" yaml:"is_critical"`
}

// ConflictReport is a thin wrapper that includes a small summary
// (drug count, critical count) alongside the Conflict list — useful
// for UI / CLI surface area and for the conflict-detail endpoint in
// task 20.  The summary fields are derived in NewConflictReport.
type ConflictReport struct {
	Conflicts    []Conflict `json:"conflicts"     yaml:"conflicts"`
	DrugCount    int        `json:"drug_count"    yaml:"drug_count"`
	CriticalCount int       `json:"critical_count" yaml:"critical_count"`
}

// NewConflictReport builds a ConflictReport from a Conflict slice and
// populates the summary fields deterministically.  Sorted by
// (DrugCode, Field, SourceA, SourceB) so downstream comparisons are
// stable across runs.
func NewConflictReport(conflicts []Conflict) ConflictReport {
	if conflicts == nil {
		return ConflictReport{Conflicts: []Conflict{}}
	}
	sorted := make([]Conflict, len(conflicts))
	copy(sorted, conflicts)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].DrugCode != sorted[j].DrugCode {
			return string(sorted[i].DrugCode) < string(sorted[j].DrugCode)
		}
		if sorted[i].Field != sorted[j].Field {
			return string(sorted[i].Field) < string(sorted[j].Field)
		}
		if sorted[i].SourceA != sorted[j].SourceA {
			return string(sorted[i].SourceA) < string(sorted[j].SourceA)
		}
		return string(sorted[i].SourceB) < string(sorted[j].SourceB)
	})

	drugSet := make(map[model.DrugCode]struct{}, len(sorted))
	critical := 0
	for _, c := range sorted {
		drugSet[c.DrugCode] = struct{}{}
		if c.IsCritical {
			critical++
		}
	}
	return ConflictReport{
		Conflicts:     sorted,
		DrugCount:     len(drugSet),
		CriticalCount: critical,
	}
}

// Conflicts walks the input rules, groups them by drug_code, and
// emits one Conflict per disagreeing (field, source-pair) triple.
// Inputs with fewer than two rules for a given drug_code are skipped
// (no pair to compare).  Inputs that are themselves empty yield an
// empty slice (not nil) so callers can range without a nil check.
//
// Implementation notes:
//   - rules with empty DrugCode are treated as "stub" entries emitted
//     by the loader registry for missing sources and are excluded from
//     comparison (they would always be a nil-vs-non-nil disagreement
//     and that's a 缺源降级 problem, not a field-conflict problem).
//   - field-by-field equality uses deep-aware comparators: pointers
//     (HospitalLevel, AntibioticClass) are compared by dereferenced
//     value; slices (IndicationLimit, SpecialtyLimit) are compared as
//     sets (order-insensitive) so that ["高血压", "糖尿病"] and
//     ["糖尿病", "高血压"] do not register as a conflict.
func Conflicts(rules []NormalizedRule) []Conflict {
	var out []Conflict
	if len(rules) == 0 {
		return out
	}
	// Group by drug code, ignoring stub entries.
	byDrug := make(map[model.DrugCode][]NormalizedRule)
	for _, r := range rules {
		if r.DrugCode == "" {
			continue
		}
		byDrug[r.DrugCode] = append(byDrug[r.DrugCode], r)
	}
	for drug, group := range byDrug {
		if len(group) < 2 {
			continue
		}
		for i := 0; i < len(group); i++ {
			for j := i + 1; j < len(group); j++ {
				a, b := group[i], group[j]
				if a.Source == b.Source {
					continue
				}
				out = append(out, compareRulePair(drug, a, b)...)
			}
		}
	}
	return out
}

// compareRulePair returns the per-field conflict slice for a single
// (drug, sourceA, sourceB) triple.  Each field is checked independently
// so a single source pair can produce multiple conflicts.
func compareRulePair(drug model.DrugCode, a, b NormalizedRule) []Conflict {
	var out []Conflict
	// 1) reimburse_class — string equality, both must be non-empty
	// to be a conflict.  An empty class is the loader's "stub" marker
	// (e.g. hospital_formulary for a non-formulary drug) and skipping
	// it here keeps the report focused on real policy disagreements.
	if a.ReimburseClass != "" && b.ReimburseClass != "" && a.ReimburseClass != b.ReimburseClass {
		out = append(out, Conflict{
			DrugCode:   drug,
			Field:      FieldReimburseClass,
			SourceA:    a.Source,
			SourceB:    b.Source,
			ValueA:     string(a.ReimburseClass),
			ValueB:     string(b.ReimburseClass),
			IsCritical: true,
		})
	}
	// 2) hospital_level — pointer deref, with nil-aware semantics.
	// nil is treated as "未限", so a nil vs "三级" disagreement is
	// reported as informational (IsCritical=false).  Two non-nil
	// different values is a real conflict.
	out = append(out, compareHospitalLevel(drug, a, b)...)
	// 3) indication_limit — set comparison (order-insensitive).
	if !stringSlicesEqualSet(a.IndicationLimit, b.IndicationLimit) {
		out = append(out, Conflict{
			DrugCode:   drug,
			Field:      FieldIndicationLimit,
			SourceA:    a.Source,
			SourceB:    b.Source,
			ValueA:     joinFieldSlice(a.IndicationLimit),
			ValueB:     joinFieldSlice(b.IndicationLimit),
			IsCritical: true,
		})
	}
	// 4) specialty_limit — set comparison.
	if !stringSlicesEqualSet(a.SpecialtyLimit, b.SpecialtyLimit) {
		out = append(out, Conflict{
			DrugCode:   drug,
			Field:      FieldSpecialtyLimit,
			SourceA:    a.Source,
			SourceB:    b.Source,
			ValueA:     joinFieldSlice(a.SpecialtyLimit),
			ValueB:     joinFieldSlice(b.SpecialtyLimit),
			IsCritical: true,
		})
	}
	// 5) self_pay_ratio — float pointer deref, informational only.
	out = append(out, compareSelfPayRatio(drug, a, b)...)
	// 6) antibiotic_class — pointer deref, informational.
	out = append(out, compareAntibioticClass(drug, a, b)...)
	return out
}

// compareHospitalLevel returns at most one Conflict for the
// hospital_level field.  nil values mean "未限" and are reported as
// informational, not critical — the cascading policy is "the more
// restrictive limit wins" and that is already handled by the priority
// state machine, so an IsCritical flag here would double-flag.
func compareHospitalLevel(drug model.DrugCode, a, b NormalizedRule) []Conflict {
	aNil, bNil := a.HospitalLevel == nil, b.HospitalLevel == nil
	if aNil && bNil {
		return nil
	}
	if aNil != bNil {
		// One side silent — informational, not critical.
		val := ""
		var silent, present model.RuleSource
		if aNil {
			silent, present = a.Source, b.Source
			if b.HospitalLevel != nil {
				val = string(*b.HospitalLevel)
			}
		} else {
			silent, present = b.Source, a.Source
			if a.HospitalLevel != nil {
				val = string(*a.HospitalLevel)
			}
		}
		return []Conflict{{
			DrugCode:   drug,
			Field:      FieldHospitalLevel,
			SourceA:    silent,
			SourceB:    present,
			ValueA:     "未限",
			ValueB:     val,
			IsCritical: false,
		}}
	}
	// Both non-nil — compare values.
	if *a.HospitalLevel != *b.HospitalLevel {
		return []Conflict{{
			DrugCode:   drug,
			Field:      FieldHospitalLevel,
			SourceA:    a.Source,
			SourceB:    b.Source,
			ValueA:     string(*a.HospitalLevel),
			ValueB:     string(*b.HospitalLevel),
			IsCritical: true,
		}}
	}
	return nil
}

// compareSelfPayRatio returns at most one Conflict for self_pay_ratio.
// Both nil → no conflict.  Exactly-one-nil → informational.  Different
// non-nil values → informational (the cascade picks the max in
// practice, but a difference here usually reflects a real
// 收费策略 shift, not a 冲突).
func compareSelfPayRatio(drug model.DrugCode, a, b NormalizedRule) []Conflict {
	aNil, bNil := a.SelfPayRatio == nil, b.SelfPayRatio == nil
	if aNil && bNil {
		return nil
	}
	if aNil != bNil {
		var val float64
		if a.SelfPayRatio != nil {
			val = *a.SelfPayRatio
		} else {
			val = *b.SelfPayRatio
		}
		return []Conflict{{
			DrugCode:   drug,
			Field:      FieldSelfPayRatio,
			SourceA:    pickNonNilSrc(a, b, aNil),
			SourceB:    pickNonNilSrc(a, b, bNil),
			ValueA:     formatFloat(val),
			ValueB:     "未提供",
			IsCritical: false,
		}}
	}
	if *a.SelfPayRatio != *b.SelfPayRatio {
		return []Conflict{{
			DrugCode:   drug,
			Field:      FieldSelfPayRatio,
			SourceA:    a.Source,
			SourceB:    b.Source,
			ValueA:     formatFloat(*a.SelfPayRatio),
			ValueB:     formatFloat(*b.SelfPayRatio),
			IsCritical: false,
		}}
	}
	return nil
}

// compareAntibioticClass mirrors compareSelfPayRatio but for the
// antibiotic_class field.  Non-antibiotic sources carry a nil pointer
// here, so most comparisons resolve to "one side silent" → no
// conflict.
func compareAntibioticClass(drug model.DrugCode, a, b NormalizedRule) []Conflict {
	aNil, bNil := a.AntibioticClass == nil, b.AntibioticClass == nil
	if aNil && bNil {
		return nil
	}
	if aNil != bNil {
		var val model.AntibioticClass
		if a.AntibioticClass != nil {
			val = *a.AntibioticClass
		} else {
			val = *b.AntibioticClass
		}
		return []Conflict{{
			DrugCode:   drug,
			Field:      FieldAntibioticClass,
			SourceA:    a.Source,
			SourceB:    b.Source,
			ValueA:     "未提供",
			ValueB:     string(val),
			IsCritical: false,
		}}
	}
	if *a.AntibioticClass != *b.AntibioticClass {
		return []Conflict{{
			DrugCode:   drug,
			Field:      FieldAntibioticClass,
			SourceA:    a.Source,
			SourceB:    b.Source,
			ValueA:     string(*a.AntibioticClass),
			ValueB:     string(*b.AntibioticClass),
			IsCritical: false,
		}}
	}
	return nil
}

// pickNonNilSrc is a small helper used by the float-pointer
// comparators.  It returns a.Source if !aNil else b.Source.
func pickNonNilSrc(a, b NormalizedRule, aNil bool) model.RuleSource {
	if !aNil {
		return a.Source
	}
	return b.Source
}

// stringSlicesEqualSet reports whether a and b contain the same set of
// non-empty trimmed strings, regardless of order.
func stringSlicesEqualSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[string]int, len(a))
	for _, x := range a {
		k := strings.ToLower(strings.TrimSpace(x))
		if k == "" {
			continue
		}
		counts[k]++
	}
	for _, y := range b {
		k := strings.ToLower(strings.TrimSpace(y))
		if k == "" {
			continue
		}
		counts[k]--
		if counts[k] < 0 {
			return false
		}
	}
	return true
}

// joinFieldSlice renders a string slice as " | "-joined.  Used for the
// ValueA / ValueB fields of slice-based Conflict records so the JSON
// output reads naturally in the audit trail.
func joinFieldSlice(s []string) string {
	if len(s) == 0 {
		return ""
	}
	cleaned := make([]string, 0, len(s))
	for _, x := range s {
		x = strings.TrimSpace(x)
		if x == "" {
			continue
		}
		cleaned = append(cleaned, x)
	}
	return strings.Join(cleaned, " | ")
}

// formatFloat renders a float64 with two decimal places when it is
// not an integer, otherwise without decimals.  This avoids the
// noisy "0.10000000001" representation that occasionally appears
// after JSON round-trips.
func formatFloat(f float64) string {
	// Integer values: render as "1" / "0" rather than "1.00" / "0.00"
	// to keep the conflict table compact.
	if f == float64(int64(f)) {
		return intToString(int64(f))
	}
	// Two decimal places; for very small differences round to 4.
	// We avoid fmt.Sprintf to keep the dependency surface tiny.
	intPart := int64(f)
	frac := f - float64(intPart)
	if frac < 0 {
		frac = -frac
	}
	// Multiply by 100 with rounding.
	centi := int64(frac*100 + 0.5)
	if centi == 100 {
		intPart++
		centi = 0
	}
	return intToString(intPart) + "." + pad2(centi)
}

func intToString(i int64) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

func pad2(n int64) string {
	if n < 10 {
		return "0" + intToString(n)
	}
	return intToString(n)
}
