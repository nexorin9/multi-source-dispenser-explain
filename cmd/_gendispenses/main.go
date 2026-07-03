// Command _gendispenses generates samples/dispenses_large.csv for demo.sh.
//
// Build tag `tools` keeps `go build ./...` and `go test ./...` from
// compiling this generator.  To regenerate the sample:
//
//	go run -tags tools ./cmd/_gendispenses -out samples/dispenses_large.csv -n 1000
//
// All identifiers are <EXAMPLE_*> placeholders (反拟真).
//
//go:build tools

package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"time"
)

const header = "record_id,patient_id,drug_code,qty,ordering_dept,dispensed_at,patient_level,indication"

// drugCatalog enumerates the drug codes that appear across the four rule
// sources.  Each entry carries a "scenario hint" so the generator biases
// 25% / 50% / 15% / 10% of rows toward 甲类 / 乙类 / 自费 / 冲突_待人工.
type drugCatalog struct {
	Code   string
	Class  string // 甲类 / 乙类 / 自费
	Path   string // 甲类 / 乙类 / 自费 / 冲突_待人工
	Spc    string // typical ordering dept
	Indics []string
}

var catalog = []drugCatalog{
	// national-only (甲类 unlimited)
	{"<EXAMPLE_DRUG_001>", "甲类", "甲类", "<EXAMPLE_DEPT_INTERNAL>", nil},
	{"<EXAMPLE_DRUG_007>", "甲类", "甲类", "<EXAMPLE_DEPT_INTERNAL>", nil},
	{"<EXAMPLE_DRUG_009>", "甲类", "甲类", "<EXAMPLE_DEPT_INTERNAL>", nil},
	// 乙类 with indication/specialty limits
	{"<EXAMPLE_DRUG_002>", "乙类", "乙类", "<EXAMPLE_DEPT_INTERNAL>", []string{"<EXAMPLE_INDICATION_001>"}},
	{"<EXAMPLE_DRUG_003>", "乙类", "乙类", "<EXAMPLE_DEPT_CARDIO>", []string{"<EXAMPLE_INDICATION_002>"}},
	{"<EXAMPLE_DRUG_005>", "乙类", "乙类", "<EXAMPLE_DEPT_NEPHRO>", []string{"<EXAMPLE_INDICATION_003>"}},
	{"<EXAMPLE_DRUG_008>", "乙类", "乙类", "<EXAMPLE_DEPT_INTERNAL>", []string{"<EXAMPLE_INDICATION_005>"}},
	{"<EXAMPLE_DRUG_010>", "乙类", "乙类", "<EXAMPLE_DEPT_RESP>", []string{"<EXAMPLE_INDICATION_006>"}},
	{"<EXAMPLE_DRUG_016>", "乙类", "乙类", "<EXAMPLE_DEPT_NEPHRO>", []string{"<EXAMPLE_INDICATION_011>"}},
	{"<EXAMPLE_DRUG_018>", "乙类", "乙类", "<EXAMPLE_DEPT_INTERNAL>", []string{"<EXAMPLE_INDICATION_012>"}},
	// 自费 (national level 三级)
	{"<EXAMPLE_DRUG_006>", "自费", "自费", "<EXAMPLE_DEPT_INTERNAL>", nil},
	{"<EXAMPLE_DRUG_012>", "自费", "自费", "<EXAMPLE_DEPT_ONCO>", []string{"<EXAMPLE_INDICATION_008>"}},
	{"<EXAMPLE_DRUG_017>", "自费", "自费", "<EXAMPLE_DEPT_SURG>", nil},
	// antibiotic-only (still 乙类 / 自费 depending on level)
	{"<EXAMPLE_DRUG_019>", "乙类", "乙类", "<EXAMPLE_DEPT_INFECT>", nil},
	{"<EXAMPLE_DRUG_021>", "乙类", "乙类", "<EXAMPLE_DEPT_INFECT>", []string{"<EXAMPLE_INDICATION_014>"}},
	{"<EXAMPLE_DRUG_023>", "甲类", "甲类", "<EXAMPLE_DEPT_INTERNAL>", nil},
	// deliberately cross-source conflict (national vs provincial indication mismatch)
	{"<EXAMPLE_DRUG_004>", "甲类", "冲突_待人工", "<EXAMPLE_DEPT_SURG>", nil},
	{"<EXAMPLE_DRUG_011>", "乙类", "冲突_待人工", "<EXAMPLE_DEPT_ONCO>", []string{"<EXAMPLE_INDICATION_007>"}},
	// one row designed to trip missing-source scenario C (no rule at all anywhere)
	{"<EXAMPLE_DRUG_999>", "未知", "冲突_待人工", "<EXAMPLE_DEPT_INTERNAL>", nil},
}

func main() {
	out := flag.String("out", "samples/dispenses_large.csv", "output CSV path")
	n := flag.Int("n", 1000, "row count")
	seed := flag.Int64("seed", 20260101, "deterministic seed")
	flag.Parse()

	rng := rand.New(rand.NewSource(*seed))
	f, err := os.Create(*out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "create:", err)
		os.Exit(2)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if err := w.Write(strings.Split(header, ",")); err != nil {
		fmt.Fprintln(os.Stderr, "write header:", err)
		os.Exit(2)
	}
	// Synthesize N rows.  Bias toward 甲类/乙类 (most common in real HIS)
	// with a tail of 自费 and 冲突_待人工.  Bias is per-row, not per-drug.
	weights := []int{25, 50, 15, 10}
	pathIdx := weightedPicker(rng, weights)
	now := time.Date(2024, 6, 1, 8, 0, 0, 0, time.UTC)
	for i := 0; i < *n; i++ {
		// Pick a drug whose Path matches the biased path (if possible).
		var d drugCatalog
		pickPath := pathIdx()
		for tries := 0; tries < 5; tries++ {
			cand := catalog[rng.Intn(len(catalog))]
			if cand.Path == pickPath {
				d = cand
				break
			}
			if tries == 4 {
				d = cand // accept any
			}
		}
		// Build record
		rec := make([]string, 8)
		rec[0] = fmt.Sprintf("<EXAMPLE_R_%05d>", i+1)
		rec[1] = fmt.Sprintf("<EXAMPLE_P_%05d>", rng.Intn(2000)+1)
		rec[2] = d.Code
		rec[3] = fmt.Sprintf("%d", rng.Intn(5)+1)
		rec[4] = d.Spc
		// dispensed_at: spread across 30 working days, 08:00–18:00
		at := now.Add(time.Duration(i)*15*time.Minute + time.Duration(rng.Intn(45))*time.Minute)
		rec[5] = at.Format(time.RFC3339)
		// patient_level weighted toward 三级 (most realistic in this synthetic set)
		switch rng.Intn(10) {
		case 0, 1, 2:
			rec[6] = "一级"
		case 3, 4, 5:
			rec[6] = "二级"
		default:
			rec[6] = "三级"
		}
		if len(d.Indics) > 0 {
			// 70% include indication, 30% include a non-matching one to trigger 红标
			if rng.Intn(10) < 7 {
				rec[7] = strings.Join(d.Indics, ";")
			} else {
				rec[7] = "<EXAMPLE_INDICATION_UNMATCHED>"
			}
		} else {
			rec[7] = ""
		}
		if err := w.Write(rec); err != nil {
			fmt.Fprintln(os.Stderr, "write row:", err)
			os.Exit(2)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		fmt.Fprintln(os.Stderr, "flush:", err)
		os.Exit(2)
	}
	fmt.Printf("[gen] wrote %d rows to %s\n", *n, *out)
}

func weightedPicker(rng *rand.Rand, weights []int) func() string {
	paths := []string{"甲类", "乙类", "自费", "冲突_待人工"}
	total := 0
	for _, w := range weights {
		total += w
	}
	return func() string {
		pick := rng.Intn(total)
		acc := 0
		for i, w := range weights {
			acc += w
			if pick < acc {
				return paths[i]
			}
		}
		return paths[len(paths)-1]
	}
}