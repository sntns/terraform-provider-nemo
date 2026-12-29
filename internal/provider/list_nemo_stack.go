package provider

import (
	"context"

	"github.com/distribution/reference"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/list/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/manifest"
	"github.com/sntns/nemo/pkg/records"
)

var _ list.ListResource = (*nemoStackListResource)(nil)

// nemoStackListResource lists the stacks whose records are in a shared place, for
// terraform query.
type nemoStackListResource struct {
	engine *engine.Engine
}

type nemoStackListResourceModel struct {
	Records types.String `tfsdk:"records"`
}

func NewNemoStackListResource(nemoEngine *engine.Engine) list.ListResource {
	return &nemoStackListResource{engine: nemoEngine}
}

func (l *nemoStackListResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_stack"
}

func (l *nemoStackListResource) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The stacks that are installed and whose records are in a shared location, for `terraform query`. Each one has its installations, and is ready to import. Who can write the records chooses these bundles: check them before the first plan, which already runs those that can give their status. A stack whose records are in a Terraform state, or on the computer of a user of the `nemo` command, is not found.",
		Attributes: map[string]schema.Attribute{
			"records": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The location of the records: a folder, such as `./records`, or `s3://BUCKET/PREFIX`.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
		},
	}
}

func (l *nemoStackListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	var configuration nemoStackListResourceModel
	diags := req.Config.Get(ctx, &configuration)
	if diags.HasError() {
		stream.Results = list.ListResultsStreamDiagnostics(diags)
		return
	}
	recordsLocation := configuration.Records.ValueString()
	stackNames, err := l.engine.ListStacksInLocation(ctx, recordsLocation)
	if err != nil {
		stream.Results = list.ListResultsStreamDiagnostics(convertError(err))
		return
	}

	stream.Results = func(push func(list.ListResult) bool) {
		pushedCount := int64(0)
		for _, stackName := range stackNames {
			if req.Limit > 0 && pushedCount == req.Limit {
				return
			}
			stackRecords, err := readSharedRecords(ctx, l.engine, stackName, recordsLocation)
			isInstalled := stackRecords != nil && (len(stackRecords.ListPresentVersions()) > 0 || len(listInstalledTargets(stackRecords)) > 0)
			if err == nil && !isInstalled {
				continue
			}
			// The last command may have uninstalled the stack from one of its targets.
			installedTargets := listInstalledTargets(stackRecords)
			if len(installedTargets) > 0 && !isSelectedTargetInstalled(stackRecords) {
				stackRecords.SelectTarget(installedTargets[0])
			}
			result := buildListResult(ctx, req, stackName, recordsLocation, stackRecords)
			if err != nil {
				result.Diagnostics.Append(convertError(err)...)
			}
			if !push(result) {
				return
			}
			pushedCount++
		}
	}
}

// isSelectedTargetInstalled reports whether the selected target of the records has an
// installation. Those that are on no target, such as a bucket, do not count.
func isSelectedTargetInstalled(stackRecords *records.StackRecords) bool {
	for installationName := range stackRecords.ListPresentVersions() {
		if !stackRecords.Installations[installationName].TargetID().IsZero() {
			return true
		}
	}
	return false
}

// buildListResult returns a stack with its identity and, if the query asks for the
// resource, the configuration to import it with. stackRecords is nil if they cannot be
// read.
func buildListResult(ctx context.Context, req list.ListRequest, stackName, recordsLocation string, stackRecords *records.StackRecords) list.ListResult {
	result := req.NewListResult(ctx)
	result.DisplayName = stackName
	result.Diagnostics.Append(result.Identity.Set(ctx, stackIdentityModel{
		Name:    types.StringValue(stackName),
		Records: types.StringValue(recordsLocation),
	})...)
	if !req.IncludeResource || stackRecords == nil {
		return result
	}

	result.Diagnostics.Append(result.Resource.SetAttribute(ctx, path.Root("name"), types.StringValue(stackName))...)
	result.Diagnostics.Append(result.Resource.SetAttribute(ctx, path.Root("records"), types.StringValue(recordsLocation))...)
	for installationName := range stackRecords.ListPresentVersions() {
		installation := stackRecords.Installations[installationName]
		installationPath := path.Root("installations").AtMapKey(installationName)
		isOnTarget := !installation.TargetID().IsZero()
		if isOnTarget {
			result.Diagnostics.Append(result.Resource.SetAttribute(ctx, path.Root("target").AtName("orchestrator"), installation.TargetID().Kind)...)
		}

		address, err := manifest.ParseAddress(installation.Bundle.Address)
		if err != nil || address.Reference == nil {
			result.Diagnostics.Append(result.Resource.SetAttribute(ctx, installationPath.AtName("file"), installation.Bundle.Address)...)
			continue
		}
		result.Diagnostics.Append(result.Resource.SetAttribute(ctx, installationPath.AtName("repository"), address.Reference.Name())...)
		// In a configuration, the version is the tag. It may be v1.4.0 for the version
		// 1.4.0.
		version := installation.Bundle.Version
		taggedReference, isTagged := address.Reference.(reference.Tagged)
		if isTagged {
			version = taggedReference.Tag()
		}
		result.Diagnostics.Append(result.Resource.SetAttribute(ctx, installationPath.AtName("version"), version)...)
	}
	return result
}
