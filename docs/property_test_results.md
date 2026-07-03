# M2 属性测试结果 (task 26)

> M2 deep-dive L · 属性测试 harness 4 个 invariant × 100 个随机用例的执行结果。
> 文件位置：`docs/property_test_results.md`
> 测试代码：`internal/align/property_test.go`
> 跑测命令：`CGO_ENABLED=0 go test -count=1 ./internal/align -run TestProperty -v`

## 4 个 invariant 速览

| # | invariant 名称 | 测试函数 | 100-case 状态 |
|---|---------------|----------|---------------|
| 1 | DecisionReproducibility | `TestProperty_DecisionReproducibility` | ✅ PASS |
| 2 | MissingSourceMonotonic | `TestProperty_MissingSourceMonotonic` | ✅ PASS |
| 3a | PriorityTupleInvariance (TightenOnly) | `TestProperty_PriorityTupleInvariance_TightenOnly` | ✅ PASS（9 个子用例） |
| 3b | PriorityTupleInvariance (AntibioticDoesNotChangeClass) | `TestProperty_PriorityTupleInvariance_AntibioticDoesNotChangeClass` | ✅ PASS |
| 4 | ReasonZhLengthBudget | `TestProperty_ReasonZhLengthBudget` | ✅ PASS |

## invariant 详解

### Invariant 1 · 决策可重现

**断言**：同 (drug, context, sources) 多次 Evaluate → JSON 序列化 hash 一致。

**实现要点**：

- 把 Decision 整个结构 `json.Marshal` 后取 SHA-256 hex digest；
- 引擎内部已对 `SourceFieldTrace`、`MissingSources` 排序，所以两次运行输出 byte-identical；
- 失败时的 diff 会打印决策完整字段，便于追溯。

**100-case 分布**：seed 0xC0FFEE 派生的 100 个随机 (drug_code, context, sources) 组合，覆盖：

- 0~3 个缺失源的 SourcesResult；
- 三级 / 二级 / 一级 patient_level；
- 0~2 条随机 indication；
- 随机 dept。

**结果**：

```
=== RUN   TestProperty_DecisionReproducibility
--- PASS: TestProperty_DecisionReproducibility (0.00s)
```

### Invariant 2 · 缺源升级单调

**断言**：同一份 (drug, context)，缺失源从 k 增到 k+1 时，risk rank 永不下降。

**实现要点**：

- 用 `randSourcesResultWithLimits(..., randomiseLimits=false)`，把每个 present 源的 HospitalLevel 钉死为三级、IndicationLimit / SpecialtyLimit 钉死为 nil，并且所有源的 ReimburseClass 钉死为甲类；
- 缺失源按 canonical 顺序取前 k 个 (national, provincial, hospital_formulary, antibiotic)；
- patient 固定为三级（最高档），所以 limit check 永远通过；
- 这一控制下，risk 只由缺源数量驱动；
- 理论序列：`none → yellow → red → red → red`，rank 单调非降。

**100-case 分布**：seed 0xBADCAFE 派生的 100 组 (drug_code, dept, indication)；每组跑 5 个 k（0..4）。

**结果**：

```
=== RUN   TestProperty_MissingSourceMonotonic
--- PASS: TestProperty_MissingSourceMonotonic (0.00s)
```

### Invariant 3a · 优先级四元组不变性 · 院内收紧

**断言**：hospital_formulary 永远只能收紧 报销 class、不能放宽。

**子用例表（9 个）**：

| med (national/provincial) | hospital | 期望 final class | 通过？ |
|--------------------------|----------|-----------------|--------|
| 甲类 | 甲类 | 甲类 | ✅ |
| 甲类 | 乙类 | 乙类 | ✅ |
| 甲类 | 自费 | 自费 | ✅ |
| 乙类 | 甲类 | 乙类 | ✅ |
| 乙类 | 乙类 | 乙类 | ✅ |
| 乙类 | 自费 | 自费 | ✅ |
| 自费 | 甲类 | 自费（**不可放宽**） | ✅ |
| 自费 | 乙类 | 自费（**不可放宽**） | ✅ |
| 自费 | 自费 | 自费 | ✅ |

**实现要点**：

- 每个 (med, hosp) 子用例跑 100 个随机 patient context；
- 用 `pathClass(path)` 提取 final class（甲类 / 乙类 / 自费），跳过 conflict 路径；
- assert `classRank(final) >= classRank(med)`。

**结果**：

```
=== RUN   TestProperty_PriorityTupleInvariance_TightenOnly
--- PASS: TestProperty_PriorityTupleInvariance_TightenOnly (0.01s)
```

### Invariant 3b · 优先级四元组不变性 · 抗菌药不改变 class

**断言**：抗菌药源的存/缺不改变 报销 class 主体。

**实现要点**：

- 两份 SourcesResult 用 `randSourcesResultWithLimits(..., randomiseLimits=false)` 生成：
  - `withAb`：四个源都在，抗菌药源被随机化 AntibioticClass（不影响 cascade）；
  - `withoutAb`：四个源都在，但抗菌药被显式标记 missing；
- patient = 三级，rules 的所有 limit 钉死为 nil / 三级；
- 100 个随机 dept + indication；
- 比较 `pathClass(dWith.Path) == pathClass(dWithout.Path)`。

**结果**：

```
=== RUN   TestProperty_PriorityTupleInvariance_AntibioticDoesNotChangeClass
--- PASS: TestProperty_PriorityTupleInvariance_AntibioticDoesNotChangeClass (0.00s)
```

### Invariant 4 · reason_zh 长度 ≤ 40 字

**断言**：12 类裁决路径 × 100 个随机 DecideContext → ReasonZh rune 数 ≤ 40。

**实现要点**：

- 12 条 `model.DecisionPath` 枚举全部覆盖（甲类 / 乙类 / 乙类_限二级以上 / 乙类_限适应症 / 乙类_限专科 / 自费_限医院级别 / 自费_限适应症 / 自费_限专科 / 冲突_口径冲突 / 冲突_多源冲突 / 冲突_待人工 / 缺源_降级裁决）；
- 100 个 `DecideContext`，StrictestSource / PatientLevel / Dept / Indication 全部随机；
- 调用 `DecideForPath(path, ctx)`，断言 `len([]rune(reason)) ≤ 40`；
- 失败时打印 path + 实际 rune 数 + 完整 reason，便于定位。

**结果**：

```
=== RUN   TestProperty_ReasonZhLengthBudget
--- PASS: TestProperty_ReasonZhLengthBudget (0.00s)
```

## 全部 100-case 跑测结论

- **4/4 invariant 全部通过**。
- 总跑测时间（property tests only）：约 0.02s（CPU-bound，math/rand + json.Marshal）。
- 反拟真纪律：所有 drug_code / indication / dept / source 全部 `<EXAMPLE_*>` 占位。

## 与其他模块的对接

- **engine（task 8 / task 28）**：`property_test.go` 直接调用 `Evaluate(record, sources, nil)`，与 `cmd/dispense/evaluate.go` 的端到端调用一致。
- **paths.go（task 23）**：invariant 4 调用 `DecideForPath(path, ctx)`，把 12 类裁决模板钉在 ≤40 字。
- **fallback.go / escalation.go（task 7 / task 21）**：invariant 2 验证 escalation 4 档升级策略的单调性。

## 未来扩展

- 增加 `propertyIterations` 常量即可放大样本量（spec §M2 deep-dive L 允许上调）。
- 加 invariant 5：哈希链确定性（同 decision → 同 curr_hash），与 task 34 trace determinism_test 互锁。
- 加 invariant 6：baselinediff 量化（≥30% 命中规则版本号差异），与 task 30 baseline.go 互锁。