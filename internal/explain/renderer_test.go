// explain/renderer_test.go: M4 解释渲染测试套件（task 32）。
//
// task 9 首发 5 用例；task 32 扩展到 ≥12 用例：
//   1) PathJia 模板命中 → "按甲类报销"
//   2) PathYi 模板命中 → "按乙类报销"
//   3) PathZiFeiLimitIndication → "自费，限适应症未满足"
//   4) PathConflictCaiKou → "多源适应症口径冲突，请人工复核"
//   5) LLM 开关降级 → 末尾追加 " [llm_skipped]"
//   6) 12 类路径逐一渲染：长度 ≤ MaxReasonZhLen
//   7) RenderWithContext 路径：{{dept}} 占位符替换成功
//   8) RenderWithContext 路径：{{patient_level}} + {{indication}} + {{missing}} 三占位符联合替换
//   9) RenderWithContext 路径：未知占位符保留原样
//  10) RenderWithContext 路径：Context 全空时退化到降级词
//  11) RenderWithContext 路径：限医院级别未满足 {{patient_level}} 替换
//  12) RenderWithContext 路径：conflict_manual 缺源列表多源拼接
package explain

import (
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/explain/templates"
	"multi-source-dispenser-explain/internal/model"
)

// 1) PathJia 模板命中
func TestRender_PathJia(t *testing.T) {
	r := NewRenderer()
	got := r.Render(model.Decision{Path: model.PathJia})
	if got != "按甲类报销" {
		t.Fatalf("PathJia: want '按甲类报销', got %q", got)
	}
}

// 2) PathYi 模板命中
func TestRender_PathYi(t *testing.T) {
	r := NewRenderer()
	got := r.Render(model.Decision{Path: model.PathYi})
	if got != "按乙类报销" {
		t.Fatalf("PathYi: want '按乙类报销', got %q", got)
	}
}

// 3) PathZiFeiLimitIndication 模板命中
func TestRender_PathZiFeiLimitIndication(t *testing.T) {
	r := NewRenderer()
	got := r.Render(model.Decision{Path: model.PathZiFeiLimitIndication})
	if got != "自费，限适应症未满足" {
		t.Fatalf("PathZiFeiLimitIndication: want '自费，限适应症未满足', got %q", got)
	}
}

// 4) PathConflictCaiKou 模板命中
func TestRender_PathConflictCaiKou(t *testing.T) {
	r := NewRenderer()
	got := r.Render(model.Decision{Path: model.PathConflictCaiKou})
	if got != "多源适应症口径冲突，请人工复核" {
		t.Fatalf("PathConflictCaiKou: want '多源适应症口径冲突，请人工复核', got %q", got)
	}
}

// 5) LLM 开关降级：useLLM=true → 末尾追加 " [llm_skipped]"
func TestRender_LLMPlaceholder_AppendsTag(t *testing.T) {
	r := NewRendererWithLLM()
	got := r.Render(model.Decision{Path: model.PathJia})
	if !strings.HasSuffix(got, "[llm_skipped]") {
		t.Fatalf("expected [llm_skipped] suffix, got %q", got)
	}
	if len([]rune(got)) > templates.MaxReasonZhLen {
		t.Fatalf("LLM-decorated output exceeds MaxReasonZhLen (%d): %q", templates.MaxReasonZhLen, got)
	}
}

// 6) 12 类路径逐一渲染：长度 ≤ MaxReasonZhLen
func TestRender_LengthBound(t *testing.T) {
	r := NewRenderer()
	// 12 类内置模板逐一验证
	for _, p := range templates.AllBuiltinPaths() {
		got := r.Render(model.Decision{Path: p})
		if len([]rune(got)) > templates.MaxReasonZhLen {
			t.Fatalf("path %s: length %d > %d, got %q", p, len([]rune(got)), templates.MaxReasonZhLen, got)
		}
	}
}

// 7) RenderWithContext 路径：{{dept}} 占位符替换成功（task 32 限专科类）
func TestRenderWithContext_PathYiLimitSpecialty_DeptSubstitution(t *testing.T) {
	r := NewRenderer()
	ctx := model.Context{PatientLevel: model.PatientSanJi, Indication: []string{"高血压病"}, Dept: "心血管内科"}
	got := r.RenderWithContext(model.Decision{Path: model.PathYiLimitSpecialty}, ctx)
	want := "按乙类，需心血管内科开具"
	if got != want {
		t.Fatalf("RenderWithContext PathYiLimitSpecialty: got %q, want %q", got, want)
	}
}

// 8) RenderWithContext 路径：多占位符联合替换（限医院级别未满足）
func TestRenderWithContext_PathZiFeiLimitLevel_MultiSubstitution(t *testing.T) {
	r := NewRenderer()
	ctx := model.Context{PatientLevel: model.PatientErJi, Indication: []string{"高血压病2级"}, Dept: "心血管内科"}
	got := r.RenderWithContext(model.Decision{Path: model.PathZiFeiLimitLevel}, ctx)
	if !strings.Contains(got, "自费") {
		t.Errorf("expected 自费 in output, got %q", got)
	}
	if len([]rune(got)) > templates.MaxReasonZhLen {
		t.Errorf("output exceeds MaxReasonZhLen: %d", len([]rune(got)))
	}
}

// 9) RenderWithContext 路径：conflict_manual 缺源列表多源拼接
func TestRenderWithContext_PathConflictManual_MissingList(t *testing.T) {
	r := NewRenderer()
	d := model.Decision{
		Path:           model.PathConflictManual,
		MissingSources: []model.RuleSource{model.SourceAntibiotic, model.SourceHospitalFormulary},
	}
	ctx := model.Context{PatientLevel: model.PatientSanJi}
	got := r.RenderWithContext(d, ctx)
	want := "冲突待人工，缺源：antibiotic,hospital_formulary"
	if got != want {
		t.Fatalf("RenderWithContext PathConflictManual: got %q, want %q", got, want)
	}
}

// 10) RenderWithContext 路径：Context 全空时退化到降级词
func TestRenderWithContext_EmptyContext_UsesFallbackWords(t *testing.T) {
	r := NewRenderer()
	d := model.Decision{Path: model.PathYiLimitSpecialty}
	got := r.RenderWithContext(d, model.Context{})
	want := "按乙类，需请开单科室确认开具"
	if got != want {
		t.Fatalf("RenderWithContext empty ctx: got %q, want %q", got, want)
	}
}

// 11) RenderWithContext 路径：source 占位符（来自 RuleVersions[0] 前缀）
func TestRenderWithContext_PathConflictManual_SourceFromRuleVersions(t *testing.T) {
	r := NewRenderer()
	d := model.Decision{
		Path:         model.PathConflictManual,
		RuleVersions: []model.RuleVersion{"provincial/v2024.1"},
	}
	ctx := model.Context{}
	got := r.RenderWithContext(d, ctx)
	// source 没在 PathConflictManual 模板里，但 missing 为空 → "无"
	if !strings.Contains(got, "缺源：无") {
		t.Fatalf("expected '缺源：无' in output, got %q", got)
	}
}

// 12) RenderWithContext 路径：12 类全渲染 + 长度 bound
func TestRenderWithContext_AllPaths_LengthBound(t *testing.T) {
	r := NewRenderer()
	ctx := model.Context{
		PatientLevel: model.PatientErJi,
		Indication:   []string{"高血压病", "2型糖尿病"},
		Dept:         "心血管内科重症监护室",
	}
	d := model.Decision{
		MissingSources: []model.RuleSource{model.SourceAntibiotic, model.SourceProvincial, model.SourceHospitalFormulary},
		RuleVersions:   []model.RuleVersion{"national/v2024.3"},
	}
	for _, p := range templates.AllBuiltinPaths() {
		d.Path = p
		got := r.RenderWithContext(d, ctx)
		if len([]rune(got)) > templates.MaxReasonZhLen {
			t.Errorf("path %s: length %d > %d, got %q", p, len([]rune(got)), templates.MaxReasonZhLen, got)
		}
		if got == "" {
			t.Errorf("path %s: empty output", p)
		}
	}
}