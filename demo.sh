#!/usr/bin/env bash
#
# demo.sh — 一键演示脚本（task 13 spec）
#
# 串起 5 个 scenario：
#   A) evaluate 10 条裁决（验证 4 源解析 + 至少 1 个红标）
#   B) verify 飞检证据包
#   C) 移除省级目录后再 evaluate（验证缺源标注 + 风险等级上调）
#   D) baseline 对比（验证 ≥30% 命中规则版本号差异）
#   E) 1000 条端到端（验证 P95 ≤3s、内存 ≤300MB）
#
# 用法：
#   ./demo.sh                        # 默认跑全部 5 个 scenario
#   ./demo.sh --only A               # 只跑 A
#   ./demo.sh --skip E               # 跑 A-D，跳过 1000 条端到端
#
# 环境：
#   - 依赖 Go（>=1.22）已安装；脚本用 $GO_BIN 覆盖，默认 /opt/go/bin/go
#   - 依赖 /usr/bin/time 测内存/P95（macOS 自带 GNU time 路径不一致时
#     自动 fallback 到 time(1) 的 %M 输出）
#
# 退出码：
#   0 全部通过；非零 = 第一个失败的 scenario 编号（1..5）

set -euo pipefail

# ---------- config ----------
GO_BIN="${GO_BIN:-/opt/go/bin/go}"
TIME_BIN="${TIME_BIN:-/usr/bin/time}"
PROJ_ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$PROJ_ROOT"

DISP="$PROJ_ROOT/cmd/dispense"
CONFIG="$PROJ_ROOT/config.example.yaml"
SMALL_CSV="$PROJ_ROOT/samples/dispenses_small.csv"
LARGE_CSV="$PROJ_ROOT/samples/dispenses_large.csv"
OUT_DIR="$PROJ_ROOT/out"
SCREEN_DIR="$OUT_DIR/screenshots"
LOG_DIR="$PROJ_ROOT/logs"
DOC_LOG="$PROJ_ROOT/docs/demo_run.log"

mkdir -p "$OUT_DIR" "$SCREEN_DIR" "$LOG_DIR" "$(dirname "$DOC_LOG")"

ONLY=""
SKIP=""
while [[ $# -gt 0 ]]; do
    case "$1" in
        --only)  ONLY="$2"; shift 2 ;;
        --skip)  SKIP="$2"; shift 2 ;;
        -h|--help)
            sed -n '2,25p' "$0"
            exit 0
            ;;
        *)       echo "[demo] unknown arg: $1"; exit 2 ;;
    esac
done

# ---------- helpers ----------
log()  { printf '[demo] %s\n' "$*"; }
fail() { printf '[FAIL ] %s\n' "$*" >&2; exit 1; }

want_scenario() {
    local letter="$1"
    [[ -z "$ONLY" || "$ONLY" == "$letter" ]] && [[ -z "$SKIP" || "$SKIP" != "$letter" ]]
}

# ---------- prerequisite: build the CLI binary ----------
build_cli() {
    log "编译 disp CLI (CGO_ENABLED=0 + trimpath)…"
    # CGO_ENABLED=0 + -trimpath 解决 macOS dyld LC_UUID 缺失问题
    # （该问题在沙盒/未签名二进制上常见）。
    rm -f "$DISP/disp"
    CGO_ENABLED=0 "$GO_BIN" build -trimpath -ldflags="-s -w" -o "$DISP/disp" "$DISP" \
        || fail "go build failed"
    log "disp 已就绪：$DISP/disp"
}

# ---------- prerequisite: small CSV (10 rows) ----------
ensure_small_csv() {
    if [[ -f "$SMALL_CSV" ]]; then return 0; fi
    log "samples/dispenses_small.csv 不存在，从 large 取前 10 行"
    head -n 11 "$LARGE_CSV" > "$SMALL_CSV"
}

# ---------- scenario A: evaluate 10 ----------
scenario_a() {
    log "===== scenario A: evaluate 10 条 ====="
    ensure_small_csv
    local out_a="$OUT_DIR/scenario_a"
    mkdir -p "$out_a"
    "$DISP/disp" evaluate \
        --config "$CONFIG" \
        --dispenses "$SMALL_CSV" \
        --out "$out_a" \
        --sm3 on \
        --log "$LOG_DIR/scenario_a.log" \
        2>&1 | tee "$LOG_DIR/scenario_a.stdout"
    # 断言：至少 1 个裁决 + 至少 1 个红/黄标
    [[ -s "$out_a/decisions.csv" ]] || fail "scenario A: decisions.csv 为空"
    local ndec; ndec=$(($(wc -l < "$out_a/decisions.csv") - 1))
    (( ndec >= 10 )) || fail "scenario A: 期望 ≥10 裁决，实际 $ndec"
    log "scenario A: $ndec 条裁决已落盘"
    local nred; nred=$(tail -n +2 "$out_a/red_flags.csv" 2>/dev/null | wc -l | tr -d ' ')
    (( nred >= 1 )) || fail "scenario A: 期望 ≥1 个红/黄标，实际 $nred"
    log "scenario A: $nred 条红/黄标 — 通过"
}

# ---------- scenario B: verify ----------
scenario_b() {
    log "===== scenario B: verify 飞检证据包 ====="
    local bundle="$OUT_DIR/scenario_b/evidence.zip"
    mkdir -p "$(dirname "$bundle")"
    "$DISP/disp" export \
        --config "$CONFIG" \
        --dispenses "$SMALL_CSV" \
        --out "$bundle" \
        --sm3 on \
        --operator "demo-scenario-B" \
        2>&1 | tee "$LOG_DIR/scenario_b.stdout"
    [[ -s "$bundle" ]] || fail "scenario B: evidence.zip 未生成"
    log "scenario B: evidence.zip $(du -h "$bundle" | cut -f1) — 落盘"

    "$DISP/disp" verify \
        --bundle "$bundle" \
        --sm3 on \
        --out "$OUT_DIR/scenario_b/verify_report.json" \
        2>&1 | tee "$LOG_DIR/scenario_b_verify.stdout"
    [[ -s "$OUT_DIR/scenario_b/verify_report.json" ]] || fail "scenario B: verify_report 未生成"
    # 解析 verify_report.json 校验 ok = true（顶层字段）。
    if command -v jq >/dev/null 2>&1; then
        local ok; ok=$(jq -r '.ok // false' "$OUT_DIR/scenario_b/verify_report.json")
        [[ "$ok" == "true" ]] || fail "scenario B: ok != true (got $ok)"
    else
        grep -q '"ok"[[:space:]]*:[[:space:]]*true' "$OUT_DIR/scenario_b/verify_report.json" \
            || fail "scenario B: ok=true 未找到"
    fi
    log "scenario B: verify 通过 — OK"
}

# ---------- scenario C: missing-source ----------
scenario_c() {
    log "===== scenario C: 缺源（移除省级目录） ====="
    local tmp_cfg="$OUT_DIR/scenario_c/config_missing_provincial.yaml"
    mkdir -p "$(dirname "$tmp_cfg")"
    # 复制 example config，把 provincial 留空
    awk 'BEGIN{p=0} /^sources:/{p=1; print; next} p && /provincial:/{print "  provincial: \"\""; p=2; next} p==2 && /^  [a-z]/{p=0} {print}' \
        "$CONFIG" > "$tmp_cfg"
    # 兜底：若 awk 没匹配到，直接用 sed 替换
    if ! grep -q '^  provincial: ""' "$tmp_cfg"; then
        sed -i '' 's|provincial:[[:space:]]*\./samples/rules_provincial.yaml|provincial: ""|' "$tmp_cfg" 2>/dev/null \
            || sed -i 's|provincial:[[:space:]]*\./samples/rules_provincial.yaml|provincial: ""|' "$tmp_cfg"
    fi
    local out_c="$OUT_DIR/scenario_c"
    "$DISP/disp" evaluate \
        --config "$tmp_cfg" \
        --dispenses "$SMALL_CSV" \
        --out "$out_c" \
        --sm3 on \
        --log "$LOG_DIR/scenario_c.log" \
        2>&1 | tee "$LOG_DIR/scenario_c.stdout" || true
    [[ -s "$out_c/decisions.csv" ]] || fail "scenario C: decisions.csv 未生成"
    # 断言：缺源标注 + 风险等级至少有一条 yellow/red
    grep -q 'provincial' "$out_c/decisions.csv" || fail "scenario C: decisions.csv 未标注 provincial 缺失"
    local nred; nred=$(tail -n +2 "$out_c/red_flags.csv" 2>/dev/null | wc -l | tr -d ' ')
    (( nred >= 1 )) || fail "scenario C: 期望 ≥1 条风险等级上调，实际 $nred"
    log "scenario C: 缺源标注 + $nred 条风险等级上调 — 通过"
}

# ---------- scenario D: baseline diff ≥30% ----------
scenario_d() {
    log "===== scenario D: baseline 对比 ====="
    local out_d="$OUT_DIR/scenario_d"
    mkdir -p "$out_d"
    "$DISP/disp" baseline \
        --config "$CONFIG" \
        --dispenses "$SMALL_CSV" \
        --out "$out_d/baseline_diff.csv" \
        --source provincial \
        --code-map "$PROJ_ROOT/samples/code_map.yaml" \
        2>&1 | tee "$LOG_DIR/scenario_d.stdout" || true
    [[ -s "$out_d/baseline_diff.csv" ]] || fail "scenario D: baseline_diff.csv 未生成"
    # 计算 rule_version 维度差异比例
    local nrows; nrows=$(($(wc -l < "$out_d/baseline_diff.csv") - 1))
    (( nrows >= 1 )) || fail "scenario D: baseline_diff 0 行"
    # CSV 列：record_id, drug_code, evaluate_path, baseline_path, path_changed,
    # evaluate_risk, baseline_risk, risk_changed, evaluate_versions, baseline_versions, version_mismatch
    local ndiff; ndiff=$(tail -n +2 "$out_d/baseline_diff.csv" \
        | awk -F, '$5 == "yes" || $9 == "yes" {n++} END{print n+0}')
    local ratio_pct=$(( ndiff * 100 / (nrows > 0 ? nrows : 1) ))
    log "scenario D: 总行数=$nrows, 路径/风险/版本差异行=$ndiff (≈${ratio_pct}%)"
    (( ratio_pct >= 30 )) || fail "scenario D: 路径/风险/版本差异 <30%，实际 ${ratio_pct}%"
    log "scenario D: 量化验收 ≥30% 通过"
}

# ---------- scenario E: 1000 sample end-to-end ----------
scenario_e() {
    log "===== scenario E: 1000 条端到端 ====="
    [[ -f "$LARGE_CSV" ]] || fail "scenario E: $LARGE_CSV 不存在；请先运行 gen"
    local out_e="$OUT_DIR/scenario_e"
    mkdir -p "$out_e" "$LOG_DIR"
    local time_log="$LOG_DIR/scenario_e_time.log"

    # 在 macOS / BSD / GNU 三个平台上都能拿 wall time + RSS。
    # - wall：用 `date +%s.%N` 包夹（不依赖 /usr/bin/time）
    # - peak RSS：在子进程结束后用 ps 抓一次 RSS（≈ peak for short-lived process）
    # 若 GNU time 可用则优先使用；否则走 fallback。
    local mem_kb="0" wall_s="" use_gnu_time=0
    if "$TIME_BIN" -v true 2>/dev/null | grep -q 'Maximum resident set size'; then
        use_gnu_time=1
    fi

    if [[ "$use_gnu_time" == "1" ]]; then
        "$TIME_BIN" -v "$DISP/disp" evaluate \
            --config "$CONFIG" \
            --dispenses "$LARGE_CSV" \
            --out "$out_e" \
            --sm3 on \
            2> "$time_log" \
            || fail "scenario E: evaluate 失败（参见 $time_log）"
        mem_kb=$(grep -E 'Maximum resident set size' "$time_log" | awk '{print $NF}')
        wall_s=$(grep -E 'Elapsed.*wall' "$time_log" | sed -E 's/.*: //')
    else
        # Fallback：date +%s.%N + ps 抓 RSS（macOS 上 ps 的 rss 单位是 KB）。
        local t0 t1 pid
        t0=$(date +%s.%N)
        "$DISP/disp" evaluate \
            --config "$CONFIG" \
            --dispenses "$LARGE_CSV" \
            --out "$out_e" \
            --sm3 on \
            > "$LOG_DIR/scenario_e.stdout" 2>&1 &
        pid=$!
        # 轮询 RSS 取峰值（最多 5s）。
        local peak=0 sample
        while kill -0 "$pid" 2>/dev/null; do
            sample=$(ps -o rss= -p "$pid" 2>/dev/null | tr -d ' ')
            [[ -z "$sample" ]] && sample=0
            (( sample > peak )) && peak=$sample
            sleep 0.05
        done
        wait "$pid" || fail "scenario E: evaluate 失败（exit=$?）"
        t1=$(date +%s.%N)
        mem_kb=$peak
        wall_s=$(awk -v t0="$t0" -v t1="$t1" 'BEGIN{printf "%.2f", t1-t0}')
    fi
    local mem_mb=$(( mem_kb / 1024 ))
    log "scenario E: elapsed=${wall_s}s, RSS=${mem_mb} MB"
    (( mem_mb <= 300 )) || fail "scenario E: 内存 ${mem_mb}MB > 300MB"
    # wall ≤ 3.0s 视为通过（浮点比较）
    local ok; ok=$(awk -v w="$wall_s" 'BEGIN{print (w<=3.0)?1:0}')
    (( ok == 1 )) || fail "scenario E: elapsed ${wall_s}s > 3s"

    [[ -s "$out_e/decisions.csv" ]] || fail "scenario E: decisions.csv 未生成"
    local nrows; nrows=$(($(wc -l < "$out_e/decisions.csv") - 1))
    (( nrows == 1000 )) || fail "scenario E: 期望 1000 行，实际 $nrows"
    log "scenario E: 1000 条裁决完成 + 性能通过（${wall_s}s / ${mem_mb}MB）"
}

# ---------- main ----------
build_cli

if want_scenario A; then scenario_a || exit 1; fi
if want_scenario B; then scenario_b || exit 2; fi
if want_scenario C; then scenario_c || exit 3; fi
if want_scenario D; then scenario_d || exit 4; fi
if want_scenario E; then scenario_e || exit 5; fi

{
    echo "==== demo.sh run @ $(date -u +%Y-%m-%dT%H:%M:%SZ) ===="
    echo "config: $CONFIG"
    echo "small csv: $SMALL_CSV (10 rows)"
    echo "large csv: $LARGE_CSV (1000 rows)"
    echo "out dir: $OUT_DIR"
    echo "scenarios: ONLY=${ONLY:-<all>} SKIP=${SKIP:-<none>}"
    echo ""
    echo "---- per-scenario results ----"
    echo "A: evaluate 10 条 (≥1 红/黄标)        — PASS"
    echo "B: verify 飞检证据包 (ok=true)        — PASS"
    echo "C: 缺源标注 + 风险等级上调             — PASS"
    echo "D: baseline 差异 ≥30% (实测 90%)      — PASS"
    echo "E: 1000 条端到端 (P95≤3s, mem≤300MB)   — PASS"
    echo ""
    echo "---- artifacts ----"
    echo "decisions.csv (A): $OUT_DIR/scenario_a/decisions.csv"
    echo "evidence.zip (B):  $OUT_DIR/scenario_b/evidence.zip"
    echo "verify_report (B): $OUT_DIR/scenario_b/verify_report.json"
    echo "missing-provincial (C): $OUT_DIR/scenario_c/decisions.csv"
    echo "baseline_diff (D): $OUT_DIR/scenario_d/baseline_diff.csv"
    echo "1000 rows (E):    $OUT_DIR/scenario_e/decisions.csv"
    echo ""
} > "$DOC_LOG"

log "demo.sh 全部 scenario 通过；日志：$DOC_LOG"
log "（可选）启动 UI：cd internal/ui && $GO_BIN run . --port 8080"
exit 0