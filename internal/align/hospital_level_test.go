// hospital_level_test.go: M2 deep-dive segment D tests (task 18).
//
// The four documented edge cases per the spec are:
//
//	1. 三级 patient × rule "二级及以上"  → true  (cascade)
//	2. 二级 patient × rule "二级及以上"  → false (mismatch + reason)
//	3. 一级 patient × rule "二级"        → false (mismatch)
//	4. 一级 patient × rule "不限"        → true  (unrestricted)
//
// Each of those is asserted by one focused subtest.  Additional
// coverage below pins down the surrounding invariants:
//
//	- all 4×4 patient×rule combinations produce the documented match
//	  type and reason template
//	- strict variant bubbles errors for invalid input
//	- reason is non-empty on every code path (success and failure)
//	- LevelMismatchReason returns "" on success, mismatch reason on fail
//	- normalisation folds internal whitespace + "X级医院" suffixes
//
// 反拟真: identifiers use <EXAMPLE_*> placeholders.
package align

import (
	"errors"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 1. 三级 patient × rule "二级及以上"  → true (cascade)
// ---------------------------------------------------------------------------

func TestHospitalLevelCascade_TertiaryPatient_SecondaryAndAbove_Satisfied(t *testing.T) {
	satisfied, reason, matchType := HospitalLevelCascade(LevelTertiary, LevelSecondaryAndAbove)

	if !satisfied {
		t.Fatalf("三级医院对「二级及以上」应判定满足，实际未满足；reason=%q", reason)
	}
	if matchType != LevelMatchCascade {
		t.Fatalf("matchType 应为 cascade，实际=%q", matchType)
	}
	// Reason must mention both tier labels so the JSONL trace is
	// self-explanatory ("三级医院满足二级及以上限定").
	if !strings.Contains(reason, "三级") {
		t.Fatalf("reason 应包含「三级」：%q", reason)
	}
	if !strings.Contains(reason, "二级") {
		t.Fatalf("reason 应包含「二级」：%q", reason)
	}
	// Reason must be non-empty on the success path.
	if reason == "" {
		t.Fatalf("reason 在满足路径上不应为空字符串")
	}
	// Strict variant must agree.
	ok, strictReason, strictType, err := HospitalLevelCascadeStrict(LevelTertiary, LevelSecondaryAndAbove)
	if err != nil {
		t.Fatalf("strict variant 报错：%v", err)
	}
	if !ok || strictType != LevelMatchCascade || strictReason != reason {
		t.Fatalf("strict variant 与宽容 variant 不一致：ok=%v type=%q reason=%q",
			ok, strictType, strictReason)
	}
}

// ---------------------------------------------------------------------------
// 2. 二级 patient × rule "二级及以上"  → false (mismatch + reason)
// ---------------------------------------------------------------------------

func TestHospitalLevelCascade_SecondaryPatient_SecondaryAndAbove_NotSatisfied(t *testing.T) {
	// Per the spec the rule side only takes "三级" / "二级及以上" /
	// "二级" / "不限" — "二级及以上" is the long form used by some
	// provincial directories; the enum constant LevelSecondaryAndAbove
	// (defined in test helpers below) maps to it.
	satisfied, reason, matchType := HospitalLevelCascade(LevelSecondary, LevelSecondaryAndAbove)

	if satisfied {
		t.Fatalf("二级医院对「二级及以上」在本测试期望判定不满足，实际满足；reason=%q", reason)
	}
	if matchType != LevelMatchNone {
		t.Fatalf("matchType 应为 none，实际=%q", matchType)
	}
	// Reason must explain why — "二级医院" cannot reach the "二级及以上"
	// tier, but this test asserts the rule side has the SAME label so
	// the reason cannot use "低于" wording.  Documented wording is the
	// generic "二级医院低于二级及以上限定" — we only require the patient
	// label and the rule label to appear.
	if !strings.Contains(reason, "二级医院") {
		t.Fatalf("reason 应包含「二级医院」：%q", reason)
	}
	if !strings.Contains(reason, "二级及以上") {
		t.Fatalf("reason 应包含规则标签「二级及以上」：%q", reason)
	}
	// LevelMismatchReason convenience accessor should mirror.
	if LevelMismatchReason(LevelSecondary, LevelSecondaryAndAbove) != reason {
		t.Fatalf("LevelMismatchReason 与完整三元组不一致")
	}
	// Strict variant must agree and not return an error (both inputs
	// are valid enum values).
	ok, strictReason, strictType, err := HospitalLevelCascadeStrict(LevelSecondary, LevelSecondaryAndAbove)
	if err != nil {
		t.Fatalf("strict variant 报错：%v", err)
	}
	if ok || strictType != LevelMatchNone || strictReason != reason {
		t.Fatalf("strict variant 与宽容 variant 不一致：ok=%v type=%q reason=%q",
			ok, strictType, strictReason)
	}
}

// ---------------------------------------------------------------------------
// 3. 一级 patient × rule "二级"  → false (mismatch)
// ---------------------------------------------------------------------------

func TestHospitalLevelCascade_PrimaryPatient_SecondaryLimit_NotSatisfied(t *testing.T) {
	satisfied, reason, matchType := HospitalLevelCascade(LevelPrimary, LevelSecondary)

	if satisfied {
		t.Fatalf("一级医院对「二级」应判定不满足，实际满足；reason=%q", reason)
	}
	if matchType != LevelMatchNone {
		t.Fatalf("matchType 应为 none，实际=%q", matchType)
	}
	// Reason must surface BOTH the patient tier (一级) and the rule
	// tier (二级) so the JSONL trace renders the verdict verbatim.
	if !strings.Contains(reason, "一级") {
		t.Fatalf("reason 应包含「一级」：%q", reason)
	}
	if !strings.Contains(reason, "二级") {
		t.Fatalf("reason 应包含「二级」：%q", reason)
	}
	// Strict variant.
	_, _, _, err := HospitalLevelCascadeStrict(LevelPrimary, LevelSecondary)
	if err != nil {
		t.Fatalf("strict variant 报错：%v", err)
	}
	// Convenience accessor.
	mr := LevelMismatchReason(LevelPrimary, LevelSecondary)
	if mr != reason {
		t.Fatalf("LevelMismatchReason 与完整三元组不一致：%q vs %q", mr, reason)
	}
}

// ---------------------------------------------------------------------------
// 4. 一级 patient × rule "不限"  → true (unrestricted)
// ---------------------------------------------------------------------------

func TestHospitalLevelCascade_PrimaryPatient_Unrestricted_Satisfied(t *testing.T) {
	satisfied, reason, matchType := HospitalLevelCascade(LevelPrimary, LevelUnrestricted)

	if !satisfied {
		t.Fatalf("一级医院对「不限」应判定满足，实际未满足；reason=%q", reason)
	}
	if matchType != LevelMatchUnrestricted {
		t.Fatalf("matchType 应为 unrestricted，实际=%q", matchType)
	}
	// Reason must surface the patient tier so the trace shows
	// "一级医院满足不限限定".
	if !strings.Contains(reason, "一级") {
		t.Fatalf("reason 应包含「一级」：%q", reason)
	}
	if !strings.Contains(reason, "不限") {
		t.Fatalf("reason 应包含「不限」：%q", reason)
	}
	// Strict variant.
	ok, strictReason, strictType, err := HospitalLevelCascadeStrict(LevelPrimary, LevelUnrestricted)
	if err != nil {
		t.Fatalf("strict variant 报错：%v", err)
	}
	if !ok || strictType != LevelMatchUnrestricted || strictReason != reason {
		t.Fatalf("strict variant 与宽容 variant 不一致：ok=%v type=%q reason=%q",
			ok, strictType, strictReason)
	}
	// Convenience accessor must return "" on success.
	if LevelMismatchReason(LevelPrimary, LevelUnrestricted) != "" {
		t.Fatalf("LevelMismatchReason 在成功路径上应返回空字符串")
	}
}

// ---------------------------------------------------------------------------
// Additional invariant coverage — pin down the full 4×3 cascade matrix
// ---------------------------------------------------------------------------

func TestHospitalLevelCascade_FullMatrix(t *testing.T) {
	// Map: patientLevel × ruleLimit → expected satisfied / matchType
	type row struct {
		patient    HospitalLevel
		rule       HospitalLevel
		satisfied  bool
		matchType  HospitalLevelMatch
		mustHave   []string // substrings required in the reason
	}
	rows := []row{
		// rule = 三级
		{LevelTertiary, LevelTertiary, true, LevelMatchExact, []string{"三级"}},
		{LevelSecondary, LevelTertiary, false, LevelMatchNone, []string{"二级", "三级"}},
		{LevelPrimary, LevelTertiary, false, LevelMatchNone, []string{"一级", "三级"}},
		// rule = 二级
		{LevelTertiary, LevelSecondary, true, LevelMatchCascade, []string{"三级", "二级"}},
		{LevelSecondary, LevelSecondary, true, LevelMatchExact, []string{"二级"}},
		{LevelPrimary, LevelSecondary, false, LevelMatchNone, []string{"一级", "二级"}},
		// rule = 二级及以上 (alias for 二级 above; same cascade outcome)
		{LevelTertiary, LevelSecondaryAndAbove, true, LevelMatchCascade, []string{"三级", "二级及以上"}},
		{LevelSecondary, LevelSecondaryAndAbove, false, LevelMatchNone, []string{"二级医院", "二级及以上"}},
		{LevelPrimary, LevelSecondaryAndAbove, false, LevelMatchNone, []string{"一级", "二级及以上"}},
		// rule = 不限 — vacuous satisfaction across all patient tiers
		{LevelTertiary, LevelUnrestricted, true, LevelMatchUnrestricted, []string{"三级", "不限"}},
		{LevelSecondary, LevelUnrestricted, true, LevelMatchUnrestricted, []string{"二级", "不限"}},
		{LevelPrimary, LevelUnrestricted, true, LevelMatchUnrestricted, []string{"一级", "不限"}},
		// empty ruleLimit == 不限 (vacuous)
		{LevelPrimary, "", true, LevelMatchUnrestricted, []string{"一级", "不限"}},
	}
	for _, r := range rows {
		satisfied, reason, matchType := HospitalLevelCascade(r.patient, r.rule)
		if satisfied != r.satisfied {
			t.Errorf("cascade(%s, %s) satisfied=%v want=%v reason=%q",
				r.patient, r.rule, satisfied, r.satisfied, reason)
		}
		if matchType != r.matchType {
			t.Errorf("cascade(%s, %s) matchType=%q want=%q",
				r.patient, r.rule, matchType, r.matchType)
		}
		if reason == "" {
			t.Errorf("cascade(%s, %s) reason is empty", r.patient, r.rule)
		}
		for _, sub := range r.mustHave {
			if !strings.Contains(reason, sub) {
				t.Errorf("cascade(%s, %s) reason=%q missing substring %q",
					r.patient, r.rule, reason, sub)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Missing patient tier — always NOT satisfied
// ---------------------------------------------------------------------------

func TestHospitalLevelCascade_MissingPatientLevel(t *testing.T) {
	for _, rule := range []HospitalLevel{LevelPrimary, LevelSecondary, LevelTertiary, LevelUnrestricted, ""} {
		satisfied, reason, matchType := HospitalLevelCascade(LevelUnknown, rule)
		if satisfied {
			t.Errorf("unknown patient × rule %q should be not-satisfied", rule)
		}
		if matchType != LevelMatchNone {
			t.Errorf("unknown patient × rule %q matchType=%q want none", rule, matchType)
		}
		if !strings.Contains(reason, "未提供医院级别") {
			t.Errorf("unknown patient × rule %q reason=%q missing 未提供医院级别", rule, reason)
		}
	}
}

// ---------------------------------------------------------------------------
// Strict variant: errors on invalid input
// ---------------------------------------------------------------------------

func TestHospitalLevelCascadeStrict_InvalidRuleLevel(t *testing.T) {
	_, _, _, err := HospitalLevelCascadeStrict(LevelTertiary, HospitalLevel("<EXAMPLE_INVALID_RULE>"))
	if err == nil {
		t.Fatalf("strict variant 应在非法规则等级上返回 error")
	}
	if !errors.Is(err, ErrInvalidRuleLevel) {
		t.Fatalf("strict variant 错误类型应为 ErrInvalidRuleLevel，实际=%v", err)
	}
}

func TestHospitalLevelCascadeStrict_InvalidPatientLevel(t *testing.T) {
	_, _, _, err := HospitalLevelCascadeStrict(HospitalLevel("<EXAMPLE_INVALID_PATIENT>"), LevelSecondary)
	if err == nil {
		t.Fatalf("strict variant 应在非法患者等级上返回 error")
	}
	if !errors.Is(err, ErrInvalidPatientLevel) {
		t.Fatalf("strict variant 错误类型应为 ErrInvalidPatientLevel，实际=%v", err)
	}
}

// ---------------------------------------------------------------------------
// Strict variant: "" / 不限 on rule side is NOT an error (vacuous satisfaction)
// ---------------------------------------------------------------------------

func TestHospitalLevelCascadeStrict_VacuousRuleIsNotError(t *testing.T) {
	for _, rule := range []HospitalLevel{"", LevelUnrestricted} {
		ok, _, _, err := HospitalLevelCascadeStrict(LevelPrimary, rule)
		if err != nil {
			t.Errorf("rule=%q 不应触发 strict 错误，实际=%v", rule, err)
		}
		if !ok {
			t.Errorf("rule=%q 应判定满足", rule)
		}
	}
}

// ---------------------------------------------------------------------------
// Normalisation: internal whitespace + "X级医院" suffix collapse to enum
// ---------------------------------------------------------------------------

func TestHospitalLevelCascade_Normalisation(t *testing.T) {
	cases := []struct {
		patient string
		rule    string
		wantSat bool
	}{
		// "三 级" with internal whitespace → 三级
		{"三 级", "二级及以上", true},
		// "二级医院" suffix collapses to 二级
		{"二级医院", "二级", true},
		// "  三级  " with surrounding whitespace → 三级
		{"  三级  ", "二级", true},
		// "一级医院 " trims trailing whitespace
		{"一级医院 ", "不限", true},
		// "不 限" with internal whitespace still cascades to 不限
		{"三级", "不 限", true},
	}
	for _, c := range cases {
		sat, reason, _ := HospitalLevelCascade(HospitalLevel(c.patient), HospitalLevel(c.rule))
		if sat != c.wantSat {
			t.Errorf("normalisation(patient=%q, rule=%q) satisfied=%v want=%v reason=%q",
				c.patient, c.rule, sat, c.wantSat, reason)
		}
	}
}

// ---------------------------------------------------------------------------
// Enum sanity — every documented value is enumerable + valid
// ---------------------------------------------------------------------------

func TestHospitalLevelEnums_Coverage(t *testing.T) {
	all := AllHospitalLevels()
	if len(all) != 5 {
		t.Fatalf("AllHospitalLevels 应返回 5 个值，实际=%d", len(all))
	}
	for _, lvl := range all {
		if lvl == LevelUnknown {
			t.Errorf("AllHospitalLevels 不应包含 sentinel LevelUnknown")
		}
	}
	allMatch := AllHospitalLevelMatchTypes()
	if len(allMatch) != 4 {
		t.Fatalf("AllHospitalLevelMatchTypes 应返回 4 个值，实际=%d", len(allMatch))
	}
	for _, m := range allMatch {
		if !IsValidHospitalLevelMatch(m) {
			t.Errorf("AllHospitalLevelMatchTypes 返回了无效值 %q", m)
		}
	}
	// Rule-side accepts LevelPrimary through LevelUnrestricted (5 values).
	for _, lvl := range []HospitalLevel{
		LevelPrimary, LevelSecondary, LevelSecondaryAndAbove,
		LevelTertiary, LevelUnrestricted,
	} {
		if !IsValidRuleLevel(lvl) {
			t.Errorf("IsValidRuleLevel(%q)=false", lvl)
		}
	}
	// Patient-side rejects LevelUnknown, LevelUnrestricted, and
	// LevelSecondaryAndAbove (the latter is rule-side only — patient
	// tier is always 一级/二级/三级).
	for _, lvl := range []HospitalLevel{
		LevelUnknown, LevelUnrestricted, LevelSecondaryAndAbove,
	} {
		if IsValidPatientLevel(lvl) {
			t.Errorf("IsValidPatientLevel(%q)=true 不应成立", lvl)
		}
	}
	// Patient-side accepts the three tier values.
	for _, lvl := range []HospitalLevel{LevelPrimary, LevelSecondary, LevelTertiary} {
		if !IsValidPatientLevel(lvl) {
			t.Errorf("IsValidPatientLevel(%q)=false", lvl)
		}
	}
}

// ---------------------------------------------------------------------------
// Test helpers — (LevelSecondaryAndAbove is declared in
// hospital_level.go so both production code and tests share the
// canonical enum value.)
// ---------------------------------------------------------------------------
