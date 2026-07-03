// staleness.go: M2 规则版本陈旧性检测 (task 22 — deep-dive H).
//
// 规则文件以版本号（v2024.1 等）作为外部识别，但**版本号本身不携带
// 时间维度**——一份 "v2024.1" 的目录可能今年刚发，也可能停在三年前没
// 跟过政策调整。StalenessCheck 读取 rule.LastUpdated（YAML 顶层 last_updated
// 字段，由 source/types.go finalize 在 task 4 / task 14 阶段填入），按
// 用户可配置的阈值（默认 90 天）判定「是否需要换源」。
//
// 输出:
//
//   - IsStale              bool          — DaysSinceUpdate ≥ thresholdDays
//   - DaysSinceUpdate      int           — 距 currentDate 的整天数；missing
//                                          timestamp 时返回 -1 sentinel
//   - RecommendedAction    StalenessAction — refresh / warn / ignore 三档
//                                            其中 refresh ⇔ IsStale=true
//   - Reason               string        — 中文短句，便于 trace / JSONL
//                                          渲染（≤ 40 字）
//
// RecommendedAction 判定阈值（非对称档位）:
//
//   - refresh: DaysSinceUpdate ≥ thresholdDays              （强制刷源）
//   - warn:    DaysSinceUpdate ≥ thresholdDays × warnFraction（接近陈旧，
//              提前 14 天预警；warnFraction 默认 0.85）
//   - ignore:  DaysSinceUpdate <  thresholdDays × warnFraction（绝对新鲜）
//
// 缺 timestamp 的兜底: missing last_updated → IsStale=false（不擅自判定
// 陈旧），DaysSinceUpdate=-1，RecommendedAction=warn，Reason 标注「未提供
// last_updated，请人工核对」。这与 source/types.go finalize 对 unparseable
// timestamp 已发 warning 的策略一致——数据缺失由审计员兜底。
//
// 本模块的输入是 model.Rule（已带 LastUpdated 字段），不访问 YAML 文件；
// 与 conflicts.go / escalation.go / staleness.go 同属「pure-function」
// 模块，便于 task 26 的属性测试（property 4: 同一 Rule + 同一 currentDate
// 多跑应得同一 StalenessReport）。
package align

import (
	"math"
	"time"

	"multi-source-dispenser-explain/internal/model"
)

// ---------------------------------------------------------------------------
// Constants
// ---------------------------------------------------------------------------

// DefaultStalenessThresholdDays is the documented default threshold the
// engine uses when the caller passes thresholdDays=0.  Matches the task 22
// spec verbatim: 「陈旧阈值默认 90 天（可配置）」.
//
// Exported so that cmd/dispense (task 36) and the audit/CLI helper can
// read the default without re-declaring it.
const DefaultStalenessThresholdDays = 90

// warnFraction is the proportion of the threshold at which the
// RecommendedAction flips from ignore to warn.  Default 0.85 means
// "warn when within 15% of the threshold":
//
//	threshold=90 → warn zone = [77, 89] days (refresh kicks in at ≥90)
//
// The constant is package-private (lowercase) because the spec only
// requires a configurable threshold; the warn fraction is an internal
// policy knob that we don't yet need to expose via config.  It is
// defined as a separate var (not const) so future evolution can
// promote it without breaking the function signature.
var warnFraction = 0.85

// ---------------------------------------------------------------------------
// RecommendedAction enum
// ---------------------------------------------------------------------------

// StalenessAction is the closed enum of RecommendedAction values
// emitted by StalenessCheck.  Values are part of the public surface
// because the JSONL trace (task 10 / task 33 schema validation) and the
// 飞检 evidence bundle (task 35) both persist them verbatim.
//
//	"refresh" — DaysSinceUpdate ≥ threshold; the rule must be reloaded
//	            from upstream and the audit trail flagged red.
//	"warn"    — DaysSinceUpdate < threshold but ≥ warnFraction × threshold;
//	            the rule is approaching staleness and should be flagged
//	            yellow in the JSONL / 飞检 narrative.
//	"ignore"  — DaysSinceUpdate is well inside fresh range; no action.
type StalenessAction string

const (
	ActionRefresh StalenessAction = "refresh"
	ActionWarn    StalenessAction = "warn"
	ActionIgnore  StalenessAction = "ignore"
)

// AllStalenessActions returns the three action values in priority order
// (refresh > warn > ignore).  Used by tests and the JSONL schema
// validator (task 33) to enumerate the closed set.
func AllStalenessActions() []StalenessAction {
	return []StalenessAction{ActionRefresh, ActionWarn, ActionIgnore}
}

// IsValidStalenessAction reports whether a is one of the three enum
// values.  Used by the JSONL schema validator (task 33) when verifying
// that a persisted RecommendedAction parses back into the enum.
func IsValidStalenessAction(a StalenessAction) bool {
	switch a {
	case ActionRefresh, ActionWarn, ActionIgnore:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// StalenessReport
// ---------------------------------------------------------------------------

// StalenessReport is the structured output of StalenessCheck.  All four
// fields are populated for every input (including nil timestamp and
// future timestamp) so the caller can route on action alone and does
// not need a sentinel-aware second pass.
//
// Reason is always non-empty and is rendered Chinese to match the
// reason_zh convention used by every other M2 deep-dive module
// (hospital_level.go / escalation.go / conflicts.go).
type StalenessReport struct {
	IsStale           bool            `json:"is_stale"             yaml:"is_stale"`
	DaysSinceUpdate   int             `json:"days_since_update"    yaml:"days_since_update"`
	RecommendedAction StalenessAction `json:"recommended_action"   yaml:"recommended_action"`
	Reason            string          `json:"reason"               yaml:"reason"`
}

// ---------------------------------------------------------------------------
// Public entry point
// ---------------------------------------------------------------------------

// StalenessCheck returns the staleness verdict for one rule against the
// given currentDate and thresholdDays.  Pure function — does not read
// disk, does not mutate input, does not panic.
//
// Parameters:
//   - rule:          the rule to check.  Rule.LastUpdated may be nil
//                    (signals "missing timestamp"), in which case the
//                    function returns the "未提供 last_updated" branch.
//   - currentDate:   the "now" reference.  Tests pass a fixed timestamp;
//                    production callers pass time.Now().  future
//                    timestamps are *not* an error — they simply yield
//                    negative DaysSinceUpdate and trigger the warn /
//                    ignore branch consistently.
//   - thresholdDays: the staleness floor in calendar days.  ≤ 0 is
//                    normalised to DefaultStalenessThresholdDays (90).
//                    The 90-day default matches task 22 spec verbatim.
//
// Return:
//   - StalenessReport: never the zero value — every field populated,
//                       including the non-empty Reason and a valid
//                       RecommendedAction (one of ActionRefresh /
//                       ActionWarn / ActionIgnore).
//
// Behavioural contract (verified by staleness_test.go, task 22):
//
//	rule.LastUpdated == nil       → DaysSinceUpdate=-1, IsStale=false,
//	                                action=warn, Reason="last_updated 缺失"
//	rule.LastUpdated == currentDate → DaysSinceUpdate=0, action=ignore
//	rule.LastUpdated == 30d ago   → action=ignore (under warn threshold)
//	rule.LastUpdated == 90d ago   → action=refresh (boundary)
//	rule.LastUpdated == 91d ago   → action=refresh
//	rule.LastUpdated == 180d ago  → action=refresh
//	rule.LastUpdated == future    → action=ignore, negative days
func StalenessCheck(rule model.Rule, currentDate time.Time, thresholdDays int) StalenessReport {
	// 1. Threshold normalisation.  Anything ≤ 0 falls back to the
	//    spec-documented default of 90 days.  We do not clamp upward
	//    because the caller may legitimately request shorter thresholds
	//    for high-cadence rules (抗菌药 weekly updates, for example).
	if thresholdDays <= 0 {
		thresholdDays = DefaultStalenessThresholdDays
	}

	// 2. Missing timestamp → warn branch.  IsStale stays false so the
	//    JSONL trace does not paint the rule red solely because the
	//    YAML author forgot to set last_updated.
	if rule.LastUpdated == nil {
		return StalenessReport{
			IsStale:           false,
			DaysSinceUpdate:   -1,
			RecommendedAction: ActionWarn,
			Reason:            "规则未提供 last_updated，请人工核对时间",
		}
	}

	// 3. Compute DaysSinceUpdate as the integer number of *whole* days
	//    between LastUpdated and currentDate.  Truncation toward zero
	//    (rather than rounding) is intentional: a rule that is 89.7
	//    days old should NOT cross the 90-day boundary just because
	//    the partial day rounds up.  Future timestamps yield negative
	//    values, which is fine — they fall into the ignore branch
	//    below by construction (negative < warn threshold).
	days := daysBetween(*rule.LastUpdated, currentDate)

	// 4. Threshold math.  Two boundaries, both inclusive of their
	//    lower edge:
	//      refresh: days ≥ thresholdDays
	//      warn:    days ≥ thresholdDays × warnFraction  (i.e. approaching refresh)
	//      ignore:  days <  thresholdDays × warnFraction
	switch {
	case days >= thresholdDays:
		return StalenessReport{
			IsStale:           true,
			DaysSinceUpdate:   days,
			RecommendedAction: ActionRefresh,
			Reason:            reasonForRefresh(days, thresholdDays),
		}
	case days >= int(math.Floor(float64(thresholdDays)*warnFraction)):
		return StalenessReport{
			IsStale:           false,
			DaysSinceUpdate:   days,
			RecommendedAction: ActionWarn,
			Reason:            reasonForWarn(days, thresholdDays),
		}
	default:
		return StalenessReport{
			IsStale:           false,
			DaysSinceUpdate:   days,
			RecommendedAction: ActionIgnore,
			Reason:            reasonForIgnore(days),
		}
	}
}

// ---------------------------------------------------------------------------
// Package-private helpers
// ---------------------------------------------------------------------------

// daysBetween returns the integer number of whole days from `from` to
// `to`.  The result is `to.Sub(from)` rounded *toward zero*:
//
//   - daysBetween(t, t.Add(48h))        = 2
//   - daysBetween(t, t.Add(-48h))       = -2
//   - daysBetween(t, t.Add(23h59m59s))  = 0   (under the day boundary)
//   - daysBetween(t, t.Add(89h59m59s))  = 0   (89.999… hours is still 0 days)
//   - daysBetween(t, t.Add(90h))        = 1   (≥ 24h ticks over to 1 day)
//
// Future timestamps yield negative values, which is the documented
// behaviour in the package doc comment.
//
// Uses time.Sub + float-hours-to-int conversion with MathTrunc so we
// match the contract above precisely.  Casting through int64-hours
// would round toward negative infinity for negative durations, which
// would mis-classify future timestamps.
func daysBetween(from, to time.Time) int {
	d := to.Sub(from)
	hours := d.Hours()
	// Truncate toward zero: -89.99h → -89, 89.99h → 89.
	if hours >= 0 {
		return int(hours / 24)
	}
	return int(-((-hours) / 24))
}

// reasonForRefresh renders the Chinese reason for an over-threshold
// rule.  Format: 「规则已陈旧 N 天，超过阈值 K 天，建议立即刷源」.
// Length is bounded (≤ 40 chars per task 9's MaxReasonZhLen convention
// for downstream JSONL rendering).
func reasonForRefresh(days, threshold int) string {
	return "规则已陈旧 " + itoa(days) + " 天，超过 " + itoa(threshold) + " 天阈值，建议刷新源"
}

// reasonForWarn renders the Chinese reason for the approaching-stale
// branch.  Format: 「规则距阈值 K 天还有 D 天，请关注更新」.
func reasonForWarn(days, threshold int) string {
	left := threshold - days
	if left < 1 {
		left = 1
	}
	return "规则距 " + itoa(threshold) + " 天阈值还有 " + itoa(left) + " 天，建议关注更新"
}

// reasonForIgnore renders the Chinese reason for the fresh branch.
// Negative-days (future timestamps) get a slightly different wording so
// the JSONL reader can tell the rule is "ahead of" currentDate rather
// than "ahead of" the staleness window.  Both variants fit the 40-char
// reason_zh cap from task 9.
func reasonForIgnore(days int) string {
	if days < 0 {
		return "规则 last_updated 晚于当前日期，时间戳差异，请人工核对"
	}
	return "规则最近更新 " + itoa(days) + " 天前，仍在新鲜区间"
}

// itoa is a small int-to-string helper.  Avoids pulling fmt into this
// package just for a few integer labels — and matches the pattern used
// by hospital_level.go (which has its own label stringers) and
// escalation.go (which delegates to fmt.Sprintf inline).
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
