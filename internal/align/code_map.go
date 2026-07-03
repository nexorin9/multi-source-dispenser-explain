// code_map.go: M2 deep-dive segment A (task 15).
//
// Carves the DrugCode 双向映射 logic out of normalize.go into its own
// module so that the public surface (CodeMap, Load, Resolve,
// ResolveByNationalCode) lives in one place and is independently
// verifiable.  The original entries in normalize.go are still re-exported
// by types.go and normalize.go — this file OWNS the implementation.
//
// API contract (the four entry points the test file exercises):
//
//   - Load(path string) (*CodeMap, error)
//       Read a YAML file and parse it into a CodeMap.  Returns
//       ErrCodeMapEmpty when the file has zero valid entries.
//
//   - (*CodeMap).Resolve(internal DrugCode) (DrugCode, CodeResolution)
//       院内码 → 国家码 with a three-level fallback chain:
//         1) exact map hit on the internal-side key
//         2) fuzzy prefix match (≥3 chars) over the internal-side keys
//         3) verbatim return of the input + CodeResolvedNone
//       The empty input is short-circuited to ("", CodeResolvedEmpty)
//       so the priority state machine (task 6) can tell "no code given"
//       apart from "code given but unmapped".
//
//   - (*CodeMap).ResolveByNationalCode(national DrugCode) (DrugCode, CodeResolution)
//       国家码 → 院内码, mirroring the same three-level chain on the
//       national-side table.
//
//   - (*CodeMap).Warnings() []string
//       Read-only access to the structured warnings emitted during
//       Resolve / ResolveByNationalCode.  Callers (engine, CLI,
//       verifier) fan these into the trace JSONL (task 10) and the
//       evidence bundle (task 11) without any further wiring.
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

	"multi-source-dispenser-explain/internal/model"
)

// ---------------------------------------------------------------------------
// CodeMapEntry / CodeMap / NewCodeMap
// ---------------------------------------------------------------------------

// CodeMapEntry is one bidirectional mapping between 院内码 and 国家码.
//
// Either side may be empty to express "this code has no counterpart" —
// the loader treats such rows as unidirectional bridge entries and skips
// them from the lookup tables, but still keeps them in Warnings so the
// verifier can flag the discrepancy (task 11).
type CodeMapEntry struct {
	Internal    model.DrugCode `json:"internal"    yaml:"internal"`
	National    model.DrugCode `json:"national"    yaml:"national"`
	Description string         `json:"description,omitempty" yaml:"description,omitempty"`
}

// CodeMap is the in-memory representation of samples/code_map.yaml.
//
// Both maps are populated from the same entry list so that lookups in
// either direction run in O(1) after the initial load.  Fuzzy-prefix
// fallback is provided by the Resolve helpers (see below).  Warnings
// collected during Load / Resolve are kept on the struct rather than
// returned to the caller, so the engine can attach them to the trace
// without having to thread a *[]string everywhere.
type CodeMap struct {
	ByInternal map[model.DrugCode]CodeMapEntry `json:"by_internal" yaml:"by_internal"`
	ByNational map[model.DrugCode]CodeMapEntry `json:"by_national" yaml:"by_national"`

	// warnings is a private, append-only log surfaced via Warnings().
	// Each entry is a single line of structured text — the verifier
	// bundles them as-is into the evidence package (task 11).
	warnings []string
}

// NewCodeMap builds an empty CodeMap.  Prefer Load / LoadFromFile from
// YAML data; this is exposed for tests that want to hand-craft an
// in-memory map (e.g. baseline_diff_test.go / task 30).
func NewCodeMap() *CodeMap {
	return &CodeMap{
		ByInternal: make(map[model.DrugCode]CodeMapEntry),
		ByNational: make(map[model.DrugCode]CodeMapEntry),
	}
}

// ErrCodeMapEmpty is returned when YAML provides zero valid entries
// (or every entry has an empty internal/national side).  It is a
// sentinel so callers can errors.Is it.
var ErrCodeMapEmpty = errors.New("align: code_map.yaml contains zero valid entries")

// ---------------------------------------------------------------------------
// CodeResolution enum
// ---------------------------------------------------------------------------

// CodeResolution is a closed enum tracking how a drug-code lookup was
// resolved by the code map.  Task 10 includes it in the JSONL trace
// (source_field_trace.resolved_by) and task 20 lists it under
// "字段冲突源对照表".
type CodeResolution string

const (
	CodeResolvedExact CodeResolution = "exact"
	CodeResolvedFuzzy CodeResolution = "fuzzy"
	CodeResolvedNone  CodeResolution = "none"
	CodeResolvedEmpty CodeResolution = "empty"
)

// ---------------------------------------------------------------------------
// Load / LoadFromFile
// ---------------------------------------------------------------------------

// Load reads YAML bytes from the named file and parses them into a
// CodeMap.  Returns ErrCodeMapEmpty if no usable entries were found.
//
// The implementation lives here (rather than in normalize.go) so that
// code_map.go owns the entire bidirectional-mapping surface; the rest
// of the package only consumes *CodeMap.
func Load(path string) (*CodeMap, error) {
	if path == "" {
		return nil, ErrCodeMapEmpty
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("align: read code map %s: %w", path, err)
	}
	return parseCodeMapYAML(data)
}

// parseCodeMapYAML is the shared parsing core used by both Load
// (file path) and any future in-memory constructor (e.g. tests that
// build a CodeMap from a yaml snippet directly).  Kept private to
// discourage hand-crafting entries outside of YAML fixtures — the
// audit story depends on the YAML being the source of truth.
func parseCodeMapYAML(data []byte) (*CodeMap, error) {
	var entries []CodeMapEntry
	if err := yaml.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("align: code_map YAML parse: %w", err)
	}
	cm := NewCodeMap()
	for i, e := range entries {
		if e.Internal == "" || e.National == "" {
			cm.warnings = append(cm.warnings, fmt.Sprintf(
				"code_map: entry[%d] has empty internal or national side; skipped (description=%q)",
				i, e.Description))
			continue
		}
		cm.ByInternal[e.Internal] = e
		cm.ByNational[e.National] = e
	}
	if len(cm.ByInternal) == 0 {
		return nil, ErrCodeMapEmpty
	}
	return cm, nil
}

// ---------------------------------------------------------------------------
// Resolve / ResolveByNationalCode
// ---------------------------------------------------------------------------

// minFuzzyPrefixLen is the documented fuzzy-match threshold: prefixes
// shorter than this fall through to the failure path.  Documented in
// spec.md and the README demo commands.
const minFuzzyPrefixLen = 3

// Resolve performs internal → national lookup with the three-level
// fallback chain:
//
//	exact map hit → fuzzy prefix (≥3 chars) → verbatim input + none
//
// The returned CodeResolution tells the caller which path was taken; the
// JSONL trace (task 10) carries that exact value in
// source_field_trace.resolved_by.  Warnings are appended to the
// CodeMap's internal log so the verifier (task 11) can surface them
// in the evidence bundle.
func (cm *CodeMap) Resolve(internal model.DrugCode) (model.DrugCode, CodeResolution) {
	if internal == "" {
		return "", CodeResolvedEmpty
	}
	if cm == nil {
		return internal, CodeResolvedNone
	}
	if e, ok := cm.ByInternal[internal]; ok && e.National != "" {
		return e.National, CodeResolvedExact
	}
	if cand := fuzzyPrefixMatch(internal, cm.ByInternal, minFuzzyPrefixLen); cand != "" {
		cm.warnings = append(cm.warnings, fmt.Sprintf(
			"code_map.Resolve: fuzzy match for %q → %q", internal, cand))
		return cand, CodeResolvedFuzzy
	}
	cm.warnings = append(cm.warnings, fmt.Sprintf(
		"code_map.Resolve: no match for %q; returned verbatim with CodeResolvedNone", internal))
	return internal, CodeResolvedNone
}

// ResolveByNationalCode is the inverse of Resolve: 国家码 → 院内码.
// Same three-level fallback chain.  Warnings are accumulated in the
// same log so the verifier sees a single ordered list per CodeMap.
func (cm *CodeMap) ResolveByNationalCode(national model.DrugCode) (model.DrugCode, CodeResolution) {
	if national == "" {
		return "", CodeResolvedEmpty
	}
	if cm == nil {
		return national, CodeResolvedNone
	}
	if e, ok := cm.ByNational[national]; ok && e.Internal != "" {
		return e.Internal, CodeResolvedExact
	}
	if cand := fuzzyPrefixMatch(national, cm.ByNational, minFuzzyPrefixLen); cand != "" {
		cm.warnings = append(cm.warnings, fmt.Sprintf(
			"code_map.ResolveByNationalCode: fuzzy match for %q → %q", national, cand))
		return cand, CodeResolvedFuzzy
	}
	cm.warnings = append(cm.warnings, fmt.Sprintf(
		"code_map.ResolveByNationalCode: no match for %q; returned verbatim with CodeResolvedNone", national))
	return national, CodeResolvedNone
}

// Warnings returns a copy of the warnings accumulated during Load /
// Resolve / ResolveByNationalCode.  Callers can fan the slice into the
// trace JSONL or the verifier report without worrying about the
// underlying slice being mutated by concurrent Resolve calls.
func (cm *CodeMap) Warnings() []string {
	if cm == nil {
		return nil
	}
	out := make([]string, len(cm.warnings))
	copy(out, cm.warnings)
	return out
}

// ResetWarnings clears the warnings slice.  Used by the engine between
// independent dispenses (task 8 / task 28) so warnings from one
// dispense do not bleed into the next.
func (cm *CodeMap) ResetWarnings() {
	if cm == nil {
		return
	}
	cm.warnings = cm.warnings[:0]
}

// fuzzyPrefixMatch walks the map for the first key whose name starts
// with the query (length ≥ minLen).  Iteration order over a map is
// undefined, so callers must not depend on which candidate is
// selected when more than one prefix matches — see code_map_test.go
// for the deterministic single-candidate fixture that pins this
// contract.
//
// Returns the matched *value* (the counterpart code), not the key.
func fuzzyPrefixMatch(query model.DrugCode, table map[model.DrugCode]CodeMapEntry, minLen int) model.DrugCode {
	if len(query) < minLen {
		return ""
	}
	for k, e := range table {
		if !strings.HasPrefix(string(k), string(query)) {
			continue
		}
		// We picked the internal-side key, so we must return the
		// counterpart — but we don't know which side we're on; use the
		// entry's stored value to disambiguate.
		if k == e.Internal {
			return e.National
		}
		if k == e.National {
			return e.Internal
		}
	}
	return ""
}
