// specialty.go: M2 deep-dive segment C (task 17).
//
// Specialty limit resolution closes the "限专科" branch of the priority
// state machine (task 6).  A 限专科 rule lists one or more specialty
// strings (e.g. "<TAG_心血管内科>", "<TAG_呼吸内科>", "<TAG_ICU>") that
// the prescribing department must cover for the rule to apply.  The rule
// side intentionally uses short tag labels — not raw department names —
// so the same rule can match multiple departments that share a clinical
// specialty (e.g. "<EXAMPLE_DEPT_CARDIOVASCULAR>" and
// "<EXAMPLE_DEPT_CARDIOLOGY_REHAB>" both expose the
// "<TAG_心血管内科>" tag).
//
// SpecialtyResolve answers a single question: does the prescribing
// department cover at least one of the rule's allowed specialty tags?
// The match is tag-based, not string-based, and supports one level of
// hierarchical fallback (rule tag "<TAG_内科>" is satisfied by a
// department that exposes "<TAG_心血管内科>" — the parent's tag list is
// consulted before giving up).
//
// The hierarchy is loaded from samples/dept_hierarchy.yaml and exposed
// through DeptHierarchy.  The table is intentionally separate from the
// 适应症 tag table (indication.go) so that dept- and indication-level
// tags never collide in the JSONL trace.
//
// All identifiers in samples use <EXAMPLE_*> / <TAG_*> placeholders
// (反拟真).  See docs/data_contract.md (task 38).
package align

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// ---------------------------------------------------------------------------
// ResolveResult struct
// ---------------------------------------------------------------------------

// ResolveResult is what SpecialtyResolve returns.  Field-level invariants
// (asserted by specialty_test.go):
//
//   - Matched is true when the patient's department covers at least one
//     of the rule's allowed specialty tags (or the rule limit is
//     empty — vacuous satisfaction).
//   - Reason is a single short Chinese clause rendering the verdict
//     for task 9 / task 32 reason_zh templates ("按 <dept> 限定使用"
//     on hit, "超 <ruleTag> 限定范围" on miss).
//   - TagsCovered lists every rule-side tag that the patient department
//     covers.  Empty when no match was found.  Order is the rule-side
//     iteration order so the JSONL trace is deterministic.
//   - MatchType captures the resolution path: exact (patient dept
//     name == rule tag verbatim), parent (a parent tag in the
//     dept's tag set matches the rule tag), or none.
type ResolveResult struct {
	Matched     bool         `json:"matched"                yaml:"matched"`
	MatchType   SpecialtyMatch `json:"match_type"           yaml:"match_type"`
	Reason      string       `json:"reason,omitempty"       yaml:"reason,omitempty"`
	TagsCovered []string     `json:"tags_covered,omitempty" yaml:"tags_covered,omitempty"`
	PatientTags []string     `json:"patient_tags,omitempty" yaml:"patient_tags,omitempty"`
}

// SpecialtyMatch is the closed enum reported by ResolveResult.MatchType.
// The value drives the reason_zh renderer (task 9 / task 32) and the
// JSONL schema validator (task 33).
type SpecialtyMatch string

const (
	SpecialtyMatchExact      SpecialtyMatch = "exact"
	SpecialtyMatchParentTag  SpecialtyMatch = "parent"
	SpecialtyMatchNone       SpecialtyMatch = "none"
)

// AllSpecialtyMatchTypes returns the three match-type values in
// canonical order.  Used by tests and downstream enumerators.
func AllSpecialtyMatchTypes() []SpecialtyMatch {
	return []SpecialtyMatch{SpecialtyMatchExact, SpecialtyMatchParentTag, SpecialtyMatchNone}
}

// IsValidSpecialtyMatch reports whether m is one of the three enum
// values.  Useful for JSONL schema validation (task 33).
func IsValidSpecialtyMatch(m SpecialtyMatch) bool {
	switch m {
	case SpecialtyMatchExact, SpecialtyMatchParentTag, SpecialtyMatchNone:
		return true
	}
	return false
}

// ErrSpecialtyHierarchyEmpty is returned when samples/dept_hierarchy.yaml
// is missing or has zero valid entries.  Sentinel for errors.Is.
var ErrSpecialtyHierarchyEmpty = errors.New("align: dept_hierarchy.yaml contains zero valid entries")

// ---------------------------------------------------------------------------
// DeptEntry / DeptHierarchy
// ---------------------------------------------------------------------------

// DeptEntry is one row in samples/dept_hierarchy.yaml.  Each entry maps
// a department name (matched verbatim from the dispense record's dept
// field) to a tag set — the department's clinical specialty tags.  The
// loader treats both sides as case- and whitespace-insensitive at
// lookup time; the original case is preserved so the JSONL trace can
// render dept names verbatim.
type DeptEntry struct {
	Dept        string   `json:"dept"         yaml:"dept"`
	Tags        []string `json:"tags"         yaml:"tags"`
	Description string   `json:"description,omitempty" yaml:"description,omitempty"`
}

// DeptHierarchy is the in-memory representation of
// samples/dept_hierarchy.yaml.  It is keyed by dept name
// (case-folded + trimmed) and exposes a Lookup method that returns the
// patient's tag list.  SpecialtyResolve is the main consumer.
type DeptHierarchy struct {
	byDept   map[string][]string
	warnings []string
}

// NewDeptHierarchy builds an empty DeptHierarchy.  Prefer
// LoadDeptHierarchy for YAML; this is exposed for tests that want a
// hand-rolled in-memory table.
func NewDeptHierarchy() *DeptHierarchy {
	return &DeptHierarchy{
		byDept: make(map[string][]string),
	}
}

// LoadDeptHierarchy reads YAML from path and parses it into a
// DeptHierarchy.  Returns ErrSpecialtyHierarchyEmpty if no usable
// entries were found.
func LoadDeptHierarchy(path string) (*DeptHierarchy, error) {
	if path == "" {
		return nil, ErrSpecialtyHierarchyEmpty
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("align: read dept hierarchy %s: %w", path, err)
	}
	return parseDeptHierarchyYAML(data)
}

// parseDeptHierarchyYAML is the shared parsing core used by
// LoadDeptHierarchy and any in-memory constructor used by tests.  All
// dept names and tags are normalised (trim + lowercase) so the
// resolver does not depend on case / surrounding whitespace.
func parseDeptHierarchyYAML(data []byte) (*DeptHierarchy, error) {
	var entries []DeptEntry
	if err := yaml.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("align: dept_hierarchy YAML parse: %w", err)
	}
	tbl := NewDeptHierarchy()
	for i, e := range entries {
		key := normaliseDeptKey(e.Dept)
		if key == "" {
			tbl.warnings = append(tbl.warnings, fmt.Sprintf(
				"dept_hierarchy: entry[%d] has empty dept; skipped (description=%q)",
				i, e.Description))
			continue
		}
		tags := normaliseSpecialtyTagSlice(e.Tags)
		if len(tags) == 0 {
			tbl.warnings = append(tbl.warnings, fmt.Sprintf(
				"dept_hierarchy: entry[%d] (%q) has no usable tags; skipped", i, e.Dept))
			continue
		}
		tbl.byDept[key] = tags
	}
	if len(tbl.byDept) == 0 {
		return nil, ErrSpecialtyHierarchyEmpty
	}
	return tbl, nil
}

// Lookup returns the tag set for a dept, or nil when the dept is not
// in the table.  Input is normalised (trim + lowercase).  The
// returned slice is a fresh copy so callers may freely mutate it.
func (h *DeptHierarchy) Lookup(dept string) []string {
	if h == nil || len(h.byDept) == 0 {
		return nil
	}
	key := normaliseDeptKey(dept)
	tags, ok := h.byDept[key]
	if !ok {
		return nil
	}
	out := make([]string, len(tags))
	copy(out, tags)
	return out
}

// Warnings returns a copy of the warnings accumulated during
// LoadDeptHierarchy.  Callers (engine, trace writer) may fan them
// into the JSONL trace without worrying about concurrent mutation.
func (h *DeptHierarchy) Warnings() []string {
	if h == nil {
		return nil
	}
	out := make([]string, len(h.warnings))
	copy(out, h.warnings)
	return out
}

// Size returns the number of departments in the table.  Exposed for
// integration tests and for the audit report (task 14).
func (h *DeptHierarchy) Size() int {
	if h == nil {
		return 0
	}
	return len(h.byDept)
}

// ---------------------------------------------------------------------------
// SpecialtyResolve — the resolver itself
// ---------------------------------------------------------------------------

// SpecialtyResolve walks the rule-side specialty limit tags in order
// and returns the first match found in the patient's dept tag set
// (exact > parent).  When no rule-side tag can be matched the result
// reports Matched=false and a short Chinese Reason that the priority
// state machine (task 6) turns into "限专科未满足" + reason_zh.
//
// Empty input handling:
//
//   - dept is empty → ResolveResult{MatchType: MatchNone,
//     Reason: "未提供开方科室"}; tag list is consulted for
//     ruleSpecialtyLimits so an unrestricted rule can still match a
//     patient without a dept on file (vacuous satisfaction).
//   - ruleSpecialtyLimits is empty → vacuous satisfaction:
//     Matched=true, MatchType=MatchExact, Reason="本规则不限专科".
//   - dept is in the table but exposes no tag the rule cares about →
//     Matched=false, TagsCovered empty, PatientTags set to whatever the
//     hierarchy reports (so the trace can show "this patient is in
//     X, but X exposes [A, B] and the rule wants [C, D]").
//
// The hierarchy argument may be nil; in that case every non-empty dept
// is treated as having no tag set, which short-circuits to
// Matched=false unless ruleSpecialtyLimits is empty.
//
// ResolveScope lets the caller gate parent-tag matching.  When
// resolveParent is false the resolver only counts exact tag hits —
// the parent-level fallback is only useful when the dept hierarchy
// does in fact declare parent tags.  Defaults to true via
// SpecialtyResolve (the convenience wrapper).
func SpecialtyResolve(dept string, ruleSpecialtyLimits []string, hierarchy *DeptHierarchy) ResolveResult {
	return SpecialtyResolveWithParent(dept, ruleSpecialtyLimits, hierarchy, true)
}

// SpecialtyResolveWithParent is the explicit variant.  Tests that want
// to exercise the strict-exact-only path go through this entry point.
func SpecialtyResolveWithParent(dept string, ruleSpecialtyLimits []string, hierarchy *DeptHierarchy, resolveParent bool) ResolveResult {
	// Vacuous satisfaction — the rule does not restrict specialty.
	if len(ruleSpecialtyLimits) == 0 {
		// Still surface the patient's tag set when available so the
		// JSONL trace can show "本规则不限专科 (patient=deptX, tags=[..])".
		var patientTags []string
		if hierarchy != nil {
			patientTags = hierarchy.Lookup(dept)
		}
		return ResolveResult{
			Matched:     true,
			MatchType:   SpecialtyMatchExact,
			Reason:      "本规则不限专科",
			PatientTags: patientTags,
		}
	}

	// Empty dept + non-empty rule → cannot satisfy; we keep the
	// canonical reason so the priority state machine can flip the
	// decision to "限专科未满足" without further branching.
	if dept == "" {
		return ResolveResult{
			Matched:     false,
			MatchType:   SpecialtyMatchNone,
			Reason:      "未提供开方科室",
			TagsCovered: nil,
		}
	}

	// No hierarchy → every dept maps to no tags; only an empty-rule
	// path can satisfy, and we already handled that above.
	if hierarchy == nil || hierarchy.Size() == 0 {
		return ResolveResult{
			Matched:     false,
			MatchType:   SpecialtyMatchNone,
			Reason:      fmt.Sprintf("未配置科室层级表，无法验证 %s 是否在限专科范围内",
				dept),
		}
	}

	patientTags := hierarchy.Lookup(dept)
	if len(patientTags) == 0 {
		// Dept is on file but not in the hierarchy; the verifier
		// (task 35) will surface the missing row.
		return ResolveResult{
			Matched:     false,
			MatchType:   SpecialtyMatchNone,
			Reason:      fmt.Sprintf("科室层级表中未登记科室 %s", dept),
			PatientTags: nil,
		}
	}

	patientTagSet := make(map[string]struct{}, len(patientTags))
	for _, t := range patientTags {
		patientTagSet[normaliseSpecialtyTag(t)] = struct{}{}
	}

	var firstExact *string
	var firstParent *string
	for _, ruleTag := range ruleSpecialtyLimits {
		normRule := normaliseSpecialtyTag(ruleTag)
		if normRule == "" {
			continue
		}
		// Pass 1 — exact tag membership.
		if _, ok := patientTagSet[normRule]; ok {
			if firstExact == nil {
				tag := ruleTag
				firstExact = &tag
			}
			continue
		}
		// Pass 2 — parent-tag fallback: walk the dept's full tag
		// list and pick a tag whose canonical form contains the
		// rule tag as a suffix ("<TAG_心血管内科>" is satisfied by
		// rule tag "<TAG_内科>").  Symmetric containment is also
		// supported ("<TAG_心血管>" is satisfied by rule tag
		// "<TAG_心血管内科>") so that a rule author who writes
		// "<TAG_心血管>" still matches the more-specific
		// "<TAG_心血管内科>" exposed by a cardiology dept.
		if !resolveParent {
			continue
		}
		for _, pTag := range patientTags {
			normPatient := normaliseSpecialtyTag(pTag)
			if strings.HasSuffix(normPatient, normRule) || strings.HasSuffix(normRule, normPatient) {
				if firstParent == nil {
					tag := ruleTag
					firstParent = &tag
				}
				break
			}
		}
	}

	if firstExact != nil {
		return ResolveResult{
			Matched:     true,
			MatchType:   SpecialtyMatchExact,
			Reason:      fmt.Sprintf("按 %s 限定使用", dept),
			TagsCovered: []string{*firstExact},
			PatientTags: patientTags,
		}
	}
	if firstParent != nil {
		return ResolveResult{
			Matched:     true,
			MatchType:   SpecialtyMatchParentTag,
			Reason:      fmt.Sprintf("按 %s 限定使用 (父级标签匹配 %s)", dept, *firstParent),
			TagsCovered: []string{*firstParent},
			PatientTags: patientTags,
		}
	}

	return ResolveResult{
		Matched:     false,
		MatchType:   SpecialtyMatchNone,
		Reason:      fmt.Sprintf("开方科室 %s 不在限专科范围内", dept),
		PatientTags: patientTags,
	}
}

// ---------------------------------------------------------------------------
// Normalisation helpers (package-private, reused by tests)
// ---------------------------------------------------------------------------

// normaliseDeptKey is the canonical form used to look up a department
// in the hierarchy.  It trims surrounding whitespace and lowercases;
// tags inside each entry are kept in their original case for JSONL
// trace rendering.
func normaliseDeptKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// normaliseSpecialtyTag is the canonical form used to compare
// specialty tags across the rule side and the patient side.  Trim +
// drop internal whitespace + lowercase + strip the "<TAG_...>"
// wrapper that every entry in samples/dept_hierarchy.yaml uses.
// Stripping the wrapper is necessary so that the parent-tag fallback
// (HasSuffix on the inner content) works: "<TAG_心血管内科>" contains
// "<TAG_内科>" only as a substring of the *inner* name, not as a
// suffix of the fully-decorated form.
//
// Tags preserved verbatim by PatientTags (so the JSONL trace keeps
// the original "<TAG_X>" spelling for the verifier / UI to render).
func normaliseSpecialtyTag(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ToLower(s)
	const prefix = "<tag_"
	const suffix = ">"
	if strings.HasPrefix(s, prefix) && strings.HasSuffix(s, suffix) && len(s) > len(prefix)+len(suffix) {
		s = s[len(prefix) : len(s)-len(suffix)]
	}
	return s
}

// normaliseSpecialtyTagSlice drops empty / whitespace-only entries
// from in and returns a fresh slice with normalised tags.  The
// returned slice preserves input order so the YAML row order is the
// source of truth, but each tag is rewritten to its canonical form.
func normaliseSpecialtyTagSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, t := range in {
		nt := normaliseSpecialtyTag(t)
		if nt == "" {
			continue
		}
		// Skip duplicates while preserving order.
		dup := false
		for _, prev := range out {
			if prev == nt {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		out = append(out, nt)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
