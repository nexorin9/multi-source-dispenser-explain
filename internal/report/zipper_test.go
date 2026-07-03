// Package report — zipper_test.go：task 35 收口，4 个 edge case 验收点
// 对应 task 35 step 2 要求：
//   1) zip 完整含 4 附件（CSV / JSONL / red_flags / checksums / README）
//   2) checksums SHA-256 准确（重算与 checksums.txt 一致）
//   3) 篡改一个附件后 verify 失败（attachment sha mismatch）
//   4) 重新打开 zip 内容一致（同 bundle 两次构建 byte-identical + 同 zip 两次
//      打开读到 byte-identical entry bytes）
//
// 与 report_test.go（task 11 5 个用例）并存；本文件只覆盖 task 35 的 4 类
// edge case，并显式把"重新打开 zip 内容一致"作为性质测试独立断言。
package report

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"multi-source-dispenser-explain/internal/model"
	"multi-source-dispenser-explain/internal/trace"
)

// makeZipperLines 复用 report_test.go 的 3 行链式 trace 思路，但只产出
// TraceLine 列表（不再返回 prev hash 链端），便于 4 个用例共用 fixture。
func makeZipperLines(t *testing.T) []trace.TraceLine {
	t.Helper()
	prev := trace.GenesisPrevHash()
	var lines []trace.TraceLine

	rv1 := []model.RuleVersion{"national/v2024.1", "provincial/v2024.1"}
	tl1 := trace.TraceLine{
		RecordID:    "<EXAMPLE_RECORD_001>",
		DrugCode:    "<EXAMPLE_DRUG_001>",
		DispensedAt: time.Date(2024, 1, 15, 9, 30, 0, 0, time.UTC),
		Decision: model.Decision{
			Path:         model.PathJia,
			RiskLevel:    model.RiskNone,
			ReasonZh:     "按甲类；规则匹配",
			RuleVersions: rv1,
			SourceFieldTrace: []model.SourceFieldTrace{
				{Source: model.SourceNational, Field: "reimburse_class", Value: "甲类", Version: "v2024.1", IsCritical: true},
			},
		},
	}
	var b1 bytes.Buffer
	_, h1, err := trace.Append(&b1, tl1, prev, true)
	require.NoError(t, err)
	var w1 trace.TraceLine
	require.NoError(t, json.Unmarshal(bytes.TrimRight(b1.Bytes(), "\n"), &w1))
	lines = append(lines, w1)

	rv2 := []model.RuleVersion{"provincial/v2024.1", "hospital_formulary/v2024.3"}
	tl2 := trace.TraceLine{
		RecordID:    "<EXAMPLE_RECORD_002>",
		DrugCode:    "<EXAMPLE_DRUG_002>",
		DispensedAt: time.Date(2024, 1, 15, 9, 31, 0, 0, time.UTC),
		Decision: model.Decision{
			Path:          model.PathYi,
			RiskLevel:     model.RiskYellow,
			ReasonZh:      "按乙类；缺源 antibiotic 缺失 v2024.3",
			RuleVersions:  rv2,
			MissingSources: []model.RuleSource{model.SourceAntibiotic},
		},
	}
	var b2 bytes.Buffer
	_, h2, err := trace.Append(&b2, tl2, h1, true)
	require.NoError(t, err)
	var w2 trace.TraceLine
	require.NoError(t, json.Unmarshal(bytes.TrimRight(b2.Bytes(), "\n"), &w2))
	lines = append(lines, w2)

	rv3 := []model.RuleVersion{"national/v2024.1"}
	tl3 := trace.TraceLine{
		RecordID:    "<EXAMPLE_RECORD_003>",
		DrugCode:    "<EXAMPLE_DRUG_003>",
		DispensedAt: time.Date(2024, 1, 15, 9, 32, 0, 0, time.UTC),
		Decision: model.Decision{
			Path:         model.PathZiFeiLimitLevel,
			RiskLevel:    model.RiskRed,
			ReasonZh:     "按自费；医院级别不满足二级以上",
			RuleVersions: rv3,
		},
	}
	var b3 bytes.Buffer
	_, _, err = trace.Append(&b3, tl3, h2, true)
	require.NoError(t, err)
	var w3 trace.TraceLine
	require.NoError(t, json.Unmarshal(bytes.TrimRight(b3.Bytes(), "\n"), &w3))
	lines = append(lines, w3)

	return lines
}

// fourRules 4 源最小 YAML（与 report_test.go sampleRulesYAML 对齐）。
func fourRules() map[model.RuleSource][]byte {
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

// fixedBundle 提供一个固定 GeneratedAt 的 Bundle（两次构建 byte-identical
// 需要 SetModTime 固定）。
func fixedBundle() Bundle {
	return Bundle{
		Operator:    "<OPERATOR>",
		GeneratedAt: time.Date(2024, 1, 15, 10, 0, 0, 0, time.UTC),
		Rules:       fourRules(),
	}
}

// dumpZipEntries 把 zip 内全部 entry 内容读为 map[name]bytes。
func dumpZipEntries(t *testing.T, zipBytes []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	require.NoError(t, err)
	out := make(map[string][]byte, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		data, err := io.ReadAll(rc)
		rc.Close()
		require.NoError(t, err)
		out[f.Name] = data
	}
	return out
}

// =====================================================================
// 用例 1：zip 完整含 4 附件（CSV / JSONL / red_flags / checksums / README）
// =====================================================================
func TestZipper_EdgeCase1_FourAttachmentsPresent(t *testing.T) {
	bundle := fixedBundle()
	bundle.Decisions = makeZipperLines(t)

	bb, err := Build(bundle)
	require.NoError(t, err)
	require.NotEmpty(t, bb.ZipBytes)

	entries := dumpZipEntries(t, bb.ZipBytes)

	// task 35 step 2 验收点 1：zip 内必须有 4 个核心附件
	required := []string{
		CSVName,
		JSONLName,
		RedFlagsName,
		ChecksumsName,
		ReadmeName,
	}
	for _, want := range required {
		require.Contains(t, entries, want, "zip 必须含核心附件 %s", want)
		require.NotEmpty(t, entries[want], "附件 %s 不能为空", want)
	}

	// checksums.txt 必须包含所有 entry 的 SHA-256（含自身）
	for name, data := range entries {
		if name == ChecksumsName {
			continue
		}
		sum := sha256.Sum256(data)
		hexSum := hex.EncodeToString(sum[:])
		require.Contains(t, string(entries[ChecksumsName]), hexSum+"  "+name,
			"checksums.txt 必须列出 %s 的 SHA-256", name)
	}
}

// =====================================================================
// 用例 2：checksums SHA-256 准确（重算与 checksums.txt 一致）
// =====================================================================
func TestZipper_EdgeCase2_ChecksumsAccurate(t *testing.T) {
	bundle := fixedBundle()
	bundle.Decisions = makeZipperLines(t)

	bb, err := Build(bundle)
	require.NoError(t, err)
	entries := dumpZipEntries(t, bb.ZipBytes)

	parsed, err := parseChecksums(entries[ChecksumsName])
	require.NoError(t, err)
	require.NotEmpty(t, parsed, "checksums.txt 必须能解析出非空字典")

	for name, data := range entries {
		if name == ChecksumsName {
			continue
		}
		expected, ok := parsed[name]
		require.True(t, ok, "checksums.txt 缺 %s", name)

		sum := sha256.Sum256(data)
		actual := hex.EncodeToString(sum[:])
		require.Equal(t, expected, actual,
			"附件 %s 的 SHA-256 重算值必须等于 checksums.txt 列出值", name)
	}
}

// =====================================================================
// 用例 3：篡改一个附件后 verify 失败
// =====================================================================
func TestZipper_EdgeCase3_TamperAttachmentVerifyFails(t *testing.T) {
	bundle := fixedBundle()
	bundle.Decisions = makeZipperLines(t)

	bb, err := Build(bundle)
	require.NoError(t, err)

	// 篡改 red_flags.csv：append 1 字节
	entries := dumpZipEntries(t, bb.ZipBytes)
	require.Contains(t, entries, RedFlagsName)
	entries[RedFlagsName] = append(entries[RedFlagsName], '#')

	// 重建 zip（保留 checksums 不重算，让 verify 报 sha mismatch）
	tamperedZip := rebuildZipPreserveOrder(entries)

	// 写到临时文件后调用 Verify
	dir := t.TempDir()
	path := dir + "/evidence.zip"
	require.NoError(t, os.WriteFile(path, tamperedZip, 0o644))

	rep, err := Verify(path, VerifyOptions{UseSM3: true})
	require.NoError(t, err)
	require.False(t, rep.OK, "篡改 red_flags.csv 后 Verify 必须失败")

	// 必须有针对 red_flags.csv 的 attachment mismatch 错误
	hasRF := false
	for _, e := range rep.Errors {
		if strings.Contains(e, RedFlagsName) && strings.Contains(e, "mismatch") {
			hasRF = true
			break
		}
	}
	require.True(t, hasRF, "errors 应包含 red_flags.csv mismatch: %v", rep.Errors)

	// 在 Attachments 列表里也能找到对应项
	var found *AttachmentCheck
	for i, ac := range rep.Attachments {
		if ac.Name == RedFlagsName {
			found = &rep.Attachments[i]
			break
		}
	}
	require.NotNil(t, found, "Attachments 必须含 red_flags.csv")
	require.False(t, found.Match, "red_flags.csv attachment sha 必须 mismatch")
}

// =====================================================================
// 用例 4：重新打开 zip 内容一致（同 bundle 两次构建 byte-identical +
// 同 zip 两次打开读到 byte-identical entry bytes）
// =====================================================================
func TestZipper_EdgeCase4_ReopenZipContentConsistent(t *testing.T) {
	bundle := fixedBundle()
	bundle.Decisions = makeZipperLines(t)

	// 两次构建（固定 GeneratedAt + SetModTime → byte-identical）
	bb1, err := Build(bundle)
	require.NoError(t, err)
	bb2, err := Build(bundle)
	require.NoError(t, err)
	require.Equal(t, bb1.ZipBytes, bb2.ZipBytes,
		"同 bundle 两次 Build 必须产出 byte-identical zip")

	// 两次打开同 zip，读到 byte-identical entry bytes
	first := dumpZipEntries(t, bb1.ZipBytes)
	second := dumpZipEntries(t, bb1.ZipBytes)
	require.Equal(t, len(first), len(second), "两次打开 zip 看到的 entry 数量必须一致")

	for name, data1 := range first {
		data2, ok := second[name]
		require.True(t, ok, "第二次打开 zip 缺失 entry %s", name)
		require.Equal(t, data1, data2,
			"两次打开 zip 读到 entry %s 的字节必须一致", name)
	}

	// 重要：checksums.txt 自洽（重算 entry 字节必须等于自身声明）
	for name, data := range first {
		if name == ChecksumsName {
			continue
		}
		sum := sha256.Sum256(data)
		require.Contains(t, string(first[ChecksumsName]),
			hex.EncodeToString(sum[:])+"  "+name,
			"checksums.txt 应声明 entry %s 的 SHA-256", name)
	}
}

// rebuildZipPreserveOrder 用给定 entries 重建 zip（按字典序），用于"篡改后
// 不重算 checksums"场景。
func rebuildZipPreserveOrder(entries map[string][]byte) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	sort.Strings(names)

	for _, n := range names {
		hdr := &zip.FileHeader{Name: n, Method: zip.Deflate}
		hdr.SetMode(0644)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			continue
		}
		_, _ = w.Write(entries[n])
	}
	_ = zw.Close()
	return buf.Bytes()
}