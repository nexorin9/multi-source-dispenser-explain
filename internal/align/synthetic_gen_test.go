// synthetic_gen_test.go: M2 deep-dive K — 合成 edge case 生成器 + deterministic seed
// 测试套件 (task 25).
//
// Coverage matrix (task 25 强制 2 用例):
//
//	1) TestSyntheticGen_SeedReproducible — 同一 seed 多次调用产生 byte-identical 输出
//	2) TestSyntheticGen_EightCategoriesFiveEach — 8 类 × 5 条 共 ≥40 条 edge case
//
// Plus extra invariant tests (lock down the public surface, similar
// pattern to paths_test.go's "extra property tests" section):
//   - 所有 EdgeCase 的 ExpectedPath / ExpectedRiskLevel 合法
//   - 不同 seed 产生不同输出（即使 bytewise 不同）
//   - ByCategory 与 Cases 切片一致（每条 case 既在 Cases 又在 ByCategory 里）
//   - 类别覆盖：8 类全部出现
//   - 默认 anchor date 解析正确（DefaultAnchorDate）
//   - drug_code / indication / dept / version 全部 <EXAMPLE_*> 占位（反拟真）
//   - sources_missing 类别：1~2 源→Fallback(yellow), 3~4 源→ConflictManual(red)
//   - code_map_cross_system 类别：InternalCode ≠ NationalCode
//   - code_map_fuzzy 类别：两码共享 ≥3 字符前缀
package align

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"multi-source-dispenser-explain/internal/model"
)

// canonicalSeed is the reference seed used by all "deterministic"
// assertions.  Picked so the same generator output is referenced from
// tests, demo.sh scenario A, and property_test.go (task 26).
const canonicalSeed = 42

// isExamplePlaceholder reports whether s starts with "<EXAMPLE_" — the
// 反拟真 sentinel used throughout the synthetic generator.  Used by
// TestSyntheticGen_NoRealDrugCodes to enforce the placeholder policy.
func isExamplePlaceholder(s string) bool {
	return strings.HasPrefix(s, "<EXAMPLE_")
}

// ---------------------------------------------------------------------------
// task 25 强制用例 1 — seed=42 时输出可重现
// ---------------------------------------------------------------------------

func TestSyntheticGen_SeedReproducible(t *testing.T) {
	// First call: capture full JSON serialisation (the most strict
	// reproducibility check — every byte identical).
	list1 := GenerateEdgeCases(canonicalSeed, SyntheticOptions{})
	buf1, err := json.Marshal(list1)
	if err != nil {
		t.Fatalf("first marshal: %v", err)
	}

	// Second + third calls: same seed must produce same bytes.
	list2 := GenerateEdgeCases(canonicalSeed, SyntheticOptions{})
	buf2, _ := json.Marshal(list2)

	list3 := GenerateEdgeCases(canonicalSeed, SyntheticOptions{})
	buf3, _ := json.Marshal(list3)

	if !bytes.Equal(buf1, buf2) {
		t.Errorf("seed=%d call 1 vs call 2: bytes differ\ncall1=%s\ncall2=%s",
			canonicalSeed, buf1, buf2)
	}
	if !bytes.Equal(buf2, buf3) {
		t.Errorf("seed=%d call 2 vs call 3: bytes differ", canonicalSeed)
	}

	// And: with explicit PerCategory=5 + Now=nil, output equals the
	// zero-option call (zero-option is documented to mean "use defaults").
	listExplicit := GenerateEdgeCases(canonicalSeed, SyntheticOptions{PerCategory: 5})
	bufExplicit, _ := json.Marshal(listExplicit)
	if !bytes.Equal(buf1, bufExplicit) {
		t.Errorf("zero-option vs explicit PerCategory=5: bytes differ")
	}

	// Stable derived invariants on the content.
	if list1.Seed != canonicalSeed {
		t.Errorf("Seed = %d, want %d", list1.Seed, canonicalSeed)
	}
	if !list1.GeneratedAt.Equal(DefaultAnchorDate()) {
		t.Errorf("GeneratedAt = %v, want %v (default anchor)", list1.GeneratedAt, DefaultAnchorDate())
	}
}

// ---------------------------------------------------------------------------
// task 25 强制用例 2 — 8 类 × ≥5 共 ≥40 edge case
// ---------------------------------------------------------------------------

func TestSyntheticGen_EightCategoriesFiveEach(t *testing.T) {
	list := GenerateEdgeCases(canonicalSeed, SyntheticOptions{})

	// Total count: 8 categories × defaultPerCategoryCount = 40.
	wantTotal := ExpectedTotalCount(SyntheticOptions{}) // 40
	if got := len(list.Cases); got != wantTotal {
		t.Errorf("len(Cases) = %d, want %d (8 × %d)", got, wantTotal, defaultPerCategoryCount)
	}
	if got := ExpectedTotalCount(SyntheticOptions{}); got != 40 {
		t.Errorf("ExpectedTotalCount(zero options) = %d, want 40", got)
	}

	// All 8 categories present in ByCategory with exactly 5 entries each.
	if got := len(list.ByCategory); got != len(allCategories) {
		t.Errorf("len(ByCategory) = %d, want %d", got, len(allCategories))
	}
	for _, cat := range allCategories {
		entries, ok := list.ByCategory[cat]
		if !ok {
			t.Errorf("ByCategory missing category %q", cat)
			continue
		}
		if got := len(entries); got != defaultPerCategoryCount {
			t.Errorf("ByCategory[%q] len = %d, want %d", cat, got, defaultPerCategoryCount)
		}
	}

	// Cases slice should be the concatenation of ByCategory values
	// (in stable order) — verified by walking both lists in lockstep.
	if got, want := len(list.Cases), len(allCategories)*defaultPerCategoryCount; got != want {
		t.Errorf("Cases length %d, want %d", got, want)
	}

	// Walk: for each category in allCategories, the next
	// defaultPerCategoryCount Cases entries should match ByCategory[cat].
	idx := 0
	for _, cat := range allCategories {
		for j := 0; j < defaultPerCategoryCount; j++ {
			if list.Cases[idx].Category != cat {
				t.Errorf("Cases[%d].Category = %q, want %q", idx, list.Cases[idx].Category, cat)
			}
			idx++
		}
	}

	// PerCategory override: doubling should double total count.
	doubled := GenerateEdgeCases(canonicalSeed, SyntheticOptions{PerCategory: 10})
	if got, want := len(doubled.Cases), 80; got != want {
		t.Errorf("PerCategory=10: len(Cases) = %d, want %d", got, want)
	}
}

// ---------------------------------------------------------------------------
// 自加 invariant: 所有 ExpectedPath / ExpectedRiskLevel 合法
// ---------------------------------------------------------------------------

func TestSyntheticGen_AllExpectedFieldsValid(t *testing.T) {
	list := GenerateEdgeCases(canonicalSeed, SyntheticOptions{})
	for _, ec := range list.Cases {
		if !model.IsValidDecisionPath(ec.ExpectedPath) {
			t.Errorf("%s: ExpectedPath=%q not in closed enum", ec.ID, ec.ExpectedPath)
		}
		if !model.IsValidRiskLevel(ec.ExpectedRiskLevel) {
			t.Errorf("%s: ExpectedRiskLevel=%q not in closed enum", ec.ID, ec.ExpectedRiskLevel)
		}
		// Description non-empty (used for human-readable failure messages).
		if ec.Description == "" {
			t.Errorf("%s: Description empty", ec.ID)
		}
		// ID has the canonical "<category>#<index>" shape.
		if !strings.Contains(ec.ID, "#") {
			t.Errorf("%s: ID missing '#' separator", ec.ID)
		}
	}
}

// ---------------------------------------------------------------------------
// 自加 invariant: 不同 seed 产生不同输出
// ---------------------------------------------------------------------------

func TestSyntheticGen_DifferentSeedDifferentOutput(t *testing.T) {
	a := GenerateEdgeCases(42, SyntheticOptions{})
	b := GenerateEdgeCases(43, SyntheticOptions{})
	if a.Seed == b.Seed {
		t.Errorf("Seed fields equal despite different seeds")
	}
	bufA, _ := json.Marshal(a)
	bufB, _ := json.Marshal(b)
	if bytes.Equal(bufA, bufB) {
		t.Errorf("seed 42 vs 43 produced byte-identical output")
	}
	// Same seed, different PerCategory → different output (length differs).
	c := GenerateEdgeCases(42, SyntheticOptions{PerCategory: 10})
	bufC, _ := json.Marshal(c)
	if len(bufC) <= len(bufA) {
		t.Errorf("PerCategory=10 should produce larger output than default 5; len=%d vs %d", len(bufC), len(bufA))
	}
}

// ---------------------------------------------------------------------------
// 自加 invariant: drug_code / indication / dept 全部 <EXAMPLE_*> 占位
// ---------------------------------------------------------------------------

func TestSyntheticGen_NoRealDrugCodes(t *testing.T) {
	list := GenerateEdgeCases(canonicalSeed, SyntheticOptions{})
	for _, ec := range list.Cases {
		if !isExamplePlaceholder(string(ec.DrugCode)) {
			t.Errorf("%s: DrugCode=%q missing <EXAMPLE_> prefix", ec.ID, ec.DrugCode)
		}
		if !isExamplePlaceholder(string(ec.InternalCode)) {
			t.Errorf("%s: InternalCode=%q missing <EXAMPLE_> prefix", ec.ID, ec.InternalCode)
		}
		if !isExamplePlaceholder(string(ec.NationalCode)) {
			t.Errorf("%s: NationalCode=%q missing <EXAMPLE_> prefix", ec.ID, ec.NationalCode)
		}
		// indication & dept: any non-empty string must also be a placeholder.
		for _, ind := range ec.Context.Indication {
			if !isExamplePlaceholder(ind) {
				t.Errorf("%s: indication=%q missing <EXAMPLE_> prefix", ec.ID, ind)
			}
		}
		if ec.Context.Dept != "" && !isExamplePlaceholder(ec.Context.Dept) {
			t.Errorf("%s: dept=%q missing <EXAMPLE_> prefix", ec.ID, ec.Context.Dept)
		}
	}
}

// ---------------------------------------------------------------------------
// 自加 invariant: sources_missing 类别升级规则正确
// 1~2 源 → Fallback(yellow); 3~4 源 → ConflictManual(red)
// ---------------------------------------------------------------------------

func TestSyntheticGen_SourcesMissingEscalation(t *testing.T) {
	list := GenerateEdgeCases(canonicalSeed, SyntheticOptions{})
	missing := list.ByCategory[catSourcesMissing]
	if len(missing) != defaultPerCategoryCount {
		t.Fatalf("len(sources_missing) = %d, want %d", len(missing), defaultPerCategoryCount)
	}
	for _, ec := range missing {
		n := len(ec.MissingSources)
		switch {
		case n == 1 || n == 2:
			if ec.ExpectedPath != model.PathFallback {
				t.Errorf("%s: %d sources missing → ExpectedPath=%q, want %q",
					ec.ID, n, ec.ExpectedPath, model.PathFallback)
			}
			if ec.ExpectedRiskLevel != model.RiskYellow {
				t.Errorf("%s: %d sources missing → ExpectedRiskLevel=%q, want yellow",
					ec.ID, n, ec.ExpectedRiskLevel)
			}
		case n == 3 || n == 4:
			if ec.ExpectedPath != model.PathConflictManual {
				t.Errorf("%s: %d sources missing → ExpectedPath=%q, want %q",
					ec.ID, n, ec.ExpectedPath, model.PathConflictManual)
			}
			if ec.ExpectedRiskLevel != model.RiskRed {
				t.Errorf("%s: %d sources missing → ExpectedRiskLevel=%q, want red",
					ec.ID, n, ec.ExpectedRiskLevel)
			}
		default:
			t.Errorf("%s: unexpected missing count %d", ec.ID, n)
		}
		// MissingSources 内容必须是 Source 闭集中的真实 source。
		for _, m := range ec.MissingSources {
			if !isKnownSource(m) {
				t.Errorf("%s: MissingSources contains unknown source %q", ec.ID, m)
			}
		}
	}
}

// isKnownSource reports whether s is one of the 4 closed RuleSource values.
// The model package doesn't export a helper, so we replicate the check
// inline (kept private to the test).
func isKnownSource(s model.RuleSource) bool {
	switch s {
	case model.SourceNational, model.SourceProvincial,
		model.SourceHospitalFormulary, model.SourceAntibiotic:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// 自加 invariant: code_map 类别编码映射规则正确
// ---------------------------------------------------------------------------

func TestSyntheticGen_CodeMapCrossSystem_DistinctCodes(t *testing.T) {
	list := GenerateEdgeCases(canonicalSeed, SyntheticOptions{})
	for _, ec := range list.ByCategory[catCodeMapCrossSys] {
		if ec.InternalCode == ec.NationalCode {
			t.Errorf("%s: cross-system case has InternalCode==NationalCode=%q",
				ec.ID, ec.InternalCode)
		}
		if ec.ExpectedPath != model.PathYi {
			t.Errorf("%s: ExpectedPath=%q, want %q", ec.ID, ec.ExpectedPath, model.PathYi)
		}
		if ec.ExpectedRiskLevel != model.RiskNone {
			t.Errorf("%s: ExpectedRiskLevel=%q, want none", ec.ID, ec.ExpectedRiskLevel)
		}
	}
}

func TestSyntheticGen_CodeMapFuzzy_SharedPrefix(t *testing.T) {
	list := GenerateEdgeCases(canonicalSeed, SyntheticOptions{})
	for _, ec := range list.ByCategory[catCodeMapFuzzy] {
		// Strip the closing ">" from each side and confirm both share
		// at least 3 runes of prefix.
		intStr := strings.TrimSuffix(string(ec.InternalCode), ">")
		natStr := strings.TrimSuffix(string(ec.NationalCode), ">")
		intRunes := []rune(intStr)
		natRunes := []rune(natStr)
		shared := 0
		for i := 0; i < len(intRunes) && i < len(natRunes); i++ {
			if intRunes[i] == natRunes[i] {
				shared++
			} else {
				break
			}
		}
		if shared < 3 {
			t.Errorf("%s: InternalCode=%q and NationalCode=%q share only %d chars, want ≥3",
				ec.ID, ec.InternalCode, ec.NationalCode, shared)
		}
		if ec.InternalCode == ec.NationalCode {
			t.Errorf("%s: fuzzy case has equal codes", ec.ID)
		}
	}
}

// ---------------------------------------------------------------------------
// 自加 invariant: DefaultAnchorDate + Options.Now 行为正确
// ---------------------------------------------------------------------------

func TestSyntheticGen_DefaultAndCustomNow(t *testing.T) {
	// Default anchor: 2024-06-01 UTC.
	want := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if got := DefaultAnchorDate(); !got.Equal(want) {
		t.Errorf("DefaultAnchorDate() = %v, want %v", got, want)
	}

	// Zero options → GeneratedAt = default anchor.
	list := GenerateEdgeCases(canonicalSeed, SyntheticOptions{})
	if !list.GeneratedAt.Equal(want) {
		t.Errorf("GeneratedAt = %v, want %v", list.GeneratedAt, want)
	}

	// Custom Now → GeneratedAt reflects the override.
	custom := time.Date(2025, 1, 15, 12, 0, 0, 0, time.UTC)
	listCustom := GenerateEdgeCases(canonicalSeed, SyntheticOptions{Now: &custom})
	if !listCustom.GeneratedAt.Equal(custom) {
		t.Errorf("custom Now: GeneratedAt = %v, want %v", listCustom.GeneratedAt, custom)
	}

	// Same custom Now + same seed → reproducible.
	listCustom2 := GenerateEdgeCases(canonicalSeed, SyntheticOptions{Now: &custom})
	if !listCustom.GeneratedAt.Equal(listCustom2.GeneratedAt) {
		t.Errorf("custom Now not reproducible: %v vs %v", listCustom.GeneratedAt, listCustom2.GeneratedAt)
	}
}

// ---------------------------------------------------------------------------
// 自加 invariant: generatorFor 未知类别返回 stub 而非 nil-deref
// ---------------------------------------------------------------------------

func TestSyntheticGen_UnknownCategoryStub(t *testing.T) {
	stub := generatorFor(edgeCaseCategory("definitely_not_a_real_category"))
	ec := stub(nil, 7, time.Now())
	if ec.Category != "definitely_not_a_real_category" {
		t.Errorf("stub Category = %q, want echo of input", ec.Category)
	}
	if !strings.HasPrefix(ec.ID, "definitely_not_a_real_category#7") {
		t.Errorf("stub ID = %q, want <cat>#<i>", ec.ID)
	}
	if ec.ExpectedPath != model.PathConflictManual {
		t.Errorf("stub ExpectedPath = %q, want ConflictManual", ec.ExpectedPath)
	}
	if ec.ExpectedRiskLevel != model.RiskRed {
		t.Errorf("stub ExpectedRiskLevel = %q, want red", ec.ExpectedRiskLevel)
	}
}

// ---------------------------------------------------------------------------
// 自加 invariant: ID 形如 "<category>#<index>" 且 index 在 [0, perCategory)
// ---------------------------------------------------------------------------

func TestSyntheticGen_IDShape(t *testing.T) {
	list := GenerateEdgeCases(canonicalSeed, SyntheticOptions{PerCategory: 7})
	seen := make(map[string]int, len(list.Cases))
	for _, ec := range list.Cases {
		seen[ec.ID]++
		if !strings.HasPrefix(ec.ID, string(ec.Category)+"#") {
			t.Errorf("ID=%q does not start with Category=%q#", ec.ID, ec.Category)
		}
	}
	// Each (category, index) pair appears exactly once.
	if got, want := len(seen), len(list.Cases); got != want {
		t.Errorf("seen unique IDs = %d, want %d", got, want)
	}
	// With PerCategory=7, total = 56.
	if got, want := len(list.Cases), 56; got != want {
		t.Errorf("PerCategory=7: len(Cases) = %d, want %d", got, want)
	}
}