// engine_test.go: M2 端到端 Evaluate 集成测试（task 28 deep-dive 集成版）。
//
// 8 个端到端用例覆盖 spec.md §M2 中标注的 8 类裁决路径（12 类中选取 8
// 类代表性路径；剩余 4 类由 task 23 paths_test.go 单独覆盖）：
//
//	1) 甲类                              — PathJia / RiskNone
//	2) 乙类                              — PathYi / RiskNone
//	3) 乙类_限二级以上                  — PathYiLimitErJi / RiskYellow
//	4) 乙类_限适应症                    — PathYiLimitIndication / RiskYellow
//	5) 自费_限医院级别                  — PathZiFeiLimitLevel / RiskRed
//	6) 冲突_多源冲突                    — PathConflictDuoYuan / RiskRed
//	7) 冲突_待人工                      — PathConflictManual / RiskRed (3 缺)
//	8) 缺源_降级裁决                    — PathFallback / RiskRed (4 缺)
//
// 这些不是状态机的单元测试（priority_test.go 覆盖），也不是 paths
// dispatcher 的单元测试（paths_test.go 覆盖），而是 Evaluate 整条
// 链路的端到端验收：drug-code 归一 → 四源查表 → 字段归一 → 适应症
// 匹配 → 限专科 → 限医院级别 → 冲突检测 → 优先级状态机 → 缺源升
// 级 → staleness 注解 → 12 类裁决 dispatcher → Decision 输出。
//
// 测试用具来源 = samples/code_map.yaml + 手写 inline sources（避开
// 读盘以保持端到端 fixture 紧凑）。
package align

import (
	"strings"
	"testing"
	"time"

	"multi-source-dispenser-explain/internal/model"
)

// ---------------------------------------------------------------------------
// 测试 helper
// ---------------------------------------------------------------------------

// emptyCodeMap 返回一个空的 CodeMap；测试场景都使用与 code_map.yaml
// 不冲突的占位 drug_code，避免 code_map 解析带来的耦合。
func emptyCodeMap() *CodeMap {
	return NewCodeMap()
}

// fixtureSources 构造一个完整的 4 源 SourcesResult，每个 map 各放一条
// 与给定 drugCode 对应的 rule。  缺源的来源用 nil 表达。
func fixtureSources(t *testing.T, drugCode model.DrugCode, national, provincial, hospital, antibiotic *model.Rule) model.SourcesResult {
	t.Helper()
	res := model.SourcesResult{
		National:          map[model.DrugCode]model.Rule{},
		Provincial:        map[model.DrugCode]model.Rule{},
		HospitalFormulary: map[model.DrugCode]model.Rule{},
		Antibiotic:        map[model.DrugCode]model.Rule{},
	}
	add := func(m *map[model.DrugCode]model.Rule, r *model.Rule) {
		if r == nil {
			return
		}
		(*m)[drugCode] = *r
	}
	add(&res.National, national)
	add(&res.Provincial, provincial)
	add(&res.HospitalFormulary, hospital)
	add(&res.Antibiotic, antibiotic)
	return res
}

// simpleRule builds a model.Rule with the minimum fields a Decide call
// needs.  hospitalLevel may be nil to express "未限".
func simpleRule(src model.RuleSource, drug model.DrugCode, class model.ReimburseClass, version string, hospitalLevel *model.HospitalLevelLimit, indication, specialty []string) model.Rule {
	return model.Rule{
		Source:           src,
		DrugCode:         drug,
		DrugName:         model.DrugName("<EXAMPLE_NAME>"),
		ReimburseClass:   class,
		HospitalLevel:    hospitalLevel,
		IndicationLimit:  append([]string{}, indication...),
		SpecialtyLimit:   append([]string{}, specialty...),
		Version:          model.RuleVersion(version),
	}
}

// fixedRecord is a DispenseRecord builder that injects a fixed
// timestamp so the test results are reproducible.
func fixedRecord(drugCode model.DrugCode, patientLevel model.PatientLevel, indication []string, dept string) model.DispenseRecord {
	return model.DispenseRecord{
		RecordID:     "<EXAMPLE_REC_001>",
		PatientID:    "<EXAMPLE_PAT_001>",
		DrugCode:     drugCode,
		Quantity:     1,
		OrderingDept: dept,
		DispensedAt:  time.Date(2024, 6, 1, 8, 0, 0, 0, time.UTC),
		Context: model.Context{
			PatientLevel: patientLevel,
			Indication:   append([]string{}, indication...),
			Dept:         dept,
		},
	}
}

// ptrRule is a tiny convenience so the fixtureSources call sites stay
// compact.  It is unexported because the helper is only useful for
// in-package engine_test.go.
func ptrRule(src model.RuleSource, drug model.DrugCode, class model.ReimburseClass, version string, hospitalLevel *model.HospitalLevelLimit, indication, specialty []string) *model.Rule {
	r := simpleRule(src, drug, class, version, hospitalLevel, indication, specialty)
	return &r
}

// ---------------------------------------------------------------------------
// 1) 甲类 — PathJia / RiskNone
// ---------------------------------------------------------------------------

func TestEvaluate_PathJia_NoLimit(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_JIA>")
	hl := model.LevelBuXian
	sources := fixtureSources(t, drug,
		ptrRule(model.SourceNational, drug, model.ClassJia, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceProvincial, drug, model.ClassJia, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceHospitalFormulary, drug, model.ClassJia, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceAntibiotic, drug, model.ClassJia, "v2024.1", &hl, nil, nil),
	)

	d := Evaluate(fixedRecord(drug, model.PatientSanJi, nil, "<EXAMPLE_DEPT_INTERNAL>"), sources, emptyCodeMap())
	if d.Path != model.PathJia {
		t.Errorf("Path = %q, want %q", d.Path, model.PathJia)
	}
	if d.RiskLevel != model.RiskNone {
		t.Errorf("RiskLevel = %q, want %q", d.RiskLevel, model.RiskNone)
	}
	if len(d.RuleVersions) != 4 {
		t.Errorf("RuleVersions len = %d, want 4 (4 源齐全)", len(d.RuleVersions))
	}
	if len(d.MissingSources) != 0 {
		t.Errorf("MissingSources = %v, want empty", d.MissingSources)
	}
	if !strings.Contains(d.ReasonZh, "甲类") {
		t.Errorf("ReasonZh = %q, want 含 '甲类'", d.ReasonZh)
	}
	// 验证 source_field_trace 完整性 (task 28 硬条件)
	if len(d.SourceFieldTrace) < 16 {
		// 4 源 × 至少 4 字段 (reimburse_class / hospital_level / indication_limit / specialty_limit)
		t.Errorf("SourceFieldTrace len = %d, want ≥16 (4 源 × 4 字段 + 0 missing rows)", len(d.SourceFieldTrace))
	}
	// 验证 IsCritical 字段存在
	foundCritical := false
	for _, tr := range d.SourceFieldTrace {
		if tr.IsCritical && tr.Field == "reimburse_class" {
			foundCritical = true
			break
		}
	}
	if !foundCritical {
		t.Errorf("SourceFieldTrace should mark reimburse_class as IsCritical=true; got %+v", d.SourceFieldTrace[:min(4, len(d.SourceFieldTrace))])
	}
}

// ---------------------------------------------------------------------------
// 2) 乙类 — PathYi / RiskNone
// ---------------------------------------------------------------------------

func TestEvaluate_PathYi_NoLimit(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_YI>")
	hl := model.LevelBuXian
	sources := fixtureSources(t, drug,
		ptrRule(model.SourceNational, drug, model.ClassYi, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceProvincial, drug, model.ClassYi, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceHospitalFormulary, drug, model.ClassYi, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceAntibiotic, drug, model.ClassYi, "v2024.1", &hl, nil, nil),
	)

	d := Evaluate(fixedRecord(drug, model.PatientSanJi, nil, "<EXAMPLE_DEPT_INTERNAL>"), sources, emptyCodeMap())
	if d.Path != model.PathYi {
		t.Errorf("Path = %q, want %q", d.Path, model.PathYi)
	}
	if d.RiskLevel != model.RiskNone {
		t.Errorf("RiskLevel = %q, want %q (乙类 clean path)", d.RiskLevel, model.RiskNone)
	}
	if !strings.Contains(d.ReasonZh, "乙类") {
		t.Errorf("ReasonZh = %q, want 含 '乙类'", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 3) 乙类_限二级以上 — PathYiLimitErJi / RiskYellow
// ---------------------------------------------------------------------------

func TestEvaluate_PathYiLimitErJi(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_YI_LIMIT_LEVEL>")
	hl := model.LevelSanJi // 限三级；二级 patient 不满足
	sources := fixtureSources(t, drug,
		ptrRule(model.SourceNational, drug, model.ClassYi, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceProvincial, drug, model.ClassYi, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceHospitalFormulary, drug, model.ClassYi, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceAntibiotic, drug, model.ClassYi, "v2024.1", &hl, nil, nil),
	)

	// 二级医院不满足三级限制
	d := Evaluate(fixedRecord(drug, model.PatientErJi, nil, "<EXAMPLE_DEPT_INTERNAL>"), sources, emptyCodeMap())
	if d.Path != model.PathYiLimitErJi {
		t.Errorf("Path = %q, want %q", d.Path, model.PathYiLimitErJi)
	}
	// paths.go 的 pathRiskTable 把乙类_限xx 标为 yellow (与 task 8 旧版 red 不同)
	if d.RiskLevel != model.RiskYellow {
		t.Errorf("RiskLevel = %q, want %q (乙类_限二级以上 → yellow per paths.go)", d.RiskLevel, model.RiskYellow)
	}
	// Reason_zh 应该包含限二级以上或未满足的描述
	if !(strings.Contains(d.ReasonZh, "二级以上") || strings.Contains(d.ReasonZh, "未满足") || strings.Contains(d.ReasonZh, "低于")) {
		t.Errorf("ReasonZh = %q, want 含 hospital level context", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 4) 乙类_限适应症 — PathYiLimitIndication / RiskYellow
// ---------------------------------------------------------------------------

func TestEvaluate_PathYiLimitIndication(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_YI_LIMIT_INDICATION>")
	hl := model.LevelBuXian
	sources := fixtureSources(t, drug,
		ptrRule(model.SourceNational, drug, model.ClassYi, "v2024.1", &hl,
			[]string{"<EXAMPLE_INDICATION_HYPERTENSION>"}, nil),
		ptrRule(model.SourceProvincial, drug, model.ClassYi, "v2024.1", &hl,
			[]string{"<EXAMPLE_INDICATION_HYPERTENSION>"}, nil),
		ptrRule(model.SourceHospitalFormulary, drug, model.ClassYi, "v2024.1", &hl,
			[]string{"<EXAMPLE_INDICATION_HYPERTENSION>"}, nil),
		ptrRule(model.SourceAntibiotic, drug, model.ClassYi, "v2024.1", &hl,
			[]string{"<EXAMPLE_INDICATION_HYPERTENSION>"}, nil),
	)

	// 病历诊断不在 rule.IndicationLimit 中
	d := Evaluate(fixedRecord(drug, model.PatientSanJi,
		[]string{"<EXAMPLE_INDICATION_DIABETES>"}, "<EXAMPLE_DEPT_INTERNAL>"), sources, emptyCodeMap())
	if d.Path != model.PathYiLimitIndication {
		t.Errorf("Path = %q, want %q", d.Path, model.PathYiLimitIndication)
	}
	if d.RiskLevel != model.RiskYellow {
		t.Errorf("RiskLevel = %q, want %q (乙类_限适应症 → yellow per paths.go)", d.RiskLevel, model.RiskYellow)
	}
	if !(strings.Contains(d.ReasonZh, "适应症") || strings.Contains(d.ReasonZh, "诊断") || strings.Contains(d.ReasonZh, "覆盖")) {
		t.Errorf("ReasonZh = %q, want 含 indication context", d.ReasonZh)
	}
}

// ---------------------------------------------------------------------------
// 5) 自费_限医院级别 — PathZiFeiLimitLevel / RiskRed
// ---------------------------------------------------------------------------

func TestEvaluate_PathZiFeiLimitLevel(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_ZIFEI_LIMIT_LEVEL>")
	hlTight := model.LevelSanJi // 限三级
	// 关键：4 源 reimburse_class 一致（都是自费），医院级别也一致都是三级，
	// 避免触发 reimburse_class / hospital_level 冲突 → PathConflictDuoYuan
	sources := fixtureSources(t, drug,
		ptrRule(model.SourceNational, drug, model.ClassZiFei, "v2024.1", &hlTight, nil, nil),
		ptrRule(model.SourceProvincial, drug, model.ClassZiFei, "v2024.1", &hlTight, nil, nil),
		ptrRule(model.SourceHospitalFormulary, drug, model.ClassZiFei, "v2024.1", &hlTight, nil, nil),
		ptrRule(model.SourceAntibiotic, drug, model.ClassZiFei, "v2024.1", &hlTight, nil, nil),
	)

	// 二级医院不满足三级限制 → 自费_限医院级别
	d := Evaluate(fixedRecord(drug, model.PatientErJi, nil, "<EXAMPLE_DEPT_INTERNAL>"), sources, emptyCodeMap())
	if d.Path != model.PathZiFeiLimitLevel {
		t.Errorf("Path = %q, want %q", d.Path, model.PathZiFeiLimitLevel)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want %q (自费_限医院级别 → red)", d.RiskLevel, model.RiskRed)
	}
}

// ---------------------------------------------------------------------------
// 6) 冲突_多源冲突 — PathConflictDuoYuan / RiskRed
// ---------------------------------------------------------------------------

func TestEvaluate_PathConflictDuoYuan(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_CONFLICT_DUOYUAN>")
	hl := model.LevelBuXian
	// 制造 reimburse_class 冲突：national/provincial 是甲类，hospital_formulary
	// 是乙类，antibiotic 是 自费 — 3 个不同报销类别 → 多源冲突
	sources := fixtureSources(t, drug,
		ptrRule(model.SourceNational, drug, model.ClassJia, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceProvincial, drug, model.ClassYi, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceHospitalFormulary, drug, model.ClassZiFei, "v2024.1", &hl, nil, nil),
		ptrRule(model.SourceAntibiotic, drug, model.ClassJia, "v2024.1", &hl, nil, nil),
	)

	d := Evaluate(fixedRecord(drug, model.PatientSanJi, nil, "<EXAMPLE_DEPT_INTERNAL>"), sources, emptyCodeMap())
	// 3-way conflict 应该走 PathConflictDuoYuan (报销类别冲突) 或 PathConflictManual
	if d.Path != model.PathConflictDuoYuan && d.Path != model.PathConflictManual {
		t.Errorf("Path = %q, want %q or %q", d.Path, model.PathConflictDuoYuan, model.PathConflictManual)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want %q (冲突 → red)", d.RiskLevel, model.RiskRed)
	}
}

// ---------------------------------------------------------------------------
// 7) 冲突_待人工 — PathConflictManual / RiskRed (3 缺)
// ---------------------------------------------------------------------------

func TestEvaluate_PathConflictManual_3Missing(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_CONFLICT_MANUAL>")
	hl := model.LevelBuXian
	// Only national is present; provincial, hospital, antibiotic are missing.
	sources := fixtureSources(t, drug,
		ptrRule(model.SourceNational, drug, model.ClassJia, "v2024.1", &hl, nil, nil),
		nil, nil, nil,
	)
	sources.Missing = []model.RuleSource{
		model.SourceProvincial,
		model.SourceHospitalFormulary,
		model.SourceAntibiotic,
	}

	d := Evaluate(fixedRecord(drug, model.PatientSanJi, nil, "<EXAMPLE_DEPT_INTERNAL>"), sources, emptyCodeMap())
	if d.Path != model.PathConflictManual {
		t.Errorf("Path = %q, want %q (3 源缺失 → 冲突_待人工)", d.Path, model.PathConflictManual)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want %q", d.RiskLevel, model.RiskRed)
	}
	if len(d.MissingSources) != 3 {
		t.Errorf("MissingSources = %v, want 3 entries", d.MissingSources)
	}
}

// ---------------------------------------------------------------------------
// 8) 缺源_降级裁决 — PathFallback / RiskRed (4 缺)
// ---------------------------------------------------------------------------

func TestEvaluate_PathFallback_4Missing(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_FALLBACK>")
	// All 4 sources missing.
	sources := model.SourcesResult{
		National:          map[model.DrugCode]model.Rule{},
		Provincial:        map[model.DrugCode]model.Rule{},
		HospitalFormulary: map[model.DrugCode]model.Rule{},
		Antibiotic:        map[model.DrugCode]model.Rule{},
		Missing: []model.RuleSource{
			model.SourceNational,
			model.SourceProvincial,
			model.SourceHospitalFormulary,
			model.SourceAntibiotic,
		},
	}

	d := Evaluate(fixedRecord(drug, model.PatientSanJi, nil, "<EXAMPLE_DEPT_INTERNAL>"), sources, emptyCodeMap())
	if d.Path != model.PathFallback {
		t.Errorf("Path = %q, want %q (4 源缺失 → 缺源_降级裁决)", d.Path, model.PathFallback)
	}
	if d.RiskLevel != model.RiskRed {
		t.Errorf("RiskLevel = %q, want %q", d.RiskLevel, model.RiskRed)
	}
	if len(d.MissingSources) != 4 {
		t.Errorf("MissingSources = %v, want 4 entries", d.MissingSources)
	}
}

// ---------------------------------------------------------------------------
// 额外 invariant 测试 — source_field_trace 全模块集成验证
// ---------------------------------------------------------------------------

func TestEvaluate_SourceFieldTraceCompleteLineage(t *testing.T) {
	drug := model.DrugCode("<EXAMPLE_DRUG_LINEAGE>")
	hl := model.LevelBuXian
	sources := fixtureSources(t, drug,
		ptrRule(model.SourceNational, drug, model.ClassJia, "v2024.1", &hl,
			[]string{"<EXAMPLE_INDICATION_TAG_001>"}, []string{"<TAG_INTERNAL>"}),
		ptrRule(model.SourceProvincial, drug, model.ClassJia, "v2024.1", &hl,
			[]string{"<EXAMPLE_INDICATION_TAG_001>"}, []string{"<TAG_INTERNAL>"}),
		ptrRule(model.SourceHospitalFormulary, drug, model.ClassJia, "v2024.1", &hl,
			[]string{"<EXAMPLE_INDICATION_TAG_001>"}, []string{"<TAG_INTERNAL>"}),
		ptrRule(model.SourceAntibiotic, drug, model.ClassJia, "v2024.1", &hl,
			[]string{"<EXAMPLE_INDICATION_TAG_001>"}, []string{"<TAG_INTERNAL>"}),
	)

	d := Evaluate(fixedRecord(drug, model.PatientSanJi,
		[]string{"<EXAMPLE_INDICATION_TAG_001>"}, "<EXAMPLE_DEPT_INTERNAL>"),
		sources, emptyCodeMap())

	// 验证 4 源每个 source 都有完整的字段血缘
	sourcesSeen := map[model.RuleSource]int{}
	for _, tr := range d.SourceFieldTrace {
		sourcesSeen[tr.Source]++
	}
	// 期望 4 个非 missing source，每个 ≥4 个字段（reimburse_class +
	// hospital_level + indication_limit + specialty_limit）
	for _, src := range []model.RuleSource{
		model.SourceNational,
		model.SourceProvincial,
		model.SourceHospitalFormulary,
		model.SourceAntibiotic,
	} {
		count, ok := sourcesSeen[src]
		if !ok || count < 4 {
			t.Errorf("source %s: trace rows = %d, want ≥4 (full field lineage)",
				src, count)
		}
	}

	// 验证 version 字段从 rule 中正确继承
	for _, tr := range d.SourceFieldTrace {
		if tr.Source == "_missing" || tr.Source == "_conflict_detail" {
			continue
		}
		if tr.Version == "" {
			t.Errorf("trace row for %s.%s missing version", tr.Source, tr.Field)
		}
	}

	// 验证 reason_zh ≤40 字（paths.go truncateForLength 契约）
	if len([]rune(d.ReasonZh)) > 40 {
		t.Errorf("ReasonZh len = %d, want ≤40 runes (paths.go contract): %q",
			len([]rune(d.ReasonZh)), d.ReasonZh)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}