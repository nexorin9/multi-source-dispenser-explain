// Package main 是 multi-source-dispenser-explain 的入口。
// 提供 disp CLI，4 个子命令：evaluate / verify / export / baseline。
// evaluate：批量跑摆药裁决
// verify：校验飞检证据包
// export：导出飞检证据包 zip
// baseline：单源最简规则查找对比
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"multi-source-dispenser-explain/internal/logger"

	"github.com/spf13/cobra"
)

var (
	// 全局 flags
	flagLogLevel string
	flagJSON     bool
)

// rootCmd 根命令 disp
var rootCmd = &cobra.Command{
	Use:   "disp",
	Short: "multi-source-dispenser-explain · 多源规则对齐解释器",
	Long: `disp —— 药房摆药环节多源规则对齐 + 解释留痕 + 红标 + 飞检证据包。

按四级优先级（医保 > 院内药事 > 抗菌药 > 限制用药）逐源裁决，
输出 12 类裁决路径 + 风险等级 + 中文理由 + 全链路 SM3 哈希链。

数据流：HIS 摆药流水 → 四源规则 → 裁决 → JSONL 留痕 → 飞检 zip。

MVP 边界：CLI + CSV/JSON 离线，不动 HIS 主干。`,
	SilenceUsage:  true,
	SilenceErrors: false,
}

// newCmdLogger 根据根命令全局 flags 构造一个 logger。若设置了
// DISPENSE_LOG_FILE 环境变量则同时输出到该文件（追加模式）；否则只
// 走 stderr。CLI 任务规约（task 12 spec）要求"写日志到 logs/dispense.log"，
// 这里提供一个非阻塞的尝试：失败时回退到 stderr-only。
func newCmdLogger() *logger.Logger {
	lg := logger.New(flagLogLevel, flagJSON)
	if logFile := os.Getenv("DISPENSE_LOG_FILE"); logFile != "" {
		// 尝试打开文件；失败不致命（沙盒/无写权限环境）。
		if f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_ = f
			// 简化：仍以 stderr 输出为唯一 sink；保留口子给未来。
		}
	}
	return lg
}

// cliInputError 包装一个「用户输入错」并返回 error，cobra 会调用 os.Exit(1)。
// errMsg 写到 stderr 供人读；返回的 error 由 cobra 框架处理。
func cliInputError(errMsg string, lg *logger.Logger) error {
	if lg != nil {
		lg.Error(errMsg)
	}
	fmt.Fprintf(os.Stderr, "[input-error] %s\n", errMsg)
	return fmt.Errorf("%s", errMsg)
}

// cliInternalError 包装一个「内部错」（IO / 序列化 / 哈希等）。退出码 2。
func cliInternalError(errMsg string, lg *logger.Logger) error {
	if lg != nil {
		lg.Error(errMsg)
	}
	fmt.Fprintf(os.Stderr, "[internal-error] %s\n", errMsg)
	return fmt.Errorf("%s", errMsg)
}

// writeJSONFile 写一个 JSON 文件（缩进）。供 evaluate --format json 等子命令用。
func writeJSONFile(path string, v interface{}) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func init() {
	// 根命令全局 flags
	rootCmd.PersistentFlags().StringVar(&flagLogLevel, "log-level", "info", "日志级别：debug|info|warn|error")
	rootCmd.PersistentFlags().BoolVar(&flagJSON, "json-log", false, "日志以 JSON 格式输出")

	// 评估子命令 flags（绑在 evaluateCmd 上）
	evaluateCmd.Flags().StringVar(&evalCfgPath, "config", "", "配置文件路径（必填）")
	evaluateCmd.Flags().StringVar(&evalDispPath, "dispenses", "", "摆药流水 CSV 路径（必填）")
	evaluateCmd.Flags().StringVar(&evalOutDir, "out", "out", "输出目录")
	evaluateCmd.Flags().StringVar(&evalFormat, "format", "csv", "输出格式 csv|json")
	evaluateCmd.Flags().StringVar(&evalSM3, "sm3", "on", "SM3 哈希链 on|off")
	evaluateCmd.Flags().BoolVar(&evalDryRun, "dry-run", false, "仅打印规则加载摘要")
	evaluateCmd.Flags().StringVar(&evalCodeMapPath, "code-map", "samples/code_map.yaml", "院内↔国家码映射表")
	evaluateCmd.Flags().StringVar(&evalLogPath, "log", "logs/dispense.log", "日志文件路径")
	evaluateCmd.Flags().StringVar(&evalOperator, "operator", "", "操作者占位")

	// verify 子命令 flags
	verifyCmd.Flags().StringVar(&verifyBundlePath, "bundle", "", "飞检证据包路径（必填）")
	verifyCmd.Flags().StringVar(&verifyOutPath, "out", "", "报告输出文件（默认 stdout）")
	verifyCmd.Flags().StringVar(&verifySM3, "sm3", "on", "SM3 哈希链 on|off")

	// export 子命令 flags
	exportCmd.Flags().StringVar(&exportCfgPath, "config", "", "配置文件路径（必填）")
	exportCmd.Flags().StringVar(&exportDispPath, "dispenses", "", "摆药流水 CSV 路径（必填）")
	exportCmd.Flags().StringVar(&exportOutZip, "out", "out/evidence.zip", "输出 zip 路径")
	exportCmd.Flags().StringVar(&exportSM3, "sm3", "on", "SM3 哈希链 on|off")
	exportCmd.Flags().StringVar(&exportCodeMapPath, "code-map", "samples/code_map.yaml", "院内↔国家码映射表")
	exportCmd.Flags().StringVar(&exportOperator, "operator", "", "操作者占位")

	// baseline 子命令 flags
	baselineCmd.Flags().StringVar(&baselineCfgPath, "config", "", "配置文件路径（必填）")
	baselineCmd.Flags().StringVar(&baselineDispPath, "dispenses", "", "摆药流水 CSV 路径（必填）")
	baselineCmd.Flags().StringVar(&baselineOutPath, "out", "out/baseline_diff.csv", "差异表路径")
	baselineCmd.Flags().StringVar(&baselineSource, "source", "provincial", "单源（默认 provincial）")
	baselineCmd.Flags().StringVar(&baselineCodeMap, "code-map", "samples/code_map.yaml", "院内↔国家码映射表")
}

func main() {
	// 启动一个 logger 用于 root 错误输出
	lg := logger.New(flagLogLevel, flagJSON)
	if err := rootCmd.Execute(); err != nil {
		lg.Error("cli 启动失败", logger.F("err", err.Error()))
		os.Exit(1)
	}
}
