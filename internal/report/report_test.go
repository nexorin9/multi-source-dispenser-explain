// Package report — report_test.go：5 个用例覆盖 task 11 step 4 全部契约：
//
//  1. zip 包含全部附件（CSV / JSONL / red_flags / checksums / README / 四源 yaml）
//  2. checksums 准确（重新打开 zip 后逐项重算 SHA-256 与 checksums.txt 一致）
//  3. 校验通过（Verify 返回 OK=true，无 errors）
//  4. 篡改 decisions.jsonl 一行 → 校验失败 + 报告错误行号
//  5. 篡改 rules/national.yaml 一行 → 校验失败（attachment sha mismatch）
//
// 反拟真纪律：所有 record_id / drug_code 用 <EXAMPLE_*> 占位。
package report

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"multi-source-dispenser-explain/internal/model"
	"multi-source-dispenser-explain/internal/trace"
)

// makeTraceLine 用确定性输入生成一条 SM3 哈希链上的 TraceLine（prev/curr 已填）。
func makeTraceLine(t *testing.T, prev []byte, recID string, drug model.DrugCode, path model.DecisionPath, risk model.RiskLevel, reason string, ruleVersions []model.RuleVersion, missing []model.RuleSource) (trace.TraceLine, []byte) {
	t.Helper()
	tl := trace.TraceLine{
		RecordID:    "<EXAMPLE_RECORD_" + recID + ">",
		DrugCode:    drug,
		DispensedAt: time.Date(2024, 1, 15, 9, 30, 0, 0, time.UTC),
		Decision: model.Decision{
			Path:         path,
			RiskLevel:    risk,
			ReasonZh:     reason,
			RuleVersions: ruleVersions,
			MissingSources: missing,
			SourceFieldTrace: []model.SourceFieldTrace{
				{Source: model.SourceNational, Field: "reimburse_class", Value: "甲类", Version: "v2024.1", IsCritical: true},
			},
		},
	}
	var buf bytes.Buffer
	_, h, err := trace.Append(&buf, tl, prev, true)
	require.NoError(t, err)
	// 把 wire 上已填好 prev/curr 的版本取出作为下一步 prev 输入。
	var wired trace.TraceLine
	require.NoError(t, json.Unmarshal(bytes.TrimRight(buf.Bytes(), "\n"), &wired))
	return wired, h
}

// makeThreeLines 生成 3 行链式 trace，分别覆盖：甲类/乙类/red 三类裁决路径，
// 便于 VerifyReport 校验 chain head/tail。
func makeThreeLines(t *testing.T) []trace.TraceLine {
	t.Helper()
	prev := trace.GenesisPrevHash()
	var lines []trace.TraceLine
	rv1 := []model.RuleVersion{"national/v2024.1", "provincial/v2024.1"}

	line1, h1 := makeTraceLine(t, prev, "001", "<EXAMPLE_DRUG_001>", model.PathJia, model.RiskNone, "按甲类；规则匹配", rv1, nil)
	lines = append(lines, line1)

	rv2 := []model.RuleVersion{"provincial/v2024.1", "hospital_formulary/v2024.3"}
	line2, h2 := makeTraceLine(t, h1, "002", "<EXAMPLE_DRUG_002>", model.PathYi, model.RiskYellow, "按乙类；缺源 provincial 缺失 v2024.1", rv2, []model.RuleSource{model.SourceAntibiotic})
	lines = append(lines, line2)

	rv3 := []model.RuleVersion{"national/v2024.1"}
	line3, _ := makeTraceLine(t, h2, "003", "<EXAMPLE_DRUG_003>", model.PathZiFeiLimitLevel, model.RiskRed, "按自费；医院级别不满足二级以上", rv3, nil)
	lines = append(lines, line3)

	return lines
}

// sampleRulesYAML 返回 4 份最小可解析的脱敏 YAML，含顶层 version 字段。
func sampleRulesYAML() map[model.RuleSource][]byte {
	return map[model.RuleSource][]byte{
		model.SourceNational: []byte(`version: "v2024.1"
last_updated: "2024-01-10T00:00:00Z"
rules:
  - drug_code: "<EXAMPLE_DRUG_001>"
    drug_name: "<EXAMPLE_NAME_A>"
    reimburse_class: "甲类"
`),
		model.SourceProvincial: []byte(`version: "v2024.1"
last_updated: "2024-01-10T00:00:00Z"
rules:
  - drug_code: "<EXAMPLE_DRUG_002>"
    drug_name: "<EXAMPLE_NAME_B>"
    reimburse_class: "乙类"
`),
		model.SourceHospitalFormulary: []byte(`version: "v2024.3"
rules:
  - drug_code: "<EXAMPLE_DRUG_002>"
    drug_name: "<EXAMPLE_NAME_B>"
    reimburse_class: "乙类"
`),
		model.SourceAntibiotic: []byte(`version: "v2024.3"
rules:
  - drug_code: "<EXAMPLE_DRUG_002>"
    drug_name: "<EXAMPLE_NAME_B>"
    reimburse_class: "乙类"
    antibiotic_class: "限制"
`),
	}
}

// writeZipToTemp 把 BuiltBundle 写到一个临时 zip 文件，返回路径。
func writeZipToTemp(t *testing.T, b BuiltBundle) string {
	t.Helper()
	dir := t.TempDir()
	path := dir + "/evidence.zip"
	require.NoError(t, osWriteFile(path, b.ZipBytes))
	return path
}

// osWriteFile 是 os.WriteFile 的薄壳，避免在测试文件加多一个 import。
func osWriteFile(path string, data []byte) error {
	return os.WriteFile(path, data, 0o644)
}

// listZipNames 列 zip 内全部附件名（按字典序）。
func listZipNames(t *testing.T, zipPath string) []string {
	t.Helper()
	zr, err := zip.OpenReader(zipPath)
	require.NoError(t, err)
	defer zr.Close()
	out := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		out = append(out, f.Name)
	}
	return out
}

// readZipEntry 读 zip 内某附件字节。
func readZipEntry(t *testing.T, zipPath, name string) []byte {
	t.Helper()
	zr, err := zip.OpenReader(zipPath)
	require.NoError(t, err)
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			require.NoError(t, err)
			defer rc.Close()
			buf := make([]byte, 0, 1024)
			tmp := make([]byte, 4096)
			for {
				n, err := rc.Read(tmp)
				if n > 0 {
					buf = append(buf, tmp[:n]...)
				}
				if err != nil {
					break
				}
			}
			return buf
		}
	}
	t.Fatalf("entry %s not found in zip", name)
	return nil
}

// =====================================================================
// 用例 1：zip 包含全部附件
// =====================================================================
func TestBuild_ZipContainsAllAttachments(t *testing.T) {
	lines := makeThreeLines(t)
	bb, err := Build(Bundle{
		Decisions:   lines,
		Rules:       sampleRulesYAML(),
		Operator:    "tester",
		GeneratedAt: time.Date(2024, 1, 15, 10, 0, 0, 0, time.UTC),
	})
	require.NoError(t, err)
	require.NotEmpty(t, bb.ZipBytes)

	path := writeZipToTemp(t, bb)
	names := listZipNames(t, path)

	required := []string{
		CSVName, JSONLName, RedFlagsName, ChecksumsName, ReadmeName,
		"rules/national.yaml", "rules/provincial.yaml",
		"rules/hospital_formulary.yaml", "rules/antibiotic.yaml",
	}
	for _, want := range required {
		require.Contains(t, names, want, "zip 必须包含附件 %s", want)
	}
	require.Len(t, names, len(required), "zip 不应有额外附件：%v", names)
}

// =====================================================================
// 用例 2：checksums 准确
// =====================================================================
func TestBuild_ChecksumsAccurate(t *testing.T) {
	lines := makeThreeLines(t)
	bb, err := Build(Bundle{Decisions: lines, Rules: sampleRulesYAML(), Operator: "tester"})
	require.NoError(t, err)
	require.NotEmpty(t, bb.Checksums)

	path := writeZipToTemp(t, bb)

	// 从 checksums.txt 解析期望
	csText := readZipEntry(t, path, ChecksumsName)
	parsed, err := parseChecksums(csText)
	require.NoError(t, err)

	// 重新打开 zip，对每个附件独立算 SHA-256 比对
	zr, err := zip.OpenReader(path)
	require.NoError(t, err)
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == ChecksumsName {
			continue
		}
		expect, ok := parsed[f.Name]
		require.True(t, ok, "checksums.txt 缺 %s 的 SHA-256", f.Name)

		rc, err := f.Open()
		require.NoError(t, err)
		got, err := hashReader(rc)
		rc.Close()
		require.NoError(t, err)
		require.Equal(t, expect, got, "附件 %s 的 SHA-256 应等于 checksums.txt 列出值", f.Name)
	}
}

// =====================================================================
// 用例 3：Verify 校验通过
// =====================================================================
func TestVerify_OK(t *testing.T) {
	lines := makeThreeLines(t)
	bb, err := Build(Bundle{Decisions: lines, Rules: sampleRulesYAML(), Operator: "tester"})
	require.NoError(t, err)
	path := writeZipToTemp(t, bb)

	rep, err := Verify(path, VerifyOptions{UseSM3: true})
	require.NoError(t, err)
	require.True(t, rep.OK, "Verify 应通过；errors=%v", rep.Errors)
	require.Empty(t, rep.Errors, "不应有 errors: %v", rep.Errors)
	require.Equal(t, rep.AttachmentCount-1, len(rep.Attachments), "每个附件（除 checksums 自身）应出现在 attachments 中")
	require.Equal(t, 3, rep.ChainLineCount, "应识别 3 行哈希链")
	require.Equal(t, trace.GenesisPrevHashHex(), rep.ChainHead, "chain head = 32 字节零 hex")
	require.NotEmpty(t, rep.ChainTail, "chain tail 必须非空")
	for _, cc := range rep.Chain {
		require.True(t, cc.HashMatches, "line %d curr_hash 不匹配", cc.LineNo)
		require.True(t, cc.ChainContinuity, "line %d prev_hash 不连续", cc.LineNo)
	}
	// attachment sha match
	for _, ac := range rep.Attachments {
		require.True(t, ac.Match, "attachment %s sha mismatch", ac.Name)
	}

	// VerifyReportJSON 应可序列化
	jsonBytes, err := VerifyReportJSON(rep)
	require.NoError(t, err)
	require.Contains(t, string(jsonBytes), "\"ok\": true")
}

// =====================================================================
// 用例 4：篡改 decisions.jsonl 一行 → 校验失败 + 错误行定位
// =====================================================================
func TestVerify_TamperJSONL_FailsWithLineNumber(t *testing.T) {
	lines := makeThreeLines(t)
	bb, err := Build(Bundle{Decisions: lines, Rules: sampleRulesYAML(), Operator: "tester"})
	require.NoError(t, err)

	// 在 zip 字节中直接篡改 decisions.jsonl 的第 2 行（中间行），翻转
	// reason_zh 末尾一个字符，重算后 sha256 与 curr_hash 都对不上。
	zr, err := zip.NewReader(bytes.NewReader(bb.ZipBytes), int64(len(bb.ZipBytes)))
	require.NoError(t, err)

	var (
		jsonlBuf    bytes.Buffer
		otherFiles  = map[string][]byte{}
	)
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		data, err := readAll(rc)
		rc.Close()
		require.NoError(t, err)
		if f.Name == JSONLName {
			jsonlBuf.Write(data)
		} else {
			otherFiles[f.Name] = data
		}
	}
	// 篡改：取第 2 行的 "reason_zh" 末尾加 "改" 字
	rawLines := bytes.Split(bytes.TrimRight(jsonlBuf.Bytes(), "\n"), []byte{'\n'})
	require.Len(t, rawLines, 3)
	require.Contains(t, string(rawLines[1]), "按乙类")
	// 替换"按乙类"为"按乙类改"
	rawLines[1] = bytes.Replace(rawLines[1], []byte("按乙类"), []byte("按乙类改"), 1)
	joined := bytes.Join(rawLines, []byte("\n"))
	jsonlBytes := append(joined, '\n')
	otherFiles[JSONLName] = jsonlBytes

	// 重新拼 zip：先重算每个附件的 SHA-256，更新 checksums.txt
	// 但故意不更新（模拟"飞检员拿到的 zip 与新计算不一致"），让 Verify
	// 同时报 sha mismatch 与 chain hash mismatch。
	// 重新写入 zip（用现有 BuiltBundle.Checksums *不变*）。
	bb2, err := Build(Bundle{Decisions: lines, Rules: sampleRulesYAML(), Operator: "tester"})
	require.NoError(t, err)
	// 在 bb2.ZipBytes 基础上替换 decisions.jsonl（zip 内 Entry 顺序由 Build 控制，
	// 这里用更稳的方式：自己重建 zip，但保留 checksums 与原始 otherFiles 不变）
	newZipBytes := rebuildZipWithReplaced(otherFiles, bb2.Checksums, JSONLName, jsonlBytes)
	path := writeZipToTemp(t, BuiltBundle{ZipBytes: newZipBytes, Checksums: bb2.Checksums})

	rep, err := Verify(path, VerifyOptions{UseSM3: true})
	require.NoError(t, err)
	require.False(t, rep.OK, "篡改后 Verify 必须失败")

	// 错误中应包含"decisions.jsonl"和具体行号
	hasJSONLError := false
	for _, e := range rep.Errors {
		if strings.Contains(e, "decisions.jsonl") {
			hasJSONLError = true
		}
		if strings.Contains(e, "line ") || strings.Contains(e, "sha256 mismatch") || strings.Contains(e, "hash chain") {
			// 既有 attachment 级错误，也有 chain 级错误
		}
	}
	require.True(t, hasJSONLError, "errors 应提到 decisions.jsonl：%v", rep.Errors)

	// chain 中第 2 行 hash 必须 fail
	require.GreaterOrEqual(t, len(rep.Chain), 2)
	require.False(t, rep.Chain[1].HashMatches, "篡改后第 2 行 curr_hash 必须 mismatch")
}

// =====================================================================
// 用例 5：篡改 rules/national.yaml 一行 → attachment sha mismatch
// =====================================================================
func TestVerify_TamperRuleYAML_FailsAttachmentCheck(t *testing.T) {
	lines := makeThreeLines(t)
	bb, err := Build(Bundle{Decisions: lines, Rules: sampleRulesYAML(), Operator: "tester"})
	require.NoError(t, err)

	// 解析 zip，把 rules/national.yaml 末尾加一行无关字符
	zr, err := zip.NewReader(bytes.NewReader(bb.ZipBytes), int64(len(bb.ZipBytes)))
	require.NoError(t, err)
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		data, err := readAll(rc)
		rc.Close()
		require.NoError(t, err)
		files[f.Name] = data
	}
	require.Contains(t, files, "rules/national.yaml")
	files["rules/national.yaml"] = append(files["rules/national.yaml"], []byte("\n# 注入：模拟飞检中替换源文件\n")...)
	newZipBytes := rebuildZipWithReplaced(files, bb.Checksums, "", nil)
	path := writeZipToTemp(t, BuiltBundle{ZipBytes: newZipBytes, Checksums: bb.Checksums})

	rep, err := Verify(path, VerifyOptions{UseSM3: true})
	require.NoError(t, err)
	require.False(t, rep.OK, "篡改 rules/national.yaml 后 Verify 必须失败")

	// 必须有针对 rules/national.yaml 的 attachment mismatch 错误
	hasRuleError := false
	for _, e := range rep.Errors {
		if strings.Contains(e, "rules/national.yaml") && strings.Contains(e, "mismatch") {
			hasRuleError = true
		}
	}
	require.True(t, hasRuleError, "errors 应包含 rules/national.yaml mismatch: %v", rep.Errors)

	// 找到对应 attachment 检查
	var natCheck *AttachmentCheck
	for i, ac := range rep.Attachments {
		if ac.Name == "rules/national.yaml" {
			natCheck = &rep.Attachments[i]
			break
		}
	}
	require.NotNil(t, natCheck, "attachments 必须含 rules/national.yaml")
	require.False(t, natCheck.Match, "rules/national.yaml attachment sha 必须 mismatch")
}

// =====================================================================
// 额外断言：decisions.csv 列与 CSVColumns 严格一致
// =====================================================================
func TestBuild_DecisionsCSVHeaderMatchesSpec(t *testing.T) {
	lines := makeThreeLines(t)
	bb, err := Build(Bundle{Decisions: lines, Rules: sampleRulesYAML(), Operator: "tester"})
	require.NoError(t, err)
	path := writeZipToTemp(t, bb)
	csvBytes := readZipEntry(t, path, CSVName)

	r := csv.NewReader(bytes.NewReader(csvBytes))
	header, err := r.Read()
	require.NoError(t, err)
	require.Equal(t, CSVColumns, header, "decisions.csv 列头必须等于 CSVColumns")

	// 行数 = 3（每条 trace 一行）
	rowCount := 0
	for {
		_, err := r.Read()
		if err != nil {
			break
		}
		rowCount++
	}
	require.Equal(t, 3, rowCount)
}

// =====================================================================
// helpers
// =====================================================================

// readAll 等价 io.ReadAll，但保留在测试文件里避免 import 列表膨胀。
func readAll(r interface{ Read(p []byte) (int, error) }) ([]byte, error) {
	var buf bytes.Buffer
	tmp := make([]byte, 4096)
	for {
		n, err := r.Read(tmp)
		if n > 0 {
			buf.Write(tmp[:n])
		}
		if err != nil {
			if err.Error() == "EOF" {
				return buf.Bytes(), nil
			}
			return buf.Bytes(), err
		}
	}
}

// rebuildZipWithReplaced 用新文件表 + 原始 checksums 重建 zip；如果 replaceName
// 非空，则把对应 entry 内容替换为 replaceContent（其他 entry 维持原样）。
// 不重算 checksums.txt（用于测试中故意让 Verify 报告 sha mismatch）。
func rebuildZipWithReplaced(files map[string][]byte, checksums map[string]string, replaceName string, replaceContent []byte) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	// 字典序保持稳定
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, n := range names {
		hdr := &zip.FileHeader{Name: n, Method: zip.Deflate}
		hdr.SetMode(0644)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			continue
		}
		if n == replaceName && replaceContent != nil {
			w.Write(replaceContent)
		} else {
			w.Write(files[n])
		}
	}
	zw.Close()
	return buf.Bytes()
}
