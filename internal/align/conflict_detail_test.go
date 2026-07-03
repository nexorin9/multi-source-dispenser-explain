// conflict_detail_test.go: M2 字段级冲突详情报告（task 20 — deep-dive F）。
//
// Covers the three required edge cases from the task spec:
//
//  1. 限医院级别冲突 (hospital_level disagreement across 2 sources)
//  2. 限适应症冲突 (indication_limit disagreement across 3 sources)
//  3. 限专科冲突 (specialty_limit disagreement across 2 sources)
//
// Plus three small public-surface checks:
//   - drugCode filter narrows the report to that drug only
//   - identical inputs produce no FieldConflict records
//   - JSON serialisation round-trips ValuesBySource / VersionsBySource
package align

import (
	"encoding/json"
	"testing"

	"multi-source-dispenser-explain/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConflictDetail_HospitalLevel: 三源 hospital_level 字段口径不一致
// （"三级" vs "二级及以上" vs 不限）。  When filtered by drugCode, the
// resulting FieldConflict must:
//   - have Field = FieldHospitalLevel
//   - carry a value map containing exactly the participating sources
//   - carry the matching version map
//   - be marked critical (any disagreeing limit cascade is critical)
func TestConflictDetail_HospitalLevel(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_001>", model.ClassJia, "hospital_level", model.LevelSanJi),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_001>", model.ClassJia, "hospital_level", model.LevelErJi及以上),
		mkRule(model.SourceHospitalFormulary, "<EXAMPLE_DRUG_001>", model.ClassJia), // 不限 (no field)
	}
	report := ConflictDetail(rules, "<EXAMPLE_DRUG_001>")
	require.NotEmpty(t, report, "expected at least one FieldConflict")

	var got *FieldConflict
	for i := range report {
		if report[i].Field == FieldHospitalLevel {
			got = &report[i]
			break
		}
	}
	require.NotNil(t, got, "hospital_level FieldConflict not found in report")

	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_001>"), got.DrugCode)
	assert.True(t, got.IsCritical, "hospital_level disagreement is critical")

	// ValuesBySource must contain all three sources with the right
	// stringified values.
	assert.Equal(t, "三级", got.ValuesBySource[model.SourceNational])
	assert.Equal(t, "二级及以上", got.ValuesBySource[model.SourceProvincial])
	assert.Equal(t, "", got.ValuesBySource[model.SourceHospitalFormulary],
		"未限医院级别 should render as empty string")

	// VersionsBySource must contain the same set of sources.
	assert.NotEmpty(t, got.VersionsBySource[model.SourceNational])
	assert.NotEmpty(t, got.VersionsBySource[model.SourceProvincial])
	// VersionsBySource for the silent side is empty (no rule level
	// stored, but the version field of the rule itself is present).
	assert.Equal(t, got.VersionsBySource[model.SourceHospitalFormulary],
		model.RuleVersion("v2024.1"),
		"silent-side version should match the underlying rule version (v2024.1)")

	assert.Equal(t, 3, got.SourceCount, "three sources contributed")
}

// TestConflictDetail_IndicationLimit: 三源 IndicationLimit 字段口径
// 不一致 — national 与 hospital_formulary 列表完全相同，provincial
// 多了一条 → set 比较产生一对 conflict；ConflictDetail 聚合后输出
// 单一 FieldConflict，含三源 values（顺带把"未参与"的相同值源也
// 纳入）。
func TestConflictDetail_IndicationLimit(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_002>", model.ClassJia,
			"indication", []string{"<EXAMPLE_IND_001>", "<EXAMPLE_IND_002>"}),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_002>", model.ClassJia,
			"indication", []string{"<EXAMPLE_IND_001>", "<EXAMPLE_IND_002>", "<EXAMPLE_IND_003>"}),
		mkRule(model.SourceHospitalFormulary, "<EXAMPLE_DRUG_002>", model.ClassJia,
			"indication", []string{"<EXAMPLE_IND_001>", "<EXAMPLE_IND_002>"}),
	}
	report := ConflictDetail(rules, "<EXAMPLE_DRUG_002>")
	require.NotEmpty(t, report)

	var got *FieldConflict
	for i := range report {
		if report[i].Field == FieldIndicationLimit {
			got = &report[i]
			break
		}
	}
	require.NotNil(t, got, "indication_limit FieldConflict not found")

	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_002>"), got.DrugCode)
	assert.True(t, got.IsCritical, "indication_limit disagreement is critical")

	// ValuesBySource must join the lists with " | " (consistent with
	// Conflicts() in task 7).
	assert.Equal(t,
		"<EXAMPLE_IND_001> | <EXAMPLE_IND_002>",
		got.ValuesBySource[model.SourceNational])
	assert.Equal(t,
		"<EXAMPLE_IND_001> | <EXAMPLE_IND_002> | <EXAMPLE_IND_003>",
		got.ValuesBySource[model.SourceProvincial])
	assert.Equal(t,
		"<EXAMPLE_IND_001> | <EXAMPLE_IND_002>",
		got.ValuesBySource[model.SourceHospitalFormulary],
		"silent-side should still expose the unanimous value")

	assert.Equal(t, 3, got.SourceCount)
}

// TestConflictDetail_SpecialtyLimit: 二源 SpecialtyLimit 字段口径不
// 一致 — provincial 暴露一专科，hospital_formulary 暴露另一专科。
func TestConflictDetail_SpecialtyLimit(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_003>", model.ClassYi,
			"specialty", []string{"<TAG_CARDIO>"}),
		mkRule(model.SourceHospitalFormulary, "<EXAMPLE_DRUG_003>", model.ClassYi,
			"specialty", []string{"<TAG_NEPHRO>"}),
	}
	report := ConflictDetail(rules, "<EXAMPLE_DRUG_003>")
	require.NotEmpty(t, report)

	var got *FieldConflict
	for i := range report {
		if report[i].Field == FieldSpecialtyLimit {
			got = &report[i]
			break
		}
	}
	require.NotNil(t, got, "specialty_limit FieldConflict not found")

	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_003>"), got.DrugCode)
	assert.True(t, got.IsCritical)

	assert.Equal(t, "<TAG_CARDIO>", got.ValuesBySource[model.SourceProvincial])
	assert.Equal(t, "<TAG_NEPHRO>", got.ValuesBySource[model.SourceHospitalFormulary])
	assert.Equal(t, 2, got.SourceCount)
}

// TestConflictDetail_DrugCodeFilter: drugCode 过滤生效 — 第二个药品
// 即使也存在冲突也不应出现在 report 中。
func TestConflictDetail_DrugCodeFilter(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_004>", model.ClassJia,
			"hospital_level", model.LevelSanJi),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_004>", model.ClassJia,
			"hospital_level", model.LevelErJi及以上),
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_005>", model.ClassYi,
			"specialty", []string{"<TAG_A>"}),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_005>", model.ClassYi,
			"specialty", []string{"<TAG_B>"}),
	}
	report := ConflictDetail(rules, "<EXAMPLE_DRUG_004>")
	require.NotEmpty(t, report)
	for _, fc := range report {
		assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_004>"), fc.DrugCode,
			"drugCode filter should restrict report to the named drug")
	}
}

// TestConflictDetail_IdenticalInputsNoConflict: 四源完全一致的字段值
// → 没有 FieldConflict 记录（所有 ValuesBySource 都"会"出现但都不
// 触发 Conflicts() 配对 → byField 为空 → aggregate 不发射）。
func TestConflictDetail_IdenticalInputsNoConflict(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_006>", model.ClassJia,
			"hospital_level", model.LevelSanJi),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_006>", model.ClassJia,
			"hospital_level", model.LevelSanJi),
		mkRule(model.SourceHospitalFormulary, "<EXAMPLE_DRUG_006>", model.ClassJia,
			"hospital_level", model.LevelSanJi),
		mkRule(model.SourceAntibiotic, "<EXAMPLE_DRUG_006>", model.ClassJia,
			"hospital_level", model.LevelSanJi),
	}
	report := ConflictDetail(rules, "<EXAMPLE_DRUG_006>")
	assert.Empty(t, report, "unanimous inputs should not produce FieldConflict entries")
}

// TestConflictDetail_JSONRoundTrip: FieldConflict 序列化为 JSON 后，
// 重新反序列化应当还原关键字段（DrugCode / Field / IsCritical /
// ValuesBySource / VersionsBySource / SourceCount）。
func TestConflictDetail_JSONRoundTrip(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_007>", model.ClassYi,
			"indication", []string{"<EXAMPLE_IND_X>"}),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_007>", model.ClassYi,
			"indication", []string{"<EXAMPLE_IND_Y>"}),
	}
	report := ConflictDetail(rules, "<EXAMPLE_DRUG_007>")
	require.NotEmpty(t, report)

	raw, err := json.Marshal(report)
	require.NoError(t, err, "FieldConflict must be JSON-marshallable")
	assert.Contains(t, string(raw), `"is_critical":true`)
	assert.Contains(t, string(raw), `"source_count":2`)
	assert.Contains(t, string(raw), `"values_by_source"`)
	assert.Contains(t, string(raw), `"versions_by_source"`)

	var decoded []FieldConflict
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Len(t, decoded, len(report))
	for i, fc := range decoded {
		assert.Equal(t, report[i].DrugCode, fc.DrugCode)
		assert.Equal(t, report[i].Field, fc.Field)
		assert.Equal(t, report[i].IsCritical, fc.IsCritical)
		assert.Equal(t, report[i].SourceCount, fc.SourceCount)
		assert.Equal(t, report[i].ValuesBySource, fc.ValuesBySource)
		assert.Equal(t, report[i].VersionsBySource, fc.VersionsBySource)
	}
}

// TestConflictDetail_AllDrugsWhenFilterEmpty: 当 drugCode 为空时，
// 函数应扫描所有药品并按字典序输出（验证"全报告"模式的稳定排序）。
func TestConflictDetail_AllDrugsWhenFilterEmpty(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_BBB>", model.ClassJia,
			"hospital_level", model.LevelSanJi),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_BBB>", model.ClassJia,
			"hospital_level", model.LevelErJi及以上),
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_AAA>", model.ClassYi,
			"specialty", []string{"<TAG_X>"}),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_AAA>", model.ClassYi,
			"specialty", []string{"<TAG_Y>"}),
	}
	report := ConflictDetail(rules, "")
	require.NotEmpty(t, report)
	// Verify stable ordering: AAA before BBB (dictionary order).
	seenDrugs := []model.DrugCode{}
	for _, fc := range report {
		if len(seenDrugs) == 0 || seenDrugs[len(seenDrugs)-1] != fc.DrugCode {
			seenDrugs = append(seenDrugs, fc.DrugCode)
		}
	}
	require.Len(t, seenDrugs, 2)
	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_AAA>"), seenDrugs[0])
	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_BBB>"), seenDrugs[1])
}
