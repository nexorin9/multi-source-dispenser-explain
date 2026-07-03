# m1_loader_audit.md · M1 4 源 loader 集成测试与覆盖审计（task 14）

> 状态：task 14 落盘（2026-07-03）。本文件由 `@phase4-execution` 维护，与 `samples/audit_report.json` 同源。
> 维护者：见 `CLAUDE.md` §M1 §Phase 3c。

## 1. 集成测试覆盖矩阵

`internal/source/integration_test.go`（约 600 行，18 个用例）覆盖 5 类端到端验收点：

| 类别 | 用例数 | 关键断言 | 引用 |
|------|-------:|----------|------|
| (1) 跨源字段口径 diff | 2 | 同 `drug_code` 跨 3 源（national / provincial / hospital_formulary）的 `reimburse_class` / `hospital_level` / `indication_limit` / `specialty_limit` 一致性 / 冲突识别 | `TestIntegration_CrossSourceFieldDiff_DRUG_001`、`_DRUG_002_HospitalLevelConflict` |
| (2) version 归一 | 2 | 4 源 `Rule.Version` 去除 v/V 前缀；同源内每条 rule 共享同源 version | `TestIntegration_VersionNormalisation_AcrossAllSources`、`_AllRulesShareSourceVersion` |
| (3) 4 源 ≥32 条 | 4 | 每源 ≥10 条 / 总计 ≥32 条；3 类 `reimburse_class` 全覆盖；4 档 `hospital_level` cascade 全覆盖；3 档 `antibiotic_class` 全覆盖 | `_RuleCoverage_AllSourcesHaveAtLeast10`、`_AllReimburseClassesPresent`、`_AllHospitalLevelCascades`、`_AllAntibioticClassesPresent` |
| (4) 加载决定性 | 2 | 同 Paths 重复 8 次加载得到 byte-identical `json.Marshal(SourcesResult)`；8 个 goroutine 并发加载结果一致 | `TestIntegration_LoadDeterminism`、`_ConcurrentLoadDeterminism` |
| (5) 错误传播 | 7 | 5 类 sentinel errors（`ErrSourceNotProvided` / `ErrSourcePathMissing` / `ErrSourceYAMLSyntax` / `ErrSourceMissingField` / `ErrSourceEmpty`）+ 非法 enum 值（`hospital_level="四甲级"`）+ 烂 YAML 零 panic | `_ErrorPropagation_*` |
| 审计生成 | 1 | `TestAuditReport_Generation` 自动重写 `samples/audit_report.json`，round-trip 等价 + 5 类 path bucket 全覆盖 | `TestAuditReport_Generation` |

合计 **18 个集成测试用例** + task 4 已有 **16 个** = 34 个 source 包测试用例全部 PASS。

## 2. 跨源字段口径差异表（实测）

下表来自 `samples/audit_report.json`（运行时生成；任何 sample YAML 变化都会触发 `TestAuditReport_Generation` 重新生成）。下表为 2026-07-03 实测快照：

| Source | Version | Rules | Covered Paths | Indications | Specialties |
|--------|---------|------:|----------------|------------:|------------:|
| `national` | `2024.1` | 10 | jia / yi / zifei / limit_hospital / limit_indication | 6 | 4 |
| `provincial` | `2024.Q1` | 10 | jia / yi / zifei / limit_hospital / limit_indication | 8 | 6 |
| `hospital_formulary` | `2024.H1` | 10 | jia / yi / zifei / limit_hospital / limit_indication | 5 | 5 |
| `antibiotic` | `2024.AB` | 10 | jia / yi / limit_hospital / limit_indication | 6 | 5 |
| **Total** | — | **40** | 5 buckets | 25 | 20 |

5 类裁决路径 bucket（task 23 的 12 类裁决路径的简化分类）：
- `jia`：纯甲类不限
- `yi`：纯乙类不限
- `zifei`：纯自费
- `limit_hospital`：医院级别 ≠ 不限
- `limit_indication`：限适应症列表非空

> 1 条规则可同时落入多个 bucket（如乙类 + 限三级同时计入 `yi` 与 `limit_hospital`）。

## 3. 跨源字段冲突（重点差异示例）

下列差异由 `TestIntegration_CrossSourceFieldDiff_*` 实测断言，确保 task 7 冲突检测、task 32 解释模板能正确渲染：

| drug_code | national | provincial | hospital_formulary | antibiotic | 冲突类型 |
|-----------|----------|------------|--------------------|------------|----------|
| `<EXAMPLE_DRUG_001>` | 甲类/不限/无 | 甲类/不限/`<EXAMPLE_INDICATION_PROV_001>` | 甲类/不限/无 | (无) | provincial 多出限适应症 |
| `<EXAMPLE_DRUG_002>` | 乙类/**二级及以上** | 乙类/**二级** | 乙类/二级及以上 | (无) | 医院级别冲突（国家 三级收 vs 省 二级收） |
| `<EXAMPLE_DRUG_006>` | 自费/三级/无 | (无) | 自费/三级/`<EXAMPLE_INDICATION_010>`/`<EXAMPLE_SPECIALTY_008>` | (无) | hospital 增加限适应症 + 限专科 |

> 医院级别冲突（DRUG_002）由 `TestIntegration_CrossSourceFieldDiff_DRUG_002_HospitalLevelConflict` 直接断言；`align/conflicts.go::Conflicts`（task 7）会自动产生 `(national, provincial, hospital_level, 二级及以上, 二级)` 一条 `IsCritical=true` 冲突。

## 4. version 归一实测

| 输入 | 输出 | 来源 |
|------|------|------|
| `v2024.1` | `2024.1` | `TestNormalizeVersion`（task 4 已有）+ `TestIntegration_VersionNormalisation_AcrossAllSources`（task 14）|
| `V2024.1` | `2024.1` | 同上 |
| `2024.1` | `2024.1` | 同上 |
| `v2024.Q1` | `2024.Q1` | provincial.yaml |
| `v2024.H1` | `2024.H1` | hospital_formulary.yaml |
| `v2024.AB` | `2024.AB` | antibiotic.yaml |
| `""` | `""` | 边界用例（task 4 已有）|

`TestIntegration_VersionNormalisation_AllRulesShareSourceVersion` 额外保证：同源内每条 rule 的 `Version` 都等于该源 `Rule.Version`（无 per-row drift，喂给 task 19 `SnapshotDiff`）。

## 5. 错误传播契约

5 个 sentinel errors（`internal/source/types.go`）+ 1 个 panic 防护 + 1 个 enum 校验：

| Sentinel | 触发条件 | 测例 | 期望 |
|----------|----------|------|------|
| `ErrSourceNotProvided` | `Load("")` | `TestLoader_ErrSourceNotProvided_EmptyPath`（task 4）+ `TestIntegration_ErrorPropagation_NotProvided_MissingNotError`（task 14）| 4 个 loader 全部返回该错误；registry 把空路径记入 `Missing` 而**不**当作 error |
| `ErrSourcePathMissing` | 路径指向不存在的文件 | `TestLoader_ErrSourcePathMissing` + `TestIntegration_ErrorPropagation_PathMissing` | 单 loader 错误；registry 写入 `loadErrors` 并**清空**该源 map |
| `ErrSourceYAMLSyntax` | YAML 解析失败（含 `[unterminated`）| `TestLoader_ErrSourceYAMLSyntax` + `TestIntegration_ErrorPropagation_YAMLSyntax` | 包裹原 yaml 错误 |
| `ErrSourceMissingField` | 必填字段缺失 / 非法 enum / 源内重复 drug_code | `TestLoader_ErrSourceMissingField` + `TestIntegration_ErrorPropagation_MissingField` + `_InvalidEnumValue` | 错误信息含行号与字段名 |
| `ErrSourceEmpty` | `rules: []` | `TestLoader_ErrSourceEmpty` + `TestIntegration_ErrorPropagation_EmptyRules` | — |
| 零 panic | 任意烂输入 | `TestIntegration_ErrorPropagation_NoPanicOnMalformedInput`（defer recover）| 不允许 panic |

## 6. 加载决定性实测

`TestIntegration_LoadDeterminism`：同 Paths 重复 8 次加载，**每次** `json.Marshal(SourcesResult)` 与首结果 byte-identical。

`TestIntegration_ConcurrentLoadDeterminism`：8 个 goroutine 并发 `NewRegistry().LoadAll(paths)`，所有结果 byte-identical。

> 该性质是 M2 引擎（task 8）与哈希链（task 10 / task 33）决定性证明的**前置条件**——若 loader 本身有非决定性（例如 map iteration 顺序），后续所有决策哈希都会漂移。

## 7. 与其他 Phase 的连接

| 下游模块 | 本任务喂数 | 引用 |
|----------|------------|------|
| task 19 SnapshotDiff | version 归一 + 同源内每条 rule 同 version | §4 |
| task 20 字段级冲突详情 | 跨源字段口径差异表（§3）| §3 |
| task 23 12 类裁决路径 | 5 类 path bucket 全覆盖 | §2 |
| task 30 baseline diff | 跨源字段冲突量化基础 | §3 |
| task 38 docs/data_contract.md | sample YAML 实际 schema | 本文件 + `samples/rules_*.yaml` |

## 8. 反拟真纪律

- 所有 drug_code / drug_name / indication / specialty 均为 `<EXAMPLE_*>` 占位（详见 `samples/rules_*.yaml`）；未编造任何看起来像真实批号/患者标识的字段。
- 4 份 sample YAML 总计 40 条 rule；`audit_report.json` 由测试运行自动重写，避免人工编造统计数与实际数据漂移。
