// Package risk · integration_test.go — M3 红标 12 类裁决路径集成测试（task 31）。
//
// 12 类 DecisionPath → RiskLevel 一一对应（spec.md §M3 红标）：
//
//	01. 甲类                       → none
//	02. 乙类                       → none
//	03. 乙类_限二级以上              → yellow
//	04. 乙类_限适应症               → yellow
//	05. 乙类_限专科                → yellow
//	06. 自费_限医院级别              → red
//	07. 自费_限适应症               → red
//	08. 自费_限专科                → red
//	09. 冲突_口径冲突               → red
//	10. 冲突_多源冲突               → red
//	11. 冲突_待人工                → red
//	12. 缺源_降级裁决               → yellow
//
// 每个 case 独立成函数，断言 RiskLevel + 关键 TriggeredBy 字段（Limits /
// MissingSources / Conflict）以保证触发原因可审计、可在飞检报告里引用。
package risk

import (
	"testing"

	"multi-source-dispenser-explain/internal/model"
)

// pathCase 描述一个裁决路径的预期输出。
type pathCase struct {
	name        string
	path        model.DecisionPath
	wantRisk    model.RiskLevel
	wantLimits  []string   // optional
	wantMissing bool       // 若为 true，断言 MissingSources 非空
}

// pathCases12 12 条裁决路径 → 风险等级 完整对照表（task 31 唯一真源）。
// 列表顺序与 spec.md §M3 红标 一致，便于人工对照审查。
var pathCases12 = []pathCase{
	{"01_jia_none", model.PathJia, model.RiskNone, nil, false},
	{"02_yi_none", model.PathYi, model.RiskNone, nil, false},
	{"03_yi_limit_erji_yellow", model.PathYiLimitErJi, model.RiskYellow, []string{"hospital_level"}, false},
	{"04_yi_limit_indication_yellow", model.PathYiLimitIndication, model.RiskYellow, []string{"indication"}, false},
	{"05_yi_limit_specialty_yellow", model.PathYiLimitSpecialty, model.RiskYellow, []string{"specialty"}, false},
	{"06_zifei_limit_level_red", model.PathZiFeiLimitLevel, model.RiskRed, []string{"hospital_level"}, false},
	{"07_zifei_limit_indication_red", model.PathZiFeiLimitIndication, model.RiskRed, []string{"indication"}, false},
	{"08_zifei_limit_specialty_red", model.PathZiFeiLimitSpecialty, model.RiskRed, []string{"specialty"}, false},
	{"09_conflict_caikou_red", model.PathConflictCaiKou, model.RiskRed, nil, false},
	{"10_conflict_duoyuan_red", model.PathConflictDuoYuan, model.RiskRed, nil, false},
	{"11_conflict_manual_red", model.PathConflictManual, model.RiskRed, nil, false},
	{"12_fallback_yellow", model.PathFallback, model.RiskYellow, nil, true},
}

// TestIntegration_12Paths 跑 12 条裁决路径的端到端 RiskLevel 集成断言。
// 表驱动：每个 case 独立报告 PASS/FAIL，便于 go test -v -run TestIntegration_12Paths。
func TestIntegration_12Paths(t *testing.T) {
	for _, c := range pathCases12 {
		c := c
		t.Run(c.name, func(t *testing.T) {
			d := model.Decision{Path: c.path}
			if c.wantMissing {
				d.MissingSources = []model.RuleSource{model.SourceProvincial}
			}
			gotRisk, tb := ScoreDecision(d)
			if gotRisk != c.wantRisk {
				t.Fatalf("%s: path=%s want risk=%s, got %s (reason=%s)",
					c.name, c.path, c.wantRisk, gotRisk, tb.PathReason)
			}
			// Limits 断言：仅当 wantLimits 非空。
			if len(c.wantLimits) > 0 {
				if len(tb.Limits) == 0 {
					t.Fatalf("%s: expected Limits=%v, got empty", c.name, c.wantLimits)
				}
				if tb.Limits[0] != c.wantLimits[0] {
					t.Fatalf("%s: Limits[0] want %q, got %q", c.name, c.wantLimits[0], tb.Limits[0])
				}
			}
			// MissingSources 断言：仅当 wantMissing=true。
			if c.wantMissing && len(tb.MissingSources) == 0 {
				t.Fatalf("%s: expected MissingSources non-empty, got empty", c.name)
			}
			// 冲突类路径必须填 Conflict 字段（飞检报告依赖此字段）。
			switch c.path {
			case model.PathConflictCaiKou, model.PathConflictDuoYuan, model.PathConflictManual:
				if tb.Conflict == "" {
					t.Fatalf("%s: expected non-empty Conflict in trigger, got %+v", c.name, tb)
				}
			}
		})
	}
}

// TestIntegration_RiskLevelDistribution 跨 12 路径统计风险档位分布。
// 期望分布：none × 2 / yellow × 4 / red × 6 —— 与 spec.md §M3 红标 一致。
func TestIntegration_RiskLevelDistribution(t *testing.T) {
	var nNone, nYellow, nRed int
	for _, c := range pathCases12 {
		d := model.Decision{Path: c.path}
		if c.wantMissing {
			d.MissingSources = []model.RuleSource{model.SourceProvincial}
		}
		got, _ := ScoreDecision(d)
		switch got {
		case model.RiskNone:
			nNone++
		case model.RiskYellow:
			nYellow++
		case model.RiskRed:
			nRed++
		default:
			t.Fatalf("unexpected risk level %q for path %s", got, c.path)
		}
	}
	if nNone != 2 || nYellow != 4 || nRed != 6 {
		t.Fatalf("distribution mismatch: none=%d yellow=%d red=%d (want 2/4/6)",
			nNone, nYellow, nRed)
	}
}

// TestIntegration_DefensiveEmptyDecision 空 Decision → red（防止下游漏检）。
func TestIntegration_DefensiveEmptyDecision(t *testing.T) {
	d := model.Decision{} // 空 Decision: Path="" + RuleVersions=nil
	got, tb := ScoreDecision(d)
	if got != model.RiskRed {
		t.Fatalf("empty decision: want red, got %s (reason=%s)", got, tb.PathReason)
	}
	if tb.PathReason == "" {
		t.Fatalf("empty decision: expected non-empty PathReason, got %+v", tb)
	}
}

// TestIntegration_PathReasonNonEmpty 12 条裁决路径的 PathReason 不可空。
// 飞检报告与人读 reason_zh 都引用此字段，空值会导致审计链断裂。
func TestIntegration_PathReasonNonEmpty(t *testing.T) {
	for _, c := range pathCases12 {
		c := c
		t.Run(c.name, func(t *testing.T) {
			d := model.Decision{Path: c.path}
			if c.wantMissing {
				d.MissingSources = []model.RuleSource{model.SourceProvincial}
			}
			_, tb := ScoreDecision(d)
			if tb.PathReason == "" {
				t.Fatalf("%s: expected non-empty PathReason, got empty", c.name)
			}
		})
	}
}
