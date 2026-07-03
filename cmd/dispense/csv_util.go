// Package main — csv_util.go：M7 CLI 共享 CSV 解析工具。
//
// DispenseRecord CSV 的列约定（与 spec.md §M2 字段一致；反拟真纪律：
// record_id / patient_id / drug_code 等都使用 <EXAMPLE_*> 占位）：
//
//	record_id     必填，唯一标识一行
//	patient_id    必填（脱敏占位）
//	drug_code     必填
//	qty           必填，整数
//	ordering_dept 选填，临床科室（用于限专科判定）
//	dispensed_at  选填，RFC3339；缺省 = 零值（trace 链路仍可写入）
//	patient_level 选填，三级/二级/一级；缺省 = 二级
//	indication    选填，分号分隔多值（"高血压病;糖尿病"）；空 = 无诊断约束
//
// 解析失败：单行错误不阻塞整批；写入 logger.Warn 即可，调用方在
// evaluate.go 末尾统计 skipped_rows。
package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"multi-source-dispenser-explain/internal/model"
)

// expectedDispenseHeader 是 CSV 必须包含的列；解析时按这个顺序读取。
// 允许出现额外的列（如 custom 字段），被忽略。
var expectedDispenseHeader = []string{
	"record_id", "patient_id", "drug_code", "qty", "ordering_dept",
	"dispensed_at", "patient_level", "indication",
}

// ParseDispenseFile 解析一个 CSV 文件到 DispenseRecord 切片。
// errs 中返回逐行可恢复错误（不影响其他行），ok 表示完全无错。
// 文件不存在或表头缺失时返回 error（hard 错）。
func ParseDispenseFile(path string) (records []model.DispenseRecord, errs []string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("open dispenses csv %s: %w", path, err)
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.TrimLeadingSpace = true
	header, err := r.Read()
	if err != nil {
		return nil, nil, fmt.Errorf("read header: %w", err)
	}
	colIdx := map[string]int{}
	for i, h := range header {
		colIdx[strings.TrimSpace(h)] = i
	}
	for _, want := range expectedDispenseHeader {
		if _, ok := colIdx[want]; !ok {
			return nil, nil, fmt.Errorf("missing required column %q in header %v", want, header)
		}
	}
	lineNo := 1 // 头行已读
	for {
		lineNo++
		row, rerr := r.Read()
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			errs = append(errs, fmt.Sprintf("line %d: %v", lineNo, rerr))
			continue
		}
		rec, perr := parseRow(row, colIdx, lineNo)
		if perr != nil {
			errs = append(errs, perr.Error())
			continue
		}
		records = append(records, rec)
	}
	return records, errs, nil
}

// parseRow 把单行 CSV 切片转 DispenseRecord。lineNo 仅用于错误信息。
func parseRow(row []string, colIdx map[string]int, lineNo int) (model.DispenseRecord, error) {
	get := func(name string) string {
		i, ok := colIdx[name]
		if !ok || i >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[i])
	}
	rec := model.DispenseRecord{
		RecordID:     get("record_id"),
		PatientID:    get("patient_id"),
		DrugCode:     model.DrugCode(get("drug_code")),
		OrderingDept: get("ordering_dept"),
	}
	if rec.RecordID == "" {
		return rec, fmt.Errorf("line %d: record_id 必填", lineNo)
	}
	if rec.DrugCode == "" {
		return rec, fmt.Errorf("line %d: drug_code 必填", lineNo)
	}
	qtyStr := get("qty")
	if qtyStr != "" {
		q, qerr := strconv.Atoi(qtyStr)
		if qerr != nil {
			return rec, fmt.Errorf("line %d: qty 解析失败 %q: %v", lineNo, qtyStr, qerr)
		}
		rec.Quantity = q
	}
	dispStr := get("dispensed_at")
	if dispStr != "" {
		t, terr := time.Parse(time.RFC3339, dispStr)
		if terr != nil {
			// 退化：尝试 2006-01-02 形式
			if t2, terr2 := time.Parse("2006-01-02", dispStr); terr2 == nil {
				t = t2
			} else {
				return rec, fmt.Errorf("line %d: dispensed_at 解析失败 %q: %v", lineNo, dispStr, terr)
			}
		}
		rec.DispensedAt = t
	}
	pl := get("patient_level")
	if pl != "" {
		rec.Context.PatientLevel = model.PatientLevel(pl)
	}
	ind := get("indication")
	if ind != "" {
		parts := strings.Split(ind, ";")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			out = append(out, p)
		}
		rec.Context.Indication = out
	}
	rec.Context.Dept = rec.OrderingDept
	return rec, nil
}
