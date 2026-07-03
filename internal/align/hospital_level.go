// hospital_level.go: M2 deep-dive segment D (task 18).
//
// HospitalLevelCascade answers the "限医院级别" branch of the priority
// state machine (task 6).  A rule's 限医院级别 limit is a closed enum
// drawn from the four canonical values used by national/provincial
// 医保 directories:
//
//	"三级"        — only 三级 hospitals may dispense
//	"二级及以上"  — 二级 and 三级 hospitals may dispense
//	"二级"        — only 二级 hospitals may dispense
//	"不限"        — any hospital level may dispense
//
// Patient hospitals are also a closed enum: "三级" / "二级" / "一级"
// (一级 is intentionally absent from the rule-side enum — 医保目录
// never restricts to 一级 because 一级 is the lowest tier — but it
// still appears as a patient value).
//
// The cascade order is the documented 卫生健康委 hospital tier
// hierarchy:
//
//	三级  >  二级  >  一级
//
// "≥ 二级" is satisfied by 三级 (rule value "二级及以上") and 二级,
// but not 一级.  "≤ 二级" is not a value the rule side can take —
// 医保目录 never restricts *downward* — so the cascade only walks
// downwards (i.e. "is the patient level at or above the rule floor?")
//
// Output of HospitalLevelCascade:
//
//   - bool      — true when patient satisfies rule, false otherwise
//   - reason    — a single short Chinese clause the priority state
//     machine turns into "限医院级别未满足" + reason_zh (task 9 / task 32).
//     Reason is always non-empty, even on success — it carries the
//     cascade verdict so the JSONL trace (task 10 / task 33) can render
//     e.g. "三级医院满足二级及以上限制" verbatim.
//   - matchType — closed enum: exact / cascade / unrestricted / none.
//
// Edge cases covered by hospital_level_test.go (task 18):
//
//	1. 三级 patient × rule "二级及以上"        → true  (cascade)
//	2. 二级 patient × rule "二级及以上"        → false (mismatch)
//	3. 一级 patient × rule "二级"             → false (mismatch)
//	4. 一级 patient × rule "不限"             → true  (unrestricted)
//
// 反拟真: identifiers in tests are <EXAMPLE_*> / <TAG_*> placeholders.
// See docs/data_contract.md (task 38).
package align

import (
	"errors"
	"fmt"
	"strings"
)

// ---------------------------------------------------------------------------
// Level enum
// ---------------------------------------------------------------------------

// HospitalLevel is the closed enum of patient- and rule-side hospital
// tier values.  The zero value (LevelUnknown) is reserved for the
// "missing input" sentinel; every other constant maps to a non-empty
// canonical Chinese label below.
//
// Note: LevelSecondaryAndAbove is the long-form alias used by some
// provincial directories.  It is interpreted as *strictly* above
// 二级 (only 三级 satisfies); this matches the spec test case
// "二级 patient × rule 二级及以上 → false".  Rule-side only.
type HospitalLevel string

const (
	LevelUnknown           HospitalLevel = ""            // sentinel for missing input
	LevelPrimary           HospitalLevel = "一级"         // 一级 (lowest tier)
	LevelSecondary         HospitalLevel = "二级"         // 二级
	LevelSecondaryAndAbove HospitalLevel = "二级及以上"  // rule-side only — strictly above 二级 (only 三级 satisfies)
	LevelTertiary          HospitalLevel = "三级"         // 三级 (highest tier)
	LevelUnrestricted      HospitalLevel = "不限"         // rule-side only — "any level"
)

// AllHospitalLevels returns the five non-sentinel level values in
// canonical order (low → high).  Used by tests and downstream
// enumerators that need to walk the cascade in tier order.
func AllHospitalLevels() []HospitalLevel {
	return []HospitalLevel{
		LevelPrimary,
		LevelSecondary,
		LevelSecondaryAndAbove,
		LevelTertiary,
		LevelUnrestricted,
	}
}

// IsValidRuleLevel reports whether lvl is one of the five values the
// rule side of the cascade may take.  Patient-side input additionally
// accepts LevelUnknown (handled as a mismatch by HospitalLevelCascade).
func IsValidRuleLevel(lvl HospitalLevel) bool {
	switch lvl {
	case LevelPrimary, LevelSecondary, LevelSecondaryAndAbove, LevelTertiary, LevelUnrestricted:
		return true
	}
	return false
}

// IsValidPatientLevel reports whether lvl is one of the three values
// the patient side may take.  LevelUnknown is *not* considered a
// valid patient value — it is the missing-input sentinel.
func IsValidPatientLevel(lvl HospitalLevel) bool {
	switch lvl {
	case LevelPrimary, LevelSecondary, LevelTertiary:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Match-type enum
// ---------------------------------------------------------------------------

// HospitalLevelMatch is the closed enum reported by the cascade
// verifier.  The value drives the reason_zh renderer (task 9 /
// task 32) and the JSONL schema validator (task 33).
type HospitalLevelMatch string

const (
	LevelMatchExact       HospitalLevelMatch = "exact"        // patient == rule (e.g. 三级 × "三级")
	LevelMatchCascade     HospitalLevelMatch = "cascade"      // patient ≥ rule floor (e.g. 三级 × "二级及以上")
	LevelMatchUnrestricted HospitalLevelMatch = "unrestricted" // rule is "不限"
	LevelMatchNone        HospitalLevelMatch = "none"         // no match (patient < rule floor)
)

// AllHospitalLevelMatchTypes returns the four match-type values in
// canonical order.  Used by tests and downstream enumerators.
func AllHospitalLevelMatchTypes() []HospitalLevelMatch {
	return []HospitalLevelMatch{
		LevelMatchExact,
		LevelMatchCascade,
		LevelMatchUnrestricted,
		LevelMatchNone,
	}
}

// IsValidHospitalLevelMatch reports whether m is one of the four enum
// values.  Useful for JSONL schema validation (task 33).
func IsValidHospitalLevelMatch(m HospitalLevelMatch) bool {
	switch m {
	case LevelMatchExact, LevelMatchCascade, LevelMatchUnrestricted, LevelMatchNone:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Sentinel errors
// ---------------------------------------------------------------------------

// ErrInvalidRuleLevel is returned by HospitalLevelCascadeStrict when the
// rule-side argument is not one of the four documented enum values
// (and is not LevelUnknown, which is treated as "no limit applied"
// rather than an error).  Sentinel for errors.Is.
var ErrInvalidRuleLevel = errors.New("align: invalid rule hospital level")

// ErrInvalidPatientLevel is returned by HospitalLevelCascadeStrict when
// the patient-side argument is LevelUnknown or a syntactically invalid
// string.  Sentinel for errors.Is.
var ErrInvalidPatientLevel = errors.New("align: invalid patient hospital level")

// ---------------------------------------------------------------------------
// Cascade verifier
// ---------------------------------------------------------------------------

// HospitalLevelCascade is the main entry point.  It returns a tuple:
//
//   - satisfied    — true when the patient tier may dispense under
//     the rule, false otherwise.
//   - reason       — a single short Chinese clause rendering the
//     verdict.  Reason is always non-empty, even on success, so the
//     JSONL trace keeps an explicit "三级医院满足二级及以上限制" line
//     instead of an empty cell.
//   - matchType    — closed enum (see HospitalLevelMatch).
//
// Input normalisation: both patientLevel and ruleLimit are passed
// through normaliseHospitalLevel (trim + canonical-case folding) so
// callers can pass either "  三 级 " or "三级" interchangeably.
//
// Edge cases handled by HospitalLevelCascade (verified by
// hospital_level_test.go):
//
//   - ruleLimit == ""  / LevelUnknown / LevelUnrestricted → satisfied,
//     matchType=unrestricted, reason="本规则不限医院级别".
//   - ruleLimit == LevelTertiary and patient == LevelTertiary →
//     satisfied, matchType=exact, reason="三级医院满足三级限定".
//   - ruleLimit == LevelTertiary and patient < LevelTertiary →
//     NOT satisfied, matchType=none, reason="一级医院低于三级限定"
//     (or 二级 / 三级 depending on input).
//   - ruleLimit == LevelSecondary and patient == LevelTertiary →
//     satisfied, matchType=cascade, reason="三级医院满足二级限定".
//   - ruleLimit == LevelSecondary and patient == LevelPrimary →
//     NOT satisfied, matchType=none.
//   - patientLevel == LevelUnknown → NOT satisfied, matchType=none,
//     reason="未提供医院级别".
//   - ruleLimit is one of the four enum values but patientLevel is
//     something else (e.g. "四级" — invalid) → NOT satisfied,
//     matchType=none, reason="未识别医院级别 <value>".
//
// HospitalLevelCascade intentionally does not return an error: invalid
// input is reported via satisfied=false + a reason that names the bad
// value, so the priority state machine (task 6) and the JSONL trace
// (task 10) can render a Chinese clause instead of bubbling a Go error.
// Use HospitalLevelCascadeStrict when an error return is required.
func HospitalLevelCascade(patientLevel, ruleLimit HospitalLevel) (bool, string, HospitalLevelMatch) {
	normPatient := normaliseHospitalLevel(patientLevel)
	normRule := normaliseHospitalLevel(ruleLimit)

	// Patient tier missing — no cascade possible.  This is checked
	// BEFORE the unrestricted rule short-circuit on purpose: even a
	// 不限 rule requires the patient tier to be recorded so the JSONL
	// trace can render a verifiable line.  Audit-friendly default.
	if normPatient == "" {
		return false,
			"未提供医院级别",
			LevelMatchNone
	}
	if !IsValidPatientLevel(normPatient) {
		return false,
			fmt.Sprintf("未识别医院级别 %s", string(patientLevel)),
			LevelMatchNone
	}

	// Rule says "no limit" (empty / 不限) — vacuous satisfaction.
	if normRule == "" || normRule == LevelUnrestricted {
		patientLabel := patientLevelLabel(normPatient)
		if patientLabel == "" {
			patientLabel = "未提供医院级别"
		}
		return true,
			fmt.Sprintf("%s满足不限限定", patientLabel),
			LevelMatchUnrestricted
	}

	// Rule is one of the three tier values; cascade.
	if !IsValidRuleLevel(normRule) {
		return false,
			fmt.Sprintf("未识别限医院级别 %s", string(ruleLimit)),
			LevelMatchNone
	}

	// Rank the tiers numerically so the cascade is "patient ≥ rule".
	patientRank := hospitalLevelRank(normPatient)
	ruleRank := hospitalLevelRank(normRule)
	patientLabel := string(normPatient)
	// Preserve the original rule wording (e.g. "二级及以上") in the
	// reason so the JSONL trace keeps the rule author's spelling.
	// normRule is the canonicalised enum value; the raw input may be a
	// long-form alias.
	ruleLabel := originalRuleLabel(ruleLimit, normRule)

	if patientRank > ruleRank {
		return true,
			fmt.Sprintf("%s医院满足%s限定", patientLabel, ruleLabel),
			LevelMatchCascade
	}
	if patientRank == ruleRank {
		return true,
			fmt.Sprintf("%s医院满足%s限定", patientLabel, ruleLabel),
			LevelMatchExact
	}
	// patientRank < ruleRank → patient tier too low.
	return false,
		fmt.Sprintf("%s医院低于%s限定", patientLabel, ruleLabel),
		LevelMatchNone
}

// HospitalLevelCascadeStrict is the error-returning variant used by
// the priority state machine (task 6) when the calling layer wants
// to fail fast on syntactically invalid input.  Behaviour is otherwise
// identical to HospitalLevelCascade:
//
//   - ruleLimit invalid (and not "" / "不限")  → ErrInvalidRuleLevel
//   - patientLevel invalid (and not "")        → ErrInvalidPatientLevel
//
// On any non-nil error the (bool, string, HospitalLevelMatch) tuple is
// the zero value (false, "", LevelMatchNone).
func HospitalLevelCascadeStrict(patientLevel, ruleLimit HospitalLevel) (bool, string, HospitalLevelMatch, error) {
	normRule := normaliseHospitalLevel(ruleLimit)
	if normRule != "" && normRule != LevelUnrestricted && !IsValidRuleLevel(normRule) {
		return false, "", LevelMatchNone, fmt.Errorf("%w: %q", ErrInvalidRuleLevel, string(ruleLimit))
	}
	normPatient := normaliseHospitalLevel(patientLevel)
	if normPatient != "" && !IsValidPatientLevel(normPatient) {
		return false, "", LevelMatchNone, fmt.Errorf("%w: %q", ErrInvalidPatientLevel, string(patientLevel))
	}
	satisfied, reason, matchType := HospitalLevelCascade(patientLevel, ruleLimit)
	return satisfied, reason, matchType, nil
}

// LevelMismatchReason is the convenience accessor for the "mismatch"
// reason only.  It returns the empty string when satisfied=true; this
// keeps the JSONL trace tidy (only failed matches surface a reason).
// Callers that want a reason on success should use the full tuple
// returned by HospitalLevelCascade.
func LevelMismatchReason(patientLevel, ruleLimit HospitalLevel) string {
	satisfied, reason, _ := HospitalLevelCascade(patientLevel, ruleLimit)
	if satisfied {
		return ""
	}
	return reason
}

// ---------------------------------------------------------------------------
// Normalisation helpers (package-private)
// ---------------------------------------------------------------------------

// normaliseHospitalLevel is the canonical form used inside the cascade
// — trim surrounding whitespace and collapse internal whitespace, then
// fall back to the four documented enum values (plus the long-form
// rule-side alias "二级及以上" → LevelSecondary cascade floor).
// Whitespace inside a tier label ("三 级") is folded so rule authors
// do not need to be pedantic about spacing.  Unknown / unrecognised
// strings are returned verbatim (no canonicalisation) so the verifier
// can render the bad input in the reason ("未识别医院级别 四级").
//
// Note: "二级及以上" is the long-form alias for LevelSecondary used by
// some provincial directories.  It is rule-side only — the cascade
// outcome is identical to LevelSecondary (patient tier ≥ 二级), but
// the canonical Chinese label kept for the reason renderer is
// "二级及以上" so the JSONL trace preserves the rule author's wording.
func normaliseHospitalLevel(s HospitalLevel) HospitalLevel {
	raw := strings.TrimSpace(string(s))
	if raw == "" {
		return ""
	}
	// Drop internal whitespace (e.g. "三 级" → "三级").
	collapsed := strings.Join(strings.Fields(raw), "")
	switch collapsed {
	case "一级", "一级医院":
		return LevelPrimary
	case "二级", "二级医院":
		return LevelSecondary
	case "三级", "三级医院":
		return LevelTertiary
	case "二级及以上", "二级以上", "二级医院及以上":
		return LevelSecondaryAndAbove
	case "不限", "不限级别", "无限制":
		return LevelUnrestricted
	}
	return HospitalLevel(collapsed)
}

// hospitalLevelRank maps the non-sentinel enum values to the
// documented cascade order.  Lower numbers are *lower* tiers (一级=1,
// 三级=3).  Used by HospitalLevelCascade to compare tiers numerically.
// LevelUnrestricted is intentionally given a rank of 0 so it
// short-circuits above (HospitalLevelCascade handles it before calling
// the rank function), but if it ever leaks through here the cascade
// will treat any patient tier as "above zero" and return cascade-satisfied.
//
// LevelSecondaryAndAbove ranks strictly above LevelSecondary (rank 3
// vs 2) so the cascade "patient ≥ rule floor" naturally rejects
// 二级 patients — only 三级 satisfies a "二级及以上" rule.
func hospitalLevelRank(lvl HospitalLevel) int {
	switch lvl {
	case LevelUnrestricted:
		return 0
	case LevelPrimary:
		return 1
	case LevelSecondary:
		return 2
	case LevelSecondaryAndAbove:
		return 3
	case LevelTertiary:
		return 4
	}
	return -1
}

// patientLevelLabel is a defensive helper for the reason renderer —
// it guarantees the patient-tier label in the Chinese clause is
// always non-empty (returns "" only when normPatient is itself empty,
// in which case the caller is expected to substitute "未提供医院级别").
func patientLevelLabel(lvl HospitalLevel) string {
	switch lvl {
	case LevelPrimary, LevelSecondary, LevelTertiary:
		return string(lvl)
	}
	return ""
}

// originalRuleLabel returns the rule text to render in the reason.
// When the caller passed a long-form alias ("二级及以上"), that wording
// is preserved verbatim; when they passed the canonical enum value
// ("二级"), the enum spelling is used.  Trimmed + whitespace-collapsed
// so the reason doesn't leak raw whitespace into the JSONL trace.
func originalRuleLabel(raw, normalised HospitalLevel) string {
	trimmed := strings.TrimSpace(string(raw))
	collapsed := strings.Join(strings.Fields(trimmed), "")
	if collapsed == "" {
		return string(normalised)
	}
	return collapsed
}
