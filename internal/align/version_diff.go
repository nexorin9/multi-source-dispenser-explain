// version_diff.go: M2 规则版本快照 diff (task 19).
//
// SnapshotDiff compares two snapshots of NormalizedRule — typically the
// "before" and "after" rule sets from successive hospital rule versions —
// and emits a DiffReport with three buckets:
//
//   - Added   : rules that appear in `new` but not in `old`
//   - Removed : rules that appear in `old` but not in `new`
//   - Changed : rules with the same (DrugCode, Source) but with at least
//               one tracked field differing; one RuleChange record per
//               (DrugCode, Source, Field) tuple
//
// The function is intentionally pure: it does not read from disk, does
// not emit log lines, and does not depend on the priority state machine
// (task 6).  Its caller — the audit report / 飞检 evidence pipeline
// (task 35) — is responsible for orchestrating how the diff is
// surfaced.
//
// drugCodeFilter narrows the comparison to a single drug code when
// non-empty.  This is the documented escape-hatch for one-drug audits
// (e.g. "上周规则改了什么 — 只看 <EXAMPLE_DRUG_001>").  When the filter
// is empty, every drug code is considered.
//
// Identity invariant: rules are addressed by the (DrugCode, Source)
// pair.  Two rules with the same DrugCode but different Source are
// treated as two distinct entries (and therefore both appear in the
// diff if they appear in only one snapshot).  This matches the
// upstream model — each loader emits its own rule per drug, and the
// contextual priority state machine consumes them as four
// independent inputs.
//
// Stub rules (empty DrugCode) emitted by the loader registry for
// missing sources are excluded — they would otherwise always show up
// as Removed (when the source went away) or Added (when the source
// was reloaded), polluting the diff with 缺源降级 noise that the
// escalation pipeline (task 21) already surfaces separately.
package align

import (
	"sort"
	"strings"

	"multi-source-dispenser-explain/internal/model"
)

// ChangeField enumerates the rule fields whose value-change is reported
// in a RuleChange.  The string values are part of the public surface
// (consumed by the audit JSON, the 飞检 evidence package, and any
// downstream UI that wants to colour the change table by field kind).
type ChangeField string

const (
	ChangeReimburseClass  ChangeField = "reimburse_class"
	ChangeHospitalLevel   ChangeField = "hospital_level"
	ChangeIndicationLimit ChangeField = "indication_limit"
	ChangeSpecialtyLimit  ChangeField = "specialty_limit"
	ChangeSelfPayRatio    ChangeField = "self_pay_ratio"
	ChangeAntibioticClass ChangeField = "antibiotic_class"
)

// RuleChange records that a single field of a single (DrugCode, Source)
// rule changed between two snapshots.  OldValue / NewValue are
// JSON-friendly serialised forms of the field — slices are joined
// with " | " so the change table reads naturally in the audit trail.
// IsCritical reflects whether the change is policy-relevant (i.e.
// flips a reimbursement class or a limit) versus informational (e.g.
// a self-pay ratio tweak).
type RuleChange struct {
	DrugCode   model.DrugCode    `json:"drug_code"   yaml:"drug_code"`
	Source     model.RuleSource  `json:"source"      yaml:"source"`
	Field      ChangeField       `json:"field"       yaml:"field"`
	OldValue   string            `json:"old_value"   yaml:"old_value"`
	NewValue   string            `json:"new_value"   yaml:"new_value"`
	OldVersion model.RuleVersion `json:"old_version" yaml:"old_version"`
	NewVersion model.RuleVersion `json:"new_version" yaml:"new_version"`
	IsCritical bool              `json:"is_critical" yaml:"is_critical"`
}

// DiffReport is the output of SnapshotDiff.  Added / Removed / Changed
// are returned in stable order (sorted by DrugCode, then Source) so
// downstream comparisons are reproducible across runs.  Count fields
// are derived from the slice lengths and exist for the audit JSON
// summary.
type DiffReport struct {
	Added        []NormalizedRule `json:"added"        yaml:"added"`
	Removed      []NormalizedRule `json:"removed"      yaml:"removed"`
	Changed      []RuleChange     `json:"changed"      yaml:"changed"`
	AddedCount   int              `json:"added_count"  yaml:"added_count"`
	RemovedCount int              `json:"removed_count" yaml:"removed_count"`
	ChangedCount int              `json:"changed_count" yaml:"changed_count"`
}

// SnapshotDiff compares two rule snapshots and emits the DiffReport.
//
//   - oldRules : the "before" snapshot (typically the previous rule version)
//   - newRules : the "after" snapshot (typically the current rule version)
//   - drugCodeFilter : when non-empty, restricts the comparison to rules
//                      whose DrugCode matches (exact equality, no
//                      trimming).  When empty, every drug is considered.
//
// Rules with empty DrugCode (the loader's stub entries for missing
// sources) are ignored — see the package-level note above.  Fields
// not listed in ChangeField are not tracked; we deliberately keep the
// diff surface narrow so the audit table stays scannable.
func SnapshotDiff(oldRules, newRules []NormalizedRule, drugCodeFilter string) DiffReport {
	oldIdx := indexRules(oldRules, drugCodeFilter)
	newIdx := indexRules(newRules, drugCodeFilter)

	report := DiffReport{
		Added:   []NormalizedRule{},
		Removed: []NormalizedRule{},
		Changed: []RuleChange{},
	}

	// Walk the new index: anything not in old is Added; anything in
	// both is a candidate for Changed.
	for key, nr := range newIdx {
		or, present := oldIdx[key]
		if !present {
			report.Added = append(report.Added, nr)
			continue
		}
		if changes := diffRulePair(or, nr); len(changes) > 0 {
			report.Changed = append(report.Changed, changes...)
		}
	}

	// Walk the old index: anything not in new is Removed.
	for key, or := range oldIdx {
		if _, present := newIdx[key]; !present {
			report.Removed = append(report.Removed, or)
		}
	}

	// Stable order: Added / Removed sorted by (DrugCode, Source);
	// Changed sorted by (DrugCode, Source, Field).
	sort.Slice(report.Added, func(i, j int) bool {
		if report.Added[i].DrugCode != report.Added[j].DrugCode {
			return string(report.Added[i].DrugCode) < string(report.Added[j].DrugCode)
		}
		return string(report.Added[i].Source) < string(report.Added[j].Source)
	})
	sort.Slice(report.Removed, func(i, j int) bool {
		if report.Removed[i].DrugCode != report.Removed[j].DrugCode {
			return string(report.Removed[i].DrugCode) < string(report.Removed[j].DrugCode)
		}
		return string(report.Removed[i].Source) < string(report.Removed[j].Source)
	})
	sort.Slice(report.Changed, func(i, j int) bool {
		if report.Changed[i].DrugCode != report.Changed[j].DrugCode {
			return string(report.Changed[i].DrugCode) < string(report.Changed[j].DrugCode)
		}
		if report.Changed[i].Source != report.Changed[j].Source {
			return string(report.Changed[i].Source) < string(report.Changed[j].Source)
		}
		return string(report.Changed[i].Field) < string(report.Changed[j].Field)
	})

	report.AddedCount = len(report.Added)
	report.RemovedCount = len(report.Removed)
	report.ChangedCount = len(report.Changed)
	return report
}

// indexRules builds a (DrugCode, Source) → NormalizedRule map from a
// snapshot, applying the optional drugCodeFilter and excluding stub
// entries (empty DrugCode).  When the filter is empty, every non-stub
// rule is included.
func indexRules(rules []NormalizedRule, drugCodeFilter string) map[string]NormalizedRule {
	idx := make(map[string]NormalizedRule)
	for _, r := range rules {
		if r.DrugCode == "" {
			continue
		}
		if drugCodeFilter != "" && string(r.DrugCode) != drugCodeFilter {
			continue
		}
		idx[ruleKey(r.DrugCode, r.Source)] = r
	}
	return idx
}

// ruleKey produces the map key for a (DrugCode, Source) pair.  The
// pair is the documented identity for rule entries (see package-level
// note).
func ruleKey(drug model.DrugCode, src model.RuleSource) string {
	return string(drug) + "|" + string(src)
}

// diffRulePair returns the per-field change slice for a single
// (DrugCode, Source) pair.  Each field is checked independently so a
// single rule pair can produce multiple changes.  Identical inputs
// yield an empty slice (not nil) so callers can range without a nil
// check.
func diffRulePair(oldR, newR NormalizedRule) []RuleChange {
	if oldR.Source != newR.Source || oldR.DrugCode != newR.DrugCode {
		// Defensive: the map key guarantees this shouldn't happen.
		return nil
	}
	var out []RuleChange
	// 1) reimburse_class — string equality.  Empty class is treated
	// as "no value" and skipped here (consistent with the conflict
	// detector's behaviour for stub entries).
	if oldR.ReimburseClass != "" && newR.ReimburseClass != "" && oldR.ReimburseClass != newR.ReimburseClass {
		out = append(out, RuleChange{
			DrugCode:   oldR.DrugCode,
			Source:     oldR.Source,
			Field:      ChangeReimburseClass,
			OldValue:   string(oldR.ReimburseClass),
			NewValue:   string(newR.ReimburseClass),
			OldVersion: oldR.Version,
			NewVersion: newR.Version,
			IsCritical: true,
		})
	}
	// 2) hospital_level — pointer deref, with nil-aware semantics.
	out = append(out, diffHospitalLevel(oldR, newR)...)
	// 3) indication_limit — set comparison (order-insensitive).
	if !stringSlicesEqualSet(oldR.IndicationLimit, newR.IndicationLimit) {
		out = append(out, RuleChange{
			DrugCode:   oldR.DrugCode,
			Source:     oldR.Source,
			Field:      ChangeIndicationLimit,
			OldValue:   joinFieldSlice(oldR.IndicationLimit),
			NewValue:   joinFieldSlice(newR.IndicationLimit),
			OldVersion: oldR.Version,
			NewVersion: newR.Version,
			IsCritical: true,
		})
	}
	// 4) specialty_limit — set comparison.
	if !stringSlicesEqualSet(oldR.SpecialtyLimit, newR.SpecialtyLimit) {
		out = append(out, RuleChange{
			DrugCode:   oldR.DrugCode,
			Source:     oldR.Source,
			Field:      ChangeSpecialtyLimit,
			OldValue:   joinFieldSlice(oldR.SpecialtyLimit),
			NewValue:   joinFieldSlice(newR.SpecialtyLimit),
			OldVersion: oldR.Version,
			NewVersion: newR.Version,
			IsCritical: true,
		})
	}
	// 5) self_pay_ratio — float pointer deref, informational only.
	out = append(out, diffSelfPayRatio(oldR, newR)...)
	// 6) antibiotic_class — pointer deref, informational.
	out = append(out, diffAntibioticClass(oldR, newR)...)
	return out
}

// diffHospitalLevel returns at most one RuleChange for hospital_level.
// nil vs non-nil is reported as informational (consistent with the
// conflict detector's policy); two non-nil different values are
// reported as critical.
func diffHospitalLevel(oldR, newR NormalizedRule) []RuleChange {
	oldNil, newNil := oldR.HospitalLevel == nil, newR.HospitalLevel == nil
	if oldNil && newNil {
		return nil
	}
	if oldNil != newNil {
		return []RuleChange{{
			DrugCode:   oldR.DrugCode,
			Source:     oldR.Source,
			Field:      ChangeHospitalLevel,
			OldValue:   nilOrValue(oldR.HospitalLevel),
			NewValue:   nilOrValue(newR.HospitalLevel),
			OldVersion: oldR.Version,
			NewVersion: newR.Version,
			IsCritical: false,
		}}
	}
	if *oldR.HospitalLevel != *newR.HospitalLevel {
		return []RuleChange{{
			DrugCode:   oldR.DrugCode,
			Source:     oldR.Source,
			Field:      ChangeHospitalLevel,
			OldValue:   string(*oldR.HospitalLevel),
			NewValue:   string(*newR.HospitalLevel),
			OldVersion: oldR.Version,
			NewVersion: newR.Version,
			IsCritical: true,
		}}
	}
	return nil
}

// diffSelfPayRatio returns at most one RuleChange for self_pay_ratio.
// Both nil → no change.  Exactly-one-nil → informational.  Different
// non-nil values → informational (consistent with the conflict
// detector's policy).
func diffSelfPayRatio(oldR, newR NormalizedRule) []RuleChange {
	oldNil, newNil := oldR.SelfPayRatio == nil, newR.SelfPayRatio == nil
	if oldNil && newNil {
		return nil
	}
	if oldNil != newNil {
		return []RuleChange{{
			DrugCode:   oldR.DrugCode,
			Source:     oldR.Source,
			Field:      ChangeSelfPayRatio,
			OldValue:   nilOrFloat(oldR.SelfPayRatio),
			NewValue:   nilOrFloat(newR.SelfPayRatio),
			OldVersion: oldR.Version,
			NewVersion: newR.Version,
			IsCritical: false,
		}}
	}
	if *oldR.SelfPayRatio != *newR.SelfPayRatio {
		return []RuleChange{{
			DrugCode:   oldR.DrugCode,
			Source:     oldR.Source,
			Field:      ChangeSelfPayRatio,
			OldValue:   formatFloat(*oldR.SelfPayRatio),
			NewValue:   formatFloat(*newR.SelfPayRatio),
			OldVersion: oldR.Version,
			NewVersion: newR.Version,
			IsCritical: false,
		}}
	}
	return nil
}

// diffAntibioticClass mirrors diffSelfPayRatio but for antibiotic_class.
func diffAntibioticClass(oldR, newR NormalizedRule) []RuleChange {
	oldNil, newNil := oldR.AntibioticClass == nil, newR.AntibioticClass == nil
	if oldNil && newNil {
		return nil
	}
	if oldNil != newNil {
		return []RuleChange{{
			DrugCode:   oldR.DrugCode,
			Source:     oldR.Source,
			Field:      ChangeAntibioticClass,
			OldValue:   nilOrValue(oldR.AntibioticClass),
			NewValue:   nilOrValue(newR.AntibioticClass),
			OldVersion: oldR.Version,
			NewVersion: newR.Version,
			IsCritical: false,
		}}
	}
	if *oldR.AntibioticClass != *newR.AntibioticClass {
		return []RuleChange{{
			DrugCode:   oldR.DrugCode,
			Source:     oldR.Source,
			Field:      ChangeAntibioticClass,
			OldValue:   string(*oldR.AntibioticClass),
			NewValue:   string(*newR.AntibioticClass),
			OldVersion: oldR.Version,
			NewVersion: newR.Version,
			IsCritical: false,
		}}
	}
	return nil
}

// nilOrValue is a small stringifier used by diffHospitalLevel and
// diffAntibioticClass.  Returns "未限" when the pointer is nil,
// otherwise the dereferenced string value.
func nilOrValue[T ~string](p *T) string {
	if p == nil {
		return "未限"
	}
	return strings.TrimSpace(string(*p))
}

// nilOrFloat is the float64 analogue of nilOrValue.  Returns "未提供"
// when nil, otherwise the formatted value.
func nilOrFloat(p *float64) string {
	if p == nil {
		return "未提供"
	}
	return formatFloat(*p)
}