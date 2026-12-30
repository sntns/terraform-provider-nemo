package provider

import (
	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/target"
)

type nemoStackResourceModel struct {
	// leftTargetIDs are the targets that the stack left with an update, and where the records
	// still have it: an update can go back to them. They are saved in the private state.
	leftTargetIDs []records.TargetID

	Name                   types.String                 `tfsdk:"name"`
	Remote                 types.String                 `tfsdk:"remote"`
	Target                 *stackTargetModel            `tfsdk:"target"`
	Installer              *stackInstallerModel         `tfsdk:"installer"`
	Networks               map[string]networkModel      `tfsdk:"networks"`
	Volumes                map[string]volumeModel       `tfsdk:"volumes"`
	Records                types.String                 `tfsdk:"records"`
	Parameters             map[string]types.String      `tfsdk:"parameters"`
	ParametersWO           map[string]types.String      `tfsdk:"parameters_wo"`
	ParametersWOVersion    types.String                 `tfsdk:"parameters_wo_version"`
	Credentials            map[string]credentialModel   `tfsdk:"credentials"`
	Installations          map[string]installationModel `tfsdk:"installations"`
	RemoveVolumesOnDestroy types.Bool                   `tfsdk:"remove_volumes_on_destroy"`
	Timeouts               timeouts.Value               `tfsdk:"timeouts"`
	RecordsJSON            types.String                 `tfsdk:"records_json"`
	Installed              types.Map                    `tfsdk:"installed"`
	InstalledOn            types.String                 `tfsdk:"installed_on"`
	Outputs                types.Map                    `tfsdk:"outputs"`
	Manifest               types.String                 `tfsdk:"manifest"`
}

// lastAppliedTargetID returns the target that the last apply installed the stack on. It is
// empty for a stack that was imported and not applied yet. The records are not enough to
// know it, because they may have the stack on several targets.
func (m nemoStackResourceModel) lastAppliedTargetID() records.TargetID {
	return target.ParseIdentity(m.InstalledOn.ValueString())
}

// previousTargetIDs returns the target of the last apply, then those that the stack left
// before. What is there belongs to this resource, and not to somebody else.
func (m nemoStackResourceModel) previousTargetIDs() []records.TargetID {
	if m.lastAppliedTargetID().IsZero() {
		return m.leftTargetIDs
	}
	return append([]records.TargetID{m.lastAppliedTargetID()}, m.leftTargetIDs...)
}

type stackTargetModel struct {
	Orchestrator types.String                `tfsdk:"orchestrator"`
	Host         types.String                `tfsdk:"host"`
	Context      types.String                `tfsdk:"context"`
	Socket       types.String                `tfsdk:"socket"`
	Images       types.String                `tfsdk:"images"`
	Volumes      map[string]volumeTypeModel  `tfsdk:"volumes"`
	Kubernetes   *stackTargetKubernetesModel `tfsdk:"kubernetes"`
}

type stackTargetKubernetesModel struct {
	Context types.String `tfsdk:"context"`
}

type volumeTypeModel struct {
	Driver    types.String            `tfsdk:"driver"`
	Options   map[string]types.String `tfsdk:"options"`
	Provision *volumeProvisionModel   `tfsdk:"provision"`
}

type volumeProvisionModel struct {
	Directory types.String      `tfsdk:"directory"`
	Volume    volumeDriverModel `tfsdk:"volume"`
}

type volumeDriverModel struct {
	Driver  types.String            `tfsdk:"driver"`
	Options map[string]types.String `tfsdk:"options"`
}

type networkModel struct {
	Name       types.String            `tfsdk:"name"`
	External   types.Bool              `tfsdk:"external"`
	Driver     types.String            `tfsdk:"driver"`
	DriverOpts map[string]types.String `tfsdk:"driver_opts"`
	Internal   types.Bool              `tfsdk:"internal"`
	Attachable types.Bool              `tfsdk:"attachable"`
	EnableIPv4 types.Bool              `tfsdk:"enable_ipv4"`
	EnableIPv6 types.Bool              `tfsdk:"enable_ipv6"`
	IPAM       *networkIPAMModel       `tfsdk:"ipam"`
	Labels     map[string]types.String `tfsdk:"labels"`
}

type networkIPAMModel struct {
	Driver  types.String            `tfsdk:"driver"`
	Options map[string]types.String `tfsdk:"options"`
	Config  []networkIPAMPoolModel  `tfsdk:"config"`
}

type networkIPAMPoolModel struct {
	Subnet       types.String            `tfsdk:"subnet"`
	IPRange      types.String            `tfsdk:"ip_range"`
	Gateway      types.String            `tfsdk:"gateway"`
	AuxAddresses map[string]types.String `tfsdk:"aux_addresses"`
}

type volumeModel struct {
	Name       types.String            `tfsdk:"name"`
	External   types.Bool              `tfsdk:"external"`
	Driver     types.String            `tfsdk:"driver"`
	DriverOpts map[string]types.String `tfsdk:"driver_opts"`
	Labels     map[string]types.String `tfsdk:"labels"`
}

type stackInstallerModel struct {
	Driver     types.String                   `tfsdk:"driver"`
	Deadline   types.String                   `tfsdk:"deadline"`
	Kubernetes *stackInstallerKubernetesModel `tfsdk:"kubernetes"`
}

type stackInstallerKubernetesModel struct {
	Namespace   types.String `tfsdk:"namespace"`
	Context     types.String `tfsdk:"context"`
	TTL         types.String `tfsdk:"ttl"`
	GracePeriod types.String `tfsdk:"grace_period"`
	GillImage   types.String `tfsdk:"gill_image"`
}

type installationModel struct {
	Version             types.String               `tfsdk:"version"`
	Repository          types.String               `tfsdk:"repository"`
	File                types.String               `tfsdk:"file"`
	Parameters          map[string]types.String    `tfsdk:"parameters"`
	ParametersWO        map[string]types.String    `tfsdk:"parameters_wo"`
	ParametersWOVersion types.String               `tfsdk:"parameters_wo_version"`
	Credentials         map[string]credentialModel `tfsdk:"credentials"`
	Dependencies        map[string]types.String    `tfsdk:"dependencies"`
	Override            types.String               `tfsdk:"override"`
	External            *externalModel             `tfsdk:"external"`
	Digest              types.String               `tfsdk:"digest"`
	LastRun             types.String               `tfsdk:"last_run"`
}

type externalModel struct {
	Repository types.String           `tfsdk:"repository"`
	Outputs    map[string]sourceModel `tfsdk:"outputs"`
}

type credentialModel struct {
	sourceModel
	ValueWOVersion types.String `tfsdk:"value_wo_version"`
}

// sourceModel tells where to read a value. Exactly one of its attributes is
// set.
type sourceModel struct {
	Env     types.String `tfsdk:"env"`
	Path    types.String `tfsdk:"path"`
	Command types.String `tfsdk:"command"`
	Value   types.String `tfsdk:"value"`
	ValueWO types.String `tfsdk:"value_wo"`
}

// outputsElementType is the type of the outputs of one installation.
var outputsElementType = types.MapType{ElemType: types.StringType}
