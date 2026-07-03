// Package model defines the v1 data contracts for multi-source-dispenser-explain.
//
// All identifier fields use <EXAMPLE_*> placeholders to avoid simulating real
// clinical identifiers (反拟真).  Every struct carries both json and yaml tags so
// that the same shapes can be exchanged on the wire and stored in YAML config
// files without conversion.
package model

import "time"

// RuleSource enumerates the four upstream rule registries we align against.
//
// The set is closed; new sources must extend this enum and the priority tuple
// declared in config.example.yaml.
type RuleSource string

const (
	SourceNational         RuleSource = "national"
	SourceProvincial       RuleSource = "provincial"
	SourceHospitalFormulary RuleSource = "hospital_formulary"
	SourceAntibiotic       RuleSource = "antibiotic"
)

// AllRuleSources returns the four supported sources in canonical order
// (used by tests, CLI flags and the loader registry).
func AllRuleSources() []RuleSource {
	return []RuleSource{
		SourceNational,
		SourceProvincial,
		SourceHospitalFormulary,
		SourceAntibiotic,
	}
}

// IsValidRuleSource reports whether s is one of the four supported sources.
func IsValidRuleSource(s RuleSource) bool {
	switch s {
	case SourceNational, SourceProvincial, SourceHospitalFormulary, SourceAntibiotic:
		return true
	}
	return false
}

// ReimburseClass is the canonical 甲/乙/自费 classification that drives the
// front-line 报销 explanation.
type ReimburseClass string

const (
	ClassJia   ReimburseClass = "甲类"
	ClassYi    ReimburseClass = "乙类"
	ClassZiFei ReimburseClass = "自费"
)

// IsValidReimburseClass reports whether c is one of the three enum values.
func IsValidReimburseClass(c ReimburseClass) bool {
	switch c {
	case ClassJia, ClassYi, ClassZiFei:
		return true
	}
	return false
}

// HospitalLevelLimit is the cascade enum used by the alignment engine
// (task 18): 三级 > 二级及以上 > 二级 > 不限.
type HospitalLevelLimit string

const (
	LevelSanJi          HospitalLevelLimit = "三级"
	LevelErJi及以上        HospitalLevelLimit = "二级及以上"
	LevelErJi            HospitalLevelLimit = "二级"
	LevelBuXian         HospitalLevelLimit = "不限"
)

// IsValidHospitalLevelLimit reports whether l is one of the four enum values.
func IsValidHospitalLevelLimit(l HospitalLevelLimit) bool {
	switch l {
	case LevelSanJi, LevelErJi及以上, LevelErJi, LevelBuXian:
		return true
	}
	return false
}

// AntibioticClass mirrors the national 抗菌药物分级 enum.
type AntibioticClass string

const (
	AntibioticNonRestricted AntibioticClass = "非限制"
	AntibioticRestricted    AntibioticClass = "限制"
	AntibioticSpecialUse    AntibioticClass = "特殊使用"
	AntibioticNotApplicable AntibioticClass = "不适用"
)

// IsValidAntibioticClass reports whether a is one of the four enum values.
func IsValidAntibioticClass(a AntibioticClass) bool {
	switch a {
	case AntibioticNonRestricted, AntibioticRestricted, AntibioticSpecialUse, AntibioticNotApplicable:
		return true
	}
	return false
}

// DrugCode is the canonical internal/external identifier for a drug entry.
// Both 国家码 and 院内码 are stored verbatim; alignment normalises between them
// in the M2 deep-dive (task 15).  Examples use <EXAMPLE_DRUG_*> placeholders.
type DrugCode string

// DrugName is a placeholder string; deliberately non-identifying.
type DrugName string

// Rule is the unified cross-source rule shape that every loader emits.
//
// Fields are pointers / slices so that "not provided" is distinguishable from
// "explicitly empty" — important when computing conflict reports (task 7).
type Rule struct {
	Source            RuleSource           `json:"source"             yaml:"source"`
	DrugCode          DrugCode             `json:"drug_code"          yaml:"drug_code"`
	DrugName          DrugName             `json:"drug_name"          yaml:"drug_name"`
	ReimburseClass    ReimburseClass       `json:"reimburse_class"    yaml:"reimburse_class"`
	HospitalLevel     *HospitalLevelLimit  `json:"hospital_level,omitempty" yaml:"hospital_level,omitempty"`
	IndicationLimit   []string             `json:"indication_limit,omitempty" yaml:"indication_limit,omitempty"`
	SpecialtyLimit    []string             `json:"specialty_limit,omitempty"  yaml:"specialty_limit,omitempty"`
	AntibioticClass   *AntibioticClass     `json:"antibiotic_class,omitempty" yaml:"antibiotic_class,omitempty"`
	SelfPayRatio      *float64             `json:"self_pay_ratio,omitempty"   yaml:"self_pay_ratio,omitempty"`
	Version           RuleVersion          `json:"version"            yaml:"version"`
	LastUpdated       *time.Time           `json:"last_updated,omitempty" yaml:"last_updated,omitempty"`
}

// RuleVersion is the canonical "source/version" tag, e.g. "provincial/v2024.1".
type RuleVersion string

// RiskLevel drives the M3 红标 colouring: none / yellow / red.
type RiskLevel string

const (
	RiskNone   RiskLevel = "none"
	RiskYellow RiskLevel = "yellow"
	RiskRed    RiskLevel = "red"
)

// IsValidRiskLevel reports whether r is one of the three enum values.
func IsValidRiskLevel(r RiskLevel) bool {
	switch r {
	case RiskNone, RiskYellow, RiskRed:
		return true
	}
	return false
}

// DecisionPath is the closed enum of reimbursement outcomes emitted by the
// alignment engine.  Task 6 ships the original 6; task 23 extends it to 12.
type DecisionPath string

const (
	PathJia              DecisionPath = "甲类"
	PathYi               DecisionPath = "乙类"
	PathYiLimitErJi      DecisionPath = "乙类_限二级以上"
	PathYiLimitIndication DecisionPath = "乙类_限适应症"
	PathYiLimitSpecialty DecisionPath = "乙类_限专科"
	PathZiFeiLimitLevel  DecisionPath = "自费_限医院级别"
	PathZiFeiLimitIndication DecisionPath = "自费_限适应症"
	PathZiFeiLimitSpecialty DecisionPath = "自费_限专科"
	PathConflictCaiKou   DecisionPath = "冲突_口径冲突"
	PathConflictDuoYuan  DecisionPath = "冲突_多源冲突"
	PathConflictManual   DecisionPath = "冲突_待人工"
	PathFallback         DecisionPath = "缺源_降级裁决"
)

// IsValidDecisionPath reports whether p is one of the 12 closed enum values.
func IsValidDecisionPath(p DecisionPath) bool {
	switch p {
	case PathJia, PathYi, PathYiLimitErJi, PathYiLimitIndication, PathYiLimitSpecialty,
		PathZiFeiLimitLevel, PathZiFeiLimitIndication, PathZiFeiLimitSpecialty,
		PathConflictCaiKou, PathConflictDuoYuan, PathConflictManual,
		PathFallback:
		return true
	}
	return false
}

// PatientLevel mirrors HospitalLevelLimit but for the dispensing context
// (三级 / 二级 / 一级) — narrower than the rule-side cascade enum.
type PatientLevel string

const (
	PatientSanJi PatientLevel = "三级"
	PatientErJi  PatientLevel = "二级"
	PatientYiJi  PatientLevel = "一级"
)

// IsValidPatientLevel reports whether p is one of the three patient-level values.
func IsValidPatientLevel(p PatientLevel) bool {
	switch p {
	case PatientSanJi, PatientErJi, PatientYiJi:
		return true
	}
	return false
}

// Context is the patient-side view used by the priority state machine.
// Indication is the parsed diagnoses list; Dept is the 临床科室 name.
type Context struct {
	PatientLevel PatientLevel `json:"patient_level" yaml:"patient_level"`
	Indication   []string     `json:"indication,omitempty" yaml:"indication,omitempty"`
	Dept         string       `json:"dept,omitempty" yaml:"dept,omitempty"`
}

// DispenseRecord is one row of the offline dispense CSV.  No PHI is recorded —
// identifiers are deliberately <EXAMPLE_*> placeholders.
type DispenseRecord struct {
	RecordID     string    `json:"record_id"     yaml:"record_id"`
	PatientID    string    `json:"patient_id"    yaml:"patient_id"`
	DrugCode     DrugCode  `json:"drug_code"     yaml:"drug_code"`
	Quantity     int       `json:"qty"           yaml:"qty"`
	OrderingDept string    `json:"ordering_dept" yaml:"ordering_dept"`
	DispensedAt  time.Time `json:"dispensed_at"  yaml:"dispensed_at"`
	Context      Context   `json:"context"       yaml:"context"`
}

// SourceFieldTrace records one field-level provenance entry — used by the
// 飞检 evidence package and the conflict report (task 20).
type SourceFieldTrace struct {
	Source    RuleSource `json:"source"    yaml:"source"`
	Field     string     `json:"field"     yaml:"field"`
	Value     string     `json:"value"     yaml:"value"`
	Version   RuleVersion `json:"version"  yaml:"version"`
	IsCritical bool      `json:"is_critical,omitempty" yaml:"is_critical,omitempty"`
}

// Decision is the M2 evaluation output (also produced by Evaluate in task 28).
type Decision struct {
	Path             DecisionPath       `json:"path"              yaml:"path"`
	RuleVersions     []RuleVersion      `json:"rule_versions"     yaml:"rule_versions"`
	RiskLevel        RiskLevel          `json:"risk_level"        yaml:"risk_level"`
	ReasonZh         string             `json:"reason_zh"         yaml:"reason_zh"`
	SourceFieldTrace []SourceFieldTrace `json:"source_field_trace" yaml:"source_field_trace"`
	MissingSources   []RuleSource       `json:"missing_sources,omitempty" yaml:"missing_sources,omitempty"`
}

// SourcesResult is the registry output that flows into the M2 engine.
type SourcesResult struct {
	National         map[DrugCode]Rule `json:"national"           yaml:"national"`
	Provincial       map[DrugCode]Rule `json:"provincial"         yaml:"provincial"`
	HospitalFormulary map[DrugCode]Rule `json:"hospital_formulary" yaml:"hospital_formulary"`
	Antibiotic       map[DrugCode]Rule `json:"antibiotic"         yaml:"antibiotic"`
	Missing          []RuleSource      `json:"missing,omitempty"  yaml:"missing,omitempty"`
}