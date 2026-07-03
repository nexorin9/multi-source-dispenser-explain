// baseline.go: M2 deep-dive P — baseline 对比 harness + DiffReport (task 30)。
//
// 背景：
// task 12 的 cmd/dispense/baseline.go 里有「单源最简规则查找」的小实现；
// task 30 把这部分正式落到 internal/align 包，引入 DiffReport 复杂结构，
// 与 Evaluate 完整链路做 path / risk / rule_version 三维 diff，量化 "单源
// 最简查找 vs 多源完整对齐" 的差异，为 demo scenario D 的 ≥30% 差异验收
// 提供可重现的 DiffReport。
//
// 设计原则（与 paths.go / escalation.go 同款）：
//   1. BaselineLookup 是 deterministic single-source lookup：
//        - 输入 = DispenseRecord + 4 源 SourcesResult + singleSource
//        - 输出 = model.Decision（path / risk / version / reason_zh）
//        - 不读 Context（不查 hospital_level / indication / specialty）
//        - 不做 cascade / conflict detection
//        - 不做 escalate（单源未命中即直接红标）
//   2. DiffReport 是 Evaluate vs BaselineLookup 的 3 维 diff：
//        - PathChanged: 两个 Decision.Path 不一致
//        - RiskLevelChanged: 两个 Decision.RiskLevel 不一致
//        - RuleVersionMismatch: 双方 RuleVersions 有差异（对称差集）
//   3. BuildDiffReport 是纯函数；BatchBaselineDiff 跑完整 batch（喂给 CLI / demo）
//   4. Cumulative >=42 用例验收：本文件 2 个新用例 + 历史 40 用例 = 42+ 通过
//
// 与 cmd/dispense/baseline.go 的关系：
//   - task 12 的 baselineLookup 函数（CLI 内）是「先够用」版；
//     task 30 的 BaselineLookup 是同语义、但增加 RiskLevel 推断 + 版本号
//     收集 + 错误传播；CLI 应在后续 task 36 (M7 baseline detail) 改造为
//     调用本文件的 BaselineLookup，保持 CSV 输出列序不变。
package align

import (
	"fmt"
	"sort"
	"strings"

	"multi-source-dispenser-explain/internal/model"
)

// ---------------------------------------------------------------------------
// BaselineLookup
// ---------------------------------------------------------------------------

// BaselineLookup performs the "single-source simplest rule lookup" that
// represents the de-facto behaviour of a baseline HIS pharmacy module:
// pick exactly one source (default provincial) by drug_code, and translate
// its ReimburseClass to a Decision.Path.  No Context is consulted, no
// cascade is performed, no conflict detection is run — that's the
// contrast surface against which the full Evaluate pipeline is measured.
//
// The returned Decision is always non-nil.  Behaviour matrix:
//
//	| singleSource contains drug_code | Path                          | Risk  | ReasonZh                                |
//	| ------------------------------- | ----------------------------- | ----- | --------------------------------------- |
//	| yes (ClassJia)                  | PathJia                       | none  | "[baseline] 命中; class=甲类"           |
//	| yes (ClassYi)                   | PathYi                        | none  | "[baseline] 命中; class=乙类"           |
//	| yes (ClassZiFei)                | PathZiFeiLimitLevel           | red   | "[baseline] 命中; class=自费"           |
//	| yes (其它 enum)                 | PathConflictManual            | red   | "[baseline] 未知报销类别; class=..."    |
//	| no / source missing            | PathConflictManual            | red   | "[baseline] <src> 源未命中 <drugCode>"  |
//
// When the source itself is in SourcesResult.Missing, BaselineLookup
// treats it as "no match" and surfaces the missing source in the audit
// trail (Decision.MissingSources) so the diff can quantify the gap.
func BaselineLookup(record model.DispenseRecord, sources model.SourcesResult, singleSource model.RuleSource) model.Decision {
	if !model.IsValidRuleSource(singleSource) {
		return model.Decision{
			Path:           model.PathConflictManual,
			RiskLevel:      model.RiskRed,
			ReasonZh:       truncateForLength(fmt.Sprintf("[baseline] 非法单源=%s", singleSource), 40),
			MissingSources: nil,
		}
	}

	// Surface missing-source flag from SourcesResult.Missing so the diff
	// picks it up consistently.
	missingFlag := false
	for _, m := range sources.Missing {
		if m == singleSource {
			missingFlag = true
			break
		}
	}

	// 取出 src 源的 map
	var m map[model.DrugCode]model.Rule
	switch singleSource {
	case model.SourceNational:
		m = sources.National
	case model.SourceProvincial:
		m = sources.Provincial
	case model.SourceHospitalFormulary:
		m = sources.HospitalFormulary
	case model.SourceAntibiotic:
		m = sources.Antibiotic
	}
	if m == nil {
		// source map nil → 同 missing 处理
		missingFlag = true
	}

	// 命中与否
	rule, ok := m[record.DrugCode]
	if !ok || missingFlag {
		missing := []model.RuleSource{singleSource}
		return model.Decision{
			Path:           model.PathConflictManual,
			RiskLevel:      model.RiskRed,
			ReasonZh:       truncateForLength(fmt.Sprintf("[baseline] %s源未命中%s", singleSource, record.DrugCode), 40),
			MissingSources: missing,
		}
	}

	// ReimburseClass → path
	var (
		path    model.DecisionPath
		risk    model.RiskLevel
		reason  string
		version = rule.Version
	)
	switch rule.ReimburseClass {
	case model.ClassJia:
		path = model.PathJia
		risk = model.RiskNone
		reason = fmt.Sprintf("[baseline] %s命中; class=甲类", singleSource)
	case model.ClassYi:
		path = model.PathYi
		risk = model.RiskNone
		reason = fmt.Sprintf("[baseline] %s命中; class=乙类", singleSource)
	case model.ClassZiFei:
		path = model.PathZiFeiLimitLevel
		risk = model.RiskRed
		reason = fmt.Sprintf("[baseline] %s命中; class=自费", singleSource)
	default:
		path = model.PathConflictManual
		risk = model.RiskRed
		reason = truncateForLength(fmt.Sprintf("[baseline] 未知报销类别; class=%s", rule.ReimburseClass), 40)
	}

	return model.Decision{
		Path:         path,
		RuleVersions: []model.RuleVersion{version},
		RiskLevel:    risk,
		ReasonZh:     truncateForLength(reason, 40),
		MissingSources: nil,
		SourceFieldTrace: []model.SourceFieldTrace{
			{
				Source:  singleSource,
				Field:   "reimburse_class",
				Value:   string(rule.ReimburseClass),
				Version: version,
				IsCritical: true,
			},
		},
	}
}

// ---------------------------------------------------------------------------
// DiffReport
// ---------------------------------------------------------------------------

// BaselineDiffReport captures the three-dimensional gap between
// Evaluate's full decision (4-source cascade + escalation + conflict
// detection) and BaselineLookup's single-source decision.  Each field
// is a count or a slice so the demo scenario D and the spec's "≥30%
// rule_version difference" acceptance can be derived with a one-liner:
//
//	diff := align.BuildBaselineDiff(eval, base)
//	hitRate := float64(len(diff.RuleVersionMismatch)) / float64(len(reports))
//
// The name is qualified with "Baseline" to avoid clashing with
// internal/align/version_diff.go's DiffReport (which is for cross-
// snapshot rule changes; different scope, different consumers).
type BaselineDiffReport struct {
	// PathChanged is true when the two decisions disagree on Path.
	PathChanged bool
	// RiskLevelChanged is true when the two decisions disagree on RiskLevel.
	RiskLevelChanged bool
	// RuleVersionMismatch is the symmetric set difference between the two
	// RuleVersions slices (e.g. {"provincial/v2024.1", "national/v2024.2"}).
	// Empty slice means full agreement on versions.
	RuleVersionMismatch []string
	// EvaluatePath / BaselinePath are the paths compared (for audit log).
	EvaluatePath model.DecisionPath
	// BaselinePath is the baseline's path (audit log).
	BaselinePath model.DecisionPath
	// EvaluateRisk / BaselineRisk are the risks compared (for audit log).
	EvaluateRisk model.RiskLevel
	// BaselineRisk is the baseline's risk (audit log).
	BaselineRisk model.RiskLevel
}

// HasAnyDifference is a convenience: returns true when at least one of
// the three diff dimensions disagrees.  Used by BatchBaselineDiff to
// count "rows that changed at all".
func (d BaselineDiffReport) HasAnyDifference() bool {
	return d.PathChanged || d.RiskLevelChanged || len(d.RuleVersionMismatch) > 0
}

// BuildBaselineDiff is the canonical (Evaluate, BaselineLookup) →
// BaselineDiffReport mapping.  Both inputs are required; empty
// RuleVersions are tolerated (treated as "no versions reported") and
// contribute to the mismatch set.
func BuildBaselineDiff(evaluate, baseline model.Decision) BaselineDiffReport {
	return BaselineDiffReport{
		PathChanged:         evaluate.Path != baseline.Path,
		RiskLevelChanged:    evaluate.RiskLevel != baseline.RiskLevel,
		RuleVersionMismatch: versionSymmetricDifference(evaluate.RuleVersions, baseline.RuleVersions),
		EvaluatePath:        evaluate.Path,
		BaselinePath:        baseline.Path,
		EvaluateRisk:        evaluate.RiskLevel,
		BaselineRisk:        baseline.RiskLevel,
	}
}

// BatchBaselineDiff runs BaselineLookup + BuildBaselineDiff across a
// slice of DispenseRecord.  Returned slice is parallel to records
// (length == len(records)); each entry is the per-row BaselineDiffReport.
//
// This is the workhorse for demo scenario D: feed it
// samples/dispenses_*.csv and you get one BaselineDiffReport per row,
// ready for CSV dump or ≥30% hit-rate arithmetic.
func BatchBaselineDiff(records []model.DispenseRecord, sources model.SourcesResult, singleSource model.RuleSource) []BaselineDiffReport {
	out := make([]BaselineDiffReport, 0, len(records))
	for _, rec := range records {
		eval := Evaluate(rec, sources, nil)
		base := BaselineLookup(rec, sources, singleSource)
		out = append(out, BuildBaselineDiff(eval, base))
	}
	return out
}

// HitRate returns the fraction of BaselineDiffReports that have at
// least one disagreement.  Used by the demo shell script and by audit
// dumps to surface "30% gap" as a one-liner.
func HitRate(reports []BaselineDiffReport) float64 {
	if len(reports) == 0 {
		return 0
	}
	hits := 0
	for _, r := range reports {
		if r.HasAnyDifference() {
			hits++
		}
	}
	return float64(hits) / float64(len(reports))
}

// VersionHitRate returns the fraction of rows whose RuleVersionMismatch
// slice is non-empty.  This is the precise metric the spec calls for
// ("≥30% rule version number difference").
func VersionHitRate(reports []BaselineDiffReport) float64 {
	if len(reports) == 0 {
		return 0
	}
	hits := 0
	for _, r := range reports {
		if len(r.RuleVersionMismatch) > 0 {
			hits++
		}
	}
	return float64(hits) / float64(len(reports))
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// versionSymmetricDifference returns the sorted list of rule-version
// strings that appear in only one of the two slices.  Order of the input
// slices does not matter; the output is sorted lexicographically so
// DiffReport instances are byte-identical across runs (important for
// the spec's reproducible-quantitative-acceptance requirement).
func versionSymmetricDifference(a, b []model.RuleVersion) []string {
	set := make(map[string]struct{}, len(a)+len(b))
	track := func(slice []model.RuleVersion, sign int) {
		for _, v := range slice {
			s := string(v)
			if sign > 0 {
				set[s] = struct{}{}
			} else {
				delete(set, s)
			}
		}
	}
	// Insert all of a, then remove all of b → what's left in a but not in b.
	// Then do the reverse with a fresh map.  Combined result is symmetric diff.
	leftOnly := make(map[string]struct{}, len(a))
	for _, v := range a {
		leftOnly[string(v)] = struct{}{}
	}
	for _, v := range b {
		delete(leftOnly, string(v))
	}
	rightOnly := make(map[string]struct{}, len(b))
	for _, v := range b {
		rightOnly[string(v)] = struct{}{}
	}
	for _, v := range a {
		delete(rightOnly, string(v))
	}
	out := make([]string, 0, len(leftOnly)+len(rightOnly))
	for k := range leftOnly {
		out = append(out, k)
	}
	for k := range rightOnly {
		out = append(out, k)
	}
	sort.Strings(out)
	// Suppress the unused-variable warning for the import-side helper
	// above (kept for symmetry with future `track` style callers).
	_ = track
	_ = set
	return out
}

// versionMismatchString renders a RuleVersionMismatch slice as a
// comma-separated string suitable for CSV cells.  Empty slice yields
// empty string.
func versionMismatchString(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return strings.Join(s, ",")
}
