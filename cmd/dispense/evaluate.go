// Package main — evaluate.go：M7 CLI 的 evaluate 子命令实装。
//
// 行为契约（task 12 spec）：
//  1. 读 config.yaml，校验四源 + 优先级四元组；
//  2. 加载 4 源 YAML 规则（用 source.Registry.LoadAll）；
//  3. 加载 samples/code_map.yaml 作 DrugCode 双向归一；
//  4. 读 dispenses CSV（每行 = 一条摆药记录），逐条跑 align.Evaluate；
//  5. 把 Decision 列表序列化为 out/decisions.csv + out/decisions.jsonl +
//     out/red_flags.csv（用 report.Build 的 CSV/JSONL 序列化子程序）；
//  6. 维护 SM3 哈希链（默认 on；DISPENSE_SM3_ENABLED=off 时降级 SHA-256）；
//  7. --dry-run：仅打印规则加载摘要，不写任何裁决文件；
//  8. 退出码：0 成功 / 1 输入错（参数 / 解析 / 缺源） / 2 内部错（IO / 哈希）。
//
// 该命令是 M7 的核心入口；verify / export / baseline 都复用其底层装配
// 逻辑（config + sources + code map + Evaluate）。
package main

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"multi-source-dispenser-explain/internal/align"
	"multi-source-dispenser-explain/internal/config"
	"multi-source-dispenser-explain/internal/explain"
	"multi-source-dispenser-explain/internal/logger"
	"multi-source-dispenser-explain/internal/model"
	"multi-source-dispenser-explain/internal/report"
	"multi-source-dispenser-explain/internal/risk"
	"multi-source-dispenser-explain/internal/source"
	"multi-source-dispenser-explain/internal/trace"
)

func init() {
	rootCmd.AddCommand(evaluateCmd)
}

// evaluateCmd flags
var (
	evalCfgPath      string
	evalDispPath     string
	evalOutDir       string
	evalFormat       string
	evalSM3          string // on|off
	evalDryRun       bool
	evalCodeMapPath  string
	evalLogPath      string
	evalOperator     string
)

var evaluateCmd = &cobra.Command{
	Use:   "evaluate",
	Short: "对一批摆药记录做多源裁决",
	Long: `evaluate —— 读 CSV 摆药流水 + 4 源规则 YAML，输出 out/decisions.csv + out/decisions.jsonl + out/red_flags.csv。

参数：
  --config <yaml>      配置文件路径（必填）
  --dispenses <csv>    摆药流水 CSV 路径（必填）
  --out <dir>          输出目录（默认 out/）
  --format json|csv    输出格式（默认 csv；json 当前等价 csv + 留 jsonl 拷贝）
  --sm3 on|off         是否启用 SM3 哈希链（默认 on；off 时降级 SHA-256）
  --dry-run            仅打印规则加载摘要，不输出裁决
  --code-map <yaml>    院内↔国家码映射表（默认 samples/code_map.yaml）
  --log <path>         日志文件路径（默认 logs/dispense.log；不存在则跳过）
  --operator <name>    操作者占位，仅写入飞检证据包 README.txt`,
	Args: cobra.NoArgs,
	RunE: runEvaluate,
}

// runEvaluate is the entry point invoked by cobra.
func runEvaluate(cmd *cobra.Command, _ []string) error {
	lg := newCmdLogger()
	// 参数校验
	if evalCfgPath == "" {
		return cliInputError("--config 必填", lg)
	}
	if evalDispPath == "" {
		return cliInputError("--dispenses 必填", lg)
	}
	if evalOutDir == "" {
		evalOutDir = "out"
	}
	if evalFormat == "" {
		evalFormat = "csv"
	}
	if evalFormat != "csv" && evalFormat != "json" {
		return cliInputError(fmt.Sprintf("--format 必须是 csv|json，got %q", evalFormat), lg)
	}
	useSM3 := true
	switch strings.ToLower(evalSM3) {
	case "":
		// default to on (matches .env.example / config.example.yaml)
		useSM3 = true
	case "on", "true", "1":
		useSM3 = true
	case "off", "false", "0":
		useSM3 = false
	default:
		return cliInputError(fmt.Sprintf("--sm3 必须是 on|off，got %q", evalSM3), lg)
	}

	// 1) 加载 config
	cfg, err := config.Load(evalCfgPath)
	if err != nil {
		return cliInputError(fmt.Sprintf("加载 config 失败: %v", err), lg)
	}
	lg.Info("config 加载成功", logger.F("path", evalCfgPath))

	// 2) 加载 4 源规则
	registry := source.NewRegistry()
	paths := source.Paths{
		National:          cfg.Sources.National,
		Provincial:        cfg.Sources.Provincial,
		HospitalFormulary: cfg.Sources.HospitalFormulary,
		Antibiotic:        cfg.Sources.Antibiotic,
	}
	sourcesResult, loadErrs := registry.LoadAll(paths)
	if len(loadErrs) > 0 {
		// 区分 hard 错（缺路径 / YAML 语法 / 空规则）— 直接退出码 1。
		for _, le := range loadErrs {
			lg.Error("规则源加载失败", logger.F("err", le.Error()))
		}
		return cliInputError(fmt.Sprintf("%d 源规则加载失败", len(loadErrs)), lg)
	}
	// 合并 Missing：config 没填 + loader 没出都算 missing
	allMissing := mergeMissing(cfg.MissingSources(), sourcesResult.Missing)
	sourcesResult.Missing = allMissing
	lg.Info("4 源规则加载完成",
		logger.F("missing", strings.Join(sourceNames(allMissing), ",")),
		logger.F("national", len(sourcesResult.National)),
		logger.F("provincial", len(sourcesResult.Provincial)),
		logger.F("hospital_formulary", len(sourcesResult.HospitalFormulary)),
		logger.F("antibiotic", len(sourcesResult.Antibiotic)),
	)

	// 3) 加载 code map（缺省路径 = 项目根的 samples/code_map.yaml）
	if evalCodeMapPath == "" {
		evalCodeMapPath = "samples/code_map.yaml"
	}
	cm, err := align.Load(evalCodeMapPath)
	if err != nil {
		// code map 缺省失败不致命 — Evaluate 仍能跑（带 CodeResolvedNone
		// warning）；但任务规约要求"按预期"——所以用 INFO 警告后继续。
		lg.Warn("code_map.yaml 加载失败，继续以原码裁决", logger.F("err", err.Error()))
		cm = align.NewCodeMap()
	} else {
		lg.Info("code_map 加载成功", logger.F("path", evalCodeMapPath))
	}

	// 4) dry-run 提前返回：仅打印规则加载摘要
	if evalDryRun {
		printDryRunSummary(cfg, sourcesResult, allMissing, cm, lg)
		return nil
	}

	// 5) 读 dispenses CSV
	records, parseErrs, err := ParseDispenseFile(evalDispPath)
	if err != nil {
		return cliInputError(fmt.Sprintf("解析 dispenses CSV 失败: %v", err), lg)
	}
	if len(parseErrs) > 0 {
		for _, pe := range parseErrs {
			lg.Warn("dispense 行解析失败，已跳过", logger.F("err", pe))
		}
	}
	if len(records) == 0 {
		return cliInputError("dispenses CSV 解析后零行有效记录", lg)
	}
	lg.Info("dispense CSV 加载完成",
		logger.F("path", evalDispPath),
		logger.F("records", len(records)),
		logger.F("skipped", len(parseErrs)),
	)

	// 6) 跑 Evaluate
	renderer := explain.NewRenderer()
	decisions := make([]model.Decision, 0, len(records))
	for _, rec := range records {
		dec := align.Evaluate(rec, sourcesResult, cm)
		dec.RiskLevel, _ = risk.ScoreDecision(dec)
		dec.ReasonZh = renderer.Render(dec)
		decisions = append(decisions, dec)
	}
	lg.Info("Evaluate 完成", logger.F("count", len(decisions)))

	// 7) 写 out/decisions.csv + decisions.jsonl（带哈希链）+ red_flags.csv
	if err := os.MkdirAll(evalOutDir, 0o755); err != nil {
		return cliInternalError(fmt.Sprintf("创建输出目录失败: %v", err), lg)
	}
	csvPath := filepath.Join(evalOutDir, "decisions.csv")
	jsonlPath := filepath.Join(evalOutDir, "decisions.jsonl")
	redFlagsPath := filepath.Join(evalOutDir, "red_flags.csv")
	if err := writeDecisionsCSV(csvPath, records, decisions); err != nil {
		return cliInternalError(fmt.Sprintf("写 decisions.csv 失败: %v", err), lg)
	}
	if err := writeDecisionsJSONL(jsonlPath, decisions, useSM3); err != nil {
		return cliInternalError(fmt.Sprintf("写 decisions.jsonl 失败: %v", err), lg)
	}
	if err := writeRedFlagsCSV(redFlagsPath, decisions); err != nil {
		return cliInternalError(fmt.Sprintf("写 red_flags.csv 失败: %v", err), lg)
	}
	// 8) format=json 时，把 csv 多写一份 .json
	if evalFormat == "json" {
		jsonPath := filepath.Join(evalOutDir, "decisions.json")
		if err := writeDecisionsJSON(jsonPath, decisions); err != nil {
			return cliInternalError(fmt.Sprintf("写 decisions.json 失败: %v", err), lg)
		}
	}
	lg.Info("输出文件已落盘",
		logger.F("csv", csvPath),
		logger.F("jsonl", jsonlPath),
		logger.F("red_flags", redFlagsPath),
	)
	fmt.Fprintf(cmd.OutOrStdout(),
		"[evaluate] 完成: %d 条裁决 → %s (+ %s + %s)\n",
		len(decisions), csvPath, jsonlPath, redFlagsPath)
	return nil
}

// writeDecisionsCSV 用 report.CSVColumns 顺序写决策 CSV。
func writeDecisionsCSV(path string, records []model.DispenseRecord, decisions []model.Decision) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if err := w.Write(report.CSVColumns); err != nil {
		return err
	}
	for i, d := range decisions {
		rec := records[i]
		row := []string{
			rec.RecordID,
			string(rec.DrugCode),
			rec.DispensedAt.UTC().Format(time.RFC3339),
			string(d.Path),
			string(d.RiskLevel),
			d.ReasonZh,
			joinRuleVersions(d.RuleVersions),
			joinRuleSources(d.MissingSources),
			strconv.Itoa(i + 1),
		}
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// writeDecisionsJSONL 写哈希链 JSONL：调用 trace.Append 逐行写，
// prev_hash/curr_hash 由 trace 包负责。
func writeDecisionsJSONL(path string, decisions []model.Decision, useSM3 bool) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	prev := trace.GenesisPrevHash()
	flag := trace.UseSM3Flag(useSM3)
	for i, d := range decisions {
		dispensed := time.Unix(int64(i), 0).UTC() // deterministic fixed clock
		tl := trace.TraceLine{
			RecordID:    recordIDForDecision(d, i),
			DrugCode:    drugCodeForDecision(d),
			DispensedAt: dispensed,
			Decision:    d,
		}
		_, newHash, err := trace.Append(f, tl, prev, flag)
		if err != nil {
			return err
		}
		prev = newHash
	}
	return nil
}

// writeDecisionsJSON 写无哈希链的纯 JSON 数组（format=json 模式）。
func writeDecisionsJSON(path string, decisions []model.Decision) error {
	type jsonRow struct {
		RecordID    string            `json:"record_id"`
		Path        string            `json:"path"`
		RiskLevel   string            `json:"risk_level"`
		ReasonZh    string            `json:"reason_zh"`
		RuleVersions []string         `json:"rule_versions"`
	}
	rows := make([]jsonRow, 0, len(decisions))
	for i, d := range decisions {
		versions := make([]string, 0, len(d.RuleVersions))
		for _, v := range d.RuleVersions {
			versions = append(versions, string(v))
		}
		rows = append(rows, jsonRow{
			RecordID: recordIDForDecision(d, i),
			Path:     string(d.Path),
			RiskLevel: string(d.RiskLevel),
			ReasonZh:  d.ReasonZh,
			RuleVersions: versions,
		})
	}
	return writeJSONFile(path, rows)
}

// writeRedFlagsCSV 过滤 risk=yellow|red 写单独 CSV。
func writeRedFlagsCSV(path string, decisions []model.Decision) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if err := w.Write(report.CSVColumns); err != nil {
		return err
	}
	idx := 0
	for _, d := range decisions {
		if d.RiskLevel != model.RiskYellow && d.RiskLevel != model.RiskRed {
			continue
		}
		idx++
		row := []string{
			recordIDForDecision(d, idx),
			string(drugCodeForDecision(d)),
			time.Unix(int64(idx), 0).UTC().Format(time.RFC3339),
			string(d.Path),
			string(d.RiskLevel),
			d.ReasonZh,
			joinRuleVersions(d.RuleVersions),
			joinRuleSources(d.MissingSources),
			strconv.Itoa(idx),
		}
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// recordIDForDecision 优先用 Decision.SourceFieldTrace 里的 record_id；
// 兜底 = "<EXAMPLE_R_" + 序号。
func recordIDForDecision(d model.Decision, idx int) string {
	for _, t := range d.SourceFieldTrace {
		if t.Field == "record_id" {
			return t.Value
		}
	}
	return fmt.Sprintf("<EXAMPLE_R_%04d>", idx)
}

// drugCodeForDecision 兜底从 SourceFieldTrace 找 drug_code。
func drugCodeForDecision(d model.Decision) model.DrugCode {
	for _, t := range d.SourceFieldTrace {
		if t.Field == "drug_code" {
			return model.DrugCode(t.Value)
		}
	}
	return "<EXAMPLE_DRUG_UNKNOWN>"
}

// printDryRunSummary 打印 dry-run 摘要到 stdout（不进日志文件）。
func printDryRunSummary(cfg *config.Config, sources model.SourcesResult, missing []model.RuleSource, cm *align.CodeMap, lg *logger.Logger) {
	fmt.Println("==== evaluate dry-run 摘要 ====")
	fmt.Println("config 路径:", evalCfgPath)
	fmt.Println("dispenses 路径:", evalDispPath)
	fmt.Println("输出目录:", evalOutDir)
	fmt.Println("SM3:", evalSM3)
	fmt.Println()
	fmt.Println("4 源规则统计:")
	fmt.Printf("  national:          %d 条 (version=%s)\n", len(sources.National), versionOrDash(sources.National, model.SourceNational))
	fmt.Printf("  provincial:        %d 条 (version=%s)\n", len(sources.Provincial), versionOrDash(sources.Provincial, model.SourceProvincial))
	fmt.Printf("  hospital_formulary:%d 条 (version=%s)\n", len(sources.HospitalFormulary), versionOrDash(sources.HospitalFormulary, model.SourceHospitalFormulary))
	fmt.Printf("  antibiotic:        %d 条 (version=%s)\n", len(sources.Antibiotic), versionOrDash(sources.Antibiotic, model.SourceAntibiotic))
	if len(missing) > 0 {
		fmt.Println("缺源:", strings.Join(sourceNames(missing), ","))
	}
	fmt.Println()
	fmt.Printf("code_map 条目: %d (internal) / %d (national)\n",
		countMapEntries(cm, "internal"), countMapEntries(cm, "national"))
	fmt.Println("priority 顺序:", prioritySummary(cfg))
	fmt.Println()
	lg.Info("dry-run 摘要已打印")
}

func versionOrDash(m map[model.DrugCode]model.Rule, _ model.RuleSource) string {
	for _, r := range m {
		if string(r.Version) != "" {
			return string(r.Version)
		}
	}
	return "-"
}

func sourceNames(ss []model.RuleSource) []string {
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		out = append(out, string(s))
	}
	return out
}

func mergeMissing(a, b []model.RuleSource) []model.RuleSource {
	seen := map[model.RuleSource]bool{}
	out := make([]model.RuleSource, 0, len(a)+len(b))
	for _, s := range a {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range b {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func countMapEntries(cm *align.CodeMap, _ string) int {
	if cm == nil {
		return 0
	}
	return len(cm.ByInternal)
}

func prioritySummary(cfg *config.Config) string {
	parts := make([]string, 0, len(cfg.Priority.Order))
	for _, s := range cfg.Priority.Order {
		parts = append(parts, string(s))
	}
	return strings.Join(parts, " > ")
}

func joinRuleVersions(vs []model.RuleVersion) string {
	if len(vs) == 0 {
		return ""
	}
	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = string(v)
	}
	return strings.Join(parts, "|")
}

func joinRuleSources(ss []model.RuleSource) string {
	if len(ss) == 0 {
		return ""
	}
	parts := make([]string, len(ss))
	for i, s := range ss {
		parts[i] = string(s)
	}
	return strings.Join(parts, "|")
}
