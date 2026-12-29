package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/sntns/nemo/pkg/engine"
)

var (
	_ resource.ResourceWithConfigure    = (*nemoStackResource)(nil)
	_ resource.ResourceWithImportState  = (*nemoStackResource)(nil)
	_ resource.ResourceWithModifyPlan   = (*nemoStackResource)(nil)
	_ resource.ResourceWithIdentity     = (*nemoStackResource)(nil)
	_ resource.ResourceWithUpgradeState = (*nemoStackResource)(nil)
)

// nemoStackResource is the resource nemo_stack. Its operations are in the files
// resource_nemo_stack_*.go.
type nemoStackResource struct {
	engine       *engine.Engine
	providerData *nemoProviderData
}

func NewNemoStackResource(nemoEngine *engine.Engine) resource.Resource {
	return &nemoStackResource{engine: nemoEngine}
}

func (r *nemoStackResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_stack"
	// The identity has the place of the records, which may change.
	resp.ResourceBehavior.MutableIdentity = true
}

func (r *nemoStackResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	// Terraform also calls Configure before it has configured the provider.
	if req.ProviderData == nil {
		return
	}
	providerData, ok := req.ProviderData.(*nemoProviderData)
	if !ok {
		resp.Diagnostics.AddError("nemo: unexpected provider data", fmt.Sprintf("Expected *nemoProviderData, got %T. This is a bug of the provider.", req.ProviderData))
		return
	}
	r.providerData = providerData
}

// UpgradeState returns an error for a state of the provider 0.7, which used
// nemo 0.21. The user must first destroy its stacks with the provider 0.7.
func (r *nemoStackResource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	return map[int64]resource.StateUpgrader{
		0: {
			StateUpgrader: func(_ context.Context, _ resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
				resp.Diagnostics.AddError(
					"This nemo_stack was created by version 0.7 of the provider",
					"Destroy the stack with version 0.7 of the provider (nemo 0.21), then apply with this version.",
				)
			},
		},
	}
}
