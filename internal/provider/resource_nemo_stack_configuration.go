package provider

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// readPlannedConfiguration returns the configuration that an apply installs. It has the
// values of the plan, which are not those of the configuration if the resource has
// lifecycle.ignore_changes. Only the configuration has the write-only values.
func readPlannedConfiguration(ctx context.Context, terraformPlan tfsdk.Plan, configuration tfsdk.Config) (nemoStackResourceModel, diag.Diagnostics) {
	var planned nemoStackResourceModel
	diags := terraformPlan.Get(ctx, &planned)
	var configured nemoStackResourceModel
	diags.Append(configuration.Get(ctx, &configured)...)
	if diags.HasError() {
		return nemoStackResourceModel{}, diags
	}

	planned.ParametersWO = configured.ParametersWO
	copyWriteOnlyCredentials(planned.Credentials, configured.Credentials)
	for name, installation := range planned.Installations {
		configuredInstallation := configured.Installations[name]
		installation.ParametersWO = configuredInstallation.ParametersWO
		copyWriteOnlyCredentials(installation.Credentials, configuredInstallation.Credentials)
		if installation.External != nil && configuredInstallation.External != nil {
			for outputName, output := range installation.External.Outputs {
				output.ValueWO = configuredInstallation.External.Outputs[outputName].ValueWO
				installation.External.Outputs[outputName] = output
			}
		}
		planned.Installations[name] = installation
	}
	return planned, diags
}

func copyWriteOnlyCredentials(planned, configured map[string]credentialModel) {
	for name, credential := range planned {
		credential.ValueWO = configured[name].ValueWO
		planned[name] = credential
	}
}

// checkPlanHasWriteOnlyValues returns an error if the configuration has a write-only value
// that the plan was made without. Terraform hides it from the plan if
// lifecycle.ignore_changes names an attribute that contains it.
func checkPlanHasWriteOnlyValues(configuration nemoStackResourceModel, plannedPaths []string) diag.Diagnostics {
	var diags diag.Diagnostics
	hiddenPaths := []string{}
	for _, valuePath := range listWriteOnlyPaths(configuration) {
		if !slices.Contains(plannedPaths, valuePath) {
			hiddenPaths = append(hiddenPaths, valuePath)
		}
	}
	if len(hiddenPaths) > 0 {
		diags.AddError(
			"The plan was made without "+strings.Join(hiddenPaths, ", "),
			"Terraform hides a write-only value from the plan if lifecycle.ignore_changes is all, or names an attribute that contains the value. The installations that use it would then lose it. "+
				"Name more precise attributes in ignore_changes, such as installations[\"api\"].version.",
		)
	}
	return diags
}

// listWriteOnlyPaths returns the paths of the write-only values of a configuration, such
// as parameters_wo["payment-key"].
func listWriteOnlyPaths(configuration nemoStackResourceModel) []string {
	valuePaths := listWriteOnlyInputs(path.Empty(), configuration.ParametersWO, configuration.Credentials)
	for name, installation := range configuration.Installations {
		installationPath := path.Root("installations").AtMapKey(name)
		valuePaths = append(valuePaths, listWriteOnlyInputs(installationPath, installation.ParametersWO, installation.Credentials)...)
		if installation.External == nil {
			continue
		}
		for outputName, output := range installation.External.Outputs {
			if !output.ValueWO.IsNull() {
				outputPath := installationPath.AtName("external").AtName("outputs").AtMapKey(outputName)
				valuePaths = append(valuePaths, outputPath.AtName("value_wo").String())
			}
		}
	}
	slices.Sort(valuePaths)
	return valuePaths
}

func listWriteOnlyInputs(parentPath path.Path, parameters map[string]types.String, credentials map[string]credentialModel) []string {
	valuePaths := []string{}
	for name, parameter := range parameters {
		if !parameter.IsNull() {
			valuePaths = append(valuePaths, parentPath.AtName("parameters_wo").AtMapKey(name).String())
		}
	}
	for name, credential := range credentials {
		if !credential.ValueWO.IsNull() {
			valuePaths = append(valuePaths, parentPath.AtName("credentials").AtMapKey(name).AtName("value_wo").String())
		}
	}
	return valuePaths
}
