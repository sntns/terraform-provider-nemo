package provider

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/manifest"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/records/memory"
)

// newStack returns a stack with its records. They are in recordsLocation if it
// is set. If not, they are the content of recordsJSON, which is an attribute of
// the state.
func newStack(stackManifest *manifest.Manifest, recordsLocation, recordsJSON types.String, targetID records.TargetID) engine.Stack {
	stackManifest.Records = recordsLocation.ValueString()
	if stackManifest.Records != "" {
		return engine.Stack{
			Manifest: stackManifest,
			TargetID: targetID,
		}
	}
	var document []byte
	if recordsJSON.ValueString() != "" {
		document = []byte(recordsJSON.ValueString())
	}
	return engine.Stack{
		Manifest: stackManifest,
		Records:  memory.New(document),
		TargetID: targetID,
	}
}

// readSharedRecords reads the records of a stack in a shared place. It returns nil if
// there are none.
func readSharedRecords(ctx context.Context, nemoEngine *engine.Engine, stackName, recordsLocation string) (*records.StackRecords, error) {
	stackRecords, _, err := nemoEngine.GetRecords(ctx, engine.Stack{
		Manifest: &manifest.Manifest{
			Name:    stackName,
			Records: recordsLocation,
		},
	})
	return stackRecords, err
}

// listInstalledTargets returns the targets where the stack has an installation, sorted
// by name.
func listInstalledTargets(stackRecords *records.StackRecords) []records.TargetID {
	targetIDs := []records.TargetID{}
	for _, targetID := range stackRecords.ListTargets() {
		if !targetID.IsZero() && len(listInstallationsOnTarget(stackRecords, targetID)) > 0 {
			targetIDs = append(targetIDs, targetID)
		}
	}
	slices.SortFunc(targetIDs, func(a, b records.TargetID) int { return cmp.Compare(a.String(), b.String()) })
	return targetIDs
}

// refreshState reads the records and sets the attributes of the state that come
// from them. It is called after an operation that worked, or that did a part of
// its work. If the records cannot be read, isRefreshed is false: these
// attributes keep what the plan says, or are null, until the next refresh. This
// is only a warning, because an error would make Terraform install again a stack
// that is there.
func (r *nemoStackResource) refreshState(ctx context.Context, stack engine.Stack, state *nemoStackResourceModel) (stackRecords *records.StackRecords, isRefreshed bool, diags diag.Diagnostics) {
	stackRecords, _, err := r.engine.GetRecords(ctx, stack)
	if err != nil {
		setUnknownResultsToNull(state)
		diags.AddWarning(
			"The records of "+state.Name.ValueString()+" cannot be read again",
			err.Error()+"\nThe operation is over. Its results are not in the state until the next refresh.",
		)
		return nil, false, diags
	}
	return stackRecords, true, flattenRecords(ctx, stack, stackRecords, state)
}

func flattenTargetID(targetID records.TargetID) types.String {
	if targetID.IsZero() {
		return types.StringNull()
	}
	return types.StringValue(targetID.String())
}

func setUnknownResultsToNull(state *nemoStackResourceModel) {
	state.RecordsJSON = types.StringNull()
	state.Outputs = types.MapNull(outputsElementType)
	if state.Installed.IsUnknown() {
		state.Installed = types.MapNull(types.StringType)
	}
	for name, installation := range state.Installations {
		if installation.Digest.IsUnknown() {
			installation.Digest = types.StringNull()
		}
		if installation.LastRun.IsUnknown() {
			installation.LastRun = types.StringNull()
		}
		state.Installations[name] = installation
	}
}

// flattenRecords sets the attributes of the state that come from the records:
// the installed versions, the outputs, the digests and the last runs. If the
// records are not in a shared place, it also saves them in records_json.
// stackRecords is nil if there are no records.
func flattenRecords(ctx context.Context, stack engine.Stack, stackRecords *records.StackRecords, state *nemoStackResourceModel) diag.Diagnostics {
	state.RecordsJSON = types.StringNull()
	memoryStore, isInState := stack.Records.(*memory.Store)
	if isInState && stackRecords != nil {
		state.RecordsJSON = types.StringValue(string(memoryStore.Document()))
	}

	installedVersions := map[string]string{}
	installedOutputs := map[string]map[string]string{}
	if stackRecords != nil {
		installedVersions = stackRecords.ListPresentVersions()
		installedOutputs = stackRecords.ListOutputs()
	}
	installed, diags := types.MapValueFrom(ctx, types.StringType, installedVersions)
	state.Installed = installed
	outputs, outputsDiags := types.MapValueFrom(ctx, outputsElementType, installedOutputs)
	diags.Append(outputsDiags...)
	state.Outputs = outputs

	for name, installation := range state.Installations {
		installation.Digest = types.StringNull()
		installation.LastRun = types.StringNull()
		if installation.External == nil && stackRecords != nil && stackRecords.Installations[name] != nil {
			installation.Digest = types.StringValue(stackRecords.Installations[name].Bundle.Digest)
			installation.LastRun = flattenLastRun(stackRecords, name)
		}
		state.Installations[name] = installation
	}
	return diags
}

// listInstallationsOnTarget returns what the records have on a target: the
// installations that are there, and those whose installer has no known result,
// because nemo lost the connection. It leaves out the installations that are on
// no target, such as a bucket.
func listInstallationsOnTarget(stackRecords *records.StackRecords, targetID records.TargetID) []string {
	if stackRecords == nil {
		return nil
	}
	targetRecords := stackRecords.Clone()
	targetRecords.SelectTarget(targetID)
	installationNames := []string{}
	for _, name := range slices.Sorted(maps.Keys(targetRecords.Installations)) {
		installation := targetRecords.Installations[name]
		if installation.TargetID() == targetID && (installation.IsPresent() || installation.PendingRun != nil) {
			installationNames = append(installationNames, name)
		}
	}
	return installationNames
}

// flattenLastRun returns the last run of an installation, such as "upgrade
// succeeded". It is null if the installation is not in the records.
func flattenLastRun(stackRecords *records.StackRecords, installationName string) types.String {
	if stackRecords == nil || stackRecords.Installations[installationName] == nil {
		return types.StringNull()
	}
	lastRun := stackRecords.Installations[installationName].LastRun()
	return types.StringValue(lastRun.Action + " " + string(lastRun.Status))
}

// saveState writes the resource and its identity in the state.
func saveState(ctx context.Context, model *nemoStackResourceModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity) diag.Diagnostics {
	diags := state.Set(ctx, model)
	diags.Append(identity.Set(ctx, stackIdentityModel{
		Name:    model.Name,
		Records: model.Records,
	})...)
	return diags
}
