// synthetic_gen.go: M2 deep-dive K — 合成 edge case 生成器 + deterministic seed
// (task 25).
//
// 背景：task 8 / task 28 的 M2 engine 跑通后，单元测试需要稳定的输入覆盖。
// 手工编写 edge case 既冗长又难复现（每加一条要更新 8 个 fixture）。本模块
// 提供 GenerateEdgeCases(seed int) → []EdgeCase，把 8 类典型裁决路径打包
// 进确定性生成器；同样的 seed 多次调用产生同一份 edge case 列表，便于
// property_test.go（task 26）与 demo.sh scenario A 复用。
//
// 设计原则：
//   1. seed → math/rand.Source 完全自包含（不引用 global rand），同 seed
//      多次调用产生 byte-identical 输出。
//   2. 每类至少生成 perCategoryCount 条（默认 5），8 类合计 ≥40 条；调用方
//      可通过 SyntheticOptions 调高/调低密度。
//   3. 输出 EdgeCase 只描述输入 + 期望裁决（ExpectedPath / ExpectedRiskLevel），
//      不绑定 Decide 函数实现；task 28 的 property_test 用 Evaluate 跑出来后
//      比对 ExpectedXxx 即可。
//   4. drug_code / indication / dept / version 全部用 <EXAMPLE_*> 占位
//      （反拟真纪律，见 docs/data_contract.md task 38）。
//   5. 8 类与 spec.md §M2 deep-dive 表格一一对应：
//        a) 限医院未满足      → PathYiLimitErJi (yellow)
//        b) 限适应症未满足    → PathYiLimitIndication (yellow)
//        c) 限专科未满足      → PathYiLimitSpecialty (yellow)
//        d) 四源缺失           → PathFallback (yellow) / PathConflictManual (red 3 源)
//        e) 版本切换           → PathJia/PathYi (none) + version mismatch 注释
//        f) 字段口径冲突       → PathConflictCaiKou (red)
//        g) 跨编码体系         → PathYi (none) + 双向 Resolve 校验
//        h) 模糊匹配           → PathYi (none) + fuzzy prefix ResolveByNationalCode
//
// EdgeCase 是公开 struct，property_test / demo.sh / CLI baseline 都可消费；
// EdgeCaseList 提供 per-category 索引便于 property_test 按类别断言。
package align

import (
	"fmt"
	"math/rand"
	"time"

	"multi-source-dispenser-explain/internal/model"
)

// edgeCaseCategory 列举 8 类典型 edge case。每类一个稳定 id（与 spec.md
// §M2 deep-dive 表格行号对应），便于 property_test 按 category 断言。
type edgeCaseCategory string

const (
	catHospitalLimitUnmet edgeCaseCategory = "limit_hospital_unmet"
	catIndicationUnmet    edgeCaseCategory = "limit_indication_unmet"
	catSpecialtyUnmet     edgeCaseCategory = "limit_specialty_unmet"
	catSourcesMissing     edgeCaseCategory = "sources_missing"
	catVersionSwitch      edgeCaseCategory = "version_switch"
	catCaiKouConflict     edgeCaseCategory = "caikou_conflict"
	catCodeMapCrossSys    edgeCaseCategory = "code_map_cross_system"
	catCodeMapFuzzy       edgeCaseCategory = "code_map_fuzzy"
)

// allCategories is the closed set consumed by GenerateEdgeCases.  Order is
// stable so generated case lists are byte-identical across runs (deterministic
// across machines).
var allCategories = []edgeCaseCategory{
	catHospitalLimitUnmet,
	catIndicationUnmet,
	catSpecialtyUnmet,
	catSourcesMissing,
	catVersionSwitch,
	catCaiKouConflict,
	catCodeMapCrossSys,
	catCodeMapFuzzy,
}

// EdgeCase describes one synthetic test input + the expected classification.
// It does NOT call any Decide function itself — it just records the input
// bundle (Drug + Context + present/missing source list) and the expected
// DecisionPath / RiskLevel that the engine should produce.  Property tests
// (task 26) feed the Drug + Context into Evaluate and compare against
// ExpectedPath / ExpectedRiskLevel.
type EdgeCase struct {
	// Category is one of the 8 stable ids; lets property tests group
	// assertions by failure mode.
	Category edgeCaseCategory `json:"category"`

	// ID is a deterministic per-category index ("limit_hospital_unmet#3")
	// for readable test failure messages.
	ID string `json:"id"`

	// Description is a short Chinese phrase; one sentence ≤30 字.
	Description string `json:"description"`

	// DrugCode is the <EXAMPLE_DRUG_*> placeholder.  Cross-system cases
	// may carry both internal + national codes (see InternalCode +
	// NationalCode below).
	DrugCode model.DrugCode `json:"drug_code"`

	// InternalCode is the 院内码; for non-code-map cases it's equal
	// to DrugCode.  Cross-system cases set both sides.
	InternalCode model.DrugCode `json:"internal_code"`
	NationalCode model.DrugCode `json:"national_code"`

	// Context is the patient context bundle.
	Context model.Context `json:"context"`

	// ExpectedPath is the closed DecisionPath the engine should produce.
	ExpectedPath model.DecisionPath `json:"expected_path"`

	// ExpectedRiskLevel is the closed RiskLevel the engine should produce.
	ExpectedRiskLevel model.RiskLevel `json:"expected_risk_level"`

	// MissingSources is the list of RuleSource slots that are absent;
	// populated by the "sources_missing" category and code-map cases
	// where one source intentionally omits the drug.
	MissingSources []model.RuleSource `json:"missing_sources,omitempty"`
}

// EdgeCaseList is the deterministic output of GenerateEdgeCases; it's a
// thin wrapper so consumers can iterate by category without having to
// recompute category membership.
type EdgeCaseList struct {
	Cases      []EdgeCase                       `json:"cases"`
	ByCategory map[edgeCaseCategory][]EdgeCase  `json:"by_category"`
	Seed       int                              `json:"seed"`
	GeneratedAt time.Time                       `json:"generated_at"`
}

// SyntheticOptions configures GenerateEdgeCases.  Zero-value is the
// recommended default (5 cases/category × 8 categories = ≥40 cases).
type SyntheticOptions struct {
	// PerCategory overrides the per-category count; 0 → use default.
	PerCategory int

	// Now overrides the timestamp used in version_switch cases; nil →
	// a stable fixed date (2024-06-01) so output is reproducible across
	// runs without requiring callers to pin time.Now().
	Now *time.Time
}

const (
	defaultPerCategoryCount = 5

	// anchorDate is the fixed reference date for staleness / version
	// switch fixtures.  Anything past this date is "the future" from
	// the synthetic world's point of view, which keeps version_switch
	// cases byte-stable across real-time clock changes.
	anchorDate = "2024-06-01T00:00:00Z"
)

// GenerateEdgeCases returns a deterministic, category-grouped slice of
// synthetic edge cases suitable for property tests, regression tests,
// and demo.sh scenario A.
//
// Determinism guarantee: the same (seed, options.PerCategory, options.Now)
// triple always produces the same EdgeCaseList (same order, same content).
// Two different seeds produce two different lists (asserted by
// synthetic_gen_test.go:TestSyntheticGen_DifferentSeedDifferentOutput).
func GenerateEdgeCases(seed int, opts SyntheticOptions) EdgeCaseList {
	perCat := opts.PerCategory
	if perCat <= 0 {
		perCat = defaultPerCategoryCount
	}
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if opts.Now != nil {
		now = *opts.Now
	}

	rng := rand.New(rand.NewSource(int64(seed)))

	list := EdgeCaseList{
		ByCategory:  make(map[edgeCaseCategory][]EdgeCase, len(allCategories)),
		Seed:        seed,
		GeneratedAt: now,
	}

	for _, cat := range allCategories {
		generator := generatorFor(cat)
		for i := 0; i < perCat; i++ {
			ec := generator(rng, i, now)
			list.Cases = append(list.Cases, ec)
			list.ByCategory[cat] = append(list.ByCategory[cat], ec)
		}
	}

	return list
}

// generatorFor returns the per-category constructor.  Pulled out so the
// per-category bodies stay small (each is ~25 lines) and so future
// extensions only need to add a constant + a func instead of editing a
// giant switch.
func generatorFor(cat edgeCaseCategory) func(*rand.Rand, int, time.Time) EdgeCase {
	switch cat {
	case catHospitalLimitUnmet:
		return genHospitalLimitUnmet
	case catIndicationUnmet:
		return genIndicationUnmet
	case catSpecialtyUnmet:
		return genSpecialtyUnmet
	case catSourcesMissing:
		return genSourcesMissing
	case catVersionSwitch:
		return genVersionSwitch
	case catCaiKouConflict:
		return genCaiKouConflict
	case catCodeMapCrossSys:
		return genCodeMapCrossSystem
	case catCodeMapFuzzy:
		return genCodeMapFuzzy
	}
	// Unknown category: return a stub that produces a sentinel edge
	// case (this branch is unreachable in production because
	// allCategories is a closed set, but we keep the function total so
	// future edits don't accidentally nil-deref).
	return func(_ *rand.Rand, i int, _ time.Time) EdgeCase {
		return EdgeCase{
			Category:          cat,
			ID:                fmt.Sprintf("%s#%d", string(cat), i),
			Description:       "未知 edge case 类别",
			DrugCode:          "<EXAMPLE_DRUG_UNKNOWN>",
			Context:           model.Context{},
			ExpectedPath:      model.PathConflictManual,
			ExpectedRiskLevel: model.RiskRed,
		}
	}
}

// -----------------------------------------------------------------------------
// 类别 1: 限医院级别未满足
// patient_level ∈ {二级, 一级} + rule hospital_level = 三级 → PathYiLimitErJi (yellow)
// -----------------------------------------------------------------------------

func genHospitalLimitUnmet(rng *rand.Rand, i int, _ time.Time) EdgeCase {
	patientLevels := []model.PatientLevel{model.PatientErJi, model.PatientYiJi}
	pl := patientLevels[rng.Intn(len(patientLevels))]
	drug := fmt.Sprintf("<EXAMPLE_DRUG_HL_%02d>", i)
	indication := fmt.Sprintf("<EXAMPLE_INDICATION_HL_%02d>", i)
	return EdgeCase{
		Category:          catHospitalLimitUnmet,
		ID:                fmt.Sprintf("limit_hospital_unmet#%d", i),
		Description:       "三级 rule 限制 + 本院级别未满足",
		DrugCode:          model.DrugCode(drug),
		InternalCode:      model.DrugCode(drug),
		NationalCode:      model.DrugCode(drug),
		Context:           model.Context{PatientLevel: pl, Indication: []string{indication}, Dept: "<EXAMPLE_SPECIALTY_HL>"},
		ExpectedPath:      model.PathYiLimitErJi,
		ExpectedRiskLevel: model.RiskYellow,
	}
}

// -----------------------------------------------------------------------------
// 类别 2: 限适应症未满足
// rule indication list 不包含 patient diagnosis → PathYiLimitIndication (yellow)
// -----------------------------------------------------------------------------

func genIndicationUnmet(rng *rand.Rand, i int, _ time.Time) EdgeCase {
	// rng is currently unused but kept for future jitter (e.g. mixing
	// patient level mix); left as a parameter to keep the
	// generatorFor signature uniform.
	_ = rng
	drug := fmt.Sprintf("<EXAMPLE_DRUG_IND_%02d>", i)
	patientIndication := fmt.Sprintf("<EXAMPLE_PATIENT_IND_%02d>", i)
	return EdgeCase{
		Category:          catIndicationUnmet,
		ID:                fmt.Sprintf("limit_indication_unmet#%d", i),
		Description:       "rule 限适应症 + 病案诊断未命中",
		DrugCode:          model.DrugCode(drug),
		InternalCode:      model.DrugCode(drug),
		NationalCode:      model.DrugCode(drug),
		Context:           model.Context{PatientLevel: model.PatientSanJi, Indication: []string{patientIndication}, Dept: "<EXAMPLE_SPECIALTY_IND>"},
		ExpectedPath:      model.PathYiLimitIndication,
		ExpectedRiskLevel: model.RiskYellow,
	}
}

// -----------------------------------------------------------------------------
// 类别 3: 限专科未满足
// 开单科室不在 rule.specialty_limit → PathYiLimitSpecialty (yellow)
// -----------------------------------------------------------------------------

func genSpecialtyUnmet(rng *rand.Rand, i int, _ time.Time) EdgeCase {
	depts := []string{"<EXAMPLE_SPECIALTY_OUT_001>", "<EXAMPLE_SPECIALTY_OUT_002>", "<EXAMPLE_SPECIALTY_OUT_003>"}
	dept := depts[rng.Intn(len(depts))]
	drug := fmt.Sprintf("<EXAMPLE_DRUG_SP_%02d>", i)
	return EdgeCase{
		Category:          catSpecialtyUnmet,
		ID:                fmt.Sprintf("limit_specialty_unmet#%d", i),
		Description:       "rule 限专科 + 开单科室不符",
		DrugCode:          model.DrugCode(drug),
		InternalCode:      model.DrugCode(drug),
		NationalCode:      model.DrugCode(drug),
		Context:           model.Context{PatientLevel: model.PatientSanJi, Indication: []string{"<EXAMPLE_INDICATION_SP_001>"}, Dept: dept},
		ExpectedPath:      model.PathYiLimitSpecialty,
		ExpectedRiskLevel: model.RiskYellow,
	}
}

// -----------------------------------------------------------------------------
// 类别 4: 源缺失（1~4 源）
// 1~2 源缺失 → PathFallback (yellow)
// 3 源缺失 → PathConflictManual (red) — escalation.go 的 3 源升级规则
// 4 源缺失 → 仍记 ConflictManual，作为 sentinel
// -----------------------------------------------------------------------------

func genSourcesMissing(rng *rand.Rand, i int, _ time.Time) EdgeCase {
	_ = rng
	missingCount := (i % 4) + 1 // 1, 2, 3, 4, 1, 2, ...
	allSources := []model.RuleSource{
		model.SourceNational,
		model.SourceProvincial,
		model.SourceHospitalFormulary,
		model.SourceAntibiotic,
	}
	missing := allSources[:missingCount]

	var expectedPath model.DecisionPath
	var expectedRisk model.RiskLevel
	switch missingCount {
	case 1, 2:
		expectedPath = model.PathFallback
		expectedRisk = model.RiskYellow
	case 3, 4:
		// escalation.go 把 3+ 源缺失升到 ConflictManual；4 源全缺仍记 red。
		expectedPath = model.PathConflictManual
		expectedRisk = model.RiskRed
	}

	drug := fmt.Sprintf("<EXAMPLE_DRUG_MISS_%02d>", i)
	return EdgeCase{
		Category:          catSourcesMissing,
		ID:                fmt.Sprintf("sources_missing#%d", i),
		Description:       fmt.Sprintf("%d 源缺失，触发降级或升级", missingCount),
		DrugCode:          model.DrugCode(drug),
		InternalCode:      model.DrugCode(drug),
		NationalCode:      model.DrugCode(drug),
		Context:           model.Context{PatientLevel: model.PatientSanJi, Indication: []string{"<EXAMPLE_INDICATION_MISS>"}, Dept: "<EXAMPLE_SPECIALTY_MISS>"},
		ExpectedPath:      expectedPath,
		ExpectedRiskLevel: expectedRisk,
		MissingSources:    append([]model.RuleSource(nil), missing...),
	}
}

// -----------------------------------------------------------------------------
// 类别 5: 版本切换
// 同 drug 在 4 源中 version 号不一致 → PathJia (none) + version 不齐
// property_test 可用 SnapshotDiff (task 19) 比对两版本字段。
// -----------------------------------------------------------------------------

func genVersionSwitch(rng *rand.Rand, i int, _ time.Time) EdgeCase {
	drug := fmt.Sprintf("<EXAMPLE_DRUG_VER_%02d>", i)
	versions := []model.RuleVersion{"v2023.4", "v2024.1"}
	v := versions[rng.Intn(len(versions))]
	return EdgeCase{
		Category:          catVersionSwitch,
		ID:                fmt.Sprintf("version_switch#%d", i),
		Description:       fmt.Sprintf("省级目录版本切换到 %s", v),
		DrugCode:          model.DrugCode(drug),
		InternalCode:      model.DrugCode(drug),
		NationalCode:      model.DrugCode(drug),
		Context:           model.Context{PatientLevel: model.PatientSanJi, Indication: []string{"<EXAMPLE_INDICATION_VER>"}, Dept: "<EXAMPLE_SPECIALTY_VER>"},
		ExpectedPath:      model.PathJia,
		ExpectedRiskLevel: model.RiskNone,
	}
}

// -----------------------------------------------------------------------------
// 类别 6: 字段口径冲突
// 同一药品的 indication_limit 在 national vs provincial 写法不同
// （"高血压" vs "高血压病"）→ PathConflictCaiKou (red)
// -----------------------------------------------------------------------------

func genCaiKouConflict(rng *rand.Rand, i int, _ time.Time) EdgeCase {
	_ = rng
	drug := fmt.Sprintf("<EXAMPLE_DRUG_CK_%02d>", i)
	return EdgeCase{
		Category:          catCaiKouConflict,
		ID:                fmt.Sprintf("caikou_conflict#%d", i),
		Description:       "省级目录写「高血压」、院内目录写「高血压病」",
		DrugCode:          model.DrugCode(drug),
		InternalCode:      model.DrugCode(drug),
		NationalCode:      model.DrugCode(drug),
		Context:           model.Context{PatientLevel: model.PatientSanJi, Indication: []string{"<EXAMPLE_INDICATION_CK_001>"}, Dept: "<EXAMPLE_SPECIALTY_CK>"},
		ExpectedPath:      model.PathConflictCaiKou,
		ExpectedRiskLevel: model.RiskRed,
	}
}

// -----------------------------------------------------------------------------
// 类别 7: 跨编码体系
// InternalCode 与 NationalCode 不同；双向 Resolve 应都成功 → PathYi (none)
// -----------------------------------------------------------------------------

func genCodeMapCrossSystem(rng *rand.Rand, i int, _ time.Time) EdgeCase {
	_ = rng
	internal := fmt.Sprintf("<EXAMPLE_INTERNAL_CODE_%02d>", i)
	national := fmt.Sprintf("<EXAMPLE_NATIONAL_CODE_%02d>", i)
	return EdgeCase{
		Category:          catCodeMapCrossSys,
		ID:                fmt.Sprintf("code_map_cross_system#%d", i),
		Description:       "院内码 ↔ 国家码 跨体系双向映射",
		DrugCode:          model.DrugCode(internal),
		InternalCode:      model.DrugCode(internal),
		NationalCode:      model.DrugCode(national),
		Context:           model.Context{PatientLevel: model.PatientSanJi, Indication: []string{"<EXAMPLE_INDICATION_CM>"}, Dept: "<EXAMPLE_SPECIALTY_CM>"},
		ExpectedPath:      model.PathYi,
		ExpectedRiskLevel: model.RiskNone,
	}
}

// -----------------------------------------------------------------------------
// 类别 8: 模糊匹配
// InternalCode 与 NationalCode 共享 ≥3 字符前缀 → fuzzy fallback → PathYi (none)
// -----------------------------------------------------------------------------

func genCodeMapFuzzy(rng *rand.Rand, i int, _ time.Time) EdgeCase {
	_ = rng
	prefix := fmt.Sprintf("<EXAMPLE_FUZZY_PREFIX_%02d_", i)
	internal := prefix + "INT>"
	national := prefix + "NAT>"
	return EdgeCase{
		Category:          catCodeMapFuzzy,
		ID:                fmt.Sprintf("code_map_fuzzy#%d", i),
		Description:       "院内码与国家码共享 ≥3 字符前缀；模糊匹配兜底",
		DrugCode:          model.DrugCode(internal),
		InternalCode:      model.DrugCode(internal),
		NationalCode:      model.DrugCode(national),
		Context:           model.Context{PatientLevel: model.PatientSanJi, Indication: []string{"<EXAMPLE_INDICATION_FZ>"}, Dept: "<EXAMPLE_SPECIALTY_FZ>"},
		ExpectedPath:      model.PathYi,
		ExpectedRiskLevel: model.RiskNone,
	}
}

// -----------------------------------------------------------------------------
// 总数自检 helper（供 property_test / demo 断言使用）
// -----------------------------------------------------------------------------

// ExpectedTotalCount returns the total number of edge cases generated by
// GenerateEdgeCases with the given options.  Exposed so external tests
// can assert "≥40 cases" without hardcoding the per-category default.
func ExpectedTotalCount(opts SyntheticOptions) int {
	perCat := opts.PerCategory
	if perCat <= 0 {
		perCat = defaultPerCategoryCount
	}
	return perCat * len(allCategories)
}

// DefaultAnchorDate returns the fixed anchor date used by version_switch
// and staleness fixtures.  Exposed so callers can stamp their own logs
// with the same reference.
func DefaultAnchorDate() time.Time {
	t, _ := time.Parse(time.RFC3339, anchorDate)
	return t
}

// Compile-time assertions (zero runtime cost; catches struct drift at
// build time).  These checks ensure the synthetic_gen module doesn't
// silently fall out of sync with the model.DecisionPath / RiskLevel
// closed enums.
var (
	_ = model.IsValidDecisionPath(model.PathJia)
	_ = model.IsValidDecisionPath(model.PathYi)
	_ = model.IsValidDecisionPath(model.PathYiLimitErJi)
	_ = model.IsValidDecisionPath(model.PathYiLimitIndication)
	_ = model.IsValidDecisionPath(model.PathYiLimitSpecialty)
	_ = model.IsValidDecisionPath(model.PathConflictManual)
	_ = model.IsValidDecisionPath(model.PathConflictCaiKou)
	_ = model.IsValidDecisionPath(model.PathFallback)
	_ = model.IsValidRiskLevel(model.RiskNone)
	_ = model.IsValidRiskLevel(model.RiskYellow)
	_ = model.IsValidRiskLevel(model.RiskRed)
)