// engine.go: M2 端到端 Evaluate 入口（task 8 的基础版 + task 28 的 deep-dive 集成版）。
//
// 这一层是 M2 的"集成收口"——把 task 5–27 的所有 deep-dive 模块（normalize
// / code_map / indication / specialty / hospital_level / priority / conflicts /
// escalation / staleness / paths / reason）串成一个 Evaluate(...) → Decision
// 的可独立验收入口。task 28 替换了 task 8 的基础版，扩展点：
//
//   - 输出 source_field_trace 包含 4 源每字段原始值 + version + IsCritical 标记
//     （喂给 task 33 schema 校验 + task 35 飞检证据包）
//   - 12 类裁决路径收敛到 internal/align/paths.go 的 DecideForPath 单一 dispatcher
//   - 缺源升级走 EscalationPolicy（task 21）而非旧的 ResolveWithFallback
//   - 增加 staleness 注解（task 22）：规则陈旧且 risk=None 时上调到 Yellow
//
// 调用链（按 spec.md §M2 + research.md §多源规则对齐）：
//
//	NormalizeDrug               → DrugCode 归一（task 15）
//	  ↓
//	NewSourcesByDrug + ToRuleArray → 4 源字段归一（task 5）
//	  ↓
//	IndicationMatch             → 适应症匹配（task 16，advisory）
//	SpecialtyResolve            → 限专科匹配（task 17，advisory）
//	HospitalLevelCascade        → 医院级别级联（task 18，advisory）
//	  ↓
//	Decide                      → 状态机输出 path（task 6）
//	Conflicts                   → 字段冲突检测 + path override（task 7）
//	  ↓
//	EscalationPolicy            → 缺源升级（task 21）
//	StalenessCheck              → 陈旧性注解（task 22）
//	  ↓
//	DecideForPath               → 12 类裁决路径 dispatcher（task 23）
//	                          → 输出完整 source_field_trace + 裁切 reason_zh ≤40 字
//
// Evaluate 的输入是 model.DispenseRecord + model.SourcesResult（与 M1 loader
// registry 的输出形状一致），不依赖 model.Rule 之外的任何全局状态——便于
// cmd/dispense/evaluate.go 把 out/ 目录下的 CSV 直接灌进 Evaluate 跑端到端。
package align

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"multi-source-dispenser-explain/internal/model"
)

// EvaluateConfig holds optional context that the deep-dive engine uses
// to enrich the audit trail and apply staleness-aware risk nudges.
//
// A zero-value EvaluateConfig is fully usable: nil IndicationTags /
// DeptHierarchy are tolerated (fall through to substring / exact matching
// only); zero Now means use time.Now() at call time; zero StalenessDays
// means use DefaultStalenessThresholdDays (90).
//
// The fields are exported so cmd/dispense can build a config from CLI
// flags + sample YAMLs; tests typically leave the struct empty to
// exercise the engine's graceful-degradation paths.
type EvaluateConfig struct {
	// IndicationTags is the rule-side indication tag table (samples/indication_tags.yaml).
	// Pass nil to disable tag-based matching (IndicationMatch falls back to exact/substring).
	IndicationTags *IndicationTagTable
	// DeptHierarchy is the 科室 → tags hierarchy (samples/dept_hierarchy.yaml).
	// Pass nil to disable parent-tag fallback in SpecialtyResolve.
	DeptHierarchy *DeptHierarchy
	// Now is the anchor date used by StalenessCheck.  Zero means time.Now().
	Now time.Time
	// StalenessDays overrides the 90-day default.  Zero / negative values
	// fall back to DefaultStalenessThresholdDays.
	StalenessDays int
}

// Evaluate runs the M2 deep-dive pipeline and returns the final Decision.
// The signature is preserved from task 8 for backward compatibility
// (record, sources, cm).  Optional configuration is plumbed via the
// variadic opts:
//
//	Evaluate(record, sources, cm)
//	Evaluate(record, sources, cm, WithNow(t), WithStalenessDays(60))
//
// The returned Decision is always non-nil.  When all four sources are
// absent for this drug the engine emits a PathFallback Decision with
// the missing-sources list populated, and ReasonZh notes "四源规则均
// 缺失；无法裁决".  Callers that want to surface ErrAllSourcesMissing
// can use EvaluateWithError which returns (Decision, error).
func Evaluate(record model.DispenseRecord, sources model.SourcesResult, cm *CodeMap, opts ...EvaluateOption) model.Decision {
	dec, _ := EvaluateWithError(record, sources, cm, opts...)
	return dec
}

// EvaluateWithError is the (Decision, error) variant.  The only error
// returned is ErrAllSourcesMissing when every rule source is absent;
// the Decision in that case is still non-nil (PathFallback) so callers
// can decide whether to refuse the audit row or accept it as-is.
func EvaluateWithError(record model.DispenseRecord, sources model.SourcesResult, cm *CodeMap, opts ...EvaluateOption) (model.Decision, error) {
	cfg := EvaluateConfig{}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cm == nil {
		cm = NewCodeMap()
	}
	now := cfg.Now
	if now.IsZero() {
		now = time.Now()
	}
	threshold := cfg.StalenessDays
	if threshold <= 0 {
		threshold = DefaultStalenessThresholdDays
	}

	// Step 1: drug-code resolution.  Empty drug code is a hard failure
	// that returns a structured ConflictManual decision (consistent with
	// the old task 8 behaviour).
	drug, err := NormalizeDrug(record.DrugCode, "", cm)
	if err != nil {
		return model.Decision{
			Path:             model.PathConflictManual,
			RiskLevel:        model.RiskRed,
			ReasonZh:         truncateForLength(fmt.Sprintf("drug_code 归一失败: %v", err), 40),
			SourceFieldTrace: nil,
			MissingSources:   nil,
		}, nil
	}

	// Step 2: per-source rule extraction + field normalisation.
	sbd := NewSourcesByDrug(drug.NationalCode, sources)
	rules := sbd.ToRuleArray()

	// Step 3-5: per-source advisory limit checks.  These enrich the
	// DecideContext that paths.go consumes for reason_zh rendering; the
	// priority state machine (Decide below) independently re-runs the
	// same checks for path determination, so this is purely a
	// presentation layer.
	limitFailures := collectLimitFailures(rules, record.Context, cfg.IndicationTags, cfg.DeptHierarchy)

	// Step 6: field-level conflict detection.  Conflicts may override
	// the path Decide emits (research.md §失败模式与降级).  We use the
	// first critical conflict to set ConflictKind so DecideForPath can
	// render the appropriate conflict reason template.
	present := presentRules(rules)
	conflictKind, conflictDetail := detectConflictForEngine(present, record.Context)

	// Step 7: priority state machine — emits the canonical path.
	priorityInput := PriorityInput{
		Drug:    drug,
		Rules:   rules,
		Context: record.Context,
	}
	priorityDecision := Decide(priorityInput)

	// If conflict detection found a more specific kind, override the
	// path.  Decide already does this internally; the override below is
	// a defensive belt-and-suspenders so callers can pass an external
	// conflict detector (e.g. Conflicts() called by the audit pipeline)
	// without losing the path it implies.
	if conflictKind != ConflictNone {
		priorityDecision.Path = conflictToDecisionPath(conflictKind)
	}

	// Step 8: missing-source escalation (task 21).  This mutates
	// RiskLevel / Path / ReasonZh and returns ErrAllSourcesMissing only
	// for the 4-source-missing case.  We surface the error to the
	// caller so the CLI / dispatcher can refuse to write the audit row.
	escalationOut, escErr := EscalationPolicy(&priorityDecision, sbd.Missing)
	if escErr != nil {
		// 4 源全缺：留 fallback decision + 错误返回.
		return model.Decision{
			Path:             model.PathFallback,
			RiskLevel:        model.RiskRed,
			ReasonZh:         "四源规则均缺失；无法裁决",
			SourceFieldTrace: sourceFieldTraceOf(rules),
			MissingSources:   append([]model.RuleSource(nil), sbd.Missing...),
		}, escErr
	}
	if escalationOut != nil {
		priorityDecision = *escalationOut
	}

	// Step 9: staleness check — informational nudge.  If any present
	// rule is stale (action=refresh) AND the current RiskLevel is still
	// None (i.e. cascade found a clean path), elevate to Yellow.  This
	// keeps the existing escalation semantics intact while making sure
	// a 180-day-old rule on an otherwise-green dispense row still
	// surfaces a warning.
	priorityDecision.RiskLevel = applyStalenessNudge(rules, priorityDecision.RiskLevel, now, threshold)

	// Step 10: paths dispatcher (task 23) — builds the final Decision
	// with comprehensive SourceFieldTrace (4 sources × reimburse_class
	// + hospital_level + indication_limit + specialty_limit +
	// antibiotic_class fields × IsCritical mark).  ConflictDetail is
	// fed back from step 6 so the conflict-reason templates can render
	// a useful summary.
	dc := DecideContext{
		Drug:            drug,
		Ctx:             record.Context,
		Rules:           rules,
		Failures:        limitFailures,
		Conflict:        conflictKind,
		ConflictDetail:  conflictDetail,
		StrictestSource: strictestSourceOf(present),
	}
	final := DecideForPath(priorityDecision.Path, dc)

	// The escalation policy may have changed RiskLevel / ReasonZh in
	// ways the dispatcher doesn't know about; carry the escalated risk
	// through if it's higher (i.e. escalation tightened the path).
	final.RiskLevel = higherRisk(priorityDecision.RiskLevel, final.RiskLevel)

	// Preserve missing sources from the engine-side computation
	// (loader flagged them before EscalationPolicy received the list).
	if len(priorityDecision.MissingSources) > 0 && len(final.MissingSources) == 0 {
		final.MissingSources = append([]model.RuleSource(nil), priorityDecision.MissingSources...)
	} else if len(sbd.Missing) > 0 {
		// Even after escalation (which can clear missing sources for
		// non-ConflictManual paths), keep the loader's view of what's
		// missing so the audit trail is consistent.
		final.MissingSources = append([]model.RuleSource(nil), sbd.Missing...)
	}

	// Preserve escalated reason_zh if it differs and contains the
	// escalation-specific annotations ("缺源", "缺失", "仅剩").
	if isEscalationReason(priorityDecision.ReasonZh) && len(priorityDecision.ReasonZh) > 0 {
		// Trim to ≤40 chars via rune-counting truncate (paths.go's
		// truncateForLength uses runes too).
		final.ReasonZh = truncateForLength(priorityDecision.ReasonZh, 40)
	}

	// Augment SourceFieldTrace with full 4-source lineage (IsCritical +
	// version), feeding task 33 schema + task 35 evidence package.
	final.SourceFieldTrace = enrichedSourceFieldTrace(rules, present, limitFailures, conflictDetail)

	// Stable sort SourceFieldTrace by (Source, Field) so the JSONL line
	// in task 10 has a fixed shape across runs (byte-diff friendly).
	sort.SliceStable(final.SourceFieldTrace, func(i, j int) bool {
		a, b := final.SourceFieldTrace[i], final.SourceFieldTrace[j]
		if a.Source != b.Source {
			return string(a.Source) < string(b.Source)
		}
		return a.Field < b.Field
	})

	return final, nil
}

// EvaluateOption configures an EvaluateConfig; see EvaluateConfig docs.
type EvaluateOption func(*EvaluateConfig)

// WithIndicationTags attaches the rule-side indication tag table to
// the engine.  Passing nil disables tag matching in IndicationMatch.
func WithIndicationTags(t *IndicationTagTable) EvaluateOption {
	return func(c *EvaluateConfig) { c.IndicationTags = t }
}

// WithDeptHierarchy attaches the 科室 → tags hierarchy so
// SpecialtyResolve can apply parent-tag fallback.
func WithDeptHierarchy(h *DeptHierarchy) EvaluateOption {
	return func(c *EvaluateConfig) { c.DeptHierarchy = h }
}

// WithNow sets the anchor date used by StalenessCheck.
func WithNow(t time.Time) EvaluateOption {
	return func(c *EvaluateConfig) { c.Now = t }
}

// WithStalenessDays overrides the 90-day default staleness threshold.
func WithStalenessDays(d int) EvaluateOption {
	return func(c *EvaluateConfig) { c.StalenessDays = d }
}

// ---------------------------------------------------------------------------
// Per-drug rule extraction (carried over from task 8's engine)
// ---------------------------------------------------------------------------

// SourcesByDrug is the per-drug view that the engine consumes.  It is
// the row-shaped extraction of model.SourcesResult, indexed by source
// order (national, provincial, hospital_formulary, antibiotic).  An
// entry is "missing" when SourcesResult.Missing contains the source
// OR when the per-source map has no entry for DrugCode.
//
// The struct is built once per Evaluate call from model.SourcesResult
// (see NewSourcesByDrug).  Storing it as a value rather than the
// SourcesResult itself keeps the engine free of any per-source lookup
// boilerplate in the hot path.
type SourcesByDrug struct {
	National          model.Rule
	Provincial        model.Rule
	HospitalFormulary model.Rule
	Antibiotic        model.Rule
	Missing           []model.RuleSource
}

// NewSourcesByDrug extracts the per-drug rule set from sources.  The
// drugCode is the lookup key into each source's map.  Sources flagged
// in sources.Missing (i.e. intentionally not configured) are surfaced
// as missing even if a rule with the same code happens to be present
// in another source's map — that matches the documented behaviour in
// research.md §失败模式与降级: 缺源 + 关键字段缺失 是两件事，前者
// 升级风险等级、后者升级裁决路径。
func NewSourcesByDrug(drugCode model.DrugCode, sources model.SourcesResult) SourcesByDrug {
	sbd := SourcesByDrug{
		National:          sources.National[drugCode],
		Provincial:        sources.Provincial[drugCode],
		HospitalFormulary: sources.HospitalFormulary[drugCode],
		Antibiotic:        sources.Antibiotic[drugCode],
	}

	checkMissing := func(src model.RuleSource, rule model.Rule) bool {
		for _, m := range sources.Missing {
			if m == src {
				return true
			}
		}
		return rule.DrugCode == ""
	}

	if checkMissing(model.SourceNational, sbd.National) {
		sbd.Missing = append(sbd.Missing, model.SourceNational)
	}
	if checkMissing(model.SourceProvincial, sbd.Provincial) {
		sbd.Missing = append(sbd.Missing, model.SourceProvincial)
	}
	if checkMissing(model.SourceHospitalFormulary, sbd.HospitalFormulary) {
		sbd.Missing = append(sbd.Missing, model.SourceHospitalFormulary)
	}
	if checkMissing(model.SourceAntibiotic, sbd.Antibiotic) {
		sbd.Missing = append(sbd.Missing, model.SourceAntibiotic)
	}
	return sbd
}

// ToRuleArray converts the per-drug view into the length-4 array
// consumed by Decide / EscalationPolicy / DecideForPath.  The slot
// order matches the canonical source order (national, provincial,
// hospital_formulary, antibiotic).
func (s SourcesByDrug) ToRuleArray() [4]NormalizedRule {
	var warnings []string
	norm := func(r model.Rule) NormalizedRule {
		if r.DrugCode == "" {
			return NormalizedRule{Source: r.Source}
		}
		return NormalizeRule(r, &warnings)
	}
	return [4]NormalizedRule{
		norm(s.National),
		norm(s.Provincial),
		norm(s.HospitalFormulary),
		norm(s.Antibiotic),
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// collectLimitFailures runs the three limit-check modules (hospital level,
// indication, specialty) and aggregates failures into a single slice.
// Used by paths.go's DecideForPath to render rich reason_zh templates.
func collectLimitFailures(rules [4]NormalizedRule, ctx model.Context, tags *IndicationTagTable, hierarchy *DeptHierarchy) []limitFailure {
	var failures []limitFailure
	for _, r := range rules {
		if r.DrugCode == "" {
			continue
		}
		// Hospital level cascade (task 18).
		if r.HospitalLevel != nil {
			sat, reason, _ := HospitalLevelCascade(HospitalLevel(ctx.PatientLevel), HospitalLevel(*r.HospitalLevel))
			if !sat {
				failures = append(failures, limitFailure{
					Source: r.Source,
					Limit:  "hospital_level",
					Reason: reason,
				})
			}
		}
		// Indication match (task 16).
		if len(r.IndicationLimit) > 0 {
			match := IndicationMatch(ctx.Indication, r.IndicationLimit, tags)
			if match.Type == MatchNone {
				reason := "病案诊断未覆盖"
				if len(match.MissingIndications) > 0 {
					reason = "病案诊断未覆盖:" + strings.Join(match.MissingIndications, "/")
				}
				failures = append(failures, limitFailure{
					Source: r.Source,
					Limit:  "indication",
					Reason: truncateForLength(reason, 32),
				})
			}
		}
		// Specialty resolve (task 17).
		if len(r.SpecialtyLimit) > 0 {
			res := SpecialtyResolve(ctx.Dept, r.SpecialtyLimit, hierarchy)
			if !res.Matched {
				failures = append(failures, limitFailure{
					Source: r.Source,
					Limit:  "specialty",
					Reason: res.Reason,
				})
			}
		}
	}
	return failures
}

// presentRules filters out stub rules (empty DrugCode) and returns only
// the rules that have actual data — used by both conflict detection
// and source_field_trace enrichment.
func presentRules(rules [4]NormalizedRule) []NormalizedRule {
	out := make([]NormalizedRule, 0, 4)
	for _, r := range rules {
		if r.DrugCode != "" {
			out = append(out, r)
		}
	}
	return out
}

// detectConflictForEngine wraps Conflicts() and ConflictDetail() so the
// engine can produce a (ConflictKind, detail) pair in one call.  Returns
// (ConflictNone, "") when no critical conflicts are present.
func detectConflictForEngine(present []NormalizedRule, ctx model.Context) (ConflictKind, string) {
	if len(present) < 2 {
		return ConflictNone, ""
	}
	// Use Decide's built-in detector first (state-machine aware).
	kind, detail := detectConflict(present, ctx)
	if kind != ConflictNone {
		return kind, detail
	}
	// Fall back to Conflicts() to catch per-field pairwise conflicts
	// the state machine may have missed (e.g. reimbursement_class).
	pairwise := Conflicts(present)
	for _, c := range pairwise {
		if !c.IsCritical {
			continue
		}
		detail = fmt.Sprintf("%s.%s=%s vs %s.%s=%s",
			c.SourceA, c.Field, c.ValueA, c.SourceB, c.Field, c.ValueB)
		switch c.Field {
		case FieldIndicationLimit:
			return ConflictCaiKou, detail
		default:
			return ConflictReimburseClass, detail
		}
	}
	return ConflictNone, ""
}

// strictestSourceOf picks the canonical "main driver" of the cascade —
// the highest-priority source that has a non-empty rule for this drug.
// Mirrors cascadePriority()'s internal logic so the reason template
// can name it ("主裁决源=…").
func strictestSourceOf(present []NormalizedRule) model.RuleSource {
	for _, src := range model.AllRuleSources() {
		for _, r := range present {
			if r.Source == src {
				return src
			}
		}
	}
	return ""
}

// applyStalenessNudge elevates RiskNone → RiskYellow when any present
// rule is stale and the rest of the cascade has produced a clean
// (RiskNone) path.  Already-elevated risks are left untouched.
func applyStalenessNudge(rules [4]NormalizedRule, base model.RiskLevel, now time.Time, thresholdDays int) model.RiskLevel {
	if base != model.RiskNone {
		return base
	}
	for _, r := range rules {
		if r.DrugCode == "" {
			continue
		}
		rep := StalenessCheck(model.Rule{
			Source:   r.Source,
			DrugCode: r.DrugCode,
			Version:  r.Version,
		}, now, thresholdDays)
		if rep.RecommendedAction == ActionRefresh {
			return model.RiskYellow
		}
	}
	return base
}

// higherRisk returns the higher of two risk levels, ordered as
// none < yellow < red.
func higherRisk(a, b model.RiskLevel) model.RiskLevel {
	rank := func(r model.RiskLevel) int {
		switch r {
		case model.RiskNone:
			return 0
		case model.RiskYellow:
			return 1
		case model.RiskRed:
			return 2
		}
		return 0
	}
	if rank(a) >= rank(b) {
		return a
	}
	return b
}

// isEscalationReason reports whether a reason_zh string was rewritten
// by EscalationPolicy (contains escalation-specific annotations).
func isEscalationReason(s string) bool {
	return strings.Contains(s, "缺源") ||
		strings.Contains(s, "缺失") ||
		strings.Contains(s, "仅剩") ||
		strings.Contains(s, "降级")
}

// enrichedSourceFieldTrace builds the full 4-source lineage with
// IsCritical marks for the JSONL trace (task 10) and the evidence
// package (task 35).  Fields:
//
//	reimburse_class        → IsCritical=true (报销类别是核心)
//	hospital_level         → IsCritical=true (限医院级别是关键)
//	indication_limit       → IsCritical=true (限适应症是关键)
//	specialty_limit        → IsCritical=true (限专科是关键)
//	antibiotic_class       → IsCritical=false (政策同步)
//
// Missing sources (DrugCode="" stub) are skipped; for each missing
// source we still emit a single "missing" pseudo-row so the audit trail
// shows what's absent without violating the 5-field schema.
func enrichedSourceFieldTrace(rules [4]NormalizedRule, present []NormalizedRule, failures []limitFailure, conflictDetail string) []model.SourceFieldTrace {
	out := make([]model.SourceFieldTrace, 0, 4*5)
	for _, r := range rules {
		if r.DrugCode == "" {
			// Stub source — emit a single pseudo-row so the audit
			// trail records the absence explicitly.
			out = append(out, model.SourceFieldTrace{
				Source:    r.Source,
				Field:     "_missing",
				Value:     "",
				Version:   r.Version,
				IsCritical: false,
			})
			continue
		}
		// reimburse_class (always present).
		out = append(out, model.SourceFieldTrace{
			Source:    r.Source,
			Field:     "reimburse_class",
			Value:     string(r.ReimburseClass),
			Version:   r.Version,
			IsCritical: true,
		})
		// hospital_level (may be nil — emit absent row).
		if r.HospitalLevel != nil {
			out = append(out, model.SourceFieldTrace{
				Source:    r.Source,
				Field:     "hospital_level",
				Value:     string(*r.HospitalLevel),
				Version:   r.Version,
				IsCritical: true,
			})
		} else {
			out = append(out, model.SourceFieldTrace{
				Source:    r.Source,
				Field:     "hospital_level",
				Value:     "",
				Version:   r.Version,
				IsCritical: false,
			})
		}
		// indication_limit (may be empty slice).
		if len(r.IndicationLimit) > 0 {
			out = append(out, model.SourceFieldTrace{
				Source:    r.Source,
				Field:     "indication_limit",
				Value:     strings.Join(r.IndicationLimit, " | "),
				Version:   r.Version,
				IsCritical: true,
			})
		} else {
			out = append(out, model.SourceFieldTrace{
				Source:    r.Source,
				Field:     "indication_limit",
				Value:     "",
				Version:   r.Version,
				IsCritical: false,
			})
		}
		// specialty_limit (may be empty slice).
		if len(r.SpecialtyLimit) > 0 {
			out = append(out, model.SourceFieldTrace{
				Source:    r.Source,
				Field:     "specialty_limit",
				Value:     strings.Join(r.SpecialtyLimit, " | "),
				Version:   r.Version,
				IsCritical: true,
			})
		} else {
			out = append(out, model.SourceFieldTrace{
				Source:    r.Source,
				Field:     "specialty_limit",
				Value:     "",
				Version:   r.Version,
				IsCritical: false,
			})
		}
		// antibiotic_class (may be nil).
		if r.AntibioticClass != nil {
			out = append(out, model.SourceFieldTrace{
				Source:    r.Source,
				Field:     "antibiotic_class",
				Value:     string(*r.AntibioticClass),
				Version:   r.Version,
				IsCritical: false,
			})
		}
	}
	// Optionally append a conflict-detail pseudo-row when present so
	// the audit JSON can be read standalone.
	if conflictDetail != "" {
		out = append(out, model.SourceFieldTrace{
			Source:    "_conflict_detail",
			Field:     "conflict",
			Value:     conflictDetail,
			Version:   "",
			IsCritical: true,
		})
	}
	return out
}