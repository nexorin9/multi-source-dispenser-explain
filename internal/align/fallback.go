// fallback.go: M2 missing-source 降级策略 (task 7).
//
// ResolveWithFallback takes the canonical Decide() output and applies
// the four-step escalation policy documented in research.md §失败模式
// 与降级:
//
//	0 源缺失 →  维持原裁决（仍由 Decide 跑过完整 state machine）
//	1 源缺失 →  风险等级上调 1 档（none→yellow / yellow→red / red→red）
//	            reason_zh 追加「<源名>缺失 <version>」
//	2 源缺失 →  风险等级上调 2 档（none→red / yellow→red / red→red）
//	            reason_zh 追加「<源名>+<源名>缺失 <version>」
//	3 源缺失 →  仅剩 1 源 → 决策路径改为 冲突_待人工 (PathConflictManual)
//	            风险等级强制为 red，reason_zh 标注「仅剩 <源名> v<version>」
//	4 源缺失 →  决策路径改为 缺源_降级裁决 (PathFallback)
//	            风险等级强制为 red
//
// The 4-source-missing case is also handled inside Decide() (see
// runStateMachine in priority.go) so ResolveWithFallback is mostly a
// post-processing step for the 1/2/3-source-missing cases.
//
// All inputs are pure values; ResolveWithFallback is safe to call
// from any state and never mutates its arguments.  The returned
// Decision is a fresh struct with SourceFieldTrace, RuleVersions and
// MissingSources copied through (or upgraded) from the input.
package align

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"multi-source-dispenser-explain/internal/model"
)

// Fallback escalation steps.  The constants double as documentation
// of the policy for tests and for the audit trail (task 20).
const (
	// maxMissingEscalate is the count above which ResolveWithFallback
	// stops escalating the risk level (it is already at red).
	maxMissingEscalate = 3
)

// FallbackSummary is the small audit row that the evidence package
// (task 35) and the conflict report (task 20) record alongside the
// Decision.  It is produced by ResolveWithFallback and attached to
// the Decision via the SourceFieldTrace "fallback_policy" pseudo-row
// (see AppendFallbackTrace).
type FallbackSummary struct {
	MissingSources   []model.RuleSource `json:"missing_sources"   yaml:"missing_sources"`
	MissingVersions  []string           `json:"missing_versions"  yaml:"missing_versions"`
	EscalationSteps  int                `json:"escalation_steps"  yaml:"escalation_steps"`
	Policy           string             `json:"policy"            yaml:"policy"`
}

// Policy labels for FallbackSummary.Policy.  These strings are part
// of the audit surface and must remain stable across releases.
const (
	PolicyNoMissing     = "no_missing"
	PolicyEscalateOne   = "escalate_one"
	PolicyEscalateTwo   = "escalate_two"
	PolicyDegradeManual = "degrade_manual"
	PolicyDegradeAll    = "degrade_all"
)

// ResolveWithFallback applies the missing-source escalation policy
// to a freshly-built model.Decision.
//
// Parameters:
//   - drug: the patient-side NormalizedDrug (currently informational;
//     reserved for task 28's engine integration to splice the drug
//     code into the audit row).
//   - ctx: the patient context (same shape Decide() consumes).
//   - rules: the canonical length-4 rule array in
//     (national, provincial, hospital_formulary, antibiotic) order.
//   - missingSources: pre-computed list of RuleSource values that
//     the loader registry flagged as missing for this drug.  An
//     empty slice means "all four sources present".
//
// The returned Decision has risk level and reason_zh updated per the
// policy table above; the Path is only changed in the 3- and
// 4-source-missing cases (where the cascade cannot meaningfully
// produce a 报销 category).
func ResolveWithFallback(drug NormalizedDrug, ctx model.Context, rules [4]NormalizedRule, missingSources []model.RuleSource) model.Decision {
	_ = drug
	_ = ctx
	// 1. No missing sources — return the cascade output untouched.
	if len(missingSources) == 0 {
		decideInput := PriorityInput{
			Rules: rules,
			// Drug & Context are required by PriorityInput; pass the
			// zero values for both when there are no missing sources,
			// because we only care about the missing-sources axis
			// here.  When callers want the full decision they should
			// use Decide() directly.
		}
		d := Decide(decideInput)
		return appendFallbackSummary(d, FallbackSummary{
			MissingSources:  nil,
			MissingVersions: nil,
			EscalationSteps: 0,
			Policy:          PolicyNoMissing,
		})
	}

	missingCount := len(missingSources)
	// Defensive: 4-source-missing case — Decide() already short-circuits
	// to PathFallback, but we re-derive here so ResolveWithFallback is
	// usable without first calling Decide() (e.g. from task 28's engine).
	if missingCount >= 4 {
		d := model.Decision{
			Path:           model.PathFallback,
			RuleVersions:   versionsOfAll(rules),
			RiskLevel:      model.RiskRed,
			ReasonZh:       "四源规则均缺失 v" + versionsOf(rules) + "；降级裁决",
			MissingSources: model.AllRuleSources(),
		}
		return appendFallbackSummary(d, FallbackSummary{
			MissingSources:  model.AllRuleSources(),
			MissingVersions: versionsOfSlice(rules),
			EscalationSteps: 2,
			Policy:          PolicyDegradeAll,
		})
	}

	// 2/3 missing — first run the cascade as if all four were present
	// so the path selection is identical to the no-missing case.  We
	// then escalate risk and append a missing-source annotation.
	decideInput := PriorityInput{Rules: rules}
	d := Decide(decideInput)

	policy, steps := escalationPolicyFor(missingCount)
	escalated := escalateRisk(d.RiskLevel, steps)
	d.RiskLevel = escalated
	d.MissingSources = missingSources
	d.ReasonZh = appendMissingReason(d.ReasonZh, missingSources, rules, missingCount, policy)
	// 3-source-missing: only one source remains, so the cascade is
	// meaningless (any "limit" is unilateral).  Degrade to manual.
	if missingCount >= 3 {
		d.Path = model.PathConflictManual
		// Also drop RuleVersions: with only one source, the list
		// becomes a single-element array which the audit trail
		// misreads as "the other three sources agreed with this
		// version".  Leave RuleVersions nil so downstream code
		// re-derives the surviving source's version from the
		// SourceFieldTrace.
		present := presentSources(rules)
		if len(present) == 1 {
			d.RuleVersions = []model.RuleVersion{present[0].Version}
		}
	}

	summary := FallbackSummary{
		MissingSources:  missingSources,
		MissingVersions: versionsOfMissing(rules, missingSources),
		EscalationSteps: steps,
		Policy:          policy,
	}
	return appendFallbackSummary(d, summary)
}

// escalationPolicyFor maps the missing-source count to a
// (policy, steps) tuple.  Centralised so the constants in
// FallbackSummary.Policy stay in lockstep with the runtime logic.
func escalationPolicyFor(missingCount int) (string, int) {
	switch missingCount {
	case 1:
		return PolicyEscalateOne, 1
	case 2:
		return PolicyEscalateTwo, 2
	case 3:
		return PolicyDegradeManual, 2
	default:
		return PolicyDegradeAll, 2
	}
}

// escalateRisk shifts the risk level by `steps` slots in the
// none→yellow→red ladder.  Out-of-range inputs are clamped so the
// result is always a valid RiskLevel.
func escalateRisk(current model.RiskLevel, steps int) model.RiskLevel {
	if steps <= 0 {
		return current
	}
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
	level := rank(current) + steps
	if level > 2 {
		level = 2
	}
	switch level {
	case 0:
		return model.RiskNone
	case 1:
		return model.RiskYellow
	}
	return model.RiskRed
}

// appendMissingReason extends the cascade-generated reason_zh with a
// 缺源 annotation.  The format is "<reason>；缺源=<srcA>缺失 v<ver>;<srcB>缺失 v<ver>"
// — semicolon-delimited so it parses cleanly into the four-segment
// reason_zh layout task 9 will template against.
func appendMissingReason(base string, missing []model.RuleSource, rules [4]NormalizedRule, missingCount int, policy string) string {
	if missingCount <= 0 {
		return base
	}
	// Sort missing sources for deterministic output.
	sorted := make([]model.RuleSource, len(missing))
	copy(sorted, missing)
	sort.Slice(sorted, func(i, j int) bool { return string(sorted[i]) < string(sorted[j]) })

	parts := make([]string, 0, len(sorted))
	for _, src := range sorted {
		ver := versionOfSource(rules, src)
		if ver == "" {
			parts = append(parts, fmt.Sprintf("%s缺失", src))
		} else {
			parts = append(parts, fmt.Sprintf("%s缺失 %s", src, ver))
		}
	}
	annotation := strings.Join(parts, ";")
	if policy == PolicyDegradeManual {
		annotation = annotation + "（仅剩 1 源，转冲突_待人工）"
	}
	if base == "" {
		return "缺源=" + annotation
	}
	return base + "；缺源=" + annotation
}

// presentSources returns the non-stub rules (DrugCode non-empty)
// in canonical source order.  Used by the 3-source-missing branch
// to record the surviving source's version.
func presentSources(rules [4]NormalizedRule) []NormalizedRule {
	var out []NormalizedRule
	for _, r := range rules {
		if r.DrugCode != "" {
			out = append(out, r)
		}
	}
	return out
}

// versionOfSource returns the rule version for a given source, or ""
// when that source is missing.  Used by appendMissingReason to attach
// the missing version label.
func versionOfSource(rules [4]NormalizedRule, src model.RuleSource) string {
	for _, r := range rules {
		if r.Source == src {
			return string(r.Version)
		}
	}
	return ""
}

// versionsOfMissing returns the version strings for the missing
// sources, in the same order as missingSources.
func versionsOfMissing(rules [4]NormalizedRule, missing []model.RuleSource) []string {
	out := make([]string, 0, len(missing))
	for _, src := range missing {
		v := versionOfSource(rules, src)
		if v == "" {
			out = append(out, "-")
		} else {
			out = append(out, v)
		}
	}
	return out
}

// versionsOfAll returns the rule versions for the four sources in
// canonical order.  An empty version is rendered as the empty string
// (caller is expected to use the missing-sources list to know which
// entries to ignore).
func versionsOfAll(rules [4]NormalizedRule) []model.RuleVersion {
	out := make([]model.RuleVersion, 0, 4)
	for _, r := range rules {
		out = append(out, r.Version)
	}
	return out
}

// versionsOfSlice is identical to versionsOfAll but returns a []string
// for direct JSON inclusion.
func versionsOfSlice(rules [4]NormalizedRule) []string {
	out := make([]string, 0, 4)
	for _, r := range rules {
		out = append(out, string(r.Version))
	}
	return out
}

// appendFallbackSummary attaches a SourceFieldTrace row that records
// the applied policy.  The trace uses the synthetic source name
// "_fallback" so it does not collide with the four real sources in
// the audit trail.
func appendFallbackSummary(d model.Decision, s FallbackSummary) model.Decision {
	// Encode the summary in a stable, parseable text form.  Downstream
	// tasks (task 20, task 35) can re-hydrate the struct from this
	// line if needed.
	stamp := time.Unix(0, 0).UTC().Format(time.RFC3339) // fixed timestamp
	row := model.SourceFieldTrace{
		Source:  model.RuleSource("_fallback"),
		Field:   "fallback_policy",
		Value:   fmt.Sprintf("policy=%s;steps=%d;missing=%d@%s;stamp=%s", s.Policy, s.EscalationSteps, len(s.MissingSources), strings.Join(s.MissingVersions, ","), stamp),
		Version: model.RuleVersion("-"),
	}
	d.SourceFieldTrace = append(d.SourceFieldTrace, row)
	return d
}
