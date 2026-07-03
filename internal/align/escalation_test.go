// escalation_test.go: task 21 (M2 deep-dive G) 缺源升级策略 4 档测试。
//
// 4 个核心用例（与 task spec 严格对齐）：
//  1. 缺 1 源 → risk 上调 1 档 + reason_zh 追加「<src>缺失 <ver>」
//  2. 缺 2 源 → risk 上调 2 档 + reason_zh 追加「<srcA>+<srcB>缺失」
//  3. 缺 3 源 → 仅剩 1 源 → decision.path 改为「冲突_待人工」
//  4. 缺 4 源 → 返回 ErrAllSourcesMissing（不留 Decision）
//
// 辅以若干边界用例：
//  - 0 源缺失（no-op）
//  - nil Decision（defensive fallback）
//  - 1 源缺失但 RuleVersions 缺失对应槽位（version="" 路径）
//  - 1 源缺失从 yellow 起步（验证升级到 red 而非"再 +1 档"）
//  - 2 源缺失从 yellow 起步（验证 risk 已被强制为 red + 无 overshoot）
//  - 3 源缺失 reason_zh 包含「仅剩 <src>」（审计可读性）
//  - 4 源缺失时原 Decision 字段不被改写（errors.Is 链路清晰）
package align

import (
	"errors"
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/model"
)

// buildCleanDecision returns a baseline 甲类 / RiskNone Decision with
// the canonical 4-version rule version list populated.  Each test
// mutates a copy of this baseline so the assertion surfaces are easy
// to read.
func buildCleanDecision() *model.Decision {
	return &model.Decision{
		Path:     model.PathJia,
		RiskLevel: model.RiskNone,
		ReasonZh: "按甲类",
		RuleVersions: []model.RuleVersion{
			model.RuleVersion("v2024.1"),
			model.RuleVersion("v2024.Q1"),
			model.RuleVersion("v2024.H1"),
			model.RuleVersion("v2024.AB"),
		},
	}
}

// ---------------------------------------------------------------------------
// 4 个核心用例
// ---------------------------------------------------------------------------

// TestEscalationPolicy_OneMissing_EscalatesOneStep 覆盖 task 21 step 2
// 的 case 1：缺 1 源 → risk 上调 1 档（none→yellow）+ reason_zh 追加。
func TestEscalationPolicy_OneMissing_EscalatesOneStep(t *testing.T) {
	dec := buildCleanDecision()
	missing := []model.RuleSource{model.SourceAntibiotic}

	got, err := EscalationPolicy(dec, missing)
	if err != nil {
		t.Fatalf("EscalationPolicy returned unexpected error: %v", err)
	}
	if got == nil {
		t.Fatal("EscalationPolicy returned nil Decision on success path")
	}
	if got.RiskLevel != model.RiskYellow {
		t.Errorf("RiskLevel: want %q, got %q", model.RiskYellow, got.RiskLevel)
	}
	if got.Path != model.PathJia {
		t.Errorf("Path should be untouched: want %q, got %q", model.PathJia, got.Path)
	}
	if !strings.Contains(got.ReasonZh, "antibiotic") {
		t.Errorf("ReasonZh should contain missing source name %q, got %q",
			model.SourceAntibiotic, got.ReasonZh)
	}
	if !strings.Contains(got.ReasonZh, "v2024.AB") {
		t.Errorf("ReasonZh should contain missing source version %q, got %q",
			"v2024.AB", got.ReasonZh)
	}
	if !strings.Contains(got.ReasonZh, "缺失") {
		t.Errorf("ReasonZh should contain 缺失 marker, got %q", got.ReasonZh)
	}
	if len(got.MissingSources) != 1 || got.MissingSources[0] != model.SourceAntibiotic {
		t.Errorf("MissingSources: want [%q], got %v", model.SourceAntibiotic, got.MissingSources)
	}
}

// TestEscalationPolicy_TwoMissing_EscalatesTwoSteps 覆盖 case 2：
// 缺 2 源 → risk 上调 2 档（none→red）+ reason_zh 用「A+B缺失」格式。
func TestEscalationPolicy_TwoMissing_EscalatesTwoSteps(t *testing.T) {
	dec := buildCleanDecision()
	missing := []model.RuleSource{model.SourceProvincial, model.SourceAntibiotic}

	got, err := EscalationPolicy(dec, missing)
	if err != nil {
		t.Fatalf("EscalationPolicy returned unexpected error: %v", err)
	}
	if got == nil {
		t.Fatal("EscalationPolicy returned nil Decision")
	}
	if got.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel: want %q (2-step escalation from none), got %q",
			model.RiskRed, got.RiskLevel)
	}
	if got.Path != model.PathJia {
		t.Errorf("Path should not change in 2-missing case: want %q, got %q",
			model.PathJia, got.Path)
	}
	// Spec format: 「<源名>+<源名>缺失」— must contain both names +
	// a "+" separator + "缺失" suffix.  Source ordering inside the
	// annotation is determined by dedupeAndSortSources (lex order).
	if !strings.Contains(got.ReasonZh, "+") {
		t.Errorf("ReasonZh should contain '+' separator between two missing sources, got %q",
			got.ReasonZh)
	}
	if !strings.Contains(got.ReasonZh, "provincial") {
		t.Errorf("ReasonZh should contain %q, got %q", model.SourceProvincial, got.ReasonZh)
	}
	if !strings.Contains(got.ReasonZh, "antibiotic") {
		t.Errorf("ReasonZh should contain %q, got %q", model.SourceAntibiotic, got.ReasonZh)
	}
	if !strings.Contains(got.ReasonZh, "缺失") {
		t.Errorf("ReasonZh should contain 缺失 marker, got %q", got.ReasonZh)
	}
	if len(got.MissingSources) != 2 {
		t.Errorf("MissingSources length: want 2, got %d (%v)", len(got.MissingSources), got.MissingSources)
	}
}

// TestEscalationPolicy_ThreeMissing_DegadesToConflictManual 覆盖 case 3：
// 缺 3 源 → 仅剩 1 源 → decision.path 改为 PathConflictManual + 风险
// 等级强制为 red；reason_zh 包含「仅剩 <src>」。
func TestEscalationPolicy_ThreeMissing_DegadesToConflictManual(t *testing.T) {
	dec := buildCleanDecision()
	missing := []model.RuleSource{
		model.SourceProvincial,
		model.SourceHospitalFormulary,
		model.SourceAntibiotic,
	}

	got, err := EscalationPolicy(dec, missing)
	if err != nil {
		t.Fatalf("EscalationPolicy returned unexpected error: %v", err)
	}
	if got == nil {
		t.Fatal("EscalationPolicy returned nil Decision")
	}
	if got.Path != model.PathConflictManual {
		t.Errorf("Path: want %q (3 missing), got %q", model.PathConflictManual, got.Path)
	}
	if got.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel: want %q (forced red on 3-missing), got %q",
			model.RiskRed, got.RiskLevel)
	}
	// The surviving source should appear in the reason_zh with the
	// "仅剩" annotation per audit-trail completeness convention.
	if !strings.Contains(got.ReasonZh, "national") {
		t.Errorf("ReasonZh should mention surviving source %q, got %q",
			model.SourceNational, got.ReasonZh)
	}
	if !strings.Contains(got.ReasonZh, "仅剩") {
		t.Errorf("ReasonZh should contain 「仅剩」 marker, got %q", got.ReasonZh)
	}
	if !strings.Contains(got.ReasonZh, "冲突_待人工") {
		t.Errorf("ReasonZh should reference 冲突_待人工 path, got %q", got.ReasonZh)
	}
	if len(got.MissingSources) != 3 {
		t.Errorf("MissingSources length: want 3, got %d", len(got.MissingSources))
	}
}

// TestEscalationPolicy_FourMissing_ReturnsErrAllSourcesMissing 覆盖
// case 4：缺 4 源 → 返回 ErrAllSourcesMissing，不留 Decision。
func TestEscalationPolicy_FourMissing_ReturnsErrAllSourcesMissing(t *testing.T) {
	dec := buildCleanDecision()
	missing := model.AllRuleSources() // 4 sources

	got, err := EscalationPolicy(dec, missing)
	if err == nil {
		t.Fatal("EscalationPolicy should return error when 4 sources are missing")
	}
	if !errors.Is(err, ErrAllSourcesMissing) {
		t.Errorf("Error: want ErrAllSourcesMissing (errors.Is), got %v", err)
	}
	if got != nil {
		t.Errorf("Decision should be nil on 4-missing path, got %+v", got)
	}
	// Defensive: the original Decision must NOT have been mutated on
	// the error path; we use a fresh copy and verify its fields are
	// unchanged so callers that ignore the error retain a usable
	// decision for fallback rendering.
	if dec.Path != model.PathJia {
		t.Errorf("Original Decision Path mutated on error path: want %q, got %q",
			model.PathJia, dec.Path)
	}
	if dec.RiskLevel != model.RiskNone {
		t.Errorf("Original Decision RiskLevel mutated on error path: want %q, got %q",
			model.RiskNone, dec.RiskLevel)
	}
}

// ---------------------------------------------------------------------------
// 边界 / 防御用例
// ---------------------------------------------------------------------------

// TestEscalationPolicy_NoMissing_NoOp 验证 0 源缺失时 Decision
// 不被改写（no-op path）。
func TestEscalationPolicy_NoMissing_NoOp(t *testing.T) {
	dec := buildCleanDecision()
	got, err := EscalationPolicy(dec, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != dec {
		t.Errorf("0-missing path should return the same pointer, got different pointer")
	}
	if got.RiskLevel != model.RiskNone {
		t.Errorf("RiskLevel should remain %q, got %q", model.RiskNone, got.RiskLevel)
	}
	if got.Path != model.PathJia {
		t.Errorf("Path should remain %q, got %q", model.PathJia, got.Path)
	}
	if strings.Contains(got.ReasonZh, "缺失") {
		t.Errorf("ReasonZh should NOT contain 缺失 marker on 0-missing path, got %q",
			got.ReasonZh)
	}
}

// TestEscalationPolicy_NilDecision_FallsBackSafely 验证 nil Decision
// 输入不会 panic，走「无裁决输入」fallback 路径。
func TestEscalationPolicy_NilDecision_FallsBackSafely(t *testing.T) {
	got, err := EscalationPolicy(nil, []model.RuleSource{model.SourceAntibiotic})
	if err != nil {
		t.Fatalf("unexpected error on nil Decision: %v", err)
	}
	if got == nil {
		t.Fatal("nil Decision fallback should return a structured Decision, got nil")
	}
	if got.Path != model.PathFallback {
		t.Errorf("Path: want %q (fallback), got %q", model.PathFallback, got.Path)
	}
	if got.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel: want %q, got %q", model.RiskRed, got.RiskLevel)
	}
	if !strings.Contains(got.ReasonZh, "无裁决输入") {
		t.Errorf("ReasonZh should explain nil Decision, got %q", got.ReasonZh)
	}
}

// TestEscalationPolicy_OneMissing_VersionMissingOmitsVersionSegment
// 验证：当 Decision.RuleVersions 槽位缺失时，reason_zh 不渲染孤立的
// "缺失 v" 后缀。
func TestEscalationPolicy_OneMissing_VersionMissingOmitsVersionSegment(t *testing.T) {
	dec := &model.Decision{
		Path:      model.PathJia,
		RiskLevel: model.RiskNone,
		ReasonZh:  "按甲类",
		// RuleVersions shorter than 4 → version lookup fails for
		// antibiotic (index 3) and the annotation omits the version.
		RuleVersions: []model.RuleVersion{
			model.RuleVersion("v2024.1"),
			model.RuleVersion("v2024.Q1"),
			model.RuleVersion("v2024.H1"),
		},
	}
	got, err := EscalationPolicy(dec, []model.RuleSource{model.SourceAntibiotic})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(got.ReasonZh, "antibiotic缺失") {
		t.Errorf("ReasonZh should end at 「缺失」 when version is missing, got %q",
			got.ReasonZh)
	}
	if strings.Contains(got.ReasonZh, "缺失 v") {
		t.Errorf("ReasonZh should not render orphan 「缺失 v」, got %q", got.ReasonZh)
	}
}

// TestEscalationPolicy_OneMissing_FromYellowGoesRed 验证：risk 已经
// 是 yellow 时再缺 1 源仍 +1 档到 red（而不是再次 yellow）。
func TestEscalationPolicy_OneMissing_FromYellowGoesRed(t *testing.T) {
	dec := buildCleanDecision()
	dec.RiskLevel = model.RiskYellow
	dec.ReasonZh = "按乙类_限适应症"

	got, err := EscalationPolicy(dec, []model.RuleSource{model.SourceAntibiotic})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel: want %q (yellow + 1 step), got %q",
			model.RiskRed, got.RiskLevel)
	}
	if !strings.Contains(got.ReasonZh, "按乙类_限适应症") {
		t.Errorf("ReasonZh should preserve cascade reason, got %q", got.ReasonZh)
	}
}

// TestEscalationPolicy_TwoMissing_FromRedStaysRed 验证：risk 已经是
// red 时再缺 2 源仍保持 red（不会 overshoot）。
func TestEscalationPolicy_TwoMissing_FromRedStaysRed(t *testing.T) {
	dec := buildCleanDecision()
	dec.RiskLevel = model.RiskRed
	dec.ReasonZh = "按自费_限医院级别"

	got, err := EscalationPolicy(dec, []model.RuleSource{
		model.SourceProvincial,
		model.SourceAntibiotic,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel: want %q (red + 2 steps capped at red), got %q",
			model.RiskRed, got.RiskLevel)
	}
}

// TestEscalationPolicy_DedupeAndSortsMissingSources 验证：传重复 +
// 无序的 missingSources 时，函数内部去重 + 字典序排序，输出稳定。
func TestEscalationPolicy_DedupeAndSortsMissingSources(t *testing.T) {
	dec := buildCleanDecoration_dupsort()
	got, err := EscalationPolicy(dec, []model.RuleSource{
		model.SourceAntibiotic, // duplicate
		model.SourceProvincial,
		model.SourceAntibiotic, // duplicate
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got.MissingSources) != 2 {
		t.Errorf("MissingSources should be deduped to length 2, got %d (%v)",
			len(got.MissingSources), got.MissingSources)
	}
	// Lex-sorted order: antibiotic < provincial.
	if got.MissingSources[0] != model.SourceAntibiotic || got.MissingSources[1] != model.SourceProvincial {
		t.Errorf("MissingSources should be lex-sorted, got %v", got.MissingSources)
	}
}

// buildCleanDecoration_dupsort is a small fixture helper for the
// dedupe/sort test; it deliberately uses a yellow risk level so the
// 1-step escalation reaches red and the test does not depend on
// buildCleanDecision's exact risk level.
func buildCleanDecoration_dupsort() *model.Decision {
	dec := buildCleanDecision()
	dec.RiskLevel = model.RiskYellow
	return dec
}