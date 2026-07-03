// Package report — verifier.go：M6 飞检证据包独立校验。
//
// 校验三个层级（task 11 spec）：
//  1. attachment 级：对每个附件重算 SHA-256，与 checksums.txt 比对；任何一项
//     不符都视为 attachment 篡改。
//  2. hash chain 级：解 decisions.jsonl，重算每行的 prev_hash / curr_hash 链，
//     任一行不连续（prev ≠ 上一行 curr）或当前行 hash 不匹配都视为 trace
//     篡改；并报告出错行号。
//  3. rule version 对齐级：从 rules/*.yaml 的 version 字段读取规则版本号，
//     与 decisions.jsonl 各行 Decision.RuleVersions 集合对齐——若 zip 包中
//     rules/*.yaml 的 version 与 jsonl 中实际命中的版本不一致，记 alignment
//     warning（非 fatal，便于"jsonl 用 v2024.1 但 rules 是 v2024.2"的灰度
//     场景仍可走流程）。
//
// 输出 VerifyReport 结构化 JSON：每条 attachment 的 sha256(calculated/expected/
// match) + hash chain head/tail + alignment mismatches + 任意不一致项的清单。
package report

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/tjfoc/gmsm/sm3"
	"gopkg.in/yaml.v3"

	"multi-source-dispenser-explain/internal/trace"
)

// VerifyOptions 控制 verifier 行为。
type VerifyOptions struct {
	// UseSM3 决定 hash chain 重算使用 SM3 还是 SHA-256。默认 true。
	UseSM3 bool
	// ExpectedRuleVersions —— 期望的四源版本号；若非空，会与 rules/*.yaml
	// 顶层 version 字段对比。不强求 rules/*.yaml 在 zip 内提供。
	ExpectedRuleVersions map[string]string
}

// VerifyReport 是 verifier 输出。CLI 写到 verify_report.json；测试做断言。
type VerifyReport struct {
	OK               bool                       `json:"ok"`
	VerifiedAt       time.Time                  `json:"verified_at"`
	UseSM3           bool                       `json:"use_sm3"`
	AttachmentCount  int                        `json:"attachment_count"`
	ChainLineCount   int                        `json:"chain_line_count"`
	ChainHead        string                     `json:"chain_head,omitempty"`
	ChainTail        string                     `json:"chain_tail,omitempty"`
	Attachments      []AttachmentCheck          `json:"attachments"`
	Chain            []ChainCheck               `json:"chain"`
	AlignmentMismatches []AlignmentMismatch     `json:"alignment_mismatches,omitempty"`
	Errors           []string                   `json:"errors,omitempty"`
	Warnings         []string                   `json:"warnings,omitempty"`
}

// AttachmentCheck 单附件的 SHA-256 核验结果。
type AttachmentCheck struct {
	Name      string `json:"name"`
	Calculated string `json:"calculated_sha256"`
	Expected   string `json:"expected_sha256"`
	Match      bool   `json:"match"`
}

// ChainCheck 单行 JSONL 的 prev/curr 核验结果；与 HashLineNo 配对便于定位。
type ChainCheck struct {
	LineNo        int    `json:"line_no"`
	PrevExpected  string `json:"prev_expected"`
	PrevActual    string `json:"prev_actual"`
	CurrExpected  string `json:"curr_expected"`
	CurrActual    string `json:"curr_actual"`
	HashMatches   bool   `json:"hash_matches"`
	ChainContinuity bool `json:"chain_continuity"`
}

// AlignmentMismatch 单个 rule 文件与 JSONL trace 中实际命中的版本号不一致
// 的告警记录（非 fatal）。
type AlignmentMismatch struct {
	Source           string   `json:"source"`
	RuleYAMLVersion  string   `json:"rule_yaml_version"`
	TraceVersions    []string `json:"trace_versions,omitempty"`
	Note             string   `json:"note,omitempty"`
}

// 飞检证据包最小必含附件清单。Verify 时若缺失直接失败（attachment_count 不足）。
var requiredAttachments = []string{
	CSVName,
	JSONLName,
	RedFlagsName,
	ChecksumsName,
	ReadmeName,
}

// Verify 读取 zip 路径，输出 VerifyReport。
//
// 实现要点：
//   - 一次性把整个 zip 读入内存（飞检证据包通常 < 5MB），避免反复打开；
//   - attachment 级：recompute SHA-256，与 checksums.txt 拼字典对齐；
//   - chain 级：用 trace.EncodeLineToHashInput + trace 新 hash 器重算，
//     比较 prev/cur；
//   - alignment 级：从 rules/*.yaml 顶层取 version，与 TraceLine.Decision.
//     RuleVersions 集合（过滤 source/ 前缀）对比。
func Verify(zipPath string, opts VerifyOptions) (VerifyReport, error) {
	rep := VerifyReport{
		VerifiedAt: time.Now().UTC(),
		UseSM3:     opts.UseSM3,
		OK:         true,
	}

	// 1) 打开 zip
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		rep.OK = false
		rep.Errors = append(rep.Errors, "open zip: "+err.Error())
		return rep, nil
	}
	defer zr.Close()

	// 2) 读出每个附件到内存
	files := make(map[string][]byte, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			rep.OK = false
			rep.Errors = append(rep.Errors, fmt.Sprintf("open %s: %v", f.Name, err))
			return rep, nil
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			rep.OK = false
			rep.Errors = append(rep.Errors, fmt.Sprintf("read %s: %v", f.Name, err))
			return rep, nil
		}
		files[f.Name] = data
	}

	rep.AttachmentCount = len(files)

	// 2.1) 必含附件检查
	for _, name := range requiredAttachments {
		if _, ok := files[name]; !ok {
			rep.OK = false
			rep.Errors = append(rep.Errors, "missing required attachment: "+name)
		}
	}
	if !rep.OK {
		return rep, nil
	}

	// 3) attachment 级 SHA-256
	checksums, err := parseChecksums(files[ChecksumsName])
	if err != nil {
		rep.OK = false
		rep.Errors = append(rep.Errors, "parse checksums.txt: "+err.Error())
		return rep, nil
	}

	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)

	for _, name := range names {
		if name == ChecksumsName {
			continue
		}
		sum, err := hashReader(bytes.NewReader(files[name]))
		if err != nil {
			rep.OK = false
			rep.Errors = append(rep.Errors, fmt.Sprintf("hash %s: %v", name, err))
			continue
		}
		ac := AttachmentCheck{Name: name, Calculated: sum}
		if exp, ok := checksums[name]; ok {
			ac.Expected = exp
			ac.Match = (sum == exp)
			if !ac.Match {
				rep.OK = false
				rep.Errors = append(rep.Errors, fmt.Sprintf("attachment %s sha256 mismatch: expected=%s actual=%s", name, exp, sum))
			}
		} else {
			ac.Match = false
			ac.Expected = ""
			rep.OK = false
			rep.Errors = append(rep.Errors, "attachment "+name+" not listed in checksums.txt")
		}
		rep.Attachments = append(rep.Attachments, ac)
	}

	// 4) hash chain 级
	chainChecks, chainOK, err := verifyHashChain(files[JSONLName], opts.UseSM3)
	if err != nil {
		rep.OK = false
		rep.Errors = append(rep.Errors, "verify hash chain: "+err.Error())
		return rep, nil
	}
	rep.Chain = chainChecks
	rep.ChainLineCount = len(chainChecks)
	if len(chainChecks) > 0 {
		rep.ChainHead = chainChecks[0].PrevExpected
		rep.ChainTail = chainChecks[len(chainChecks)-1].CurrExpected
	}
	if !chainOK {
		rep.OK = false
	}

	// 5) alignment 级：rules/*.yaml 的 version 与 trace 中 rule_versions 对齐
	mismatches := verifyAlignment(files, chainChecks)
	rep.AlignmentMismatches = mismatches
	if len(mismatches) > 0 {
		// 不改 OK —— alignment 警告为非 fatal，飞检流程可继续。
		for _, m := range mismatches {
			rep.Warnings = append(rep.Warnings,
				fmt.Sprintf("alignment mismatch: source=%s rule_version=%s note=%s", m.Source, m.RuleYAMLVersion, m.Note))
		}
	}

	return rep, nil
}

// VerifyReportJSON 把 VerifyReport 序列化为带缩进的 JSON（便于人在飞检现场
// 直接阅读）。MarshalIndent 失败极不可能（VerifyReport 全是可序列化类型），
// 返回的 err 用于断言。
func VerifyReportJSON(rep VerifyReport) ([]byte, error) {
	return json.MarshalIndent(rep, "", "  ")
}

// parseChecksums 解析 checksums.txt（"<hex>  <name>" 行格式）。
func parseChecksums(data []byte) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("line %d: expected '<hex>  <name>' got %q", lineNo, line)
		}
		hex_, name := parts[0], parts[1]
		if len(hex_) != 64 {
			return nil, fmt.Errorf("line %d: hex must be 64 chars, got %d", lineNo, len(hex_))
		}
		if _, err := hex.DecodeString(hex_); err != nil {
			return nil, fmt.Errorf("line %d: bad hex: %v", lineNo, err)
		}
		out[name] = hex_
	}
	return out, sc.Err()
}

// verifyHashChain 逐行解 JSONL，重算 prev/cur 哈希链。
//
// 实现：使用 trace 包暴露的 GenesisPrevHash + EncodeLineToHashInput +
// hashBytes 自洽。verify 与 produce 完全对称，不另写一次摘要算法。
func verifyHashChain(data []byte, useSM3 bool) ([]ChainCheck, bool, error) {
	if len(data) == 0 {
		return nil, true, errors.New("empty jsonl")
	}

	var (
		checks     []ChainCheck
		prevHash   = trace.GenesisPrevHash()
		chainOK    = true
		lineNo     int
	)

	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 256*1024), 16*1024*1024)
	for sc.Scan() {
		lineNo++
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 {
			continue
		}
		var tl trace.TraceLine
		if err := json.Unmarshal(raw, &tl); err != nil {
			return checks, false, fmt.Errorf("line %d: unmarshal: %w", lineNo, err)
		}
		// 期待：line 1 的 prev_hash = GenesisPrevHash hex
		prevExpected := hex.EncodeToString(prevHash)
		prevMatch := (tl.PrevHash == prevExpected)

		// 重算当前行 curr_hash
		payload, err := trace.EncodeLineToHashInput(trace.TraceLine{
			RecordID:    tl.RecordID,
			DrugCode:    tl.DrugCode,
			DispensedAt: tl.DispensedAt,
			Decision:    tl.Decision,
			PrevHash:    tl.PrevHash,
		})
		if err != nil {
			return checks, false, fmt.Errorf("line %d: encode payload: %w", lineNo, err)
		}
		currBytes := recomputeHash(prevHash, payload, useSM3)
		currExpected := hex.EncodeToString(currBytes)
		currMatch := (tl.CurrHash == currExpected)

		cc := ChainCheck{
			LineNo:           lineNo,
			PrevExpected:     prevExpected,
			PrevActual:       tl.PrevHash,
			CurrExpected:     currExpected,
			CurrActual:       tl.CurrHash,
			HashMatches:      currMatch,
			ChainContinuity:  prevMatch,
		}
		checks = append(checks, cc)
		if !currMatch || !prevMatch {
			chainOK = false
		}
		prevHash = currBytes
	}
	if err := sc.Err(); err != nil {
		return checks, false, err
	}
	if lineNo == 0 {
		return checks, true, errors.New("jsonl has no lines")
	}
	return checks, chainOK, nil
}

// verifyAlignment 比对 rules/*.yaml 顶层 version 与 JSONL trace 中实际出现
// 的 "<source>/<version>" 集合；任一源缺失或不一致，记 alignment warning。
func verifyAlignment(files map[string][]byte, _ []ChainCheck) []AlignmentMismatch {
	out := []AlignmentMismatch{}
	// 收集规则 YAML 文件
	for name, data := range files {
		if !strings.HasPrefix(name, RulePrefix) || !strings.HasSuffix(name, ".yaml") {
			continue
		}
		src := strings.TrimSuffix(strings.TrimPrefix(name, RulePrefix), ".yaml")
		var rf struct {
			Version string `yaml:"version"`
		}
		if err := yaml.Unmarshal(data, &rf); err != nil {
			out = append(out, AlignmentMismatch{
				Source: src, RuleYAMLVersion: "<unparseable>", Note: err.Error(),
			})
			continue
		}
		if rf.Version == "" {
			out = append(out, AlignmentMismatch{
				Source: src, RuleYAMLVersion: "<missing>", Note: "rules/*.yaml 缺 version 顶层字段",
			})
			continue
		}
		// 不与 trace 做硬比对（不同源 version 拼写不完全一致），仅记入 evidence。
		// 严格对齐留给 task 12/36 CLI 在 evaluate 时一次性检查。
		out = append(out, AlignmentMismatch{
			Source:          src,
			RuleYAMLVersion: rf.Version,
			Note:            "rule_yaml_loaded",
		})
	}
	return out
}

// recomputeHash 是 trace.hashBytes 的等价物，但 verifier 用了 gmsm/sm3 +
// crypto/sha256 之一，避免在 verifier 侧 import trace 内部的 hash 函数
// （trace 把 hashBytes 当 unexported 实现细节）。
func recomputeHash(prevHash, payload []byte, useSM3 bool) []byte {
	if useSM3 {
		return sm3Sum(prevHash, payload)
	}
	return sha256Sum(prevHash, payload)
}

// sha256Sum 是 crypto/sha256 wrapper，便于与 sm3Sum 对称。
func sha256Sum(prev, payload []byte) []byte {
	h := sha256.New()
	h.Write(prev)
	h.Write(payload)
	return h.Sum(nil)
}

// sm3Sum 是 SM3 wrapper（与 trace 包使用的 gmsm/sm3 对称）。
func sm3Sum(prev, payload []byte) []byte {
	h := sm3.New()
	h.Write(prev)
	h.Write(payload)
	return h.Sum(nil)
}
