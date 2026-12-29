package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/target"
)

// These descriptions are used by several attributes.
const (
	writeOnlyDescription    = "Terraform stores it neither in a plan nor in a state. It needs Terraform 1.11 or OpenTofu 1.11."
	valueVersionDescription = "A version of the value, which can be any text. If it is set, the installations that take the value are upgraded when this version changes, and not when only the value changes. If it is not set, nemo compares a salted digest of the value, which is in the state or in `records`: who reads it can find a short value, such as a PIN."
	timeoutDescription      = "The time that the operation may take for all the installations, such as `30m`. After it, what still runs is stopped. Default: no limit, except the `deadline` of each installer."
)

func (r *nemoStackResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Version: 1,
		MarkdownDescription: "A stack: CNAB bundles that are installed together on one target, in the order of their dependencies. " +
			"Each apply installs the new installations, upgrades those that changed, and uninstalls those that were removed from the configuration.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The name of the stack on its target. If it changes, the stack is replaced: it is destroyed, then created again. Do not use `create_before_destroy`: the create fails if the stack is still there.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stackNameValidator{},
				},
			},
			"remote": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Where the bundles are, for the installations that only have a `version`. It is a template, where `{{ .Component }}` is the name of the installation and `{{ .Version }}` its version, such as `docker://ghcr.io/shop/{{ .Component }}:{{ .Version }}`.",
			},
			"target": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Where the stack runs. If it changes to another Docker or cluster, the stack is replaced: it is uninstalled from the former one, then installed on the new one, without the data of its volumes. Another address of the same one is an update. A change of the provider block replaces nothing: the stack stays on the former one too. A stack whose bundles deploy nothing there, such as DNS records, needs no target: its installers run on the Docker of the provider block.",
				Attributes: map[string]schema.Attribute{
					"orchestrator": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "What deploys the bundles on the target: `compose`, `swarm` or `kubernetes`. The bundles that nemo built need one.",
						Validators: []validator.String{
							stringvalidator.OneOf(r.engine.ListOrchestrators()...),
						},
					},
					"host": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "The address of the Docker of the target: `tcp://`, `ssh://` or `unix://`. With `tcp://`, the TLS files of the provider block are used: this host receives them. If neither `host` nor `context` is set, those of the provider block are used.",
						Validators: []validator.String{
							stringvalidator.LengthAtLeast(1),
							stringvalidator.ConflictsWith(path.MatchRelative().AtParent().AtName("context")),
						},
					},
					"context": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "The name of a docker context, on the machine where Terraform runs. It is used instead of `host`.",
						Validators: []validator.String{
							stringvalidator.LengthAtLeast(1),
						},
					},
					"socket": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "The path of the Docker socket on the target, for the installers that run there. Set it for a rootless Docker, for example. Default: `/var/run/docker.sock`.",
						Validators: []validator.String{
							stringvalidator.LengthAtLeast(1),
						},
					},
					"images": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "How the target gets the images: `registry` if it pulls them from their registry, or `load` if nemo sends them to it. Default: `registry`.",
						Validators: []validator.String{
							stringvalidator.OneOf(target.ImagesRegistry, target.ImagesLoad),
						},
					},
					"volumes": schema.MapNestedAttribute{
						Optional: true,
						MarkdownDescription: "How the target creates the volumes of each `x-nemo-volume` type, by type. `options` and `provision.directory` are templates that are rendered for each volume, with `{{.Stack}}`, `{{.Name}}` and `{{.Options}}`. " +
							"With `provision`, a directory is created in a storage before the volume. Plans and the state show the options: do not put a password in them.",
						Validators: []validator.Map{
							mapvalidator.NoNullValues(),
						},
						NestedObject: schema.NestedAttributeObject{
							Attributes: map[string]schema.Attribute{
								"driver": schema.StringAttribute{
									Optional:            true,
									MarkdownDescription: "The volume driver. Default: `local`.",
								},
								"options": schema.MapAttribute{
									Optional:            true,
									ElementType:         types.StringType,
									MarkdownDescription: "The options of the volume driver.",
								},
								"provision": schema.SingleNestedAttribute{
									Optional:            true,
									MarkdownDescription: "A directory to create before each volume, in the storage that the volume mounts.",
									Attributes: map[string]schema.Attribute{
										"directory": schema.StringAttribute{
											Required:            true,
											MarkdownDescription: "The path of the directory in the storage.",
										},
										"volume": schema.SingleNestedAttribute{
											Required:            true,
											MarkdownDescription: "The volume that gives access to the storage.",
											Attributes: map[string]schema.Attribute{
												"driver": schema.StringAttribute{
													Optional:            true,
													MarkdownDescription: "The volume driver. Default: `local`.",
												},
												"options": schema.MapAttribute{
													Optional:            true,
													ElementType:         types.StringType,
													MarkdownDescription: "The options of the volume driver.",
												},
											},
										},
									},
								},
							},
						},
					},
					"kubernetes": schema.SingleNestedAttribute{
						Optional:            true,
						MarkdownDescription: "The settings of the `kubernetes` orchestrator. The kubeconfig is in `kubernetes` of the provider block.",
						Attributes: map[string]schema.Attribute{
							"context": schema.StringAttribute{
								Optional:            true,
								MarkdownDescription: "The context of the kubeconfig. Default: the one of the provider block, then the current context of the kubeconfig.",
								Validators: []validator.String{
									stringvalidator.LengthAtLeast(1),
								},
							},
						},
					},
				},
			},
			"installer": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "How the installers of the bundles run. Default: on the Docker of the target.",
				Attributes: map[string]schema.Attribute{
					"driver": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "What runs the installers: `docker` runs them on the target, and `kubernetes` as Jobs in a cluster. Default: `docker`. If the target is a cluster, `docker` runs them on the Docker that the `docker` command uses where Terraform runs, and not on the one of the provider block.",
						Validators: []validator.String{
							stringvalidator.OneOf(r.engine.ListDrivers()...),
						},
					},
					"deadline": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "The time that one installer may run, such as `30m`. After it, nemo stops the installer, and its run has failed. Default: `1h`. An action of a bundle that nemo built also stops after 5 minutes: the parameter `nemo-timeout` of the installation changes this.",
						Validators: []validator.String{
							durationValidator{},
						},
					},
					"kubernetes": schema.SingleNestedAttribute{
						Optional:            true,
						MarkdownDescription: "The settings of the `kubernetes` driver. The kubeconfig is in `installer.kubernetes` of the provider block, not in its `kubernetes`.",
						Attributes: map[string]schema.Attribute{
							"namespace": schema.StringAttribute{
								Required:            true,
								MarkdownDescription: "The namespace of the Jobs.",
							},
							"context": schema.StringAttribute{
								Optional:            true,
								MarkdownDescription: "The context of the kubeconfig. Default: the one of the provider block, then the current context of the kubeconfig.",
								Validators: []validator.String{
									stringvalidator.LengthAtLeast(1),
								},
							},
							"ttl": schema.StringAttribute{
								Optional:            true,
								MarkdownDescription: "How long the cluster keeps a Job after its end, such as `2h`. Default: the `deadline`.",
								Validators: []validator.String{
									durationValidator{},
								},
							},
							"grace_period": schema.StringAttribute{
								Optional:            true,
								MarkdownDescription: "How long an installer has to end when nemo stops it. Default: `30s`.",
								Validators: []validator.String{
									durationValidator{},
								},
							},
							"gill_image": schema.StringAttribute{
								Optional:            true,
								MarkdownDescription: "The image of gill, for the bundles that nemo did not build, such as a copy in your registry. Default: `ghcr.io/sntns/gill`.",
							},
						},
					},
				},
			},
			"networks": schema.MapNestedAttribute{
				Optional: true,
				MarkdownDescription: "Changes to the networks of the bundles, by their key in the bundles. `default` is the network of the services that name none. What is set here is merged over what the bundle declares. " +
					"If a network changes, it is created again, and the services of the stack on it stop during this time.",
				Validators: []validator.Map{
					mapvalidator.NoNullValues(),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "The name on the target. Default: `<stack>_<key>`, or the key if `external` is true.",
						},
						"external": schema.BoolAttribute{
							Optional:            true,
							MarkdownDescription: "If true, the network exists already, and is never created or removed. Only `name` can be set with it.",
						},
						"driver": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "The network driver. It also replaces the options of the bundle.",
						},
						"driver_opts": schema.MapAttribute{
							Optional:            true,
							ElementType:         types.StringType,
							MarkdownDescription: "The options of the network driver. Plans and the state show them: do not put a password in them.",
						},
						"internal": schema.BoolAttribute{
							Optional:            true,
							MarkdownDescription: "If true, the network has no access to the outside.",
						},
						"attachable": schema.BoolAttribute{
							Optional:            true,
							MarkdownDescription: "If true, containers that are not services can join the network, on a Swarm.",
						},
						"enable_ipv4": schema.BoolAttribute{
							Optional:            true,
							MarkdownDescription: "Whether the network has IPv4.",
						},
						"enable_ipv6": schema.BoolAttribute{
							Optional:            true,
							MarkdownDescription: "Whether the network has IPv6.",
						},
						"ipam": schema.SingleNestedAttribute{
							Optional:            true,
							MarkdownDescription: "How the addresses of the network are given.",
							Attributes: map[string]schema.Attribute{
								"driver": schema.StringAttribute{
									Optional:            true,
									MarkdownDescription: "What gives the addresses. Default: `default`.",
								},
								"options": schema.MapAttribute{
									Optional:            true,
									ElementType:         types.StringType,
									MarkdownDescription: "The options of this driver. Plans and the state show them: do not put a password in them.",
								},
								"config": schema.ListNestedAttribute{
									Optional:            true,
									MarkdownDescription: "The subnets of the network.",
									Validators: []validator.List{
										listvalidator.NoNullValues(),
									},
									NestedObject: schema.NestedAttributeObject{
										Attributes: map[string]schema.Attribute{
											"subnet": schema.StringAttribute{
												Optional:            true,
												MarkdownDescription: "The subnet, such as `10.20.0.0/20`.",
											},
											"ip_range": schema.StringAttribute{
												Optional:            true,
												MarkdownDescription: "The part of the subnet for the containers.",
											},
											"gateway": schema.StringAttribute{
												Optional:            true,
												MarkdownDescription: "The address of the gateway.",
											},
											"aux_addresses": schema.MapAttribute{
												Optional:            true,
												ElementType:         types.StringType,
												MarkdownDescription: "Addresses that Docker must not give, by name.",
											},
										},
									},
								},
							},
						},
						"labels": schema.MapAttribute{
							Optional:            true,
							ElementType:         types.StringType,
							MarkdownDescription: "Labels to add.",
						},
					},
				},
			},
			"volumes": schema.MapNestedAttribute{
				Optional: true,
				MarkdownDescription: "Changes to the volumes of the bundles, by their key in the bundles. What is set here is merged over what the bundle declares. " +
					"A volume that exists keeps its settings, because its data would be lost: such a change is an error. To say how the target creates all the volumes of a type, use `target.volumes`.",
				Validators: []validator.Map{
					mapvalidator.NoNullValues(),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "The name on the target.",
						},
						"external": schema.BoolAttribute{
							Optional:            true,
							MarkdownDescription: "If true, the volume exists already, and is never created or removed. Only `name` can be set with it.",
						},
						"driver": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "The volume driver. It replaces the type that the bundle asks for.",
						},
						"driver_opts": schema.MapAttribute{
							Optional:            true,
							ElementType:         types.StringType,
							MarkdownDescription: "The options of the volume driver. Plans and the state show them: do not put a password in them.",
						},
						"labels": schema.MapAttribute{
							Optional:            true,
							ElementType:         types.StringType,
							MarkdownDescription: "Labels to add.",
						},
					},
				},
			},
			"records": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Where the records of the stack are, which say what is installed: a folder, such as `./records`, or `s3://BUCKET/PREFIX`. The `nemo` command and other configurations can read them there. Who can write there can run a program on the Docker, even with a plan, and receive the secrets of the provider block and the `docker login` of the user who runs Terraform: protect this location like a Terraform state. Default: the Terraform state, in `records_json`.",
			},

			// Inputs of every installation
			"parameters": schema.MapAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Parameters, by name, for every installation whose bundle declares them. Those of an installation replace them. The state has their values, and errors and logs can show them, even those of a sensitive variable: put a secret in `parameters_wo`.",
			},
			"parameters_wo": schema.MapAttribute{
				Optional:            true,
				Sensitive:           true,
				WriteOnly:           true,
				ElementType:         types.StringType,
				MarkdownDescription: "Secret parameters, by name, for every installation whose bundle declares them. Those of an installation replace them. " + writeOnlyDescription,
				Validators: []validator.Map{
					otherNamesValidator{otherAttribute: "parameters"},
				},
			},
			"parameters_wo_version": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: valueVersionDescription,
				Validators: []validator.String{
					stringvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("parameters_wo")),
				},
			},
			"credentials": schema.MapNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Credentials, by name, for every installation whose bundle declares them. Those of an installation replace them. A destroy only uses those of the provider block.",
				Validators: []validator.Map{
					mapvalidator.NoNullValues(),
				},
				NestedObject: schema.NestedAttributeObject{
					Validators: []validator.Object{exactlyOneOfValidator{attributeNames: sourceNames}},
					Attributes: credentialAttributes(),
				},
			},

			// Installations
			"installations": schema.MapNestedAttribute{
				Required:            true,
				MarkdownDescription: "The installations of the stack, by name.",
				Validators: []validator.Map{
					mapvalidator.NoNullValues(),
				},
				NestedObject: schema.NestedAttributeObject{
					Validators: []validator.Object{
						exactlyOneOfValidator{attributeNames: []string{"version", "file", "external"}},
					},
					Attributes: map[string]schema.Attribute{
						"version": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "The version of the bundle, in `remote` or in `repository`.",
						},
						"repository": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "The repository of the bundle, such as `ghcr.io/shop/api`. It is used instead of `remote`.",
						},
						"file": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "The path of a `bundle.json`, or `oci:` and the path of an OCI layout, on the machine where Terraform runs. It is used instead of `version`.",
						},
						"parameters": schema.MapAttribute{
							Optional:            true,
							ElementType:         types.StringType,
							MarkdownDescription: "Parameters of this installation, by name. They replace those of the stack. The state has their values, and errors and logs can show them, even those of a sensitive variable: put a secret in `parameters_wo`.",
						},
						"parameters_wo": schema.MapAttribute{
							Optional:            true,
							Sensitive:           true,
							WriteOnly:           true,
							ElementType:         types.StringType,
							MarkdownDescription: "Secret parameters of this installation, by name. They replace those of the stack. " + writeOnlyDescription,
							Validators: []validator.Map{
								otherNamesValidator{otherAttribute: "parameters"},
							},
						},
						"parameters_wo_version": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: valueVersionDescription,
							Validators: []validator.String{
								stringvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("parameters_wo")),
							},
						},
						"credentials": schema.MapNestedAttribute{
							Optional:            true,
							MarkdownDescription: "Credentials of this installation, by name. They replace those of the stack.",
							Validators: []validator.Map{
								mapvalidator.NoNullValues(),
							},
							NestedObject: schema.NestedAttributeObject{
								Validators: []validator.Object{exactlyOneOfValidator{attributeNames: sourceNames}},
								Attributes: credentialAttributes(),
							},
						},
						"dependencies": schema.MapAttribute{
							Optional:            true,
							ElementType:         types.StringType,
							MarkdownDescription: "The installation that provides each dependency of the bundle, by the name of the dependency in the bundle. It is only needed if several installations can provide it, or if none has the name of the required bundle.",
						},
						"override": schema.StringAttribute{
							Optional:            true,
							MarkdownDescription: "A compose document, in YAML, that is merged into the compose files of the bundle, such as `file(\"proxy.override.yaml\")`. The bundle must be built by nemo. The document cannot add a service or change an image. If its secrets or its configs read a variable that the bundle does not have, such as `TLS_KEY`, give the value as a credential: `tls-key`.",
						},
						"external": schema.SingleNestedAttribute{
							Optional:            true,
							MarkdownDescription: "Declares that this installation is provided outside of the stack, such as a managed database. Nothing is deployed for it, and the bundles that require it use the outputs that are given here. If the stack had installed it, it is uninstalled.",
							Attributes: map[string]schema.Attribute{
								"repository": schema.StringAttribute{
									Optional:            true,
									MarkdownDescription: "The repository of the bundle that this installation replaces, which the other bundles require. It is only needed if the installation does not have the name of that bundle.",
								},
								"outputs": schema.MapNestedAttribute{
									Optional:            true,
									MarkdownDescription: "The outputs of this installation, by name. Each one is read where Terraform runs, from one source. A destroy only has those of `value`: if a bundle needs another one to uninstall, give this parameter in the provider block.",
									Validators: []validator.Map{
										mapvalidator.NoNullValues(),
									},
									NestedObject: schema.NestedAttributeObject{
										Validators: []validator.Object{exactlyOneOfValidator{attributeNames: sourceNames}},
										Attributes: sourceAttributes(),
									},
								},
							},
						},
						"digest": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "The digest of the bundle.",
						},
						"last_run": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "How the last run of the installation ended, such as `upgrade succeeded`. A plan that runs the installation shows it as known after apply.",
						},
					},
				},
			},

			// Operations
			"remove_volumes_on_destroy": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "If true, a destroy also removes the volumes of the stack, with their data. A destroy reads it in the state: apply it before the destroy. Default: false, and the next install uses the volumes again.",
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{
				Create:            true,
				CreateDescription: timeoutDescription,
				Update:            true,
				UpdateDescription: timeoutDescription,
				Delete:            true,
				DeleteDescription: timeoutDescription,
			}),

			// Results
			"records_json": schema.StringAttribute{
				Computed:            true,
				Sensitive:           true,
				MarkdownDescription: "The records of the stack, in JSON, with the outputs in clear. It is null if `records` is set. To know what is installed, read `installed` and `last_run`.",
			},
			"installed": schema.MapAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "The version of each installation of the records. An installation that was removed from the configuration is also there, until the next apply uninstalls it.",
			},
			"installed_on": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The Docker or the cluster where the last apply installed the stack, by its own identity, such as `swarm k2x9`. It is null for a stack that never had a target. After an import, it is null until the first apply.",
			},
			"outputs": schema.MapAttribute{
				Computed:            true,
				Sensitive:           true,
				ElementType:         outputsElementType,
				MarkdownDescription: "The outputs of each installed bundle, by installation, such as `nemo_stack.shop.outputs[\"database\"][\"url\"]`.",
			},
			"manifest": schema.StringAttribute{
				Computed:  true,
				Sensitive: true,
				MarkdownDescription: "The manifest of the stack, in YAML, for `nemo stack import`. The `nemo` command can then show the services of the stack, their logs and, if `records` is set, what is installed. " +
					"It has no secret: where the configuration gives a value itself, the manifest names an environment variable to set, such as `SHOP_CREDENTIALS_VENDOR_TOKEN`. Its relative paths stay relative: import it from the folder where Terraform runs.",
			},
		},
	}
}

// sourceNames has the attributes of sourceAttributes.
var sourceNames = []string{"env", "path", "command", "value", "value_wo"}

func sourceAttributes() map[string]schema.Attribute {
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
			MarkdownDescription: "The value itself. Terraform stores it in the state.",
		},
		"value_wo": schema.StringAttribute{
			Optional:            true,
			Sensitive:           true,
			WriteOnly:           true,
			MarkdownDescription: "The value itself. " + writeOnlyDescription,
		},
	}
}

func credentialAttributes() map[string]schema.Attribute {
	attributes := sourceAttributes()
	attributes["value_wo_version"] = schema.StringAttribute{
		Optional:            true,
		MarkdownDescription: valueVersionDescription + " It can also be set with the other sources.",
	}
	return attributes
}
