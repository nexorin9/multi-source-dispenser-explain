// escalation.go: M2 缺源升级策略（task 21 — deep-dive G）。
//
// EscalationPolicy 是 task 7 的 ResolveWithFallback 的「纯函数化」同位
// 语版本——区别在于：
//
//   - ResolveWithFallback 会先跑 Decide 状态机、再做升级；它是一个端到
//     端编排入口（task 8 的 Evaluate 就是用它）
//   - EscalationPolicy 只接受**已经裁决好的** *Decision 与缺失源列
//     表，对风险等级 / reason_zh / path 做后处理；**不**重新跑状态
//
// 之所以要拆出这个独立模块，是因为 task 28 的 deep-dive 集成版
// engine.go 需要在跑完 cascade 之后再次施加升级（比如 baseline 路径
// 上 cascade 输出 PathYi + RiskNone，但 missing 1 源时还得把 RiskLevel
// 抬高到 yellow），ResolveWithFallback 会重复跑 cascade，浪费；于是
// 拆出 EscalationPolicy 作为可重入的纯函数。
//
// 4 档升级契约（与 research.md §失败模式与降级 / spec.md §M2 §缺源
// 升级 一致）：
//
//	0 源缺失 → 维持原裁决不动
//	1 源缺失 → risk 上调 1 档（none→yellow / yellow→red / red→red）
//	            reason_zh 追加「<源名>缺失 <version>」
//	2 源缺失 → risk 上调 2 档（none→red / yellow→red / red→red）
//	            reason_zh 追加「<源名>+<源名>缺失」
//	3 源缺失 → 仅剩 1 源 → decision.path 改为 PathConflictManual
//	            风险等级强制为 red；reason_zh 追加「仅剩 <src>」
//	4 源缺失 → 返回 ErrAllSourcesMissing（不留 Decision 给调用方）
//
// EscalationPolicy 永远不会 panic；nil 输入走「无裁决输入」fallback
// 路径，返回一个最小可解析 Decision。错误传播只走 ErrAllSourcesMissing
// 一个 sentinel，调用方可用 errors.Is 判定。
package align

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"multi-source-dispenser-explain/internal/model"
)

// ErrAllSourcesMissing is the single sentinel error EscalationPolicy
// emits when the caller asks it to escalate against a 4-source-missing
// decision.  The 4-source-missing case is the only path that returns
// an error rather than a *Decision because there is no meaningful
// reimbursement outcome to record — the audit trail should show
// "engine refused" rather than "engine guessed".
var ErrAllSourcesMissing = errors.New("align: all four rule sources missing")

// canonicalSourceOrder lists the four RuleSource values in the order
// Decision.RuleVersions is populated by task 8's engine (see fallback.go
// versionsOfAll).  EscalationPolicy reads missing-source versions out
// of Decision.RuleVersions using this index mapping.
//
// The order MUST stay in lockstep with model.AllRuleSources() and
// fallback.go's versionsOfAll iteration; tests assert on this order.
var canonicalSourceOrder = []model.RuleSource{
	model.SourceNational,
	model.SourceProvincial,
	model.SourceHospitalFormulary,
	model.SourceAntibiotic,
}

// EscalationPolicy applies the missing-source escalation policy to an
// already-built *Decision.  See package doc for the 4-step contract.
//
// Parameters:
//   - decision: the cascade output (typically Decide() from priority.go,
//     already wrapped by ComputeRiskFromPath in task 8's engine).
//   - missingSources: pre-computed list of RuleSource values that the
//     loader registry / NewSourcesByDrug flagged as missing for this
//     drug.  An empty slice means "all four sources present" and is a
//     no-op.
//
// Returns:
//   - *Decision: the same pointer with RiskLevel / Path / ReasonZh /
//     MissingSources updated per the policy table above.  Never nil
//     unless EscalationPolicy itself returns an error.
//   - error: non-nil only when len(missingSources) ≥ 4; the sentinel is
//     ErrAllSourcesMissing.
//
// The function mutates *decision in place AND returns it; the return
// value is provided so callers can chain.  Pure functions in this
// module never mutate the caller's slice / map arguments.
func EscalationPolicy(decision *model.Decision, missingSources []model.RuleSource) (*model.Decision, error) {
	// Defensive: nil Decision → return a structured "no input" row that
	// still parses through the trace writer (task 10 / task 33 schema).
	if decision == nil {
		empty := model.Decision{
			Path:      model.PathFallback,
			RiskLevel: model.RiskRed,
			ReasonZh:  "无裁决输入；降级裁决",
		}
		return &empty, nil
	}

	// Defensive: dedupe + sort missingSources for deterministic
	// output.  Production callers (engine.go, cmd/dispense) already
	// sort; this guards against ad-hoc test callers.
	cleaned := dedupeAndSortSources(missingSources)
	n := len(cleaned)

	switch {
	case n == 0:
		// 0 missing — no-op.  Decision is returned as-is so callers
		// can chain regardless of the missing-sources count.
		return decision, nil

	case n >= 4:
		// All four sources missing — hard error per task 21 spec.
		// Engine code paths (cmd/dispense/evaluate.go) handle this
		// by emitting a PathFallback row of their own.
		return nil, ErrAllSourcesMissing

	case n >= 3:
		// 3 missing → only 1 source remains, cascade is meaningless.
		// Degrade path to 冲突_待人工 and force risk to red (task 21
		// spec is silent on risk for this branch, but the only safe
		// default for a "manual review required" outcome is red).
		decision.Path = model.PathConflictManual
		decision.RiskLevel = model.RiskRed
		decision.MissingSources = cleaned
		decision.ReasonZh = appendThreeMissingReason(decision.ReasonZh, cleaned, decision.RuleVersions)
		return decision, nil

	case n == 2:
		// 2 missing → escalate risk by 2 steps (none→red direct).
		decision.RiskLevel = escalateBySteps(decision.RiskLevel, 2)
		decision.MissingSources = cleaned
		decision.ReasonZh = appendTwoMissingReason(decision.ReasonZh, cleaned)
		return decision, nil

	default:
		// n == 1 — escalate risk by 1 step and append the
		// "<src>缺失 <version>" annotation per task 21 spec.
		decision.RiskLevel = escalateBySteps(decision.RiskLevel, 1)
		decision.MissingSources = cleaned
		decision.ReasonZh = appendOneMissingReason(decision.ReasonZh, cleaned, decision.RuleVersions)
		return decision, nil
	}
}

// appendOneMissingReason builds the reason_zh annotation for the
// 1-source-missing branch.
//
// Spec format: 「<源名>缺失 <version>」
//
// When the version is empty (the source had no rule version recorded),
// the version segment is omitted so the audit trail does not show
// orphan "缺失 v" suffixes.
func appendOneMissingReason(base string, missing []model.RuleSource, ruleVersions []model.RuleVersion) string {
	if len(missing) != 1 {
		return base
	}
	src := missing[0]
	ver := versionForSource(src, ruleVersions)
	annotation := missingSourceLabel(src, ver)
	return joinReason(base, annotation)
}

// appendTwoMissingReason builds the reason_zh annotation for the
// 2-source-missing branch.
//
// Spec format: 「<源名>+<源名>缺失」
//
// The two source names are joined by "+" per spec; versions are
// intentionally NOT appended (spec text is explicit; matching
// fallback.go's choice of "+" rather than ";" for the 2-source case
// would conflate the two policies — keep EscalationPolicy distinct).
func appendTwoMissingReason(base string, missing []model.RuleSource) string {
	if len(missing) != 2 {
		return base
	}
	names := make([]string, 0, 2)
	for _, src := range missing {
		names = append(names, string(src))
	}
	annotation := strings.Join(names, "+") + "缺失"
	return joinReason(base, annotation)
}

// appendThreeMissingReason builds the reason_zh annotation for the
// 3-source-missing branch.  The spec only requires the path change;
// we additionally append the surviving-source label for audit trail
// completeness (matches fallback.go's behaviour).
func appendThreeMissingReason(base string, missing []model.RuleSource, ruleVersions []model.RuleVersion) string {
	if len(missing) != 3 {
		return base
	}
	// Find the surviving source (the one NOT in missing).
	var surviving model.RuleSource
	for _, src := range canonicalSourceOrder {
		if !hasSource(missing, src) {
			surviving = src
			break
		}
	}
	if surviving == "" {
		// Defensive: should not happen for 3-missing case.
		return base
	}
	ver := versionForSource(surviving, ruleVersions)
	survivingLabel := missingSourceLabel(surviving, ver)
	annotation := survivingLabel + "（仅剩 1 源，转冲突_待人工）"
	return joinReason(base, annotation)
}

// versionForSource looks up the rule version for a given source out
// of Decision.RuleVersions.  The mapping is the canonical source
// order (national=0, provincial=1, hospital_formulary=2, antibiotic=3).
//
// Returns "" when ruleVersions is too short to cover the source index
// or when the slot is empty — caller should fall back to a label
// without a version suffix.
func versionForSource(src model.RuleSource, ruleVersions []model.RuleVersion) model.RuleVersion {
	for i, s := range canonicalSourceOrder {
		if s == src {
			if i >= len(ruleVersions) {
				return ""
			}
			return ruleVersions[i]
		}
	}
	return ""
}

// joinReason concatenates the existing reason_zh with the new
// annotation, using a "；" (Chinese semicolon) separator per the
// 4-segment reason_zh layout documented in fallback.go.
//
// Empty base → annotation becomes the new reason; non-empty base →
// "<base>；<annotation>".  This matches the convention used by
// task 9's M4 explain renderer.
func joinReason(base, annotation string) string {
	if base == "" {
		return annotation
	}
	if annotation == "" {
		return base
	}
	return base + "；" + annotation
}

// escalateBySteps shifts the risk level by `steps` slots in the
// none→yellow→red ladder.  Out-of-range inputs are clamped so the
// result is always a valid RiskLevel.  Steps ≤ 0 returns the input
// unchanged.
//
// Local copy of fallback.escalateRisk so the escalation module does
// not depend on the fallback test surface (they are siblings, not
// parent / child).  Behaviour is identical to escalateRiskValue in
// engine.go and escalateRisk in fallback.go.
func escalateBySteps(current model.RiskLevel, steps int) model.RiskLevel {
	if steps <= 0 {
		return current
	}
	rank := func(r model.RiskLevel) int {
		switch r {
		case model.RiskNone:
			return 0
		case model.RiskYellow:
			return 1
		case model.RiskRed:
			return 2
		}
		return 0
	}
	level := rank(current) + steps
	if level > 2 {
		level = 2
	}
	if level < 0 {
		level = 0
	}
	switch level {
	case 0:
		return model.RiskNone
	case 1:
		return model.RiskYellow
	}
	return model.RiskRed
}

// dedupeAndSortSources returns a sorted, deduplicated copy of the
// missing-sources slice.  This guards against ad-hoc test callers
// who might pass duplicates or unsorted slices; production callers
// (engine.go / fallback.go) already sort but the cost of a defensive
// dedupe is one short O(N log N) pass per EscalationPolicy call.
func dedupeAndSortSources(sources []model.RuleSource) []model.RuleSource {
	if len(sources) == 0 {
		return nil
	}
	seen := make(map[model.RuleSource]struct{}, len(sources))
	out := make([]model.RuleSource, 0, len(sources))
	for _, s := range sources {
		if !model.IsValidRuleSource(s) {
			// Skip invalid sources silently — they would have been
			// rejected by the loader registry at task 4 stage.
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return string(out[i]) < string(out[j]) })
	return out
}

// hasSource is a small linear-search helper used by the
// 3-missing branch to find the surviving source.  Linear search is
// fine because the slice has at most 4 elements.
//
// Named hasSource (not containsSource) to avoid collision with the
// test-only containsSource in priority_test.go that operates on
// []model.SourceFieldTrace with a different signature.
func hasSource(sources []model.RuleSource, target model.RuleSource) bool {
	for _, s := range sources {
		if s == target {
			return true
		}
	}
	return false
}

// missingSourceLabel formats a single source for the reason_zh
// annotation: "<src>缺失" when version is empty, "<src>缺失 <ver>"
// otherwise.  Centralised so the 1- and 3-source-missing branches
// share the same string shape.
func missingSourceLabel(src model.RuleSource, version model.RuleVersion) string {
	if version == "" {
		return fmt.Sprintf("%s缺失", src)
	}
	return fmt.Sprintf("%s缺失 %s", src, version)
}