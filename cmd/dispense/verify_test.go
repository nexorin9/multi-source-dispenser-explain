// Package main — verify_test.go：verify 子命令端到端测试。
//
// 覆盖场景：
//  1. 缺 --bundle → 错误（input-error）
//  2. 路径不存在 → 错误（input-error）
//  3. 跑完 evaluate 后用 export 拼 zip，再用 verify 校验 → ok=true
//     （这个用例走完整链路，是端到端的 happy-path）
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"multi-source-dispenser-explain/internal/report"
)

func TestVerify_MissingBundle(t *testing.T) {
	resetCLIFlags(t)
	rootCmd.SetArgs([]string{"verify"})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatalf("期望 verify 缺 --bundle 时返回错误，实际 nil")
	}
	if !strings.Contains(err.Error(), "bundle") {
		t.Errorf("期望错误信息含 'bundle'，got %q", err.Error())
	}
}

func TestVerify_NonexistentBundle(t *testing.T) {
	resetCLIFlags(t)
	rootCmd.SetArgs([]string{"verify", "--bundle", "/tmp/__nonexistent_dispense_test__.zip"})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatalf("期望 verify 不存在路径时返回错误，实际 nil")
	}
	if !strings.Contains(err.Error(), "飞检证据包") &&
		!strings.Contains(err.Error(), "不可访问") &&
		!strings.Contains(err.Error(), "no such file") {
		t.Errorf("期望错误信息含路径不可访问，got %q", err.Error())
	}
}

func TestVerify_EndToEnd(t *testing.T) {
	resetCLIFlags(t)
	dir, paths := writeAllFixtures(t)
	zipPath := filepath.Join(dir, "evidence.zip")

	// 1) 跑 export 拼出飞检证据包
	rootCmd.SetArgs([]string{
		"export",
		"--config", paths["config"],
		"--dispenses", paths["dispense"],
		"--out", zipPath,
		"--code-map", paths["code_map"],
		"--sm3", "off",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("export 失败: %v", err)
	}
	if _, err := os.Stat(zipPath); err != nil {
		t.Fatalf("evidence.zip 未生成: %v", err)
	}

	// 2) 跑 verify
	reportPath := filepath.Join(dir, "verify_report.json")
	rootCmd.SetArgs([]string{
		"verify",
		"--bundle", zipPath,
		"--out", reportPath,
		"--sm3", "off",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("verify 失败: %v", err)
	}
	// 3) 读报告断言 ok=true
	raw, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("读 verify_report.json 失败: %v", err)
	}
	var rep report.VerifyReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("unmarshal verify_report 失败: %v", err)
	}
	if !rep.OK {
		t.Errorf("期望 ok=true，got false (errors=%v warnings=%v)", rep.Errors, rep.Warnings)
	}
	if rep.AttachmentCount < 4 {
		t.Errorf("附件数 %d 偏少，期望 ≥4", rep.AttachmentCount)
	}
	if rep.ChainLineCount != 4 {
		t.Errorf("哈希链行数 = %d, want 4", rep.ChainLineCount)
	}
}
