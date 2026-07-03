// Package main — baseline.go：M7 CLI 的 baseline 子命令实装（task 37 detail）。
//
// 行为契约：
//  1. 走「单源最简规则查找」：仅查 --source 指定的源（默认 provincial），
//     按 record.drug_code 命中则取该源 ReimburseClass 作为 path 候选；
//     本实装**复用 task 30 的 align.BaselineLookup**（不再用本文件历史
//     版本的本地 baselineLookup），保证 CLI 与 internal/align/baseline_test.go
//     的 diff 量化验收（≥30% 规则版本号差异）走同一份算法。
//  2. 与 align.Evaluate 的裁决做 path / risk_level / rule_version 三维 diff，
//     通过 align.BuildBaselineDiff 得到 BaselineDiffReport；
//  3. 输出 baseline_diff.csv，列（与既有契约一致，便于 demo.sh 解析）：
//     record_id, drug_code,
//     evaluate_path, baseline_path, path_changed,
//     evaluate_risk, baseline_risk, risk_changed,
//     evaluate_versions, baseline_versions, version_mismatch。
//  4. 退出码：0 成功 / 1 输入错 / 2 内部错。
//
// CSV 列序变更被视为**破坏性**改动——demo scenario D / tests 都依赖这 11 列。
package main

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"multi-source-dispenser-explain/internal/align"
	"multi-source-dispenser-explain/internal/config"
	"multi-source-dispenser-explain/internal/explain"
	"multi-source-dispenser-explain/internal/logger"
	"multi-source-dispenser-explain/internal/model"
	"multi-source-dispenser-explain/internal/risk"
	"multi-source-dispenser-explain/internal/source"
)

func init() {
	rootCmd.AddCommand(baselineCmd)
}

var (
	baselineCfgPath  string
	baselineDispPath string
	baselineOutPath  string
	baselineSource   string
	baselineCodeMap  string
)

var baselineCmd = &cobra.Command{
	Use:   "baseline",
	Short: "单源最简规则查找对比",
	Long: `baseline —— 走内部 align.BaselineLookup（task 30）对比完整链路 Evaluate，
输出 baseline_diff.csv，每行三维度差异（Path / RiskLevel / RuleVersions）。

参数：
  --config <yaml>      配置文件路径（必填）
  --dispenses <csv>    摆药流水 CSV 路径（必填）
  --out <csv>          差异表路径（默认 out/baseline_diff.csv）
  --source <name>      单源（默认 provincial，可选 national|hospital_formulary|antibiotic）
  --code-map <yaml>    院内↔国家码映射表（默认 samples/code_map.yaml）

退出码：
  0   成功，diff 已写入
  1   输入参数错（缺 config/缺 dispenses/非法 --source）
  2   内部错（IO / 序列化失败）`,
	Args: cobra.NoArgs,
	RunE: runBaseline,
}

// runBaseline 端到端：装配 → 跑 Evaluate + 跑 align.BaselineLookup → 写 diff CSV。
func runBaseline(cmd *cobra.Command, _ []string) error {
	lg := newCmdLogger()

	// ---- 1) 参数校验 ----
	if baselineCfgPath == "" {
		return cliInputError("--config 必填", lg)
	}
	if baselineDispPath == "" {
		return cliInputError("--dispenses 必填", lg)
	}
	if baselineOutPath == "" {
		baselineOutPath = "out/baseline_diff.csv"
	}
	if baselineSource == "" {
		baselineSource = string(model.SourceProvincial)
	}
	src := model.RuleSource(baselineSource)
	if !model.IsValidRuleSource(src) {
		return cliInputError(fmt.Sprintf("--source 必须是 4 源之一，got %q", baselineSource), lg)
	}
	if baselineCodeMap == "" {
		baselineCodeMap = "samples/code_map.yaml"
	}

	// ---- 2) 加载 config / 4 源规则 ----
	cfg, err := config.Load(baselineCfgPath)
	if err != nil {
		return cliInputError(fmt.Sprintf("加载 config 失败: %v", err), lg)
	}
	registry := source.NewRegistry()
	sourcesResult, loadErrs := registry.LoadAll(source.Paths{
		National:          cfg.Sources.National,
		Provincial:        cfg.Sources.Provincial,
		HospitalFormulary: cfg.Sources.HospitalFormulary,
		Antibiotic:        cfg.Sources.Antibiotic,
	})
	if len(loadErrs) > 0 {
		for _, le := range loadErrs {
			lg.Error("规则源加载失败", logger.F("err", le.Error()))
		}
		return cliInputError(fmt.Sprintf("%d 源规则加载失败", len(loadErrs)), lg)
	}
	allMissing := mergeMissing(cfg.MissingSources(), sourcesResult.Missing)
	sourcesResult.Missing = allMissing

	// ---- 3) 加载 code_map（与 evaluate 子命令同一套）----
	cm, err := align.Load(baselineCodeMap)
	if err != nil {
		lg.Warn("code_map.yaml 加载失败，继续以原码裁决", logger.F("err", err.Error()))
		cm = align.NewCodeMap()
	}

	// ---- 4) 解析摆药 CSV ----
	records, parseErrs, err := ParseDispenseFile(baselineDispPath)
	if err != nil {
		return cliInputError(fmt.Sprintf("解析 dispenses CSV 失败: %v", err), lg)
	}
	for _, pe := range parseErrs {
		lg.Warn("dispense 行解析失败，已跳过", logger.F("err", pe))
	}
	if len(records) == 0 {
		return cliInputError("dispenses CSV 解析后零行有效记录", lg)
	}
	renderer := explain.NewRenderer()

	// ---- 5) 准备输出目录 + diff CSV writer ----
	if dir := filepath.Dir(baselineOutPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return cliInternalError(fmt.Sprintf("创建输出目录失败: %v", err), lg)
		}
	}
	f, err := os.Create(baselineOutPath)
	if err != nil {
		return cliInternalError(fmt.Sprintf("创建 diff csv 失败: %v", err), lg)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	header := []string{
		"record_id", "drug_code",
		"evaluate_path", "baseline_path", "path_changed",
		"evaluate_risk", "baseline_risk", "risk_changed",
		"evaluate_versions", "baseline_versions", "version_mismatch",
	}
	if err := w.Write(header); err != nil {
		return cliInternalError(fmt.Sprintf("写 csv 头失败: %v", err), lg)
	}

	// ---- 6) 端到端：Evaluate + align.BaselineLookup + align.BuildBaselineDiff ----
	rowsWritten := 0
	versionDiffRows := 0
	for _, rec := range records {
		// 6.1) 完整 Evaluate
		evaluate := align.Evaluate(rec, sourcesResult, cm)
		evaluate.RiskLevel, _ = risk.ScoreDecision(evaluate)
		evaluate.ReasonZh = renderer.Render(evaluate)

		// 6.2) **调用 task 30** 的 align.BaselineLookup（不再用本地副本）
		baselineDecision := align.BaselineLookup(rec, sourcesResult, src)

		// 6.3) **调用 task 30** 的 align.BuildBaselineDiff（三维 diff）
		diff := align.BuildBaselineDiff(evaluate, baselineDecision)

		// 6.4) 序列化到 CSV
		row := []string{
			rec.RecordID,
			string(rec.DrugCode),
			string(diff.EvaluatePath),
			string(diff.BaselinePath),
			boolStr(diff.PathChanged),
			string(diff.EvaluateRisk),
			string(diff.BaselineRisk),
			boolStr(diff.RiskLevelChanged),
			joinRuleVersions(evaluate.RuleVersions),
			joinRuleVersions(baselineDecision.RuleVersions),
			strings.Join(diff.RuleVersionMismatch, ","),
		}
		if err := w.Write(row); err != nil {
			return cliInternalError(fmt.Sprintf("写 csv 行失败: %v", err), lg)
		}
		rowsWritten++
		if len(diff.RuleVersionMismatch) > 0 {
			versionDiffRows++
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return cliInternalError(fmt.Sprintf("flush csv 失败: %v", err), lg)
	}
	versionHitRate := 0.0
	if rowsWritten > 0 {
		versionHitRate = float64(versionDiffRows) / float64(rowsWritten)
	}
	lg.Info("baseline diff 已生成",
		logger.F("path", baselineOutPath),
		logger.F("rows", rowsWritten),
		logger.F("source", string(src)),
		logger.F("version_hit_rate", fmt.Sprintf("%.2f", versionHitRate)),
	)
	fmt.Fprintf(cmd.OutOrStdout(),
		"[baseline] diff 已生成: %s (rows=%d, source=%s, version_hit_rate=%.2f)\n",
		baselineOutPath, rowsWritten, src, versionHitRate)
	return nil
}

// boolStr 把 bool 转 "yes"/"no"（CSV 友好）。
func boolStr(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
