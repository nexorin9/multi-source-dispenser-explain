// antibiotic.go: 抗菌药分级目录 loader.  Third in the priority tuple —
// its 抗菌药物分级 (非限制 / 限制 / 特殊使用) cross-cuts the 报销 lane
// and forces 红标 when 特殊使用 is invoked without the required 临床科室.
package source

import (
	"multi-source-dispenser-explain/internal/model"
)

// AntibioticLoader parses the 抗菌药分级目录 YAML.
type AntibioticLoader struct{}

// Source returns the canonical RuleSource enum value.
func (l *AntibioticLoader) Source() model.RuleSource { return model.SourceAntibiotic }

// Load reads path, parses the YAML and returns the unified Result.
// antibiotic_class is the only field that is meaningful on this source;
// other loaders tolerate it as empty.
func (l *AntibioticLoader) Load(path string) (*Result, error) {
	data, err := readFile(path)
	if err != nil {
		return nil, err
	}
	rf, err := parseFile(data)
	if err != nil {
		return nil, err
	}
	return finalize(model.SourceAntibiotic, rf)
}
