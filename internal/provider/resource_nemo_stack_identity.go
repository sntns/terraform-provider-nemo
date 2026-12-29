package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// stackIdentityModel is the identity of a stack. It has the place of the
// records, because an import has no configuration and needs it.
type stackIdentityModel struct {
	Name    types.String `tfsdk:"name"`
	Records types.String `tfsdk:"records"`
}

func (r *nemoStackResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{
				RequiredForImport: true,
				Description:       "The name of the stack.",
			},
			"records": identityschema.StringAttribute{
				OptionalForImport: true,
				Description:       "Where the records of the stack are, if they are in a shared location.",
			},
		},
	}
}
