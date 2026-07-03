// conflicts_test.go: M2 cross-source field-level conflict detection (task 7).
//
// Covers the three required edge cases from the task spec plus three
// extras to bring the cumulative edge-case count to ≥10 (combined with
// fallback_test.go):
//
//  1. hospital_level disagreement between national and provincial
//  2. indication_limit disagreement between national and provincial
//  3. specialty_limit disagreement between national and hospital
//  4. three-way field conflict (3 sources disagree on reimburse_class)
//  5. nil vs non-nil hospital_level → informational (IsCritical=false)
//  6. identical inputs (no conflict)
//  7. NewConflictReport ordering and summary fields
//  8. stub entries (empty DrugCode) are ignored
package align

import (
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// helper: build a NormalizedRule for a specific source.  Optional
// fields are passed as variadic key-value pairs to keep the test
// tables compact.
func mkRule(src model.RuleSource, drug model.DrugCode, class model.ReimburseClass, fields ...interface{}) NormalizedRule {
	r := NormalizedRule{
		Source:         src,
		DrugCode:       drug,
		DrugName:       model.DrugName("示例药品 " + string(drug)),
		ReimburseClass: class,
		Version:        model.RuleVersion("v2024.1"),
	}
	for i := 0; i+1 < len(fields); i += 2 {
		k, v := fields[i], fields[i+1]
		switch k {
		case "hospital_level":
			lv := v.(model.HospitalLevelLimit)
			r.HospitalLevel = &lv
		case "indication":
			r.IndicationLimit = v.([]string)
		case "specialty":
			r.SpecialtyLimit = v.([]string)
		case "antibiotic":
			lv := v.(model.AntibioticClass)
			r.AntibioticClass = &lv
		case "self_pay":
			sp := v.(float64)
			r.SelfPayRatio = &sp
		}
	}
	return r
}

// TestConflicts_HospitalLevelBetweenNationalAndProvincial: 同一药品
// 在 national vs provincial 字段口径不一致（"三级" vs "二级及以上"）。
func TestConflicts_HospitalLevelBetweenNationalAndProvincial(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_001>", model.ClassJia, "hospital_level", model.LevelSanJi),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_001>", model.ClassJia, "hospital_level", model.LevelErJi及以上),
	}
	conflicts := Conflicts(rules)
	require.NotEmpty(t, conflicts, "expected at least one conflict")
	found := false
	for _, c := range conflicts {
		if c.DrugCode == "<EXAMPLE_DRUG_001>" && c.Field == FieldHospitalLevel {
			found = true
			assert.True(t, c.IsCritical, "hospital_level disagreement is critical")
			assert.Equal(t, model.SourceNational, c.SourceA)
			assert.Equal(t, model.SourceProvincial, c.SourceB)
			assert.Equal(t, "三级", c.ValueA)
			assert.Equal(t, "二级及以上", c.ValueB)
		}
	}
	assert.True(t, found, "hospital_level conflict not detected")
}

// TestConflicts_IndicationLimitBetweenNationalAndProvincial: 适应症
// 列表顺序不同但内容相同 → no conflict（set equality）。  Then we
// build a real conflict with two non-overlapping indication lists.
func TestConflicts_IndicationLimitBetweenNationalAndProvincial(t *testing.T) {
	// Same sets in different orders → no conflict.
	rules1 := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_002>", model.ClassJia, "indication", []string{"<EXAMPLE_IND_001>", "<EXAMPLE_IND_002>"}),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_002>", model.ClassJia, "indication", []string{"<EXAMPLE_IND_002>", "<EXAMPLE_IND_001>"}),
	}
	assert.Empty(t, Conflicts(rules1), "set-equality check should ignore ordering")

	// Now the actual conflict: national limits to one indication,
	// provincial limits to a disjoint list.
	rules2 := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_002>", model.ClassJia, "indication", []string{"<EXAMPLE_IND_001>"}),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_002>", model.ClassJia, "indication", []string{"<EXAMPLE_IND_003>"}),
	}
	conflicts := Conflicts(rules2)
	found := false
	for _, c := range conflicts {
		if c.Field == FieldIndicationLimit && c.DrugCode == "<EXAMPLE_DRUG_002>" {
			found = true
			assert.True(t, c.IsCritical, "indication disagreement is critical")
			assert.Equal(t, "<EXAMPLE_IND_001>", c.ValueA)
			assert.Equal(t, "<EXAMPLE_IND_003>", c.ValueB)
		}
	}
	assert.True(t, found, "indication conflict not detected")
}

// TestConflicts_SpecialtyLimitBetweenNationalAndHospital: 限专科
// 列表在 national 与 hospital_formulary 间不一致。
func TestConflicts_SpecialtyLimitBetweenNationalAndHospital(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_003>", model.ClassYi, "specialty", []string{"<EXAMPLE_SPEC_001>"}),
		mkRule(model.SourceHospitalFormulary, "<EXAMPLE_DRUG_003>", model.ClassYi, "specialty", []string{"<EXAMPLE_SPEC_002>", "<EXAMPLE_SPEC_003>"}),
	}
	conflicts := Conflicts(rules)
	found := false
	for _, c := range conflicts {
		if c.Field == FieldSpecialtyLimit && c.DrugCode == "<EXAMPLE_DRUG_003>" {
			found = true
			assert.True(t, c.IsCritical)
			assert.Equal(t, "<EXAMPLE_SPEC_001>", c.ValueA)
			assert.Equal(t, "<EXAMPLE_SPEC_002> | <EXAMPLE_SPEC_003>", c.ValueB)
		}
	}
	assert.True(t, found, "specialty conflict not detected")
}

// TestConflicts_ThreeWayReimburseClassConflict: 三源对同一药品的
// 报销类别给出三种不同取值。
func TestConflicts_ThreeWayReimburseClassConflict(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_004>", model.ClassJia),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_004>", model.ClassYi),
		mkRule(model.SourceHospitalFormulary, "<EXAMPLE_DRUG_004>", model.ClassZiFei),
	}
	conflicts := Conflicts(rules)
	// We expect three reimburse_class conflicts (1 per pair): N-P,
	// N-H, P-H.
	count := 0
	for _, c := range conflicts {
		if c.Field == FieldReimburseClass && c.DrugCode == "<EXAMPLE_DRUG_004>" {
			count++
			assert.True(t, c.IsCritical)
		}
	}
	assert.Equal(t, 3, count, "expected 3 pairwise reimburse_class conflicts")
}

// TestConflicts_NilVsNonNilHospitalLevel: nil 表示"未限"，与显式值
// 不一致时只产生 informational（IsCritical=false）冲突。
func TestConflicts_NilVsNonNilHospitalLevel(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_005>", model.ClassJia), // no hospital_level
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_005>", model.ClassJia, "hospital_level", model.LevelSanJi),
	}
	conflicts := Conflicts(rules)
	require.NotEmpty(t, conflicts, "expected an informational conflict")
	for _, c := range conflicts {
		if c.Field == FieldHospitalLevel {
			assert.False(t, c.IsCritical, "nil-vs-set hospital_level is informational, not critical")
			// The "silent" side is the one without the level set.
			// We don't assert which is A or B because the iteration
			// order is fixed (i % len(group), j > i) so A is
			// SourceNational and B is SourceProvincial.
			assert.Equal(t, "未限", c.ValueA)
			assert.Equal(t, "三级", c.ValueB)
			return
		}
	}
	t.Fatal("hospital_level conflict missing")
}

// TestConflicts_NoConflictOnIdenticalInputs: 完全一致的两条规则
// 不应产生任何冲突。
func TestConflicts_NoConflictOnIdenticalInputs(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_006>", model.ClassYi,
			"hospital_level", model.LevelErJi及以上,
			"indication", []string{"<EXAMPLE_IND_001>"},
			"specialty", []string{"<EXAMPLE_SPEC_001>"}),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_006>", model.ClassYi,
			"hospital_level", model.LevelErJi及以上,
			"indication", []string{"<EXAMPLE_IND_001>"},
			"specialty", []string{"<EXAMPLE_SPEC_001>"}),
	}
	conflicts := Conflicts(rules)
	assert.Empty(t, conflicts, "identical rules should not produce conflicts; got %v", conflicts)
}

// TestNewConflictReport_SortingAndSummary: 验证 NewConflictReport
// 的排序与 summary 字段。
func TestNewConflictReport_SortingAndSummary(t *testing.T) {
	conflicts := []Conflict{
		{DrugCode: "<EXAMPLE_DRUG_B>", Field: FieldIndicationLimit, SourceA: model.SourceNational, SourceB: model.SourceProvincial, IsCritical: true},
		{DrugCode: "<EXAMPLE_DRUG_A>", Field: FieldHospitalLevel, SourceA: model.SourceNational, SourceB: model.SourceProvincial, IsCritical: false},
		{DrugCode: "<EXAMPLE_DRUG_A>", Field: FieldIndicationLimit, SourceA: model.SourceNational, SourceB: model.SourceHospitalFormulary, IsCritical: true},
	}
	rep := NewConflictReport(conflicts)
	assert.Equal(t, 2, rep.DrugCount, "drugs = A and B")
	assert.Equal(t, 2, rep.CriticalCount, "two IsCritical=true")
	require.Len(t, rep.Conflicts, 3)
	// Sorted by (DrugCode, Field, SourceA, SourceB)
	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_A>"), rep.Conflicts[0].DrugCode)
	assert.Equal(t, FieldHospitalLevel, rep.Conflicts[0].Field)
	assert.Equal(t, FieldIndicationLimit, rep.Conflicts[1].Field)
	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_B>"), rep.Conflicts[2].DrugCode)
}

// TestConflicts_StubEntriesAreIgnored: 缺源 loader 会在
// NormalizedRule 中留下 DrugCode="" 的 stub。  这类规则不参与
// 冲突检测（避免 "stub vs real" 误报）。
func TestConflicts_StubEntriesAreIgnored(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_007>", model.ClassJia, "hospital_level", model.LevelSanJi),
		{Source: model.SourceProvincial, DrugCode: "", DrugName: "stub", ReimburseClass: model.ClassYi, Version: model.RuleVersion("v2024.1")},
		mkRule(model.SourceHospitalFormulary, "<EXAMPLE_DRUG_007>", model.ClassJia),
	}
	conflicts := Conflicts(rules)
	// Only the national entry is "real"; hospital is also "real" and
	// agrees on class+nil hospital.  The stub is excluded, so we
	// should see no conflict.
	for _, c := range conflicts {
		if c.Field == FieldReimburseClass {
			t.Errorf("unexpected reimburse_class conflict with stub: %+v", c)
		}
	}
}

// TestConflicts_ReasonContainsSourceNames: 任意冲突的 ValueA /
// SourceA / SourceB 都应非空（便于 UI 渲染）。
func TestConflicts_ReasonContainsSourceNames(t *testing.T) {
	rules := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_008>", model.ClassJia, "indication", []string{"A"}),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_008>", model.ClassJia, "indication", []string{"B"}),
	}
	conflicts := Conflicts(rules)
	require.NotEmpty(t, conflicts)
	for _, c := range conflicts {
		if c.Field == FieldIndicationLimit {
			assert.NotEmpty(t, string(c.SourceA))
			assert.NotEmpty(t, string(c.SourceB))
			assert.NotEqual(t, c.SourceA, c.SourceB)
			assert.True(t, strings.Contains(c.ValueA, "A"))
			assert.True(t, strings.Contains(c.ValueB, "B"))
		}
	}
}
