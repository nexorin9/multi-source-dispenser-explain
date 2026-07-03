# Multi-Source Dispenser Rule Alignment & Explainability Tool (multi-source-dispenser-explain)

> A multi-source rule alignment + explanation trail + red-flag early warning + flying inspection evidence bundle tool for the **hospital pharmacy dispensing stage**.
> Go ≥1.22 single-file binary, offline CLI, no HIS core changes.

---

## Background

**Problem**: Pharmacists in their daily dispensing face the overlap of **national insurance formulary + provincial supplementary formulary + hospital pharmacy formulary + antibiotic grading formulary** — four sources of rules, with weekly/monthly version switches. When a prescription triggers "restricted use / hospital-level restriction / indication restriction / specialty restriction / self-pay" at the dispensing stage, the pharmacist **needs to answer three questions quickly**:

1. Should this drug be billed as Category A, Category B, or self-pay?
2. **Why** is this the verdict (which rule, which version)?
3. If a medical insurance office / health commission flying inspection visits, can we **export the complete evidence bundle with one command**?

**Current pain point**: Most HIS systems only show the four words "per insurance regulations", lacking structured reasoning + pre-flagged risk + a full audit trail reconciliation. When facing patient complaints, insurance rejections, or flying inspection reviews, the pharmacist has **no paste-ready explainable conclusion to drop into a ticket**.

**Tool goal**: Upgrade the four words "per insurance regulations" into **"structured reasoning for A / B / not-covered + pre-flagged risk + full audit trail reconciliation"**.

---

## Stakeholders

| Role | Pain Point | How the Tool Helps |
|------|-----------|--------------------|
| **Front-line pharmacist** | Sees restricted-use drugs when dispensing but doesn't know how to explain | One-line Chinese `reason_zh` states the basis |
| **Department head** | Conflicting rule scopes across sources — whose authority wins? | Field conflict source comparison + priority matrix |
| **Medical insurance office** | Reimbursement appeal needs to trace back to rule versions | Hash-chain audit trail + rule version snapshot diff |
| **IT department** | Interface errors — is it HIS, insurance, or in-hospital? | `source_field_trace` field lineage |
| **Flying inspection / health commission** | Inspections demand a complete evidence bundle | One-command zip export (with csv+jsonl+rules+checksums) |

---

## Data Contract Summary (v1; see `docs/data_contract.md` for details)

Four rule sources:

- **National insurance formulary** (`national`): A / B / self-pay + hospital-level restriction + indication restriction + specialty restriction
- **Provincial supplementary formulary** (`provincial`): same schema
- **Hospital formulary** (`hospital_formulary`): hospital-customized restrictions
- **Antibiotic grading formulary** (`antibiotic`): non-restricted / restricted / special-use

Four-tier priority (contextual priority state machine):

```
Insurance > Hospital Formulary > Antibiotic > Restricted Use
```

The verdict outputs 12 paths (excerpt):

- `甲类` (Category A) / `乙类` (Category B) / `乙类_限二级以上` (Cat B — Level 2+ only) / `乙类_限适应症` (Cat B — Indication) / `乙类_限专科` (Cat B — Specialty)
- `自费_限医院级别` (Self-pay — Level) / `自费_限适应症` (Self-pay — Indication) / `自费_限专科` (Self-pay — Specialty)
- `冲突_口径冲突` (Conflict — Scope Conflict) / `冲突_多源冲突` (Conflict — Multi-source) / `冲突_待人工` (Conflict — Manual Review)
- `缺源_降级裁决` (Missing Source — Degraded Verdict)

Red-flag three tiers: `none` (normal) / `yellow` (missing source / unmet level) / `red` (rejection / conflict).

---

## Five-Scenario Acceptance Stories

| Scenario | Trigger | System Produces | Pass When |
|----------|---------|-----------------|-----------|
| **A — Normal verdict** | Dispense 10 common drugs | 10 verdicts + `reason_zh` + `risk_level` | Contains A / B / self-pay paths, red-flagged items ≥ 1 |
| **B — Flying inspection verification** | Export `evidence.zip` | `verify_report.json` with all attachments ok + complete hash chain | `verify` subcommand exits 0, all checksums match |
| **C — Missing-source degradation** | Remove provincial formulary then evaluate | Missing-source label + risk level raised one tier | `reason_zh` contains "省级目录缺失 v2024.1" (provincial formulary missing) |
| **D — Baseline comparison** | Compared with single-source simplest lookup | `baseline_diff.csv` | Rule version hit-rate delta ≥ 30% |
| **E — 1000-row end-to-end** | `samples/dispenses_large.csv` | P95 ≤ 3s + memory ≤ 300MB | `/usr/bin/time -v` output meets target |

---

## Five Demo Commands

```bash
# 1. Normal verdict: 10 dispenses → write decisions + red flags
dispense evaluate \
  --config config.example.yaml \
  --dispenses samples/dispenses_demo.csv \
  --out out/

# 2. Flying inspection evidence bundle: assemble zip (csv + jsonl + rules + checksums)
dispense export \
  --config config.example.yaml \
  --dispenses samples/dispenses_demo.csv \
  --out out/evidence.zip

# 3. Verify evidence bundle: recompute SHA-256 + replay SM3 hash chain
dispense verify --bundle out/evidence.zip

# 4. Baseline comparison: single-source simplest lookup vs 4-source verdict, quantify diff
dispense baseline \
  --config config.example.yaml \
  --dispenses samples/dispenses_demo.csv \
  --out out/baseline_diff.csv

# 5. End-to-end 1000 rows: performance + memory stress test
sh demo.sh  # runs all 5 scenarios, scenario E measures P95/memory
```

---

## Technology Stack

- **Language**: Go ≥1.22
- **CLI**: [`spf13/cobra`](https://github.com/spf13/cobra)
- **YAML**: [`gopkg.in/yaml.v3`](https://gopkg.in/yaml.v3)
- **National crypto hash**: [`github.com/tjfoc/gmsm/sm3`](https://github.com/tjfoc/gmsm) (SM3 hash-chain port, sha256 fallback)
- **Testing**: [`stretchr/testify`](https://github.com/stretchr/testify) + `testing/quick` property tests

---

## Directory Structure

```
multi-source-dispenser-explain/
├── README.md                    # This file
├── .gitignore
├── buymeacoffee.png
├── config.example.yaml          # 4 rule source paths + priority 4-tuple
├── go.mod / go.sum
├── Makefile
├── cmd/
│   ├── dispense/                # Main CLI (cobra entry)
│   │   ├── main.go              # cobra root command
│   │   ├── evaluate.go          # evaluate subcommand
│   │   ├── verify.go            # verify subcommand
│   │   ├── export.go            # export subcommand
│   │   └── baseline.go          # baseline subcommand
│   ├── uiserver/                # M8 single-page Web UI (8080)
│   │   └── main.go
│   └── _gendispenses/           # Tool: generate dispenses_large.csv (build tag tools)
├── internal/
│   ├── align/                   # M2 core engine (~16 deep-dive modules)
│   │   ├── normalize.go
│   │   ├── priority.go
│   │   ├── conflicts.go
│   │   ├── fallback.go
│   │   ├── engine.go
│   │   ├── paths.go             # 12 verdict paths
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
│   ├── source/                  # M1 four-source loader
│   │   ├── types.go
│   │   ├── national.go
│   │   ├── provincial.go
│   │   ├── hospital_formulary.go
│   │   ├── antibiotic.go
│   │   ├── loader_registry.go
│   │   └── integration_test.go
│   ├── risk/                    # M3 red-flag three tiers
│   │   └── scorer.go
│   ├── explain/                 # M4 Chinese explanation renderer
│   │   ├── renderer.go
│   │   └── templates/zh.go
│   ├── trace/                   # M5 JSONL + SM3 hash chain
│   │   ├── writer.go
│   │   └── schema.go
│   ├── report/                  # M6 flying inspection evidence bundle
│   │   ├── zipper.go
│   │   └── verifier.go
│   ├── config/                  # YAML loader
│   │   └── loader.go
│   ├── model/                   # Data contract struct
│   │   └── ...
│   ├── logger/                  # Structured logger
│   │   └── logger.go
│   └── ui/                      # Optional single-page Web UI
│       └── server.go
├── samples/                     # Desensitized synthetic samples
│   ├── rules_national.yaml
│   ├── rules_provincial.yaml
│   ├── rules_hospital_formulary.yaml
│   ├── rules_antibiotic.yaml
│   ├── code_map.yaml
│   ├── indication_tags.yaml
│   ├── dept_hierarchy.yaml
│   └── dispenses_demo.csv / dispenses_large.csv
├── docs/
│   ├── data_contract.md             # v1 data contract field reference
│   ├── benchmark_methodology.md     # End-to-end benchmark method & results (final)
│   ├── benchmark_results.txt        # 11 runs of end-to-end 1000-sample snapshot
│   ├── m1_loader_audit.md           # M1 loader integration tests & coverage audit
│   ├── property_test_results.md     # 4 invariants × 100 cases run results
│   ├── hash_chain_determinism.md    # Hash chain determinism proof
│   ├── evidence_bundle_layout.md    # Flying inspection evidence bundle contents
│   ├── risk_level_mapping.md        # 12 verdict paths → risk mapping table
│   └── demo_run.log                 # 5-scenario demo run output
└── out/                         # Runtime output (gitignore)
    └── screenshots/demo.png
```

---

## Development Status

This project has completed **all 38 Phase 4 tasks**. See `../task.json` for the task list and `../progress.txt` for execution progress.

Module proportion:

- **M2 core engine (alignment & priority verdict)**: 20 tasks (52.6%)
- **M0 scaffolding + M1 loader + M3 red flag + M4 explanation + M5 audit trail + M6 evidence bundle + M7 CLI + M8 Web / cleanup**: 18 tasks (47.4%)

## Acceptance (task 38 final run, 2026-07-04)

- `go vet ./...` 0 warnings
- `go test ./...` all 11 packages PASS (cmd/dispense + internal/align + config + explain + explain/templates + logger + report + risk + source + trace + ui)
- `sh demo.sh` all 5 scenarios PASS:
  - **Scenario A** evaluate 10 rows: verdict + red items ≥ 1
  - **Scenario B** verify flying inspection bundle: ok=true / errors=0
  - **Scenario C** missing-source degradation: missing-source label + raised risk
  - **Scenario D** baseline comparison: `version_hit_rate` ≈ 0.60 (≥ 30% threshold)
  - **Scenario E** 1000-row end-to-end: P95 ≤ 3s (measured ≈ 0.07s) + memory ≤ 300MB (measured 4 MB)
- 4 invariants × 100 randomized cases all PASS (`docs/property_test_results.md`)
- Hash chain determinism 1000 rows, last row stable and reproducible (`docs/hash_chain_determinism.md`)
- M1 loader integration tests 18 cases all PASS (`docs/m1_loader_audit.md`)
- Flying inspection evidence bundle 10 report-bundle tests all PASS (`docs/evidence_bundle_layout.md`)
- Anti-real-data discipline: in all samples / tests / docs, `drug_code` / `drug_name` / `indication` / `specialty` / `patient_id` / `record_id` / `batch` are all `<EXAMPLE_*>` placeholders

## Screenshot Placeholder

`out/screenshots/demo.png` (6415-byte PNG) — placeholder image of the 5-scenario result summary after `sh demo.sh` runs. Refreshed after running `sh demo.sh`; default PNG can be preserved in CI environments.

---

## License

MIT
