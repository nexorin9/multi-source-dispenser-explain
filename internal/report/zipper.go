// Package report — zipper.go：M6 飞检证据包拼装。
//
// 飞检证据包（evidence.zip）内容清单（task 11 spec）：
//
//	decisions.csv       —— 一行一条裁决记录（record_id / drug_code / path /
//	                       risk_level / reason_zh / rule_versions 等列）
//	decisions.jsonl     —— 全链路留痕 JSONL（含 prev_hash / curr_hash 哈希链）
//	red_flags.csv       —— 仅 risk_level=yellow|red 的裁决
//	rules/national.yaml —— 国家医保目录原样回填
//	rules/provincial.yaml
//	rules/hospital_formulary.yaml
//	rules/antibiotic.yaml
//	checksums.txt       —— 每个附件的 SHA-256（hex），空格分隔文件名
//	README.txt          —— 索引（每个附件的用途 + 生成时间 + 操作者占位）
//
// 整体约束：
//   - 拼包前先在内存中把所有附件准备好（map[name]content），统一计算 SHA-256，
//     然后一次性写到 zip writer，避免读取自己刚写入的文件做二次哈希。
//   - 不依赖 model.Decision 之外的数据形态，CSV 头与 JSONL 字段集与 spec.md
//     §M5 严格对齐；rule_versions 用 "|" 分隔的多值字符串（CSV 单单元格惯例）。
//   - 不调外部命令，不引第三方除 stdlib + gmsm/sm3（已经间接进 go.sum）。
package report

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"multi-source-dispenser-explain/internal/model"
	"multi-source-dispenser-explain/internal/trace"
)

// jsonMarshal 是 encoding/json.Marshal 的薄壳，便于测试与未来替换（如
// sonic）；当前 trace.TraceLine 的 wire 形态已经由 trace 包稳定下来。
func jsonMarshal(v interface{}) ([]byte, error) {
	return json.Marshal(v)
}

// Bundle 是一次性传入 Build 的全部输入：裁决行 + 四源原 YAML + 留痕 JSONL
// 行 + 元数据。CLI 侧 evaluate 子命令（task 12 / 36）负责把分散模块的输出
// 收敛到这里，再交由 Build 拼包。
//
// 字段命名规则：
//   - Decisions   —— 待留痕的 TraceLine 列表（顺序 = 哈希链顺序）
//   - Rules       —— 四源原 YAML 文件内容（key = 源名，value = 文件原始字节）
//   - Operator    —— 操作者占位（仅入 README.txt，不入校验逻辑）
//   - GeneratedAt —— 生成时间（UTC；如为零值则用 time.Now().UTC()）
type Bundle struct {
	Decisions   []trace.TraceLine
	Rules       map[model.RuleSource][]byte
	Operator    string
	GeneratedAt time.Time
}

// BuiltBundle 是 Build 成功后的产物，便于测试与 CLI 共用：包含 zip 字节流 +
// 每附件 SHA-256，便于调用方在不重读 zip 的前提下做离线核验。
type BuiltBundle struct {
	ZipBytes  []byte
	Checksums map[string]string // name → sha256 hex
}

// CSVColumns 决定 decisions.csv 的列顺序；保持固定以利于下游做 diff。
var CSVColumns = []string{
	"record_id",
	"drug_code",
	"dispensed_at",
	"path",
	"risk_level",
	"reason_zh",
	"rule_versions",
	"missing_sources",
	"trace_line_no",
}

// 飞检证据包固定文件名清单（导出供 verifier 使用）。
const (
	CSVName        = "decisions.csv"
	JSONLName      = "decisions.jsonl"
	RedFlagsName   = "red_flags.csv"
	ChecksumsName  = "checksums.txt"
	ReadmeName     = "README.txt"
	RulesDir       = "rules/"
	RulePrefix     = "rules/" // rules/national.yaml
)

// Build 把 Bundle 拼成飞检证据包 zip；返回字节流与每附件 SHA-256。
//
// 行为契约（task 11 spec）：
//   - 写入附件的顺序固定（按 name 字典序），便于跨次跑 byte-diff。
//   - 每个附件同时参与 SHA-256 计算，checksums.txt 行格式为
//     "<sha256-hex>  <name>"（两空格分隔；与 sha256sum 默认一致）。
//   - README.txt 在最后写入，内容包含每个附件用途 + 生成时间 + 操作者占位 +
//     总条目数；它本身也参与 SHA-256 计算（自洽）。
//   - 拼包前先在内存中备齐所有附件（含 JSONL 行），再统一 hash + zip，避免
//     "读到刚写入的文件"导致 IO 与 hash 互相耦合。
func Build(b Bundle) (BuiltBundle, error) {
	// 0) 准备内存中的所有附件。
	attachments := make(map[string][]byte, 6+len(b.Rules))

	// 0.1) decisions.csv
	csvBytes, err := buildDecisionsCSV(b.Decisions)
	if err != nil {
		return BuiltBundle{}, fmt.Errorf("report: build decisions.csv: %w", err)
	}
	attachments[CSVName] = csvBytes

	// 0.2) decisions.jsonl —— 仅取 TraceLine 序列化行（无外层包裹）。
	jsonlBytes, err := buildDecisionsJSONL(b.Decisions)
	if err != nil {
		return BuiltBundle{}, fmt.Errorf("report: build decisions.jsonl: %w", err)
	}
	attachments[JSONLName] = jsonlBytes

	// 0.3) red_flags.csv —— 滤 yellow / red
	attachments[RedFlagsName] = buildRedFlagsCSV(b.Decisions)

	// 0.4) 四源原 YAML —— key 用 canonical 名（national/provincial/...）
	for src, raw := range b.Rules {
		if len(raw) == 0 {
			continue
		}
		name := RulePrefix + string(src) + ".yaml"
		attachments[name] = raw
	}

	// 0.5) README.txt —— 放在 checksums 之前，因为它会出现在索引里。
	gen := b.GeneratedAt
	if gen.IsZero() {
		gen = time.Now().UTC()
	}
	attachments[ReadmeName] = buildReadme(b, gen)

	// 0.6) 计算每个附件的 SHA-256（按 name 字典序保证可重现）。
	checksums := make(map[string]string, len(attachments))
	for name, content := range attachments {
		sum := sha256.Sum256(content)
		checksums[name] = hex.EncodeToString(sum[:])
	}
	attachments[ChecksumsName] = buildChecksums(checksums)

	// 1) 写入 zip（archive/zip）。
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)

	names := make([]string, 0, len(attachments))
	for n := range attachments {
		names = append(names, n)
	}
	sort.Strings(names)

	for _, name := range names {
		hdr := &zip.FileHeader{
			Name:   name,
			Method: zip.Deflate,
		}
		// Set fixed modification time so that the same input ⇒ same zip bytes.
		hdr.SetMode(0644)
		hdr.SetModTime(gen)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return BuiltBundle{}, fmt.Errorf("report: create zip entry %s: %w", name, err)
		}
		if _, err := w.Write(attachments[name]); err != nil {
			return BuiltBundle{}, fmt.Errorf("report: write zip entry %s: %w", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return BuiltBundle{}, fmt.Errorf("report: close zip writer: %w", err)
	}

	return BuiltBundle{
		ZipBytes:  zipBuf.Bytes(),
		Checksums: checksums,
	}, nil
}

// buildDecisionsCSV 把 TraceLine 列表转成 CSV 字节流；列固定（CSVColumns）。
func buildDecisionsCSV(lines []trace.TraceLine) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(CSVColumns); err != nil {
		return nil, fmt.Errorf("write csv header: %w", err)
	}
	for i, l := range lines {
		row := []string{
			l.RecordID,
			string(l.DrugCode),
			l.DispensedAt.UTC().Format(time.RFC3339),
			string(l.Decision.Path),
			string(l.Decision.RiskLevel),
			l.Decision.ReasonZh,
			joinRuleVersions(l.Decision.RuleVersions),
			joinRuleSources(l.Decision.MissingSources),
			fmt.Sprintf("%d", i+1),
		}
		if err := w.Write(row); err != nil {
			return nil, fmt.Errorf("write csv row %d: %w", i+1, err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// buildDecisionsJSONL 把 TraceLine 列表写成 JSONL（每行一条 TraceLine 序列化）。
//
// 注：上游留痕已经按 SM3/SHA-256 维护好了哈希链并写到 jsonl；本函数直接
// 把传入的 TraceLine 列表的 "wire JSON" 字节拼成 jsonl。CSV/JSONL 是同一份
// 裁决的不同视图；哈希链本身由 trace package 维护，本包只搬运。
func buildDecisionsJSONL(lines []trace.TraceLine) ([]byte, error) {
	var buf bytes.Buffer
	for i, l := range lines {
		// 直接 marshal TraceLine（其字段顺序与 hashableLine 略有差异：多了
		// CurrHash）。我们从 prev/curr 已经填好的 wire 反向输出时使用 TraceLine。
		b, err := marshalTraceLine(l)
		if err != nil {
			return nil, fmt.Errorf("marshal jsonl line %d: %w", i+1, err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// buildRedFlagsCSV 过滤 yellow / red 的裁决，输出 CSV（同样按 CSVColumns）。
func buildRedFlagsCSV(lines []trace.TraceLine) []byte {
	filtered := make([]trace.TraceLine, 0, len(lines))
	for _, l := range lines {
		switch l.Decision.RiskLevel {
		case model.RiskYellow, model.RiskRed:
			filtered = append(filtered, l)
		}
	}
	out, err := buildDecisionsCSV(filtered)
	if err != nil {
		// filter-only path：出现错误极不可能（CSV writer 写到 bytes.Buffer
		// 不会失败），保底返回空 CSV 头。
		return []byte(strings.Join(CSVColumns, ",") + "\n")
	}
	return out
}

// buildChecksums 输出 sha256sum 风格文本：每行 "<hex>  <name>"。
func buildChecksums(m map[string]string) []byte {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(m[n])
		b.WriteString("  ")
		b.WriteString(n)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// buildReadme 输出索引：每个附件用途 + 生成时间 + 操作者 + 总条目数 +
// 缺失源汇总。纯文本；中英文混排；占位 <OPERATOR> 留待生产替换。
func buildReadme(b Bundle, generatedAt time.Time) []byte {
	var sb strings.Builder
	sb.WriteString("multi-source-dispenser-explain · 飞检证据包 README\n")
	sb.WriteString("================================================\n\n")
	sb.WriteString("生成时间（UTC）: ")
	sb.WriteString(generatedAt.Format(time.RFC3339))
	sb.WriteByte('\n')
	op := b.Operator
	if op == "" {
		op = "<OPERATOR>"
	}
	sb.WriteString("操作者: ")
	sb.WriteString(op)
	sb.WriteByte('\n')
	sb.WriteString("裁决条目数: ")
	sb.WriteString(fmt.Sprintf("%d", len(b.Decisions)))
	sb.WriteByte('\n')

	// 红标条目数（统计信息，便于飞检一眼扫）
	yellow, red := 0, 0
	for _, l := range b.Decisions {
		switch l.Decision.RiskLevel {
		case model.RiskYellow:
			yellow++
		case model.RiskRed:
			red++
		}
	}
	sb.WriteString("  yellow: ")
	sb.WriteString(fmt.Sprintf("%d", yellow))
	sb.WriteString("    red: ")
	sb.WriteString(fmt.Sprintf("%d", red))
	sb.WriteString("\n\n")

	sb.WriteString("附件清单\n")
	sb.WriteString("--------\n")
	type entry struct {
		name, purpose string
	}
	entries := []entry{
		{CSVName, "裁决记录 CSV（每条 record 一行；列见 CSVColumns）"},
		{JSONLName, "裁决记录 JSONL（含 SM3/SHA-256 哈希链，可被 verifier 独立重算）"},
		{RedFlagsName, "红标记录 CSV（仅 risk_level=yellow 或 red）"},
		{ChecksumsName, "本包所有附件的 SHA-256（hex，空格分隔文件名）"},
		{ReadmeName, "本索引文件"},
	}
	for src := range b.Rules {
		entries = append(entries, entry{
			name:    RulePrefix + string(src) + ".yaml",
			purpose: string(src) + " 源规则原样回填",
		})
	}
	// 稳定输出顺序
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
	for _, e := range entries {
		sb.WriteString("- ")
		sb.WriteString(e.name)
		sb.WriteString(" : ")
		sb.WriteString(e.purpose)
		sb.WriteByte('\n')
	}
	return []byte(sb.String())
}

// joinRuleVersions 把 RuleVersion 列表用 "|" 拼成单格字符串，便于 CSV。
func joinRuleVersions(vs []model.RuleVersion) string {
	if len(vs) == 0 {
		return ""
	}
	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = string(v)
	}
	return strings.Join(parts, "|")
}

// joinRuleSources 把 RuleSource 列表用 "|" 拼成单格字符串。
func joinRuleSources(ss []model.RuleSource) string {
	if len(ss) == 0 {
		return ""
	}
	parts := make([]string, len(ss))
	for i, s := range ss {
		parts[i] = string(s)
	}
	return strings.Join(parts, "|")
}

// marshalTraceLine 抽取出来便于测试与 JSONL 拼装复用；为了避免 trace 包
// 已经设过 unexported 类型字段，这里直接走标准 encoding/json。TraceLine
// 的 PrevHash/CurrHash 已经在 wire 阶段被填好。
func marshalTraceLine(l trace.TraceLine) ([]byte, error) {
	return jsonMarshal(l)
}

// hashReader 辅助函数（导出供 verifier 用）：从 io.Reader 计算 SHA-256 hex。
func hashReader(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
