// Package main — export.go：M7 CLI 的 export 子命令实装。
//
// 行为契约（task 12 spec）：
//  1. 跑 evaluate 完整装配（config + sources + code map + dispenses）；
//  2. 把四源原 YAML 拼入 zip（rules/{source}.yaml）；
//  3. 调用 report.Build 拼出飞检证据包 zip（含 decisions.csv /
//     decisions.jsonl / red_flags.csv / rules/* / checksums.txt / README.txt）；
//  4. 写 out/<zip 名>；默认 out/evidence.zip。
//
// 退出码：0 成功 / 1 输入错 / 2 内部错（IO / 序列化）。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	rootCmd.AddCommand(exportCmd)
}

var (
	exportCfgPath     string
	exportDispPath    string
	exportOutZip      string
	exportSM3         string
	exportCodeMapPath string
	exportOperator    string
)

var exportCmd = &cobra.Command{
	Use:   "export",
	Short: "拼飞检证据包 zip",
	Long: `export —— 拼 out/evidence.zip：decisions.csv + decisions.jsonl + red_flags.csv + rules/{四源 yaml} + checksums.txt + README.txt。

参数：
  --config <yaml>      配置文件路径（必填）
  --dispenses <csv>    摆药流水 CSV 路径（必填）
  --out <zip>          输出 zip 路径（默认 out/evidence.zip）
  --sm3 on|off         哈希算法（默认 on；off 走 SHA-256）
  --code-map <yaml>    院内↔国家码映射表（默认 samples/code_map.yaml）
  --operator <name>    操作者占位（写入 README.txt）`,
	Args: cobra.NoArgs,
	RunE: runExport,
}

func runExport(cmd *cobra.Command, _ []string) error {
	lg := newCmdLogger()
	if exportCfgPath == "" {
		return cliInputError("--config 必填", lg)
	}
	if exportDispPath == "" {
		return cliInputError("--dispenses 必填", lg)
	}
	if exportOutZip == "" {
		exportOutZip = filepath.Join("out", "evidence.zip")
	}
	useSM3 := true
	switch strings.ToLower(exportSM3) {
	case "":
		useSM3 = true
	case "on", "true", "1":
		useSM3 = true
	case "off", "false", "0":
		useSM3 = false
	default:
		return cliInputError(fmt.Sprintf("--sm3 必须是 on|off，got %q", exportSM3), lg)
	}
	if exportCodeMapPath == "" {
		exportCodeMapPath = "samples/code_map.yaml"
	}

	// 1) 装配（与 evaluate 共享；这里是简化的内部副本，避免暴露多余 helper）
	cfg, sourcesResult, cm, err := assembleForExport(lg)
	if err != nil {
		return err
	}
	// 2) 解析 dispenses
	records, parseErrs, err := ParseDispenseFile(exportDispPath)
	if err != nil {
		return cliInputError(fmt.Sprintf("解析 dispenses CSV 失败: %v", err), lg)
	}
	for _, pe := range parseErrs {
		lg.Warn("dispense 行解析失败，已跳过", logger.F("err", pe))
	}
	if len(records) == 0 {
		return cliInputError("dispenses CSV 解析后零行有效记录", lg)
	}
	// 3) Evaluate
	renderer := explain.NewRenderer()
	decisions := make([]model.Decision, 0, len(records))
	for _, rec := range records {
		dec := align.Evaluate(rec, sourcesResult, cm)
		dec.RiskLevel, _ = risk.ScoreDecision(dec)
		dec.ReasonZh = renderer.Render(dec)
		decisions = append(decisions, dec)
	}
	// 4) 转 TraceLine 列表（用 trace 维护哈希链）
	lines := make([]trace.TraceLine, 0, len(decisions))
	prev := trace.GenesisPrevHash()
	flag := trace.UseSM3Flag(useSM3)
	tmpBuf := newTraceLineBuf()
	for i, d := range decisions {
		dispensed := time.Unix(int64(i), 0).UTC()
		tl := trace.TraceLine{
			RecordID:    recordIDForDecision(d, i),
			DrugCode:    drugCodeForDecision(d),
			DispensedAt: dispensed,
			Decision:    d,
		}
		newLine, newHash, err := trace.Append(tmpBuf, tl, prev, flag)
		if err != nil {
			return cliInternalError(fmt.Sprintf("trace.Append 失败: %v", err), lg)
		}
		prev = newHash
		// trace.Append 是按值传 TraceLine，原 tl 不会被改写；
		// 这里从 newLine (含 \n) 反向 unmarshal 出 prev/curr 已填好的版本，
		// 才能让 report.Build 序列化 decisions.jsonl 时哈希链对齐。
		trimmed := newLine
		if len(trimmed) > 0 && trimmed[len(trimmed)-1] == '\n' {
			trimmed = trimmed[:len(trimmed)-1]
		}
		var filled trace.TraceLine
		if err := json.Unmarshal(trimmed, &filled); err != nil {
			return cliInternalError(fmt.Sprintf("trace line unmarshal 失败: %v", err), lg)
		}
		lines = append(lines, filled)
	}
	// 5) 装载 rules/*.yaml
	rules := map[model.RuleSource][]byte{}
	for src, p := range map[model.RuleSource]string{
		model.SourceNational:          cfg.Sources.National,
		model.SourceProvincial:        cfg.Sources.Provincial,
		model.SourceHospitalFormulary: cfg.Sources.HospitalFormulary,
		model.SourceAntibiotic:        cfg.Sources.Antibiotic,
	} {
		if p == "" {
			continue
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			lg.Warn("读取规则 yaml 失败，跳过该源", logger.F("src", src), logger.F("err", rerr))
			continue
		}
		rules[src] = data
	}
	// 6) 拼 zip
	bb, err := report.Build(report.Bundle{
		Decisions:   lines,
		Rules:       rules,
		Operator:    exportOperator,
		GeneratedAt: time.Now().UTC(),
	})
	if err != nil {
		return cliInternalError(fmt.Sprintf("拼 evidence.zip 失败: %v", err), lg)
	}
	if err := os.MkdirAll(filepath.Dir(exportOutZip), 0o755); err != nil {
		return cliInternalError(fmt.Sprintf("创建目录失败: %v", err), lg)
	}
	if err := os.WriteFile(exportOutZip, bb.ZipBytes, 0o644); err != nil {
		return cliInternalError(fmt.Sprintf("写 zip 失败: %v", err), lg)
	}
	lg.Info("飞检证据包已生成",
		logger.F("path", exportOutZip),
		logger.F("size_bytes", len(bb.ZipBytes)),
		logger.F("attachments", len(bb.Checksums)),
	)
	fmt.Fprintf(cmd.OutOrStdout(),
		"[export] 飞检证据包已生成: %s (%d 字节, %d 附件)\n",
		exportOutZip, len(bb.ZipBytes), len(bb.Checksums))
	return nil
}

// assembleForExport 装配 config + sources + code map 供 export 共用。
func assembleForExport(lg *logger.Logger) (*config.Config, model.SourcesResult, *align.CodeMap, error) {
	cfg, err := config.Load(exportCfgPath)
	if err != nil {
		return nil, model.SourcesResult{}, nil, cliInputError(fmt.Sprintf("加载 config 失败: %v", err), lg)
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
		return nil, model.SourcesResult{}, nil, cliInputError(fmt.Sprintf("%d 源规则加载失败", len(loadErrs)), lg)
	}
	allMissing := mergeMissing(cfg.MissingSources(), sourcesResult.Missing)
	sourcesResult.Missing = allMissing
	cm, err := align.Load(exportCodeMapPath)
	if err != nil {
		lg.Warn("code_map.yaml 加载失败，继续以原码裁决", logger.F("err", err.Error()))
		cm = align.NewCodeMap()
	}
	return cfg, sourcesResult, cm, nil
}

// newTraceLineBuf 给 trace.Append 一个临时 io.Writer（不写入文件，只为
// 让 trace 算出 curr_hash 并填回 TraceLine 字段）。
func newTraceLineBuf() *truncatingBuf {
	return &truncatingBuf{}
}

// truncatingBuf 是 trace.Append 用的临时 io.Writer，承接但不持久化内容。
type truncatingBuf struct{ data []byte }

func (b *truncatingBuf) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	return len(p), nil
}
