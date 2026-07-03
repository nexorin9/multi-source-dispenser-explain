// paths_test.go: M2 deep-dive I — 12 类裁决路径 + 独立裁决函数 + reason_zh
// 模板 + Path → RiskLevel 映射 测试套件 (task 23).
//
// Coverage matrix (≥12 用例 required by task 23 step 2):
//
//	1)  PathJia               — 甲类，无额外限制
//	2)  PathYi                — 乙类，无具体限制
//	3)  PathYiLimitErJi       — 乙类 + 限二级以上医院
//	4)  PathYiLimitIndication — 乙类 + 限适应症
//	5)  PathYiLimitSpecialty  — 乙类 + 限专科
//	6)  PathZiFeiLimitLevel   — 自费 + 限医院级别
//	7)  PathZiFeiLimitIndication — 自费 + 限适应症
//	8)  PathZiFeiLimitSpecialty  — 自费 + 限专科
//	9)  PathConflictCaiKou    — 冲突_口径冲突
//	10) PathConflictDuoYuan   — 冲突_多源冲突
//	11) PathConflictManual    — 冲突_待人工
//	12) PathFallback          — 缺源_降级裁决
//
// Plus extra property tests (not in the original 12 but lock down
// the public surface):
//   - DecideForPath 拒绝 unknown path → ConflictManual 兜底
//   - DecideForPath 接受 12 类合法 path → 每类 round-trip path 一致
//   - reasonZhForPath 输出 ≤ 40 字
//   - pathRiskTable 覆盖 12 类 + 全部 RiskLevel 合法
//   - AllPathRiskPairs 顺序与 model.IsValidDecisionPath 一致
//   - ruleVersionsOf / sourceFieldTraceOf / missingSourcesOf 不 panic
package align

import (
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/model"
)

// reasonMaxLen is the hard upper bound on reason_zh length enforced by
// task 23 step 2.  Re-exported from the path code's "≤40 字" contract.
const reasonMaxLen = 40

// buildCtxForPath builds a DecideContext that's minimally populated for
// the given path.  Each test calls this with a target path, customises
// the relevant fields, and asserts on the rendered Decision.
//
// The fixture is intentionally permissive: rules that are not relevant
// to the target path are left as zero-value NormalizedRule (which the
// helpers treat as "source missing").  This keeps the test surface
// compact while still exercising the per-path rendering logic.
func buildCtxForPath(t *testing.T, target model.DecisionPath) DecideContext {
	t.Helper()
	return DecideContext{
		Drug:           minimalDrug("<EXAMPLE_DRUG_PATH_001>"),
		Ctx:            model.Context{PatientLevel: model.PatientSanJi, Indication: []string{"<EXAMPLE_INDICATION_001>"}, Dept: "<EXAMPLE_SPECIALTY_001>"},
		Rules:          makeRules(NormalizedRule{}, NormalizedRule{}, NormalizedRule{}, NormalizedRule{}),
		StrictestSource: model.SourceNational,
	}
}

// ---------------------------------------------------------------------------
// 1) PathJia — 甲类，无额外限制
// ---------------------------------------------------------------------------

func TestDecideForPath_Jia(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathJia)
	d := DecideForPath(model.PathJia, ctx)
	if d.Path != model.PathJia {
		t.Errorf("Path = %q, want %q", d.Path, model.PathJia)
	}
	if d.RiskLevel != model.RiskNone {
		t.Errorf("RiskLevel = %q, want none", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "甲类") {
		t.Errorf("ReasonZh = %q, want contains 甲类", d.ReasonZh)
	}
	if got := len([]rune(d.ReasonZh)); got > reasonMaxLen {
		t.Errorf("ReasonZh length = %d, want ≤ %d", got, reasonMaxLen)
	}
}

// ---------------------------------------------------------------------------
// 2) PathYi — 乙类，无具体限制
// ---------------------------------------------------------------------------

func TestDecideForPath_Yi(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathYi)
	d := DecideForPath(model.PathYi, ctx)
	if d.Path != model.PathYi {
		t.Errorf("Path = %q, want %q", d.Path, model.PathYi)
	}
	if d.RiskLevel != model.RiskNone {
		t.Errorf("RiskLevel = %q, want none", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "乙类") {
		t.Errorf("ReasonZh = %q, want contains 乙类", d.ReasonZh)
	}
	if !strings.Contains(d.ReasonZh, string(model.SourceNational)) {
		t.Errorf("ReasonZh = %q, want contains 主裁决源=%s", d.ReasonZh, model.SourceNational)
	}
}

// ---------------------------------------------------------------------------
// 3) PathYiLimitErJi — 乙类 + 限二级以上医院
// ---------------------------------------------------------------------------

func TestDecideForPath_YiLimitErJi(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathYiLimitErJi)
	ctx.StrictestSource = model.SourceProvincial
	d := DecideForPath(model.PathYiLimitErJi, ctx)
	if d.Path != model.PathYiLimitErJi {
		t.Errorf("Path = %q, want %q", d.Path, model.PathYiLimitErJi)
	}
	if d.RiskLevel != model.RiskYellow {
		t.Errorf("RiskLevel = %q, want yellow", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "乙类_限二级以上") {
		t.Errorf("ReasonZh = %q, want contains 乙类_限二级以上", d.ReasonZh)
	}
	if got := len([]rune(d.ReasonZh)); got > reasonMaxLen {
		t.Errorf("ReasonZh length = %d, want ≤ %d", got, reasonMaxLen)
	}
}

// ---------------------------------------------------------------------------
// 4) PathYiLimitIndication — 乙类 + 限适应症
// ---------------------------------------------------------------------------

func TestDecideForPath_YiLimitIndication(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathYiLimitIndication)
	d := DecideForPath(model.PathYiLimitIndication, ctx)
	if d.Path != model.PathYiLimitIndication {
		t.Errorf("Path = %q, want %q", d.Path, model.PathYiLimitIndication)
	}
	if d.RiskLevel != model.RiskYellow {
		t.Errorf("RiskLevel = %q, want yellow", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "乙类_限适应症") {
		t.Errorf("ReasonZh = %q, want contains 乙类_限适应症", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 5) PathYiLimitSpecialty — 乙类 + 限专科
// ---------------------------------------------------------------------------

func TestDecideForPath_YiLimitSpecialty(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathYiLimitSpecialty)
	d := DecideForPath(model.PathYiLimitSpecialty, ctx)
	if d.Path != model.PathYiLimitSpecialty {
		t.Errorf("Path = %q, want %q", d.Path, model.PathYiLimitSpecialty)
	}
	if d.RiskLevel != model.RiskYellow {
		t.Errorf("RiskLevel = %q, want yellow", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "乙类_限专科") {
		t.Errorf("ReasonZh = %q, want contains 乙类_限专科", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 6) PathZiFeiLimitLevel — 自费 + 限医院级别
// ---------------------------------------------------------------------------

func TestDecideForPath_ZiFeiLimitLevel(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathZiFeiLimitLevel)
	d := DecideForPath(model.PathZiFeiLimitLevel, ctx)
	if d.Path != model.PathZiFeiLimitLevel {
		t.Errorf("Path = %q, want %q", d.Path, model.PathZiFeiLimitLevel)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want red", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "自费") {
		t.Errorf("ReasonZh = %q, want contains 自费", d.ReasonZh)
	}
	if !strings.Contains(d.ReasonZh, "医院级别") {
		t.Errorf("ReasonZh = %q, want contains 医院级别", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 7) PathZiFeiLimitIndication — 自费 + 限适应症
// ---------------------------------------------------------------------------

func TestDecideForPath_ZiFeiLimitIndication(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathZiFeiLimitIndication)
	d := DecideForPath(model.PathZiFeiLimitIndication, ctx)
	if d.Path != model.PathZiFeiLimitIndication {
		t.Errorf("Path = %q, want %q", d.Path, model.PathZiFeiLimitIndication)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want red", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "自费_限适应症") {
		t.Errorf("ReasonZh = %q, want contains 自费_限适应症", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 8) PathZiFeiLimitSpecialty — 自费 + 限专科
// ---------------------------------------------------------------------------

func TestDecideForPath_ZiFeiLimitSpecialty(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathZiFeiLimitSpecialty)
	d := DecideForPath(model.PathZiFeiLimitSpecialty, ctx)
	if d.Path != model.PathZiFeiLimitSpecialty {
		t.Errorf("Path = %q, want %q", d.Path, model.PathZiFeiLimitSpecialty)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want red", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "自费_限专科") {
		t.Errorf("ReasonZh = %q, want contains 自费_限专科", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 9) PathConflictCaiKou — 冲突_口径冲突
// ---------------------------------------------------------------------------

func TestDecideForPath_ConflictCaiKou(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathConflictCaiKou)
	ctx.Conflict = ConflictCaiKou
	ctx.ConflictDetail = "provincial 适应症口径 [高血压] 与 hospital 适应症口径 [高血压病] 不一致"
	d := DecideForPath(model.PathConflictCaiKou, ctx)
	if d.Path != model.PathConflictCaiKou {
		t.Errorf("Path = %q, want %q", d.Path, model.PathConflictCaiKou)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want red", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "冲突_口径冲突") {
		t.Errorf("ReasonZh = %q, want contains 冲突_口径冲突", d.ReasonZh)
	}
	if got := len([]rune(d.ReasonZh)); got > reasonMaxLen {
		t.Errorf("ReasonZh length = %d, want ≤ %d (rendered=%q)", got, reasonMaxLen, d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 10) PathConflictDuoYuan — 冲突_多源冲突
// ---------------------------------------------------------------------------

func TestDecideForPath_ConflictDuoYuan(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathConflictDuoYuan)
	ctx.Conflict = ConflictReimburseClass
	ctx.ConflictDetail = "院内目录 乙类 较国家目录 甲类 宽松"
	d := DecideForPath(model.PathConflictDuoYuan, ctx)
	if d.Path != model.PathConflictDuoYuan {
		t.Errorf("Path = %q, want %q", d.Path, model.PathConflictDuoYuan)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want red", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "冲突_多源冲突") {
		t.Errorf("ReasonZh = %q, want contains 冲突_多源冲突", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 11) PathConflictManual — 冲突_待人工
// ---------------------------------------------------------------------------

func TestDecideForPath_ConflictManual(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathConflictManual)
	d := DecideForPath(model.PathConflictManual, ctx)
	if d.Path != model.PathConflictManual {
		t.Errorf("Path = %q, want %q", d.Path, model.PathConflictManual)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want red", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "冲突_待人工") {
		t.Errorf("ReasonZh = %q, want contains 冲突_待人工", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 12) PathFallback — 缺源_降级裁决
// ---------------------------------------------------------------------------

func TestDecideForPath_Fallback(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathFallback)
	// Mark provincial + hospital_formulary as missing.
	ctx.Rules = makeRules(
		NormalizedRule{Source: model.SourceNational, DrugCode: "<EXAMPLE_DRUG_PATH_001>", ReimburseClass: model.ClassYi, Version: "v2024.1"},
		NormalizedRule{Source: model.SourceProvincial, DrugCode: "", Version: ""},
		NormalizedRule{Source: model.SourceHospitalFormulary, DrugCode: "", Version: ""},
		NormalizedRule{Source: model.SourceAntibiotic, DrugCode: "<EXAMPLE_DRUG_PATH_001>", ReimburseClass: model.ClassYi, Version: "v2024.1"},
	)
	d := DecideForPath(model.PathFallback, ctx)
	if d.Path != model.PathFallback {
		t.Errorf("Path = %q, want %q", d.Path, model.PathFallback)
	}
	if d.RiskLevel != model.RiskYellow {
		t.Errorf("RiskLevel = %q, want yellow", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "缺源") {
		t.Errorf("ReasonZh = %q, want contains 缺源", d.ReasonZh)
	}
	// reason_zh uses 3-letter abbreviations (nat/pro/hos/ant) for the
	// 40-char budget; full source names are preserved in MissingSources.
	if !strings.Contains(d.ReasonZh, "pro") || !strings.Contains(d.ReasonZh, "hos") {
		t.Errorf("ReasonZh = %q, want contains pro + hos abbreviations", d.ReasonZh)
	}
	if len(d.MissingSources) != 2 {
		t.Errorf("MissingSources len = %d, want 2", len(d.MissingSources))
	}
	if d.MissingSources[0] != model.SourceProvincial || d.MissingSources[1] != model.SourceHospitalFormulary {
		t.Errorf("MissingSources = %v, want [provincial, hospital_formulary]", d.MissingSources)
	}
}

// ---------------------------------------------------------------------------
// Property: DecideForPath 拒绝 unknown path
// ---------------------------------------------------------------------------

func TestDecideForPath_UnknownPathFallsToManual(t *testing.T) {
	ctx := buildCtxForPath(t, model.PathJia)
	d := DecideForPath(model.DecisionPath("garbage_path"), ctx)
	if d.Path != model.PathConflictManual {
		t.Errorf("Path = %q, want %q", d.Path, model.PathConflictManual)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want red", d.RiskLevel)
	}
	if !strings.Contains(d.ReasonZh, "未知裁决路径") {
		t.Errorf("ReasonZh = %q, want contains 未知裁决路径", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// Property: reasonZhForPath 输出 ≤ 40 字 (硬约束)
// ---------------------------------------------------------------------------

func TestReasonZhForPath_AllUnder40Chars(t *testing.T) {
	all := []model.DecisionPath{
		model.PathJia, model.PathYi,
		model.PathYiLimitErJi, model.PathYiLimitIndication, model.PathYiLimitSpecialty,
		model.PathZiFeiLimitLevel, model.PathZiFeiLimitIndication, model.PathZiFeiLimitSpecialty,
		model.PathConflictCaiKou, model.PathConflictDuoYuan, model.PathConflictManual,
		model.PathFallback,
	}
	for _, p := range all {
		// Long ConflictDetail to test truncation guard.
		ctx := buildCtxForPath(t, p)
		ctx.ConflictDetail = strings.Repeat("超长细节/", 20) // 200+ bytes
		reason := reasonZhForPath(p, ctx)
		if got := len([]rune(reason)); got > reasonMaxLen {
			t.Errorf("path=%s reason length=%d > %d (reason=%q)", p, got, reasonMaxLen, reason)
		}
	}
}

// ---------------------------------------------------------------------------
// Property: DecideForPath 接受 12 类合法 path → 每类 round-trip path 一致
// ---------------------------------------------------------------------------

func TestDecideForPath_AllTwelvePathsRoundTrip(t *testing.T) {
	all := AllPathRiskPairs()
	if len(all) != 12 {
		t.Fatalf("AllPathRiskPairs len = %d, want 12", len(all))
	}
	for _, pair := range all {
		ctx := buildCtxForPath(t, pair.Path)
		d := DecideForPath(pair.Path, ctx)
		if d.Path != pair.Path {
			t.Errorf("path=%s got Path=%s, want %s", pair.Path, d.Path, pair.Path)
		}
		if d.RiskLevel != pair.Risk {
			t.Errorf("path=%s got RiskLevel=%s, want %s", pair.Path, d.RiskLevel, pair.Risk)
		}
		if !model.IsValidDecisionPath(d.Path) {
			t.Errorf("path=%s emitted invalid DecisionPath=%s", pair.Path, d.Path)
		}
		if !model.IsValidRiskLevel(d.RiskLevel) {
			t.Errorf("path=%s emitted invalid RiskLevel=%s", pair.Path, d.RiskLevel)
		}
	}
}

// ---------------------------------------------------------------------------
// Property: pathRiskTable 覆盖 12 类 + 全部 RiskLevel 合法
// ---------------------------------------------------------------------------

func TestPathRiskTable_CoversAllTwelvePaths(t *testing.T) {
	all := []model.DecisionPath{
		model.PathJia, model.PathYi,
		model.PathYiLimitErJi, model.PathYiLimitIndication, model.PathYiLimitSpecialty,
		model.PathZiFeiLimitLevel, model.PathZiFeiLimitIndication, model.PathZiFeiLimitSpecialty,
		model.PathConflictCaiKou, model.PathConflictDuoYuan, model.PathConflictManual,
		model.PathFallback,
	}
	if len(pathRiskTable) != 12 {
		t.Errorf("pathRiskTable len = %d, want 12", len(pathRiskTable))
	}
	for _, p := range all {
		r, ok := pathRiskTable[p]
		if !ok {
			t.Errorf("pathRiskTable missing key %s", p)
			continue
		}
		if !model.IsValidRiskLevel(r) {
			t.Errorf("path=%s risk=%s not in {none,yellow,red}", p, r)
		}
	}
}

// ---------------------------------------------------------------------------
// Property: AllPathRiskPairs 顺序与 model.IsValidDecisionPath 一致
// ---------------------------------------------------------------------------

func TestAllPathRiskPairs_StableOrder(t *testing.T) {
	all := AllPathRiskPairs()
	if len(all) != 12 {
		t.Fatalf("AllPathRiskPairs len = %d, want 12", len(all))
	}
	// 1) 甲类 → none
	if all[0].Path != model.PathJia || all[0].Risk != model.RiskNone {
		t.Errorf("[0] = (%s,%s), want (甲类,none)", all[0].Path, all[0].Risk)
	}
	// 2) 乙类 → none
	if all[1].Path != model.PathYi || all[1].Risk != model.RiskNone {
		t.Errorf("[1] = (%s,%s), want (乙类,none)", all[1].Path, all[1].Risk)
	}
	// Last entry → 缺源_降级裁决 → yellow
	last := all[len(all)-1]
	if last.Path != model.PathFallback || last.Risk != model.RiskYellow {
		t.Errorf("last = (%s,%s), want (缺源_降级裁决,yellow)", last.Path, last.Risk)
	}
}

// ---------------------------------------------------------------------------
// Property: helpers (ruleVersionsOf / sourceFieldTraceOf /
// missingSourcesOf) 不 panic 且语义正确
// ---------------------------------------------------------------------------

func TestHelpers_SkipEmptySlots(t *testing.T) {
	nat := NormalizedRule{
		Source:         model.SourceNational,
		DrugCode:       "<EXAMPLE_DRUG_NAT>",
		ReimburseClass: model.ClassJia,
		Version:        "v2024.1",
		HospitalLevel:  ptr(model.LevelErJi及以上),
	}
	rules := makeRules(nat, NormalizedRule{}, NormalizedRule{}, NormalizedRule{})

	versions := ruleVersionsOf(rules)
	if len(versions) != 1 || versions[0] != "v2024.1" {
		t.Errorf("ruleVersionsOf = %v, want [v2024.1]", versions)
	}

	traces := sourceFieldTraceOf(rules)
	if len(traces) < 1 {
		t.Fatalf("sourceFieldTraceOf = %v, want ≥1", traces)
	}
	// Reimburse class trace + HospitalLevel trace expected.
	gotReimb := false
	gotHL := false
	for _, tr := range traces {
		if tr.Field == "reimburse_class" {
			gotReimb = true
		}
		if tr.Field == "hospital_level" {
			gotHL = true
		}
	}
	if !gotReimb {
		t.Errorf("sourceFieldTraceOf missing reimburse_class trace")
	}
	if !gotHL {
		t.Errorf("sourceFieldTraceOf missing hospital_level trace")
	}

	missing := missingSourcesOf(rules)
	if len(missing) != 3 {
		t.Errorf("missingSourcesOf len = %d, want 3 (provincial/hospital/antibiotic)", len(missing))
	}
}

// ---------------------------------------------------------------------------
// Property: DecideForPath 在 supply 一个 real-shaped DecideContext 时
// trace / missing 字段也跟随规则集变化（不是写死的空 slice）
// ---------------------------------------------------------------------------

func TestDecideForPath_PropagatesMissingAndTrace(t *testing.T) {
	ctx := DecideContext{
		Drug:           minimalDrug("<EXAMPLE_DRUG_PROP_001>"),
		Ctx:            model.Context{PatientLevel: model.PatientSanJi, Indication: []string{"<EXAMPLE_INDICATION_001>"}, Dept: "<EXAMPLE_SPECIALTY_001>"},
		Rules: makeRules(
			NormalizedRule{Source: model.SourceNational, DrugCode: "<EXAMPLE_DRUG_PROP_001>", ReimburseClass: model.ClassJia, Version: "v2024.1"},
			NormalizedRule{Source: model.SourceProvincial, DrugCode: "<EXAMPLE_DRUG_PROP_001>", ReimburseClass: model.ClassJia, Version: "v2024.Q1"},
			NormalizedRule{Source: model.SourceHospitalFormulary, DrugCode: "", Version: ""},
			NormalizedRule{Source: model.SourceAntibiotic, DrugCode: "<EXAMPLE_DRUG_PROP_001>", ReimburseClass: model.ClassJia, Version: "v2024.1"},
		),
		StrictestSource: model.SourceNational,
	}
	d := DecideForPath(model.PathJia, ctx)

	if len(d.RuleVersions) != 3 {
		t.Errorf("RuleVersions len = %d, want 3 (national/provincial/antibiotic)", len(d.RuleVersions))
	}
	if len(d.MissingSources) != 1 || d.MissingSources[0] != model.SourceHospitalFormulary {
		t.Errorf("MissingSources = %v, want [hospital_formulary]", d.MissingSources)
	}
	if len(d.SourceFieldTrace) < 3 {
		t.Errorf("SourceFieldTrace len = %d, want ≥3", len(d.SourceFieldTrace))
	}
}
