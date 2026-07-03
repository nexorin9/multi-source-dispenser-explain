// hospital_formulary.go: 本院药事目录 loader.  Second in the priority
// tuple — overrides national 甲/乙 only when the 院内药事目录 tightens a
// drug to 自费 (e.g. 院内未引进) or restricts a previously unrestricted
// indication.
package source

import (
	"multi-source-dispenser-explain/internal/model"
)

// HospitalFormularyLoader parses the in-house 药事目录 YAML.
type HospitalFormularyLoader struct{}

// Source returns the canonical RuleSource enum value.
func (l *HospitalFormularyLoader) Source() model.RuleSource { return model.SourceHospitalFormulary }

// Load reads path, parses the YAML and returns the unified Result.
func (l *HospitalFormularyLoader) Load(path string) (*Result, error) {
	data, err := readFile(path)
	if err != nil {
		return nil, err
	}
	rf, err := parseFile(data)
	if err != nil {
		return nil, err
	}
	return finalize(model.SourceHospitalFormulary, rf)
}
