// version_diff_test.go: M2 规则版本快照 diff (task 19).
//
// Covers the three required edge cases from the task spec:
//
//  1. 新增药品识别 — drug present in new but absent from old → Added
//  2. 删除药品识别 — drug present in old but absent from new → Removed
//  3. 限适应症字段变更识别 — same (DrugCode, Source) but indication
//     limit changed → one RuleChange with Field=ChangeIndicationLimit
//
// Plus two extra tests to anchor the public surface:
//
//  4. drugCodeFilter 过滤生效
//  5. DiffReport 计数字段与切片长度一致
package align

import (
	"testing"

	"multi-source-dispenser-explain/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSnapshotDiff_AddedDrug: a drug present only in newRules must
// appear in Added and not in Removed/Changed.  Identity is the
// (DrugCode, Source) pair, so we add the new drug under one source
// only — the other sources keep their old state.
func TestSnapshotDiff_AddedDrug(t *testing.T) {
	old := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_001>", model.ClassJia, "hospital_level", model.LevelErJi),
	}
	new := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_001>", model.ClassJia, "hospital_level", model.LevelErJi),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_002>", model.ClassYi, "hospital_level", model.LevelBuXian),
	}
	report := SnapshotDiff(old, new, "")
	require.Equal(t, 1, report.AddedCount, "exactly one Added entry expected")
	require.Equal(t, 0, report.RemovedCount, "no Removed expected")
	require.Equal(t, 0, report.ChangedCount, "no Changed expected")
	added := report.Added[0]
	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_002>"), added.DrugCode)
	assert.Equal(t, model.SourceProvincial, added.Source)
	assert.Equal(t, model.ClassYi, added.ReimburseClass)
}

// TestSnapshotDiff_RemovedDrug: a drug present only in oldRules must
// appear in Removed and not in Added/Changed.  The remaining drug
// stays untouched across both snapshots.
func TestSnapshotDiff_RemovedDrug(t *testing.T) {
	old := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_001>", model.ClassJia, "hospital_level", model.LevelErJi),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_003>", model.ClassJia),
	}
	new := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_001>", model.ClassJia, "hospital_level", model.LevelErJi),
	}
	report := SnapshotDiff(old, new, "")
	require.Equal(t, 0, report.AddedCount, "no Added expected")
	require.Equal(t, 1, report.RemovedCount, "exactly one Removed entry expected")
	require.Equal(t, 0, report.ChangedCount, "no Changed expected")
	removed := report.Removed[0]
	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_003>"), removed.DrugCode)
	assert.Equal(t, model.SourceProvincial, removed.Source)
}

// TestSnapshotDiff_IndicationLimitChanged: same (DrugCode, Source)
// entry in both snapshots, but IndicationLimit list changed (added
// one indication) → exactly one Changed entry with
// Field=ChangeIndicationLimit and IsCritical=true.
func TestSnapshotDiff_IndicationLimitChanged(t *testing.T) {
	old := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_004>", model.ClassYi,
			"indication", []string{"<EXAMPLE_INDICATION_001>"}),
	}
	new := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_004>", model.ClassYi,
			"indication", []string{"<EXAMPLE_INDICATION_001>", "<EXAMPLE_INDICATION_002>"}),
	}
	report := SnapshotDiff(old, new, "")
	require.Equal(t, 0, report.AddedCount)
	require.Equal(t, 0, report.RemovedCount)
	require.Equal(t, 1, report.ChangedCount, "exactly one Changed entry expected")
	ch := report.Changed[0]
	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_004>"), ch.DrugCode)
	assert.Equal(t, model.SourceNational, ch.Source)
	assert.Equal(t, ChangeIndicationLimit, ch.Field)
	assert.True(t, ch.IsCritical, "indication limit changes are critical")
	assert.Equal(t, "<EXAMPLE_INDICATION_001>", ch.OldValue)
	assert.Equal(t, "<EXAMPLE_INDICATION_001> | <EXAMPLE_INDICATION_002>", ch.NewValue)
}

// TestSnapshotDiff_DrugCodeFilter: when drugCodeFilter is set, the
// diff ignores every drug whose code does not match — even if those
// drugs were Added/Removed/Changed in the underlying snapshots.
func TestSnapshotDiff_DrugCodeFilter(t *testing.T) {
	old := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_001>", model.ClassJia),
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_999>", model.ClassYi,
			"indication", []string{"<EXAMPLE_INDICATION_001>"}),
	}
	new := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_001>", model.ClassJia),
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_999>", model.ClassYi,
			"indication", []string{"<EXAMPLE_INDICATION_001>", "<EXAMPLE_INDICATION_002>"}),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_777>", model.ClassJia),
	}
	report := SnapshotDiff(old, new, "<EXAMPLE_DRUG_999>")
	require.Equal(t, 0, report.AddedCount, "filter excludes the Added drug")
	require.Equal(t, 0, report.RemovedCount, "filter excludes nothing-removed")
	require.Equal(t, 1, report.ChangedCount, "filter narrows to the target drug's change")
	ch := report.Changed[0]
	assert.Equal(t, model.DrugCode("<EXAMPLE_DRUG_999>"), ch.DrugCode)
	assert.Equal(t, ChangeIndicationLimit, ch.Field)
}

// TestSnapshotDiff_CountFieldsConsistent: DiffReport count fields
// match the slice lengths.  This anchors the contract for the audit
// JSON summary.
func TestSnapshotDiff_CountFieldsConsistent(t *testing.T) {
	old := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_001>", model.ClassJia,
			"hospital_level", model.LevelErJi),
	}
	new := []NormalizedRule{
		mkRule(model.SourceNational, "<EXAMPLE_DRUG_001>", model.ClassJia,
			"hospital_level", model.LevelSanJi),
		mkRule(model.SourceProvincial, "<EXAMPLE_DRUG_002>", model.ClassYi),
	}
	report := SnapshotDiff(old, new, "")
	assert.Equal(t, len(report.Added), report.AddedCount)
	assert.Equal(t, len(report.Removed), report.RemovedCount)
	assert.Equal(t, len(report.Changed), report.ChangedCount)
	// 1 changed (hospital_level), 1 added (DRUG_002), 0 removed.
	assert.Equal(t, 1, report.AddedCount)
	assert.Equal(t, 0, report.RemovedCount)
	assert.Equal(t, 1, report.ChangedCount)
}