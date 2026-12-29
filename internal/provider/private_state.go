package provider

import (
	"context"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// The keys of the private state, which Terraform does not show to the user.
const (
	// privateTargetKey is the key of lastAppliedTargetID.
	privateTargetKey = "target"
	// privateLeftTargetsKey is the key of leftTargetIDs.
	privateLeftTargetsKey = "left_targets"
	// privatePlanKey is the key of the plan that ModifyPlan saves for Update.
	privatePlanKey = "plan"
)

// privateStateReader is the private state of a request. The framework does not
// export its type.
type privateStateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

// privateStateWriter is the private state of a response.
type privateStateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// readPrivateTargets sets the targets that the private state has. They are empty
// for a stack that was imported and not applied yet.
func readPrivateTargets(ctx context.Context, privateState privateStateReader, state *nemoStackResourceModel) diag.Diagnostics {
	diags := readPrivateValue(ctx, privateState, privateTargetKey, &state.lastAppliedTargetID)
	diags.Append(readPrivateValue(ctx, privateState, privateLeftTargetsKey, &state.leftTargetIDs)...)
	return diags
}

func readPrivateValue(ctx context.Context, privateState privateStateReader, key string, value any) diag.Diagnostics {
	document, diags := privateState.GetKey(ctx, key)
	if len(document) == 0 {
		return diags
	}
	if err := json.Unmarshal(document, value); err != nil {
		diags.AddError("nemo: cannot read "+key+" in the private state", err.Error())
	}
	return diags
}

func writePrivateTargets(ctx context.Context, privateState privateStateWriter, state nemoStackResourceModel) diag.Diagnostics {
	diags := writePrivateValue(ctx, privateState, privateTargetKey, state.lastAppliedTargetID)
	diags.Append(writePrivateValue(ctx, privateState, privateLeftTargetsKey, state.leftTargetIDs)...)
	return diags
}

func writePrivateValue(ctx context.Context, privateState privateStateWriter, key string, value any) diag.Diagnostics {
	document, err := json.Marshal(value)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("nemo: cannot write "+key+" in the private state", err.Error())
		return diags
	}
	return privateState.SetKey(ctx, key, document)
}
