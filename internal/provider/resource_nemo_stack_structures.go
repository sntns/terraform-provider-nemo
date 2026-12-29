package provider

import (
	"encoding/json"
	"maps"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/cnabio/cnab-go/secrets/host"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/manifest"
	"github.com/sntns/nemo/pkg/target"
)

// kubernetesName is the name of the orchestrator and of the driver that have
// settings.
const kubernetesName = "kubernetes"

// expandConfiguration returns the manifest of a configuration, with its
// write-only values. It does not set Records.
func (r *nemoStackResource) expandConfiguration(configuration nemoStackResourceModel) *manifest.Manifest {
	stackManifest := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		File:          "the configuration",
		Name:          configuration.Name.ValueString(),
		Remote:        configuration.Remote.ValueString(),
		Target:        r.expandTarget(configuration.Target),
		Installer:     r.expandInstaller(configuration.Installer),
		Networks:      expandNetworks(configuration.Networks),
		Volumes:       expandVolumes(configuration.Volumes),
		Parameters:    expandParameters(configuration.Parameters, configuration.ParametersWO, configuration.ParametersWOVersion),
		Credentials:   expandCredentials(configuration.Credentials),
	}

	for _, name := range slices.Sorted(maps.Keys(configuration.Installations)) {
		model := configuration.Installations[name]
		installation := manifest.Installation{
			Name: name,
			Bundle: manifest.BundleRef{
				Version:    model.Version.ValueString(),
				Repository: model.Repository.ValueString(),
				File:       model.File.ValueString(),
				Digest:     model.Digest.ValueString(),
			},
			Parameters:   expandParameters(model.Parameters, model.ParametersWO, model.ParametersWOVersion),
			Credentials:  expandCredentials(model.Credentials),
			Dependencies: expandTexts(model.Dependencies),
			Override:     model.Override.ValueString(),
		}
		if model.External == nil {
			installation.Sensitive = slices.Concat(
				slices.Sorted(maps.Keys(expandTexts(model.ParametersWO))),
				slices.Sorted(maps.Keys(expandTexts(configuration.ParametersWO))),
			)
		} else {
			installation.External = &manifest.External{
				Repository: model.External.Repository.ValueString(),
				Outputs:    map[string]manifest.Source{},
			}
			for outputName, output := range model.External.Outputs {
				source := expandSource(output)
				if source != nil {
					installation.External.Outputs[outputName] = *source
				}
			}
		}
		stackManifest.Installations = append(stackManifest.Installations, installation)
	}
	return stackManifest
}

// expandState returns the manifest of a state, for an operation that has no
// configuration, such as a destroy. A state has no write-only values.
//
// It leaves out the sources of the state, such as { path = "FILE" }. Otherwise,
// somebody who can write the state could choose what is read on the machine
// that runs the destroy. So the credentials only come from the provider block.
func (r *nemoStackResource) expandState(state nemoStackResourceModel) *manifest.Manifest {
	stackManifest := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		File:          "the configuration",
		Name:          state.Name.ValueString(),
		Remote:        state.Remote.ValueString(),
		Target:        r.expandTarget(state.Target),
		Installer:     r.expandInstaller(state.Installer),
		Networks:      expandNetworks(state.Networks),
		Volumes:       expandVolumes(state.Volumes),
		Parameters:    expandParameters(state.Parameters, nil, types.StringNull()),
	}

	for _, name := range slices.Sorted(maps.Keys(state.Installations)) {
		model := state.Installations[name]
		installation := manifest.Installation{
			Name: name,
			Bundle: manifest.BundleRef{
				Version:    model.Version.ValueString(),
				Repository: model.Repository.ValueString(),
				File:       model.File.ValueString(),
				Digest:     model.Digest.ValueString(),
			},
			Parameters:   expandParameters(model.Parameters, nil, types.StringNull()),
			Dependencies: expandTexts(model.Dependencies),
			Override:     model.Override.ValueString(),
		}
		if model.External != nil {
			installation.External = &manifest.External{
				Repository: model.External.Repository.ValueString(),
				Outputs:    map[string]manifest.Source{},
			}
			for outputName, output := range model.External.Outputs {
				source := expandSource(output)
				if source != nil && source.Key == host.SourceValue {
					installation.External.Outputs[outputName] = *source
				}
			}
		}
		stackManifest.Installations = append(stackManifest.Installations, installation)
	}
	return stackManifest
}

// expandTarget returns the target of a stack, with what it does not set and
// that the provider block gives: a Docker, or a cluster. A stack without a
// target also gets the Docker, because its installers run there.
func (r *nemoStackResource) expandTarget(model *stackTargetModel) manifest.Target {
	if model == nil {
		model = &stackTargetModel{}
	}
	stackTarget := manifest.Target{
		Orchestrator: model.Orchestrator.ValueString(),
		Host:         model.Host.ValueString(),
		Context:      model.Context.ValueString(),
		Socket:       model.Socket.ValueString(),
		Images:       model.Images.ValueString(),
		Volumes:      expandVolumeTypes(model.Volumes),
	}

	// Pass the block of the stack even if the orchestrator is another one: nemo
	// then returns an error that says so.
	if stackTarget.Orchestrator == kubernetesName || model.Kubernetes != nil {
		var settings kubernetesSettings
		if r.providerData.targetKubernetes != nil {
			settings.Kubeconfig = expandProviderSource(r.providerData.targetKubernetes.Kubeconfig)
			settings.Context = r.providerData.targetKubernetes.Context.ValueString()
		}
		if model.Kubernetes != nil && !model.Kubernetes.Context.IsNull() {
			settings.Context = model.Kubernetes.Context.ValueString()
		}
		stackTarget.Settings = settings.encode()
	}

	isCluster := stackTarget.Orchestrator != "" && !r.engine.IsDockerTarget(stackTarget)
	if isCluster {
		return stackTarget
	}
	if model.Host.IsNull() && model.Context.IsNull() {
		stackTarget.Host = r.providerData.host.ValueString()
		stackTarget.Context = r.providerData.context.ValueString()
	}
	// The other hosts do not use TLS, and a docker context has its own files, which
	// these would replace.
	host := stackTarget.Host
	if host == "" && stackTarget.Context == "" && stackTarget.Socket == "" {
		host = os.Getenv("DOCKER_HOST")
	}
	if strings.HasPrefix(host, "tcp://") {
		stackTarget.TLS = r.providerData.tls
	}
	return stackTarget
}

// warnConnectionWithoutTLS returns a warning if the configuration gives a tcp:// host
// without TLS. nemo uses the TLS variables of the docker command only with DOCKER_HOST.
func warnConnectionWithoutTLS(stackTarget manifest.Target) diag.Diagnostics {
	var diags diag.Diagnostics
	if !strings.HasPrefix(stackTarget.Host, "tcp://") || stackTarget.TLS != nil {
		return diags
	}
	hostURL, err := url.Parse(stackTarget.Host)
	isLocal := err == nil && (hostURL.Hostname() == "localhost" || net.ParseIP(hostURL.Hostname()).IsLoopback())
	if isLocal {
		return diags // such as the end of an SSH tunnel
	}
	diags.AddAttributeWarning(
		path.Root("target"),
		"nemo connects to "+stackTarget.Host+" without TLS",
		"Who is on the network can read the secrets of the installers, and answer in place of this Docker. "+
			"If it uses TLS, give the files in tls of the provider block: with a host, target.tls, DOCKER_TLS_VERIFY and DOCKER_CERT_PATH are not used.",
	)
	return diags
}

// expandInstaller returns the installer of a stack, with the cluster of the
// provider block if the stack does not set one.
func (r *nemoStackResource) expandInstaller(model *stackInstallerModel) manifest.Installer {
	if model == nil {
		return manifest.Installer{}
	}
	installer := manifest.Installer{
		Driver: model.Driver.ValueString(),
	}
	installer.Deadline, _ = time.ParseDuration(model.Deadline.ValueString()) //nolint:errcheck // validated, and 0 when none is given

	// Pass the block of the stack even if the driver is another one: nemo then
	// returns an error that says so.
	if installer.Driver == kubernetesName || model.Kubernetes != nil {
		var settings kubernetesSettings
		if r.providerData.installerKubernetes != nil {
			settings.Kubeconfig = expandProviderSource(r.providerData.installerKubernetes.Kubeconfig)
			settings.Context = r.providerData.installerKubernetes.Context.ValueString()
		}
		if model.Kubernetes != nil {
			settings.Namespace = model.Kubernetes.Namespace.ValueString()
			settings.TTL = model.Kubernetes.TTL.ValueString()
			settings.GracePeriod = model.Kubernetes.GracePeriod.ValueString()
			settings.GillImage = model.Kubernetes.GillImage.ValueString()
			if !model.Kubernetes.Context.IsNull() {
				settings.Context = model.Kubernetes.Context.ValueString()
			}
		}
		installer.Settings = settings.encode()
	}
	return installer
}

// kubernetesSettings is the block kubernetes of a manifest, in target and in
// installer. A target only has the first two fields.
type kubernetesSettings struct {
	Kubeconfig  *manifest.Source `json:"kubeconfig,omitempty"`
	Context     string           `json:"context,omitempty"`
	Namespace   string           `json:"namespace,omitempty"`
	TTL         string           `json:"ttl,omitempty"`
	GracePeriod string           `json:"gracePeriod,omitempty"`
	GillImage   string           `json:"gillImage,omitempty"`
}

func (s kubernetesSettings) encode() map[string]json.RawMessage {
	document, _ := json.Marshal(s) //nolint:errcheck // texts are always valid JSON
	return map[string]json.RawMessage{kubernetesName: document}
}

func expandNetworks(models map[string]networkModel) map[string]manifest.Network {
	if len(models) == 0 {
		return nil
	}
	networks := map[string]manifest.Network{}
	for key, model := range models {
		network := manifest.Network{
			Name:       model.Name.ValueString(),
			External:   model.External.ValueBoolPointer(),
			Driver:     model.Driver.ValueString(),
			Options:    expandTexts(model.DriverOpts),
			Internal:   model.Internal.ValueBoolPointer(),
			Attachable: model.Attachable.ValueBoolPointer(),
			EnableIPv4: model.EnableIPv4.ValueBoolPointer(),
			EnableIPv6: model.EnableIPv6.ValueBoolPointer(),
			Labels:     expandTexts(model.Labels),
		}
		if model.IPAM != nil {
			network.IPAM = &manifest.IPAM{
				Driver:  model.IPAM.Driver.ValueString(),
				Options: expandTexts(model.IPAM.Options),
			}
			for _, pool := range model.IPAM.Config {
				network.IPAM.Config = append(network.IPAM.Config, manifest.IPAMPool{
					Subnet:             pool.Subnet.ValueString(),
					IPRange:            pool.IPRange.ValueString(),
					Gateway:            pool.Gateway.ValueString(),
					AuxiliaryAddresses: expandTexts(pool.AuxAddresses),
				})
			}
		}
		networks[key] = network
	}
	return networks
}

func expandVolumes(models map[string]volumeModel) map[string]manifest.Volume {
	if len(models) == 0 {
		return nil
	}
	volumes := map[string]manifest.Volume{}
	for key, model := range models {
		volumes[key] = manifest.Volume{
			Name:     model.Name.ValueString(),
			External: model.External.ValueBoolPointer(),
			Driver:   model.Driver.ValueString(),
			Options:  expandTexts(model.DriverOpts),
			Labels:   expandTexts(model.Labels),
		}
	}
	return volumes
}

func expandVolumeTypes(models map[string]volumeTypeModel) map[string]target.VolumeType {
	if len(models) == 0 {
		return nil
	}
	volumeTypes := map[string]target.VolumeType{}
	for name, model := range models {
		volumeType := target.VolumeType{
			VolumeDriver: target.VolumeDriver{
				Driver:  model.Driver.ValueString(),
				Options: expandTexts(model.Options),
			},
		}
		if model.Provision != nil {
			volumeType.Provision = &target.VolumeProvision{
				Directory: model.Provision.Directory.ValueString(),
				Volume: target.VolumeDriver{
					Driver:  model.Provision.Volume.Driver.ValueString(),
					Options: expandTexts(model.Provision.Volume.Options),
				},
			}
		}
		volumeTypes[name] = volumeType
	}
	return volumeTypes
}

func expandParameters(parameters, secretParameters map[string]types.String, secretVersion types.String) map[string]manifest.Value {
	values := expandSecretParameters(secretParameters, secretVersion)
	for name, parameter := range expandTexts(parameters) {
		values[name] = manifest.NewLiteralValue(parameter)
	}
	return values
}

func expandSecretParameters(parameters map[string]types.String, version types.String) map[string]manifest.Value {
	values := map[string]manifest.Value{}
	for name, parameter := range expandTexts(parameters) {
		values[name] = manifest.Value{
			Source: &manifest.Source{
				Key:   host.SourceValue,
				Value: parameter,
			},
			Version: version.ValueString(),
		}
	}
	return values
}

// expandCredentials returns the credentials sorted by name, without those that
// have no source.
func expandCredentials(models map[string]credentialModel) []manifest.Credential {
	var credentials []manifest.Credential
	for _, name := range slices.Sorted(maps.Keys(models)) {
		source := expandSource(models[name].sourceModel)
		if source == nil {
			continue
		}
		credentials = append(credentials, manifest.Credential{
			Name:    name,
			Source:  *source,
			Version: models[name].ValueWOVersion.ValueString(),
		})
	}
	return credentials
}

// expandSource returns the source that a model describes, or nil if every
// attribute is null.
func expandSource(model sourceModel) *manifest.Source {
	switch {
	case !model.ValueWO.IsNull():
		return &manifest.Source{Key: host.SourceValue, Value: model.ValueWO.ValueString()}
	case !model.Value.IsNull():
		return &manifest.Source{Key: host.SourceValue, Value: model.Value.ValueString()}
	case !model.Env.IsNull():
		return &manifest.Source{Key: host.SourceEnv, Value: model.Env.ValueString()}
	case !model.Path.IsNull():
		return &manifest.Source{Key: host.SourcePath, Value: model.Path.ValueString()}
	case !model.Command.IsNull():
		return &manifest.Source{Key: host.SourceCommand, Value: model.Command.ValueString()}
	default:
		return nil
	}
}

// expandTexts returns the values that are not null. A value is null, for
// example, if it comes from an optional variable that is not set.
func expandTexts(values map[string]types.String) map[string]string {
	texts := map[string]string{}
	for name, value := range values {
		if !value.IsNull() {
			texts[name] = value.ValueString()
		}
	}
	return texts
}
