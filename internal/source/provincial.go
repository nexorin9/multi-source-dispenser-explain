// provincial.go: 省级补充目录 loader.  Sits at the bottom of the priority
// tuple (限制用药 lane) — used to flag provincial-level 限适应症 / 限专科
// restrictions that tighten the national 甲/乙 classification.
package source

import (
	"multi-source-dispenser-explain/internal/model"
)

// ProvincialLoader parses the provincial 补充目录 YAML.
type ProvincialLoader struct{}

// Source returns the canonical RuleSource enum value.
func (l *ProvincialLoader) Source() model.RuleSource { return model.SourceProvincial }

// Load reads path, parses the YAML and returns the unified Result.
func (l *ProvincialLoader) Load(path string) (*Result, error) {
	data, err := readFile(path)
	if err != nil {
		return nil, err
	}
	rf, err := parseFile(data)
	if err != nil {
		return nil, err
	}
	return finalize(model.SourceProvincial, rf)
}
