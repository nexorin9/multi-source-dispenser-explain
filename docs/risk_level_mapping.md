# risk_level_mapping.md · M3 红标 12 类裁决路径 → 风险等级映射表（task 31）

> 状态：task 31 落盘。维护者见 `CLAUDE.md` §M3 §Phase 3c。
> 唯一真源：`internal/risk/scorer.go::ScoreDecision`（Switch 顺序即风险等级裁决顺序）。
> 验证：12 用例集成测试 `internal/risk/integration_test.go::TestIntegration_12Paths`。

---

## 1. 映射总表（12 条路径）

| # | DecisionPath           | RiskLevel | 触发条件 (TriggeredBy)            | 一线药师动作                            |
|---|------------------------|-----------|-----------------------------------|-----------------------------------------|
| 01| 甲类                   | `none`    | PathReason="甲类无限制"            | 正常摆药                                |
| 02| 乙类                   | `none`    | PathReason="乙类"                  | 正常摆药（收乙类自付比）                 |
| 03| 乙类_限二级以上         | `yellow`  | Limits=[hospital_level]            | 复核患者医院级别后再放行                  |
| 04| 乙类_限适应症          | `yellow`  | Limits=[indication]                | 复核患者诊断是否命中适应症                |
| 05| 乙类_限专科           | `yellow`  | Limits=[specialty]                 | 复核开方科室是否在限专科范围内            |
| 06| 自费_限医院级别         | `red`     | Limits=[hospital_level]            | 拦截 / 走自费告知签字流程                |
| 07| 自费_限适应症          | `red`     | Limits=[indication]                | 拦截 / 走自费告知签字流程                |
| 08| 自费_限专科           | `red`     | Limits=[specialty]                 | 拦截 / 走自费告知签字流程                |
| 09| 冲突_口径冲突          | `red`     | Conflict="冲突_待人工"             | 必须人工介入 / 提单申诉                  |
| 10| 冲突_多源冲突          | `red`     | Conflict="冲突_待人工"             | 必须人工介入 / 提单申诉                  |
| 11| 冲突_待人工           | `red`     | Conflict="冲突_待人工"             | 必须人工介入 / 提单申诉                  |
| 12| 缺源_降级裁决          | `yellow`  | MissingSources=[…]                 | 复核规则版本 / 提单信息科补源             |

**档位分布（task 31 集成断言）**：none × 2 / yellow × 4 / red × 6。

---

## 2. 评分顺序（scorer.go 内部 Switch 顺序）

评分遵循「最严重优先」单调性：先冲突 red → 自费 + 限未满足 red → 缺源 yellow → 乙类 + 限未满足 yellow → 甲/乙类无限制 none。空 Decision（Path 为空且 RuleVersions 为空）一律按 red 处理（防止下游漏检）。

```text
Step 1  Path ∈ {PathConflictCaiKou, PathConflictDuoYuan, PathConflictManual} → red
Step 2  Path ∈ {PathZiFeiLimitLevel, PathZiFeiLimitIndication, PathZiFeiLimitSpecialty} → red
Step 3  Path == PathFallback OR len(MissingSources) > 0 → yellow
Step 4  Path ∈ {PathYiLimitErJi, PathYiLimitIndication, PathYiLimitSpecialty} → yellow
Step 5  Path ∈ {PathJia, PathYi} → none
Defensive: Path == "" AND len(RuleVersions) == 0 → red
```

---

## 3. TriggeredBy 字段语义

- `PathReason`  — 短中文短语（≤16 字），必填，引用至 `reason_zh` 与飞检报告。
- `Limits`      — `[]string`，元素 ∈ {`hospital_level`, `indication`, `specialty`}；仅在 Step 2 / Step 4 填写。
- `MissingSources` — `[]model.RuleSource`，仅在 Step 3 填写。
- `Conflict`    — 字符串，固定为 `"冲突_待人工"`，仅在 Step 1 填写。

---

## 4. 防御性 / 边界

- **空 Decision 防护**：`Path==""` 且 `RuleVersions` 为空 → `red` + PathReason="决策为空，未跑过状态机"。`TestIntegration_DefensiveEmptyDecision` 守住此分支。
- **未知 Path**：`pathReasonOf` 返回 `"未知裁决路径"`，档位仍走 Step 5 → `none`（保守兜底，避免漏红标）。当前 12 类枚举由 `model.IsValidDecisionPath` 闭合；新增路径必须同步更新 `paths.go` + `scorer.go` + 本表。
- **重复扣分**：本表已与 `internal/align/escalation.go`（task 21）解耦：缺源升级在 `path` 层已表达（变为 `PathFallback`），scorer 不会二次上调。

---

## 5. 飞检引用

- 飞检证据包 `out/evidence.zip` 的 `red_flags.csv` 字段 `risk_level` ∈ {`yellow`, `red`}（即本表的黄色与红色条目）。
- `verify_report.json` 在哈希链校验通过后，仍保留每条 Decision 的 `risk_level`，便于审计抽检。
- 12 类路径 + 3 档风险等级 = 12 × 3 = 36 种最大组合；本实现覆盖全部 12 条路径；如新增路径，须同步更新 `scorer.go` 三个 switch + `pathCases12` 表 + 本表第 1 节。

---

## 6. 变更历史

- task 9：scorer.go 初版（6 用例）—— 覆盖 6 条主要路径。
- **task 31：12 类裁决路径集成测试 + 本表落盘** —— 12 用例 + 4 集成断言（`TestIntegration_12Paths` / `TestIntegration_RiskLevelDistribution` / `TestIntegration_DefensiveEmptyDecision` / `TestIntegration_PathReasonNonEmpty`）。
