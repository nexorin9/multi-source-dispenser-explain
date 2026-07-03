// Package risk implements the M3 红标 risk-level scoring (task 9).
//
// 风险分档 = 三档:
//   - none   正常: 走甲类或乙类且所有 限制 满足；无须前置处理
//   - yellow 关注: 缺源 / 限二级以上未满足 / 限适应症未满足 / 限专科未满足
//                    — 药师应复核后再放行
//   - red    拦截: 自费 + 限未满足 / 冲突_口径冲突 / 冲突_多源冲突 /
//                    冲突_待人工 — 药师必须人工介入或申述
//
// 评分入口 = Score(decision) → RiskLevel
// 评分同时返回 触发条件 (TriggeredBy) 用于审计与 UI 提示。
//
// 设计要点:
//   - 评分仅依赖 model.Decision 中已计算的字段（path / rule_versions /
//     missing_sources），不重新跑状态机；
//   - 评分与 risk 升级策略 (task 21) 兼容：缺源上调一档已经在 PathFallback
//     上表达，此处不会再叠一次；
//   - yellow/red 触发条件是显式字符串（不是布尔），便于飞检报告引用。
package risk

import (
	"multi-source-dispenser-explain/internal/model"
)

// TriggeredBy 解释红标为何被点亮。供飞检报告 + UI 解释栏位使用。
type TriggeredBy struct {
	// Path 触发: 例如 "乙类_限适应症未满足"。
	PathReason string `json:"path_reason" yaml:"path_reason"`
	// MissingSources 触发: 列出缺失源（即使 Path 是其他值，只要缺源即标黄）。
	MissingSources []model.RuleSource `json:"missing_sources,omitempty" yaml:"missing_sources,omitempty"`
	// Limit 触发: 列举导致升级的 限 (hospital_level / indication / specialty)。
	Limits []string `json:"limits,omitempty" yaml:"limits,omitempty"`
	// Conflict 触发: 来自 priority 状态机的 conflict 描述。
	Conflict string `json:"conflict,omitempty" yaml:"conflict,omitempty"`
}

// ScoreInput is the input bundle for Score.  We keep Decision as a value
// (not a pointer) so that the function is total — a zero Decision
// is treated as "未裁决" → RiskRed.
type ScoreInput struct {
	Decision model.Decision
}

// Score 评估一条决策的红标档位 + 触发条件。永远返回非空 RiskLevel 与
// 非空 TriggeredBy；TriggeredBy.Reason 字段是人读的中文短句。
func Score(in ScoreInput) (model.RiskLevel, TriggeredBy) {
	d := in.Decision
	tb := TriggeredBy{}

	// 防御性：空 Decision 视为"未裁决" → red，避免下游误判为 none。
	if d.Path == "" && len(d.RuleVersions) == 0 {
		tb.PathReason = "决策为空，未跑过状态机"
		return model.RiskRed, tb
	}

	// Step 1 — 冲突类路径直接 red（spec.md §M3 红标 — 冲突）。
	switch d.Path {
	case model.PathConflictCaiKou, model.PathConflictDuoYuan, model.PathConflictManual:
		tb.PathReason = pathReasonOf(d.Path)
		tb.Conflict = "冲突_待人工"
		return model.RiskRed, tb
	}

	// Step 2 — 自费 + 限未满足 → red。
	if isZiFeiLimitUnmet(d.Path) {
		tb.PathReason = pathReasonOf(d.Path)
		tb.Limits = ziFeiLimitTags(d.Path)
		return model.RiskRed, tb
	}

	// Step 3 — 缺源 → yellow（PathFallback 自身已是 yellow 暗示）。
	if d.Path == model.PathFallback || len(d.MissingSources) > 0 {
		tb.PathReason = pathReasonOf(d.Path)
		tb.MissingSources = append([]model.RuleSource(nil), d.MissingSources...)
		return model.RiskYellow, tb
	}

	// Step 4 — 乙类 + 限未满足 → yellow（spec.md §M3 — 乙类限应当黄标）。
	if isYiLimit(d.Path) {
		tb.PathReason = pathReasonOf(d.Path)
		tb.Limits = yiLimitTags(d.Path)
		return model.RiskYellow, tb
	}

	// Step 5 — 甲类 / 乙类（无限制）→ none。
	tb.PathReason = pathReasonOf(d.Path)
	return model.RiskNone, tb
}

// ScoreDecision is a thin convenience wrapper that extracts the
// decision from a model.Decision and calls Score.
func ScoreDecision(d model.Decision) (model.RiskLevel, TriggeredBy) {
	return Score(ScoreInput{Decision: d})
}

// isZiFeiLimitUnmet 判定路径是否属于 "自费 + 限未满足" 的 red 触发。
func isZiFeiLimitUnmet(p model.DecisionPath) bool {
	switch p {
	case model.PathZiFeiLimitLevel, model.PathZiFeiLimitIndication, model.PathZiFeiLimitSpecialty:
		return true
	}
	return false
}

// isYiLimit 判定路径是否属于 "乙类 + 限" 的 yellow 触发。
func isYiLimit(p model.DecisionPath) bool {
	switch p {
	case model.PathYiLimitErJi, model.PathYiLimitIndication, model.PathYiLimitSpecialty:
		return true
	}
	return false
}

// pathReasonOf returns a short Chinese reason for a path.  The table
// is duplicated from the explain package's templates by design — the
// risk scorer must NOT depend on the explain package (separation of
// concerns: scoring is purely structural; rendering is downstream).
func pathReasonOf(p model.DecisionPath) string {
	switch p {
	case model.PathJia:
		return "甲类无限制"
	case model.PathYi:
		return "乙类"
	case model.PathYiLimitErJi:
		return "乙类_限二级以上未满足"
	case model.PathYiLimitIndication:
		return "乙类_限适应症未满足"
	case model.PathYiLimitSpecialty:
		return "乙类_限专科未满足"
	case model.PathZiFeiLimitLevel:
		return "自费_限医院级别未满足"
	case model.PathZiFeiLimitIndication:
		return "自费_限适应症未满足"
	case model.PathZiFeiLimitSpecialty:
		return "自费_限专科未满足"
	case model.PathConflictCaiKou:
		return "冲突_口径冲突"
	case model.PathConflictDuoYuan:
		return "冲突_多源冲突"
	case model.PathConflictManual:
		return "冲突_待人工"
	case model.PathFallback:
		return "缺源_降级裁决"
	}
	return "未知裁决路径"
}

// ziFeiLimitTags 列出导致 red 的 限 (用于审计 / UI 解释)。
func ziFeiLimitTags(p model.DecisionPath) []string {
	switch p {
	case model.PathZiFeiLimitLevel:
		return []string{"hospital_level"}
	case model.PathZiFeiLimitIndication:
		return []string{"indication"}
	case model.PathZiFeiLimitSpecialty:
		return []string{"specialty"}
	}
	return nil
}

// yiLimitTags 列出导致 yellow 的 限。
func yiLimitTags(p model.DecisionPath) []string {
	switch p {
	case model.PathYiLimitErJi:
		return []string{"hospital_level"}
	case model.PathYiLimitIndication:
		return []string{"indication"}
	case model.PathYiLimitSpecialty:
		return []string{"specialty"}
	}
	return nil
}
