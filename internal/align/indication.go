// indication.go: M2 deep-dive segment B (task 16).
//
// Indication fingerprint matching closes the "限适应症" branch of the
// priority state machine (task 6) by turning two slices of strings —
// one from the rule, one from the patient's medical record — into a
// structured MatchResult.  Three matching modes are supported, in
// strictly decreasing confidence:
//
//	1) exact     — whole-string equality after whitespace + case
//	                normalisation (Score 1.0)
//	2) substring — the rule's indication is fully contained in the
//	                patient's indication (Score 0.85)
//	3) tag       — both sides share at least one tag from
//	                samples/indication_tags.yaml (Score 0.7)
//
// When *no* rule indication can be matched we return Type=MatchNone
// (Score 0.0) and list every rule-side indication that failed in
// MissingIndications — that 缺失归因 list is what task 6's priority
// state machine uses to flip the decision to "限适应症未满足" and what
// task 9's reason_zh template renders as "按 XX 适应症使用".
//
// All identifiers in samples use <EXAMPLE_*> placeholders (反拟真).  See
// docs/data_contract.md (task 38).
package align

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// ---------------------------------------------------------------------------
// MatchType enum
// ---------------------------------------------------------------------------

// MatchType is the closed enum reported by MatchResult.Type.  Task 6
// (priority state machine) and task 9 (reason_zh templates) both
// consume this value; the JSONL trace (task 10) carries it as-is into
// source_field_trace.indication_match.
type MatchType string

const (
	MatchExact    MatchType = "exact"
	MatchSubstring MatchType = "substring"
	MatchTag      MatchType = "tag"
	MatchNone     MatchType = "none"
)

// AllMatchTypes returns the four match-type values in canonical order.
// Used by tests and the documentation generation helpers.
func AllMatchTypes() []MatchType {
	return []MatchType{MatchExact, MatchSubstring, MatchTag, MatchNone}
}

// IsValidMatchType reports whether t is one of the four match-type
// enum values.  Useful for JSONL schema validation (task 33).
func IsValidMatchType(t MatchType) bool {
	switch t {
	case MatchExact, MatchSubstring, MatchTag, MatchNone:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// MatchResult struct
// ---------------------------------------------------------------------------

// MatchResult is what IndicationMatch returns.  Field-level invariants
// (asserted by indication_test.go):
//
//   - Type is always one of MatchExact / MatchSubstring / MatchTag /
//     MatchNone
//   - Score is in [0.0, 1.0] (exact=1.0, substring=0.85, tag=0.7,
//     none=0.0)
//   - MatchedIndication is the rule-side string that was matched (empty
//     when Type == MatchNone)
//   - MatchedPatientIndication is the patient-side string that was
//     matched (empty when Type == MatchNone)
//   - SharedTags lists the indication tags that were hit (populated only
//     for Type == MatchTag)
//   - MissingIndications lists every rule-side indication that did NOT
//     match — empty when Type != MatchNone OR when every rule-side
//     indication matched.  For Type == MatchNone the list contains every
//     rule-side indication verbatim.
type MatchResult struct {
	Type                    MatchType `json:"type"                      yaml:"type"`
	Score                   float64   `json:"score"                     yaml:"score"`
	MatchedIndication       string    `json:"matched_indication,omitempty"       yaml:"matched_indication,omitempty"`
	MatchedPatientIndication string   `json:"matched_patient_indication,omitempty" yaml:"matched_patient_indication,omitempty"`
	SharedTags              []string  `json:"shared_tags,omitempty"     yaml:"shared_tags,omitempty"`
	MissingIndications      []string  `json:"missing_indications,omitempty" yaml:"missing_indications,omitempty"`
}

// ---------------------------------------------------------------------------
// Indication tag table (samples/indication_tags.yaml)
// ---------------------------------------------------------------------------

// IndicationTagEntry is one row in samples/indication_tags.yaml.  Each
// row maps a single surface-form indication to one or more tags.  Both
// sides are normalised at load time (trim + lowercase) so the matcher
// does not depend on case / surrounding whitespace in the YAML.
type IndicationTagEntry struct {
	Indication string   `json:"indication" yaml:"indication"`
	Tags       []string `json:"tags"       yaml:"tags"`
	Description string  `json:"description,omitempty" yaml:"description,omitempty"`
}

// IndicationTagTable is the in-memory representation of
// samples/indication_tags.yaml.  It exposes a Lookup method that turns
// a surface-form indication into its tag set; the matcher then
// intersects tag sets to detect tag-mode matches.
type IndicationTagTable struct {
	byIndication map[string][]string
	warnings     []string
}

// NewIndicationTagTable builds an empty IndicationTagTable.  Prefer
// LoadIndicationTags for YAML; this is exposed for tests that want a
// hand-rolled in-memory table.
func NewIndicationTagTable() *IndicationTagTable {
	return &IndicationTagTable{
		byIndication: make(map[string][]string),
	}
}

// ErrIndicationTagsEmpty is returned when the YAML file is missing or
// has zero valid entries.  Sentinel for errors.Is.
var ErrIndicationTagsEmpty = errors.New("align: indication_tags.yaml contains zero valid entries")

// LoadIndicationTags reads YAML from path and parses it into an
// IndicationTagTable.  Returns ErrIndicationTagsEmpty if no usable
// entries were found.
func LoadIndicationTags(path string) (*IndicationTagTable, error) {
	if path == "" {
		return nil, ErrIndicationTagsEmpty
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("align: read indication tags %s: %w", path, err)
	}
	return parseIndicationTagsYAML(data)
}

// parseIndicationTagsYAML is the shared parsing core used by
// LoadIndicationTags (file path) and any in-memory constructor used
// by tests.  All surface forms are normalised: trim + lowercase.
func parseIndicationTagsYAML(data []byte) (*IndicationTagTable, error) {
	var entries []IndicationTagEntry
	if err := yaml.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("align: indication_tags YAML parse: %w", err)
	}
	tbl := NewIndicationTagTable()
	for i, e := range entries {
		key := normaliseIndication(e.Indication)
		if key == "" {
			tbl.warnings = append(tbl.warnings, fmt.Sprintf(
				"indication_tags: entry[%d] has empty indication; skipped (description=%q)",
				i, e.Description))
			continue
		}
		tags := normaliseTagSlice(e.Tags)
		if len(tags) == 0 {
			tbl.warnings = append(tbl.warnings, fmt.Sprintf(
				"indication_tags: entry[%d] (%q) has no usable tags; skipped", i, e.Indication))
			continue
		}
		tbl.byIndication[key] = tags
	}
	if len(tbl.byIndication) == 0 {
		return nil, ErrIndicationTagsEmpty
	}
	return tbl, nil
}

// Lookup returns the tag set for a surface-form indication, or nil
// when the indication is not in the table.  Input is normalised
// (trim + lowercase) before the lookup.  The returned slice is a fresh
// copy so callers may freely mutate it.
func (t *IndicationTagTable) Lookup(indication string) []string {
	if t == nil || len(t.byIndication) == 0 {
		return nil
	}
	key := normaliseIndication(indication)
	tags, ok := t.byIndication[key]
	if !ok {
		return nil
	}
	out := make([]string, len(tags))
	copy(out, tags)
	return out
}

// Warnings returns a copy of the warnings accumulated during
// LoadIndicationTags.  Callers (engine, trace writer) may fan them
// into the JSONL trace without worrying about concurrent mutation.
func (t *IndicationTagTable) Warnings() []string {
	if t == nil {
		return nil
	}
	out := make([]string, len(t.warnings))
	copy(out, t.warnings)
	return out
}

// ---------------------------------------------------------------------------
// IndicationMatch — the matcher itself
// ---------------------------------------------------------------------------

// IndicationMatch walks the rule-side indications in order and returns
// the first match found (exact > substring > tag).  When no rule-side
// indication matches, it returns Type=MatchNone and MissingIndications
// listing every rule-side indication verbatim.
//
// Empty input handling:
//
//   - ruleIndications is empty → MatchNone + MissingIndications: nil
//     (a rule with no indication restriction is vacuously satisfied;
//     the priority state machine treats this as "不限适应症")
//   - patientIndications is empty → MatchNone + MissingIndications:
//     full rule-side list (we cannot satisfy any rule indication
//     without a patient indication to match against)
//
// The tagTable argument may be nil; in that case tag-mode matches are
// simply not attempted (exact + substring still work, missing rows
// still emit a warning when present in the YAML fixture).
func IndicationMatch(patientIndications, ruleIndications []string, tagTable *IndicationTagTable) MatchResult {
	if len(ruleIndications) == 0 {
		return MatchResult{Type: MatchNone, Score: 0.0}
	}
	if len(patientIndications) == 0 {
		return MatchResult{
			Type:               MatchNone,
			Score:              0.0,
			MissingIndications: copyStringSlice(ruleIndications),
		}
	}

	// Pass 1 — exact matches (highest confidence).  We score every
	// rule-side indication; the first one to match wins and the rest
	// are recorded in MissingIndications.  When every rule-side
	// indication has an exact match, MissingIndications stays empty.
	var (
		firstMatch         *MatchResult
		missingFromExact   []string
	)
	for _, rule := range ruleIndications {
		normRule := normaliseIndication(rule)
		if normRule == "" {
			continue
		}
		matched := false
		for _, pat := range patientIndications {
			if normaliseIndication(pat) == normRule {
				matched = true
				if firstMatch == nil {
					firstMatch = &MatchResult{
						Type:                     MatchExact,
						Score:                    1.0,
						MatchedIndication:        rule,
						MatchedPatientIndication: pat,
					}
				}
				break
			}
		}
		if !matched {
			missingFromExact = append(missingFromExact, rule)
		}
	}
	if firstMatch != nil {
		firstMatch.MissingIndications = missingFromExact
		return *firstMatch
	}

	// Pass 2 — substring matches.  The rule-side indication must be
	// fully contained in the patient-side indication (or vice-versa
	// with case-folded equality on the longer side).  This handles
	// cases like rule="高血压" / patient="原发性高血压病" where the
	// rule is the shorter, more specific term.
	var (
		firstSubstr *MatchResult
		missingFromSubstr []string
	)
	for _, rule := range ruleIndications {
		normRule := normaliseIndication(rule)
		if normRule == "" {
			continue
		}
		matched := false
		for _, pat := range patientIndications {
			normPat := normaliseIndication(pat)
			if normPat == "" {
				continue
			}
			if strings.Contains(normPat, normRule) || strings.Contains(normRule, normPat) {
				matched = true
				if firstSubstr == nil {
					firstSubstr = &MatchResult{
						Type:                     MatchSubstring,
						Score:                    0.85,
						MatchedIndication:        rule,
						MatchedPatientIndication: pat,
					}
				}
				break
			}
		}
		if !matched {
			missingFromSubstr = append(missingFromSubstr, rule)
		}
	}
	if firstSubstr != nil {
		firstSubstr.MissingIndications = missingFromSubstr
		return *firstSubstr
	}

	// Pass 3 — tag matches.  Requires a non-nil tag table.  When two
	// tags intersect we record the shared tag set so the reason_zh
	// renderer (task 9 / task 32) can say "按 <tag> 适应症使用".
	if tagTable != nil {
		var (
			firstTag   *MatchResult
			missingFromTag []string
		)
		for _, rule := range ruleIndications {
			ruleTags := tagTable.Lookup(rule)
			if len(ruleTags) == 0 {
				missingFromTag = append(missingFromTag, rule)
				continue
			}
			shared := intersectTags(ruleTags, patientIndications, tagTable)
			if len(shared) == 0 {
				missingFromTag = append(missingFromTag, rule)
				continue
			}
			if firstTag == nil {
				firstTag = &MatchResult{
					Type:              MatchTag,
					Score:             0.7,
					MatchedIndication: rule,
					SharedTags:        shared,
				}
			} else {
				// Subsequent tag hits do not need to be tracked; the
				// first match wins.
			}
		}
		if firstTag != nil {
			firstTag.MissingIndications = missingFromTag
			return *firstTag
		}
		// All rule indications fell through; report the full list.
		return MatchResult{
			Type:               MatchNone,
			Score:              0.0,
			MissingIndications: missingFromTag,
		}
	}

	// No tag table and no exact / substring match → all rule
	// indications are missing.
	return MatchResult{
		Type:               MatchNone,
		Score:              0.0,
		MissingIndications: copyStringSlice(ruleIndications),
	}
}

// intersectTags walks patient indications, looks up their tag sets,
// and returns the intersection with the rule's tag set.  Order is
// stable (patient-side iteration order, deduped).
func intersectTags(ruleTags []string, patientIndications []string, tagTable *IndicationTagTable) []string {
	if len(ruleTags) == 0 || len(patientIndications) == 0 {
		return nil
	}
	ruleSet := make(map[string]struct{}, len(ruleTags))
	for _, t := range ruleTags {
		ruleSet[normaliseTag(t)] = struct{}{}
	}
	seen := make(map[string]struct{})
	var out []string
	for _, pat := range patientIndications {
		patTags := tagTable.Lookup(pat)
		for _, t := range patTags {
			nt := normaliseTag(t)
			if _, ok := ruleSet[nt]; !ok {
				continue
			}
			if _, dup := seen[nt]; dup {
				continue
			}
			seen[nt] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Normalisation helpers (package-private, reused by tests)
// ---------------------------------------------------------------------------

// normaliseIndication is the canonical form used for matching.  It
// trims surrounding whitespace and lowercases; we deliberately do not
// strip punctuation because the rule side may rely on it (e.g. "II
// 型糖尿病" must not collide with "I 型糖尿病").
func normaliseIndication(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// normaliseTag is even more aggressive: trim + lowercase + drop
// internal whitespace.  Tags are short single-token labels so the
// "drop whitespace" step is safe.
func normaliseTag(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), " ", "")
}

// normaliseTagSlice drops empty / whitespace-only entries from in and
// returns a fresh slice.  The original case is preserved so the
// caller (UI, JSONL trace) can render tags verbatim; case
// normalisation is the job of normaliseTag, applied at comparison
// time only.  The result preserves input order so the YAML row order
// is the source of truth.
func normaliseTagSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, t := range in {
		if strings.TrimSpace(t) == "" {
			continue
		}
		out = append(out, strings.TrimSpace(t))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// copyStringSlice returns a fresh copy of in.  Used to defensively
// isolate caller-owned slices before stuffing them into
// MissingIndications, so the caller can mutate the original without
// affecting the result.
func copyStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
