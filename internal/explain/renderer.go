// Package explain — renderer.go：把 model.Decision 渲染为一行中文 reason_zh。
//
// 渲染流程:
//   1) 按 Decision.Path 查表取 Template；
//   2) 用 Decision / Context / RuleVersions 等字段填占位符；
//   3) useLLM=true 时调用占位 LLM 客户端（始终返回模板原值 + 标记
//      llm_skipped，避免依赖真实 API；这是 research.md §自动化优先
//      的硬纪律：缺失 API key 时仍能完成代码 + 测试 + 降级路径）。
//   4) 长度截断到 MaxReasonZhLen（40 字）。
//
// 输出格式: 纯文本一行；不引任何模板库（不引 text/template，避免
// 引入额外依赖；12 类模板硬编码即可）。task 32 引入占位符替换规则
//（{{drug_name}} {{patient_level}} {{indication}} {{dept}} {{source}} {{missing}}）。
package explain

import (
	"strings"

	"multi-source-dispenser-explain/internal/explain/templates"
	"multi-source-dispenser-explain/internal/model"
)

// Renderer is the top-level entry.  It is stateless; concurrency-safe.
type Renderer struct {
	// UseLLM 开关：默认 false（不依赖真实 API）。
	// 启用时仍走降级路径（返回模板原值 + 标记 llm_skipped）。
	UseLLM bool
}

// NewRenderer 返回默认 Renderer（UseLLM = false）。
func NewRenderer() *Renderer {
	return &Renderer{UseLLM: false}
}

// NewRendererWithLLM 返回启用 LLM 降级占位的 Renderer。
// 当前 LLM 客户端固定返回模板原值；未来 task 12 实装真实 LLM 集成时，
// 只需替换 internal/explain.LLMPlaceholderClient 的实现。
func NewRendererWithLLM() *Renderer {
	return &Renderer{UseLLM: true}
}

// Render 把一条决策渲染为一行中文 reason_zh。
// 行为契约:
//   - 永远返回非空 string；
//   - 长度 ≤ MaxReasonZhLen（40 字）；
//   - useLLM=true 时输出末尾追加 " [llm_skipped]" 标记（≤ 6 字），仍
//     受 MaxReasonZhLen 约束；这是 research.md §审计与留痕 要求的
//     "LLM 路径必须可与纯模板路径区分"。
func (r *Renderer) Render(d model.Decision) string {
	tpl, builtin := templates.TemplateFor(d.Path)
	rendered := templates.RenderSubstitutes(tpl, extractVars(d))

	// LLM 润色（降级占位）：当 useLLM=true 时，调用占位客户端。
	// 真实 LLM 集成不在本轮 scope；占位实现 = 直接 return 模板原值。
	if r.UseLLM {
		rendered = LLMPlaceholderClient{}.Polish(rendered)
	}

	// 截断到 MaxReasonZhLen（按 rune 计，避免中文多字节被截半）。
	runes := []rune(rendered)
	if len(runes) > templates.MaxReasonZhLen {
		runes = runes[:templates.MaxReasonZhLen]
		rendered = string(runes)
	}
	// 防御性：内置模板超长时（不应发生）补省略号。
	if !builtin && len([]rune(rendered)) > templates.MaxReasonZhLen-1 {
		rendered = strings.TrimRight(rendered, "…") + "…"
	}
	return rendered
}

// RenderWithContext 是 task 32 推荐入口：传入 DispenseRecord 的 Context，
// 让 {{patient_level}} / {{indication}} / {{dept}} / {{drug_name}} 占位符
// 真正被填到模板里。无 Context 字段时退化为 Render（占位符取降级词）。
//
// 行为契约同 Render：长度 ≤ MaxReasonZhLen（40 字），useLLM 时末尾追加
// " [llm_skipped]"。
func (r *Renderer) RenderWithContext(d model.Decision, ctx model.Context) string {
	tpl, builtin := templates.TemplateFor(d.Path)
	vars := extractVarsWithContext(d, ctx)
	rendered := templates.RenderSubstitutes(tpl, vars)

	if r.UseLLM {
		rendered = LLMPlaceholderClient{}.Polish(rendered)
	}

	runes := []rune(rendered)
	if len(runes) > templates.MaxReasonZhLen {
		runes = runes[:templates.MaxReasonZhLen]
		rendered = string(runes)
	}
	if !builtin && len([]rune(rendered)) > templates.MaxReasonZhLen-1 {
		rendered = strings.TrimRight(rendered, "…") + "…"
	}
	return rendered
}

// RenderWithRisk 是 Score + Render 的串联便利函数。供 CLI / UI 调用。
// 评分由 internal/risk 包完成，渲染器只做渲染。
func (r *Renderer) RenderWithRisk(d model.Decision) (string, model.RiskLevel) {
	// 调用方应 import internal/risk 并先 Score；这里给一个 fallback
	// 评级，仅在调用方未跑 risk 包时使用，避免循环依赖。
	level := fallbackLevelFor(d.Path)
	return r.Render(d), level
}

// fallbackLevelFor 给 RenderWithRisk 一个内部保守默认值；CLI / UI
// 必须用 internal/risk.ScoreDecision 覆盖此值。
func fallbackLevelFor(p model.DecisionPath) model.RiskLevel {
	switch p {
	case model.PathJia, model.PathYi:
		return model.RiskNone
	case model.PathYiLimitErJi, model.PathYiLimitIndication, model.PathYiLimitSpecialty,
		model.PathFallback:
		return model.RiskYellow
	case model.PathConflictCaiKou, model.PathConflictDuoYuan, model.PathConflictManual,
		model.PathZiFeiLimitLevel, model.PathZiFeiLimitIndication, model.PathZiFeiLimitSpecialty:
		return model.RiskRed
	}
	return model.RiskNone
}

// extractVars 从 Decision 字段提取模板占位符变量（无 Context 字段）。
// 占位符来源:
//   - drug_name, patient_level, indication, dept: 留空（由 Render 走降级词）
//   - source: 第一个 rule 的 source（RuleVersions[0] 前缀）
//   - missing: 缺源列表（逗号分隔，从 MissingSources）
//
// 调用方若有 Context，应使用 RenderWithContext 走 extractVarsWithContext。
func extractVars(d model.Decision) map[string]string {
	v := map[string]string{
		"drug_name":     "",
		"patient_level": "",
		"indication":    "",
		"dept":          "",
		"source":        "",
		"missing":       "",
	}
	fillDecisionVars(v, d)
	return v
}

// extractVarsWithContext 是 task 32 推荐路径：从 Decision + Context 同时
// 抽取占位符变量。drug_name / patient_level / indication / dept 从
// Context 注入，source / missing 从 Decision 注入。
func extractVarsWithContext(d model.Decision, ctx model.Context) map[string]string {
	v := map[string]string{
		"drug_name":     "",
		"patient_level": "",
		"indication":    "",
		"dept":          "",
		"source":        "",
		"missing":       "",
	}
	if ctx.PatientLevel != "" {
		v["patient_level"] = string(ctx.PatientLevel)
	}
	if len(ctx.Indication) > 0 {
		v["indication"] = ctx.Indication[0]
	}
	if ctx.Dept != "" {
		v["dept"] = ctx.Dept
	}
	// drug_name 通常从 Rule.DrugName 注入；当前 Decision 字段未含 drug_name
	// 引用，故留空（走降级词 "缺药名"）。
	fillDecisionVars(v, d)
	return v
}

// fillDecisionVars 抽取 source / missing 两个从 Decision 直接可得的字段。
func fillDecisionVars(v map[string]string, d model.Decision) {
	if len(d.RuleVersions) > 0 {
		// RuleVersions 是 []RuleVersion，元素形如 "provincial/v2024.1"；
		// 取前缀作为 source 占位。
		first := string(d.RuleVersions[0])
		if idx := strings.Index(first, "/"); idx > 0 {
			v["source"] = first[:idx]
		} else {
			v["source"] = first
		}
	}
	if len(d.MissingSources) > 0 {
		miss := make([]string, 0, len(d.MissingSources))
		for _, m := range d.MissingSources {
			miss = append(miss, string(m))
		}
		v["missing"] = strings.Join(miss, ",")
	}
}

// LLMPlaceholderClient 是 LLM 润色的占位实现。当前 task 9 范围
// 内固定返回原值 + 标记 llm_skipped。后续 task（如真有 API key）
// 可替换为真实调用，签名不变。
type LLMPlaceholderClient struct{}

// Polish 把模板渲染后的字符串"润色"。当前实现 = 返回原值 + 后缀
// " [llm_skipped]"。后缀 6 字符（含前导空格）。
// 真实 LLM 接入时，Polish 应:
//   - 校验输入 ≤ 30 字（节省 token）
//   - 调用 LLM（OpenAI / 通义 / Claude 任一）
//   - 截断到 ≤ 40 字
//   - 失败时 fallback 到本占位实现
func (c LLMPlaceholderClient) Polish(s string) string {
	const tag = " [llm_skipped]"
	return s + tag
}
