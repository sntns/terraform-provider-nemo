package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/engine"
)

var _ datasource.DataSource = (*nemoBundleDataSource)(nil)

// nemoBundleDataSource lists the versions of a bundle in a registry.
type nemoBundleDataSource struct {
	engine *engine.Engine
}

type nemoBundleDataSourceModel struct {
	Repository        types.String `tfsdk:"repository"`
	VersionConstraint types.String `tfsdk:"version_constraint"`
	Version           types.String `tfsdk:"version"`
	Versions          types.List   `tfsdk:"versions"`
}

func NewNemoBundleDataSource(nemoEngine *engine.Engine) datasource.DataSource {
	return &nemoBundleDataSource{engine: nemoEngine}
}

func (d *nemoBundleDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bundle"
}

func (d *nemoBundleDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The versions of a bundle in a registry, and the latest one that a constraint allows, for the `version` of an installation. A tag such as `1.4.0` or `v1.4.0` is a version. A tag such as `1.4` or `latest` is not. " +
			"The provider connects to the registry as the `docker` command does, with the credentials of `docker login`.",
		Attributes: map[string]schema.Attribute{
			"repository": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The repository of the bundle, such as `ghcr.io/shop/api`.",
			},
			"version_constraint": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The versions to choose from, as a version constraint of Terraform, such as `~> 1.4` or `>= 1.2, < 2`. A pre-release is only allowed by a constraint that names one. Default: every version except the pre-releases.",
			},
			"version": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The latest version in `versions`.",
			},
			"versions": schema.ListAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "The versions that the constraint allows, written as their tags, the oldest first.",
			},
		},
	}
}

func (d *nemoBundleDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state nemoBundleDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tags, err := d.engine.ListTags(ctx, state.Repository.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("repository"), "Cannot list the versions of the bundle", err.Error())
		return
	}
	versionTags, err := filterVersionTags(tags, state.VersionConstraint.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("version_constraint"), "No version of the bundle", state.Repository.ValueString()+": "+err.Error())
		return
	}

	versions, diags := types.ListValueFrom(ctx, types.StringType, versionTags)
	resp.Diagnostics.Append(diags...)
	state.Versions = versions
	state.Version = types.StringValue(versionTags[len(versionTags)-1])
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// filterVersionTags returns the tags that are complete versions and that the
// constraint allows. The oldest version comes first. Without a constraint, it
// leaves out the pre-releases. It returns an error if no tag remains.
func filterVersionTags(tags []string, constraint string) ([]string, error) {
	var constraints version.Constraints
	if constraint != "" {
		parsedConstraints, err := version.NewConstraint(constraint)
		if err != nil {
			return nil, fmt.Errorf("version_constraint %q: %w", constraint, err)
		}
		constraints = parsedConstraints
	}

	versions := []*version.Version{}
	for _, tag := range tags {
		tagVersion, err := version.NewVersion(tag)
		if err != nil {
			continue
		}
		// Ignore a tag such as 1.4, which moves from one version to the next,
		// and a tag such as 01.2.3, which is not a version.
		if tagVersion.String() != strings.TrimPrefix(tag, "v") {
			continue
		}
		if constraints == nil && tagVersion.Prerelease() != "" {
			continue
		}
		if constraints != nil && !constraints.Check(tagVersion) {
			continue
		}
		versions = append(versions, tagVersion)
	}
	if len(versions) == 0 && constraints == nil {
		return nil, errors.New("no tag is a version. A pre-release needs a version_constraint that names one")
	}
	if len(versions) == 0 {
		return nil, fmt.Errorf("no tag is a version allowed by the constraint %q", constraint)
	}

	slices.SortStableFunc(versions, (*version.Version).Compare)
	versionTags := []string{}
	for _, sortedVersion := range versions {
		versionTags = append(versionTags, sortedVersion.Original())
	}
	return versionTags, nil
}
