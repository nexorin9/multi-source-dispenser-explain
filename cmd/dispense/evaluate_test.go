// Package main — evaluate_test.go：evaluate 子命令端到端测试。
//
// 覆盖场景（task 12 spec 要求的 ≥3 端到端用例）：
//  1. 正常 evaluate 成功：4 源齐全 → 4 条裁决 + 3 个输出文件存在
//  2. dry-run：仅打印摘要，不写任何裁决文件
//  3. 错误参数：--config 缺失 → 退出码 1（cliInputError 路径）
//  4. CSV 列缺失：bad header → 退出码 1
package main

import (
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEvaluate_HappyPath 4 源齐全 → 4 条裁决 + 3 个文件存在
func TestEvaluate_HappyPath(t *testing.T) {
	resetCLIFlags(t)
	_, paths := writeAllFixtures(t)

	// 通过执行 cobra root 来跑 evaluate；写到一个临时 outDir
	outDir := filepath.Join(filepath.Dir(paths["config"]), "out_happy")
	rootCmd.SetArgs([]string{
		"evaluate",
		"--config", paths["config"],
		"--dispenses", paths["dispense"],
		"--out", outDir,
		"--code-map", paths["code_map"],
		"--sm3", "off", // 关闭 SM3 避免外部依赖差异；SHA-256 也走完整链路
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("evaluate happy-path 失败: %v", err)
	}
	// 验证 3 个文件
	for _, name := range []string{"decisions.csv", "decisions.jsonl", "red_flags.csv"} {
		p := filepath.Join(outDir, name)
		if _, err := os.Stat(p); err != nil {
			t.Errorf("期望文件 %s 存在: %v", p, err)
		}
	}
	// 验证 csv 至少 4 行（1 header + 4 data）
	f, err := os.Open(filepath.Join(outDir, "decisions.csv"))
	if err != nil {
		t.Fatalf("打开 decisions.csv 失败: %v", err)
	}
	defer f.Close()
	r := csv.NewReader(f)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatalf("read csv 失败: %v", err)
	}
	if got, want := len(rows), 5; got != want {
		t.Errorf("decisions.csv 行数 = %d, want %d", got, want)
	}
	// 验证 jsonl 至少 4 行 + 哈希链字段都填了
	jsonlData, err := os.ReadFile(filepath.Join(outDir, "decisions.jsonl"))
	if err != nil {
		t.Fatalf("read jsonl 失败: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(jsonlData), "\n"), "\n")
	if got, want := len(lines), 4; got != want {
		t.Errorf("decisions.jsonl 行数 = %d, want %d", got, want)
	}
	for i, line := range lines {
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Errorf("jsonl line %d unmarshal 失败: %v", i, err)
			continue
		}
		if _, ok := obj["prev_hash"]; !ok {
			t.Errorf("jsonl line %d 缺 prev_hash 字段", i)
		}
		if _, ok := obj["curr_hash"]; !ok {
			t.Errorf("jsonl line %d 缺 curr_hash 字段", i)
		}
	}
}

// TestEvaluate_DryRun 不写裁决文件；仅打印摘要
func TestEvaluate_DryRun(t *testing.T) {
	resetCLIFlags(t)
	_, paths := writeAllFixtures(t)

	outDir := filepath.Join(filepath.Dir(paths["config"]), "out_dry")
	rootCmd.SetArgs([]string{
		"evaluate",
		"--config", paths["config"],
		"--dispenses", paths["dispense"],
		"--out", outDir,
		"--code-map", paths["code_map"],
		"--dry-run",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("evaluate dry-run 失败: %v", err)
	}
	// 验证 outDir 不存在
	if _, err := os.Stat(outDir); err == nil {
		t.Errorf("dry-run 模式不应创建 %s", outDir)
	}
}

// TestEvaluate_MissingConfig 错误参数 → 退出码 1
func TestEvaluate_MissingConfig(t *testing.T) {
	resetCLIFlags(t)
	_, paths := writeAllFixtures(t)

	// cobra 默认会在 error 时调用 os.Exit(1)，但 Go test 会把 process
	// exit 视为失败。这里用 rootCmd.SilenceUsage + 捕获 stderr 不太现实，
	// 改为：通过 SetOut/SetErr 后检查 stderr 写入 + rootCmd 自身未 panic。
	// 实际测试中用 executeFunc 替换 main() 路径——但本项目 cobra.RunE
	// 是 return error；cobra 不会 panic。我们直接断言 err != nil。
	rootCmd.SetArgs([]string{
		"evaluate",
		"--dispenses", paths["dispense"], // 故意省略 --config
	})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatalf("期望 evaluate 缺少 --config 时返回错误，实际 nil")
	}
	if !strings.Contains(err.Error(), "config") {
		t.Errorf("期望错误信息含 'config'，got %q", err.Error())
	}
}

// TestEvaluate_BadDispenseHeader CSV header 缺列 → 退出码 1
func TestEvaluate_BadDispenseHeader(t *testing.T) {
	resetCLIFlags(t)
	dir, paths := writeAllFixtures(t)
	// 覆盖一份 header 不全的 dispenses.csv
	badCSV := "record_id,drug_code\n<EXAMPLE_R_BAD_001>,<EXAMPLE_DRUG_001>\n"
	badPath := filepath.Join(dir, "bad_dispenses.csv")
	if err := os.WriteFile(badPath, []byte(badCSV), 0o644); err != nil {
		t.Fatalf("写 bad dispenses 失败: %v", err)
	}
	rootCmd.SetArgs([]string{
		"evaluate",
		"--config", paths["config"],
		"--dispenses", badPath,
		"--code-map", paths["code_map"],
	})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatalf("期望 evaluate 缺列时返回错误，实际 nil")
	}
	if !strings.Contains(err.Error(), "missing required column") &&
		!strings.Contains(err.Error(), "必填") {
		t.Errorf("期望错误信息含 'missing required column' 或 '必填'，got %q", err.Error())
	}
}
