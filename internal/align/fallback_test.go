// fallback_test.go: M2 missing-source escalation (task 7).
//
// Covers the four required edge cases from the task spec plus one
// extra to lock down the no-missing case:
//
//  1. 1 source missing → 风险等级上调 1 档 (none → yellow)
//  2. 2 sources missing → 风险等级上调 2 档 (none → red)
//  3. 3 sources missing → path 改为 冲突_待人工
//  4. 缺源 reason_zh 标注 源名+版本
//  5. 0 missing → 维持原裁决（无 annotation）
package align

import (
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// allPresentRules returns a length-4 array with one rule per source.
// Reused across the fallback tests for the no-missing baseline.
func allPresentRules() [4]NormalizedRule {
	return [4]NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_100>", model.ClassJia, "hospital_level", model.LevelErJi及以上),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_100>", model.ClassJia),
		mkRule(model.SourceHospitalFormulary, "<EXAMPLE_DRUG_100>", model.ClassJia),
		mkRule(model.SourceAntibiotic, "<EXAMPLE_DRUG_100>", model.ClassJia, "antibiotic", model.AntibioticNonRestricted),
	}
}

// withMissing returns a copy of the rules array where the rule at the
// given source index has DrugCode cleared (simulating a missing
// source from the loader registry).  The other entries are kept
// verbatim.
func withMissing(rules [4]NormalizedRule, missing ...model.RuleSource) [4]NormalizedRule {
	for _, m := range missing {
		for i := range rules {
			if rules[i].Source == m {
				rules[i] = NormalizedRule{
					Source:  rules[i].Source,
					Version: rules[i].Version,
				}
				break
			}
		}
	}
	return rules
}

// TestResolveWithFallback_NoMissing: 四源均存在 → 风险等级维持
// (RiskNone)、reason_zh 不带「缺源=」标签、policy 标记为 no_missing。
func TestResolveWithFallback_NoMissing(t *testing.T) {
	rules := allPresentRules()
	drug := NormalizedDrug{
		InternalCode: "<EXAMPLE_DRUG_100>",
		NationalCode: "<EXAMPLE_NATIONAL_100>",
		Name:         "示例药品 100",
		ResolvedBy:   CodeResolvedExact,
	}
	ctx := model.Context{
		PatientLevel: model.PatientSanJi,
		Indication:   []string{"<EXAMPLE_IND_001>"},
		Dept:         "感染科",
	}
	dec := ResolveWithFallback(drug, ctx, rules, nil)
	assert.NotEqual(t, model.RiskRed, dec.RiskLevel, "no missing should not be red")
	assert.NotContains(t, dec.ReasonZh, "缺源=", "no-missing reason must not mention 缺源")
	// Verify the audit row carries the no_missing policy label.
	policyFound := false
	for _, row := range dec.SourceFieldTrace {
		if row.Field == "fallback_policy" && strings.Contains(row.Value, "policy=no_missing") {
			policyFound = true
		}
	}
	assert.True(t, policyFound, "expected no_missing policy row in trace; got %v", dec.SourceFieldTrace)
}

// TestResolveWithFallback_OneMissing: 缺 1 源 → 风险等级 none→yellow。
// 同时 reason_zh 必须含 "<源名>缺失 <version>"。
func TestResolveWithFallback_OneMissing(t *testing.T) {
	rules := withMissing(allPresentRules(), model.SourceAntibiotic)
	drug := NormalizedDrug{
		InternalCode: "<EXAMPLE_DRUG_100>",
		NationalCode: "<EXAMPLE_NATIONAL_100>",
		Name:         "示例药品 100",
	}
	ctx := model.Context{PatientLevel: model.PatientSanJi}
	dec := ResolveWithFallback(drug, ctx, rules, []model.RuleSource{model.SourceAntibiotic})
	assert.Equal(t, model.RiskYellow, dec.RiskLevel, "1 missing should bump risk to yellow")
	assert.Contains(t, dec.ReasonZh, "缺源=", "reason should mention 缺源=")
	assert.Contains(t, dec.ReasonZh, "antibiotic", "reason should name the missing source")
	assert.Contains(t, dec.ReasonZh, "v2024.1", "reason should quote the source version")
	// MissingSources is propagated.
	require.Len(t, dec.MissingSources, 1)
	assert.Equal(t, model.SourceAntibiotic, dec.MissingSources[0])
}

// TestResolveWithFallback_TwoMissing: 缺 2 源 → 风险等级 none→red。
func TestResolveWithFallback_TwoMissing(t *testing.T) {
	rules := withMissing(allPresentRules(), model.SourceAntibiotic, model.SourceProvincial)
	drug := NormalizedDrug{InternalCode: "<EXAMPLE_DRUG_100>", NationalCode: "<EXAMPLE_NATIONAL_100>"}
	ctx := model.Context{PatientLevel: model.PatientSanJi}
	dec := ResolveWithFallback(drug, ctx, rules,
		[]model.RuleSource{model.SourceAntibiotic, model.SourceProvincial})
	assert.Equal(t, model.RiskRed, dec.RiskLevel, "2 missing should bump risk to red")
	assert.Contains(t, dec.ReasonZh, "缺源=")
	// Both names appear in the reason.
	assert.Contains(t, dec.ReasonZh, "antibiotic")
	assert.Contains(t, dec.ReasonZh, "provincial")
	// MissingSources is propagated in stable order.
	require.Len(t, dec.MissingSources, 2)
}

// TestResolveWithFallback_ThreeMissing: 缺 3 源 → 仅剩 1 源 →
// 路径改为 冲突_待人工，reason 包含「仅剩」+ 生存源名。
func TestResolveWithFallback_ThreeMissing(t *testing.T) {
	rules := withMissing(allPresentRules(), model.SourceProvincial, model.SourceHospitalFormulary, model.SourceAntibiotic)
	drug := NormalizedDrug{InternalCode: "<EXAMPLE_DRUG_100>", NationalCode: "<EXAMPLE_NATIONAL_100>"}
	ctx := model.Context{PatientLevel: model.PatientSanJi}
	dec := ResolveWithFallback(drug, ctx, rules,
		[]model.RuleSource{model.SourceProvincial, model.SourceHospitalFormulary, model.SourceAntibiotic})
	assert.Equal(t, model.PathConflictManual, dec.Path, "3 missing should force 冲突_待人工")
	assert.Equal(t, model.RiskRed, dec.RiskLevel)
	assert.Contains(t, dec.ReasonZh, "仅剩")
	assert.Contains(t, dec.ReasonZh, "national", "reason should name the surviving source")
}

// TestResolveWithFallback_AllMissing: 缺 4 源 → 路径改为 缺源_降级裁决
// (PathFallback)，理由固定模板。
func TestResolveWithFallback_AllMissing(t *testing.T) {
	rules := [4]NormalizedRule{}
	drug := NormalizedDrug{}
	ctx := model.Context{}
	dec := ResolveWithFallback(drug, ctx, rules, model.AllRuleSources())
	assert.Equal(t, model.PathFallback, dec.Path)
	assert.Equal(t, model.RiskRed, dec.RiskLevel)
	assert.Contains(t, dec.ReasonZh, "四源规则均缺失")
}

// TestEscalateRisk: escalateRisk 自身的小表测试，确认 0/1/2/3 步
// 都不越界 red。
func TestEscalateRisk(t *testing.T) {
	assert.Equal(t, model.RiskNone, escalateRisk(model.RiskNone, 0))
	assert.Equal(t, model.RiskYellow, escalateRisk(model.RiskNone, 1))
	assert.Equal(t, model.RiskRed, escalateRisk(model.RiskNone, 2))
	assert.Equal(t, model.RiskRed, escalateRisk(model.RiskNone, 3), "clamped at red")
	assert.Equal(t, model.RiskYellow, escalateRisk(model.RiskYellow, 0))
	assert.Equal(t, model.RiskRed, escalateRisk(model.RiskYellow, 1))
	assert.Equal(t, model.RiskRed, escalateRisk(model.RiskYellow, 5), "clamped")
	assert.Equal(t, model.RiskRed, escalateRisk(model.RiskRed, 1), "red stays red")
}

// TestAppendMissingReason: 缺源 reason 拼接函数单独测一遍，确认
// 包含源名 + 版本、多源时按字典序排列、空 base 不产生多余分隔符。
func TestAppendMissingReason(t *testing.T) {
	rules := allPresentRules()
	// Base empty → no leading "；".
	got := appendMissingReason("", []model.RuleSource{model.SourceAntibiotic}, rules, 1, PolicyEscalateOne)
	assert.Equal(t, "缺源=antibiotic缺失 v2024.1", got)

	// Base non-empty → joined with "；".
	got2 := appendMissingReason("按甲类", []model.RuleSource{model.SourceAntibiotic}, rules, 1, PolicyEscalateOne)
	assert.Equal(t, "按甲类；缺源=antibiotic缺失 v2024.1", got2)

	// Multiple missing sources → sorted alphabetically.
	got3 := appendMissingReason("按乙类",
		[]model.RuleSource{model.SourceAntibiotic, model.SourceProvincial}, rules, 2, PolicyEscalateTwo)
	// "antibiotic" < "provincial" alphabetically.
	assert.Contains(t, got3, "antibiotic缺失 v2024.1;provincial缺失 v2024.1")
	// Sorted: antibiotic must appear before provincial.
	assert.True(t, strings.Index(got3, "antibiotic") < strings.Index(got3, "provincial"),
		"missing sources must be sorted alphabetically: %s", got3)
}
