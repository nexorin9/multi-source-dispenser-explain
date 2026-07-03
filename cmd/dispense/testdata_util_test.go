// Package main — testdata_util_test.go：M7 CLI 测试共享的临时文件 / 配置 /
// 摆药数据生成器。
//
// 编译时仅当 *_test.go 引用才进入二进制，不影响主程序。
//
// 目标：让 evaluate_test.go / verify_test.go / baseline_test.go 共享
// 同一套 fixture，避免每个测试文件都重新写一份临时 YAML / CSV。
package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeTempDir 创建临时目录；t.Cleanup 自动清理。
func writeTempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "dispense-cli-test-*")
	if err != nil {
		t.Fatalf("MkdirTemp 失败: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

// writeTempFile 把内容写到临时目录下的给定相对路径。
func writeTempFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("MkdirAll %s 失败: %v", filepath.Dir(full), err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile %s 失败: %v", full, err)
	}
	return full
}

// minimalConfigYAML 是一份最简 config.yaml 模板，4 源路径按测试需要替换。
const minimalConfigYAML = `sources:
  national:            %s
  provincial:          %s
  hospital_formulary:  %s
  antibiotic:          %s
priority:
  order:
    - national
    - hospital_formulary
    - antibiotic
    - provincial
fallback_on_missing: true
sm3_enabled: true
log_level: info
json_log: false
`

// writeMinimalConfig 把 4 源 yaml 路径拼成 config.yaml。
func writeMinimalConfig(t *testing.T, dir, nat, prov, hosp, anti string) string {
	t.Helper()
	body := minimalConfigYAML
	body = replaceAll(body, "%s", nat, 1)
	body = replaceAll(body, "%s", prov, 2)
	body = replaceAll(body, "%s", hosp, 3)
	body = replaceAll(body, "%s", anti, 4)
	return writeTempFile(t, dir, "config.yaml", body)
}

// replaceAll 简单 s/N/N 计数器（不引 strings.ReplaceN，因为要按出现顺序）。
func replaceAll(s, old, new string, n int) string {
	if n <= 0 {
		return s
	}
	out := []byte(s)
	ob := []byte(old)
	nb := []byte(new)
	count := 0
	for i := 0; i < len(out); {
		if count >= n {
			break
		}
		if i+len(ob) <= len(out) && string(out[i:i+len(ob)]) == old {
			out = append(out[:i], append(nb, out[i+len(ob):]...)...)
			count++
			i += len(nb)
			continue
		}
		i++
	}
	return string(out)
}

// sampleRuleYAML 是一份脱敏合成规则；测试用例共享。
const sampleRuleYAML = `# 测试 fixture
version: "v2024.1"
last_updated: "2024-01-15T00:00:00Z"
rules:
  - drug_code: "<EXAMPLE_DRUG_001>"
    drug_name: "<EXAMPLE_AMPLEX_A>"
    reimburse_class: "甲类"
    hospital_level: "不限"
    indication_limit: []
    specialty_limit: []
  - drug_code: "<EXAMPLE_DRUG_002>"
    drug_name: "<EXAMPLE_AMPLEX_B>"
    reimburse_class: "乙类"
    hospital_level: "二级及以上"
    indication_limit: ["<EXAMPLE_INDICATION_001>"]
    specialty_limit: []
  - drug_code: "<EXAMPLE_DRUG_003>"
    drug_name: "<EXAMPLE_AMPLEX_C>"
    reimburse_class: "乙类"
    hospital_level: "不限"
    indication_limit: []
    specialty_limit: ["<EXAMPLE_SPECIALTY_001>"]
  - drug_code: "<EXAMPLE_DRUG_004>"
    drug_name: "<EXAMPLE_AMPLEX_D>"
    reimburse_class: "自费"
    hospital_level: "三级"
    indication_limit: []
    specialty_limit: []
`

// sampleCodeMapYAML 是 code_map 的最小 fixture。
const sampleCodeMapYAML = `- internal: "<EXAMPLE_DRUG_001>"
  national: "<EXAMPLE_NATIONAL_A01>"
  description: "test A"
- internal: "<EXAMPLE_DRUG_002>"
  national: "<EXAMPLE_NATIONAL_B02>"
  description: "test B"
- internal: "<EXAMPLE_DRUG_003>"
  national: "<EXAMPLE_NATIONAL_C03>"
  description: "test C"
- internal: "<EXAMPLE_DRUG_004>"
  national: "<EXAMPLE_NATIONAL_D04>"
  description: "test D"
`

// sampleDispenseCSV 是 4 条摆药记录（与上面 4 个 drug_code 对齐）。
const sampleDispenseCSV = `record_id,patient_id,drug_code,qty,ordering_dept,dispensed_at,patient_level,indication
<EXAMPLE_R_001>,<EXAMPLE_P_001>,<EXAMPLE_DRUG_001>,1,内科,2024-01-15T09:30:00Z,三级,高血压病
<EXAMPLE_R_002>,<EXAMPLE_P_002>,<EXAMPLE_DRUG_002>,2,内科,2024-01-15T09:35:00Z,二级,糖尿病
<EXAMPLE_R_003>,<EXAMPLE_P_003>,<EXAMPLE_DRUG_003>,1,感染科,2024-01-15T09:40:00Z,三级,
<EXAMPLE_R_004>,<EXAMPLE_P_004>,<EXAMPLE_DRUG_004>,1,内科,2024-01-15T09:45:00Z,二级,
`

// writeAllFixtures 一次性把 config + 4 源 + code_map + dispenses 都写好，
// 返回所有路径的 map。
func writeAllFixtures(t *testing.T) (dir string, paths map[string]string) {
	t.Helper()
	dir = writeTempDir(t)
	nat := writeTempFile(t, dir, "rules_national.yaml", sampleRuleYAML)
	prov := writeTempFile(t, dir, "rules_provincial.yaml", sampleRuleYAML)
	hosp := writeTempFile(t, dir, "rules_hospital_formulary.yaml", sampleRuleYAML)
	anti := writeTempFile(t, dir, "rules_antibiotic.yaml", sampleRuleYAML)
	cfg := writeMinimalConfig(t, dir, nat, prov, hosp, anti)
	cm := writeTempFile(t, dir, "code_map.yaml", sampleCodeMapYAML)
	disp := writeTempFile(t, dir, "dispenses.csv", sampleDispenseCSV)
	paths = map[string]string{
		"config":   cfg,
		"dispense": disp,
		"code_map": cm,
		"national": nat,
		"out":      filepath.Join(dir, "out"),
	}
	_ = time.Now() // 防止 import 报警
	return dir, paths
}
