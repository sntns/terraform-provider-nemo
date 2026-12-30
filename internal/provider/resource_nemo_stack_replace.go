package provider

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/errdefs"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/records/memory"
)

// isReplacedOnTarget reports whether the resource gives another target than the one of
// the last apply. Terraform then destroys the stack on the former target and creates it
// on the new one.
//
// It compares the identities of the targets: another address of the same target is an
// update. A change of the provider block is an update too, which leaves the stack on the
// former target. So is a change for a stack that has nothing on its target.
func (r *nemoStackResource) isReplacedOnTarget(ctx context.Context, configuration tfsdk.Config, state nemoStackResourceModel) (bool, diag.Diagnostics) {
	if state.lastAppliedTargetID().IsZero() {
		return false, nil
	}
	newAddress, diags := readTargetAddress(ctx, configuration)
	formerAddress := getTargetAddress(state.Target)
	comparedAddress := newAddress
	if r.providerData.hasUnknownValues {
		// The provider block may give the host. The socket is then not an address.
		comparedAddress.Socket = formerAddress.Socket
	}
	if diags.HasError() || comparedAddress.isSameAs(formerAddress) {
		return false, diags
	}
	stackRecords, _, err := r.engine.GetRecords(ctx, newStack(r.expandState(state), state.Records, state.RecordsJSON, state.lastAppliedTargetID()))
	if err != nil {
		diags.Append(convertError(err)...)
		return false, diags
	}
	if len(listInstallationsOnTarget(stackRecords, state.lastAppliedTargetID())) == 0 {
		return false, diags
	}

	// An update connects during the apply. If the target is only known then, the former
	// machine may be gone by that time, and this apply may be what removes it.
	if !r.canConnect(newAddress) {
		return true, diags
	}
	newConfiguration := nemoStackResourceModel{
		Name:   state.Name,
		Target: newAddress.expand(),
	}
	newTargetID, err := r.engine.GetTarget(ctx, engine.Stack{
		Manifest: r.expandConfiguration(newConfiguration),
		Records:  memory.New(nil),
	})
	if err != nil && r.providerData.hasUnknownValues {
		// It may need a value of the provider block that is not known yet.
		return true, diags
	}
	if err != nil {
		diags.Append(convertError(err)...)
		return false, diags
	}
	isReturn := slices.Contains(state.leftTargetIDs, newTargetID)
	return newTargetID != state.lastAppliedTargetID() && !isReturn, diags
}

// canConnect reports whether the plan can connect to the target of this address. If a value
// of the provider block is unknown, only an address that does not come from it is complete.
func (r *nemoStackResource) canConnect(address targetAddress) bool {
	if address.isUnknown() {
		return false
	}
	return !r.providerData.hasUnknownValues || !address.Host.IsNull() || !address.Context.IsNull()
}

// checkReplacementIsNew returns an error if the create of a replacement would be refused,
// because the stack already exists under its new name or on its new target. Terraform
// destroys the former stack first, so the error of the create comes too late.
func (r *nemoStackResource) checkReplacementIsNew(ctx context.Context, configuration tfsdk.Config, state nemoStackResourceModel) diag.Diagnostics {
	newAddress, diags := readTargetAddress(ctx, configuration)
	var newName, newRecordsLocation types.String
	diags.Append(configuration.GetAttribute(ctx, path.Root("name"), &newName)...)
	diags.Append(configuration.GetAttribute(ctx, path.Root("records"), &newRecordsLocation)...)
	newInstaller, isInstallerKnown, installerDiags := r.readInstaller(ctx, configuration)
	diags.Append(installerDiags...)
	if diags.HasError() {
		return diags
	}
	newConfiguration := nemoStackResourceModel{
		Name:      newName,
		Records:   newRecordsLocation,
		Installer: newInstaller,
	}

	if r.canConnect(newAddress) && isInstallerKnown && !newName.IsUnknown() && !newRecordsLocation.IsUnknown() {
		newConfiguration.Target = newAddress.expand()
		stack := newStack(r.expandConfiguration(newConfiguration), newRecordsLocation, types.StringNull(), records.TargetID{})
		err := r.engine.CheckStackIsNew(ctx, stack)
		if errdefs.IsAlreadyExists(err) {
			diags.AddError(
				err.Error(),
				"This plan would uninstall "+state.Name.ValueString()+", and the create would then be refused. "+
					"Give another name or another target, or uninstall the existing stack first. "+
					"To manage it with this resource instead, run terraform state rm nemo_stack.NAME, then terraform import nemo_stack.NAME "+formatImportID(newConfiguration)+".",
			)
			return diags
		}
		if err == nil {
			return diags
		}
		if !r.providerData.hasUnknownValues {
			diags.Append(convertError(err)...)
			return diags
		}
	}

	// Something is only known during the apply. Shared records still tell where the stack is
	// installed.
	if !newName.IsUnknown() && !newRecordsLocation.IsUnknown() && newRecordsLocation.ValueString() != "" {
		stackRecords, err := readSharedRecords(ctx, r.engine, newName.ValueString(), newRecordsLocation.ValueString())
		if err != nil {
			diags.Append(convertError(err)...)
			return diags
		}
		isRenamed := !newName.Equal(state.Name)
		for _, targetID := range listInstalledTargets(stackRecords) {
			if targetID == state.lastAppliedTargetID() && !isRenamed {
				continue
			}
			diags.AddAttributeError(
				path.Root("target"),
				fmt.Sprintf("%s is also installed on %s, which may be the new target", newName.ValueString(), targetID),
				"The new target is only known during the apply. If it is this one, the create is refused, after "+state.Name.ValueString()+" was uninstalled. "+
					"Apply the resources that give its address first, with -target.",
			)
		}
		if diags.HasError() {
			return diags
		}
	}
	diags.AddWarning(
		"nemo cannot check yet that the new stack does not exist",
		"Its name, its target, its installer or a value of the provider block is only known during the apply. If the stack exists, the create is refused, after "+state.Name.ValueString()+" was uninstalled. "+
			"To check it in the plan, apply the resources that give this value first, with -target.",
	)
	return diags
}

// readInstaller reads the installer of the resource. isKnown is false if a part of it is
// only known during the apply, in its block or in the one of the provider.
func (r *nemoStackResource) readInstaller(ctx context.Context, configuration tfsdk.Config) (model *stackInstallerModel, isKnown bool, diags diag.Diagnostics) {
	var installerBlock types.Object
	diags.Append(configuration.GetAttribute(ctx, path.Root("installer"), &installerBlock)...)
	if diags.HasError() {
		return nil, false, diags
	}
	value, err := installerBlock.ToTerraformValue(ctx)
	if err != nil {
		diags.AddAttributeError(path.Root("installer"), "nemo cannot read the installer", err.Error())
		return nil, false, diags
	}
	if !value.IsFullyKnown() {
		return nil, false, diags
	}
	diags.Append(configuration.GetAttribute(ctx, path.Root("installer"), &model)...)
	if diags.HasError() {
		return nil, false, diags
	}
	needsProviderCluster := model != nil && (model.Driver.ValueString() == kubernetesName || model.Kubernetes != nil)
	return model, !r.providerData.hasUnknownValues || !needsProviderCluster, diags
}

// checkNothingIsOnNoTarget returns an error if an installation of the state is on no
// target, such as a bucket. It does not depend on the Docker, and a replacement would
// uninstall it.
func (r *nemoStackResource) checkNothingIsOnNoTarget(ctx context.Context, configuration tfsdk.Config, state nemoStackResourceModel) diag.Diagnostics {
	newAddress, diags := readTargetAddress(ctx, configuration)
	if diags.HasError() {
		return diags
	}
	stackRecords, _, err := r.engine.GetRecords(ctx, newStack(r.expandState(state), state.Records, state.RecordsJSON, state.lastAppliedTargetID()))
	if err != nil {
		return convertError(err)
	}
	if stackRecords == nil {
		return diags
	}

	moveAdvice := "To move without this, put the present host or context in the provider block instead of target, and apply. Then change it there, and apply: the stack is installed on the new Docker, and stays on the former one. "
	if state.Target != nil && state.Target.Kubernetes != nil {
		moveAdvice = "To move without this, put the present context in the block kubernetes of the provider instead of target, and apply. Then change it there, and apply: the stack is installed on the new cluster, and stays on the former one. "
	}
	formerAddress := getTargetAddress(state.Target)
	if !newAddress.Orchestrator.Equal(formerAddress.Orchestrator) {
		moveAdvice = "Another orchestrator always does this. "
	}
	stackName := state.Name.ValueString()
	forgetAdvice := "save the attribute records_json as FOLDER/" + stackName + "/stack.json, which must stay private because it has the outputs, run terraform state rm nemo_stack.NAME, then terraform import nemo_stack.NAME " + stackName + ",FOLDER, and set records to this folder"
	if state.Records.ValueString() != "" {
		forgetAdvice = "run terraform state rm nemo_stack.NAME, then terraform import nemo_stack.NAME " + formatImportID(state)
	}
	for _, name := range slices.Sorted(maps.Keys(stackRecords.Installations)) {
		installation := stackRecords.Installations[name]
		_, isInState := state.Installations[name]
		mayBeInstalled := installation.IsPresent() || installation.PendingRun != nil
		if !isInState || !mayBeInstalled || !installation.TargetID().IsZero() {
			continue
		}
		diags.AddAttributeError(
			path.Root("target"),
			fmt.Sprintf("%s: %s is on no Docker, and this move would uninstall it", stackName, name),
			"Another target replaces the whole stack: all its installations are uninstalled, then installed again. "+
				moveAdvice+
				"If the former Docker no longer exists, "+forgetAdvice+". "+
				"Do not remove "+name+" from the configuration: this uninstalls it.\n"+
				"To destroy the stack, first put the former target back. "+
				"If the new host is only known after the apply of another resource, apply that resource first, with -target: if it is the same Docker, nothing moves.",
		)
	}
	return diags
}

// warnLeftTargets returns a warning for each target where the stack stays, because it left it
// with an update, if a destroy makes the state forget it.
func (r *nemoStackResource) warnLeftTargets(ctx context.Context, state nemoStackResourceModel) diag.Diagnostics {
	if len(state.leftTargetIDs) == 0 {
		return nil
	}
	stackRecords, _, err := r.engine.GetRecords(ctx, newStack(r.expandState(state), state.Records, state.RecordsJSON, state.lastAppliedTargetID()))
	if err != nil {
		return convertError(err)
	}
	uninstalledFromNoTarget := ""
	if names := listInstallationsOnTarget(stackRecords, records.TargetID{}); len(names) > 0 {
		uninstalledFromNoTarget = "But it uninstalls " + strings.Join(names, ", ") + ", on no Docker, which the stack there may still use. "
	}
	var diags diag.Diagnostics
	for _, targetID := range state.leftTargetIDs {
		installationNames := listInstallationsOnTarget(stackRecords, targetID)
		if len(installationNames) == 0 {
			continue
		}
		diags.AddWarning(
			fmt.Sprintf("%s stays on %s, with %s", state.Name.ValueString(), targetID, strings.Join(installationNames, ", ")),
			"The stack left this Docker when the address in the provider block changed. This plan does not uninstall it from there, and the state then forgets it. "+
				uninstalledFromNoTarget+formatLeftTargetAdvice(state.Name.ValueString(), targetID.String()),
		)
	}
	return diags
}

// targetAddress is what the resource says to find its target.
type targetAddress struct {
	Orchestrator      types.String
	Host              types.String
	Context           types.String
	KubernetesContext types.String
	// Socket is where the installers find this Docker. Without a host or a context, it is
	// also the address of this Docker.
	Socket types.String
}

func getTargetAddress(model *stackTargetModel) targetAddress {
	if model == nil {
		return targetAddress{}
	}
	address := targetAddress{
		Orchestrator: model.Orchestrator,
		Host:         model.Host,
		Context:      model.Context,
		Socket:       model.Socket,
	}
	if model.Kubernetes != nil {
		address.KubernetesContext = model.Kubernetes.Context
	}
	return address
}

// readTargetAddress reads the address alone: the rest of the configuration may be
// unknown.
func readTargetAddress(ctx context.Context, configuration tfsdk.Config) (targetAddress, diag.Diagnostics) {
	targetPath := path.Root("target")
	kubernetesPath := targetPath.AtName("kubernetes")

	// The framework reads an attribute of an unknown block as null.
	var targetBlock, kubernetesBlock types.Object
	diags := configuration.GetAttribute(ctx, targetPath, &targetBlock)
	diags.Append(configuration.GetAttribute(ctx, kubernetesPath, &kubernetesBlock)...)
	if targetBlock.IsUnknown() || kubernetesBlock.IsUnknown() {
		return targetAddress{Host: types.StringUnknown()}, diags
	}

	var address targetAddress
	diags.Append(configuration.GetAttribute(ctx, targetPath.AtName("orchestrator"), &address.Orchestrator)...)
	diags.Append(configuration.GetAttribute(ctx, targetPath.AtName("host"), &address.Host)...)
	diags.Append(configuration.GetAttribute(ctx, targetPath.AtName("context"), &address.Context)...)
	diags.Append(configuration.GetAttribute(ctx, kubernetesPath.AtName("context"), &address.KubernetesContext)...)
	diags.Append(configuration.GetAttribute(ctx, targetPath.AtName("socket"), &address.Socket)...)
	return address, diags
}

func (a targetAddress) isSameAs(other targetAddress) bool {
	isSocketAddress := a.Host.IsNull() && a.Context.IsNull()
	if isSocketAddress && !a.Socket.Equal(other.Socket) {
		return false
	}
	return a.Orchestrator.Equal(other.Orchestrator) &&
		a.Host.Equal(other.Host) &&
		a.Context.Equal(other.Context) &&
		a.KubernetesContext.Equal(other.KubernetesContext)
}

func (a targetAddress) isUnknown() bool {
	isSocketAddress := a.Host.IsNull() && a.Context.IsNull()
	if isSocketAddress && a.Socket.IsUnknown() {
		return true
	}
	return a.Orchestrator.IsUnknown() || a.Host.IsUnknown() || a.Context.IsUnknown() || a.KubernetesContext.IsUnknown()
}

func (a targetAddress) expand() *stackTargetModel {
	model := &stackTargetModel{
		Orchestrator: a.Orchestrator,
		Host:         a.Host,
		Context:      a.Context,
		Socket:       a.Socket,
	}
	if !a.KubernetesContext.IsNull() {
		model.Kubernetes = &stackTargetKubernetesModel{Context: a.KubernetesContext}
	}
	return model
}
