package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Update is not written yet.
func (r *nemoStackResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("nemo_stack cannot be updated yet", "This version of the provider is under development.")
}
