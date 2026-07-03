// priority_matrix.go: M2 跨源优先级矩阵数据 (task 24 — deep-dive J)。
//
// 背景：M2 引擎对每条摆药记录产出一条 Decision（path / risk_level /
// reason_zh），但科主任会签、医保办周报、药事委员会回顾会需要的是「哪一
// 源在哪条裁决路径上占主导」这类统计性视图——比如「本月自费裁决的 64%
// 来自医保目录、22% 来自院内药事、14% 来自省级补充目录」，单看
// decisions.jsonl 难以一眼读出来。
//
// 设计：
//   1. 把 12 类细粒度 DecisionPath 折叠成 4 类主裁决路径
//      （甲类 / 乙类 / 自费 / 冲突或兜底），见 `mainBucket`。
//   2. 矩阵规模固定为 4 RuleSource × 4 MainPath = 16 cell。
//   3. 每个 cell 存：
//        - Count       ：该源在该主路径下出裁决的次数
//        - SourceShare ：该源在该主路径下占该源总裁决的比例
//        - PathShare   ：该源在该主路径下占该路径总裁决的比例（主导率）
//   4. 行 / 列 / 矩阵总和作为 audit metadata 一并输出，便于 UI
//      直接渲染「RowPercent / ColPercent / OverallPercent」。
//
// 输出：MatrixData 是纯数据 + 标准 JSON tag，可被 cmd/dispense/ 的
// evaluate / baseline / 后续 M8 Web UI（task 13）直接 json.Marshal
// 后吐给前端；不依赖任何 IO / 状态机调用，便于离线 / 单测复用。
package align

import (
	"sort"

	"multi-source-dispenser-explain/internal/model"
)

// MainPath 是把 12 类细粒度 DecisionPath 折叠后的 4 类主裁决路径，
// 用于科主任会签视图。命名稳定、与 DecisionPath 的字符串值不同（前者
// 是英文字面量、后者是中文），便于 UI 按列分组渲染。
type MainPath string

// 4 类主裁决路径（4 个值；与 row × col 维度严格匹配；新增需同步
// model.AllRuleSources / matrixRowsAndCols 顺序）。
const (
	MainPathJia   MainPath = "jia"   // 甲类（无具体限制）
	MainPathYi    MainPath = "yi"    // 乙类（含 乙类 / 乙类_限*）
	MainPathZiFei MainPath = "zifei" // 自费（含 自费 / 自费_限*）
	MainPathOther MainPath = "other" // 冲突_口径冲突 / 冲突_多源冲突 / 冲突_待人工 / 缺源_降级裁决
)

// AllMainPaths returns the 4 main paths in canonical order so that
// tests / UI iteration is deterministic across runs.
func AllMainPaths() []MainPath {
	return []MainPath{MainPathJia, MainPathYi, MainPathZiFei, MainPathOther}
}

// MatrixCell 是 4×4 矩阵中的单格：Count 是该源在该主路径下出裁决
// 的次数；SourceShare 是该源在该主路径占该源总裁决的比例（行级）；
// PathShare 是该源在该主路径占该路径总裁决的比例（列级主导率）。
// 三者一起，UI 既能画行堆叠、也能画列堆叠。
type MatrixCell struct {
	Count       int     `json:"count"        yaml:"count"`
	SourceShare float64 `json:"source_share" yaml:"source_share"`
	PathShare   float64 `json:"path_share"   yaml:"path_share"`
}

// MatrixRow 是 4×4 矩阵中的一行（一源 × 4 主路径）。
type MatrixRow struct {
	Source model.RuleSource `json:"source"           yaml:"source"`
	Cells  map[MainPath]MatrixCell `json:"cells" yaml:"cells"`
	// SourceTotal 是该源在所有主路径下裁决次数之和，等于
	// sum(Cells[*].Count)；保留为顶层字段便于 UI 单行直接读
	// "本源裁决总条数"。
	SourceTotal int `json:"source_total" yaml:"source_total"`
}

// MatrixData 是 PriorityMatrix 的整体输出。所有 map 都使用 4 Source
// × 4 MainPath 闭集，便于 UI 直接 json.Marshal 后渲染。ColumnTotals
// 与 RowTotals / GrandTotal 是 audit metadata。
type MatrixData struct {
	Rows         []MatrixRow             `json:"rows"          yaml:"rows"`
	ColumnTotals map[MainPath]int        `json:"column_totals" yaml:"column_totals"`
	RowTotals    map[model.RuleSource]int `json:"row_totals"    yaml:"row_totals"`
	GrandTotal   int                     `json:"grand_total"   yaml:"grand_total"`
	// RuleCount 是入参 rules 的非空（DrugCode 非 ""）条数；与
	// GrandTotal 一致；保留字段便于 UI 显示 "扫描 1000 条规则 →
	// 矩阵覆盖 1000 条"。
	RuleCount int `json:"rule_count" yaml:"rule_count"`
}

// PriorityMatrix takes a slice of NormalizedRule and returns a 4×4
// cross-source priority matrix for the UI / CLI 科主任会签视图。
//
// Behavior:
//   - Rules with empty DrugCode are ignored (loader-registry stubs).
//   - Each rule contributes one count to (rule.Source, mainBucket(rule)).
//   - SourceShare / PathShare are computed from Count + SourceTotal /
//     ColumnTotal（任一为 0 时 share 设为 0.0，避免除零）。
//   - Output is sorted by canonical source order (national → provincial
//     → hospital_formulary → antibiotic) so the JSON is byte-stable
//     across runs.
//   - Empty input yields a fully zeroed 4×4 matrix (RowTotals /
//     ColumnTotals initialized, no nil maps) so callers can json.Marshal
//     without nil-map serialisation surprises.
func PriorityMatrix(rules []NormalizedRule) MatrixData {
	rows, rowTotals, ruleCount := matrixRowsAndCols(rules)
	colTotals := map[MainPath]int{}
	grand := 0
	for _, row := range rows {
		grand += row.SourceTotal
		for path, cell := range row.Cells {
			colTotals[path] += cell.Count
		}
	}
	// Second pass: fill SourceShare + PathShare now that totals are known.
	for i := range rows {
		for path := range rows[i].Cells {
			c := rows[i].Cells[path]
			if rows[i].SourceTotal > 0 {
				c.SourceShare = roundTo4(float64(c.Count) / float64(rows[i].SourceTotal))
			} else {
				c.SourceShare = 0
			}
			if colTotals[path] > 0 {
				c.PathShare = roundTo4(float64(c.Count) / float64(colTotals[path]))
			} else {
				c.PathShare = 0
			}
			rows[i].Cells[path] = c
		}
	}
	return MatrixData{
		Rows:         rows,
		ColumnTotals: colTotals,
		RowTotals:    rowTotals,
		GrandTotal:   grand,
		RuleCount:    ruleCount,
	}
}

// matrixRowsAndCols performs the first pass of PriorityMatrix: it
// returns one row per canonical source (in model.AllRuleSources order)
// with Cells[path] = {Count, 0, 0} and RowTotals/RuleCount populated.
// All Cells entries are pre-seeded (so the returned Rows[i].Cells has
// keys for all 4 MainPaths even when Count=0).
func matrixRowsAndCols(rules []NormalizedRule) ([]MatrixRow, map[model.RuleSource]int, int) {
	rowTotals := map[model.RuleSource]int{}
	counts := map[model.RuleSource]map[MainPath]int{}
	ruleCount := 0
	for _, r := range rules {
		if r.DrugCode == "" {
			continue
		}
		ruleCount++
		bucket := mainBucket(r.ReimburseClass)
		if counts[r.Source] == nil {
			counts[r.Source] = map[MainPath]int{}
		}
		counts[r.Source][bucket]++
		rowTotals[r.Source]++
	}

	rows := make([]MatrixRow, 0, 4)
	for _, src := range model.AllRuleSources() {
		cells := map[MainPath]MatrixCell{}
		for _, p := range AllMainPaths() {
			cells[p] = MatrixCell{Count: counts[src][p]}
		}
		rows = append(rows, MatrixRow{
			Source:      src,
			Cells:       cells,
			SourceTotal: rowTotals[src],
		})
	}
	return rows, rowTotals, ruleCount
}

// mainBucket collapses the 12 detailed DecisionPath values into the 4
// main buckets consumed by the priority matrix.  This is intentionally
// driven by the rule's ReimburseClass (not the rendered Decision.Path)
// because the matrix is built from raw rules, not from a state-machine
// pass; in practice the two are aligned (the priority state machine
// only ever narrows a rule's class, never widens it).
//
// Mapping:
//   - 甲类                       → MainPathJia
//   - 乙类                       → MainPathYi
//   - 自费                       → MainPathZiFei
//   - 任何其他 / 空              → MainPathOther
func mainBucket(rc model.ReimburseClass) MainPath {
	switch rc {
	case model.ClassJia:
		return MainPathJia
	case model.ClassYi:
		return MainPathYi
	case model.ClassZiFei:
		return MainPathZiFei
	}
	return MainPathOther
}

// roundTo4 is a tiny 4-decimal-place rounding helper used by
// SourceShare / PathShare so the rendered JSON is stable.  Uses
// math.Round semantics (half-away-from-zero) — exact equality with
// downstream sums isn't required because the matrix is read as
// percentages not as a denormalised distribution.
func roundTo4(x float64) float64 {
	// 4-decimal truncation: (x * 10000) round / 10000.  Implemented
	// via int64 to avoid pulling in math; works for any non-NaN x in
	// the range we care about (counts are small, ratios in [0, 1]).
	if x < 0 {
		return -roundTo4(-x)
	}
	scaled := x * 10000
	// Add 0.5 before truncating to round-half-up.  math.Trunc cast
	// to int64 would round toward zero which is what we want after
	// the +0.5 offset.
	whole := int64(scaled + 0.5)
	return float64(whole) / 10000
}

// sortedRuleCodes is a tiny helper used by tests / UI dumps to print
// "matrix was built from N rules" in a deterministic order.  Returns
// the unique drug codes present in `rules`, sorted ascending.
func sortedRuleCodes(rules []NormalizedRule) []model.DrugCode {
	seen := map[model.DrugCode]struct{}{}
	var out []model.DrugCode
	for _, r := range rules {
		if r.DrugCode == "" {
			continue
		}
		if _, ok := seen[r.DrugCode]; ok {
			continue
		}
		seen[r.DrugCode] = struct{}{}
		out = append(out, r.DrugCode)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
