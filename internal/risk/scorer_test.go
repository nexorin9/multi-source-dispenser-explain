// risk/scorer_test.go: M3 红标评分测试套件（task 9）。
//
// 6 用例严格对应 task 9 step 4：
//   1) 甲类无限制        → none
//   2) 乙类无限制        → none
//   3) 限医院未满足       → red (PathZiFeiLimitLevel)  // spec.md §M3 红
//   4) 限适应症未满足     → red (PathZiFeiLimitIndication)
//   5) 缺源降级裁决       → yellow (PathFallback)
//   6) 冲突_待人工        → red (PathConflictManual)
package risk

import (
	"testing"

	"multi-source-dispenser-explain/internal/model"
)

// 1) 甲类无限制 → none
func TestScore_Jia_NoLimits(t *testing.T) {
	d := model.Decision{Path: model.PathJia}
	got, tb := ScoreDecision(d)
	if got != model.RiskNone {
		t.Fatalf("PathJia: want none, got %s (reason=%s)", got, tb.PathReason)
	}
}

// 2) 乙类无限制 → none
func TestScore_Yi_NoLimits(t *testing.T) {
	d := model.Decision{Path: model.PathYi}
	got, _ := ScoreDecision(d)
	if got != model.RiskNone {
		t.Fatalf("PathYi: want none, got %s", got)
	}
}

// 3) 限医院级别未满足 → red
func TestScore_HospitalLevel_Unmet_Red(t *testing.T) {
	d := model.Decision{Path: model.PathZiFeiLimitLevel}
	got, tb := ScoreDecision(d)
	if got != model.RiskRed {
		t.Fatalf("PathZiFeiLimitLevel: want red, got %s (reason=%s)", got, tb.PathReason)
	}
	if len(tb.Limits) == 0 || tb.Limits[0] != "hospital_level" {
		t.Fatalf("expected hospital_level in limits, got %v", tb.Limits)
	}
}

// 4) 限适应症未满足 → red
func TestScore_Indication_Unmet_Red(t *testing.T) {
	d := model.Decision{Path: model.PathZiFeiLimitIndication}
	got, tb := ScoreDecision(d)
	if got != model.RiskRed {
		t.Fatalf("PathZiFeiLimitIndication: want red, got %s (reason=%s)", got, tb.PathReason)
	}
	if len(tb.Limits) == 0 || tb.Limits[0] != "indication" {
		t.Fatalf("expected indication in limits, got %v", tb.Limits)
	}
}

// 5) 缺源降级裁决 → yellow
func TestScore_MissingSource_Yellow(t *testing.T) {
	d := model.Decision{
		Path:           model.PathFallback,
		MissingSources: []model.RuleSource{model.SourceProvincial, model.SourceAntibiotic},
	}
	got, tb := ScoreDecision(d)
	if got != model.RiskYellow {
		t.Fatalf("PathFallback: want yellow, got %s (reason=%s)", got, tb.PathReason)
	}
	if len(tb.MissingSources) != 2 {
		t.Fatalf("expected 2 missing sources, got %v", tb.MissingSources)
	}
}

// 6) 冲突_待人工 → red
func TestScore_Conflict_Manual_Red(t *testing.T) {
	d := model.Decision{Path: model.PathConflictManual}
	got, tb := ScoreDecision(d)
	if got != model.RiskRed {
		t.Fatalf("PathConflictManual: want red, got %s (reason=%s)", got, tb.PathReason)
	}
	if tb.Conflict == "" {
		t.Fatalf("expected non-empty conflict in trigger, got %+v", tb)
	}
}
