package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type nemoProviderModel struct {
	Host          types.String                         `tfsdk:"host"`
	Context       types.String                         `tfsdk:"context"`
	TLS           *providerTLSModel                    `tfsdk:"tls"`
	Kubernetes    *providerKubernetesModel             `tfsdk:"kubernetes"`
	Installer     *providerInstallerModel              `tfsdk:"installer"`
	Credentials   map[string]providerSourceModel       `tfsdk:"credentials"`
	Parameters    map[string]types.String              `tfsdk:"parameters"`
	Installations map[string]providerInstallationModel `tfsdk:"installations"`
}

type providerTLSModel struct {
	CA   *providerSourceModel `tfsdk:"ca"`
	Cert *providerSourceModel `tfsdk:"cert"`
	Key  *providerSourceModel `tfsdk:"key"`
}

type providerKubernetesModel struct {
	Kubeconfig *providerSourceModel `tfsdk:"kubeconfig"`
	Context    types.String         `tfsdk:"context"`
}

type providerInstallerModel struct {
	Kubernetes *providerKubernetesModel `tfsdk:"kubernetes"`
}

type providerInstallationModel struct {
	Credentials map[string]providerSourceModel `tfsdk:"credentials"`
	Parameters  map[string]types.String        `tfsdk:"parameters"`
}

// providerSourceModel tells where to read a value. Exactly one of its
// attributes is set.
type providerSourceModel struct {
	Env     types.String `tfsdk:"env"`
	Path    types.String `tfsdk:"path"`
	Command types.String `tfsdk:"command"`
	Value   types.String `tfsdk:"value"`
}
