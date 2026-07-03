// staleness_test.go: task 22 (M2 deep-dive H) 规则版本陈旧性检测 4 档测试.
//
// 4 个核心用例（与 task spec 严格对齐）：
//  1. fresh（30 天）       → IsStale=false / Action=ignore
//  2. 边界（90 天 / 91 天）→ 90 天 == 阈值 → refresh；91 天 > 阈值 → refresh
//  3. stale（180 天）      → IsStale=true / Action=refresh
//
// 辅以若干边界用例：
//  - 缺 last_updated (nil *time.Time) → IsStale=false / Action=warn /
//    Reason 含 "未提供 last_updated" / DaysSinceUpdate=-1 sentinel
//  - warn 区间（77..89 天，threshold 90 天的 0.85 倍）→ Action=warn
//    且 DaysSinceUpdate == 阈值 × warnFraction 仍属 ignore 区间验证
//  - thresholdDays=0 → 走 DefaultStalenessThresholdDays=90（相同输出）
//  - thresholdDays 负数 → 同样走默认值
//  - 自定义 thresholdDays=30 → 30 天变 refresh，边界明确
//  - rule.LastUpdated 在 currentDate 之后（future timestamp）→
//    DaysSinceUpdate 负 / Action=ignore / Reason 含差异字样
//  - 枚举契约：AllStalenessActions=3；IsValidStalenessAction 覆盖 3 真值 + 1 假值
//  - 部分天数（89h59m）应整型截断为 0 天（边界 off-by-one 防御）
//
// 反拟真: 时间戳用 RFC3339 字面量 + 明确 duration 偏移；rule 内 drug_code
// 仍占位为 <EXAMPLE_DRUG_*>。
package align

import (
	"strings"
	"testing"
	"time"

	"multi-source-dispenser-explain/internal/model"
)

// fixedNow anchors all time math in this test suite.  Real time.Time is
// a concrete moment; using a fixed value keeps tests deterministic and
// immune to wall-clock drift.
var fixedNow = time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC)

// buildRuleWithAge returns a freshly-constructed model.Rule whose
// LastUpdated is set to fixedNow - days days.  DrugCode uses the
// <EXAMPLE_DRUG_*> placeholder per 反拟真 discipline; DrugName is left
// empty because staleness never reads it.
func buildRuleWithAge(days int) model.Rule {
	t := fixedNow.AddDate(0, 0, -days)
	return model.Rule{
		Source:      model.SourceProvincial,
		DrugCode:    model.DrugCode("<EXAMPLE_DRUG_STALENESS_001>"),
		DrugName:    model.DrugName("<EXAMPLE_DRUG_NAME>"),
		ReimburseClass: model.ClassJia,
		Version:     model.RuleVersion("v2024.1"),
		LastUpdated: &t,
	}
}

// buildRuleMissingTimestamp returns a rule with LastUpdated=nil — the
// "data missing" branch StalenessCheck has to handle gracefully.
func buildRuleMissingTimestamp() model.Rule {
	return model.Rule{
		Source:         model.SourceNational,
		DrugCode:       model.DrugCode("<EXAMPLE_DRUG_STALENESS_002>"),
		DrugName:       model.DrugName("<EXAMPLE_DRUG_NAME>"),
		ReimburseClass: model.ClassYi,
		Version:        model.RuleVersion("v2024.Q1"),
		LastUpdated:    nil,
	}
}

// ---------------------------------------------------------------------------
// 4 个核心用例（task spec 直接对齐）
// ---------------------------------------------------------------------------

// TestStalenessCheck_Fresh_30Days_ActionIgnore 覆盖 case 1：fresh（30 天）
// 应得 ignore action，IsStale=false。
func TestStalenessCheck_Fresh_30Days_ActionIgnore(t *testing.T) {
	rule := buildRuleWithAge(30)
	got := StalenessCheck(rule, fixedNow, DefaultStalenessThresholdDays)

	if got.IsStale {
		t.Errorf("IsStale: want false (30 days < 90 threshold), got true")
	}
	if got.DaysSinceUpdate != 30 {
		t.Errorf("DaysSinceUpdate: want 30, got %d", got.DaysSinceUpdate)
	}
	if got.RecommendedAction != ActionIgnore {
		t.Errorf("RecommendedAction: want %q, got %q",
			ActionIgnore, got.RecommendedAction)
	}
	if !strings.Contains(got.Reason, "30") {
		t.Errorf("Reason should mention 30 days, got %q", got.Reason)
	}
	if !strings.Contains(got.Reason, "新鲜") {
		t.Errorf("Reason should contain 新鲜 marker for ignore path, got %q",
			got.Reason)
	}
}

// TestStalenessCheck_Boundary_90Days_ActionRefresh 覆盖 case 2 边界：
// DaysSinceUpdate == thresholdDays 时应判 refresh（闭区间）。这是
// task 22 step 3「边界（90 天 / 91 天）」用 case。
func TestStalenessCheck_Boundary_90Days_ActionRefresh(t *testing.T) {
	rule := buildRuleWithAge(90)
	got := StalenessCheck(rule, fixedNow, DefaultStalenessThresholdDays)

	if !got.IsStale {
		t.Errorf("IsStale: want true (90 days == 90 threshold), got false")
	}
	if got.DaysSinceUpdate != 90 {
		t.Errorf("DaysSinceUpdate: want 90, got %d", got.DaysSinceUpdate)
	}
	if got.RecommendedAction != ActionRefresh {
		t.Errorf("RecommendedAction: want %q, got %q",
			ActionRefresh, got.RecommendedAction)
	}
	if !strings.Contains(got.Reason, "90") {
		t.Errorf("Reason should mention 90 days, got %q", got.Reason)
	}
	if !strings.Contains(got.Reason, "阈值") {
		t.Errorf("Reason should contain 阈值 marker for refresh path, got %q",
			got.Reason)
	}
}

// TestStalenessCheck_Boundary_91Days_ActionRefresh 覆盖 case 2 边界 91：
// 超过阈值一天，仍 refresh。
func TestStalenessCheck_Boundary_91Days_ActionRefresh(t *testing.T) {
	rule := buildRuleWithAge(91)
	got := StalenessCheck(rule, fixedNow, DefaultStalenessThresholdDays)

	if !got.IsStale {
		t.Errorf("IsStale: want true (91 days > 90 threshold), got false")
	}
	if got.DaysSinceUpdate != 91 {
		t.Errorf("DaysSinceUpdate: want 91, got %d", got.DaysSinceUpdate)
	}
	if got.RecommendedAction != ActionRefresh {
		t.Errorf("RecommendedAction: want %q, got %q",
			ActionRefresh, got.RecommendedAction)
	}
}

// TestStalenessCheck_Stale_180Days_ActionRefresh 覆盖 case 3：stale（180 天）
// 应得 refresh action，IsStale=true。
func TestStalenessCheck_Stale_180Days_ActionRefresh(t *testing.T) {
	rule := buildRuleWithAge(180)
	got := StalenessCheck(rule, fixedNow, DefaultStalenessThresholdDays)

	if !got.IsStale {
		t.Errorf("IsStale: want true (180 days >> 90 threshold), got false")
	}
	if got.DaysSinceUpdate != 180 {
		t.Errorf("DaysSinceUpdate: want 180, got %d", got.DaysSinceUpdate)
	}
	if got.RecommendedAction != ActionRefresh {
		t.Errorf("RecommendedAction: want %q, got %q",
			ActionRefresh, got.RecommendedAction)
	}
	if !strings.Contains(got.Reason, "180") {
		t.Errorf("Reason should mention 180 days, got %q", got.Reason)
	}
	if !strings.Contains(got.Reason, "刷新") {
		t.Errorf("Reason should suggest 刷新 for refresh path, got %q",
			got.Reason)
	}
}

// ---------------------------------------------------------------------------
// 边界 / 防御用例
// ---------------------------------------------------------------------------

// TestStalenessCheck_MissingTimestamp_ActionWarn 验证 nil LastUpdated 走
// 兜底分支：IsStale=false / DaysSinceUpdate=-1 sentinel / Action=warn /
// Reason 含 "未提供 last_updated"。
func TestStalenessCheck_MissingTimestamp_ActionWarn(t *testing.T) {
	rule := buildRuleMissingTimestamp()
	got := StalenessCheck(rule, fixedNow, DefaultStalenessThresholdDays)

	if got.IsStale {
		t.Errorf("IsStale: want false (missing timestamp, do not auto-classify stale), got true")
	}
	if got.DaysSinceUpdate != -1 {
		t.Errorf("DaysSinceUpdate: want -1 sentinel, got %d", got.DaysSinceUpdate)
	}
	if got.RecommendedAction != ActionWarn {
		t.Errorf("RecommendedAction: want %q (missing-data warns, never refreshes), got %q",
			ActionWarn, got.RecommendedAction)
	}
	if !strings.Contains(got.Reason, "last_updated") {
		t.Errorf("Reason should mention last_updated, got %q", got.Reason)
	}
	if !strings.Contains(got.Reason, "人工") {
		t.Errorf("Reason should suggest 人工核对, got %q", got.Reason)
	}
}

// TestStalenessCheck_WarnZone_ActionWarn 验证 30 < days < 90 但在
// warnFraction×threshold=76.5+1=77 天之后的区间（77..89 天）属于 warn
// 而非 ignore 或 refresh。
func TestStalenessCheck_WarnZone_ActionWarn(t *testing.T) {
	// 80 days → still under 90 (refresh) but above 76 (warn zone floor).
	rule := buildRuleWithAge(80)
	got := StalenessCheck(rule, fixedNow, DefaultStalenessThresholdDays)

	if got.IsStale {
		t.Errorf("IsStale: want false (80 days under refresh threshold), got true")
	}
	if got.DaysSinceUpdate != 80 {
		t.Errorf("DaysSinceUpdate: want 80, got %d", got.DaysSinceUpdate)
	}
	if got.RecommendedAction != ActionWarn {
		t.Errorf("RecommendedAction: want %q, got %q",
			ActionWarn, got.RecommendedAction)
	}
	if !strings.Contains(got.Reason, "阈值") {
		t.Errorf("Reason should reference 阈值 for warn path, got %q", got.Reason)
	}
}

// TestStalenessCheck_ZeroThreshold_FallsBackToDefault 验证
// thresholdDays=0 走 DefaultStalenessThresholdDays=90（与 cmd/dispense
// 端 cfg 未传字段的契约一致）。
func TestStalenessCheck_ZeroThreshold_FallsBackToDefault(t *testing.T) {
	rule := buildRuleWithAge(120) // > 90 → must refresh
	got := StalenessCheck(rule, fixedNow, 0)
	if got.RecommendedAction != ActionRefresh {
		t.Errorf("RecommendedAction: want %q (default threshold=90, 120>90), got %q",
			ActionRefresh, got.RecommendedAction)
	}
	if got.DaysSinceUpdate != 120 {
		t.Errorf("DaysSinceUpdate: want 120, got %d", got.DaysSinceUpdate)
	}
}

// TestStalenessCheck_NegativeThreshold_FallsBackToDefault 验证传入负数
// threshold 不会 panic 或返回错乱 action。
func TestStalenessCheck_NegativeThreshold_FallsBackToDefault(t *testing.T) {
	rule := buildRuleWithAge(45) // safe-fresh zone
	got := StalenessCheck(rule, fixedNow, -7)
	// 45 < 90 → ignore (or warn if 45 ≥ 76); here 45 < 76 → ignore.
	if got.RecommendedAction != ActionIgnore {
		t.Errorf("RecommendedAction: want %q (negative threshold falls back to 90, 45 < 76), got %q",
			ActionIgnore, got.RecommendedAction)
	}
}

// TestStalenessCheck_CustomThreshold_FlagsRefreshEarlier 验证自定义短
// 阈值（如 30 天）确实改变判定 — 用于抗菌药 weekly cadence 场景。
func TestStalenessCheck_CustomThreshold_FlagsRefreshEarlier(t *testing.T) {
	rule := buildRuleWithAge(31)
	got := StalenessCheck(rule, fixedNow, 30)
	if !got.IsStale {
		t.Errorf("IsStale: want true (31 days > 30 threshold), got false")
	}
	if got.RecommendedAction != ActionRefresh {
		t.Errorf("RecommendedAction: want %q with custom 30-day threshold, got %q",
			ActionRefresh, got.RecommendedAction)
	}
}

// TestStalenessCheck_FutureTimestamp_NegativeDays 验证 last_updated 比
// currentDate 将来时给出负 days，且 action=ignore / Reason 含差异字样。
// 这种情况罕见但应可处理（YAML 作者写错日期，审计员应得警告）。
func TestStalenessCheck_FutureTimestamp_NegativeDays(t *testing.T) {
	rule := buildRuleWithAge(-30) // -30 → last_updated is 30 days in the future
	got := StalenessCheck(rule, fixedNow, DefaultStalenessThresholdDays)

	if got.IsStale {
		t.Errorf("IsStale: want false (future timestamp), got true")
	}
	if got.DaysSinceUpdate != -30 {
		t.Errorf("DaysSinceUpdate: want -30 (future), got %d", got.DaysSinceUpdate)
	}
	if got.RecommendedAction != ActionIgnore {
		t.Errorf("RecommendedAction: want %q (future timestamp uses ignore), got %q",
			ActionIgnore, got.RecommendedAction)
	}
	if !strings.Contains(got.Reason, "差异") {
		t.Errorf("Reason should mention 差异 for future timestamp, got %q",
			got.Reason)
	}
}

// TestStalenessCheck_PartialDayTruncatesToZero 验证 23h59m 仍被算作
// 0 天（截断向下到整日），避免 off-by-one 把所有"今天刚发的"规则
// 推入 warn zone。
func TestStalenessCheck_PartialDayTruncatesToZero(t *testing.T) {
	lu := fixedNow.Add(-23 * time.Hour).Add(-59 * time.Minute)
	rule := model.Rule{
		Source:         model.SourceProvincial,
		DrugCode:       model.DrugCode("<EXAMPLE_DRUG_FRESH>"),
		ReimburseClass: model.ClassJia,
		Version:        model.RuleVersion("v2024.1"),
		LastUpdated:    &lu,
	}
	got := StalenessCheck(rule, fixedNow, DefaultStalenessThresholdDays)

	if got.DaysSinceUpdate != 0 {
		t.Errorf("DaysSinceUpdate: want 0 (truncate partial day), got %d",
			got.DaysSinceUpdate)
	}
	if got.RecommendedAction != ActionIgnore {
		t.Errorf("RecommendedAction: want %q (same-day rules are fresh), got %q",
			ActionIgnore, got.RecommendedAction)
	}
}

// TestStalenessEnums_Coverage 验证枚举契约：3 档值 + IsValid 接受 3 真值
// + 拒绝 1 伪值 + AllStalenessActions 顺序为 refresh / warn / ignore。
// 这是 task 33 的 JSONL schema 校验喂数契约。
func TestStalenessEnums_Coverage(t *testing.T) {
	all := AllStalenessActions()
	if len(all) != 3 {
		t.Fatalf("AllStalenessActions length: want 3, got %d (%v)", len(all), all)
	}
	if all[0] != ActionRefresh || all[1] != ActionWarn || all[2] != ActionIgnore {
		t.Errorf("AllStalenessActions order: want [refresh warn ignore], got %v", all)
	}
	for _, a := range all {
		if !IsValidStalenessAction(a) {
			t.Errorf("IsValidStalenessAction(%q) = false, want true", a)
		}
	}
	if IsValidStalenessAction(StalenessAction("yellow")) {
		t.Errorf("IsValidStalenessAction(yellow) = true, want false")
	}
}

// TestDaysBetween_BoundaryCases 验证 daysBetween helper 在几个边界：
// 0/24h/-24h/89h59m（截断）/24h exact（截断上 1）。这是 staleness 的
// off-by-one 风险点，独立保障。
//
// 函数契约: daysBetween(from, to) = (to - from) / 24h 截断朝零。
// 因此 from = base - 24h → days = +1; from = base + 24h → days = -1。
// 测试覆盖「过去 from」和「未来 from」两侧，验证对称性。
func TestDaysBetween_BoundaryCases(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		from time.Time
		want int
	}{
		// from 在过去（典型 stale check 场景）
		{"exact_same", base, 0},
		{"from_24h_in_past_minus_1ns", base.Add(-24*time.Hour + time.Nanosecond), 0},
		{"from_24h_in_past_exact", base.Add(-24 * time.Hour), 1},
		{"from_48h_in_past_exact", base.Add(-48 * time.Hour), 2},
		{"from_89h59m_in_past", base.Add(-(89*time.Hour + 59*time.Minute)), 3},
		// from 在未来（异常时间戳场景，verify 拒绝仍是有限天数）
		{"from_24h_in_future_exact", base.Add(24 * time.Hour), -1},
		{"from_48h_in_future_exact", base.Add(48 * time.Hour), -2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := daysBetween(tc.from, base)
			if got != tc.want {
				t.Errorf("daysBetween(%s, %s) = %d, want %d",
					tc.from.Format(time.RFC3339), base.Format(time.RFC3339),
					got, tc.want)
			}
		})
	}
}
