// national.go: 国家医保目录 loader.  Top of the priority tuple
// (医保 > 院内药事 > 抗菌药 > 限制用药) — its classify (甲/乙/自费) is
// authoritative unless the local 院内药事目录 restricts further.
package source

import (
	"multi-source-dispenser-explain/internal/model"
)

// NationalLoader parses the national 医保目录 YAML.  Schema is identical to
// the other three sources; antibiotic_class is accepted but normally empty.
type NationalLoader struct{}

// Source returns the canonical RuleSource enum value.
func (l *NationalLoader) Source() model.RuleSource { return model.SourceNational }

// Load reads path, parses the YAML and returns the unified Result.
// All typed errors from types.go are wrapped with the source label for
// easier log triage.
func (l *NationalLoader) Load(path string) (*Result, error) {
	data, err := readFile(path)
	if err != nil {
		return nil, err
	}
	rf, err := parseFile(data)
	if err != nil {
		return nil, err
	}
	return finalize(model.SourceNational, rf)
}
