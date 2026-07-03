// explain/templates/zh_test.go: 12 类模板查表 + 占位符替换的单测（task 32）。
//
// 覆盖：
//   - 12 个 DecisionPath 都有内置模板（无 fallback 走 default）
//   - RenderSubstitutes 6 个占位符替换规则 + 降级词
//   - 每个模板 Text + 展开占位符后 ≤ 40 字（spec.md §M4 硬约束）
//   - 未知占位符原样保留（便于排查拼写错误）
package templates

import (
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/model"
)

// TestTemplateFor_BuiltinHit: 12 类全部 builtin=true，无 fallback。
func TestTemplateFor_BuiltinHit(t *testing.T) {
	paths := []model.DecisionPath{
		model.PathJia, model.PathYi,
		model.PathYiLimitErJi, model.PathYiLimitIndication, model.PathYiLimitSpecialty,
		model.PathZiFeiLimitLevel, model.PathZiFeiLimitIndication, model.PathZiFeiLimitSpecialty,
		model.PathConflictCaiKou, model.PathConflictDuoYuan, model.PathConflictManual,
		model.PathFallback,
	}
	for _, p := range paths {
		tpl, ok := TemplateFor(p)
		if !ok {
			t.Errorf("path %s should be builtin in task 32 12-class set", p)
		}
		if tpl.Text == "" {
			t.Errorf("path %s template text is empty", p)
		}
	}
}

// TestTemplateFor_Fallback: 未知 path 走 fallback。
func TestTemplateFor_Fallback(t *testing.T) {
	tpl, ok := TemplateFor(model.DecisionPath("未知路径"))
	if ok {
		t.Fatalf("unknown path should not be builtin")
	}
	if tpl.Text == "" {
		t.Fatalf("fallback template should not be empty")
	}
}

// TestBuiltinCount_Twelve: 12 类覆盖。
func TestBuiltinCount_Twelve(t *testing.T) {
	if got, want := BuiltinCount(), 12; got != want {
		t.Errorf("BuiltinCount = %d, want %d", got, want)
	}
}

// TestAllBuiltinPaths_Coverage: 12 类覆盖（顺序不敏感）。
func TestAllBuiltinPaths_Coverage(t *testing.T) {
	want := map[model.DecisionPath]bool{
		model.PathJia:                  true,
		model.PathYi:                   true,
		model.PathYiLimitErJi:          true,
		model.PathYiLimitIndication:    true,
		model.PathYiLimitSpecialty:     true,
		model.PathZiFeiLimitLevel:      true,
		model.PathZiFeiLimitIndication: true,
		model.PathZiFeiLimitSpecialty:  true,
		model.PathConflictCaiKou:       true,
		model.PathConflictDuoYuan:      true,
		model.PathConflictManual:       true,
		model.PathFallback:             true,
	}
	got := map[model.DecisionPath]bool{}
	for _, p := range AllBuiltinPaths() {
		got[p] = true
	}
	for p := range want {
		if !got[p] {
			t.Errorf("path %s missing from builtin templates", p)
		}
	}
	if len(got) != len(want) {
		t.Errorf("builtin count = %d, want %d", len(got), len(want))
	}
}

// TestRenderSubstitutes_KnownPlaceholders: 6 类已知占位符替换。
// 注意：完整 6 占位符展开长度受 MaxReasonZhLen=40 截断；本用例验证替换
// 机制本身，把模板压短 + 短值确保不触发截断，便于精确断言。
func TestRenderSubstitutes_KnownPlaceholders(t *testing.T) {
	tpl := Template{Text: "{{drug_name}}/{{patient_level}}/{{indication}}/{{dept}}/{{source}}/{{missing}}"}
	out := RenderSubstitutes(tpl, map[string]string{
		"drug_name":     "D1",
		"patient_level": "二级",
		"indication":    "高血压",
		"dept":          "心内",
		"source":        "pro",
		"missing":       "anti",
	})
	want := "D1/二级/高血压/心内/pro/anti"
	if out != want {
		t.Fatalf("RenderSubstitutes: got %q, want %q", out, want)
	}
}

// TestRenderSubstitutes_EmptyValuesUseFallbackWord: 空值走降级词。
func TestRenderSubstitutes_EmptyValuesUseFallbackWord(t *testing.T) {
	tpl := Template{Text: "按乙类，需{{dept}}开具"}
	out := RenderSubstitutes(tpl, map[string]string{}) // 全部缺
	want := "按乙类，需请开单科室确认开具"
	if out != want {
		t.Fatalf("empty-vars fallback: got %q, want %q", out, want)
	}
}

// TestRenderSubstitutes_UnknownPlaceholderLeftIntact: 未知占位符原样保留。
func TestRenderSubstitutes_UnknownPlaceholderLeftIntact(t *testing.T) {
	tpl := Template{Text: "before {{foo_bar}} after"}
	out := RenderSubstitutes(tpl, map[string]string{})
	if !strings.Contains(out, "{{foo_bar}}") {
		t.Fatalf("truly-unknown placeholder should remain: got %q", out)
	}
}

// TestRenderSubstitutes_LengthBound: 任意模板+vars 渲染后 ≤ 40 字。
func TestRenderSubstitutes_LengthBound(t *testing.T) {
	tpl := Template{Text: "按乙类，需{{dept}}开具"}
	out := RenderSubstitutes(tpl, map[string]string{
		"dept": strings.Repeat("X", 100),
	})
	if len([]rune(out)) > MaxReasonZhLen {
		t.Fatalf("length bound violated: %d > %d", len([]rune(out)), MaxReasonZhLen)
	}
}

// TestBuiltinTemplates_AllWithinMaxLenRaw: 12 类模板 Text 原文 ≤ 40 字。
func TestBuiltinTemplates_AllWithinMaxLenRaw(t *testing.T) {
	for _, p := range AllBuiltinPaths() {
		tpl, _ := TemplateFor(p)
		if n := len([]rune(tpl.Text)); n > MaxReasonZhLen {
			t.Errorf("path %s raw template text length %d > %d: %q", p, n, MaxReasonZhLen, tpl.Text)
		}
	}
}

// TestBuiltinTemplates_AllWithinMaxLenAfterSubstitution: 12 类模板 + 长占位符展开后 ≤ 40 字。
func TestBuiltinTemplates_AllWithinMaxLenAfterSubstitution(t *testing.T) {
	// 构造 "最坏情况" vars：6 个占位符都给最长合法值
	vars := map[string]string{
		"drug_name":     "<EXAMPLE_DRUG_NAME>",
		"patient_level": "二级及以上",
		"indication":    "高血压病2级极高危",
		"dept":          "心血管内科重症监护室",
		"source":        "provincial",
		"missing":       "antibiotic,hospital_formulary",
	}
	for _, p := range AllBuiltinPaths() {
		tpl, _ := TemplateFor(p)
		out := RenderSubstitutes(tpl, vars)
		if n := len([]rune(out)); n > MaxReasonZhLen {
			t.Errorf("path %s expanded length %d > %d: %q", p, n, MaxReasonZhLen, out)
		}
	}
}

// TestRenderSubstitutes_FallbackWordsDefined: 6 类降级词都有定义。
func TestRenderSubstitutes_FallbackWordsDefined(t *testing.T) {
	for _, k := range []string{"drug_name", "patient_level", "indication", "dept", "source", "missing"} {
		if got := fallbackWordFor(k); got == "" {
			t.Errorf("fallback word for %q should not be empty", k)
		}
	}
	// 未知 key 返空串（防御性）
	if got := fallbackWordFor("nonexistent_key"); got != "" {
		t.Errorf("fallback word for unknown key should be empty, got %q", got)
	}
}

// TestRenderSubstitutes_RiskLevelMapping: 12 类 Level 字段映射正确。
func TestRenderSubstitutes_RiskLevelMapping(t *testing.T) {
	cases := map[model.DecisionPath]model.RiskLevel{
		model.PathJia:                  model.RiskNone,
		model.PathYi:                   model.RiskNone,
		model.PathYiLimitErJi:          model.RiskYellow,
		model.PathYiLimitIndication:    model.RiskYellow,
		model.PathYiLimitSpecialty:     model.RiskYellow,
		model.PathZiFeiLimitLevel:      model.RiskRed,
		model.PathZiFeiLimitIndication: model.RiskRed,
		model.PathZiFeiLimitSpecialty:  model.RiskRed,
		model.PathConflictCaiKou:       model.RiskRed,
		model.PathConflictDuoYuan:      model.RiskRed,
		model.PathConflictManual:       model.RiskRed,
		model.PathFallback:             model.RiskYellow,
	}
	for p, want := range cases {
		tpl, ok := TemplateFor(p)
		if !ok {
			t.Errorf("path %s should be builtin", p)
			continue
		}
		if tpl.Level != want {
			t.Errorf("path %s level = %s, want %s", p, tpl.Level, want)
		}
	}
}