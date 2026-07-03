// Package config loads, validates and exposes the multi-source-dispenser
// configuration file (config.yaml).
//
// The loader is intentionally strict: missing required fields (priority tuple,
// at least one source path) produce typed errors that surface to the CLI with a
// non-zero exit code (task 36).  Optional switches default to safe values so a
// minimal config.example.yaml works out of the box.
package config

import (
	"errors"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"multi-source-dispenser-explain/internal/model"
)

// Sentinel errors returned by Load + Validate.  Callers can use errors.Is to
// distinguish config-shape problems (priority missing, source path missing)
// from I/O problems (file not readable).
var (
	ErrPriorityTupleMissing = errors.New("priority tuple missing or empty")
	ErrPriorityTupleOrder    = errors.New("priority tuple must contain exactly the four supported sources in canonical order: national, provincial, hospital_formulary, antibiotic")
	ErrNoSourceProvided      = errors.New("at least one rule source path is required")
	ErrSourcePathMissing     = errors.New("rule source path is empty")
	ErrSM3Invalid            = errors.New("sm3_enabled must be a boolean")
	ErrLogLevelInvalid       = errors.New("log_level must be one of: debug, info, warn, error")
	ErrFileUnreadable        = errors.New("config file unreadable")
)

// Config is the root structure of config.yaml.
type Config struct {
	Sources          Sources          `yaml:"sources"           json:"sources"`
	Priority         Priority         `yaml:"priority"          json:"priority"`
	FallbackOnMissing bool            `yaml:"fallback_on_missing" json:"fallback_on_missing"`
	SM3Enabled       bool             `yaml:"sm3_enabled"       json:"sm3_enabled"`
	LogLevel         string           `yaml:"log_level"         json:"log_level"`
	JSONLog          bool             `yaml:"json_log"          json:"json_log"`
}

// Sources maps each rule source to the path of its YAML file.  All four
// sources are declared even if a particular path is empty — empty paths mean
// "source intentionally omitted" and trigger fallback_on_missing if set.
type Sources struct {
	National          string `yaml:"national"           json:"national"`
	Provincial        string `yaml:"provincial"         json:"provincial"`
	HospitalFormulary string `yaml:"hospital_formulary" json:"hospital_formulary"`
	Antibiotic        string `yaml:"antibiotic"         json:"antibiotic"`
}

// Priority encodes the four-level priority tuple used by the M2 engine
// (task 6 + task 28).  The canonical order is fixed by spec.md:
//
//	医保 > 院内药事 > 抗菌药 > 限制用药
//
// which maps to: national, hospital_formulary, antibiotic, provincial.
type Priority struct {
	Order []model.RuleSource `yaml:"order" json:"order"`
}

// Load reads, parses and validates config.yaml from path.  Returns a populated
// Config or a typed error wrapped with ErrFileUnreadable for I/O issues.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFileUnreadable, err)
	}

	cfg := &Config{}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("yaml parse error: %w", err)
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate enforces the structural rules of the config file.  It is exposed
// separately from Load so tests can construct Config values in memory and
// exercise the validator directly.
func (c *Config) Validate() error {
	if c == nil {
		return errors.New("config is nil")
	}

	// --- sources ---
	provided := 0
	for _, p := range []string{
		c.Sources.National,
		c.Sources.Provincial,
		c.Sources.HospitalFormulary,
		c.Sources.Antibiotic,
	} {
		if p == "" {
			continue
		}
		provided++
	}
	if provided == 0 {
		return ErrNoSourceProvided
	}
	if c.Sources.National == "" &&
		c.Sources.Provincial == "" &&
		c.Sources.HospitalFormulary == "" &&
		c.Sources.Antibiotic == "" {
		// All four fields empty — already covered by provided==0 above, but keep
		// an explicit per-field message for clarity.
		return ErrSourcePathMissing
	}

	// --- priority tuple ---
	if len(c.Priority.Order) == 0 {
		return ErrPriorityTupleMissing
	}
	want := []model.RuleSource{
		model.SourceNational,
		model.SourceHospitalFormulary,
		model.SourceAntibiotic,
		model.SourceProvincial,
	}
	if len(c.Priority.Order) != len(want) {
		return fmt.Errorf("%w: got %d entries, want %d",
			ErrPriorityTupleOrder, len(c.Priority.Order), len(want))
	}
	for i, src := range c.Priority.Order {
		if !model.IsValidRuleSource(src) {
			return fmt.Errorf("%w: entry %d = %q is not a valid RuleSource",
				ErrPriorityTupleOrder, i, src)
		}
		if src != want[i] {
			return fmt.Errorf("%w: position %d = %q, want %q",
				ErrPriorityTupleOrder, i, src, want[i])
		}
	}

	// --- log_level ---
	if c.LogLevel != "" {
		switch c.LogLevel {
		case "debug", "info", "warn", "error":
		default:
			return ErrLogLevelInvalid
		}
	}

	return nil
}

// PriorityIndex returns the position of the given source within the priority
// tuple.  Lower index = higher precedence.  Returns -1 if the source is not in
// the tuple (which Validate guarantees cannot happen for valid configs).
func (c *Config) PriorityIndex(src model.RuleSource) int {
	for i, s := range c.Priority.Order {
		if s == src {
			return i
		}
	}
	return -1
}

// MissingSources returns the subset of the four canonical sources whose path
// field is empty.  Callers can use it to drive the fallback strategy in
// task 7 / task 21.
func (c *Config) MissingSources() []model.RuleSource {
	var missing []model.RuleSource
	if c.Sources.National == "" {
		missing = append(missing, model.SourceNational)
	}
	if c.Sources.Provincial == "" {
		missing = append(missing, model.SourceProvincial)
	}
	if c.Sources.HospitalFormulary == "" {
		missing = append(missing, model.SourceHospitalFormulary)
	}
	if c.Sources.Antibiotic == "" {
		missing = append(missing, model.SourceAntibiotic)
	}
	return missing
}