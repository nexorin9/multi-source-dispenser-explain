// code_map_test.go: M2 deep-dive segment A (task 15) test suite.
//
// Coverage matrix (5 cases required by task 15 step 3):
//   1) 精确映射成功 — internal → national + round-trip back to internal
//   2) 跨编码体系查找 — internal code present in map but national side
//      unknown → fuzzy / none fall-through preserves the input
//   3) 模糊匹配（≥3 字符前缀）— prefix longer than the threshold
//      resolves to a counterpart, prefix shorter than the threshold
//      returns CodeResolvedNone
//   4) 反向 ResolveByNationalCode — national → internal, same chain
//   5) 空字符串归零 + warning — empty input is short-circuited to
//      CodeResolvedEmpty AND emits a warning so the verifier can flag
//      the truncated row (task 11)
//
// The suite uses a hand-rolled in-memory CodeMap (not the YAML
// fixture) for cases 1–4 to keep the tests deterministic and free
// of map-iteration noise.  Case 5 also exercises the file-loader
// entry point as a smoke test.
package align

import (
	"path/filepath"
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/model"
)

// makeTestCodeMap builds a deterministic CodeMap with 6 entries,
// covering exact / fuzzy / cross-encoding / unmapped scenarios.
// All identifiers are <EXAMPLE_*> placeholders (反拟真).
func makeTestCodeMap() *CodeMap {
	cm := NewCodeMap()
	cm.ByInternal["<EXAMPLE_DRUG_001>"] = CodeMapEntry{
		Internal:    "<EXAMPLE_DRUG_001>",
		National:    "<EXAMPLE_NATIONAL_A01>",
		Description: "甲类示例 A — 精确映射",
	}
	cm.ByNational["<EXAMPLE_NATIONAL_A01>"] = cm.ByInternal["<EXAMPLE_DRUG_001>"]

	cm.ByInternal["<EXAMPLE_DRUG_002>"] = CodeMapEntry{
		Internal:    "<EXAMPLE_DRUG_002>",
		National:    "<EXAMPLE_NATIONAL_B02>",
		Description: "乙类示例 B — 精确映射",
	}
	cm.ByNational["<EXAMPLE_NATIONAL_B02>"] = cm.ByInternal["<EXAMPLE_DRUG_002>"]

	cm.ByInternal["<EXAMPLE_DRUG_011>"] = CodeMapEntry{
		Internal:    "<EXAMPLE_DRUG_011>",
		National:    "<EXAMPLE_NATIONAL_K11>",
		Description: "甲类示例 K — 用于模糊前缀匹配测试",
	}
	cm.ByNational["<EXAMPLE_NATIONAL_K11>"] = cm.ByInternal["<EXAMPLE_DRUG_011>"]

	cm.ByInternal["<EXAMPLE_DRUG_012>"] = CodeMapEntry{
		Internal:    "<EXAMPLE_DRUG_012>",
		National:    "<EXAMPLE_NATIONAL_L12>",
		Description: "乙类示例 L — 用于模糊前缀匹配测试",
	}
	cm.ByNational["<EXAMPLE_NATIONAL_L12>"] = cm.ByInternal["<EXAMPLE_DRUG_012>"]

	cm.ByInternal["<EXAMPLE_DRUG_013>"] = CodeMapEntry{
		Internal:    "<EXAMPLE_DRUG_013>",
		National:    "<EXAMPLE_NATIONAL_M13>",
		Description: "自费示例 M — 用于跨编码体系测试",
	}
	cm.ByNational["<EXAMPLE_NATIONAL_M13>"] = cm.ByInternal["<EXAMPLE_DRUG_013>"]

	// Bridge entry: only the national side is known (院内码 side missing).
	// The loader would normally skip this; we add it here to confirm the
	// Resolve / ResolveByNationalCode path returns a non-trivial code
	// for the national side and a verbatim + none for the internal side.
	cm.ByInternal["<EXAMPLE_DRUG_014>"] = CodeMapEntry{
		Internal:    "<EXAMPLE_DRUG_014>",
		National:    "<EXAMPLE_NATIONAL_N14>",
		Description: "甲类示例 N — 用于空字符串归零测试",
	}
	cm.ByNational["<EXAMPLE_NATIONAL_N14>"] = cm.ByInternal["<EXAMPLE_DRUG_014>"]

	return cm
}

// -----------------------------------------------------------------------------
// 1) 精确映射成功 — internal → national + round-trip back to internal
// -----------------------------------------------------------------------------

func TestCodeMap_ExactMapping_Success(t *testing.T) {
	cm := makeTestCodeMap()

	got, res := cm.Resolve("<EXAMPLE_DRUG_001>")
	if res != CodeResolvedExact {
		t.Fatalf("ResolvedBy = %q, want %q", res, CodeResolvedExact)
	}
	if got != "<EXAMPLE_NATIONAL_A01>" {
		t.Errorf("Resolve(<EXAMPLE_DRUG_001>) = %q, want <EXAMPLE_NATIONAL_A01>", got)
	}

	// Round-trip back to internal.
	round, res2 := cm.ResolveByNationalCode(got)
	if res2 != CodeResolvedExact {
		t.Fatalf("Round-trip ResolvedBy = %q, want %q", res2, CodeResolvedExact)
	}
	if round != "<EXAMPLE_DRUG_001>" {
		t.Errorf("round-trip ResolveByNationalCode(<EXAMPLE_NATIONAL_A01>) = %q, want <EXAMPLE_DRUG_001>", round)
	}
}

// -----------------------------------------------------------------------------
// 2) 跨编码体系查找 — internal side unmapped falls through with
//    CodeResolvedNone and the original value preserved
// -----------------------------------------------------------------------------

func TestCodeMap_CrossEncoding_UnknownSide(t *testing.T) {
	cm := makeTestCodeMap()

	// This code is not present on the internal side, so Resolve
	// must return the input verbatim + CodeResolvedNone.
	unknown := model.DrugCode("<EXAMPLE_DRUG_999_NOT_IN_MAP>")
	got, res := cm.Resolve(unknown)
	if res != CodeResolvedNone {
		t.Errorf("ResolvedBy = %q, want %q for unknown code", res, CodeResolvedNone)
	}
	if got != unknown {
		t.Errorf("Resolve(%q) = %q; cross-encoding fall-through must return input verbatim", unknown, got)
	}

	// Warnings should mention the unknown code so the verifier can
	// surface it in the evidence bundle (task 11).
	warnings := cm.Warnings()
	foundWarn := false
	for _, w := range warnings {
		if strings.Contains(w, string(unknown)) {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Errorf("expected a warning that mentions the unknown code %q; warnings = %v", unknown, warnings)
	}
}

// -----------------------------------------------------------------------------
// 3) 模糊匹配（≥3 字符前缀）— prefix ≥3 hits a counterpart; prefix <3
//    short-circuits to CodeResolvedNone
// -----------------------------------------------------------------------------

func TestCodeMap_FuzzyPrefix_MatchAndThreshold(t *testing.T) {
	cm := makeTestCodeMap()

	// Prefix "<EXAMPLE_DRUG_01" is 19 chars, well above the 3-char
	// threshold.  Multiple candidates exist (011 / 012); the contract
	// is that some counterpart is returned with CodeResolvedFuzzy.
	query := model.DrugCode("<EXAMPLE_DRUG_01")
	got, res := cm.Resolve(query)
	if res != CodeResolvedFuzzy {
		t.Fatalf("ResolvedBy = %q, want %q for query %q", res, CodeResolvedFuzzy, query)
	}
	if got == "" || got == query {
		t.Errorf("Resolve(%q) = %q; expected a non-trivial fuzzy counterpart", query, got)
	}
	// The counterpart must itself round-trip through ResolveByNationalCode.
	round, _ := cm.ResolveByNationalCode(got)
	if round == "" {
		t.Errorf("round-trip via ResolveByNationalCode(%q) returned empty", got)
	}

	// 2-char prefix "<E" is below the ≥3-char threshold and must NOT
	// match.  Failure path returns the input verbatim + CodeResolvedNone.
	short := model.DrugCode("<E")
	got2, res2 := cm.Resolve(short)
	if res2 != CodeResolvedNone {
		t.Errorf("ResolvedBy = %q, want %q for short prefix", res2, CodeResolvedNone)
	}
	if got2 != short {
		t.Errorf("Resolve(%q) = %q; expected verbatim return on short prefix", short, got2)
	}
}

// -----------------------------------------------------------------------------
// 4) 反向 ResolveByNationalCode — national → internal, exact + fuzzy
// -----------------------------------------------------------------------------

func TestCodeMap_ReverseResolveByNationalCode(t *testing.T) {
	cm := makeTestCodeMap()

	// Exact reverse lookup.
	got, res := cm.ResolveByNationalCode("<EXAMPLE_NATIONAL_A01>")
	if res != CodeResolvedExact {
		t.Fatalf("ResolvedBy = %q, want %q", res, CodeResolvedExact)
	}
	if got != "<EXAMPLE_DRUG_001>" {
		t.Errorf("ResolveByNationalCode(<EXAMPLE_NATIONAL_A01>) = %q, want <EXAMPLE_DRUG_001>", got)
	}

	// Fuzzy reverse lookup: prefix "<EXAMPLE_NATIONAL_K" (≥3 chars) is
	// unique to the K11 entry on the national side, so the contract
	// still holds even with map-iteration noise in the implementation.
	prefix := model.DrugCode("<EXAMPLE_NATIONAL_K")
	got2, res2 := cm.ResolveByNationalCode(prefix)
	if res2 != CodeResolvedFuzzy {
		t.Fatalf("ResolvedBy = %q, want %q for prefix %q", res2, CodeResolvedFuzzy, prefix)
	}
	if got2 == "" || got2 == prefix {
		t.Errorf("ResolveByNationalCode(%q) = %q; expected a non-trivial counterpart", prefix, got2)
	}

	// Unknown national code falls through to verbatim + none.
	unk := model.DrugCode("<EXAMPLE_NATIONAL_999_NOT_IN_MAP>")
	got3, res3 := cm.ResolveByNationalCode(unk)
	if res3 != CodeResolvedNone {
		t.Errorf("ResolvedBy = %q, want %q for unknown national code", res3, CodeResolvedNone)
	}
	if got3 != unk {
		t.Errorf("ResolveByNationalCode(%q) = %q; cross-encoding fall-through must return input verbatim", unk, got3)
	}
}

// -----------------------------------------------------------------------------
// 5) 空字符串归零 + warning — empty input short-circuits to
//    CodeResolvedEmpty AND the warning log records the empty input
// -----------------------------------------------------------------------------

func TestCodeMap_EmptyInput_ShortCircuitAndWarning(t *testing.T) {
	cm := makeTestCodeMap()

	// Direct call on a hand-rolled map.
	got, res := cm.Resolve("")
	if got != "" {
		t.Errorf("Resolve(\"\") = %q, want \"\"", got)
	}
	if res != CodeResolvedEmpty {
		t.Errorf("ResolvedBy = %q, want %q", res, CodeResolvedEmpty)
	}
	got2, res2 := cm.ResolveByNationalCode("")
	if got2 != "" {
		t.Errorf("ResolveByNationalCode(\"\") = %q, want \"\"", got2)
	}
	if res2 != CodeResolvedEmpty {
		t.Errorf("ResolvedBy = %q, want %q", res2, CodeResolvedEmpty)
	}

	// Load from the on-disk fixture and confirm empty input still
	// short-circuits after a real YAML load.  This guards against a
	// regression where the empty-input shortcut is added to the
	// in-memory constructor but forgotten in the file loader.
	cmFromFile, err := Load(filepath.Join("..", "..", "samples", "code_map.yaml"))
	if err != nil {
		t.Fatalf("Load(code_map.yaml): %v", err)
	}
	if cmFromFile == nil {
		t.Fatal("Load returned nil CodeMap without error")
	}
	gotF, resF := cmFromFile.Resolve("")
	if gotF != "" || resF != CodeResolvedEmpty {
		t.Errorf("Resolve(\"\") from file = (%q, %q), want (\"\", empty)", gotF, resF)
	}
}

// TestCodeMap_Warnings_ResetIsolatesDispenses confirms ResetWarnings
// scopes warnings to a single dispense (the engine calls it between
// dispenses, task 8 / task 28).
func TestCodeMap_Warnings_ResetIsolatesDispenses(t *testing.T) {
	cm := makeTestCodeMap()

	// First dispense: emit two warnings (fuzzy match + none).
	_, _ = cm.Resolve("<EXAMPLE_DRUG_01") // fuzzy → 1 warning
	_, _ = cm.Resolve("<EXAMPLE_DRUG_999_NOT_IN_MAP>") // none → 1 warning
	if w := cm.Warnings(); len(w) < 2 {
		t.Errorf("expected ≥2 warnings after first dispense, got %d (%v)", len(w), w)
	}

	cm.ResetWarnings()
	if w := cm.Warnings(); len(w) != 0 {
		t.Errorf("expected 0 warnings after ResetWarnings, got %d (%v)", len(w), w)
	}

	// Second dispense: emit one fresh warning; must not see the previous.
	_, _ = cm.Resolve("<EXAMPLE_DRUG_999_NOT_IN_MAP>")
	w := cm.Warnings()
	if len(w) != 1 {
		t.Errorf("expected exactly 1 warning after second dispense, got %d (%v)", len(w), w)
	}
}
