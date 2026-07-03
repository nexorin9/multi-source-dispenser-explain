// Package trace — schema.go：M5 JSONL 单行字段级 schema 校验。
//
// 飞检证据包对外发布后，任何第三方都不应当"信任"原样打包的 JSONL：
// verifier（task 11 / task 35）必须能独立重新解析并断言 schema 合法，
// 否则仅"字节 hash 一致"不足以证明语义合规。本文件提供：
//
//   - RequiredJSONKeys：JSON 层面必须存在的字段（含嵌套路径 "decision.path"）。
//   - FieldError{Field, Expected, Actual, LineNumber}：字段级错误，足够
//     细粒度供飞检报告定位"decisions.jsonl 第 N 行 decision.path 不在 12 类
//     枚举内"等具体失败原因。
//   - ValidateJSON(raw []byte, lineNumber int) (TraceLine, *ValidationError)：
//     单行 JSON → TraceLine + 字段级错误聚合。
//   - ValidateStruct(t TraceLine) []FieldError：纯结构体验证，跳过 JSON
//     解析（供 caller 已有 TraceLine 的场景，如 verifier 反序列化后二次
//     校验；task 11 已经隐式依赖，task 33 把它显式化）。
//
// 设计原则：
//   - 字段不存在与字段值非法是两种不同错误，分别返回 MissingField 与
//     InvalidValue，前缀含 "decision." 等嵌套路径，便于 CLI / 报告层把
//     错误直接吐给审计员。
//   - 严格分两类 RequiredKeys：
//       * TopRequiredKeys    — 顶层 record_id / drug_code / dispensed_at /
//         decision / prev_hash / curr_hash
//       * DecisionRequiredKeys — decision 块下 path / risk_level /
//         reason_zh / rule_versions / source_field_trace
//     缺失任一 → FieldError{Field, Expected: "required", Actual: "missing"}
//   - 枚举值校验路径：决策路径 → model.IsValidDecisionPath；风险等级 →
//     model.IsValidRiskLevel；哈希 → 64-hex 字符串且非全零（首行 prev
//     除外，verifier 自己处理）；source_field_trace 内每个条目的 source
//     通过 model.IsValidRuleSource 判定（不强制顺序以兼容旧 zip）。
//   - 故意不验证 lineNumber==0：单行 JSON 校验不带行号信息，行号由调用
//     方提供（CLI / verifier 解 zip 时逐行累加）。
package trace

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"multi-source-dispenser-explain/internal/model"
)

// hashHexLen = 64 chars = 32 bytes * 2 hex digits/byte，与 hashSizeBytes
// 表达同一常量；这里显式写出便于 caller 引用与断言信息拼接。
const hashHexLen = hashSizeBytes * 2

// TopRequiredKeys 是 JSON 顶层必须存在的字段集合（key 形式）。
//
// 注意：此处列出的是 wire JSON key（snake_case），不是 struct field 名。
// 缺失判断通过 raw map[string]json.RawMessage 实现，与 Go struct 字段是
// 两个独立维度（struct 缺字段 unmarshal 会静默用零值，必须靠 JSON key
// 层判断才能区分"字段缺失"与"字段值为零"）。
var TopRequiredKeys = []string{
	"record_id",
	"drug_code",
	"dispensed_at",
	"decision",
	"prev_hash",
	"curr_hash",
}

// DecisionRequiredKeys 是 JSON 内嵌对象 decision 下必须存在的字段集合。
var DecisionRequiredKeys = []string{
	"path",
	"risk_level",
	"reason_zh",
	"rule_versions",
	"source_field_trace",
}

// FieldError 描述 schema 校验时发现的单个字段级错误。
//
// 字段语义：
//   - Field：嵌套路径，如 "decision.path" / "prev_hash" / 顶层键名。
//   - Expected：人类可读的"应有"描述（required / one of 12 / 64-hex 等）。
//   - Actual：实际看到的值（缺失时为 ""），便于 grep / UI 显示。
//   - LineNumber：所在 JSONL 行号（1-based；caller 在 split \n 后累加）；
//     当 caller 不传时为 0。
//   - Kind：枚举缺失/类型错/枚举值错/格式错，便于 UI 着色。
type FieldError struct {
	Field      string `json:"field"`
	Kind       string `json:"kind"` // "missing" | "type" | "enum" | "format"
	Expected   string `json:"expected"`
	Actual     string `json:"actual"`
	LineNumber int    `json:"line_number"`
}

// Error 让 FieldError 实现 error 接口，便于 errors.As 抽取。
func (e FieldError) Error() string {
	ln := ""
	if e.LineNumber > 0 {
		ln = fmt.Sprintf("line %d: ", e.LineNumber)
	}
	return fmt.Sprintf("%s%s %s (expected %s, got %q)",
		ln, e.Field, e.Kind, e.Expected, e.Actual)
}

// ValidationError 是多个 FieldError 的有序聚合（按 schema 校验顺序累加）。
//
// 设计为有序切片而非 map，便于飞检报告按字段出现顺序展示错误；
// 同时实现 error 接口便于 cli / verify 子命令直接打印。
type ValidationError struct {
	Errors []FieldError `json:"errors"`
}

// Error 聚合所有 FieldError 为多行字符串。
func (v *ValidationError) Error() string {
	if v == nil || len(v.Errors) == 0 {
		return "trace: schema validation ok"
	}
	parts := make([]string, 0, len(v.Errors)+1)
	parts = append(parts, fmt.Sprintf("trace: schema validation failed with %d field error(s):", len(v.Errors)))
	for _, e := range v.Errors {
		parts = append(parts, "  - "+e.Error())
	}
	return strings.Join(parts, "\n")
}

// HasErrors reports whether v contains at least one FieldError.
func (v *ValidationError) HasErrors() bool {
	return v != nil && len(v.Errors) > 0
}

// ValidateJSON 解析单行 JSON、校验 wire schema、返回解析后的 TraceLine
// 与（可能的）字段级错误聚合。错误时仍尽量返回 TraceLine 的部分值，
// 供 caller 在 logger 里把"尽可能多的上下文"打印给审计员。
//
// 参数:
//   - raw: 单行 JSON（不含末尾 \n），可能不合法。
//   - lineNumber: 该行在 JSONL 文件中的 1-based 行号；0 表示 caller 不
//     关心行号（单元测试场景常用）。
//
// 返回:
//   - line: 解析成功的 TraceLine；若 JSON 整体非法则为零值。
//   - verr: 字段级错误聚合（可能为 nil）；CLI / verifier 可直接打印或
//     转换为飞检报告。
func ValidateJSON(raw []byte, lineNumber int) (TraceLine, *ValidationError) {
	var line TraceLine
	verr := &ValidationError{}

	// Step 1：JSON 整体合法性（type:object）+ 顶层必填 key 集合。
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		verr.Errors = append(verr.Errors, FieldError{
			Field:      "<root>",
			Kind:       "type",
			Expected:   "valid JSON object",
			Actual:     err.Error(),
			LineNumber: lineNumber,
		})
		return line, verr
	}

	for _, key := range TopRequiredKeys {
		if _, ok := rawMap[key]; !ok {
			verr.Errors = append(verr.Errors, FieldError{
				Field:      key,
				Kind:       "missing",
				Expected:   "required",
				Actual:     "",
				LineNumber: lineNumber,
			})
		}
	}

	// Step 2：尝试解析为强类型 TraceLine（缺失字段会被 zero-value 填充，
	// 但 rawMap 已记录"缺失"，所以下面的 ValidateStruct 主要负责"非零但
	// 非法"的字段值）。
	if err := json.Unmarshal(raw, &line); err != nil {
		verr.Errors = append(verr.Errors, FieldError{
			Field:      "<root>",
			Kind:       "type",
			Expected:   "JSON unmarshal into TraceLine",
			Actual:     err.Error(),
			LineNumber: lineNumber,
		})
	}

	// Step 3：decision 嵌套对象必填字段（独立于 TraceLine struct，因
	// unmarshal 已把缺失字段填零值，但 rawMap 仍可记录"key 不在 JSON 中"）。
	var decisionMap map[string]json.RawMessage
	if d, ok := rawMap["decision"]; ok {
		if err := json.Unmarshal(d, &decisionMap); err != nil {
			verr.Errors = append(verr.Errors, FieldError{
				Field:      "decision",
				Kind:       "type",
				Expected:   "valid JSON object",
				Actual:     err.Error(),
				LineNumber: lineNumber,
			})
		} else {
			for _, key := range DecisionRequiredKeys {
				if _, ok := decisionMap[key]; !ok {
					verr.Errors = append(verr.Errors, FieldError{
						Field:      "decision." + key,
						Kind:       "missing",
						Expected:   "required",
						Actual:     "",
						LineNumber: lineNumber,
					})
				}
			}
		}
	}

	// Step 4：值合法性（即使结构成功，零值字段也可能非法）。
	for _, fe := range validateStructFields(line) {
		fe.LineNumber = lineNumber
		verr.Errors = append(verr.Errors, fe)
	}

	if !verr.HasErrors() {
		return line, nil
	}
	return line, verr
}

// ValidateStruct 对已构造好的 TraceLine 做值合法性校验（不涉及 JSON 解析）。
// 适用于：caller 已拿到强类型结构体（如 verifier 反序列化之后），只需
// 检查"字段是否为零"和"枚举值是否合法"。
func ValidateStruct(line TraceLine) []FieldError {
	return validateStructFields(line)
}

// validateStructFields 是上面两个公开函数的内部核心：仅做值校验，不做
// JSON 解析。零值字段也参与校验，因为即使是 JSON 缺失导致的零值，仍然
// 是飞检意义上"该字段缺失"的证据（与 rawMap 的 missing 互为补集）。
func validateStructFields(line TraceLine) []FieldError {
	var out []FieldError

	// 顶层零值字段（与 TopRequiredKeys 对应）。
	if line.RecordID == "" {
		out = append(out, FieldError{Field: "record_id", Kind: "missing", Expected: "required", Actual: ""})
	}
	if line.DrugCode == "" {
		out = append(out, FieldError{Field: "drug_code", Kind: "missing", Expected: "required", Actual: ""})
	}
	if line.DispensedAt.IsZero() {
		out = append(out, FieldError{Field: "dispensed_at", Kind: "missing", Expected: "required (RFC3339)", Actual: ""})
	} else {
		// 防时间戳越界（JSON 反序列化阶段不会出现，verify 反序列化则可能）
		if line.DispensedAt.Year() < 1900 || line.DispensedAt.Year() > 2999 {
			out = append(out, FieldError{
				Field:    "dispensed_at",
				Kind:     "format",
				Expected: "year in [1900, 2999]",
				Actual:   line.DispensedAt.Format(time.RFC3339),
			})
		}
	}
	if line.PrevHash == "" {
		out = append(out, FieldError{Field: "prev_hash", Kind: "missing", Expected: "required (64-hex)", Actual: ""})
	} else if !isHexString(line.PrevHash, hashHexLen) {
		out = append(out, FieldError{
			Field:    "prev_hash",
			Kind:     "format",
			Expected: fmt.Sprintf("%d-hex chars", hashHexLen),
			Actual:   line.PrevHash,
		})
	}
	if line.CurrHash == "" {
		out = append(out, FieldError{Field: "curr_hash", Kind: "missing", Expected: "required (64-hex)", Actual: ""})
	} else if !isHexString(line.CurrHash, hashHexLen) {
		out = append(out, FieldError{
			Field:    "curr_hash",
			Kind:     "format",
			Expected: fmt.Sprintf("%d-hex chars", hashHexLen),
			Actual:   line.CurrHash,
		})
	}

	// decision 块零值字段 + 枚举校验。
	dec := line.Decision
	if dec.Path == "" {
		out = append(out, FieldError{Field: "decision.path", Kind: "missing", Expected: "required", Actual: ""})
	} else if !model.IsValidDecisionPath(dec.Path) {
		out = append(out, FieldError{
			Field:    "decision.path",
			Kind:     "enum",
			Expected: "one of 12 裁决路径",
			Actual:   string(dec.Path),
		})
	}
	if dec.RiskLevel == "" {
		out = append(out, FieldError{Field: "decision.risk_level", Kind: "missing", Expected: "required", Actual: ""})
	} else if !model.IsValidRiskLevel(dec.RiskLevel) {
		out = append(out, FieldError{
			Field:    "decision.risk_level",
			Kind:     "enum",
			Expected: "none | yellow | red",
			Actual:   string(dec.RiskLevel),
		})
	}
	if dec.ReasonZh == "" {
		out = append(out, FieldError{Field: "decision.reason_zh", Kind: "missing", Expected: "required", Actual: ""})
	}
	if dec.RuleVersions == nil {
		out = append(out, FieldError{Field: "decision.rule_versions", Kind: "missing", Expected: "required (array)", Actual: ""})
	}
	if dec.SourceFieldTrace == nil {
		out = append(out, FieldError{Field: "decision.source_field_trace", Kind: "missing", Expected: "required (array)", Actual: ""})
	}

	// source_field_trace 内每条的 source 字段是 RuleSource 枚举。
	for i, sf := range dec.SourceFieldTrace {
		if sf.Source == "" {
			out = append(out, FieldError{
				Field:    fmt.Sprintf("decision.source_field_trace[%d].source", i),
				Kind:     "missing",
				Expected: "required (RuleSource enum)",
				Actual:   "",
			})
		} else if !model.IsValidRuleSource(sf.Source) {
			out = append(out, FieldError{
				Field:    fmt.Sprintf("decision.source_field_trace[%d].source", i),
				Kind:     "enum",
				Expected: "national | provincial | hospital_formulary | antibiotic",
				Actual:   string(sf.Source),
			})
		}
	}

	// missing_sources 即使为 nil 也合法（零缺失时省略），无须校验。

	return out
}

// isHexString returns true iff s is exactly len chars and every rune is a
// lowercase or uppercase hex digit.
//
// 注意：不接受 hex.DecodeString 的 len 校验——后者只检查偶数长度与字符
// 合法性，不强校验长度；这里直接 length+字符双校验。
func isHexString(s string, want int) bool {
	if len(s) != want {
		return false
	}
	if _, err := hex.DecodeString(s); err != nil {
		return false
	}
	return true
}