// Package trace — writer.go：M5 全链路留痕，把每条 Decision 序列化为
// 一行 JSONL（JSON Lines），并按 SM3（默认）或 SHA-256（降级）维持一条
// 哈希链，使飞检证据包可被任何人重算验证。
//
// 数据形状（spec.md §M5 + research.md §审计与留痕）：
//
//	{
//	  "record_id": "<EXAMPLE_RECORD_*>",
//	  "drug_code": "<EXAMPLE_DRUG_*>",
//	  "dispensed_at": "2024-01-15T09:30:00Z",
//	  "decision": {
//	    "path": "甲类" | "乙类" | "自费_*" | "冲突_*" | "缺源_*" (12 类枚举),
//	    "rule_versions": ["national/v2024.1", "..."],
//	    "risk_level": "none" | "yellow" | "red",
//	    "reason_zh": "按 X；冲突=Y；…",
//	    "source_field_trace": [{"source":"provincial","field":"hospital_level","value":"二级","version":"v2024.1","is_critical":true}],
//	    "missing_sources": ["antibiotic"]
//	  },
//	  "prev_hash": "<64-hex 前一行 curr_hash，首行为 32 字节零的 hex>",
//	  "curr_hash": "<64-hex SM3(prev_hash || payload_without_curr_hash)>"
//	}
//
// 哈希链约定：
//   - 每行 curr_hash = HASH(prev_hash || payload_without_curr_hash)
//   - 哈希输入不含 curr_hash 字段本身，因此下一行的 prev_hash 完全由当前
//     行的 curr_hash 字段决定；wire 格式与哈希输入有受控差异，详见 Append。
//   - 首行 prev_hash = 32 字节全零（GenesisPrevHash 暴露）。
//   - 默认使用国密 SM3 (github.com/tjfoc/gmsm/sm3)；DISPENSE_SM3_ENABLED=off
//     时降级到 crypto/sha256，便于 SM3 不可用环境继续跑通。
//   - JSON 字段顺序由结构体声明顺序决定（Go encoding/json 保证），从而
//     "1000 行链式追加后 curr_hash 稳定可重现"（task 10 step 4）。
//
// 不引用任何第三方除 gmsm 外；不依赖 model 包以外的状态（避免循环）。
package trace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"time"

	"github.com/tjfoc/gmsm/sm3"

	"multi-source-dispenser-explain/internal/model"
)

// hashSizeBytes 是 SM3 与 SHA-256 的输出长度。两者均为 256-bit = 32 字节。
const hashSizeBytes = 32

// genesisHexLen = 64 chars = 32 bytes * 2 hex digits/byte。
const genesisHexLen = hashSizeBytes * 2

// TraceLine 是写入 JSONL 的一行。
//
// 字段顺序固定（按 spec.md §M5 + task 10 step 3）；append 时先填
// PrevHash、用占位 CurrHash 计算哈希、再把 CurrHash 写回，保证 wire
// 上的 prev/curr 与实际哈希链自洽。
type TraceLine struct {
	RecordID    string         `json:"record_id"`
	DrugCode    model.DrugCode `json:"drug_code"`
	DispensedAt time.Time      `json:"dispensed_at"`
	Decision    model.Decision `json:"decision"`
	PrevHash    string         `json:"prev_hash"`
	CurrHash    string         `json:"curr_hash"`
}

// hashableLine 是哈希输入专用的结构体：故意省略 CurrHash，避免哈希值
// 自身被纳入哈希输入（这会让 H(x) 形成不动点，对外暴露的 prev/curr
// 就失去溯源意义）。
type hashableLine struct {
	RecordID    string         `json:"record_id"`
	DrugCode    model.DrugCode `json:"drug_code"`
	DispensedAt time.Time      `json:"dispensed_at"`
	Decision    model.Decision `json:"decision"`
	PrevHash    string         `json:"prev_hash"`
}

// UseSM3Flag 是 CLI/上层传入的哈希算法开关。
//
//	true  → SM3（国密默认；task 2 已经在 .env.example 占位）
//	false → SHA-256（降级；DISPENSE_SM3_ENABLED=off 触发）
type UseSM3Flag bool

// GenesisPrevHash 返回首行的 prev_hash：32 字节全零。
//
// 暴露成包级函数是因为底层 verify（task 11 / task 35）也需要同一常量；
// 把它收敛在一处，比在 verify 包里再硬编码一遍更安全。
func GenesisPrevHash() []byte {
	b := make([]byte, hashSizeBytes)
	return b
}

// GenesisPrevHashHex 是上面 32 字节零的 hex 表示，方便断言 / 期望值。
func GenesisPrevHashHex() string {
	return hex.EncodeToString(GenesisPrevHash())
}

// newHasher 根据算法开关返回对应 hash.Hash。
// SM3 与 SHA-256 同样实现 hash.Hash 接口（io.Writer + Sum(b) []byte），
// 因此下面 Append 的流水线对两者完全对称。
func newHasher(useSM3 UseSM3Flag) hash.Hash {
	if useSM3 {
		return sm3.New()
	}
	return sha256.New()
}

// hashBytes 把 prevHash (32 bytes) 与 payload (JSON of hashableLine) 串接，
// 调用所选哈希函数，返回 32 字节摘要。
//
// 该函数不修改 prevHash 也不修改 payload；调用方负责填写 TraceLine 的
// PrevHash 字段为 hex.EncodeToString(prevHash)。
func hashBytes(prevHash, payload []byte, useSM3 UseSM3Flag) []byte {
	if len(prevHash) != hashSizeBytes {
		// 防御性：调用方传错长度时，不悄悄 padding 而是直接报 panic；
		// 上游 Append 应当从 GenesisPrevHash 或上一行的 CurrHash 派生。
		panic(fmt.Sprintf("trace: prevHash must be %d bytes, got %d", hashSizeBytes, len(prevHash)))
	}
	h := newHasher(useSM3)
	h.Write(prevHash)
	h.Write(payload)
	return h.Sum(nil)
}

// Append 把一条 Decision 序列化为 JSONL 写入 w，并按 SM3/SHA-256 维护哈希链。
//
// 参数:
//   - w:  输出流（os.File / bytes.Buffer / 任何 io.Writer）
//   - in: 已填好 RecordID / DrugCode / DispensedAt / Decision 四块的输入。
//          此函数会在内部补齐 PrevHash / CurrHash 两个字段再 marshal。
//   - prevHash: 前一行的 curr_hash 原始 32 字节；首行 = GenesisPrevHash()。
//   - useSM3:   true=SM3，false=SHA-256。
//
// 返回:
//   - newLine: 实际写入 w 的字节（含末尾 \n），便于上层做 dry-run 比对。
//   - newHash: 本行的 32 字节摘要（用于下一行的 prevHash），hex 形式在
//              in.CurrHash 字段内已可见。
//   - err:     JSON marshal / io.Writer 错误。
//
// 实现要点（task 10 spec）：
//  1. JSON 字段顺序固定（结构体顺序 + Go encoding/json 保证）。
//  2. 哈希输入 = prevHash || payload_without_curr_hash（hashableLine 形态）。
//  3. wire JSON 保留 curr_hash 字段，hex 编码已填好，使任意第三方只读
//     JSONL 即可独立重算哈希（task 11 verify 的前提）。
func Append(w io.Writer, in TraceLine, prevHash []byte, useSM3 UseSM3Flag) (newLine []byte, newHash []byte, err error) {
	if w == nil {
		return nil, nil, fmt.Errorf("trace: nil writer")
	}
	if len(prevHash) != hashSizeBytes {
		return nil, nil, fmt.Errorf("trace: prevHash must be %d bytes, got %d", hashSizeBytes, len(prevHash))
	}

	// 1) 填 PrevHash（hex）—— 哈希链上链索引，必须出现在 wire JSON 中。
	in.PrevHash = hex.EncodeToString(prevHash)

	// 2) 用 hashableLine（缺 CurrHash）marshal 出哈希输入。
	payload, err := json.Marshal(hashableLine{
		RecordID:    in.RecordID,
		DrugCode:    in.DrugCode,
		DispensedAt: in.DispensedAt,
		Decision:    in.Decision,
		PrevHash:    in.PrevHash,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("trace: marshal hash input: %w", err)
	}

	// 3) 算哈希。
	newHash = hashBytes(prevHash, payload, useSM3)
	in.CurrHash = hex.EncodeToString(newHash)

	// 4) 用 TraceLine（带 CurrHash）marshal 出 wire 格式。
	newLine, err = json.Marshal(in)
	if err != nil {
		return nil, nil, fmt.Errorf("trace: marshal wire: %w", err)
	}
	// 5) 末尾追加 \n，符合 JSONL 规范（每行一条记录）。
	newLine = append(newLine, '\n')
	if _, err := w.Write(newLine); err != nil {
		return nil, nil, fmt.Errorf("trace: write: %w", err)
	}
	return newLine, newHash, nil
}

// EncodeLineToHashInput 只在测试 / verify 侧需要：给定一条 TraceLine
// （PrevHash 已填、CurrHash 暂时可空），返回其哈希输入的字节视图，用于
// 重算并对比。
func EncodeLineToHashInput(in TraceLine) ([]byte, error) {
	return json.Marshal(hashableLine{
		RecordID:    in.RecordID,
		DrugCode:    in.DrugCode,
		DispensedAt: in.DispensedAt,
		Decision:    in.Decision,
		PrevHash:    in.PrevHash,
	})
}
