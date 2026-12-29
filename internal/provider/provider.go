// Package provider is the Terraform provider of nemo.
package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/manifest"
)

var (
	_ provider.Provider                  = (*nemoProvider)(nil)
	_ provider.ProviderWithListResources = (*nemoProvider)(nil)
)

type nemoProvider struct {
	version string
	// engine is here from the start, and not only after Configure: the schemas
	// have the names of its orchestrators and of its drivers.
	engine *engine.Engine
}

// nemoProviderData has the content of the provider block, for the resources.
// Terraform evaluates this block for each operation, also for a destroy, and
// never writes it in a state. So an uninstall finds its secrets here.
type nemoProviderData struct {
	// host and context are the Docker of the stacks that do not set theirs.
	host    types.String
	context types.String
	tls     *manifest.TLS
	// targetKubernetes is the cluster of the stacks on Kubernetes, and
	// installerKubernetes the one where installers run as Jobs.
	targetKubernetes    *providerKubernetesModel
	installerKubernetes *providerKubernetesModel
	callerInputs        manifest.CallerInputs
	// hasUnknownValues is true if a value of the block is only known during the
	// apply. The other fields are then empty, and nemo cannot plan any stack.
	hasUnknownValues bool
}

// New returns a function that creates the provider with this engine. The engine
// has the plugins of builtins, or those of a test.
func New(version string, nemoEngine *engine.Engine) func() provider.Provider {
	return func() provider.Provider {
		return &nemoProvider{
			version: version,
			engine:  nemoEngine,
		}
	}
}

func (p *nemoProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "nemo"
	resp.Version = p.version
}

func (p *nemoProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	if !req.Config.Raw.IsFullyKnown() {
		resp.ResourceData = &nemoProviderData{hasUnknownValues: true}
		return
	}
	var configuration nemoProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &configuration)...)
	if resp.Diagnostics.HasError() {
		return
	}

	providerData := &nemoProviderData{
		host:             configuration.Host,
		context:          configuration.Context,
		targetKubernetes: configuration.Kubernetes,
		callerInputs: manifest.CallerInputs{
			AllStacks: manifest.Inputs{
				Credentials: expandProviderCredentials(configuration.Credentials),
				Parameters:  expandSecretParameters(configuration.Parameters, types.StringNull()),
			},
			Installations: map[string]manifest.Inputs{},
		},
	}
	if configuration.TLS != nil {
		providerData.tls = &manifest.TLS{
			CA:   expandProviderSource(configuration.TLS.CA),
			Cert: expandProviderSource(configuration.TLS.Cert),
			Key:  expandProviderSource(configuration.TLS.Key),
		}
	}
	if configuration.Installer != nil {
		providerData.installerKubernetes = configuration.Installer.Kubernetes
	}
	for name, installation := range configuration.Installations {
		providerData.callerInputs.Installations[name] = manifest.Inputs{
			Credentials: expandProviderCredentials(installation.Credentials),
			Parameters:  expandSecretParameters(installation.Parameters, types.StringNull()),
		}
	}
	resp.ResourceData = providerData
}

func (p *nemoProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource { return NewNemoStackResource(p.engine) },
	}
}

func (p *nemoProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		func() datasource.DataSource { return NewNemoBundleDataSource(p.engine) },
		func() datasource.DataSource { return NewNemoStackDataSource(p.engine) },
	}
}

func (p *nemoProvider) ListResources(context.Context) []func() list.ListResource {
	return []func() list.ListResource{
		func() list.ListResource { return NewNemoStackListResource(p.engine) },
	}
}
