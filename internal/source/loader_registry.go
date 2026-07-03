// loader_registry.go: dispatches to the four source loaders and assembles
// the unified model.SourcesResult consumed by the M2 engine (task 8 / 28).
//
// Behavioural contract:
//   - LoadAll(paths) returns a SourcesResult plus a slice of load errors;
//     the CLI (task 36) decides whether a partial load is acceptable based
//     on the fallback_on_missing config flag.
//   - ErrSourceNotProvided is *not* an error per se — a config that omits a
//     source on purpose produces a Missing entry on the result without
//     surfacing an error.  This is the difference between "the user did not
//     configure provincial" (acceptable) and "the configured provincial file
//     does not exist" (ErrSourcePathMissing — surfaces as an error).
//   - The registry is read-only after construction: no global state, safe
//     for concurrent use across CLI subcommands.
package source

import (
	"multi-source-dispenser-explain/internal/model"
)

// Paths groups the four YAML paths loaded from config.yaml.
// Empty string means "this source intentionally not configured".
type Paths struct {
	National         string
	Provincial       string
	HospitalFormulary string
	Antibiotic       string
}

// Registry routes a model.RuleSource to the matching Loader and aggregates
// per-source results.
type Registry struct {
	loaders map[model.RuleSource]Loader
}

// NewRegistry builds the default registry with all four loaders wired in.
// Callers can substitute their own Loader implementations (e.g. for tests)
// by mutating the returned map before invoking LoadAll.
func NewRegistry() *Registry {
	return &Registry{
		loaders: map[model.RuleSource]Loader{
			model.SourceNational:          &NationalLoader{},
			model.SourceProvincial:        &ProvincialLoader{},
			model.SourceHospitalFormulary: &HospitalFormularyLoader{},
			model.SourceAntibiotic:        &AntibioticLoader{},
		},
	}
}

// SetLoader overrides the loader registered for a given source.  Used by
// tests to inject a stub; not intended for production wiring.
func (r *Registry) SetLoader(src model.RuleSource, l Loader) {
	if r.loaders == nil {
		r.loaders = map[model.RuleSource]Loader{}
	}
	r.loaders[src] = l
}

// LoadAll dispatches the four loaders and assembles a SourcesResult.
// returned loadErrors contains any non-Missing problems; missing holds the
// sources whose path was empty in the config.
//
// A path that is empty is recorded in missing, NOT in loadErrors.
// A path that points at a non-existent file is recorded in loadErrors with
// ErrSourcePathMissing wrapped — that's a hard configuration problem and
// must surface to the CLI (task 36).
func (r *Registry) LoadAll(paths Paths) (model.SourcesResult, []error) {
	res := model.SourcesResult{
		National:          map[model.DrugCode]model.Rule{},
		Provincial:        map[model.DrugCode]model.Rule{},
		HospitalFormulary: map[model.DrugCode]model.Rule{},
		Antibiotic:        map[model.DrugCode]model.Rule{},
	}
	var loadErrors []error

	type call struct {
		src  model.RuleSource
		path string
		dest *map[model.DrugCode]model.Rule
	}
	calls := []call{
		{model.SourceNational, paths.National, &res.National},
		{model.SourceProvincial, paths.Provincial, &res.Provincial},
		{model.SourceHospitalFormulary, paths.HospitalFormulary, &res.HospitalFormulary},
		{model.SourceAntibiotic, paths.Antibiotic, &res.Antibiotic},
	}
	for _, c := range calls {
		if c.path == "" {
			res.Missing = append(res.Missing, c.src)
			continue
		}
		loader, ok := r.loaders[c.src]
		if !ok {
			loadErrors = append(loadErrors,
				&MissingLoaderError{Source: c.src})
			continue
		}
		out, err := loader.Load(c.path)
		if err != nil {
			loadErrors = append(loadErrors, err)
			continue
		}
		for k, v := range out.Rules {
			(*c.dest)[k] = v
		}
	}
	return res, loadErrors
}

// MissingLoaderError is returned when the registry has no loader wired for
// a given source.  It is a programming error (not a configuration one).
type MissingLoaderError struct {
	Source model.RuleSource
}

func (e *MissingLoaderError) Error() string {
	return "no loader registered for source " + string(e.Source)
}
