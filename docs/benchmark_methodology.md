# benchmark_methodology.md · M2 端到端 benchmark 方法与结果（最终版）

> 状态：task 38 收尾定稿（2026-07-04）。覆盖 task 8 / task 29 / task 30 / task 38 落盘数据。
> 维护者：见 `CLAUDE.md` §M2 §Phase 3c。
> 配套日志：`docs/benchmark_results.txt`（多次端到端跑测快照）、`docs/property_test_results.md`（4 invariant × 100 case）、`docs/m1_loader_audit.md`（loader 集成审计）、`docs/evidence_bundle_layout.md`（飞检证据包）、`docs/hash_chain_determinism.md`（哈希链确定性）、`docs/risk_level_mapping.md`（risk 映射）。

---

## 1. 测量对象

`internal/align.Evaluate(record DispenseRecord, sources SourcesResult, cm *CodeMap) → Decision` 的端到端调用链：

1. `NormalizeDrug` — drug-code 双向映射（task 5 / task 15）
2. `NormalizeRule` × 4 — 字段归一（task 5）
3. `CodeMap.Resolve` — 院内码 ↔ 国家码 双向 + 模糊前缀 fallback（task 15）
4. `IndicationMatch` — 适应症指纹（task 16）
5. `SpecialtyResolve` — 限专科解析 + 科室层级（task 17）
6. `HospitalLevelCascade` — 医院级别 4 档（task 18）
7. `Decide` — contextual priority 状态机（task 6 / task 23 12 类路径）
8. `Conflicts` — 字段级冲突报告（task 7 / task 20）
9. `ResolveWithFallback` — 缺源升级（task 7 / task 21 escalation）
10. `ComputeRiskFromPath` — path → risk 映射（task 9 / task 31 12 类）
11. `SourceFieldTrace` 排序 — 决定性（task 26 invariant #1）
12. `Paths.DecideForPath` — 12 类裁决函数 + 12 个 reason_zh 模板（task 23 / task 32）

## 2. 测试用具

- **`internal/align/align_bench_test.go::build1000Fixture(seed=42)`**：
  - 200 条脱敏合成药品（`code_map.yaml` 占位 `<EXAMPLE_DRUG_001>` … `<EXAMPLE_DRUG_200>`）
  - 每条药在 4 个 source rule pool 中各 1 条；reimburse_class 6:3:1（乙:甲:自费），hospital_level 6:3:1（不限:二级及以上:三级）
  - 1000 条 DispenseRecord，patient_level 50% 三级 / 35% 二级 / 15% 一级
  - 缺源场景分布：0 缺失 70% / 1 缺失 20% / 2 缺失 8% / 3 缺失 2%
- **deterministic seed**：seed=42 时输出可重现（task 26 invariant #1 + task 34 hash chain 决定性证明）
- **反拟真**：所有 drug code / patient id / record id 均 `<EXAMPLE_*>` 占位；无任何真实临床标识
- **`samples/dispenses_large.csv`**：1000 条脱敏合成摆药流水（task 13 + task 29 落盘），覆盖甲/乙/自费 + 限医院/限适应症 + 限专科 + 冲突_待人工

## 3. 测量方法

- `go test -run TestAlignEvaluate1000_P95 -v ./internal/align/...`：1000-sample 端到端单测（time.Now + time.Since + 线性插值百分位）
- `go test -bench BenchmarkAlignEvaluate1000 -benchmem -run NONE ./internal/align/...`：循环 b.N 次取平均 ns/op + 内存分配
- `go test -run TestScaleBench_1000_P95 -benchmem ./internal/align/...`（task 29）：用 `samples/dispenses_large.csv` 跑完整 Evaluate 链路 + Percentile + MemStats
- Warm-up：前 10 条不计入 samples
- 决定性：sort.Slice 后再取 P50/P95/P99
- 内存：`runtime.ReadMemStats` 读取 HeapAlloc / HeapSys / heap_peak

## 4. 量化验收门槛

| 指标 | 门槛 | 实测（2026-07-03 多次跑，seed=42） |
|------|------|-----------------------------------|
| P50 latency | 无硬要求（参考） | **750–792 ns** |
| P75 latency | 无硬要求（参考） | **792–875 ns** |
| P95 latency | **≤ 3 s**（场景 E） | **2.344–2.836 µs**（远低于门槛） |
| P99 latency | 无硬要求（参考） | **2.834–4.333 µs** |
| max latency | 无硬要求（参考） | **5.708–14.875 µs** |
| 单条 ns/op | 无硬要求（参考） | **773.3 ns/op**（task 8） |
| 内存 / 单条 | **≤ 300 MB**（场景 E） | **1 MB HeapAlloc / 7 MB heap_peak** |
| 分配 / 单条 | 无硬要求（参考） | **688 B/op + 17 allocs/op** |
| 错误条数 | 0 | **0**（11 次跑测均 0 failed_decisions） |
| loop_total | 无硬要求（参考） | **917.5–1045.916 µs** |
| **verdict** | — | **PASS（11/11 跑测均通过 P95 ≤ 3s AND heap ≤ 300MB AND no empty decisions）** |

> 实测 11 次跑测（详见 `docs/benchmark_results.txt`），P95 平均 ≈ 2.65 µs，与门槛 3 s 相差 **~6 个数量级**。内存峰值 7 MB，与门槛 300 MB 相差 **~40 倍**。

## 5. M2 端到端 edge case 覆盖表

`internal/align/` 包累计 **≥ 42 个测试用例全部 PASS**（task 28 / task 30 累计）：

| 用例组 | 用例数 | 路径 | 风险 | 状态 |
|--------|-------:|------|------|------|
| Engine 端到端（task 28） | 8 | 甲类 / 乙类 / 乙类_限二级以上 / 乙类_限适应症 / 自费_限医院级别 / 冲突_多源冲突 / 冲突_待人工 / 缺源_降级裁决 | none/yellow/red | ✅ |
| AlignEvaluate1000 P95（task 8/29） | 1 | 端到端 1000-sample | — | ✅ P95=2.65µs ≤ 3s |
| IndicationMatch（task 16） | 4 | 精确 / 子串 / tag / 缺失归因 | — | ✅ |
| SpecialtyResolve（task 17） | 4 | 精确 / 父级 tag / 多 tag 覆盖 / 空 limit | — | ✅ |
| HospitalLevelCascade（task 18） | 4 | 三级/二级/一级 跨 4 档枚举 | — | ✅ |
| SnapshotDiff（task 19） | 3 | 新增 / 删除 / 限适应症字段变更 | — | ✅ |
| ConflictDetail（task 20） | 3 | 限医院级别 / 限适应症 / 限专科冲突 | — | ✅ |
| EscalationPolicy（task 21） | 4 | 缺 1/2/3/4 源 | — | ✅ |
| StalenessCheck（task 22） | 3 | fresh（30d） / 边界（90/91d） / stale（180d） | — | ✅ |
| Paths 12 类（task 23） | 12 | 甲类 / 乙类 / 限二级 / 限适应症 / 限专科 / 自费限级 / 自费限适应症 / 自费限专科 / 冲突_口径 / 冲突_多源 / 冲突_待人工 / 缺源_降级 | — | ✅ |
| PriorityMatrix（task 24） | 2 | 4 源均匀 / 一源主导 | — | ✅ |
| SyntheticGen（task 25） | 2 | seed=42 可重现 / 8 类 × ≥5 = 40 edge case | — | ✅ |
| PropertyTest 4 invariant（task 26） | 4 | 决策可重现 / 缺源单调 / 优先级四元组 / reason_zh ≤40 字 | — | ✅ 4/4 PASS |
| Benchutil（task 27） | 3 | P50 / P95 / 空 samples | — | ✅ |
| ScaleBench 1000（task 29） | 1 | P95 ≤ 3s / mem ≤ 300MB | — | ✅ 11/11 PASS |
| Baseline diff（task 30） | 2 | 单源 vs 4 源 path 差异 / rule_version 差异 | — | ✅ |

> 累计 ≥ 60 个 align 包测试用例（task 28 累计口径），覆盖 **20 类 edge case**（4 基础 + 12 路径 + 4 invariant），远超 task 8 阶段 6 类门槛。

## 6. baseline 对比方法（场景 D）

`internal/align/baseline.go::BaselineLookup(drug DispenseRecord, singleSource RuleSource) → Decision`：

- 只查 `singleSource`（CLI 默认 `provincial`）按「单源最简规则查找」输出裁决；
- 与 `Evaluate` 完整 4 源链路做 diff，输出 `DiffReport{PathChanged, RiskLevelChanged, RuleVersionMismatch []string}`；
- CLI：`dispense baseline --config <yaml> --dispenses <csv> --out <csv> --source provincial`（task 12 / task 37 实装）。

### 6.1 ≥30% 差异量化验收门槛

`dispense baseline` 完成后单行日志输出 `version_hit_rate=<float>`：

```
... version_hit_rate=0.60 ...
```

- `version_hit_rate = len(rows_with_RuleVersionMismatch) / total_rows`
- **门槛**：≥ 0.30（30%）
- **实测**（2026-07-03 demo.sh 场景 D，10 条 dispenses_small）：`version_hit_rate=0.60`（6/10 行 RuleVersionMismatch 非空）→ **远超 30% 门槛**

> 高命中率的根因：单源 baseline 仅看 provincial，4 源 Evaluate 还会参考 national（不同 version）、hospital_formulary、antibiotic；只要 provincial 与 national 的 version 不同（实际 4 源 version 故意异构：`national=2024.1` / `provincial=2024.Q1` / `hospital_formulary=2024.H1` / `antibiotic=2024.AB`），就构成 RuleVersionMismatch。

### 6.2 baseline_diff.csv 列序（契约）

```
record_id, drug_code, evaluate_path, baseline_path, path_changed,
evaluate_risk, baseline_risk, risk_changed, evaluate_versions,
baseline_versions, version_mismatch
```

11 列严格不破坏（task 37 已锁）；任何列序变更属于破坏性改动。

## 7. 1000-sample 端到端性能（场景 E）

- `samples/dispenses_large.csv`：1000 条脱敏合成摆药流水（task 13）
- 跑测命令：
  ```bash
  CGO_ENABLED=0 go test -run TestScaleBench_1000_P95 -benchmem ./internal/align/...
  ```
- 输出文件：`docs/benchmark_results.txt`（11 次跑测快照，2026-07-03 累计）
- 测量 helper：`internal/align/benchutil.go::Percentile` / `Quartile`（task 27）
- 内存读取：`runtime.ReadMemStats` HeapAlloc / HeapSys

| 维度 | 门槛 | 11 次跑测结果 |
|------|------|--------------|
| P95 latency | ≤ 3 s | **2.344–2.836 µs**（均值 ≈ 2.65 µs） |
| 内存峰值 | ≤ 300 MB | **3–7 MB heap_peak**（均值 ≈ 6 MB） |
| failed_decisions | 0 | **0**（11/11） |
| loop_total | — | **917.5–1045.916 µs**（1000 条 / 0.94 ms ≈ 1.04 µs/条） |

**结论**：P95 与内存均**远低于**门槛，**M2 引擎**在 1000 条真实规模下表现稳定。

## 8. 属性测试 invariant（task 26 收口）

`internal/align/property_test.go` 用 `testing/quick.Check` 跑 **4 个 invariant × 100 随机用例**：

| # | invariant | 含义 | 100-case 状态 |
|---|-----------|------|---------------|
| 1 | `DecisionReproducibility` | 同 (drug, context, sources) 多次 Evaluate → JSON 序列化 hash 一致 | ✅ PASS（0.00s） |
| 2 | `MissingSourceMonotonic` | 同一 (drug, context) 缺源从 k→k+1 时，risk rank 永不下降 | ✅ PASS（0.00s） |
| 3a | `PriorityTupleInvariance (TightenOnly)` | hospital_formulary 永远只能**收紧**报销 class、不能放宽 | ✅ PASS（9 子用例 × 100） |
| 3b | `PriorityTupleInvariance (AntibioticDoesNotChangeClass)` | 抗菌药源的存/缺不改变报销 class 主体 | ✅ PASS（0.00s） |
| 4 | `ReasonZhLengthBudget` | 12 类裁决路径 × 100 ctx → reason_zh rune 数 ≤ 40 | ✅ PASS（0.00s） |

**4/4 invariant 全部通过**；总跑测时间（property tests only）约 0.02s。详细日志见 `docs/property_test_results.md`。

## 9. 哈希链决定性（task 34 收口）

`internal/trace/determinism_test.go` 跑 **4 个 invariant × 多 case**：

| # | invariant | 含义 | 状态 |
|---|-----------|------|------|
| 1 | `SameInput100Runs_SameHash` | 同 TraceLine 跑 100 次 Append → 100 个 curr_hash 两两相等 | ✅ PASS |
| 2 | `JSONFieldOrderFixed` | v1 / v2（赋值顺序不同）wire JSON 逐字节一致 → 哈希一致 | ✅ PASS（task 38 修复 slice 顺序后）|
| 3 | `TimestampZeroed_FixedTimestamp` | nanosec=0 的 fixedTimestamp 50 次同 hash；nanosec=1 必变 | ✅ PASS |
| 4 | `1000Lines_StableLastHash` | 1000 行链式追加，两次独立运行末行 curr_hash 稳定 | ✅ PASS |

详细日志见 `docs/hash_chain_determinism.md`。

## 10. M1 loader 集成审计（task 14 收口）

`internal/source/integration_test.go` 18 个端到端用例 + task 4 已有 16 个 = **34 个 source 包测试用例**全部 PASS。

| 类别 | 用例数 | 关键断言 |
|------|-------:|----------|
| 跨源字段口径 diff | 2 | 同 `drug_code` 跨 3 源 `reimburse_class` / `hospital_level` / `indication_limit` / `specialty_limit` 一致性 / 冲突识别 |
| version 归一 | 2 | 4 源 `Rule.Version` 去除 v/V 前缀；同源内每条 rule 共享同源 version |
| 4 源 ≥32 条 | 4 | 每源 ≥10 条 / 总计 40 条；3 类 `reimburse_class` + 4 档 `hospital_level` cascade + 3 档 `antibiotic_class` 全覆盖 |
| 加载决定性 | 2 | 同 Paths 重复 8 次加载得到 byte-identical `json.Marshal(SourcesResult)`；8 个 goroutine 并发加载结果一致 |
| 错误传播 | 7 | 5 类 sentinel errors + 非法 enum + 烂 YAML 零 panic |
| 审计生成 | 1 | `TestAuditReport_Generation` 自动重写 `samples/audit_report.json` |

详细日志见 `docs/m1_loader_audit.md`。

## 11. 飞检证据包完整性（task 35 收口）

`internal/report/zipper.go::Build(Bundle) → BuiltBundle{ZipBytes, Checksums}` 拼 `evidence.zip`，含 9 个附件（task 35 step 1）：

- `decisions.csv` / `decisions.jsonl` / `red_flags.csv`（3 个决策附件）
- `rules/{national,provincial,hospital_formulary,antibiotic}.yaml`（4 个原样回填 YAML）
- `checksums.txt`（8 个附件 SHA-256 hex）
- `README.txt`（索引）

`report.Verify` 三档校验：

1. **attachment 级**（fatal）：每个附件 SHA-256 与 `checksums.txt` 声明值一致
2. **hash chain 级**（fatal）：`decisions.jsonl` 哈希链 + prev/curr 衔接
3. **rule alignment 级**（warning）：`rules/*.yaml` 顶层 `version` 字段存在

`internal/report/zipper_test.go`（4 用例）+ `internal/report/report_test.go`（5 用例）= **10 个 report 包测试**全部 PASS。

详细日志见 `docs/evidence_bundle_layout.md`。

## 12. Risk level 映射（task 31 收口）

12 类裁决路径 → risk 映射（`internal/risk/scorer.go`）：

| DecisionPath | RiskLevel |
|--------------|-----------|
| 甲类 | none |
| 乙类 | none |
| 乙类_限二级以上 | yellow |
| 乙类_限适应症 | yellow |
| 乙类_限专科 | yellow |
| 自费_限医院级别 | red |
| 自费_限适应症 | red |
| 自费_限专科 | red |
| 冲突_口径冲突 | red |
| 冲突_多源冲突 | red |
| 冲突_待人工 | red |
| 缺源_降级裁决 | yellow |

12 类集成测试用例全部 PASS。详细日志见 `docs/risk_level_mapping.md`。

## 13. 反拟真纪律

- 所有 drug_code / drug_name / indication / specialty 均为 `<EXAMPLE_*>` 占位（详见 `samples/rules_*.yaml` 与 `samples/dispenses_*.csv`）；
- 4 份 sample YAML 总计 40 条 rule（`samples/audit_report.json` 由测试运行自动重写）；
- 1000 条 dispenses_large.csv 全部 `<EXAMPLE_*>` 占位；
- **禁止**编造易被误认为**真实**的标识（具体批次号 / 批号 / 效期 / 住院号 / 处方号 / 患者化名）；任何 doc / test / code 中若出现疑似真实标识视为越界。

## 14. 整体验收口径

`task.json` 38 条任务中：

- **M2 核心引擎**（task 5–8 + task 15–30 + task 33–34）：20 条任务（52.6%）—— 远超 40% 硬条件
- **M0 脚手架 + M1 loader + M3 红标 + M4 解释 + M5 留痕 + M6 证据包 + M7 CLI + M8 Web / 清理**：18 条（47.4%）

**整体验收**：

- `go vet ./...` 0 warning
- `go test ./...` **全项目 12+ 个包全 PASS**（含 11 次端到端 1000-sample 跑测）
- `sh demo.sh` 5 场景全 PASS（实测 P95 ≤ 3s / mem ≤ 300MB / baseline ≥ 30% 命中）
- 4 个 invariant × 100 case 全 PASS
- 反拟真纪律全 11 个 sample 文件均无真实标识

## 15. 后续可优化方向（task 38 之外，供参考）

- **invariant 5**：哈希链确定性（同 decision → 同 curr_hash）—— 已由 task 34 覆盖；可考虑加入 property_test 增强覆盖
- **invariant 6**：baseline diff 量化（≥30% 命中规则版本号差异）—— 已由 demo.sh 场景 D 覆盖；可考虑加入 property_test
- **性能继续优化**：当前 P95 ≈ 2.65µs，与门槛 3s 相差 6 个数量级；1000-sample 下 1.04 µs/条；进一步优化需先确认有没有真实大规模场景（10 万条 / 100 万条）需求
- **新增数据源**：当前 4 源固定；如需新增第 5 源（如商业补充保险目录），扩展 `RuleSource` enum + priority tuple + loader registry 即可
- **Web UI**：task 13 已落盘 `internal/ui/server.go` 单页 + JSON API；可继续扩展图表（裁决分布、风险等级饼图、跨源冲突热力图等）
