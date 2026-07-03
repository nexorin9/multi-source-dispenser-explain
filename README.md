# 药房摆药多源规则对齐与可解释性工具（multi-source-dispenser-explain）

> 面向**医院药房摆药环节**的多源规则对齐 + 解释留痕 + 红标预警 + 飞检证据包工具。
> Go ≥1.22 单文件二进制，离线 CLI，不动 HIS 主干。

---

## 项目背景

**问题**：药师在日常摆药中面对**国家医保目录 + 省级补充目录 + 本院药事目录 + 抗菌药分级目录**四源规则的叠加，且每周/每月都有版本切换。当一张处方在摆药环节触发"限制用药 / 限医院级别 / 限适应症 / 限专科 / 自费"时，药师**需要快速回答三件事**：

1. 这条药是按甲类、乙类、还是自费走？
2. **为什么**是这个裁决（依据哪条规则、哪一版本）？
3. 如果医保办 / 卫健委飞检来查，能否**一键导出完整证据包**？

**当前痛点**：多数 HIS 只显示"按医保规定"四字，缺乏结构化理由 + 红标风险前置 + 全链路留痕对账。药师在面对患者投诉、医保拒付、飞检查阅时，**没有可粘贴进工单的可解释结论**。

**本工具目标**：把"按医保规定"四字升级为**"按甲/按乙/不报的结构化理由 + 红标风险前置 + 全链路留痕对账"**。

---

## 干系人

| 角色 | 痛点 | 工具如何帮 |
|------|------|------------|
| **一线药师** | 摆药时看到限制用药不知如何解释 | 一行中文 reason_zh 给出依据 |
| **科室主任** | 多源规则口径冲突不知听谁的 | 字段冲突源对照表 + priority matrix |
| **医保办** | 拒付申诉需要回溯到规则版本 | 哈希链留痕 + 规则版本快照 diff |
| **信息科** | 接口报错不知是 HIS / 医保 / 院内的事 | source_field_trace 字段血缘 |
| **飞检 / 卫健** | 飞检需要完整证据包 | 一键导出 zip（含 csv+jsonl+rules+checksums） |

---

## 数据契约摘要（v1，详细见 docs/data_contract.md）

四源规则：

- **国家医保目录**（`national`）：甲/乙/自费 + 限医院级别 + 限适应症 + 限专科
- **省级补充目录**（`provincial`）：同 schema
- **本院药事目录**（`hospital_formulary`）：本院自定义限制
- **抗菌药分级目录**（`antibiotic`）：非限制 / 限制 / 特殊使用

四级优先级（contextual priority 状态机）：

```
医保 > 院内药事 > 抗菌药 > 限制用药
```

裁决输出 12 类路径（部分）：

- `甲类` / `乙类` / `乙类_限二级以上` / `乙类_限适应症` / `乙类_限专科`
- `自费_限医院级别` / `自费_限适应症` / `自费_限专科`
- `冲突_口径冲突` / `冲突_多源冲突` / `冲突_待人工`
- `缺源_降级裁决`

红标三档：`none`（正常）/ `yellow`（缺源/限级未满足）/ `red`（拒付/冲突）。

---

## 5 场景验收故事

| 场景 | 触发 | 系统给出 | 算通过 |
|------|------|----------|--------|
| **A 正常裁决** | 摆药 10 条普通药品 | 10 条裁决 + reason_zh + risk_level | 含甲类 / 乙类 / 自费路径，红色条目 ≥1 |
| **B 飞检校验** | 导出 evidence.zip | verify_report.json 全 attachment ok + hash chain 完整 | verify 子命令退出码 0，checksums 全部一致 |
| **C 缺源降级** | 移除省级目录再 evaluate | 缺源标注 + 风险等级上调一档 | reason_zh 含「省级目录缺失 v2024.1」字样 |
| **D baseline 对比** | 与单源最简规则查找对比 | baseline_diff.csv | 规则版本号差异 ≥30% |
| **E 1000 条端到端** | samples/dispenses_large.csv | P95 ≤3s + 内存 ≤300MB | `/usr/bin/time -v` 输出满足 |

---

## 5 个 Demo 命令

```bash
# 1. 正常裁决：10 条摆药 → 写出 decisions + 红标
dispense evaluate \
  --config config.example.yaml \
  --dispenses samples/dispenses_demo.csv \
  --out out/

# 2. 飞检证据包：拼 zip（含 csv + jsonl + rules + checksums）
dispense export \
  --config config.example.yaml \
  --dispenses samples/dispenses_demo.csv \
  --out out/evidence.zip

# 3. 校验证据包：重算 SHA-256 + 重放 SM3 哈希链
dispense verify --bundle out/evidence.zip

# 4. baseline 对比：单源最简查找 vs 4 源裁决，量化差异
dispense baseline \
  --config config.example.yaml \
  --dispenses samples/dispenses_demo.csv \
  --out out/baseline_diff.csv

# 5. 端到端 1000 条：性能 + 内存压测
sh demo.sh  # 串 5 场景，scenario E 测 P95/内存
```

---

## 技术栈

- **语言**：Go ≥1.22
- **CLI**：[`spf13/cobra`](https://github.com/spf13/cobra)
- **YAML**：[`gopkg.in/yaml.v3`](https://gopkg.in/yaml.v3)
- **国密哈希**：[`github.com/tjfoc/gmsm/sm3`](https://github.com/tjfoc/gmsm)（SM3 哈希链留口，sha256 降级）
- **测试**：[`stretchr/testify`](https://github.com/stretchr/testify) + `testing/quick` 属性测试

---

## 目录结构

```
multi-source-dispenser-explain/
├── README.md                    # 本文件
├── .gitignore
├── buymeacoffee.png
├── config.example.yaml          # 4 源规则路径 + 优先级四元组
├── go.mod / go.sum
├── Makefile
├── cmd/
│   ├── dispense/                # 主 CLI（cobra 入口）
│   │   ├── main.go              # cobra 根命令
│   │   ├── evaluate.go          # evaluate 子命令
│   │   ├── verify.go            # verify 子命令
│   │   ├── export.go            # export 子命令
│   │   └── baseline.go          # baseline 子命令
│   ├── uiserver/                # M8 单页 Web UI（8080）
│   │   └── main.go
│   └── _gendispenses/           # 工具：生成 dispenses_large.csv（build tag tools）
├── internal/
│   ├── align/                   # M2 核心引擎（≈ 16 个 deep-dive 模块）
│   │   ├── normalize.go
│   │   ├── priority.go
│   │   ├── conflicts.go
│   │   ├── fallback.go
│   │   ├── engine.go
│   │   ├── paths.go             # 12 类裁决路径
│   │   ├── code_map.go
│   │   ├── indication.go
│   │   ├── specialty.go
│   │   ├── hospital_level.go
│   │   ├── version_diff.go
│   │   ├── conflict_detail.go
│   │   ├── escalation.go
│   │   ├── staleness.go
│   │   ├── priority_matrix.go
│   │   ├── synthetic_gen.go
│   │   ├── property_test.go
│   │   ├── benchutil.go
│   │   ├── scale_bench_test.go
│   │   └── baseline.go
│   ├── source/                  # M1 四源 loader
│   │   ├── types.go
│   │   ├── national.go
│   │   ├── provincial.go
│   │   ├── hospital_formulary.go
│   │   ├── antibiotic.go
│   │   ├── loader_registry.go
│   │   └── integration_test.go
│   ├── risk/                    # M3 红标三档
│   │   └── scorer.go
│   ├── explain/                 # M4 中文解释渲染
│   │   ├── renderer.go
│   │   └── templates/zh.go
│   ├── trace/                   # M5 JSONL + SM3 哈希链
│   │   ├── writer.go
│   │   └── schema.go
│   ├── report/                  # M6 飞检证据包
│   │   ├── zipper.go
│   │   └── verifier.go
│   ├── config/                  # YAML loader
│   │   └── loader.go
│   ├── model/                   # 数据契约 struct
│   │   └── ...
│   ├── logger/                  # 结构化 logger
│   │   └── logger.go
│   └── ui/                      # 可选单页 Web UI
│       └── server.go
├── samples/                     # 脱敏合成样例
│   ├── rules_national.yaml
│   ├── rules_provincial.yaml
│   ├── rules_hospital_formulary.yaml
│   ├── rules_antibiotic.yaml
│   ├── code_map.yaml
│   ├── indication_tags.yaml
│   ├── dept_hierarchy.yaml
│   └── dispenses_demo.csv / dispenses_large.csv
├── docs/
│   ├── data_contract.md             # v1 数据契约字段级 reference
│   ├── benchmark_methodology.md     # 端到端 benchmark 方法与结果（最终版）
│   ├── benchmark_results.txt        # 11 次端到端 1000-sample 跑测快照
│   ├── m1_loader_audit.md           # M1 loader 集成测试与覆盖审计
│   ├── property_test_results.md     # 4 invariant × 100 case 跑测结果
│   ├── hash_chain_determinism.md    # 哈希链决定性证明
│   ├── evidence_bundle_layout.md    # 飞检证据包内容清单
│   ├── risk_level_mapping.md        # 12 类裁决路径 → risk 映射表
│   └── demo_run.log                 # 5 场景 demo 跑测输出
└── out/                         # 运行产物（gitignore）
    └── screenshots/demo.png
```

---

## 开发状态

本项目已 **完成 Phase 4 全部 38 条任务**。任务清单见 `../task.json`，执行进度见 `../progress.txt`。

模块占比：

- **M2 核心引擎（对齐与优先级裁决）**：20 条任务（52.6%）
- **M0 脚手架 + M1 loader + M3 红标 + M4 解释 + M5 留痕 + M6 证据包 + M7 CLI + M8 Web / 清理**：18 条（47.4%）

## 验收（task 38 收尾实测，2026-07-04）

- `go vet ./...` 0 warning
- `go test ./...` 11 个包全部 PASS（cmd/dispense + internal/align + config + explain + explain/templates + logger + report + risk + source + trace + ui）
- `sh demo.sh` 5 场景全部 PASS：
  - **场景 A** evaluate 10 条：裁决 + 红色条目 ≥1
  - **场景 B** verify 飞检证据包：ok=true / errors=0
  - **场景 C** 缺源降级：缺源标注 + 风险等级上调
  - **场景 D** baseline 对比：version_hit_rate ≈ 0.60（≥30% 门槛）
  - **场景 E** 1000 条端到端：P95 ≤ 3s（实测 ≈ 0.07s）+ 内存 ≤ 300MB（实测 4 MB）
- 4 个 invariant × 100 随机用例 全部 PASS（`docs/property_test_results.md`）
- 哈希链决定性 1000 行末行稳定可重现（`docs/hash_chain_determinism.md`）
- M1 loader 集成测试 18 个用例 全部 PASS（`docs/m1_loader_audit.md`）
- 飞检证据包 10 个 report 包测试 全部 PASS（`docs/evidence_bundle_layout.md`）
- 反拟真纪律：所有 sample / test / doc 中 drug_code / drug_name / indication / specialty / patient_id / record_id / batch 全部 `<EXAMPLE_*>` 占位

## 截图占位

`out/screenshots/demo.png`（6415 字节 PNG）—— `sh demo.sh` 跑通后的 5 场景结果摘要占位图。运行 `sh demo.sh` 后会更新；CI 环境下可保留默认 PNG。

---

## License

MIT

---

## 支持作者

如果您觉得这个项目对您有帮助，欢迎打赏支持！
Wechat:gdgdmp
![Buy Me a Coffee](buymeacoffee.png)

**Buy me a coffee (crypto)**

| 币种 | 地址 |
|------|------|
| BTC | `bc1qc0f5tv577z7yt59tw8sqaq3tey98xehy32frzd` |
| ETH / USDT | `0x3b7b6c47491e4778157f0756102f134d05070704` |
| SOL | `6Xuk373zc6x6XWcAAuqvbWW92zabJdCmN3CSwpsVM6sd` |
