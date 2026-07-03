// Package templates 提供 12 类裁决路径的 reason_zh 模板（task 32）。
//
// task 9 首发 8 类（甲类 / 乙类 / 乙类_限二级以上 / 乙类_限适应症 /
// 自费_限医院级别 / 自费_限适应症 / 冲突_口径冲突 / 缺源_降级裁决）；
// task 32 扩展到 12 类，新增：
//   - 乙类_限专科
//   - 自费_限专科
//   - 冲突_多源冲突
//   - 冲突_待人工
//
// 占位符（task 32 引入替换规则）：
//
//	{{drug_name}}     — 药品名（来自 DispenseRecord.DrugCode 名义名）
//	{{patient_level}} — 患者/本院级别（三级 / 二级 / 一级）
//	{{indication}}    — 临床诊断（首项）
//	{{dept}}          — 开单科室
//	{{source}}        — 主裁决源（从 Decision.RuleVersions[0] 提取）
//	{{missing}}       — 缺源列表（逗号分隔，从 Decision.MissingSources 提取）
//
// reason_zh 长度严格 ≤ 40 字（spec.md §M4 限制），占位符**完全展开后**仍
// 不能超过上限；renderer.go 内有兜底截断。
package templates

import (
	"fmt"
	"strings"

	"multi-source-dispenser-explain/internal/model"
)

// Template is one path → reason_zh 模板。占位符见包级文档。
type Template struct {
	Path   model.DecisionPath
	Level  model.RiskLevel
	Text   string
	MaxLen int // 渲染后 reason_zh 长度上限（默认 40）
}

// MaxReasonZhLen 是 spec.md §M4 强制的 reason_zh 长度上限。
const MaxReasonZhLen = 40

// builtinTemplates 是 12 类裁决路径模板（task 32），按 Path 索引。
//
// 占位符使用原则：
//   - 甲类 / 乙类 / 限医院级别 / 限适应症 / 冲突_口径冲突 / 冲突_多源冲突 /
//     缺源_降级裁决：纯文本模板（无占位符），向后兼容 task 9 的现有单测。
//   - 限专科（乙类_限专科 / 自费_限专科）：含 {{dept}}，由 Renderer 在有
//     Context 时替换；无 Context 时退化为 "请开单科室确认"。
//   - 冲突_待人工：含 {{missing}}，由 extractVars 从 Decision.MissingSources
//     拼接，无缺源时退化为 "无"。
//
// 所有 Text 渲染展开后 ≤ 40 字；单测 assertion 验证。
var builtinTemplates = map[model.DecisionPath]Template{
	model.PathJia: {
		Path:   model.PathJia,
		Level:  model.RiskNone,
		Text:   "按甲类报销",
		MaxLen: 40,
	},
	model.PathYi: {
		Path:   model.PathYi,
		Level:  model.RiskNone,
		Text:   "按乙类报销",
		MaxLen: 40,
	},
	model.PathYiLimitErJi: {
		Path:   model.PathYiLimitErJi,
		Level:  model.RiskYellow,
		Text:   "按乙类，需二级及以上医院执行",
		MaxLen: 40,
	},
	model.PathYiLimitIndication: {
		Path:   model.PathYiLimitIndication,
		Level:  model.RiskYellow,
		Text:   "按乙类，需符合限适应症",
		MaxLen: 40,
	},
	model.PathYiLimitSpecialty: {
		Path:   model.PathYiLimitSpecialty,
		Level:  model.RiskYellow,
		Text:   "按乙类，需{{dept}}开具",
		MaxLen: 40,
	},
	model.PathZiFeiLimitLevel: {
		Path:   model.PathZiFeiLimitLevel,
		Level:  model.RiskRed,
		Text:   "自费，因医院级别未满足",
		MaxLen: 40,
	},
	model.PathZiFeiLimitIndication: {
		Path:   model.PathZiFeiLimitIndication,
		Level:  model.RiskRed,
		Text:   "自费，限适应症未满足",
		MaxLen: 40,
	},
	model.PathZiFeiLimitSpecialty: {
		Path:   model.PathZiFeiLimitSpecialty,
		Level:  model.RiskRed,
		Text:   "自费，限{{dept}}使用",
		MaxLen: 40,
	},
	model.PathConflictCaiKou: {
		Path:   model.PathConflictCaiKou,
		Level:  model.RiskRed,
		Text:   "多源适应症口径冲突，请人工复核",
		MaxLen: 40,
	},
	model.PathConflictDuoYuan: {
		Path:   model.PathConflictDuoYuan,
		Level:  model.RiskRed,
		Text:   "多源规则冲突，请人工复核",
		MaxLen: 40,
	},
	model.PathConflictManual: {
		Path:   model.PathConflictManual,
		Level:  model.RiskRed,
		Text:   "冲突待人工，缺源：{{missing}}",
		MaxLen: 40,
	},
	model.PathFallback: {
		Path:   model.PathFallback,
		Level:  model.RiskYellow,
		Text:   "缺源降级裁决，请核对规则",
		MaxLen: 40,
	},
}

// TemplateFor returns the template for a path.  When the path has no
// entry in builtinTemplates (e.g. a future path outside the 12-class
// closed enum), a fallback template synthesised from the path name is
// returned with ok=false; this is the safety hatch for unknown paths.
func TemplateFor(p model.DecisionPath) (Template, bool) {
	if t, ok := builtinTemplates[p]; ok {
		return t, true
	}
	return Template{
		Path:   p,
		Level:  model.RiskNone,
		Text:   fmt.Sprintf("按 %s 处理", string(p)),
		MaxLen: MaxReasonZhLen,
	}, false
}

// RenderSubstitutes 占位符替换（task 32 替换规则）：
//   - 输入：Template + vars map；
//   - 输出：替换后的字符串；
//   - **未知占位符**留原样（便于测试发现拼写错误）；
//   - **已知占位符**值为空时退化为降级词（避免出现 "：" / "需" 结尾的碎句）：
//     · {{drug_name}} → 缺药名
//     · {{patient_level}} → 本院
//     · {{indication}} → 待核对诊断
//     · {{dept}} → 请开单科室确认
//     · {{source}} → 多源
//     · {{missing}} → 无（仅限 PathConflictManual 使用）
//   - 输出按 rune 截断到 MaxReasonZhLen；保证 reason_zh 长度上限硬约束。
func RenderSubstitutes(t Template, vars map[string]string) string {
	out := t.Text
	for _, k := range []string{"drug_name", "patient_level", "indication", "dept", "source", "missing"} {
		v, present := vars[k]
		if !present || v == "" {
			v = fallbackWordFor(k)
		}
		out = strings.ReplaceAll(out, "{{"+k+"}}", v)
	}
	// 按 rune 截断（中文多字节安全）
	runes := []rune(out)
	if len(runes) > MaxReasonZhLen {
		runes = runes[:MaxReasonZhLen]
		out = string(runes)
	}
	return strings.TrimSpace(out)
}

// fallbackWordFor 为空值占位符返回中文降级词。
func fallbackWordFor(key string) string {
	switch key {
	case "drug_name":
		return "缺药名"
	case "patient_level":
		return "本院"
	case "indication":
		return "待核对诊断"
	case "dept":
		return "请开单科室确认"
	case "source":
		return "多源"
	case "missing":
		return "无"
	}
	return ""
}

// AllBuiltinPaths returns the list of paths the 12-class template set
// covers.  Order is undefined (map iteration); callers that need a
// stable order should sort themselves.
func AllBuiltinPaths() []model.DecisionPath {
	out := make([]model.DecisionPath, 0, len(builtinTemplates))
	for p := range builtinTemplates {
		out = append(out, p)
	}
	return out
}

// BuiltinCount returns the number of paths covered by the 12-class
// template set.  Used by tests to assert coverage.
func BuiltinCount() int {
	return len(builtinTemplates)
}