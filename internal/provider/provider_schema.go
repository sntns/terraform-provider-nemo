package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func (p *nemoProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Deploys stacks of [CNAB](https://cnab.io) bundles with [nemo](https://github.com/sntns/nemo), on a Docker engine, a Docker Swarm or a Kubernetes cluster. " +
			"Terraform reads the provider block for every operation, also for a destroy, and never writes the values of its secrets in a state: give here the secrets that an uninstall needs.",
		Attributes: map[string]schema.Attribute{
			// Docker of the stacks
			"host": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The address of the Docker of the stacks whose `target` is not a cluster, and has neither `host` nor `context`: `tcp://`, `ssh://` or `unix://`. Default: the Docker that the `docker` command uses where Terraform runs.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
					stringvalidator.ConflictsWith(path.MatchRoot("context")),
				},
			},
			"context": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The name of a docker context, on the machine where Terraform runs. It is used instead of `host`.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"tls": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "The TLS files of the `tcp://` hosts, in PEM: `host`, and the `target.host` of a stack. They are not used with a docker context, which has its own. nemo also gives them to the installers that deploy on the target.",
				Attributes: map[string]schema.Attribute{
					"ca": schema.SingleNestedAttribute{
						Optional:            true,
						MarkdownDescription: "The CA that signed the certificate of the host. Default: the CAs of the system.",
						Validators:          []validator.Object{exactlyOneOfValidator{attributeNames: providerSourceNames}},
						Attributes:          providerSourceAttributes(),
					},
					"cert": schema.SingleNestedAttribute{
						Optional:            true,
						MarkdownDescription: "The certificate of the client.",
						Validators: []validator.Object{
							exactlyOneOfValidator{attributeNames: providerSourceNames},
							objectvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("key")),
						},
						Attributes: providerSourceAttributes(),
					},
					"key": schema.SingleNestedAttribute{
						Optional:            true,
						MarkdownDescription: "The key of the client.",
						Validators: []validator.Object{
							exactlyOneOfValidator{attributeNames: providerSourceNames},
							objectvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("cert")),
						},
						Attributes: providerSourceAttributes(),
					},
				},
			},

			// Clusters
			"kubernetes": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "The cluster of the stacks whose `target.orchestrator` is `kubernetes`.",
				Attributes:          providerKubernetesAttributes(),
			},
			"installer": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "How the installers of the bundles run.",
				Attributes: map[string]schema.Attribute{
					"kubernetes": schema.SingleNestedAttribute{
						Optional:            true,
						MarkdownDescription: "The cluster where the installers run as Jobs, for the stacks whose `installer.driver` is `kubernetes`. It is set apart from `kubernetes`, even if it is the same cluster.",
						Attributes:          providerKubernetesAttributes(),
					},
				},
			},

			// Inputs of the installations
			"credentials": schema.MapNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Credentials, by name, for every installation of every stack whose bundle declares them. Those of a stack and of its installations replace them. They are the only ones that a destroy can use, with those of `installations` in this block.",
				Validators: []validator.Map{
					mapvalidator.NoNullValues(),
				},
				NestedObject: schema.NestedAttributeObject{
					Validators: []validator.Object{exactlyOneOfValidator{attributeNames: providerSourceNames}},
					Attributes: providerSourceAttributes(),
				},
			},
			"parameters": schema.MapAttribute{
				Optional:            true,
				Sensitive:           true,
				ElementType:         types.StringType,
				MarkdownDescription: "Parameters, by name, for every installation of every stack whose bundle declares them. nemo treats them all as secrets. Those of a stack and of its installations replace them.",
			},
			"installations": schema.MapNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Inputs for the installations that have this name, in every stack. They are only needed if two bundles take different values under the same name.",
				Validators: []validator.Map{
					mapvalidator.NoNullValues(),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"credentials": schema.MapNestedAttribute{
							Optional:            true,
							MarkdownDescription: "Credentials of the installation, by name. They replace those that the stack gives to all its installations, and those that the stack gives to this installation replace them.",
							Validators: []validator.Map{
								mapvalidator.NoNullValues(),
							},
							NestedObject: schema.NestedAttributeObject{
								Validators: []validator.Object{exactlyOneOfValidator{attributeNames: providerSourceNames}},
								Attributes: providerSourceAttributes(),
							},
						},
						"parameters": schema.MapAttribute{
							Optional:            true,
							Sensitive:           true,
							ElementType:         types.StringType,
							MarkdownDescription: "Parameters of the installation, by name. nemo treats them all as secrets. They replace those that the stack gives to all its installations, and those that the stack gives to this installation replace them.",
						},
					},
				},
			},
		},
	}
}

func providerKubernetesAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"kubeconfig": schema.SingleNestedAttribute{
			Optional:            true,
			MarkdownDescription: "The kubeconfig, read from one source. Default: the one that `kubectl` uses where Terraform runs.",
			Validators:          []validator.Object{exactlyOneOfValidator{attributeNames: providerSourceNames}},
			Attributes:          providerSourceAttributes(),
		},
		"context": schema.StringAttribute{
			Optional:            true,
			MarkdownDescription: "A context of the kubeconfig, for the stacks that do not set theirs. Default: the current context of the kubeconfig.",
			Validators: []validator.String{
				stringvalidator.LengthAtLeast(1),
			},
		},
	}
}

// providerSourceNames has the attributes of providerSourceAttributes.
var providerSourceNames = []string{"env", "path", "command", "value"}

func providerSourceAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"env": schema.StringAttribute{
			Optional:            true,
			MarkdownDescription: "The name of an environment variable that has the value, where Terraform runs.",
		},
		"path": schema.StringAttribute{
			Optional:            true,
			MarkdownDescription: "The path of a file that has the value.",
		},
		"command": schema.StringAttribute{
			Optional:            true,
			MarkdownDescription: "A command that prints the value.",
		},
		"value": schema.StringAttribute{
			Optional:            true,
			Sensitive:           true,
			MarkdownDescription: "The value itself, which can be ephemeral.",
		},
	}
}
