# evidence_bundle_layout.md · M6 飞检证据包内容清单（task 35）

> 状态：task 35 落盘（2026-07-03）。本文件由 `@phase4-execution` 维护，与 `internal/report/zipper.go` `Build` 输出对齐。
> 维护者：见 `CLAUDE.md` §M6 §Phase 3c。

## 1. 证据包总览

`internal/report/zipper.go::Build(Bundle) → BuiltBundle{ZipBytes, Checksums}` 把一次摆药环节的多源规则对齐结果拼成飞检证据包 `evidence.zip`。该 zip 是**离线可独立校验**的最小单位——不依赖外部服务、不依赖运行中内存状态，单文件即可交付飞检员。

| 维度 | 取值 |
|------|------|
| 实现位置 | `internal/report/zipper.go` |
| 入口函数 | `report.Build(Bundle)` |
| 输出形态 | `evidence.zip`（archive/zip 标准库，Deflate 压缩） |
| 校验入口 | `report.Verify(zipPath, VerifyOptions{UseSM3: true})` |
| CLI 调用 | `dispense export --out evidence.zip`（task 12/36 实装） |
| 校验 CLI | `dispense verify --bundle evidence.zip`（task 12/36 实装） |

## 2. zip 内容清单（task 35 step 1 + step 2 验收点 1）

| # | 附件名 | 类型 | 用途 | 大小估算 | 必含 |
|---|--------|------|------|---------:|:-----:|
| 1 | `decisions.csv` | 文本 CSV | 裁决记录人类可读视图（每条 record 一行，列头严格等于 `CSVColumns`）| 取决于决策量 | ✅ |
| 2 | `decisions.jsonl` | JSON Lines | 裁决记录 wire 视图（含 SM3/SHA-256 哈希链，可被 `Verify` 独立重算）| 取决于决策量 | ✅ |
| 3 | `red_flags.csv` | 文本 CSV | 仅 `risk_level=yellow|red` 的裁决，便于飞检员快速定位风险条目 | 取决于风险率 | ✅ |
| 4 | `rules/national.yaml` | 文本 YAML | 国家医保目录原样回填（顶层 `version` + `last_updated` + `rules`）| 8–64 KB | ✅ |
| 5 | `rules/provincial.yaml` | 文本 YAML | 省级补充目录原样回填 | 8–64 KB | ✅ |
| 6 | `rules/hospital_formulary.yaml` | 文本 YAML | 本院药事目录原样回填 | 8–64 KB | ✅ |
| 7 | `rules/antibiotic.yaml` | 文本 YAML | 抗菌药分级目录原样回填 | 8–64 KB | ✅ |
| 8 | `checksums.txt` | 纯文本 | 所有附件 SHA-256 hex（两空格分隔文件名，`sha256sum` 兼容格式）| 1.5 KB | ✅ |
| 9 | `README.txt` | 纯文本 | 索引（生成时间 + 操作者 + 总条目数 + yellow/red 计数 + 全部附件用途说明）| 1 KB | ✅ |

> task 35 step 2 验收点 1 锁定的「4 个核心附件」为上表前 5 行（含 `README.txt`）；`rules/*.yaml` 是 task 11/35 的「证据完整回路」必须，但属于补充元数据。

## 3. 写入顺序与字典序

`Build` 把所有附件先**全部备齐在内存**（`map[name][]byte`），再统一计算 SHA-256，最后一次性写到 zip writer。Entry 写入顺序固定为**字典序升序**——这保证：

1. 同输入两次 `Build` 产出 byte-identical zip（task 35 step 2 验收点 4）；
2. 跨机器/跨 OS 重建 zip 时 entry 顺序一致，便于 `unzip -l` 列表 diff；
3. 检查 zip 完整性时不需要关心随机 map iteration。

`zip.FileHeader.SetModTime` 强制固定为 `Bundle.GeneratedAt`（未指定时回退 `time.Now().UTC()`）——这是步骤 1 的关键，能消除"时间戳漂移导致的 zip 字节差异"。

## 4. checksums.txt 格式（task 35 step 2 验收点 2）

每行格式：`"<64-hex-sha256>  <name>"`（两空格分隔，与 GNU coreutils `sha256sum` 默认一致）：

```
<HEX_64>  decisions.csv
<HEX_64>  decisions.jsonl
<HEX_64>  red_flags.csv
<HEX_64>  README.txt
<HEX_64>  rules/antibiotic.yaml
<HEX_64>  rules/hospital_formulary.yaml
<HEX_64>  rules/national.yaml
<HEX_64>  rules/provincial.yaml
```

`checksums.txt` **自身也参与** SHA-256 计算的覆盖目录中——但其条目不会被校验（自洽）。`parseChecksums` 容忍空行、跳过 trim 空字符串；遇到非 64 字符 hex 返回字段级错误。

## 5. README.txt 索引内容

`README.txt` 是飞检员第一眼看到的入口，含：

```
multi-source-dispenser-explain · 飞检证据包 README
================================================

生成时间（UTC）: 2024-01-15T10:00:00Z
操作者: <OPERATOR>
裁决条目数: 3
  yellow: 1    red: 1

附件清单
--------
- README.txt : 本索引文件
- checksums.txt : 本包所有附件的 SHA-256（hex，空格分隔文件名）
- decisions.csv : 裁决记录 CSV（每条 record 一行；列见 CSVColumns）
- decisions.jsonl : 裁决记录 JSONL（含 SM3/SHA-256 哈希链，可被 verifier 独立重算）
- red_flags.csv : 红标记录 CSV（仅 risk_level=yellow 或 red）
- rules/antibiotic.yaml : antibiotic 源规则原样回填
- rules/hospital_formulary.yaml : hospital_formulary 源规则原样回填
- rules/national.yaml : national 源规则原样回填
- rules/provincial.yaml : provincial 源规则原样回填
```

操作者占位 `<OPERATOR>` 由 CLI 在调用 `Build` 时传入；未传则保留占位符，便于飞检员事后补签。

## 6. 验证入口与三档校验

`report.Verify(zipPath, VerifyOptions{UseSM3: true|false})` 返回结构化 `VerifyReport`：

| 校验档 | 错误级别 | 检查项 | 失败后行为 |
|--------|----------|--------|------------|
| **attachment 级** | fatal | 每个附件 SHA-256 与 `checksums.txt` 声明值一致；所有必含附件存在 | `OK=false`，`Errors` 列出 `sha256 mismatch` |
| **hash chain 级** | fatal | `decisions.jsonl` 每行 `prev_hash = 上一行 curr_hash`；首行 `prev_hash = GenesisPrevHash`；每行 `curr_hash = SM3(prev_hash || payload)`（`UseSM3=true` 时）| `OK=false`，`Chain[i].HashMatches=false`；`Errors` 包含 `line N` 行号 |
| **rule alignment 级** | warning | `rules/*.yaml` 顶层 `version` 字段存在；非空；可被 yaml.Unmarshal 解析 | `OK` 保持 true（飞检流程可继续），`Warnings` 列出 mismatch |

`VerifyReportJSON(rep)` 序列化为带缩进的 JSON（2 空格），便于飞检员直接 `cat` 阅读：

```json
{
  "ok": true,
  "verified_at": "2024-01-15T10:05:00Z",
  "use_sm3": true,
  "attachment_count": 9,
  "chain_line_count": 3,
  "chain_head": "0000000000000000000000000000000000000000000000000000000000000000",
  "chain_tail": "<64-hex-curr-hash>",
  "attachments": [...],
  "chain": [...],
  "alignment_mismatches": [...]
}
```

## 7. 测试覆盖矩阵

`internal/report/zipper_test.go`（task 35 step 2 收口，4 个用例）+ `internal/report/report_test.go`（task 11 5 个用例）合计 **10 个** report 包测试，全部 PASS：

| 用例 | 文件 | 覆盖点 |
|------|------|--------|
| `TestZipper_EdgeCase1_FourAttachmentsPresent` | zipper_test.go | zip 完整含 4 附件 + checksums.txt 列出每个附件 SHA-256 |
| `TestZipper_EdgeCase2_ChecksumsAccurate` | zipper_test.go | 重算 SHA-256 与 checksums.txt 一致 |
| `TestZipper_EdgeCase3_TamperAttachmentVerifyFails` | zipper_test.go | 篡改 red_flags.csv → Verify attachment mismatch |
| `TestZipper_EdgeCase4_ReopenZipContentConsistent` | zipper_test.go | 同 bundle 两次 Build byte-identical + 同 zip 两次打开读到 byte-identical entry bytes |
| `TestBuild_ZipContainsAllAttachments` | report_test.go | zip 包含所有 9 个附件（含四源 rules）|
| `TestBuild_ChecksumsAccurate` | report_test.go | 跨 zip 读取 checksums.txt 与重算一致 |
| `TestVerify_OK` | report_test.go | 正常 zip Verify 通过 + JSON 可序列化 |
| `TestVerify_TamperJSONL_FailsWithLineNumber` | report_test.go | 篡改 JSONL 中间行 → Verify chain hash mismatch |
| `TestVerify_TamperRuleYAML_FailsAttachmentCheck` | report_test.go | 篡改 rules/national.yaml → attachment sha mismatch |
| `TestBuild_DecisionsCSVHeaderMatchesSpec` | report_test.go | decisions.csv 列头严格等于 `CSVColumns` |

## 8. 反拟真纪律

- `README.txt` 操作者字段统一用 `<OPERATOR>` 占位；所有 record_id / drug_code 沿用 `<EXAMPLE_*>` 占位；
- 4 源 rules YAML 来自 `samples/rules_*.yaml`（task 14 落盘），其内容均为合成数据；
- `Operator` 字段可由 CLI 在 `--operator <name>` 显式传入（task 36 计划实现），默认占位不阻塞产物生成；
- 不向 evidence.zip 内写入任何生产机密、HIS 真实地址、患者标识。

## 9. 与其他 Phase 的连接

| 下游模块 | 本任务喂数 | 引用 |
|----------|------------|------|
| task 36 evaluate 子命令 | `Build(Bundle)` 入口 + `Verify` 校验回路 | §1 |
| task 38 末任务清理 | 删 `out/evidence.zip` / `out/verify_report.json` 但保留 `out/screenshots/` | docs/benchmark_methodology.md §场景 C |
| Phase 6 评估 | evidence.zip 在 demo.sh 场景 B 中跑通，作为完整性证据 | docs/demo_run.log |
| Phase 7 清理 | 不再单独清理——task 38 末任务已覆盖 | CLAUDE.md §Phase 7 |