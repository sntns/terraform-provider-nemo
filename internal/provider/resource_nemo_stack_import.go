package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/manifest"
)

// ImportState accepts STACK, STACK,RECORDS or an identity. Terraform then calls
// Read, which reads the records.
func (r *nemoStackResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var identity stackIdentityModel
	name, recordsLocation, _ := strings.Cut(req.ID, ",")
	if req.ID == "" {
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
	} else {
		identity.Name = types.StringValue(name)
		if recordsLocation != "" {
			identity.Records = types.StringValue(recordsLocation)
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if err := manifest.ValidateStackName(identity.Name.ValueString()); err != nil {
		resp.Diagnostics.AddError(err.Error(), "The import ID is STACK, or STACK,RECORDS if the records are in a shared location.")
		return
	}

	if identity.Records.ValueString() == "" {
		resp.Diagnostics.AddWarning(
			"nemo cannot check that "+identity.Name.ValueString()+" exists",
			"The import does not say where the records of the stack are, so the state does not have what is installed. The next apply runs the installer of every installation again. If the records are in a shared location, import STACK,RECORDS instead.",
		)
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), identity.Name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("records"), identity.Records)...)
}

// formatImportID returns the ID to import a stack with, as the user types it in
// a shell.
func formatImportID(model nemoStackResourceModel) string {
	if model.Records.ValueString() == "" {
		return model.Name.ValueString()
	}
	return quoteForShell(model.Name.ValueString() + "," + model.Records.ValueString())
}
