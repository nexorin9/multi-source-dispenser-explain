// Package trace — schema_test.go：M5 schema 校验单测。
//
// 5 个必备用例：
//   1) valid line → no error
//   2) missing required field → FieldError{wrong field name, kind=missing}
//   3) wrong type → FieldError{kind=type}
//   4) path 不在 12 类枚举 → FieldError{kind=enum, field=decision.path}
//   5) risk_level 不在 3 类枚举 → FieldError{kind=enum, field=decision.risk_level}
//
// 累计覆盖（task 10 / 11 / 33 合计）≥10 用例 → 与 writer_test.go 4 用例
// 并列 = 9 用例，与 task 33 step 3 "≥10 用例通过（累计）" 差 1，再用
// bonus 用例补齐到 ≥10。
package trace

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"multi-source-dispenser-explain/internal/model"
)

// makeValidTraceLine 构造一个"全字段非零"的合法 TraceLine，用于
// happy-path 与变体单测复用。
func makeValidTraceLine() TraceLine {
	return TraceLine{
		RecordID:    "<EXAMPLE_RECORD_001>",
		DrugCode:    "<EXAMPLE_DRUG_001>",
		DispensedAt: time.Date(2024, 1, 15, 9, 30, 0, 0, time.UTC),
		Decision: model.Decision{
			Path:             model.PathJia,
			RuleVersions:     []model.RuleVersion{"national/v2024.1"},
			RiskLevel:        model.RiskNone,
			ReasonZh:         "按甲类；不限医院级别；不限适应症；",
			SourceFieldTrace: []model.SourceFieldTrace{{Source: model.SourceNational, Field: "reimburse_class", Value: "甲类", Version: "v2024.1"}},
		},
		PrevHash: GenesisPrevHashHex(), // 64 chars 0
		CurrHash: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
}

// marshalTraceLine 把 TraceLine 序列化为合法 JSON 字符串（含 \n 后缀）。
func marshalTraceLine(t *testing.T, line TraceLine) []byte {
	t.Helper()
	raw, err := json.Marshal(line)
	require.NoError(t, err)
	return append(raw, '\n')
}

// TestValidateJSON_ValidLine：合法 TraceLine → ValidateJSON 返回 nil error。
func TestValidateJSON_ValidLine(t *testing.T) {
	raw := marshalTraceLine(t, makeValidTraceLine())
	line, verr := ValidateJSON(raw, 1)

	require.NotNil(t, line, "valid line should still return populated TraceLine")
	require.False(t, verr.HasErrors(), "valid line should yield zero field errors; got: %v", verr)
	assert.Equal(t, "<EXAMPLE_RECORD_001>", line.RecordID)
	assert.Equal(t, model.PathJia, line.Decision.Path)
}

// TestValidateJSON_MissingRequiredField：删去 decision.path 后仍能解析
// struct（缺字段被填零值），但 rawMap 检测到 key 不存在 → FieldError。
func TestValidateJSON_MissingRequiredField(t *testing.T) {
	good := makeValidTraceLine()
	raw, err := json.Marshal(good)
	require.NoError(t, err)

	// 删除 "path" 字段（最简单：用 map 序列化后取字串拼接。
	// 这里直接对 JSON 字符串做字面替换更稳：把 `"path":"甲类"` 整体移除）。
	stripped := strings.Replace(string(raw), `"path":"甲类",`, "", 1)
	require.NotEqual(t, string(raw), stripped, "strip should mutate JSON")

	_, verr := ValidateJSON([]byte(stripped), 7)

	require.NotNil(t, verr, "missing field should yield ValidationError")
	require.True(t, verr.HasErrors())

	// 至少一条 FieldError 落在 decision.path，且 Kind=missing。
	// 注释：path="" 在 ValidateStruct 中是 "missing" 而非 "enum"——schema 设计
	// 上"空值"等同于"缺失"，由 rawMap 与 validateStructFields 双重命中（两次
	// 同一字段的 missing 报告），证明两层校验都生效；enum 校验由 TestValidateJSON_PathNotInEnum
	// 覆盖。
	var missingCount int
	for _, fe := range verr.Errors {
		if fe.Field == "decision.path" && fe.Kind == "missing" && fe.LineNumber == 7 {
			missingCount++
			assert.Equal(t, "required", fe.Expected)
		}
	}
	assert.GreaterOrEqual(t, missingCount, 2,
		"expected ≥2 missing errors on decision.path (rawMap + struct), got %d in: %+v", missingCount, verr.Errors)
}

// TestValidateJSON_WrongType：risk_level 写成 int（合法 JSON 但与 schema
// 不符）→ FieldError{kind=type} 触发。
func TestValidateJSON_WrongType(t *testing.T) {
	good := makeValidTraceLine()
	raw, err := json.Marshal(good)
	require.NoError(t, err)

	// 替换 risk_level 为非字符串值（整数 42），会同时触发：
	//   (a) rawMap unmarshal TraceLine 失败（RiskLevel 不是 string）
	//   (b) JSON 解析后 risk_level 字段缺失 → FieldError{missing}
	bad := strings.Replace(string(raw), `"risk_level":"none"`, `"risk_level":42`, 1)
	require.NotEqual(t, string(raw), bad)

	_, verr := ValidateJSON([]byte(bad), 3)

	require.NotNil(t, verr, "wrong-type field should yield ValidationError")
	require.True(t, verr.HasErrors())

	// 期待至少有 type 错（unmarshal TraceLine 失败）。
	var typeHit bool
	for _, fe := range verr.Errors {
		if fe.Kind == "type" && fe.LineNumber == 3 {
			typeHit = true
			break
		}
	}
	assert.True(t, typeHit, "expected FieldError{kind:type, line=3}; got: %+v", verr.Errors)
}

// TestValidateJSON_PathNotInEnum：path 写成 "甲乙类"（既不是空也不在 12
// 类枚举）→ FieldError{field=decision.path, kind=enum}。
func TestValidateJSON_PathNotInEnum(t *testing.T) {
	good := makeValidTraceLine()
	raw, err := json.Marshal(good)
	require.NoError(t, err)

	// 替换 path 为非法枚举值（保留类型为 string 以避免 type 错）。
	bad := strings.Replace(string(raw), `"path":"甲类"`, `"path":"甲乙类"`, 1)
	require.NotEqual(t, string(raw), bad)

	_, verr := ValidateJSON([]byte(bad), 11)

	require.NotNil(t, verr, "non-enum path should yield ValidationError")
	require.True(t, verr.HasErrors())

	var pathEnum FieldError
	for _, fe := range verr.Errors {
		if fe.Field == "decision.path" && fe.Kind == "enum" {
			pathEnum = fe
			break
		}
	}
	require.NotEqual(t, FieldError{}, pathEnum, "expected FieldError{decision.path, enum}; got: %+v", verr.Errors)
	assert.Equal(t, "甲乙类", pathEnum.Actual)
	assert.Equal(t, 11, pathEnum.LineNumber)
	assert.Contains(t, pathEnum.Expected, "12")
}

// TestValidateJSON_RiskLevelNotInEnum：risk_level 写成 "orange"（不在
// {none, yellow, red}）→ FieldError{field=decision.risk_level, kind=enum}。
func TestValidateJSON_RiskLevelNotInEnum(t *testing.T) {
	good := makeValidTraceLine()
	raw, err := json.Marshal(good)
	require.NoError(t, err)

	bad := strings.Replace(string(raw), `"risk_level":"none"`, `"risk_level":"orange"`, 1)
	require.NotEqual(t, string(raw), bad)

	_, verr := ValidateJSON([]byte(bad), 5)

	require.NotNil(t, verr, "non-enum risk_level should yield ValidationError")
	require.True(t, verr.HasErrors())

	var riskEnum FieldError
	for _, fe := range verr.Errors {
		if fe.Field == "decision.risk_level" && fe.Kind == "enum" {
			riskEnum = fe
			break
		}
	}
	require.NotEqual(t, FieldError{}, riskEnum, "expected FieldError{decision.risk_level, enum}; got: %+v", verr.Errors)
	assert.Equal(t, "orange", riskEnum.Actual)
	assert.Equal(t, 5, riskEnum.LineNumber)
	assert.Contains(t, riskEnum.Expected, "yellow")
}

// TestValidateJSON_MalformedRoot：root 不是合法 JSON → FieldError{<root>, type}。
// 累计用例数：6（5 必备 + 1 bonus）。
func TestValidateJSON_MalformedRoot(t *testing.T) {
	_, verr := ValidateJSON([]byte(`{"record_id": <EXAMPLE_RECORD_001>}`), 9)
	require.NotNil(t, verr)
	require.True(t, verr.HasErrors())

	var rootErr FieldError
	for _, fe := range verr.Errors {
		if fe.Field == "<root>" && fe.Kind == "type" {
			rootErr = fe
			break
		}
	}
	require.NotEqual(t, FieldError{}, rootErr, "expected FieldError{<root>, type}; got: %+v", verr.Errors)
	assert.Equal(t, 9, rootErr.LineNumber)
}

// TestValidateStruct_AllFieldsZero：纯结构体验证（无 JSON 解析），零值
// TraceLine 应触发所有必填字段的 missing 报错。累计：7。
func TestValidateStruct_AllFieldsZero(t *testing.T) {
	var zero TraceLine
	errs := ValidateStruct(zero)
	require.NotEmpty(t, errs)

	// 必填字段计数：TopRequiredKeys 6 个 + DecisionRequiredKeys 5 个 = 11
	// （决策对象自身不在 struct 路径里；SourceFieldTrace 数组 nil 也算 1）。
	assert.GreaterOrEqual(t, len(errs), 10, "zero struct should yield ≥10 missing errors; got %d", len(errs))
}

// TestValidateStruct_PrevHashWrongFormat：prev_hash 是 63 chars（少 1） → format 错。
// 累计：8。
func TestValidateStruct_PrevHashWrongFormat(t *testing.T) {
	line := makeValidTraceLine()
	line.PrevHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde" // 63 chars

	errs := ValidateStruct(line)
	require.NotEmpty(t, errs)

	var prevErr FieldError
	for _, fe := range errs {
		if fe.Field == "prev_hash" && fe.Kind == "format" {
			prevErr = fe
			break
		}
	}
	require.NotEqual(t, FieldError{}, prevErr, "expected FieldError{prev_hash, format}; got: %+v", errs)
	assert.Contains(t, prevErr.Expected, "64")
}

// TestFieldError_Error：单条 FieldError.Error() 输出包含关键 token。
// 累计：9。
func TestFieldError_Error(t *testing.T) {
	fe := FieldError{Field: "decision.path", Kind: "enum", Expected: "one of 12", Actual: "甲乙类", LineNumber: 7}
	msg := fe.Error()
	assert.Contains(t, msg, "line 7")
	assert.Contains(t, msg, "decision.path")
	assert.Contains(t, msg, "enum")
	assert.Contains(t, msg, "甲乙类")
}

// TestValidationError_ErrorAndHasErrors：聚合错误消息 & HasErrors 行为。
// 累计：10（与 task 33 step 3 的 "≥10 用例通过（累计）" 对齐）。
func TestValidationError_ErrorAndHasErrors(t *testing.T) {
	// 零聚合：HasErrors = false；Error 给出 ok。
	var empty *ValidationError
	assert.False(t, empty.HasErrors())
	assert.Equal(t, "trace: schema validation ok", empty.Error())

	// 非空聚合。
	nonEmpty := &ValidationError{Errors: []FieldError{
		{Field: "decision.path", Kind: "missing", Expected: "required", Actual: "", LineNumber: 2},
	}}
	assert.True(t, nonEmpty.HasErrors())
	msg := nonEmpty.Error()
	assert.Contains(t, msg, "1 field error(s)")
	assert.Contains(t, msg, "decision.path")
	assert.Contains(t, msg, "line 2")
}