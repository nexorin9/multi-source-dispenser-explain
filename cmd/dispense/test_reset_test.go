// Package main — test_reset_test.go：在每个测试用例前重置 cobra flag 全局变量。
//
// 原因：cobra 的 rootCmd.SetArgs 只重置 args，不重置 flags；多个测试
// 顺序跑时，flag var 会从上一个测试"漏"到下一个，导致例如
// TestBaseline_MissingConfig 看到上一个测试残留的 --source。
//
// 做法：所有子命令的 flag 集中在一个 reset 函数里归零（t.Cleanup）。
package main

import (
	"testing"
)

// resetCLIFlags 在测试开始前把全部 cobra 绑定的 flag var 归零；t.Cleanup
// 在测试结束后再归零一次（防止后续测试拿旧值）。用法：
//
//	resetCLIFlags(t)
//	rootCmd.SetArgs(...)
func resetCLIFlags(t *testing.T) {
	t.Helper()
	doReset := func() {
		// 根命令全局
		flagLogLevel = "info"
		flagJSON = false
		// evaluate
		evalCfgPath = ""
		evalDispPath = ""
		evalOutDir = ""
		evalFormat = ""
		evalSM3 = ""
		evalDryRun = false
		evalCodeMapPath = ""
		evalLogPath = ""
		evalOperator = ""
		// verify
		verifyBundlePath = ""
		verifyOutPath = ""
		verifySM3 = ""
		// export
		exportCfgPath = ""
		exportDispPath = ""
		exportOutZip = ""
		exportSM3 = ""
		exportCodeMapPath = ""
		exportOperator = ""
		// baseline
		baselineCfgPath = ""
		baselineDispPath = ""
		baselineOutPath = ""
		baselineSource = ""
		baselineCodeMap = ""
	}
	doReset()
	t.Cleanup(doReset)
}
