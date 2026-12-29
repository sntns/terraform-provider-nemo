package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/records"
)

var _ datasource.DataSource = (*nemoStackDataSource)(nil)

// nemoStackDataSource reads the records of a stack in a shared place. It does not
// connect to the target.
type nemoStackDataSource struct {
	engine *engine.Engine
}

type nemoStackDataSourceModel struct {
	Name          types.String                           `tfsdk:"name"`
	Records       types.String                           `tfsdk:"records"`
	Target        types.String                           `tfsdk:"target"`
	Orchestrator  types.String                           `tfsdk:"orchestrator"`
	Installations map[string]installationDataSourceModel `tfsdk:"installations"`
	Outputs       types.Map                              `tfsdk:"outputs"`
}

type installationDataSourceModel struct {
	Version    types.String `tfsdk:"version"`
	Repository types.String `tfsdk:"repository"`
	Digest     types.String `tfsdk:"digest"`
	LastRun    types.String `tfsdk:"last_run"`
}

func NewNemoStackDataSource(nemoEngine *engine.Engine) datasource.DataSource {
	return &nemoStackDataSource{engine: nemoEngine}
}

func (d *nemoStackDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_stack"
}

func (d *nemoStackDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A stack that another configuration or the `nemo` command installs, as its records describe it. The records must be in a shared location. If the resource of the stack does not set `records`, they are in the state of its configuration: read the outputs of that configuration instead.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The name of the stack.",
			},
			"records": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Where the records of the stack are, as in its resource or in its manifest: a folder, such as `./records`, or `s3://BUCKET/PREFIX`.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"target": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The target to read, if the stack is installed on several, written as in `nemo stack ls`: `swarm:k2x9`.",
			},
			"orchestrator": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "What deployed the stack on its target: `compose`, `swarm` or `kubernetes`. It is null if nothing is installed there.",
			},
			"installations": schema.MapNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The installations that are installed, by name.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"version": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "The version of the bundle.",
						},
						"repository": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "The repository of the bundle, or `oci:` and its path if it was read from a disk.",
						},
						"digest": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "The digest of the bundle.",
						},
						"last_run": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "How the last run of the installation ended, such as `upgrade succeeded`.",
						},
					},
				},
			},
			"outputs": schema.MapAttribute{
				Computed:            true,
				Sensitive:           true,
				ElementType:         outputsElementType,
				MarkdownDescription: "The outputs of each installed bundle, by installation.",
			},
		},
	}
}

func (d *nemoStackDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state nemoStackDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Find the records of the stack on one target
	stackName := state.Name.ValueString()
	stackRecords, err := readSharedRecords(ctx, d.engine, stackName, state.Records.ValueString())
	if err != nil {
		resp.Diagnostics.Append(convertError(err)...)
		return
	}
	if stackRecords == nil {
		resp.Diagnostics.AddAttributeError(
			path.Root("records"),
			fmt.Sprintf("There are no records of stack %s in %s", stackName, state.Records.ValueString()),
			"Check the name and the location. The records may also be in the state of the configuration that installs the stack, or on the computer of a user of the nemo command.",
		)
		return
	}
	resp.Diagnostics.Append(selectTarget(stackRecords, stackName, state.Target.ValueString())...)
	if resp.Diagnostics.HasError() {
		return
	}

	outputs, diags := types.MapValueFrom(ctx, outputsElementType, stackRecords.ListOutputs())
	resp.Diagnostics.Append(diags...)
	state.Outputs = outputs
	state.Installations = map[string]installationDataSourceModel{}
	for name := range stackRecords.ListPresentVersions() {
		installation := stackRecords.Installations[name]
		state.Installations[name] = installationDataSourceModel{
			Version:    types.StringValue(installation.Bundle.Version),
			Repository: types.StringValue(installation.Bundle.Repository),
			Digest:     types.StringValue(installation.Bundle.Digest),
			LastRun:    flattenLastRun(stackRecords, name),
		}
		isOnTarget := !installation.TargetID().IsZero()
		if isOnTarget {
			state.Orchestrator = types.StringValue(installation.TargetID().Kind)
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// selectTarget selects the target that has this name. If the name is empty, it is the
// only target where the stack is installed.
func selectTarget(stackRecords *records.StackRecords, stackName, targetName string) diag.Diagnostics {
	var diags diag.Diagnostics
	if targetName != "" {
		targetID, err := records.FindTarget(stackName, stackRecords.ListTargets(), targetName)
		if err != nil {
			diags.AddAttributeError(path.Root("target"), "Another target is needed", err.Error())
			return diags
		}
		stackRecords.SelectTarget(targetID)
		return diags
	}

	targetIDs := listInstalledTargets(stackRecords)
	if len(targetIDs) > 1 {
		targetNames := []string{}
		for _, targetID := range targetIDs {
			targetNames = append(targetNames, targetID.String())
		}
		diags.AddAttributeError(
			path.Root("target"),
			fmt.Sprintf("%s is installed on %s", stackName, strings.Join(targetNames, " and ")),
			fmt.Sprintf("Choose one, for example target = %q.", targetIDs[0].Kind+":"+targetIDs[0].ID),
		)
		return diags
	}
	if len(targetIDs) == 1 {
		stackRecords.SelectTarget(targetIDs[0])
	}
	return diags
}
