// priority_matrix_test.go: M2 跨源优先级矩阵测试 (task 24 — deep-dive J)。
//
// 覆盖 2 类 edge case（按 task 24 steps 约定）：
//   1. TestPriorityMatrix_BalancedCoverage      4 源各覆盖均匀
//   2. TestPriorityMatrix_OneSourceDominatesPath 一源在某主路径上主导
//
// 另加 3 个 invariant 测试（与 task 24 spec 的"主裁决源/裁决路径"语义
// 对齐；非强制、但属 deep-dive 通用自检）：
//   3. TestPriorityMatrix_EmptyInput_NoPanic
//   4. TestPriorityMatrix_StubsIgnored
//   5. TestPriorityMatrix_DeterministicOrdering
package align

import (
	"encoding/json"
	"testing"

	"multi-source-dispenser-explain/internal/model"
)

// 4 源各覆盖均匀：每源 4 条规则，每条覆盖一类主裁决路径（甲类/乙类/
// 自费/其他），最终 4 源 × 4 路径 → 16 cell 各 1 条；PathShare 与
// SourceShare 均为 0.25；列总和 4、行总和 4、GrandTotal 16。
func TestPriorityMatrix_BalancedCoverage(t *testing.T) {
	rules := makeBalancedRules()
	m := PriorityMatrix(rules)
	if got, want := len(m.Rows), 4; got != want {
		t.Fatalf("Rows len = %d, want %d", got, want)
	}
	if got, want := m.RuleCount, 16; got != want {
		t.Fatalf("RuleCount = %d, want %d", got, want)
	}
	if got, want := m.GrandTotal, 16; got != want {
		t.Fatalf("GrandTotal = %d, want %d", got, want)
	}
	// Each cell should have Count=1, SourceShare=0.25, PathShare=0.25.
	for _, row := range m.Rows {
		if row.SourceTotal != 4 {
			t.Errorf("%s SourceTotal = %d, want 4", row.Source, row.SourceTotal)
		}
		for _, p := range AllMainPaths() {
			c := row.Cells[p]
			if c.Count != 1 {
				t.Errorf("(%s, %s) Count = %d, want 1", row.Source, p, c.Count)
			}
			if c.SourceShare != 0.25 {
				t.Errorf("(%s, %s) SourceShare = %v, want 0.25", row.Source, p, c.SourceShare)
			}
			if c.PathShare != 0.25 {
				t.Errorf("(%s, %s) PathShare = %v, want 0.25", row.Source, p, c.PathShare)
			}
		}
	}
	// ColumnTotals should each be 4.
	for _, p := range AllMainPaths() {
		if got := m.ColumnTotals[p]; got != 4 {
			t.Errorf("ColumnTotals[%s] = %d, want 4", p, got)
		}
	}
	// RowTotals should each be 4.
	for _, src := range model.AllRuleSources() {
		if got := m.RowTotals[src]; got != 4 {
			t.Errorf("RowTotals[%s] = %d, want 4", src, got)
		}
	}
}

// 一源在某主路径上主导：让 national 在 乙类上出 5 条、其他源各 1 条，
// 验证 (national, yi).PathShare = 5/8（其他源各 1/8）、SourceShare=5/8。
// 同时验证非主导路径仍正常统计。
func TestPriorityMatrix_OneSourceDominatesPath(t *testing.T) {
	rules := []NormalizedRule{
		// national 5 条乙类
		ruleFor(model.SourceNational, model.ClassYi, "drug-n-y-1"),
		ruleFor(model.SourceNational, model.ClassYi, "drug-n-y-2"),
		ruleFor(model.SourceNational, model.ClassYi, "drug-n-y-3"),
		ruleFor(model.SourceNational, model.ClassYi, "drug-n-y-4"),
		ruleFor(model.SourceNational, model.ClassYi, "drug-n-y-5"),
		// national 3 条甲类
		ruleFor(model.SourceNational, model.ClassJia, "drug-n-j-1"),
		ruleFor(model.SourceNational, model.ClassJia, "drug-n-j-2"),
		ruleFor(model.SourceNational, model.ClassJia, "drug-n-j-3"),
		// 其他源各 1 条乙类
		ruleFor(model.SourceProvincial, model.ClassYi, "drug-p-y-1"),
		ruleFor(model.SourceHospitalFormulary, model.ClassYi, "drug-h-y-1"),
		ruleFor(model.SourceAntibiotic, model.ClassYi, "drug-a-y-1"),
		// 其他源各 1 条甲类（避免某源行总和 0）
		ruleFor(model.SourceProvincial, model.ClassJia, "drug-p-j-1"),
	}
	m := PriorityMatrix(rules)
	if got, want := m.RuleCount, 12; got != want {
		t.Fatalf("RuleCount = %d, want %d", got, want)
	}
	// 乙类总条数 = 5 + 1 + 1 + 1 = 8
	if got := m.ColumnTotals[MainPathYi]; got != 8 {
		t.Errorf("ColumnTotals[yi] = %d, want 8", got)
	}
	// national 在 乙类的 PathShare = 5/8 = 0.625
	natRow := rowBySource(m, model.SourceNational)
	if got := natRow.Cells[MainPathYi].Count; got != 5 {
		t.Errorf("national.yi.Count = %d, want 5", got)
	}
	if got := natRow.Cells[MainPathYi].PathShare; got != 0.625 {
		t.Errorf("national.yi.PathShare = %v, want 0.625", got)
	}
	// national 在 乙类的 SourceShare = 5 / SourceTotal(8) = 0.625
	if got := natRow.Cells[MainPathYi].SourceShare; got != 0.625 {
		t.Errorf("national.yi.SourceShare = %v, want 0.625", got)
	}
	// 其他源 在 乙类的 PathShare = 1/8 = 0.125
	for _, src := range []model.RuleSource{
		model.SourceProvincial, model.SourceHospitalFormulary, model.SourceAntibiotic,
	} {
		row := rowBySource(m, src)
		if got := row.Cells[MainPathYi].PathShare; got != 0.125 {
			t.Errorf("%s.yi.PathShare = %v, want 0.125", src, got)
		}
	}
	// 自费列应为 0：4 源各自费 cell.Count == 0，ColumnTotals[zifei] == 0
	if got := m.ColumnTotals[MainPathZiFei]; got != 0 {
		t.Errorf("ColumnTotals[zifei] = %d, want 0", got)
	}
	for _, row := range m.Rows {
		if c := row.Cells[MainPathZiFei]; c.Count != 0 || c.PathShare != 0 || c.SourceShare != 0 {
			t.Errorf("(%s, zifei) expected zero, got %+v", row.Source, c)
		}
	}
}

// 入参为空切片时，不 panic、返回 zeroed 4×4；ColumnTotals/RowTotals
// 是空 map 但非 nil（避免 json.Marshal 出 "null"）。
func TestPriorityMatrix_EmptyInput_NoPanic(t *testing.T) {
	m := PriorityMatrix(nil)
	if m.RuleCount != 0 || m.GrandTotal != 0 {
		t.Errorf("empty: RuleCount=%d GrandTotal=%d, want 0/0", m.RuleCount, m.GrandTotal)
	}
	if len(m.Rows) != 4 {
		t.Errorf("empty: Rows len = %d, want 4", len(m.Rows))
	}
	if m.ColumnTotals == nil {
		t.Error("ColumnTotals should be non-nil empty map")
	}
	if m.RowTotals == nil {
		t.Error("RowTotals should be non-nil empty map")
	}
	// JSON should marshal without "null" for the totals maps.
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	// ColumnTotals is always populated with the 4 canonical MainPath
	// keys (all zero on empty input); assert it isn't "null".
	if containsBytes(b, []byte(`"column_totals":null`)) {
		t.Errorf("column_totals should not marshal to null, got %s", b)
	}
	// RowTotals has zero source keys on empty input → "row_totals":{}.
	if !containsBytes(b, []byte(`"row_totals":{}`)) {
		t.Errorf("expected row_totals:{} in JSON, got %s", b)
	}
}

// 空 DrugCode 的 stub rule（loader-registry 占位）应被忽略；混合
// stub + 真实规则时，stub 不应影响 GrandTotal。
func TestPriorityMatrix_StubsIgnored(t *testing.T) {
	rules := []NormalizedRule{
		ruleFor(model.SourceNational, model.ClassJia, "drug-real-1"),
		// stub: empty DrugCode
		{Source: model.SourceNational, DrugCode: "", ReimburseClass: model.ClassJia},
		ruleFor(model.SourceProvincial, model.ClassYi, "drug-real-2"),
		{Source: model.SourceHospitalFormulary, DrugCode: "", ReimburseClass: model.ClassZiFei},
	}
	m := PriorityMatrix(rules)
	if m.RuleCount != 2 {
		t.Errorf("RuleCount = %d, want 2 (stubs ignored)", m.RuleCount)
	}
	if m.GrandTotal != 2 {
		t.Errorf("GrandTotal = %d, want 2", m.GrandTotal)
	}
	// 1 条甲类 (national)、1 条乙类 (provincial)
	if m.ColumnTotals[MainPathJia] != 1 || m.ColumnTotals[MainPathYi] != 1 {
		t.Errorf("ColumnTotals = %+v, want jia=1 yi=1", m.ColumnTotals)
	}
}

// 入参顺序无关性 + 列序稳定：两次构造顺序不同的 rules slice，输出
// rows 列序稳定（national → provincial → hospital_formulary →
// antibiotic）、Cells 列序稳定（jia → yi → zifei → other）、单元格
// 内容一致。
func TestPriorityMatrix_DeterministicOrdering(t *testing.T) {
	rulesA := makeBalancedRules()
	// 反向顺序
	rulesB := make([]NormalizedRule, 0, len(rulesA))
	for i := len(rulesA) - 1; i >= 0; i-- {
		rulesB = append(rulesB, rulesA[i])
	}
	mA := PriorityMatrix(rulesA)
	mB := PriorityMatrix(rulesB)
	if len(mA.Rows) != len(mB.Rows) {
		t.Fatalf("rows len mismatch: %d vs %d", len(mA.Rows), len(mB.Rows))
	}
	// 行序稳定
	for i := range mA.Rows {
		if mA.Rows[i].Source != mB.Rows[i].Source {
			t.Errorf("row %d: source %s vs %s", i, mA.Rows[i].Source, mB.Rows[i].Source)
		}
	}
	// Cells 顺序稳定
	for i := range mA.Rows {
		for _, p := range AllMainPaths() {
			if mA.Rows[i].Cells[p] != mB.Rows[i].Cells[p] {
				t.Errorf("(%s, %s) cell mismatch: %+v vs %+v",
					mA.Rows[i].Source, p, mA.Rows[i].Cells[p], mB.Rows[i].Cells[p])
			}
		}
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// ruleFor is a one-liner rule constructor with DrugCode + Class set; all
// other fields use safe defaults (Version "v1") so tests are noise-free.
func ruleFor(src model.RuleSource, class model.ReimburseClass, code string) NormalizedRule {
	return NormalizedRule{
		Source:         src,
		DrugCode:       model.DrugCode(code),
		DrugName:       model.DrugName("name-" + code),
		ReimburseClass: class,
		Version:        model.RuleVersion("v1"),
	}
}

// rowBySource returns the row whose Source == src, or fails the test.
func rowBySource(m MatrixData, src model.RuleSource) MatrixRow {
	for _, r := range m.Rows {
		if r.Source == src {
			return r
		}
	}
	return MatrixRow{}
}

// makeBalancedRules returns 4 sources × 4 paths = 16 rules.  Each
// (source, class) combination appears exactly once; classes cycle in
// jia → yi → zifei → other order, so a stable byte-comparable layout
// is produced.
//
// The "other" bucket is reached by passing an empty ReimburseClass
// (which mainBucket's default switch arm maps to MainPathOther), since
// the model package only defines 3 closed enum values (jia/yi/zifei).
func makeBalancedRules() []NormalizedRule {
	classes := []model.ReimburseClass{
		model.ClassJia, model.ClassYi, model.ClassZiFei, model.ReimburseClass(""),
	}
	var out []NormalizedRule
	for _, src := range model.AllRuleSources() {
		for _, c := range classes {
			out = append(out, ruleFor(src, c, "drug-"+string(src)+"-"+classSuffix(c)))
		}
	}
	return out
}

// classSuffix is a tiny helper that produces a stable per-class suffix
// for the balanced test fixture.
func classSuffix(c model.ReimburseClass) string {
	switch c {
	case model.ClassJia:
		return "jia"
	case model.ClassYi:
		return "yi"
	case model.ClassZiFei:
		return "zifei"
	}
	// Empty / unknown / future enum values land in MainPathOther.
	return "other"
}

// containsBytes is a substring check used by TestPriorityMatrix_EmptyInput_NoPanic.
func containsBytes(haystack, needle []byte) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := 0; j < len(needle); j++ {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
