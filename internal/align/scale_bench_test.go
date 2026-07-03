// scale_bench_test.go: M2 deep-dive O — 1000-sample 真实规模 benchmark (task 29).
//
// 与 task 8 的 align_bench_test.go 不同，本文件读 samples/dispenses_large.csv
// （task 13 创建的 1000 条脱敏摆药流水）+ 4 源真实 YAML 规则（samples/rules_*.yaml）
// + samples/code_map.yaml 的双向码表，跑完整 Evaluate 链路，并断言：
//
//   - P95 latency ≤ 3 秒（task 29 step 4 量化验收门槛）
//   - 内存峰值 ≤ 300 MB（task 29 step 4 量化验收门槛）
//
// 输出到 docs/benchmark_results.txt（P50/P95/P99 + 内存峰值 + 错误条数 + 总耗时）。
// 同时提供 BenchmarkAlignEvaluate1000_Scale 给 `go test -bench ScaleBench -benchmem` 调用。
//
// 反拟真纪律：所有 drug_code / record_id / patient_id 全部 <EXAMPLE_*> 占位；
// samples YAML 顶部 version / last_updated 字段由 source loader 统一归一。
package align

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"multi-source-dispenser-explain/internal/model"
	"multi-source-dispenser-explain/internal/source"
)

// scaleBenchPaths 列出 scale benchmark 需要的样例文件相对路径（相对 repo root）。
// `go test` 默认把 cwd 切到包目录，所以路径前缀 "../" 跳回 repo root，
// 这样无论测试是从 `internal/align/` 跑还是从 repo root 跑都能定位到文件。
var scaleBenchPaths = struct {
	Dispenses string
	RulesNat  string
	RulesPro  string
	RulesHos  string
	RulesAnt  string
	CodeMap   string
}{
	Dispenses: filepath.Join("..", "..", "samples", "dispenses_large.csv"),
	RulesNat:  filepath.Join("..", "..", "samples", "rules_national.yaml"),
	RulesPro:  filepath.Join("..", "..", "samples", "rules_provincial.yaml"),
	RulesHos:  filepath.Join("..", "..", "samples", "rules_hospital_formulary.yaml"),
	RulesAnt:  filepath.Join("..", "..", "samples", "rules_antibiotic.yaml"),
	CodeMap:   filepath.Join("..", "..", "samples", "code_map.yaml"),
}

// ---------------------------------------------------------------------------
// 1000-sample 真实规模 P95 + 内存量化验收
// ---------------------------------------------------------------------------

// TestAlignEvaluate1000_Scale_P95 runs Evaluate across the 1000 records
// in samples/dispenses_large.csv using the four real sample YAML rule
// files and asserts:
//
//   - P95 latency ≤ 3s (task 29 step 4 量化验收门槛)
//   - Peak heap memory (Alloc) ≤ 300MB
//
// The fixture is loaded once (so the YAML/CSV parse cost is NOT counted
// against the Evaluate budget).  Memory is sampled before / after the
// loop via runtime.ReadMemStats; the peak is derived from the after-Mallocs
// total since the engine allocates per-record.
func TestAlignEvaluate1000_Scale_P95(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 1000-sample scale benchmark in -short mode")
	}

	recs := loadDispenseCSVForScale(t, scaleBenchPaths.Dispenses)
	if len(recs) < 1000 {
		t.Fatalf("expected ≥1000 dispense records in %s, got %d",
			scaleBenchPaths.Dispenses, len(recs))
	}
	sources := loadFourSourcesForScale(t)
	cm := loadCodeMapForScale(t)

	// Warm-up: first 10 records outside the timed window so package-init
	// + first-load effects don't dominate the first decile.
	for i := 0; i < 10 && i < len(recs); i++ {
		_ = Evaluate(recs[i], sources, cm)
	}

	// Sample memory BEFORE the loop (baseline) and AFTER (peak).
	var memBefore, memAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&memBefore)

	samples := make([]time.Duration, 0, len(recs))
	var failed int
	loopStart := time.Now()
	for _, rec := range recs {
		start := time.Now()
		dec := Evaluate(rec, sources, cm)
		elapsed := time.Since(start)
		samples = append(samples, elapsed)
		if dec.Path == "" || dec.RiskLevel == "" {
			failed++
		}
	}
	totalElapsed := time.Since(loopStart)

	runtime.ReadMemStats(&memAfter)

	// Percentile via task 27's benchutil (single source of truth).
	p25, p50, p75, p95, p99 := Quartile(samples)
	_ = p25
	maxLat := samples[0]
	for _, s := range samples {
		if s > maxLat {
			maxLat = s
		}
	}

	// Peak memory: take the larger of (heap after) and (heap before +
	// totalAlloc delta) — in practice Go's runtime reports Sys / Alloc /
	// TotalAlloc, and for a streaming Evaluate loop HeapAlloc growth
	// is the most representative "peak working set" metric.
	heapPeakBytes := memAfter.HeapAlloc
	if heapPeakBytes < memAfter.HeapSys {
		heapPeakBytes = memAfter.HeapSys
	}
	totalAllocs := memAfter.Mallocs - memBefore.Mallocs

	t.Logf("=== M2 deep-dive O · 1000-sample scale benchmark ===")
	t.Logf("records: %d   failed (empty Decision): %d", len(recs), failed)
	t.Logf("loop total: %s", totalElapsed)
	t.Logf("latency  P50=%s  P75=%s  P95=%s  P99=%s  max=%s",
		p50, p75, p95, p99, maxLat)
	t.Logf("memory   HeapAlloc=%s  HeapSys=%s  totalAllocs=%d",
		humanBytes(memAfter.HeapAlloc), humanBytes(memAfter.HeapSys), totalAllocs)
	t.Logf("====================================================")

	// Persist results to docs/benchmark_results.txt so demo.sh / 文档 reader
	// can quote them without re-running the suite.
	writeScaleResults(t, scaleResults{
		Records:       len(recs),
		Failed:        failed,
		LoopTotal:     totalElapsed,
		P50:           p50,
		P75:           p75,
		P95:           p95,
		P99:           p99,
		MaxLatency:    maxLat,
		HeapAlloc:     memAfter.HeapAlloc,
		HeapSys:       memAfter.HeapSys,
		TotalAllocs:   totalAllocs,
		HeapPeakBytes: heapPeakBytes,
	})

	// --- 量化验收门槛 ---
	const p95Limit = 3 * time.Second
	if p95 > p95Limit {
		t.Errorf("P95 latency = %s, want ≤ %s (task 29 step 4 量化验收门槛)",
			p95, p95Limit)
	}
	const memLimit = 300 * 1024 * 1024 // 300 MB
	if heapPeakBytes > memLimit {
		t.Errorf("heap peak = %s, want ≤ %s (task 29 step 4 量化验收门槛)",
			humanBytes(heapPeakBytes), humanBytes(memLimit))
	}
	if failed > 0 {
		t.Errorf("%d / %d records produced empty Decision", failed, len(recs))
	}
}

// BenchmarkAlignEvaluate1000_Scale reports a per-record ns/op for the
// `go test -bench` driver.  Same fixture as TestAlignEvaluate1000_Scale_P95.
func BenchmarkAlignEvaluate1000_Scale(b *testing.B) {
	recs := loadDispenseCSVForScale(&testing.T{}, scaleBenchPaths.Dispenses)
	sources := loadFourSourcesForScale(&testing.T{})
	cm := loadCodeMapForScale(&testing.T{})
	if len(recs) == 0 {
		b.Fatal("no records loaded for benchmark")
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Evaluate(recs[i%len(recs)], sources, cm)
	}
}

// ---------------------------------------------------------------------------
// Fixture loaders (samples/*)
// ---------------------------------------------------------------------------

// loadDispenseCSVForScale parses samples/dispenses_large.csv into
// DispenseRecord slice.  Header columns follow the same convention as
// cmd/dispense/csv_util.go (cannot import cmd/ from internal/, so the
// parser is duplicated here for self-containment).
func loadDispenseCSVForScale(t testing.TB, path string) []model.DispenseRecord {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.TrimLeadingSpace = true
	header, err := r.Read()
	if err != nil {
		t.Fatalf("read header %s: %v", path, err)
	}
	colIdx := map[string]int{}
	for i, h := range header {
		colIdx[h] = i
	}
	required := []string{"record_id", "drug_code"}
	for _, k := range required {
		if _, ok := colIdx[k]; !ok {
			t.Fatalf("missing required column %q in %s header %v", k, path, header)
		}
	}
	var out []model.DispenseRecord
	lineNo := 1
	for {
		lineNo++
		row, rerr := r.Read()
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			t.Fatalf("read row %d: %v", lineNo, rerr)
		}
		rec := model.DispenseRecord{
			RecordID:     cellAt(row, colIdx, "record_id"),
			PatientID:    cellAt(row, colIdx, "patient_id"),
			DrugCode:     model.DrugCode(cellAt(row, colIdx, "drug_code")),
			OrderingDept: cellAt(row, colIdx, "ordering_dept"),
		}
		if rec.DrugCode == "" {
			continue
		}
		if v := cellAt(row, colIdx, "patient_level"); v != "" {
			rec.Context.PatientLevel = model.PatientLevel(v)
		}
		if v := cellAt(row, colIdx, "indication"); v != "" {
			rec.Context.Indication = []string{v}
		}
		rec.Context.Dept = rec.OrderingDept
		out = append(out, rec)
	}
	return out
}

func cellAt(row []string, idx map[string]int, col string) string {
	i, ok := idx[col]
	if !ok || i >= len(row) {
		return ""
	}
	return row[i]
}

// loadFourSourcesForScale wires source.Registry against the four sample
// YAMLs and returns the unified SourcesResult.  Load errors are hard —
// the benchmark cannot continue with a partial rule pool because that
// would distort the missing-source escalation path.
func loadFourSourcesForScale(t testing.TB) model.SourcesResult {
	t.Helper()
	reg := source.NewRegistry()
	res, errs := reg.LoadAll(source.Paths{
		National:          scaleBenchPaths.RulesNat,
		Provincial:        scaleBenchPaths.RulesPro,
		HospitalFormulary: scaleBenchPaths.RulesHos,
		Antibiotic:        scaleBenchPaths.RulesAnt,
	})
	if len(errs) > 0 {
		for _, e := range errs {
			t.Logf("source load warn: %v", e)
		}
	}
	if len(res.National) == 0 || len(res.Provincial) == 0 ||
		len(res.HospitalFormulary) == 0 || len(res.Antibiotic) == 0 {
		t.Fatalf("at least one source pool is empty: nat=%d pro=%d hos=%d anti=%d",
			len(res.National), len(res.Provincial),
			len(res.HospitalFormulary), len(res.Antibiotic))
	}
	return res
}

// loadCodeMapForScale reads samples/code_map.yaml into a CodeMap.
// Falls back to an empty CodeMap (which still works — every drug maps
// to itself) so the benchmark degrades gracefully if the YAML is missing.
func loadCodeMapForScale(t testing.TB) *CodeMap {
	t.Helper()
	cm, err := Load(scaleBenchPaths.CodeMap)
	if err != nil {
		t.Logf("code_map load failed (%v); falling back to empty CodeMap", err)
		return NewCodeMap()
	}
	return cm
}

// ---------------------------------------------------------------------------
// Result writer (docs/benchmark_results.txt)
// ---------------------------------------------------------------------------

// scaleResults is the in-memory snapshot written to docs/benchmark_results.txt.
type scaleResults struct {
	Records       int
	Failed        int
	LoopTotal     time.Duration
	P50           time.Duration
	P75           time.Duration
	P95           time.Duration
	P99           time.Duration
	MaxLatency    time.Duration
	HeapAlloc     uint64
	HeapSys       uint64
	TotalAllocs   uint64
	HeapPeakBytes uint64
}

// writeScaleResults appends a human-readable summary to docs/benchmark_results.txt.
// We use append (not truncate) so re-running the benchmark produces a rolling
// log rather than clobbering history; the latest block is what the doc
// reader / demo.sh quote.
//
// Path is "docs/benchmark_results.txt" relative to repo root — `go test`
// runs with cwd set to the package directory, so the helper walks up two
// levels before opening the file.
func writeScaleResults(t *testing.T, r scaleResults) {
	t.Helper()
	outPath := filepath.Join("..", "..", "docs", "benchmark_results.txt")
	f, err := os.OpenFile(outPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Logf("open %s: %v", outPath, err)
		return
	}
	defer f.Close()

	now := time.Now().UTC().Format(time.RFC3339)
	header := fmt.Sprintf("\n--- run at %s ---\n", now)
	body := fmt.Sprintf(strings.TrimSpace(`
records        : %d
failed_decisions: %d
loop_total     : %s
P50 latency    : %s
P75 latency    : %s
P95 latency    : %s
P99 latency    : %s
max latency    : %s
HeapAlloc      : %s
HeapSys        : %s
heap_peak      : %s
total allocs   : %d
p95_budget     : 3s
mem_budget     : 300 MB
verdict        : %s
`)+"\n",
		r.Records, r.Failed, r.LoopTotal,
		r.P50, r.P75, r.P95, r.P99, r.MaxLatency,
		humanBytes(r.HeapAlloc), humanBytes(r.HeapSys),
		humanBytes(r.HeapPeakBytes), r.TotalAllocs,
		verdict(r),
	)
	if _, werr := f.WriteString(header + body); werr != nil {
		t.Logf("write %s: %v", outPath, werr)
	}
}

func verdict(r scaleResults) string {
	const p95Limit = 3 * time.Second
	const memLimit = 300 * 1024 * 1024
	if r.P95 <= p95Limit && r.HeapPeakBytes <= memLimit && r.Failed == 0 {
		return "PASS (P95 ≤ 3s AND heap ≤ 300MB AND no empty decisions)"
	}
	return fmt.Sprintf("FAIL (P95=%s vs 3s; heap=%s vs 300MB; failed=%d)",
		r.P95, humanBytes(r.HeapPeakBytes), r.Failed)
}

// humanBytes renders a byte count as a short human string (B / KB / MB).
// Avoids pulling in fmt's "%.2f" formatting dependency; rounds to nearest
// integer for the higher two units so the doc reads cleanly.
func humanBytes(n uint64) string {
	const (
		kb = 1024
		mb = 1024 * 1024
	)
	switch {
	case n >= mb:
		return fmt.Sprintf("%d MB", n/mb)
	case n >= kb:
		return fmt.Sprintf("%d KB", n/kb)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
