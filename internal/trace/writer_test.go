// Package trace — writer_test.go：4 个用例覆盖 task 10 step 4 要求的全部
// 端到端契约：
//
//  1. 首行 prev_hash=全零 → Append 后 wire 上首行 prev_hash 字段为 32 字节
//     零的 hex 编码（64 chars "0…"），便于飞检 verify 端识别 chain head。
//  2. 哈希链连续两行 prev/cur 正确 → 第二行 prev_hash 字段 = 第一行
//     curr_hash 字段（wire hex 自洽），且内部 hashBytes 与 wire 自洽。
//  3. SM3 开关切换 → useSM3=true 产出与 false 产出的 curr_hash 不同；
//     并且同开关下重算（hashBytes(input, useSM3)）与 wire curr_hash 一致。
//  4. 1000 行链式追加后 curr_hash 稳定（可重现） → 同输入连跑 N 次，
//     第 1000 行的 curr_hash 字段一模一样（json.Marshal 字段顺序 + time
//     格式 + hash input 确定性三件套保证）。
package trace

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"multi-source-dispenser-explain/internal/model"
)

// sampleDecision 是一条"甲类 clean"的合成 Decision，足够覆盖 JSONL
// 序列化路径（path / risk / reason / rule_versions / source_field_trace /
// missing_sources 全部 6 字段 + 嵌套数组字段均出现）。
func sampleDecision() model.Decision {
	return model.Decision{
		Path:      model.PathJia,
		RiskLevel: model.RiskNone,
		ReasonZh:  "按甲类；规则匹配；无冲突",
		RuleVersions: []model.RuleVersion{
			model.RuleVersion("national/v2024.1"),
			model.RuleVersion("provincial/v2024.1"),
			model.RuleVersion("hospital_formulary/v2024.3"),
		},
		SourceFieldTrace: []model.SourceFieldTrace{
			{
				Source:    model.SourceNational,
				Field:     "reimburse_class",
				Value:     "甲类",
				Version:   model.RuleVersion("national/v2024.1"),
				IsCritical: true,
			},
			{
				Source:    model.SourceProvincial,
				Field:     "reimburse_class",
				Value:     "甲类",
				Version:   model.RuleVersion("provincial/v2024.1"),
				IsCritical: true,
			},
		},
		MissingSources: nil,
	}
}

// fixedRecord 用确定性时间戳，避免 time.Now 的 sub-nsec 抖动。
func fixedRecord(id string) TraceLine {
	return TraceLine{
		RecordID:    "<EXAMPLE_RECORD_" + id + ">",
		DrugCode:    model.DrugCode("<EXAMPLE_DRUG_001>"),
		DispensedAt: time.Date(2024, 1, 15, 9, 30, 0, 0, time.UTC),
		Decision:    sampleDecision(),
	}
}

// TestAppend_FirstLine_PrevHashIs32ZerosHex —— 用例 1：
//
// 验证 Append 在 prevHash 参数 = GenesisPrevHash() 时，wire JSON 上的
// prev_hash 字段正是 64 chars 的全零字符串。
func TestAppend_FirstLine_PrevHashIs32ZerosHex(t *testing.T) {
	var buf bytes.Buffer
	in := fixedRecord("001")

	_, newHash, err := Append(&buf, in, GenesisPrevHash(), true)
	require.NoError(t, err)
	require.Len(t, newHash, hashSizeBytes, "newHash must be exactly %d bytes", hashSizeBytes)
	require.NotEqual(t, bytes.Repeat([]byte{0}, hashSizeBytes), newHash,
		"首行 curr_hash 不应是全零（哈希链已经走过一次摘要）")

	// 反序列化 wire JSON 验证 prev_hash 字段值。
	var got TraceLine
	require.NoError(t, json.Unmarshal(bytes.TrimRight(buf.Bytes(), "\n"), &got))
	require.Equal(t, GenesisPrevHashHex(), got.PrevHash,
		"首行 prev_hash 字段必须是 64 chars 全零 hex")
	require.Equal(t, hex.EncodeToString(newHash), got.CurrHash,
		"curr_hash 字段值应等于 Append 返回的新哈希 hex")
	// 防御性：curr_hash 不应是 64 chars 全零，否则"首行"与"次行"无法区分。
	require.NotEqual(t, strings.Repeat("0", genesisHexLen), got.CurrHash,
		"首行 curr_hash 不应是全零 hex")

	// 确保 wire JSON 只占一行（JSONL 规范）。
	require.Equal(t, 1, bytes.Count(buf.Bytes(), []byte{'\n'}),
		"首行 buf 末尾应只有一个换行")
}

// TestAppend_HashChainPrevCurLink —— 用例 2：
//
// 连续追加两行，验证：
//   - 行 2 的 prev_hash == 行 1 的 curr_hash（wire hex 自洽）
//   - 使用 hashBytes(prev+payload) 独立重算结果与 wire curr_hash 一致
func TestAppend_HashChainPrevCurLink(t *testing.T) {
	var buf bytes.Buffer
	prev := GenesisPrevHash()

	line1 := fixedRecord("001")
	wire1, hash1, err := Append(&buf, line1, prev, true)
	require.NoError(t, err)

	line2 := fixedRecord("002")
	_, hash2, err := Append(&buf, line2, hash1, true)
	require.NoError(t, err)

	// 切两行 JSON，去末尾换行后逐行 unmarshal。
	rawLines := bytes.Split(bytes.TrimRight(buf.Bytes(), "\n"), []byte{'\n'})
	require.Len(t, rawLines, 2, "应有两行 JSONL")

	var got1, got2 TraceLine
	require.NoError(t, json.Unmarshal(rawLines[0], &got1))
	require.NoError(t, json.Unmarshal(rawLines[1], &got2))

	// 自洽：行 2 prev_hash == 行 1 curr_hash
	require.Equal(t, got1.CurrHash, got2.PrevHash,
		"行 2 prev_hash 必须等于行 1 curr_hash（wire hex 自洽）")

	// 自洽：行 1 curr_hash == 返回值 hash1 的 hex
	require.Equal(t, hex.EncodeToString(hash1), got1.CurrHash)
	// 自洽：行 2 curr_hash == 返回值 hash2 的 hex
	require.Equal(t, hex.EncodeToString(hash2), got2.CurrHash)
	require.NotEqual(t, hash1, hash2, "不同输入不应产生相同摘要")

	// 独立重算：用 EncodeLineToHashInput 重构行 2 的 payload，重算哈希
	// 应该等于 hash2（前提是 PrevHash 字段已填好）。
	payload2, err := EncodeLineToHashInput(TraceLine{
		RecordID:    got2.RecordID,
		DrugCode:    got2.DrugCode,
		DispensedAt: got2.DispensedAt,
		Decision:    got2.Decision,
		PrevHash:    got2.PrevHash,
	})
	require.NoError(t, err)
	recomputed := hashBytes(hash1, payload2, true)
	require.Equal(t, hash2, recomputed, "用 payload 重算的哈希必须与 Append 返回值一致")

	// wire 长度合理：每行 > 100 字节（小 json 也应该有 4 个字段）
	require.Greater(t, len(wire1), 100, "第 1 行 JSON 长度应显著大于 0")
}

// TestAppend_SM3VsSHA256Switch —— 用例 3：
//
// 同一输入在 useSM3=true 与 false 下得到不同 curr_hash；两个互斥（同一
// 算法下重算应与 wire 一致）。SM3 与 SHA-256 在固定输入下不会产生碰撞，
// 因此一旦算法不同，hash 必然不同。
func TestAppend_SM3VsSHA256Switch(t *testing.T) {
	in := fixedRecord("003")

	var bufSM3 bytes.Buffer
	_, hashSM3, err := Append(&bufSM3, in, GenesisPrevHash(), true)
	require.NoError(t, err)

	var bufSHA bytes.Buffer
	_, hashSHA, err := Append(&bufSHA, in, GenesisPrevHash(), false)
	require.NoError(t, err)

	require.NotEqual(t, hashSM3, hashSHA, "SM3 与 SHA-256 对同输入应得到不同摘要")

	// 同算法独立重算应等于 wire。
	var gotSM3 TraceLine
	require.NoError(t, json.Unmarshal(bytes.TrimRight(bufSM3.Bytes(), "\n"), &gotSM3))
	require.Equal(t, hex.EncodeToString(hashSM3), gotSM3.CurrHash)

	var gotSHA TraceLine
	require.NoError(t, json.Unmarshal(bytes.TrimRight(bufSHA.Bytes(), "\n"), &gotSHA))
	require.Equal(t, hex.EncodeToString(hashSHA), gotSHA.CurrHash)

	// wire 上 prev_hash 均为全零，因为都是首行。
	require.Equal(t, GenesisPrevHashHex(), gotSM3.PrevHash)
	require.Equal(t, GenesisPrevHashHex(), gotSHA.PrevHash)

	// 反向：把 wire JSON 喂回 hashBytes(SM3) 应得到与 hashSM3 一致；
	// 喂回 hashBytes(SHA256) 也一致。
	payload, err := EncodeLineToHashInput(TraceLine{
		RecordID:    gotSM3.RecordID,
		DrugCode:    gotSM3.DrugCode,
		DispensedAt: gotSM3.DispensedAt,
		Decision:    gotSM3.Decision,
		PrevHash:    gotSM3.PrevHash,
	})
	require.NoError(t, err)
	prev := GenesisPrevHash()
	require.Equal(t, hashSM3, hashBytes(prev, payload, true), "wire 反向 SM3 重算应一致")
	require.Equal(t, hashSHA, hashBytes(prev, payload, false), "wire 反向 SHA256 重算应一致")
}

// TestAppend_1000Lines_Reproducible —— 用例 4：
//
// 1000 行链式追加后，每一行的 curr_hash（包括末行）应当 deterministic：
//
//   - 同一份输入序列，运行两次 → 两份 buffer 末行 curr_hash 必须一致
//   - 末行之前的某行（例如第 500 行）的 curr_hash 在两次运行间也必须一致
//
// 实现：在两个独立的 writer 上各自跑相同的 Append 流程，逐行比较。
// 不引入 fuzz / sleep，避免 fragile。
func TestAppend_1000Lines_Reproducible(t *testing.T) {
	const N = 1000

	run := func() (lastHash []byte, intermediates [3][]byte) {
		var buf bytes.Buffer
		prev := GenesisPrevHash()
		// 抽 3 个锚点（1, 500, 1000），保证首/中/末哈希都参与比较。
		checkpoints := map[int]bool{1: true, N / 2: true, N: true}
		var (
			first, mid, last []byte
		)
		for i := 1; i <= N; i++ {
			rec := fixedRecord(strings.Repeat("x", 0)) // 与本次 N 无关，使用固定 record
			// 让 record_id 也参与差异化，便于 1000 行间 hash 各不相同。
			rec.RecordID = "<EXAMPLE_BULK_" + formatID(i) + ">"
			_, h, err := Append(&buf, rec, prev, true)
			require.NoError(t, err)
			prev = h
			if checkpoints[i] {
				switch i {
				case 1:
					first = append(first[:0], h...)
				case N / 2:
					mid = append(mid[:0], h...)
				case N:
					last = append(last[:0], h...)
				}
			}
		}
		return prev, [3][]byte{first, mid, last}
	}

	hLast1, anchors1 := run()
	hLast2, anchors2 := run()

	require.Equal(t, hLast1, hLast2, "1000 行链式末行哈希两次跑必须一致")
	require.Equal(t, anchors1, anchors2, "1/500/1000 三处锚点哈希两次跑必须一致")
	require.Greater(t, len(hLast1), 0)
}

// formatID 把 1..N 格式化为 4 位零填充字符串；让 record_id 视觉上对齐。
func formatID(i int) string {
	const width = 4
	s := []byte(strings.Repeat("0", width))
	digits := []byte(fmtInt(i))
	for j := range digits {
		s[width-len(digits)+j] = digits[j]
	}
	return string(s)
}

// fmtInt 是 strconv.Itoa 的内联版（避免在该小测试文件里 import 列表变长）。
func fmtInt(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}
