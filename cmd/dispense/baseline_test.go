// Package main — baseline_test.go：baseline 子命令端到端测试。
//
// 覆盖场景：
//  1. happy path：4 源 + 4 条 dispenses → baseline_diff.csv 至少 4 行
//  2. --source 非法值 → 错误
//  3. --config 缺失 → 错误
//  4. 验证 diff 表中包含 path_changed 列
package main

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBaseline_HappyPath(t *testing.T) {
	resetCLIFlags(t)
	_, paths := writeAllFixtures(t)
	out := filepath.Join(filepath.Dir(paths["config"]), "baseline_diff.csv")
	rootCmd.SetArgs([]string{
		"baseline",
		"--config", paths["config"],
		"--dispenses", paths["dispense"],
		"--out", out,
		"--code-map", paths["code_map"],
		"--source", "provincial",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("baseline 失败: %v", err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatalf("打开 diff csv 失败: %v", err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("read csv 失败: %v", err)
	}
	if got, want := len(rows), 5; got != want { // 1 header + 4 data
		t.Errorf("diff csv 行数 = %d, want %d", got, want)
	}
	// 检查 header
	wantHeader := "record_id,drug_code,evaluate_path,baseline_path,path_changed"
	headerStr := strings.Join(rows[0], ",")
	if !strings.HasPrefix(headerStr, wantHeader) {
		t.Errorf("diff csv header = %q, 期望以 %q 开头", headerStr, wantHeader)
	}
}

func TestBaseline_BadSource(t *testing.T) {
	resetCLIFlags(t)
	_, paths := writeAllFixtures(t)
	rootCmd.SetArgs([]string{
		"baseline",
		"--config", paths["config"],
		"--dispenses", paths["dispense"],
		"--source", "ghost_source",
		"--code-map", paths["code_map"],
	})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatalf("期望 --source=ghost_source 时返回错误，实际 nil")
	}
	if !strings.Contains(err.Error(), "source") {
		t.Errorf("期望错误信息含 'source'，got %q", err.Error())
	}
}

func TestBaseline_MissingConfig(t *testing.T) {
	resetCLIFlags(t)
	_, paths := writeAllFixtures(t)
	rootCmd.SetArgs([]string{
		"baseline",
		"--dispenses", paths["dispense"],
	})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatalf("期望 baseline 缺 --config 时返回错误，实际 nil")
	}
	if !strings.Contains(err.Error(), "config") {
		t.Errorf("期望错误信息含 'config'，got %q", err.Error())
	}
}
