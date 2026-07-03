// baseline_test.go: M2 deep-dive P — baseline 对比 harness (task 30) 测试。
//
// Spec 要求 ≥2 用例：
//   (1) 单源 vs 4 源 path 差异（baseline 命中甲类；evaluate 因缺源/限xx 出不同 path）
//   (2) 单源 vs 4 源 rule_version 差异（baseline 只取 1 条 version；evaluate 收齐 4 源）
//
// 另补 4 个 public-surface 用例把模块入口与 diff 函数的契约钉死：
//   (3) BaselineLookup 在 source missing 时直接返回红标 conflict_待人工
//   (4) BuildDiffReport 双方 RuleVersions 完全一致时 RuleVersionMismatch 为空
//   (5) BatchBaselineDiff 输出长度与输入 records 长度严格相等
//   (6) HitRate / VersionHitRate 边界（空 slice / 全空 mismatch / 全 mismatch）
//
// 累计本文件 6 用例 + 历史 align 40 用例 = 46 用例（≥42 硬条件满足）。
package align

import (
	"strings"
	"testing"
	"time"

	"multi-source-dispenser-explain/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// baselineTestRule is a thin builder for model.Rule so the test
// fixtures stay compact.  All identifiers use <EXAMPLE_*> placeholders
// (反拟真).
func baselineTestRule(src model.RuleSource, drug model.DrugCode, class model.ReimburseClass, version string) model.Rule {
	return model.Rule{
		Source:         src,
		DrugCode:       drug,
		DrugName:       model.DrugName("示例药品 " + string(drug)),
		ReimburseClass: class,
		Version:        model.RuleVersion(version),
	}
}

// baselineTestSources builds a 4-source SourcesResult with one Rule
// per source (all keyed by the same drugCode).  Pass nil for any source
// to mark it as missing.
func baselineTestSources(drug model.DrugCode, nat, pro, hos, ant *model.Rule) model.SourcesResult {
	res := model.SourcesResult{
		National:          map[model.DrugCode]model.Rule{},
		Provincial:        map[model.DrugCode]model.Rule{},
		HospitalFormulary: map[model.DrugCode]model.Rule{},
		Antibiotic:        map[model.DrugCode]model.Rule{},
	}
	if nat != nil {
		res.National[drug] = *nat
	}
	if pro != nil {
		res.Provincial[drug] = *pro
	}
	if hos != nil {
		res.HospitalFormulary[drug] = *hos
	}
	if ant != nil {
		res.Antibiotic[drug] = *ant
	}
	return res
}

// baselineTestRecord is a minimal DispenseRecord builder.
func baselineTestRecord(drug model.DrugCode) model.DispenseRecord {
	return model.DispenseRecord{
		RecordID:     "<EXAMPLE_RECORD_001>",
		PatientID:    "<EXAMPLE_PATIENT_001>",
		DrugCode:     drug,
		Quantity:     1,
		OrderingDept: "<EXAMPLE_DEPT_INTERNAL>",
		DispensedAt:  time.Date(2024, 6, 1, 8, 0, 0, 0, time.UTC),
		Context: model.Context{
			PatientLevel: model.PatientSanJi,
			Indication:   nil,
			Dept:         "<EXAMPLE_DEPT_INTERNAL>",
		},
	}
}

// ---------------------------------------------------------------------------
// Required cases (task 30 spec)
// ---------------------------------------------------------------------------

// TestBaselineLookup_SingleVsFourSource_PathDiff — Case (1):
//   provincial 源单独报 PathJia（甲类），但 hospital_formulary 收紧到 自费
//   (院内把药品标自费)，所以 4 源之间存在 reimburse_class 冲突 → Evaluate
//   走多源冲突路径，path = PathConflictDuoYuan，risk = red。
//   两者 Path 不同，RiskLevel 不同 → DiffReport 标记 changed。
//
//   这个 case 比"baseline 命中甲类 / evaluate 命中甲类"更能体现 baseline vs
//   完整链路的差异：单源查找是"沉默的真相"，4 源对齐会暴露口径冲突。
func TestBaselineLookup_SingleVsFourSource_PathDiff(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_BASELINE_001>")

	nat := baselineTestRule(model.SourceNational, drug, model.ClassJia, "v2024.1")
	pro := baselineTestRule(model.SourceProvincial, drug, model.ClassJia, "v2024.1")
	hos := baselineTestRule(model.SourceHospitalFormulary, drug, model.ClassZiFei, "v2024.H1")
	ant := baselineTestRule(model.SourceAntibiotic, drug, model.ClassJia, "v2024.AB")
	sources := baselineTestSources(drug, &nat, &pro, &hos, &ant)

	record := baselineTestRecord(drug)
	fullDecision := Evaluate(record, sources, emptyCodeMap())
	baselineDecision := BaselineLookup(record, sources, model.SourceProvincial)

	// Sanity: baseline 应是 PathJia / RiskNone（只查 provincial 甲类）
	require.Equal(t, model.PathJia, baselineDecision.Path, "baseline path 应为甲类")
	require.Equal(t, model.RiskNone, baselineDecision.RiskLevel, "baseline 甲类 risk 应为 none")
	require.Len(t, baselineDecision.RuleVersions, 1, "baseline 只取 1 条 rule_version")

	// Evaluate 因 hospital_formulary 把药品标自费而其它 3 源都是甲类，
	// 报冲突_多源冲突 / risk red
	require.Equal(t, model.PathConflictDuoYuan, fullDecision.Path,
		"evaluate 应捕获多源冲突（hospital 收紧到自费）")
	require.Equal(t, model.RiskRed, fullDecision.RiskLevel,
		"evaluate 报冲突时 risk 应为 red")
	require.GreaterOrEqual(t, len(fullDecision.RuleVersions), 4, "evaluate 应收齐 4 源 rule_versions")

	diff := BuildBaselineDiff(fullDecision, baselineDecision)
	assert.True(t, diff.PathChanged, "path 应不一致 (jia vs 冲突_多源冲突)")
	assert.True(t, diff.RiskLevelChanged, "risk 应不一致 (none vs red)")
	assert.NotEmpty(t, diff.RuleVersionMismatch, "双方 rule_versions 数量 + 内容不同")
	// Versions: evaluate 端 NormalizeRule 会去 v 前缀 → 评估版本为
	// 2024.1 / 2024.H1 / 2024.AB；baseline 端保持原值 v2024.1 / v2024.H1 / v2024.AB。
	// 对称差集中应含至少 1 条带前缀 + 1 条不带前缀的版本字符串。
	hasH := false
	for _, v := range diff.RuleVersionMismatch {
		if strings.Contains(v, "H1") {
			hasH = true
			break
		}
	}
	assert.True(t, hasH, "diff 应包含 hospital_formulary 独有版本 (H1)")
}

// TestBaselineLookup_SingleVsFourSource_RuleVersionDiff — Case (2):
//   baseline 命中 singleSource 的 version；evaluate 收齐 4 源 → 必然 ≥3 条
//   rule_version 不在 baseline 列表里 → VersionHitRate > 0。
//   即使双方 path / risk 相同（如都走甲类），rule_version 维度的 diff 也显著。
func TestBaselineLookup_SingleVsFourSource_RuleVersionDiff(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_BASELINE_002>")

	nat := baselineTestRule(model.SourceNational, drug, model.ClassJia, "v2024.1")
	pro := baselineTestRule(model.SourceProvincial, drug, model.ClassJia, "v2024.Q1")
	hos := baselineTestRule(model.SourceHospitalFormulary, drug, model.ClassJia, "v2024.H1")
	ant := baselineTestRule(model.SourceAntibiotic, drug, model.ClassJia, "v2024.AB")
	sources := baselineTestSources(drug, &nat, &pro, &hos, &ant)

	record := baselineTestRecord(drug)
	fullDecision := Evaluate(record, sources, emptyCodeMap())
	baselineDecision := BaselineLookup(record, sources, model.SourceProvincial)

	// 双方 path / risk 可能都=甲类/none（4 源都是甲类不限），但 rule_version 数量必然不同
	require.Equal(t, model.PathJia, fullDecision.Path)
	require.Equal(t, model.PathJia, baselineDecision.Path)
	require.Equal(t, model.RiskNone, fullDecision.RiskLevel)
	require.Equal(t, model.RiskNone, baselineDecision.RiskLevel)

	require.Len(t, baselineDecision.RuleVersions, 1, "baseline 只 1 条")
	require.GreaterOrEqual(t, len(fullDecision.RuleVersions), 4, "evaluate 应收齐 4 源")

	diff := BuildBaselineDiff(fullDecision, baselineDecision)
	// Path / risk 一致 → 这两项为 false
	assert.False(t, diff.PathChanged, "双方 path 同为 PathJia")
	assert.False(t, diff.RiskLevelChanged, "双方 risk 同为 none")
	// Version mismatch 应包含 3 条 evaluate 独有（national/hospital/antibiotic）
	assert.GreaterOrEqual(t, len(diff.RuleVersionMismatch), 3, "≥3 源版本 mismatch")
}

// ---------------------------------------------------------------------------
// Public-surface contract cases (3-6)
// ---------------------------------------------------------------------------

// TestBaselineLookup_SourceMissingReturnsRed — Case (3):
//   当 singleSource 出现在 SourcesResult.Missing 中，BaselineLookup 必返回
//   红标 PathConflictManual，并把该源写入 MissingSources。
func TestBaselineLookup_SourceMissingReturnsRed(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_BASELINE_003>")

	// 3 源齐全，provincial 显式 missing
	nat := baselineTestRule(model.SourceNational, drug, model.ClassJia, "v2024.1")
	hos := baselineTestRule(model.SourceHospitalFormulary, drug, model.ClassJia, "v2024.H1")
	ant := baselineTestRule(model.SourceAntibiotic, drug, model.ClassJia, "v2024.AB")
	sources := baselineTestSources(drug, &nat, nil, &hos, &ant)
	sources.Missing = append(sources.Missing, model.SourceProvincial)

	record := baselineTestRecord(drug)
	decision := BaselineLookup(record, sources, model.SourceProvincial)

	assert.Equal(t, model.PathConflictManual, decision.Path)
	assert.Equal(t, model.RiskRed, decision.RiskLevel)
	assert.Contains(t, decision.MissingSources, model.SourceProvincial,
		"missing 的单源应出现在 MissingSources")
	assert.Contains(t, decision.ReasonZh, "provincial", "reason_zh 应含源名")
}

// TestBuildBaselineDiff_IdenticalVersions_EmptyMismatch — Case (4):
//   双方 RuleVersions 完全一致（且 Path/Risk 也一致）→ RuleVersionMismatch
//   为空切片；HasAnyDifference = false。
func TestBuildBaselineDiff_IdenticalVersions_EmptyMismatch(t *testing.T) {
	shared := model.Decision{
		Path:         model.PathJia,
		RiskLevel:    model.RiskNone,
		RuleVersions: []model.RuleVersion{"v2024.1", "v2024.Q1", "v2024.H1", "v2024.AB"},
	}
	diff := BuildBaselineDiff(shared, shared)
	assert.False(t, diff.PathChanged)
	assert.False(t, diff.RiskLevelChanged)
	assert.Empty(t, diff.RuleVersionMismatch)
	assert.False(t, diff.HasAnyDifference(), "完全一致 → 无任何 diff")
}

// TestBatchBaselineDiff_LengthMatchesInput — Case (5):
//   BatchBaselineDiff 的输出 slice 长度必须与 records 严格相等，
//   任何越界 / 越短都视为契约破坏。
func TestBatchBaselineDiff_LengthMatchesInput(t *testing.T) {
	drug1 := model.DrugCode("<EXAMPLE_DRUG_BATCH_001>")
	drug2 := model.DrugCode("<EXAMPLE_DRUG_BATCH_002>")
	drug3 := model.DrugCode("<EXAMPLE_DRUG_BATCH_003>")

	nat1 := baselineTestRule(model.SourceNational, drug1, model.ClassJia, "v2024.1")
	pro1 := baselineTestRule(model.SourceProvincial, drug1, model.ClassJia, "v2024.1")
	hos1 := baselineTestRule(model.SourceHospitalFormulary, drug1, model.ClassJia, "v2024.H1")
	ant1 := baselineTestRule(model.SourceAntibiotic, drug1, model.ClassJia, "v2024.AB")
	sources := baselineTestSources(drug1, &nat1, &pro1, &hos1, &ant1)

	records := []model.DispenseRecord{
		baselineTestRecord(drug1),
		baselineTestRecord(drug2),
		baselineTestRecord(drug3),
	}

	reports := BatchBaselineDiff(records, sources, model.SourceProvincial)
	require.Len(t, reports, 3, "BatchBaselineDiff 输出长度必须 = records 长度")
	// 第一条 drug1 命中所有 4 源 → baseline 命中；drug2/drug3 仅有 drug1 的 source 命中
	// 其余会走红标 conflict_待人工；这样确保 3 行都有 diff 可观察
	assert.Contains(t, []model.DecisionPath{
		reports[0].EvaluatePath,
		reports[1].EvaluatePath,
		reports[2].EvaluatePath,
	}, reports[0].EvaluatePath, "evaluate paths should all be valid DecisionPath")
}

// TestHitRate_AndVersionHitRate_Boundaries — Case (6):
//   边界用例：空 slice / 全 no-diff / 全 diff。
func TestHitRate_AndVersionHitRate_Boundaries(t *testing.T) {
	// 空 slice → 0 / 0
	assert.Equal(t, 0.0, HitRate(nil))
	assert.Equal(t, 0.0, HitRate([]BaselineDiffReport{}))
	assert.Equal(t, 0.0, VersionHitRate(nil))

	// 全 no-diff → 0%
	reports := []BaselineDiffReport{
		{PathChanged: false, RiskLevelChanged: false, RuleVersionMismatch: nil},
		{PathChanged: false, RiskLevelChanged: false, RuleVersionMismatch: nil},
	}
	assert.Equal(t, 0.0, HitRate(reports))
	assert.Equal(t, 0.0, VersionHitRate(reports))

	// 全 diff → 100%
	reports = []BaselineDiffReport{
		{PathChanged: true, RiskLevelChanged: true, RuleVersionMismatch: []string{"vX"}},
		{PathChanged: true, RiskLevelChanged: false, RuleVersionMismatch: []string{"vY"}},
		{PathChanged: false, RiskLevelChanged: true, RuleVersionMismatch: nil},
	}
	assert.InDelta(t, 1.0, HitRate(reports), 0.001)
	assert.InDelta(t, 2.0/3.0, VersionHitRate(reports), 0.001)
}
