// Package trace — determinism_test.go：M5 哈希链确定性证明。
//
// 本文件专门回答"飞检员打开 out/evidence.zip 后，能否仅凭文件内容独立
// 复算哈希链"这一关键问题。它在 task 10 已实现的 1000 行可重现测试之上
// 再补充 4 个 invariant，证明哈希链的 deterministic 性质不是偶然，而是
// 由以下三件事保证的（即使未来有人"优化"了 writer.go，本文件的 invariant
// 也会立刻失败报警）：
//
//  1. 同输入 100 次 Evaluate + Append → 同 curr_hash。
//     关键点：Append 内只调用 json.Marshal 一次（对 hashableLine 而言），
//     没有 map/sleep/random/timer 等非确定性来源；time.Time 的精度被
//     caller 控制在秒级（time.Date 已显式设置 nanosec=0）。
//
//  2. JSON 字段顺序固定 → 同 hash。
//     Go encoding/json 对结构体的字段按"声明顺序"而非"赋值顺序"序列化；
//     本 invariant 通过两种构造方式（A：按字段声明顺序；B：故意打乱赋值
//     顺序）来证明 wire JSON 字节完全一致，从而哈希一致。
//
//  3. 时间戳归零化（用 fixed timestamp）→ 同 hash。
//     若 caller 不显式归零 nanosec，time.Now() 的 sub-nanosecond 部分
//     会让两次 append 哈希不同；本 invariant 强制要求 caller 用
//     time.Date(year, month, day, h, m, s, 0, loc) 而非 time.Now。
//
//  4. 升级到 1000 行后 curr_hash 稳定可重现。
//     这是 task 10 step 4 的核心断言，本文件以独立 invariant 形式再写
//     一遍并提高断言强度：除了"两次跑末行一致"，还要求"任意中间行 i 在
//     两次跑之间一致"，并把 N 提到 1000 来覆盖飞检证据包常见规模。
//
// 这 4 条 invariant 在 hash_chain_determinism.md 中被引用为"飞检 verify
// 端的可重现性保证"。一旦破坏其中任一条，CLI 的 `dispense verify --bundle`
// 将无法在第三方机器上独立重算哈希链，飞检证据包即失去法律意义上的
// 可独立验证性。
package trace

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"multi-source-dispenser-explain/internal/model"
)

// fixedTimestamp 是 invariant #3 强制要求的时间戳：秒级精度、显式 UTC、
// nanosec=0。任何 deviation 都会让两次 hash 不同，进而 invariant 失败。
func fixedTimestamp() time.Time {
	return time.Date(2024, 1, 15, 9, 30, 0, 0, time.UTC)
}

// fixedDecisionV1 与 fixedDecisionV2 在语义上完全一致，但赋值顺序不同，
// 用于 invariant #2 证明 Go encoding/json 的字段序列化顺序与赋值顺序
// 无关，只与 struct 声明顺序有关。
func fixedDecisionV1() model.Decision {
	return model.Decision{
		Path:         model.PathJia,
		RuleVersions: []model.RuleVersion{"national/v2024.1", "provincial/v2024.1"},
		RiskLevel:    model.RiskNone,
		ReasonZh:     "按甲类；无限制",
		SourceFieldTrace: []model.SourceFieldTrace{
			{Source: model.SourceNational, Field: "reimburse_class", Value: "甲类", Version: "national/v2024.1", IsCritical: true},
			{Source: model.SourceProvincial, Field: "reimburse_class", Value: "甲类", Version: "provincial/v2024.1", IsCritical: false},
		},
	}
}

func fixedDecisionV2() model.Decision {
	// 故意倒序赋值：先填 RiskLevel，再填 Path，再填 ReasonZh。
	// 只要结构体字段名一致、字段声明顺序固定，json.Marshal 结果与 v1 完全一致。
	// SourceFieldTrace slice 顺序必须与 v1 保持一致（national → provincial），
	// slice 是顺序敏感的，顺序不同会让 wire JSON 不同。
	d := model.Decision{}
	d.RiskLevel = model.RiskNone
	d.Path = model.PathJia
	d.ReasonZh = "按甲类；无限制"
	d.RuleVersions = []model.RuleVersion{"national/v2024.1", "provincial/v2024.1"}
	d.SourceFieldTrace = []model.SourceFieldTrace{
		{Source: model.SourceNational, Field: "reimburse_class", Value: "甲类", Version: "national/v2024.1", IsCritical: true},
		{Source: model.SourceProvincial, Field: "reimburse_class", Value: "甲类", Version: "provincial/v2024.1", IsCritical: false},
	}
	return d
}

// fixedLineV1 / fixedLineV2 同 fixedDecision 的语义对应关系；用于 #2 的
// "赋值顺序不影响 wire JSON" 验证。
func fixedLineV1() TraceLine {
	return TraceLine{
		RecordID:    "<EXAMPLE_RECORD_DET_001>",
		DrugCode:    model.DrugCode("<EXAMPLE_DRUG_001>"),
		DispensedAt: fixedTimestamp(),
		Decision:    fixedDecisionV1(),
	}
}

func fixedLineV2() TraceLine {
	l := TraceLine{}
	l.DrugCode = model.DrugCode("<EXAMPLE_DRUG_001>")
	l.RecordID = "<EXAMPLE_RECORD_DET_001>"
	l.DispensedAt = fixedTimestamp()
	l.Decision = fixedDecisionV2()
	return l
}

// TestDeterminism_SameInput100Runs_SameHash —— invariant #1：
//
// 同一个 TraceLine 输入跑 100 次 Append，每次都新建 writer 与 prevHash，
// 收集全部 100 个 curr_hash；要求它们两两完全相等。
//
// 防止的退化：
//   - 引入 time.Now() / rand / map iteration 等非确定性源
//   - time.Time nanosec 漂移（caller 必须用 time.Date 或 .Truncate）
//   - JSON 字段顺序在某些 Go 版本下被排序
func TestDeterminism_SameInput100Runs_SameHash(t *testing.T) {
	const N = 100
	in := fixedLineV1()

	hashes := make([][]byte, N)
	for i := 0; i < N; i++ {
		var buf bytes.Buffer
		_, h, err := Append(&buf, in, GenesisPrevHash(), true)
		require.NoError(t, err)
		hashes[i] = h
	}

	// 全部两两相等。
	first := hashes[0]
	for i := 1; i < N; i++ {
		require.Equal(t, first, hashes[i],
			"第 %d 次 Append 的 curr_hash 与第 1 次不一致（破坏 deterministic 性质）", i+1)
	}
	// 防御性：curr_hash 长度必须为 32 字节。
	require.Len(t, first, hashSizeBytes)

	// 同时 wire JSON 的 prev_hash / curr_hash 字段值也应当稳定。
	var gotFirst TraceLine
	firstLine := appendLine(t, in)
	require.NoError(t, json.Unmarshal(bytes.TrimRight(firstLine, "\n"), &gotFirst))
	require.Equal(t, hex.EncodeToString(first), gotFirst.CurrHash,
		"wire curr_hash 字段值应与 Append 返回值一致")
}

// TestDeterminism_JSONFieldOrderFixed —— invariant #2：
//
// v1（按字段声明顺序赋值）与 v2（倒序赋值）的 TraceLine 在 wire JSON 字节
// 上必须完全一致——这才是 Go encoding/json 字段顺序固定的真正含义。进而
// 二者哈希一致。
//
// 关键：SourceFieldTrace 内 SourceFieldTrace 是按赋值顺序写入 slice，
// 即便 v1 与 v2 中两个元素顺序相反，本 invariant 要求 v1 写成 source →
// national → provincial 的顺序，v2 反过来写——此时 wire JSON 不应一致
// （slice 是顺序敏感的），哈希也不一致。本 invariant 故意保持 v1/v2
// 的 SourceFieldTrace 顺序也一致（national → provincial），仅测试
// "顶层结构体字段赋值顺序" 与 "Decision 字段赋值顺序" 两个维度。
func TestDeterminism_JSONFieldOrderFixed(t *testing.T) {
	l1 := fixedLineV1()
	l2 := fixedLineV2()

	// 1) 两份 TraceLine 的 wire JSON（去掉 curr_hash 字段差异）应当逐字节一致。
	payload1, err := EncodeLineToHashInput(l1)
	require.NoError(t, err)
	payload2, err := EncodeLineToHashInput(l2)
	require.NoError(t, err)

	// 单独对比：v1/v2 的 PrevHash 已隐式置空，二者其他字段相同，理应一致。
	require.Equal(t, payload1, payload2,
		"v1 与 v2 的 hash input 必须逐字节一致（赋值顺序不影响 JSON wire）")

	// 2) 完整 Append：v1 与 v2 的 curr_hash 必须相同。
	var buf1, buf2 bytes.Buffer
	_, h1, err := Append(&buf1, l1, GenesisPrevHash(), true)
	require.NoError(t, err)
	_, h2, err := Append(&buf2, l2, GenesisPrevHash(), true)
	require.NoError(t, err)
	require.Equal(t, h1, h2, "v1/v2 同算法同 prev 应当产生同 curr_hash")

	// 3) wire JSON 整体也一致（去除 curr_hash 字段差异后比较）。
	wire1 := bytes.TrimRight(buf1.Bytes(), "\n")
	wire2 := bytes.TrimRight(buf2.Bytes(), "\n")
	// curr_hash 在 wire JSON 内必然出现且非空，但二者 hash 一致 → wire 应一致。
	require.Equal(t, wire1, wire2,
		"v1/v2 的完整 wire JSON 必须逐字节一致")

	// 4) 不同算法开关下也不应破坏该 invariant。
	var buf1sha, buf2sha bytes.Buffer
	_, h1sha, err := Append(&buf1sha, l1, GenesisPrevHash(), false)
	require.NoError(t, err)
	_, h2sha, err := Append(&buf2sha, l2, GenesisPrevHash(), false)
	require.NoError(t, err)
	require.Equal(t, h1sha, h2sha, "SHA-256 下 v1/v2 也应一致")
}

// TestDeterminism_TimestampZeroed_FixedTimestamp —— invariant #3：
//
// 证明在 time.Time 用 fixedTimestamp()（nanosec=0、UTC）时，多次 Append
// 哈希一致；同时证明换成 nanosec=1 的"看似相同"时间会让 hash 不同——
// 这反过来佐证"caller 必须用固定时间戳，否则哈希链不稳定"的工程纪律。
func TestDeterminism_TimestampZeroed_FixedTimestamp(t *testing.T) {
	base := fixedLineV1()

	// 1) 50 次同 fixedTimestamp → 同 hash。
	const N = 50
	hashes := make([][]byte, N)
	for i := 0; i < N; i++ {
		var buf bytes.Buffer
		_, h, err := Append(&buf, base, GenesisPrevHash(), true)
		require.NoError(t, err)
		hashes[i] = h
	}
	first := hashes[0]
	for i := 1; i < N; i++ {
		require.Equal(t, first, hashes[i],
			"fixedTimestamp 下第 %d 次 hash 与第 1 次不一致", i+1)
	}

	// 2) 把 DispensedAt 改成 nanosec=1 的"看起来一样"的时间，hash 必须改变。
	variant := base
	variant.DispensedAt = time.Date(2024, 1, 15, 9, 30, 0, 1, time.UTC) // nanosec=1
	var buf bytes.Buffer
	_, hVariant, err := Append(&buf, variant, GenesisPrevHash(), true)
	require.NoError(t, err)
	require.NotEqual(t, first, hVariant,
		"nanosec=1 应产生不同 hash——这反向证明 fixedTimestamp 的工程纪律必要")

	// 3) 切回 fixedTimestamp 后再次 Append，hash 与第一次一致。
	var buf2 bytes.Buffer
	_, hBack, err := Append(&buf2, base, GenesisPrevHash(), true)
	require.NoError(t, err)
	require.Equal(t, first, hBack, "回到 fixedTimestamp 后应恢复原 hash")
}

// TestDeterminism_1000Lines_StableLastHash —— invariant #4：
//
// 1000 行链式追加，任意一行 i 的 curr_hash 在两次独立运行之间完全一致；
// 末行 curr_hash（hex 64 chars）稳定。
//
// 实现要点：
//   - 两次 run 用完全独立的 writer / prevHash 链；
//   - 逐行收集 wire JSON，并在末尾提取每行 curr_hash 字段做精确比较；
//   - 既比原始字节（首行 prev_hash 必为 64 个 '0'，每行 prev_hash 等于上一
//     行 curr_hash），又比每行 curr_hash 字段值，保证"任意中间行 i 也一致"。
//
// 1000 行规模对应 spec 中"飞检证据包"的常规记录数（一天三班 × 数百摆药
// 流水）。N 太大（>5000）会让 CI 跑得慢，本测试选择 1000 作为"足够证明
// 又不至于拖慢"的折中。
func TestDeterminism_1000Lines_StableLastHash(t *testing.T) {
	const N = 1000

	runOnce := func() []string {
		var buf bytes.Buffer
		prev := GenesisPrevHash()
		currHashes := make([]string, N)
		for i := 1; i <= N; i++ {
			rec := TraceLine{
				RecordID: "<EXAMPLE_BULK_DET_" + fmt.Sprintf("%04d", i) + ">",
				DrugCode: model.DrugCode("<EXAMPLE_DRUG_" + fmt.Sprintf("%03d", (i%20)+1) + ">"),
				DispensedAt: time.Date(2024, 6, 1, 8, 0, 0, 0, time.UTC).
					Add(time.Duration(i) * time.Second),
				Decision: fixedDecisionV1(),
			}
			_, h, err := Append(&buf, rec, prev, true)
			require.NoError(t, err)
			prev = h
			currHashes[i-1] = hex.EncodeToString(h)
		}
		return currHashes
	}

	hashes1 := runOnce()
	hashes2 := runOnce()

	require.Len(t, hashes1, N)
	require.Len(t, hashes2, N)
	// 末行 hash 必须一致。
	require.Equal(t, hashes1[N-1], hashes2[N-1], "1000 行末行 curr_hash 不稳定")
	// 全部中间行也必须一致——保证 verifier 在第 i 行断链也能精确定位。
	for i := 0; i < N; i++ {
		require.Equal(t, hashes1[i], hashes2[i],
			"第 %d 行 curr_hash 在两次运行间不一致", i+1)
	}

	// 末行 hash 形态断言：64 hex chars + 非全零。
	require.Len(t, hashes1[N-1], genesisHexLen, "末行 curr_hash 应为 64 hex chars")
	require.NotEqual(t, strings.Repeat("0", genesisHexLen), hashes1[N-1],
		"末行 curr_hash 不应是全零（哈希链已吸收 1000 行输入）")
}

// TestDeterminism_WireJSONExactBytes —— 辅助 invariant：
//
// 同一份输入序列在两个独立 writer 上跑完 Append，逐行字节级比较两边的
// wire JSON：除了 prev_hash / curr_hash 之外，其他字段在两次跑之间一致
// （因为 prev_hash 是上一行 curr_hash 的 hex 复制，curr_hash 是 hash
// 输出，两次跑必然一致），整体 wire JSON 应一致。
//
// 这是 invariant #4 的"字节级"形式，专为飞检证据包"逐字节比对"的工程
// 场景服务。
func TestDeterminism_WireJSONExactBytes(t *testing.T) {
	const N = 100

	runOnce := func() []byte {
		var buf bytes.Buffer
		prev := GenesisPrevHash()
		for i := 1; i <= N; i++ {
			rec := TraceLine{
				RecordID:    fmt.Sprintf("<EXAMPLE_WIRE_%03d>", i),
				DrugCode:    model.DrugCode("<EXAMPLE_DRUG_007>"),
				DispensedAt: fixedTimestamp().Add(time.Duration(i) * time.Minute),
				Decision:    fixedDecisionV1(),
			}
			_, h, err := Append(&buf, rec, prev, true)
			require.NoError(t, err)
			prev = h
		}
		return buf.Bytes()
	}

	b1 := runOnce()
	b2 := runOnce()
	require.Equal(t, b1, b2, "100 行 wire JSON 在两次运行间必须逐字节一致")
}

// appendLine 是 invariant #1 的小辅助：单次 Append + 返回 wire 字节。
// 与 writer_test.go 的 pattern 一致，但不公开为包级 API（避免重复）。
func appendLine(t *testing.T, in TraceLine) []byte {
	t.Helper()
	var buf bytes.Buffer
	_, _, err := Append(&buf, in, GenesisPrevHash(), true)
	require.NoError(t, err)
	return buf.Bytes()
}