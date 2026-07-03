package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"multi-source-dispenser-explain/internal/model"
)

// writeTempConfig drops a YAML file with the given body into a tmpdir and
// returns its path.
func writeTempConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	return p
}

const validYAML = `
sources:
  national:            ./samples/rules_national.yaml
  provincial:          ./samples/rules_provincial.yaml
  hospital_formulary:  ./samples/rules_hospital_formulary.yaml
  antibiotic:          ./samples/rules_antibiotic.yaml
priority:
  order:
    - national
    - hospital_formulary
    - antibiotic
    - provincial
fallback_on_missing: true
sm3_enabled: true
log_level: info
json_log: false
`

// TestLoad_Complete covers the happy path: every field populated, every
// validator accepts, MissingSources is empty.
func TestLoad_Complete(t *testing.T) {
	path := writeTempConfig(t, validYAML)
	cfg, err := Load(path)
	require.NoError(t, err)
	require.NotNil(t, cfg)

	assert.Equal(t, "./samples/rules_national.yaml", cfg.Sources.National)
	assert.Equal(t, "./samples/rules_provincial.yaml", cfg.Sources.Provincial)
	assert.Equal(t, "./samples/rules_hospital_formulary.yaml", cfg.Sources.HospitalFormulary)
	assert.Equal(t, "./samples/rules_antibiotic.yaml", cfg.Sources.Antibiotic)

	assert.True(t, cfg.FallbackOnMissing)
	assert.True(t, cfg.SM3Enabled)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.False(t, cfg.JSONLog)

	require.Len(t, cfg.Priority.Order, 4)
	assert.Equal(t, model.SourceNational, cfg.Priority.Order[0])
	assert.Equal(t, model.SourceHospitalFormulary, cfg.Priority.Order[1])
	assert.Equal(t, model.SourceAntibiotic, cfg.Priority.Order[2])
	assert.Equal(t, model.SourceProvincial, cfg.Priority.Order[3])

	assert.Empty(t, cfg.MissingSources())
}

// TestLoad_MissingSource covers a config where only three of four sources are
// provided.  Load must succeed (one source is enough), and MissingSources must
// report the omitted one.
func TestLoad_MissingSource(t *testing.T) {
	body := `
sources:
  national:            ./samples/rules_national.yaml
  provincial:          ./samples/rules_provincial.yaml
  hospital_formulary:  ./samples/rules_hospital_formulary.yaml
  antibiotic:          ""
priority:
  order:
    - national
    - hospital_formulary
    - antibiotic
    - provincial
fallback_on_missing: true
sm3_enabled: true
log_level: debug
`
	cfg, err := Load(writeTempConfig(t, body))
	require.NoError(t, err)
	require.NotNil(t, cfg)

	missing := cfg.MissingSources()
	require.Len(t, missing, 1)
	assert.Equal(t, model.SourceAntibiotic, missing[0])
	assert.Equal(t, "debug", cfg.LogLevel)
}

// TestLoad_MissingPriority covers the case where the priority tuple is empty.
// Load must fail with ErrPriorityTupleMissing.
func TestLoad_MissingPriority(t *testing.T) {
	body := `
sources:
  national: ./samples/rules_national.yaml
priority: {}
fallback_on_missing: true
sm3_enabled: false
`
	_, err := Load(writeTempConfig(t, body))
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrPriorityTupleMissing),
		"expected ErrPriorityTupleMissing, got %v", err)
}

// TestLoad_NoSource covers the case where every source path is empty.
// Load must fail with ErrNoSourceProvided.
func TestLoad_NoSource(t *testing.T) {
	body := `
sources:
  national: ""
  provincial: ""
  hospital_formulary: ""
  antibiotic: ""
priority:
  order:
    - national
    - hospital_formulary
    - antibiotic
    - provincial
`
	_, err := Load(writeTempConfig(t, body))
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrNoSourceProvided),
		"expected ErrNoSourceProvided, got %v", err)
}

// TestLoad_PriorityWrongOrder covers the case where the priority tuple has
// the right entries but in the wrong order.  The canonical order is fixed
// (national > hospital_formulary > antibiotic > provincial).
func TestLoad_PriorityWrongOrder(t *testing.T) {
	body := `
sources:
  national: ./samples/rules_national.yaml
priority:
  order:
    - national
    - provincial
    - hospital_formulary
    - antibiotic
`
	_, err := Load(writeTempConfig(t, body))
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrPriorityTupleOrder),
		"expected ErrPriorityTupleOrder, got %v", err)
}

// TestLoad_InvalidLogLevel covers the case where log_level is set to a value
// outside the supported set.
func TestLoad_InvalidLogLevel(t *testing.T) {
	body := `
sources:
  national: ./samples/rules_national.yaml
priority:
  order:
    - national
    - hospital_formulary
    - antibiotic
    - provincial
log_level: trace
`
	_, err := Load(writeTempConfig(t, body))
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrLogLevelInvalid),
		"expected ErrLogLevelInvalid, got %v", err)
}

// TestLoad_FileUnreadable covers the case where the file does not exist.
// Load must wrap the OS error with ErrFileUnreadable.
func TestLoad_FileUnreadable(t *testing.T) {
	_, err := Load("/tmp/does-not-exist-config-xyz.yaml")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrFileUnreadable),
		"expected ErrFileUnreadable, got %v", err)
}

// TestPriorityIndex covers the helper that maps a source to its precedence.
func TestPriorityIndex(t *testing.T) {
	path := writeTempConfig(t, validYAML)
	cfg, err := Load(path)
	require.NoError(t, err)

	assert.Equal(t, 0, cfg.PriorityIndex(model.SourceNational))
	assert.Equal(t, 1, cfg.PriorityIndex(model.SourceHospitalFormulary))
	assert.Equal(t, 2, cfg.PriorityIndex(model.SourceAntibiotic))
	assert.Equal(t, 3, cfg.PriorityIndex(model.SourceProvincial))
	assert.Equal(t, -1, cfg.PriorityIndex(model.RuleSource("bogus")))
}

// TestValidate_NilConfig covers the explicit nil guard in Validate.
func TestValidate_NilConfig(t *testing.T) {
	var c *Config
	err := c.Validate()
	require.Error(t, err)
}