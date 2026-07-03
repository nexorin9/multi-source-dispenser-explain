// Package main — verify.go：M7 CLI 的 verify 子命令实装。
//
// 行为契约（task 12 spec）：
//  1. 读 zip 飞检证据包（必填 --bundle）；
//  2. 调用 report.Verify 重算 SHA-256 + 重算 SM3 哈希链 + 报告对齐；
//  3. --sm3 on|off 决定哈希算法（默认 on）；
//  4. --out <file> 指定报告输出文件（默认 stdout）；
//  5. 退出码：0 报告 ok=true / 1 输入错（zip 路径不存在/不可读） / 2 内部错（IO/序列化）。
//     校验**失败**不退出 1（这是 verify 的核心功能：报告"不一致"），而是退出 0 +
//     报告中 ok=false，便于 CI / 飞检脚本抓取报告后判断。
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"multi-source-dispenser-explain/internal/logger"
	"multi-source-dispenser-explain/internal/report"
)

func init() {
	rootCmd.AddCommand(verifyCmd)
}

var (
	verifyBundlePath string
	verifyOutPath    string
	verifySM3        string
)

var verifyCmd = &cobra.Command{
	Use:   "verify",
	Short: "校验飞检证据包 zip",
	Long: `verify —— 读 zip 包，校验 SHA-256 + 重算 SM3 哈希链 + 校验规则版本号与 config 一致，输出 verify_report.json。

参数：
  --bundle <zip>       飞检证据包路径（必填）
  --out <file>         报告输出路径（默认 stdout）
  --sm3 on|off         哈希算法（默认 on；off 走 SHA-256）`,
	Args: cobra.NoArgs,
	RunE: runVerify,
}

func runVerify(cmd *cobra.Command, _ []string) error {
	lg := newCmdLogger()
	if verifyBundlePath == "" {
		return cliInputError("--bundle 必填", lg)
	}
	if _, err := os.Stat(verifyBundlePath); err != nil {
		return cliInputError(fmt.Sprintf("飞检证据包不可访问: %v", err), lg)
	}
	useSM3 := true
	switch strings.ToLower(verifySM3) {
	case "":
		useSM3 = true
	case "on", "true", "1":
		useSM3 = true
	case "off", "false", "0":
		useSM3 = false
	default:
		return cliInputError(fmt.Sprintf("--sm3 必须是 on|off，got %q", verifySM3), lg)
	}
	rep, err := report.Verify(verifyBundlePath, report.VerifyOptions{UseSM3: useSM3})
	if err != nil {
		return cliInternalError(fmt.Sprintf("verify 失败: %v", err), lg)
	}
	body, err := report.VerifyReportJSON(rep)
	if err != nil {
		return cliInternalError(fmt.Sprintf("序列化 verify_report 失败: %v", err), lg)
	}
	if verifyOutPath != "" {
		if err := os.WriteFile(verifyOutPath, body, 0o644); err != nil {
			return cliInternalError(fmt.Sprintf("写报告文件失败: %v", err), lg)
		}
		fmt.Fprintf(cmd.OutOrStdout(),
			"[verify] 报告已写入 %s (ok=%t, errors=%d, warnings=%d)\n",
			verifyOutPath, rep.OK, len(rep.Errors), len(rep.Warnings))
	} else {
		fmt.Fprintln(cmd.OutOrStdout(), string(body))
	}
	lg.Info("verify 完成",
		logger.F("bundle", verifyBundlePath),
		logger.F("ok", rep.OK),
		logger.F("attachment_count", rep.AttachmentCount),
		logger.F("chain_line_count", rep.ChainLineCount),
		logger.F("errors", len(rep.Errors)),
		logger.F("warnings", len(rep.Warnings)),
	)
	return nil
}
