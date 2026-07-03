// Package source implements the four-source rule registry loaders (M1).
//
// Each upstream source (国家医保目录, 省级补充目录, 院内药事目录, 抗菌药分级目录)
// speaks a similar YAML schema but exposes subtle field-shape differences
// (notably antibiotic_class only on the antibiotic source).  The Loader
// interface collapses those differences into the unified model.Rule type
// declared in internal/model, while preserving source-level provenance in
// Rule.Source / Rule.Version so that conflict detection (task 7) and
// evidence packing (task 11) can trace every field back to its origin.
//
// All example data uses <EXAMPLE_*> placeholders — see the 反拟真 discipline
// documented in docs/data_contract.md (task 38).
package source

import (
	"errors"
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"

	"multi-source-dispenser-explain/internal/model"
)

// Sentinel errors returned by Loader implementations and the registry.
// Callers use errors.Is to distinguish missing-source problems from I/O and
// parse problems so that the CLI can emit actionable exit codes (task 36).
var (
	ErrSourceNotProvided  = errors.New("rule source not provided (empty path or missing config entry)")
	ErrSourcePathMissing  = errors.New("rule source file does not exist at the given path")
	ErrSourceYAMLSyntax   = errors.New("rule source YAML parse error")
	ErrSourceMissingField = errors.New("rule source YAML missing required field")
	ErrSourceEmpty        = errors.New("rule source contains zero valid rule entries")
)

// Result is the unified output of a single Loader.  It bundles the parsed
// rules indexed by drug code, the declared rule version, the source's
// last-updated timestamp, and a slice of warning strings the loader may
// emit when individual rows are skipped (e.g. malformed rows are dropped
// rather than aborting the whole load — see task 14's error-propagation
// requirements).
type Result struct {
	Source      model.RuleSource       `json:"source"       yaml:"source"`
	Version     model.RuleVersion      `json:"version"      yaml:"version"`
	LastUpdated *time.Time             `json:"last_updated,omitempty" yaml:"last_updated,omitempty"`
	Rules       map[model.DrugCode]model.Rule `json:"rules"     yaml:"rules"`
	Warnings    []string               `json:"warnings,omitempty" yaml:"warnings,omitempty"`
}

// Loader is the contract every source-specific loader must satisfy.
//
// Implementations must:
//   - return ErrSourceNotProvided when path == ""
//   - return ErrSourcePathMissing when the file at path is absent
//   - return a wrapped ErrSourceYAMLSyntax on YAML parse failures
//   - return ErrSourceEmpty when the YAML loads zero rules
//   - return ErrSourceMissingField with field context on schema gaps
//
// They must not panic on malformed input — every error path is exercised by
// source_loader_test.go (task 4) and the integration test in task 14.
type Loader interface {
	Source() model.RuleSource
	Load(path string) (*Result, error)
}

// rawFile is the on-disk shape shared by all four source YAMLs.  Antibiotic
// source adds the optional AntibioticClass pointer; we accept it on every
// loader and silently ignore it on non-antibiotic sources.
type rawFile struct {
	Version     string             `yaml:"version"`
	LastUpdated string             `yaml:"last_updated"`
	Rules       []rawRule          `yaml:"rules"`
}

type rawRule struct {
	DrugCode        string             `yaml:"drug_code"`
	DrugName        string             `yaml:"drug_name"`
	ReimburseClass  string             `yaml:"reimburse_class"`
	HospitalLevel   string             `yaml:"hospital_level"`
	IndicationLimit []string           `yaml:"indication_limit"`
	SpecialtyLimit  []string           `yaml:"specialty_limit"`
	AntibioticClass string             `yaml:"antibiotic_class"`
	SelfPayRatio    *float64           `yaml:"self_pay_ratio"`
}

// readFile reads path and returns its bytes.  Wraps os.ReadFile with the
// typed errors the registry contract requires.
func readFile(path string) ([]byte, error) {
	if path == "" {
		return nil, ErrSourceNotProvided
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", ErrSourcePathMissing, path)
		}
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}

// parseFile unmarshals the YAML bytes into a rawFile.  Parse failures are
// wrapped with ErrSourceYAMLSyntax so callers can errors.Is on it.
func parseFile(data []byte) (*rawFile, error) {
	var rf rawFile
	if err := yaml.Unmarshal(data, &rf); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSourceYAMLSyntax, err)
	}
	return &rf, nil
}

// finalize converts a rawFile into a Result bound to the given source.
// It normalises version strings (strips leading 'v'), validates the
// required fields, and returns ErrSourceMissingField with the field name
// when an entry cannot be converted.  last_updated is parsed as RFC3339
// when present; an unparseable timestamp yields a warning rather than an
// error so that a missing date doesn't block the whole load.
func finalize(src model.RuleSource, rf *rawFile) (*Result, error) {
	if len(rf.Rules) == 0 {
		return nil, fmt.Errorf("%w: source %s", ErrSourceEmpty, src)
	}

	res := &Result{
		Source:  src,
		Version: normalizeVersion(rf.Version),
		Rules:   make(map[model.DrugCode]model.Rule, len(rf.Rules)),
	}

	if rf.LastUpdated != "" {
		if t, err := time.Parse(time.RFC3339, rf.LastUpdated); err == nil {
			res.LastUpdated = &t
		} else {
			res.Warnings = append(res.Warnings,
				fmt.Sprintf("last_updated %q could not be parsed as RFC3339; ignored", rf.LastUpdated))
		}
	}

	for i, r := range rf.Rules {
		if r.DrugCode == "" {
			return nil, fmt.Errorf("%w: rules[%d].drug_code", ErrSourceMissingField, i)
		}
		if r.DrugName == "" {
			return nil, fmt.Errorf("%w: rules[%d].drug_name", ErrSourceMissingField, i)
		}
		if r.ReimburseClass == "" {
			return nil, fmt.Errorf("%w: rules[%d].reimburse_class", ErrSourceMissingField, i)
		}
		if !model.IsValidReimburseClass(model.ReimburseClass(r.ReimburseClass)) {
			return nil, fmt.Errorf("%w: rules[%d].reimburse_class=%q invalid",
				ErrSourceMissingField, i, r.ReimburseClass)
		}

		rule := model.Rule{
			Source:         src,
			DrugCode:       model.DrugCode(r.DrugCode),
			DrugName:       model.DrugName(r.DrugName),
			ReimburseClass: model.ReimburseClass(r.ReimburseClass),
			IndicationLimit: cloneStrings(r.IndicationLimit),
			SpecialtyLimit:  cloneStrings(r.SpecialtyLimit),
			SelfPayRatio:    r.SelfPayRatio,
			Version:         res.Version,
			LastUpdated:     res.LastUpdated,
		}
		if r.HospitalLevel != "" {
			hl := model.HospitalLevelLimit(r.HospitalLevel)
			if !model.IsValidHospitalLevelLimit(hl) {
				return nil, fmt.Errorf("%w: rules[%d].hospital_level=%q invalid",
					ErrSourceMissingField, i, r.HospitalLevel)
			}
			rule.HospitalLevel = &hl
		}
		if r.AntibioticClass != "" {
			ac := model.AntibioticClass(r.AntibioticClass)
			if !model.IsValidAntibioticClass(ac) {
				return nil, fmt.Errorf("%w: rules[%d].antibiotic_class=%q invalid",
					ErrSourceMissingField, i, r.AntibioticClass)
			}
			rule.AntibioticClass = &ac
		}
		// Duplicate drug_code within a single source is a hard error — the
		// engine cannot decide which version to use.  This catches authoring
		// mistakes in the source YAMLs early.
		if _, dup := res.Rules[rule.DrugCode]; dup {
			return nil, fmt.Errorf("%w: rules[%d] drug_code %q duplicated within source %s",
				ErrSourceMissingField, i, r.DrugCode, src)
		}
		res.Rules[rule.DrugCode] = rule
	}
	return res, nil
}

// normalizeVersion strips a leading 'v' (e.g. "v2024.1" → "2024.1") so that
// downstream comparisons (task 19's SnapshotDiff, task 30's baseline
// RuleVersionMismatch) are case- and prefix-stable.
func normalizeVersion(v string) model.RuleVersion {
	if len(v) > 0 && (v[0] == 'v' || v[0] == 'V') {
		return model.RuleVersion(v[1:])
	}
	return model.RuleVersion(v)
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}
