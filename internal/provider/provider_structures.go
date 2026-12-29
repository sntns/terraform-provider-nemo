package provider

import (
	"maps"
	"slices"

	"github.com/cnabio/cnab-go/secrets/host"

	"github.com/sntns/nemo/pkg/manifest"
)

// expandProviderCredentials returns the credentials sorted by name, without
// those that have no source.
func expandProviderCredentials(models map[string]providerSourceModel) []manifest.Credential {
	var credentials []manifest.Credential
	for _, name := range slices.Sorted(maps.Keys(models)) {
		model := models[name]
		source := expandProviderSource(&model)
		if source == nil {
			continue
		}
		credentials = append(credentials, manifest.Credential{
			Name:   name,
			Source: *source,
		})
	}
	return credentials
}

// expandProviderSource returns the source that a model describes, or nil if
// there is no model or if every attribute is null.
func expandProviderSource(model *providerSourceModel) *manifest.Source {
	switch {
	case model == nil:
		return nil
	case !model.Value.IsNull():
		return &manifest.Source{Key: host.SourceValue, Value: model.Value.ValueString()}
	case !model.Env.IsNull():
		return &manifest.Source{Key: host.SourceEnv, Value: model.Env.ValueString()}
	case !model.Path.IsNull():
		return &manifest.Source{Key: host.SourcePath, Value: model.Path.ValueString()}
	case !model.Command.IsNull():
		return &manifest.Source{Key: host.SourceCommand, Value: model.Command.ValueString()}
	default:
		return nil
	}
}
