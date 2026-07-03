# data_contract.md · v1 数据契约（field-level reference）

> 维护者：见 `CLAUDE.md` §Phase 3c / `spec.md` v1。
> 本文件是 `internal/model/types.go` v1 数据契约的字段级说明，与 Go struct **逐字段对齐**。修改 Go struct 时必须同步本文件；修改本文件时也必须同步 Go struct。

## 0. 反拟真纪律（必读）

**禁止**编造易被误认为**真实**的标识——具体 **批次号 / 批号、效期、住院号、处方号、患者化名** 等（如 `B20240115`、`2025-08-12` 与真数据混用风格的组合）。本项目样例数据与 test fixture **统一**采用以下占位符：

| 占位符 | 含义 |
|--------|------|
| `<EXAMPLE_DRUG_001>` … `<EXAMPLE_DRUG_200>` | 院内 / 国家药品编码占位 |
| `<EXAMPLE_PATIENT_001>` | 患者 ID 占位（CSV/JSONL 中） |
| `<EXAMPLE_RECORD_001>` / `<EXAMPLE_RECORD_DET_001>` | 摆药 record_id 占位 |
| `<EXAMPLE_DEPT_001>` | 临床科室名占位 |
| `<EXAMPLE_INDICATION_TAG_001>` | 适应症 tag 占位 |
| `<EXAMPLE_BATCH_001>` | 药品批次号占位 |

> 任何 doc / test / code / sample 中若出现疑似真实标识（具体日期 + 真实药品名 + 具体医院名），视为越界，必须改回占位。

## 1. RuleSource（四源枚举，封闭集合）

| 值 | 中文 | 说明 |
|----|------|------|
| `national` | 国家医保目录 | 甲 / 乙 / 自费 + 限医院级别 + 限适应症 + 限专科 |
| `provincial` | 省级补充目录 | 同 schema |
| `hospital_formulary` | 本院药事目录 | 本院自定义限制 |
| `antibiotic` | 抗菌药分级目录 | 非限制 / 限制 / 特殊使用 / 不适用 |

`AllRuleSources()` 返回 canonical 顺序：`[national, provincial, hospital_formulary, antibiotic]`，与 config 优先级四元组一一对应。

## 2. ReimburseClass（报销类别）

| 值 | 中文 | 解释 |
|----|------|------|
| `甲类` | 甲类 | 全额纳入报销基数 |
| `乙类` | 乙类 | 部分自付（self_pay_ratio） |
| `自费` | 自费 | 不纳入报销基数 |

`IsValidReimburseClass(c)` 三值校验。

## 3. HospitalLevelLimit（医院级别限制 4 档枚举）

| 值 | 中文 | 满足条件 |
|----|------|----------|
| `三级` | 三级 | 仅三级医院满足 |
| `二级及以上` | 二级及以上 | 三级 + 二级医院满足 |
| `二级` | 二级 | 仅二级医院满足 |
| `不限` | 不限 | 三级 / 二级 / 一级均满足 |

`HospitalLevelCascade(patientLevel, ruleLimit)`（task 18）按三级 > 二级及以上 > 二级 > 不限 层级判定；三级医院满足 `二级及以上` / `二级` / `不限`；二级医院满足 `二级` / `不限`；一级医院仅满足 `不限`。

## 4. AntibioticClass（抗菌药分级 4 档）

| 值 | 中文 |
|----|------|
| `非限制` | 非限制使用级 |
| `限制` | 限制使用级 |
| `特殊使用` | 特殊使用级 |
| `不适用` | 非抗菌药（占位） |

## 5. RiskLevel（M3 红标 3 档）

| 值 | 触发 | 模板示例 |
|----|------|----------|
| `none` | 甲类 / 乙类无限制 / 缺源时仍出裁决 | 「按甲类；无限制」 |
| `yellow` | 乙类限级 / 限适应症 / 限专科 + 缺源降级 | 「按乙类；限二级以上医院」 |
| `red` | 自费因限制 / 冲突_待人工 / 冲突_多源 / 限适应症未满足 | 「按自费；医院级别不满足」 |

`IsValidRiskLevel(r)` 三值校验；与 `IsValidDecisionPath(p)` 一一对应（见 §11）。

## 6. DecisionPath（12 类裁决路径，封闭集合）

| 序号 | 枚举值 | 中文 | 风险 | 触发场景 |
|------|--------|------|------|----------|
| 1 | `PathJia` | 甲类 | none | 4 源均甲类无限制 |
| 2 | `PathYi` | 乙类 | none | 4 源均乙类无限制 |
| 3 | `PathYiLimitErJi` | 乙类_限二级以上 | yellow | 乙类 + ruleLimit=`二级及以上` |
| 4 | `PathYiLimitIndication` | 乙类_限适应症 | yellow | 乙类 + ruleIndication ⊆ ctx.Indication |
| 5 | `PathYiLimitSpecialty` | 乙类_限专科 | yellow | 乙类 + ruleSpecialty 含 dept tag |
| 6 | `PathZiFeiLimitLevel` | 自费_限医院级别 | red | 自费 + ruleLimit 不满足 patientLevel |
| 7 | `PathZiFeiLimitIndication` | 自费_限适应症 | red | 自费 + ruleIndication 不满足 |
| 8 | `PathZiFeiLimitSpecialty` | 自费_限专科 | red | 自费 + ruleSpecialty 不匹配 dept |
| 9 | `PathConflictCaiKou` | 冲突_口径冲突 | red | 同一字段 4 源取值不一致（task 20） |
| 10 | `PathConflictDuoYuan` | 冲突_多源冲突 | red | 4 源 reimbursement_class 不一致 |
| 11 | `PathConflictManual` | 冲突_待人工 | red | 缺 3 源 / 无法裁决 / 升级兜底 |
| 12 | `PathFallback` | 缺源_降级裁决 | yellow | 缺 1 源回退其余源 + risk 上调 |

`IsValidDecisionPath(p)` 12 值校验；task 23 `paths.go` 提供 12 个独立裁决函数 + 12 个 reason_zh 模板。

## 7. PatientLevel（患者医院级别 3 档）

| 值 | 中文 |
|----|------|
| `三级` | 三级医院 |
| `二级` | 二级医院 |
| `一级` | 一级医院 |

`IsValidPatientLevel(p)` 三值校验。`PatientLevel` 与 `HospitalLevelLimit` 是两个独立 enum：前者是 ctx 视角（三档），后者是 rule 视角（四档，含 `不限`），状态机按 `HospitalLevelCascade` 转换。

## 8. Rule（统一四源规则 schema）

| 字段 | 类型 | 必填 | 含义 |
|------|------|------|------|
| `source` | RuleSource | ✅ | 来源标识（4 选 1） |
| `drug_code` | DrugCode | ✅ | 院内 / 国家药品编码 |
| `drug_name` | DrugName | ✅ | 药品名（占位 / 脱敏） |
| `reimburse_class` | ReimburseClass | ✅ | 甲 / 乙 / 自费 |
| `hospital_level` | *HospitalLevelLimit | – | 限制医院级别（指针 = 允许「未提供」与「显式空」区分） |
| `indication_limit` | []string | – | 限制适应症列表 |
| `specialty_limit` | []string | – | 限制专科列表 |
| `antibiotic_class` | *AntibioticClass | – | 仅 antibiotic 源填写 |
| `self_pay_ratio` | *float64 | – | 乙类自付比例（指针 = 允许 nil） |
| `version` | RuleVersion | ✅ | canonical 形式 `source/version`，如 `provincial/v2024.1` |
| `last_updated` | *time.Time | – | 规则文件元数据；task 22 staleness 用 |

> 字段用指针 / slice 而非空字符串，是为了在 task 7 conflicts 报告中能区分「未提供」与「显式空值」。

## 9. Context（患者上下文）

| 字段 | 类型 | 含义 |
|------|------|------|
| `patient_level` | PatientLevel | 患者医院级别（三级 / 二级 / 一级） |
| `indication` | []string | 临床诊断列表（如 `["高血压病", "冠心病"]`） |
| `dept` | string | 开方 / 摆药科室（如 `心血管内科`） |

## 10. DispenseRecord（CSV 摆药流水行）

| 字段 | 类型 | 必填 | 含义 |
|------|------|------|------|
| `record_id` | string | ✅ | 摆药流水 ID（占位） |
| `patient_id` | string | ✅ | 患者 ID（占位） |
| `drug_code` | DrugCode | ✅ | 院内码 |
| `qty` | int | ✅ | 摆药数量 |
| `ordering_dept` | string | ✅ | 开方科室 |
| `dispensed_at` | time.Time | ✅ | 摆药时间（秒级精度，UTC） |
| `context` | Context | ✅ | 患者上下文 |

## 11. SourceFieldTrace（字段血缘，每条四源规则→决策的字段映射）

| 字段 | 类型 | 含义 |
|------|------|------|
| `source` | RuleSource | 该字段来源 |
| `field` | string | 字段名（如 `reimburse_class` / `indication_limit`） |
| `value` | string | 字段原始值 |
| `version` | RuleVersion | 来源版本号 |
| `is_critical` | bool | 是否为关键字段（task 20 FieldConflict.IsCritical） |

> 用于 M6 飞检证据包 + conflict 报告 + info science 字段血缘。顺序敏感（slice），hash 链 hashableLine 用固定 slice 顺序。

## 12. Decision（M2 裁决输出）

| 字段 | 类型 | 必填 | 含义 |
|------|------|------|------|
| `path` | DecisionPath | ✅ | 12 类裁决路径之一 |
| `rule_versions` | []RuleVersion | ✅ | 参与裁决的规则版本（顺序固定：医保 → 院内药事 → 抗菌药 → 限制用药） |
| `risk_level` | RiskLevel | ✅ | none / yellow / red |
| `reason_zh` | string | ✅ | 一行中文 ≤40 字 |
| `source_field_trace` | []SourceFieldTrace | ✅ | 字段血缘 |
| `missing_sources` | []RuleSource | – | 缺失源列表（task 7 / task 21 escalation） |

## 13. SourcesResult（loader 聚合）

| 字段 | 类型 | 含义 |
|------|------|------|
| `national` | map[DrugCode]Rule | 国家目录加载结果 |
| `provincial` | map[DrugCode]Rule | 省级补充目录 |
| `hospital_formulary` | map[DrugCode]Rule | 院内药事目录 |
| `antibiotic` | map[DrugCode]Rule | 抗菌药分级目录 |

> map 顺序**不敏感**（hash 链用的是 SourceFieldTrace slice 顺序，非 map 顺序）。M2 Evaluate 入口接收 `SourcesResult`；M1 Registry 负责构建。

## 14. TraceLine（M5 哈希链 wire 格式）

| 字段 | 类型 | 必填 | 含义 |
|------|------|------|------|
| `record_id` | string | ✅ | 摆药 record_id |
| `drug_code` | DrugCode | ✅ | 院内码 |
| `dispensed_at` | time.Time | ✅ | 摆药时间（nanosec=0、UTC，invariant #3） |
| `decision` | Decision | ✅ | M2 裁决 |
| `prev_hash` | string (hex64) | ✅ | 上一行 curr_hash；首行 = 64 个 '0' |
| `curr_hash` | string (hex64) | ✅ | SM3(prev_hash ‖ payload_without_curr_hash) |

`hashableLine` = TraceLine 去掉 `curr_hash` 字段，是哈希输入的规范形式。`schema.Validate(line)` 校验必填字段 + 枚举值（task 33）。

## 15. Config（YAML 配置）

| 字段 | 类型 | 必填 | 含义 |
|------|------|------|------|
| `sources.national` | string (path) | ✅ | 国家目录 YAML 路径 |
| `sources.provincial` | string (path) | ✅ | 省级补充目录 YAML 路径 |
| `sources.hospital_formulary` | string (path) | ✅ | 院内药事目录 YAML 路径 |
| `sources.antibiotic` | string (path) | ✅ | 抗菌药分级目录 YAML 路径 |
| `priority` | []RuleSource (4 元素) | ✅ | 优先级四元组，强制顺序 `national > hospital_formulary > antibiotic > provincial` |
| `fallback_on_missing` | bool | – | 缺源降级开关，默认 true |
| `sm3_enabled` | bool | – | SM3 哈希链开关；false 时降级 SHA-256 |
| `log_level` | string | – | `debug` / `info` / `warn` / `error`，默认 `info` |
| `json_log` | bool | – | 结构化 JSON 日志开关，默认 false |

`PriorityIndex()` / `MissingSources()` / `Validate()` 为 Config 助手函数。

## 16. 与 M2 引擎的边界

- **数据契约**（本文件）只定义「形状」与「枚举」，不规定「裁决逻辑」。
- **M2 引擎**（`internal/align/...`）负责：drug_code 双向归一（task 5/15）→ 字段归一（task 5）→ 适应症指纹（task 16）→ 限专科解析（task 17）→ 医院级别级联（task 18）→ 优先级状态机（task 6）→ 冲突检测（task 7/20）→ 缺源升级（task 21）→ 路径裁决（task 23）→ 哈希链（task 10/34）。
- 修改本文件前先确认：M2 引擎是否已读新字段？CLI 是否需要新 flag？飞检证据包是否需要新附件？

## 17. 变更日志

| 日期 | 变更 | 影响 |
|------|------|------|
| 2026-07-03 | 初版（task 3 落盘） | M0 脚手架 |
| 2026-07-03 | 加入 RuleVersion / LastUpdated（task 22） | staleness 检测 |
| 2026-07-03 | DecisionPath 扩展到 12 类（task 23） | 优先级状态机 deep-dive |
| 2026-07-03 | SourceFieldTrace 加 IsCritical（task 20） | conflict_detail 报告 |
| 2026-07-04 | 末任务（task 38）补齐反拟真纪律 + 12 类裁决路径清单 + hash 链 wire schema | 发布前清理 |
