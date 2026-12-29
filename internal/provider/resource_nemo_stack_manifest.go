package provider

import (
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/manifest"
	"github.com/sntns/nemo/pkg/plan"
)

// flattenManifest returns the attribute manifest. It is the configuration as a
// manifest, with the inputs of the provider block that the bundles of this
// stack use. It has no secrets: each one is replaced with an environment
// variable to set.
func (r *nemoStackResource) flattenManifest(configuration nemoStackResourceModel, upPlan *plan.Plan) (types.String, diag.Diagnostics) {
	stackManifest := r.expandConfiguration(configuration)
	stackManifest.Records = configuration.Records.ValueString()

	stackCredentialNames := []string{}
	for _, credential := range stackManifest.Credentials {
		stackCredentialNames = append(stackCredentialNames, credential.Name)
	}
	for index := range stackManifest.Installations {
		installation := &stackManifest.Installations[index]
		secretNames := upPlan.Pins[installation.Name].SecretNames
		mergedInstallation := r.providerData.callerInputs.MergeIntoInstallation(stackManifest, installation.Name)

		// Parameters that the bundle declares as secrets. Turn each text into a
		// source, because EncodeWithoutSecrets does not read the bundles.
		for _, name := range secretNames.Parameters {
			installationParameter, isInInstallation := installation.Parameters[name]
			if isInInstallation && installationParameter.Source == nil {
				installation.Parameters[name] = manifest.NewSourceValue("value", installationParameter.Literal)
			}
			stackParameter, isInStack := stackManifest.Parameters[name]
			if isInStack && stackParameter.Source == nil {
				stackManifest.Parameters[name] = manifest.NewSourceValue("value", stackParameter.Literal)
			}
			if isInInstallation || isInStack {
				continue
			}
			providerParameter, isInProvider := mergedInstallation.Parameters[name]
			if isInProvider {
				installation.Parameters[name] = providerParameter
				installation.Sensitive = append(installation.Sensitive, name)
			}
		}

		// Credentials that are only in the provider block
		for _, credential := range mergedInstallation.Credentials {
			if !slices.Contains(secretNames.Credentials, credential.Name) || slices.Contains(stackCredentialNames, credential.Name) {
				continue
			}
			isInInstallation := slices.ContainsFunc(installation.Credentials, func(installationCredential manifest.Credential) bool {
				return installationCredential.Name == credential.Name
			})
			if !isInInstallation {
				installation.Credentials = append(installation.Credentials, credential)
			}
		}
	}

	var diags diag.Diagnostics
	document, err := stackManifest.EncodeWithoutSecrets()
	if err != nil {
		diags.AddError("nemo: cannot write the manifest of "+stackManifest.Name, err.Error())
	}
	return types.StringValue(string(document)), diags
}
