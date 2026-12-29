package provider

import (
	"context"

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

// refreshState reads the records and sets the attributes of the state that come
// from them. It is called after an operation that worked, or that did a part of
// its work. If the records cannot be read, it returns nil and a warning, and
// these attributes are null until the next refresh: an error would make
// Terraform install again a stack that is there.
func (r *nemoStackResource) refreshState(ctx context.Context, stack engine.Stack, state *nemoStackResourceModel) (*records.StackRecords, diag.Diagnostics) {
	stackRecords, _, err := r.engine.GetRecords(ctx, stack)
	if err != nil {
		diags := flattenRecords(ctx, stack, nil, state)
		state.Installed = types.MapNull(types.StringType)
		state.Outputs = types.MapNull(outputsElementType)
		diags.AddWarning(
			"The records of "+state.Name.ValueString()+" cannot be read again",
			err.Error()+"\nThe operation is over. Its results are not in the state until the next refresh.",
		)
		return nil, diags
	}
	return stackRecords, flattenRecords(ctx, stack, stackRecords, state)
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
			recordedInstallation := stackRecords.Installations[name]
			lastRun := recordedInstallation.LastRun()
			installation.Digest = types.StringValue(recordedInstallation.Bundle.Digest)
			installation.LastRun = types.StringValue(lastRun.Action + " " + string(lastRun.Status))
		}
		state.Installations[name] = installation
	}
	return diags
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
