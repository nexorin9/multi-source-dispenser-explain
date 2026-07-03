// paths.go: M2 裁决路径枚举扩展到 12 类 + 独立裁决函数 (task 23 — deep-dive I)。
//
// 背景：task 6 的 priority.go 已经能输出 6 类裁决路径（甲类 / 乙类 / 乙类_限二级以上 /
// 乙类_限适应症 / 自费_限医院级别 / 冲突_待人工），task 7 的 conflicts.go 又补了
// 冲突_口径冲突 + 冲突_多源冲突 两类，task 21 的 escalation.go 补了 缺源_降级裁决 一类。
// task 23 把这 12 类正式收口到一个独立模块，让下游 M3 红标（task 31）/ M4 模板
// （task 32）/ M5 JSONL（task 33）/ M6 飞检证据包（task 35）都从这个模块取数；
// priority.go 在 task 28 的 deep-dive 集成引擎里会改成「调用这里的 decideXxx」，
// 而不是内联路径拼接——这样裁决路径与 reason_zh 模板、RiskLevel 映射的「三件套」
// 一处定义、所有调用方读同一处。
//
// 设计原则：
//   1. 12 个独立裁决函数（decideJia / decideYi / decideYiLimitErJi / ...）每个
//      只负责一条路径；签名统一为：
//          decideXxx(ctx DecideContext) model.Decision
//      其中 DecideContext 是 thin input bundle（drug + context + 4 normalized
//      rules + 裁决过程中累积的 limit failures / conflict kind），让每个函数
//      都可以独立单元测。
//   2. 12 个 reason_zh 中文模板集中在 `reasonZhForPath` 单一 switch，≤40 字硬
//      约束由 test pathsLengthAllUnder40Chars 强制。
//   3. Path → RiskLevel 映射集中在 `riskForPath` 单一函数 + `pathRiskTable`
//      紧凑表格；任务 31 集成测试会复用这个映射给 12 类 edge case 落分。
//   4. 主入口 `DecideForPath(ctx, targetPath)` 是任务 28 deep-dive 集成引擎
//      调用的「按目标路径裁决」端点：先验 targetPath 合法，再 dispatch 到对应
//      decideXxx，最后用 riskForPath 落 RiskLevel 并保证 reason_zh 长度 ≤40 字。
//
// 与 task 6 priority.go 的关系：priority.go 里的 assembleDecisionPath +
// cascadePriority 仍然负责「根据规则集推断最合适的路径」；paths.go 负责「拿到一
// 条路径后给它落 reason_zh + RiskLevel + 独立裁决细节」——两者各司其职。
package align

import (
	"fmt"
	"strings"

	"multi-source-dispenser-explain/internal/model"
)

// ---------------------------------------------------------------------------
// 输入 bundle
// ---------------------------------------------------------------------------

// DecideContext is the input bundle every decideXxx function consumes.  It
// captures both the upstream state-machine findings (limit failures,
// conflict kind) and the raw inputs (drug, patient context, four normalized
// rules) so that each decideXxx can render its own reason_zh + RiskLevel
// without re-running the cascade.
//
// Field semantics:
//   - Drug: the patient-side NormalizedDrug (internal + national code + name).
//   - Ctx: the patient context (level, indication list, dept).
//   - Rules: the 4 canonical-slot rules (empty DrugCode = source missing).
//   - Failures: aggregated from priority.go's checkHospitalLevels /
//     checkIndications / checkSpecialties — only the entries relevant to
//     the target path need to be rendered, but the slice is provided in full
//     so decideXxx can pick what to show.
//   - Conflict: the conflict kind priority.go decided on (or ConflictNone).
//   - ConflictDetail: human-readable conflict detail from priority.go.
//   - StrictestSource: the source whose class drove the cascade (used in
//     reason_zh "主裁决源=<src>").
type DecideContext struct {
	Drug           NormalizedDrug
	Ctx            model.Context
	Rules          [4]NormalizedRule
	Failures       []limitFailure
	Conflict       ConflictKind
	ConflictDetail string
	StrictestSource model.RuleSource
}

// ---------------------------------------------------------------------------
// 12 个独立裁决函数
// ---------------------------------------------------------------------------

// decideJia: 路径 = 甲类（无限制 / 全维度满足）。reason_zh = "按甲类报销，无额外限制"。
// RiskLevel = none（最低风险，红标不需要）。严格甲类药品多为本院基药目录，药师不需
// 特殊关注；reason 故意只一句，让药师一眼「绿色通过」。
func decideJia(ctx DecideContext) model.Decision {
	return model.Decision{
		Path:             model.PathJia,
		RuleVersions:     ruleVersionsOf(ctx.Rules),
		RiskLevel:        riskForPath(model.PathJia),
		ReasonZh:         truncateForLength(reasonZhForPath(model.PathJia, ctx), 40),
		SourceFieldTrace: sourceFieldTraceOf(ctx.Rules),
		MissingSources:   missingSourcesOf(ctx.Rules),
	}
}

// decideYi: 路径 = 乙类（无具体三级限制，但有报销类别）。reason_zh 突出 "乙类 +
// 主裁决源"。RiskLevel = none（与甲类同档，不需红标）。
func decideYi(ctx DecideContext) model.Decision {
	d := decideJia(ctx) // reuse trace + missing
	d.Path = model.PathYi
	d.RiskLevel = riskForPath(model.PathYi)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathYi, ctx), 40)
	return d
}

// decideYiLimitErJi: 路径 = 乙类 + 限二级以上医院。reason_zh 强调 "乙类 +
// 本院级别满足 ≥二级以上"。RiskLevel = yellow（黄色预警，提醒药师确认本院级别
// 与病案首页一致；spec.md M3 表把"乙类_限xx"标为 yellow）。
func decideYiLimitErJi(ctx DecideContext) model.Decision {
	d := decideJia(ctx)
	d.Path = model.PathYiLimitErJi
	d.RiskLevel = riskForPath(model.PathYiLimitErJi)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathYiLimitErJi, ctx), 40)
	return d
}

// decideYiLimitIndication: 路径 = 乙类 + 限适应症。reason_zh 简短列出
// rule 要求的适应症并指明病案诊断缺失/满足。RiskLevel = yellow。
func decideYiLimitIndication(ctx DecideContext) model.Decision {
	d := decideJia(ctx)
	d.Path = model.PathYiLimitIndication
	d.RiskLevel = riskForPath(model.PathYiLimitIndication)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathYiLimitIndication, ctx), 40)
	return d
}

// decideYiLimitSpecialty: 路径 = 乙类 + 限专科。reason_zh 指明规则要求
// 的专科与开单科室对比。RiskLevel = yellow。
func decideYiLimitSpecialty(ctx DecideContext) model.Decision {
	d := decideJia(ctx)
	d.Path = model.PathYiLimitSpecialty
	d.RiskLevel = riskForPath(model.PathYiLimitSpecialty)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathYiLimitSpecialty, ctx), 40)
	return d
}

// decideZiFeiLimitLevel: 路径 = 自费 + 限医院级别。reason_zh 强调 "自费 +
// 本院 <rule level> 未满足"。RiskLevel = red（红标，拒付/补自费的关键信号）。
func decideZiFeiLimitLevel(ctx DecideContext) model.Decision {
	d := decideJia(ctx)
	d.Path = model.PathZiFeiLimitLevel
	d.RiskLevel = riskForPath(model.PathZiFeiLimitLevel)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathZiFeiLimitLevel, ctx), 40)
	return d
}

// decideZiFeiLimitIndication: 路径 = 自费 + 限适应症。RiskLevel = red。
func decideZiFeiLimitIndication(ctx DecideContext) model.Decision {
	d := decideJia(ctx)
	d.Path = model.PathZiFeiLimitIndication
	d.RiskLevel = riskForPath(model.PathZiFeiLimitIndication)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathZiFeiLimitIndication, ctx), 40)
	return d
}

// decideZiFeiLimitSpecialty: 路径 = 自费 + 限专科。RiskLevel = red。
func decideZiFeiLimitSpecialty(ctx DecideContext) model.Decision {
	d := decideJia(ctx)
	d.Path = model.PathZiFeiLimitSpecialty
	d.RiskLevel = riskForPath(model.PathZiFeiLimitSpecialty)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathZiFeiLimitSpecialty, ctx), 40)
	return d
}

// decideConflictCaiKou: 路径 = 冲突_口径冲突。两个源覆盖同一药品的适应症
// 写法不一致（"高血压" vs "高血压病"）。RiskLevel = red（必须人工复核）。
func decideConflictCaiKou(ctx DecideContext) model.Decision {
	d := decideJia(ctx)
	d.Path = model.PathConflictCaiKou
	d.RiskLevel = riskForPath(model.PathConflictCaiKou)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathConflictCaiKou, ctx), 40)
	return d
}

// decideConflictDuoYuan: 路径 = 冲突_多源冲突。多源（医保 / 院内 / 抗菌药 /
// 限制用药）之间报销类别或字段口径存在不一致，machine cannot auto-resolve。
// RiskLevel = red。
func decideConflictDuoYuan(ctx DecideContext) model.Decision {
	d := decideJia(ctx)
	d.Path = model.PathConflictDuoYuan
	d.RiskLevel = riskForPath(model.PathConflictDuoYuan)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathConflictDuoYuan, ctx), 40)
	return d
}

// decideConflictManual: 路径 = 冲突_待人工。规则出现无法自动裁决的组合
// （如 cascade 后是 自费 但 hospital 没明示限制），或 escalation 升级到
// 3 源缺失时强制转换。RiskLevel = red。
func decideConflictManual(ctx DecideContext) model.Decision {
	d := decideJia(ctx)
	d.Path = model.PathConflictManual
	d.RiskLevel = riskForPath(model.PathConflictManual)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathConflictManual, ctx), 40)
	return d
}

// decideFallback: 路径 = 缺源_降级裁决。所有 4 源均缺失（不应走到这里——
// EscalationPolicy 在 4 源缺失时返回 ErrAllSourcesMissing）；或 1~3 源
// 缺失但仍能走 cascade 出一份 decision.path = PathFallback 的占位裁决
// （保留作为 audit 兜底）。RiskLevel = yellow。
func decideFallback(ctx DecideContext) model.Decision {
	d := decideJia(ctx)
	d.Path = model.PathFallback
	d.RiskLevel = riskForPath(model.PathFallback)
	d.ReasonZh = truncateForLength(reasonZhForPath(model.PathFallback, ctx), 40)
	return d
}

// ---------------------------------------------------------------------------
// 主入口
// ---------------------------------------------------------------------------

// DecideForPath is the public entry point.  It validates the target path
// (must be one of the 12 closed enum values), dispatches to the matching
// decideXxx, and ensures the returned Decision is well-formed:
//
//   - Path is set to targetPath (defensive; the decideXxx should also set it)
//   - RiskLevel is populated by riskForPath(targetPath)
//   - ReasonZh is ≤ 40 Chinese characters (truncated if needed by truncateForLength)
//
// The function never returns an error: an invalid target path is treated
// as a programming bug and falls through to decideConflictManual, with the
// offending path name appended to reason_zh so the audit trail is
// self-explanatory.  Callers (task 28 engine) should assert on
// model.IsValidDecisionPath before calling.
func DecideForPath(targetPath model.DecisionPath, ctx DecideContext) model.Decision {
	if !model.IsValidDecisionPath(targetPath) {
		// Defensive: surface the bug in reason_zh; auditors should
		// never see an "unknown path" in a 摆药 run.
		d := decideConflictManual(ctx)
		d.ReasonZh = truncateForLength("未知裁决路径="+string(targetPath)+"；"+d.ReasonZh, 40)
		return d
	}
	switch targetPath {
	case model.PathJia:
		return decideJia(ctx)
	case model.PathYi:
		return decideYi(ctx)
	case model.PathYiLimitErJi:
		return decideYiLimitErJi(ctx)
	case model.PathYiLimitIndication:
		return decideYiLimitIndication(ctx)
	case model.PathYiLimitSpecialty:
		return decideYiLimitSpecialty(ctx)
	case model.PathZiFeiLimitLevel:
		return decideZiFeiLimitLevel(ctx)
	case model.PathZiFeiLimitIndication:
		return decideZiFeiLimitIndication(ctx)
	case model.PathZiFeiLimitSpecialty:
		return decideZiFeiLimitSpecialty(ctx)
	case model.PathConflictCaiKou:
		return decideConflictCaiKou(ctx)
	case model.PathConflictDuoYuan:
		return decideConflictDuoYuan(ctx)
	case model.PathConflictManual:
		return decideConflictManual(ctx)
	case model.PathFallback:
		return decideFallback(ctx)
	}
	// Unreachable: IsValidDecisionPath has filtered the input.
	d := decideConflictManual(ctx)
	return d
}

// ---------------------------------------------------------------------------
// 12 个 reason_zh 模板
// ---------------------------------------------------------------------------

// reasonZhForPath renders a ≤40-character Chinese explanation for one of
// the 12 paths.  The format is intentionally short ("按甲类，无额外限制",
// "乙类，限二级以上；本院三级满足") so a 药师 can scan a dispense row in
// under 2 seconds.  Each branch uses a fixed template string (no fmt
// interpolation except for the contextual data) so the output is
// deterministic across runs and reuses the same wording across
// decideXxx / DecideForPath / risk scorer / explain renderer.
//
// Length contract: every rendered reason is ≤ 40 characters (verified
// by paths_test.go:TestReasonZhForPath_AllUnder40Chars).  When context
// data would push the message past 40 chars, truncateForLength is the
// safety net (called from each decideXxx).
func reasonZhForPath(p model.DecisionPath, ctx DecideContext) string {
	switch p {
	case model.PathJia:
		return "按甲类报销，无额外限制"

	case model.PathYi:
		return fmt.Sprintf("按乙类报销；主裁决源=%s", ctx.StrictestSource)

	case model.PathYiLimitErJi:
		// Show the rule's hospital level requirement + the patient level
		// satisfaction (e.g. "二级及以上满足").  Falls through to a generic
		// "限二级以上" when the level is missing.
		required := hospitalLimitSummary(ctx)
		return fmt.Sprintf("乙类_限二级以上；%s", required)

	case model.PathYiLimitIndication:
		return "乙类_限适应症；病案诊断需复核"

	case model.PathYiLimitSpecialty:
		return "乙类_限专科；开单科室需复核"

	case model.PathZiFeiLimitLevel:
		return "自费_限医院级别；本院级别未满足"

	case model.PathZiFeiLimitIndication:
		return "自费_限适应症；病案诊断未覆盖"

	case model.PathZiFeiLimitSpecialty:
		return "自费_限专科；开单科室不符"

	case model.PathConflictCaiKou:
		detail := ctx.ConflictDetail
		if detail == "" {
			detail = "适应症口径不一致"
		}
		return fmt.Sprintf("冲突_口径冲突；%s", trimToRunes(detail, 22))

	case model.PathConflictDuoYuan:
		detail := ctx.ConflictDetail
		if detail == "" {
			detail = "多源字段不一致"
		}
		return fmt.Sprintf("冲突_多源冲突；%s", trimToRunes(detail, 22))

	case model.PathConflictManual:
		return "冲突_待人工；请药事委员会复核"

	case model.PathFallback:
		missing := missingSourcesOf(ctx.Rules)
		if len(missing) == 0 {
			return "缺源_降级裁决；保留审计"
		}
		// Keep reason within 40-char budget.  Use compact 3-letter
		// source abbreviations (nat / pro / hos / ant) so even when
		// all 4 sources are missing the message stays scannable; the
		// full source list is preserved in Decision.MissingSources for
		// the audit trail (task 10 JSONL).
		abbreviated := make([]string, 0, len(missing))
		for _, m := range missing {
			abbreviated = append(abbreviated, abbreviateSource(m))
		}
		return fmt.Sprintf("缺源_降级；缺=%s", strings.Join(abbreviated, "/"))
	}
	return "未知裁决路径"
}

// hospitalLimitSummary returns a short "三级满足"/"二级未满足" summary
// for the PathYiLimitErJi reason_zh template.  Uses the first
// HospitalLevel failure's Reason if present; otherwise falls through
// to a generic "三级医院满足" so the template always has something
// meaningful to say.
func hospitalLimitSummary(ctx DecideContext) string {
	for _, f := range ctx.Failures {
		if f.Limit == "hospital_level" {
			return trimToRunes(f.Reason, 24)
		}
	}
	// No failure recorded but path is "限二级以上" — must mean the
	// patient level already satisfies the requirement.
	switch ctx.Ctx.PatientLevel {
	case model.PatientSanJi:
		return "三级医院满足"
	case model.PatientErJi:
		return "二级医院满足"
	}
	return "二级及以上满足"
}

// trimToRunes is a length cap that operates on rune count (so a
// Chinese-character string is counted by glyph, not bytes).  Returns
// the original string when shorter than max.
func trimToRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

// abbreviateSource maps the four RuleSource enum values to 3-letter
// abbreviations that fit within the PathFallback reason's 40-char
// budget.  The full source name is preserved in Decision.MissingSources
// for the audit trail — these abbreviations are display-only.
//
// Mapping is stable so the audit dumps are byte-identical across runs.
func abbreviateSource(s model.RuleSource) string {
	switch s {
	case model.SourceNational:
		return "nat"
	case model.SourceProvincial:
		return "pro"
	case model.SourceHospitalFormulary:
		return "hos"
	case model.SourceAntibiotic:
		return "ant"
	}
	return string(s)
}

// truncateForLength is a final safety net: if reasonZhForPath somehow
// renders past 40 chars (e.g. when ctx.ConflictDetail is unusually
// long), this shortens it with a trailing "…" to keep the audit
// trail scannable.  Operates on rune count, not bytes.
func truncateForLength(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + "…"
}

// ---------------------------------------------------------------------------
// Path → RiskLevel 映射
// ---------------------------------------------------------------------------

// pathRiskTable is the canonical DecisionPath → RiskLevel mapping.  It
// is exposed as a package-level var (not const) so that test code can
// iterate the table and that future extensions (e.g. a new path) can
// extend it without touching the risk scorer call sites.
//
// Rationale (per spec.md §M3 / research.md §失败模式与降级):
//
//	甲类 / 乙类                       → none   (顺畅，无需关注)
//	乙类_限二级以上 / _限适应症 / _限专科 → yellow (院内需复核)
//	自费_限医院级别 / _限适应症 / _限专科 → red    (拒付信号)
//	冲突_口径冲突 / _多源冲突 / _待人工    → red    (需人工)
//	缺源_降级裁决                       → yellow (降级但仍出审计)
var pathRiskTable = map[model.DecisionPath]model.RiskLevel{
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

// AllPathRiskPairs returns the (path, risk) pairs in a stable order so
// tests and audit dumps can iterate deterministically.  The order
// matches the order in model.IsValidDecisionPath's switch (top-to-bottom).
func AllPathRiskPairs() []struct {
	Path  model.DecisionPath
	Risk  model.RiskLevel
} {
	all := []model.DecisionPath{
		model.PathJia,
		model.PathYi,
		model.PathYiLimitErJi,
		model.PathYiLimitIndication,
		model.PathYiLimitSpecialty,
		model.PathZiFeiLimitLevel,
		model.PathZiFeiLimitIndication,
		model.PathZiFeiLimitSpecialty,
		model.PathConflictCaiKou,
		model.PathConflictDuoYuan,
		model.PathConflictManual,
		model.PathFallback,
	}
	out := make([]struct {
		Path model.DecisionPath
		Risk model.RiskLevel
	}, 0, len(all))
	for _, p := range all {
		out = append(out, struct {
			Path model.DecisionPath
			Risk model.RiskLevel
		}{Path: p, Risk: pathRiskTable[p]})
	}
	return out
}

// riskForPath returns the RiskLevel for a given DecisionPath.  Unknown
// paths map to RiskRed as a safe default — auditors should never see a
// path that isn't in the closed enum, but if one slips through, a red
// flag is the conservative choice.
func riskForPath(p model.DecisionPath) model.RiskLevel {
	if r, ok := pathRiskTable[p]; ok {
		return r
	}
	return model.RiskRed
}

// ---------------------------------------------------------------------------
// 共用 helpers
// ---------------------------------------------------------------------------

// ruleVersionsOf collects the rule versions in canonical source order,
// skipping empty DrugCode slots (those are stub "source missing" rules).
func ruleVersionsOf(rules [4]NormalizedRule) []model.RuleVersion {
	out := make([]model.RuleVersion, 0, 4)
	for _, r := range rules {
		if r.DrugCode == "" {
			continue
		}
		out = append(out, r.Version)
	}
	return out
}

// sourceFieldTraceOf builds a per-(source, field) trace row for the
// reimburse_class + hospital_level fields — the two fields that drive
// the cascade.  Mirrors priority.go's cascadePriority helper so the
// output is consistent across decideXxx / DecideForPath.
func sourceFieldTraceOf(rules [4]NormalizedRule) []model.SourceFieldTrace {
	out := make([]model.SourceFieldTrace, 0, 4*2)
	for _, r := range rules {
		if r.DrugCode == "" {
			continue
		}
		out = append(out, model.SourceFieldTrace{
			Source:  r.Source,
			Field:   "reimburse_class",
			Value:   string(r.ReimburseClass),
			Version: r.Version,
		})
		if r.HospitalLevel != nil {
			out = append(out, model.SourceFieldTrace{
				Source:  r.Source,
				Field:   "hospital_level",
				Value:   string(*r.HospitalLevel),
				Version: r.Version,
			})
		}
	}
	return out
}

// missingSourcesOf returns the source names for stub rules (empty
// DrugCode).  Used by decideFallback's reason_zh and by the
// audit-trail dump.
func missingSourcesOf(rules [4]NormalizedRule) []model.RuleSource {
	var out []model.RuleSource
	for _, r := range rules {
		if r.DrugCode == "" {
			out = append(out, r.Source)
		}
	}
	return out
}
