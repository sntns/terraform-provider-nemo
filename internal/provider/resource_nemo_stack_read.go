package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Read reads the records again if they are in a shared place. It does not take
// their lock. It does not check the status of the installations, because this
// may need secrets, and a refresh has no configuration.
func (r *nemoStackResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state nemoStackResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(readPrivateValue(ctx, req.Private, privateLeftTargetsKey, &state.leftTargetIDs)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Without a shared place, the state has the records: there is nothing to read.
	if state.Records.ValueString() == "" {
		resp.Diagnostics.Append(saveState(ctx, &state, &resp.State, resp.Identity)...)
		return
	}

	stack := newStack(r.expandState(state), state.Records, state.RecordsJSON, state.lastAppliedTargetID())
	stackRecords, recordsInfo, err := r.engine.GetRecords(ctx, stack)
	if err != nil {
		resp.Diagnostics.Append(convertError(err)...)
		return
	}

	// The records of a stack that installed nothing do not exist. Installed is null
	// for a stack that is being imported.
	isExpected := state.Installed.IsNull() || len(state.Installed.Elements()) > 0
	if stackRecords == nil && isExpected {
		resp.Diagnostics.AddWarning(
			"The stack "+state.Name.ValueString()+" is no longer in its records",
			"There are no records of this stack in "+recordsInfo.Location+": it was removed, or its records were moved.",
		)
		// The framework needs an identity, even for a stack that is gone.
		resp.Diagnostics.Append(resp.Identity.Set(ctx, stackIdentityModel{
			Name:    state.Name,
			Records: state.Records,
		})...)
		resp.State.RemoveResource(ctx)
		return
	}
	state.leftTargetIDs = keepRecordedTargets(state.leftTargetIDs, stackRecords)
	resp.Diagnostics.Append(writePrivateValue(ctx, resp.Private, privateLeftTargetsKey, state.leftTargetIDs)...)
	resp.Diagnostics.Append(flattenRecords(ctx, stack, stackRecords, &state)...)
	resp.Diagnostics.Append(saveState(ctx, &state, &resp.State, resp.Identity)...)
}
