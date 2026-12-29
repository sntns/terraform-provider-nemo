package provider

import (
	"context"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/sntns/nemo/pkg/records"
)

// privateTargetKey is the key of lastAppliedTargetID in the private state, which
// Terraform does not show to the user.
const privateTargetKey = "target"

// privateStateReader is the private state of a request. The framework does not
// export its type.
type privateStateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

// privateStateWriter is the private state of a response.
type privateStateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

// readPrivateTarget returns lastAppliedTargetID. It is empty for a stack that was imported and not applied yet.
func readPrivateTarget(ctx context.Context, privateState privateStateReader) (records.TargetID, diag.Diagnostics) {
	document, diags := privateState.GetKey(ctx, privateTargetKey)
	if len(document) == 0 {
		return records.TargetID{}, diags
	}
	var targetID records.TargetID
	err := json.Unmarshal(document, &targetID)
	if err != nil {
		diags.AddError("nemo: cannot read the target in the private state", err.Error())
	}
	return targetID, diags
}

func writePrivateTarget(ctx context.Context, privateState privateStateWriter, targetID records.TargetID) diag.Diagnostics {
	document, err := json.Marshal(targetID)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("nemo: cannot write the target in the private state", err.Error())
		return diags
	}
	return privateState.SetKey(ctx, privateTargetKey, document)
}
