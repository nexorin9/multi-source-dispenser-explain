# M5 哈希链确定性证明 (task 34)

> M5 deep-dive · JSONL 哈希链 deterministic 性质的 4 个 invariant 证明与执行日志。
> 文件位置：`docs/hash_chain_determinism.md`
> 测试代码：`internal/trace/determinism_test.go`
> 跑测命令：`CGO_ENABLED=0 go test -count=1 -v ./internal/trace -run TestDeterminism`

## 为什么需要本文件

飞检证据包一旦发出去，第三方审计员在法律意义上必须能"独立重算"哈希链——
也就是说，仅凭 `out/evidence.zip` 内的 `decisions.jsonl` 与 `rules/*.yaml`，
任何人都能在另一台机器上得到完全相同的 `curr_hash` 序列。本文件给出的 4
个 invariant 是该独立验证性的工程底线；任何一项被破坏都意味着
`dispense verify --bundle` 失去意义。

task 10 已经用 `TestAppend_1000Lines_Reproducible` 给出过端到端可重现测试；
task 34 在此基础上补强为 4 个互锁的 invariant，并把"任意中间行 i 可重现"
与"赋值顺序无关"这两条工程纪律显式化。

## 4 个 invariant 速览

| # | invariant 名称 | 测试函数 | 状态 |
|---|---------------|----------|------|
| 1 | 同输入 100 次 → 同 curr_hash | `TestDeterminism_SameInput100Runs_SameHash` | ✅ PASS |
| 2 | JSON 字段顺序固定 → 同 hash | `TestDeterminism_JSONFieldOrderFixed` | ✅ PASS |
| 3 | 时间戳归零化 → 同 hash | `TestDeterminism_TimestampZeroed_FixedTimestamp` | ✅ PASS |
| 4 | 1000 行链式 → 任意中间行 hash 稳定 | `TestDeterminism_1000Lines_StableLastHash` | ✅ PASS |
| 辅 | wire JSON 逐字节一致（100 行） | `TestDeterminism_WireJSONExactBytes` | ✅ PASS |

## Invariant 1 · 同输入 100 次 → 同 curr_hash

**断言**：同一份 TraceLine 输入，连续调用 `Append` 100 次，每次独立
新建 writer 与 prevHash，100 次返回的 32 字节 curr_hash 必须两两完全
相等。

**实现要点**：

- 输入用 `fixedLineV1()`：record_id / drug_code / dispensed_at / decision
  全部 fixed，包括时间戳 `time.Date(2024, 1, 15, 9, 30, 0, 0, time.UTC)`
  —— `nanosec=0`、UTC 显式；
- prevHash 每次都用 `GenesisPrevHash()`（32 字节全零），避免链长漂移；
- 100 次循环中收集 `hashes[i]`，与 `hashes[0]` 严格 `require.Equal`。

**防止的退化**：

- 引入 `time.Now()` / `rand` / `map iteration` 等非确定性源；
- `time.Time` nanosec 漂移（caller 必须显式归零）；
- Go 版本升级导致 `encoding/json` 字段顺序发生变化（极不可能但本
  invariant 可立即报警）。

**结果**：

```
=== RUN   TestDeterminism_SameInput100Runs_SameHash
--- PASS: TestDeterminism_SameInput100Runs_SameHash (0.04s)
```

## Invariant 2 · JSON 字段顺序固定 → 同 hash

**断言**：两个 TraceLine 在"字段赋值顺序不同"但"语义完全一致"的情况下，
wire JSON（hashableLine 形式 + TraceLine 完整形式）必须逐字节一致，
进而 SM3 / SHA-256 哈希一致。

**实现要点**：

- `fixedLineV1()` 按 struct 字段声明顺序赋值（RecordID → DrugCode →
  DispensedAt → Decision）；
- `fixedLineV2()` 故意倒序赋值（DrugCode → RecordID → DispensedAt →
  Decision），并在 Decision 内同样倒序赋值（RiskLevel → Path →
  ReasonZh → RuleVersions → SourceFieldTrace）；
- 关键的"陷阱"：SourceFieldTrace 内的元素顺序 v1/v2 保持一致
  （national → provincial）——因为 slice 是顺序敏感的，本 invariant 只
  覆盖"结构体字段赋值顺序"维度，不覆盖"slice 内元素顺序"维度（后者
  由 M2 engine 的 internal 排序保证，见 task 26 invariant 1 解释）；
- 双重验证：
  1. `EncodeLineToHashInput(l1)` == `EncodeLineToHashInput(l2)`（hash input 字节一致）
  2. `Append(buf1, l1, ...)` == `Append(buf2, l2, ...)`（wire JSON 整体字节一致 + curr_hash 一致）
- 同时验证 SHA-256（`useSM3=false`）下同样成立。

**结果**：

```
=== RUN   TestDeterminism_JSONFieldOrderFixed
--- PASS: TestDeterminism_JSONFieldOrderFixed (0.00s)
```

## Invariant 3 · 时间戳归零化 → 同 hash

**断言**：用 `fixedTimestamp()`（nanosec=0、UTC 显式）时，50 次连续
Append 哈希一致；改用 nanosec=1 的"看似相同"时间时，哈希改变；切回
fixedTimestamp 后哈希恢复。

**实现要点**：

- 这一 invariant 的核心工程意图是**反向证明**"必须归零 nanosec"——
  不是"必须用 fixedTimestamp"这单一规则，而是"任何 nanosec 漂移都会
  破坏确定性"这一更底层的纪律；
- 三阶段：
  1. `base`（nanosec=0）连跑 50 次 → 全相等；
  2. `variant`（nanosec=1）单跑 → 必须与 base 不等；
  3. 再跑 `base` → 必须回到第一阶段的哈希。
- 第二阶段的 `require.NotEqual` 是关键：如果未来某个 Go 版本让
  `encoding/json` 在 marshal `time.Time` 时截掉 nanosec，本 invariant
  会失败报警，强制工程团队确认"JSON 时间格式是否真的丢了精度"。

**结果**：

```
=== RUN   TestDeterminism_TimestampZeroed_FixedTimestamp
--- PASS: TestDeterminism_TimestampZeroed_FixedTimestamp (0.02s)
```

## Invariant 4 · 1000 行链式 → 任意中间行 hash 稳定

**断言**：1000 行链式 Append 后，**任意一行 i 的 curr_hash 在两次独立
运行之间完全一致**，末行 curr_hash 形态合法（64 hex chars、非全零）。

**实现要点**：

- 1000 行 record_id 用 `fmt.Sprintf("%04d", i)`，drug_code 在 20 个占位
  药之间循环；
- 每行 DispensedAt = `fixed base + i seconds`，保证时间戳递增但全程
  nanosec=0；
- 两次独立运行 (`runOnce()` × 2) 各自产生 `[]string{1000 个 64-hex}`，
  再 `require.Equal` 逐元素比较；
- 比 task 10 的 `TestAppend_1000Lines_Reproducible` 更严格：
  - 仅比末行 → 4 个 invariant 比"任意中间行"；
  - 仅比 hex 字符串 → 4 个 invariant 把"中间行也一致"作为强约束。

**为什么是 1000**：spec 中飞检证据包常见规模（一天三班 × 数百摆药
流水）。N 太大（>5000）会让 CI 跑得慢，本 invariant 选择 1000 作为
"足够证明又不过度耗时"的折中——若 spec 升级到 ≥5000 行规模，本
invariant 的 N 应同步上调。

**结果**：

```
=== RUN   TestDeterminism_1000Lines_StableLastHash
--- PASS: TestDeterminism_1000Lines_StableLastHash (0.18s)
```

## 辅助 Invariant · wire JSON 逐字节一致

**断言**：100 行同一输入序列在两个独立 writer 上跑完 Append 后，整段
wire JSON 字节完全相同（包含 prev_hash / curr_hash 字段，因为二者
均为链式确定的）。

**工程意图**：直接证明"两份 evidence.zip 在同一 commit / config /
dispenses 输入下应字节级一致"——这是飞检 verify 端做"双 zip 比对"
的工程前提。

**结果**：

```
=== RUN   TestDeterminism_WireJSONExactBytes
--- PASS: TestDeterminism_WireJSONExactBytes (0.03s)
```

## 跑测总览

```
$ CGO_ENABLED=0 go test -count=1 -v ./internal/trace -run TestDeterminism
=== RUN   TestDeterminism_SameInput100Runs_SameHash
--- PASS: TestDeterminism_SameInput100Runs_SameHash (0.04s)
=== RUN   TestDeterminism_JSONFieldOrderFixed
--- PASS: TestDeterminism_JSONFieldOrderFixed (0.00s)
=== RUN   TestDeterminism_TimestampZeroed_FixedTimestamp
--- PASS: TestDeterminism_TimestampZeroed_FixedTimestamp (0.02s)
=== RUN   TestDeterminism_1000Lines_StableLastHash
--- PASS: TestDeterminism_1000Lines_StableLastHash (0.18s)
=== RUN   TestDeterminism_WireJSONExactBytes
--- PASS: TestDeterminism_WireJSONExactBytes (0.03s)
PASS
ok      multi-source-dispenser-explain/internal/trace   0.27s
```

## 反拟真纪律

- 所有 record_id / drug_code / patient 标识均为 `<EXAMPLE_*>` 占位；
- DispensedAt 显式使用 `time.Date(2024, 1, 15, 9, 30, 0, 0, time.UTC)`，
  不引用任何"真实"时间；
- rule_versions 用 `national/v2024.1` / `provincial/v2024.1` 等占位版本号；
- 1000 行测试集全部由 deterministic 程序生成，不引入外部数据源。

## 与其他模块的对接

- **task 10 writer_test.go**：基础 1000 行可重现测试。本文件在其之上
  补强为 4 个独立 invariant + 1 个辅助 invariant。
- **task 33 schema.go**：JSONL 行 schema 校验。schema 校验通过的 wire
  JSON 才能进入哈希链；本文件的 invariant 保证"校验通过且哈希一致"的
  双向属性。
- **task 11 / task 35 verifier.go**：飞检 verify 端的关键反查路径是
  "重算哈希链"，本文件的 invariant 是 verifier 工作的前提。
- **task 13 demo.sh scenario B**：演示验证 evidence.zip 时，依赖本文件
  保证 verifier 在第三方机器上能复算哈希链。

## 未来扩展

- 把 N 提到 5000 / 10000 进一步加压（当前 1000 已覆盖常规规模）；
- 把 invariant #1 改为 fuzz 形式（`testing/quick.Check`），与 task 26 的
  property test harness 对齐；
- 引入不同 Go 版本 / 不同 OS（linux/amd64 vs darwin/arm64）的 CI 矩阵
  cross-check——若结果不一致，立即报警。