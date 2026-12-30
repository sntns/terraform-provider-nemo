package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/contract"
	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/errdefs"
	"github.com/sntns/nemo/pkg/manifest"
	"github.com/sntns/nemo/pkg/plan"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/status"
	"github.com/sntns/nemo/pkg/target"
)

// ModifyPlan makes the plan of the engine, and shows it in the attributes of the
// plan of Terraform. Terraform calls it for a plan, and again at the start of
// the apply. The second call saves its plan in the private state, and Update
// applies it.
func (r *nemoStackResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	isCreate := req.State.Raw.IsNull()
	var state nemoStackResourceModel
	if !isCreate {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		resp.Diagnostics.Append(readPrivateValue(ctx, req.Private, privateLeftTargetsKey, &state.leftTargetIDs)...)
	}
	var plannedName types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("name"), &plannedName)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The name is null for a destroy. For a replacement, Terraform makes another call for
	// the create.
	isRenamed := !isCreate && !plannedName.IsNull() && !plannedName.Equal(state.Name)
	isMoved := false
	if !isCreate && !plannedName.IsNull() && !isRenamed {
		isReplaced, diags := r.isReplacedOnTarget(ctx, req.Config, state)
		resp.Diagnostics.Append(diags...)
		isMoved = isReplaced
	}
	if isMoved {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("target"))
		resp.Diagnostics.Append(r.checkNothingIsOnNoTarget(ctx, req.Config, state)...)
		if !state.RemoveVolumesOnDestroy.ValueBool() {
			resp.Diagnostics.AddWarning(
				state.Name.ValueString()+" moves to another target without its data",
				"The stack is uninstalled from "+state.lastAppliedTargetID().String()+", then installed on the new target. Its volumes stay on the former one, and the new ones are empty.",
			)
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if isMoved || isRenamed {
		resp.Diagnostics.Append(r.checkReplacementIsNew(ctx, req.Config, state)...)
		resp.Diagnostics.Append(r.checkKnownBundles(ctx, req.Config)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	isDestroy := !isCreate && plannedName.IsNull()
	if isDestroy || isMoved || isRenamed {
		if state.RemoveVolumesOnDestroy.ValueBool() {
			resp.Diagnostics.AddWarning(
				"The destroy of "+state.Name.ValueString()+" also removes its volumes, with their data",
				"To keep them, set remove_volumes_on_destroy to false and apply, then destroy.",
			)
		}
		resp.Diagnostics.Append(r.warnLeftTargets(ctx, state)...)
		if r.providerData.hasUnknownValues {
			return
		}
		// Do not look for the volumes yet: on a Swarm, this runs an image that the records
		// name on every node, and nobody has approved the plan.
		_, _, diags := r.planDestroy(ctx, state, false)
		resp.Diagnostics.Append(diags...)
		if isMoved && diags.HasError() {
			resp.Diagnostics.AddAttributeError(
				path.Root("target"),
				fmt.Sprintf("%s cannot be uninstalled from its former Docker, %s", state.Name.ValueString(), state.lastAppliedTargetID()),
				"Another target replaces the stack, which is first uninstalled from the former one, at the address of the last apply. "+
					"If this address was in the provider block, put it in target and apply, then change it. "+
					"To destroy the stack, first put the former target back.",
			)
		}
		return
	}

	if r.providerData.hasUnknownValues || !req.Config.Raw.IsFullyKnown() {
		resp.Diagnostics.Append(planUnknownResults(ctx, req.Config, &resp.Plan)...)
		return
	}

	var configuration nemoStackResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &configuration)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(warnConnectionWithoutTLS(r.expandTarget(configuration.Target))...)

	// Find the records. For a create, do not read the shared ones: if this is a
	// replacement, they still have the stack that the same plan destroys. Create
	// checks them.
	stack := newStack(r.expandConfiguration(configuration), types.StringNull(), types.StringNull(), records.TargetID{})
	if isCreate {
		sharedStack := newStack(r.expandConfiguration(configuration), configuration.Records, types.StringNull(), records.TargetID{})
		if err := sharedStack.Manifest.Validate(); err != nil {
			resp.Diagnostics.Append(convertError(err)...)
			return
		}
	} else {
		currentStack, _, diags := r.findRecords(ctx, configuration, state)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		stack = currentStack
	}

	// Make the plan
	upPlan, err := r.engine.PlanUp(ctx, stack, engine.UpOptions{
		Events:            newEventCollector(newLogContext()),
		Policy:            plan.PolicyOnChange,
		CallerInputs:      r.providerData.callerInputs,
		CheckStatuses:     true,
		PreviousTargetIDs: state.previousTargetIDs(),
		CreateOnly:        isCreate,
	})
	if err != nil {
		resp.Diagnostics.Append(convertError(err)...)
		if !stack.TargetID.IsZero() {
			resp.Diagnostics.Append(r.explainDeadTarget(ctx, stack, configuration)...)
		}
		return
	}
	if isCreate {
		resp.Diagnostics.Append(r.warnExistingStack(ctx, stack, configuration)...)
	}
	resp.Diagnostics.Append(r.checkNewTargetIsFree(ctx, configuration, state, target.ParseIdentity(upPlan.Target))...)
	if resp.Diagnostics.HasError() {
		return
	}
	stack.TargetID = target.ParseIdentity(upPlan.Target)
	stackRecords, _, err := r.engine.GetRecords(ctx, stack)
	if err != nil {
		resp.Diagnostics.Append(convertError(err)...)
		return
	}
	resp.Diagnostics.Append(checkUninstallsAreInState(upPlan, state, formatImportID(configuration))...)
	resp.Diagnostics.Append(convertPlanMessages(upPlan)...)
	resp.Diagnostics.Append(buildHiddenChangeWarnings(upPlan, stackRecords, state, configuration)...)

	// Show it
	manifestText, diags := r.flattenManifest(configuration, upPlan)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("manifest"), manifestText)...)
	resp.Diagnostics.Append(planInstallationResults(ctx, upPlan, stackRecords, configuration, &resp.Plan)...)
	resp.Diagnostics.Append(planStackResults(ctx, upPlan, state, configuration, &resp.Plan)...)

	// Save it for Update. Create makes its own plan.
	if isCreate || resp.Diagnostics.HasError() {
		return
	}
	encodedPlan, err := encodePlan(upPlan)
	if err != nil {
		resp.Diagnostics.AddError("nemo: cannot save the plan in the private state", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, privatePlanKey, encodedPlan)...)
	resp.Diagnostics.Append(writePrivateValue(ctx, resp.Private, privateWriteOnlyKey, listWriteOnlyPaths(configuration))...)
}

// warnExistingStack returns a warning if the stack to create already exists. It is not an
// error, because the same plan may destroy it: Terraform does not tell so for a tainted
// resource. The create makes the check again, and returns its errors.
func (r *nemoStackResource) warnExistingStack(ctx context.Context, stack engine.Stack, configuration nemoStackResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics
	err := r.engine.CheckStackIsNew(ctx, stack)
	if errdefs.IsAlreadyExists(err) {
		diags.AddWarning(err.Error(), "If this plan does not first destroy it from the same target, the create is refused. "+formatExistingStackAdvice(configuration))
	}
	return diags
}

// checkNewTargetIsFree returns an error if an update would install the stack on
// another target than the last apply, and if the stack of somebody else is already there.
// A create refuses it too.
func (r *nemoStackResource) checkNewTargetIsFree(ctx context.Context, configuration, state nemoStackResourceModel, targetID records.TargetID) diag.Diagnostics {
	var diags diag.Diagnostics
	isMove := !state.lastAppliedTargetID().IsZero() && !targetID.IsZero() && targetID != state.lastAppliedTargetID()
	if !isMove || slices.Contains(state.leftTargetIDs, targetID) {
		return diags
	}
	stack := newStack(r.expandConfiguration(configuration), configuration.Records, types.StringNull(), targetID)
	stackRecords, _, err := r.engine.GetRecords(ctx, stack)
	if err != nil {
		return convertError(err)
	}
	existingInstallations := listInstallationsOnTarget(stackRecords, targetID)
	if len(existingInstallations) > 0 {
		diags.AddError(
			fmt.Sprintf("%s: the stack already exists on %s, with %s", stack.Manifest.Name, targetID, strings.Join(existingInstallations, ", ")),
			fmt.Sprintf("The last apply was on %s. If the host or the context is wrong, set it back. To manage the existing stack with this resource instead, run terraform state rm nemo_stack.NAME, then terraform import nemo_stack.NAME %s.", state.lastAppliedTargetID(), formatImportID(configuration)),
		)
		return diags
	}

	// The records do not have it, but it may run there. They are not given: they may have an
	// installation of this resource that is on no target, such as a bucket.
	stackWithoutRecords := newStack(r.expandConfiguration(configuration), types.StringNull(), types.StringNull(), records.TargetID{})
	err = r.engine.CheckStackIsNew(ctx, stackWithoutRecords)
	if errdefs.IsAlreadyExists(err) {
		diags.AddError(
			err.Error(),
			fmt.Sprintf("It runs on %[1]s, and its records are in another place. The last apply was on %[2]s. If the host or the context is wrong, set it back. To install this stack there, first uninstall the existing one, or give another name.\n"+
				"If an apply of this resource installed it and was interrupted, run terraform state rm nemo_stack.NAME, then terraform import nemo_stack.NAME %[3]s, and apply. Terraform then forgets what is on %[2]s.", targetID, state.lastAppliedTargetID(), formatImportID(configuration)),
		)
		return diags
	}
	if err != nil {
		return convertError(err)
	}
	if state.Records.ValueString() != configuration.Records.ValueString() {
		diags.AddAttributeError(
			path.Root("records"),
			stack.Manifest.Name+" cannot change its records and its target in the same apply",
			fmt.Sprintf("Each of the two locations may have records of the stack on %s. Change records first and apply, then change the target.", targetID),
		)
	}
	return diags
}

// encodePlan encodes a plan for the private state, which is in clear in a plan
// file. It leaves out the messages, such as the text of a status: they may
// contain the output of a bundle, and an apply does not use them.
func encodePlan(upPlan *plan.Plan) ([]byte, error) {
	savedPlan := *upPlan
	savedPlan.Warnings = nil
	savedPlan.Notes = nil
	savedPlan.Nodes = slices.Clone(upPlan.Nodes)
	for index := range savedPlan.Nodes {
		savedPlan.Nodes[index].Causes = nil
	}
	savedPlan.Statuses = map[string]status.Result{}
	for name, result := range upPlan.Statuses {
		savedPlan.Statuses[name] = status.Result{
			State:  result.State,
			Report: status.Report{Status: result.Report.Status},
		}
	}
	return json.Marshal(savedPlan)
}

// planUnknownResults sets every result to unknown. It is for a configuration
// with a value that is only known during the apply: nemo cannot plan anything
// before. The framework only sets the results to unknown if another attribute
// changes, which a write-only value never does.
func planUnknownResults(ctx context.Context, configuration tfsdk.Config, terraformPlan *tfsdk.Plan) diag.Diagnostics {
	var diags diag.Diagnostics
	diags.Append(terraformPlan.SetAttribute(ctx, path.Root("records_json"), types.StringUnknown())...)
	diags.Append(terraformPlan.SetAttribute(ctx, path.Root("installed"), types.MapUnknown(types.StringType))...)
	diags.Append(terraformPlan.SetAttribute(ctx, path.Root("installed_on"), types.StringUnknown())...)
	diags.Append(terraformPlan.SetAttribute(ctx, path.Root("outputs"), types.MapUnknown(outputsElementType))...)
	diags.Append(terraformPlan.SetAttribute(ctx, path.Root("manifest"), types.StringUnknown())...)

	// The installations may be unknown too, all of them or one.
	var installations types.Map
	diags.Append(configuration.GetAttribute(ctx, path.Root("installations"), &installations)...)
	for name, installation := range installations.Elements() {
		if installation.IsUnknown() {
			continue
		}
		installationPath := path.Root("installations").AtMapKey(name)
		diags.Append(terraformPlan.SetAttribute(ctx, installationPath.AtName("digest"), types.StringUnknown())...)
		diags.Append(terraformPlan.SetAttribute(ctx, installationPath.AtName("last_run"), types.StringUnknown())...)
	}

	diags.AddWarning(
		"nemo cannot show what this apply will change",
		"A value of the configuration or of the provider block is only known during the apply. nemo makes its plan then, and only runs the installations that changed.",
	)
	return diags
}

// checkKnownBundles returns an error for each bundle that cannot be read, among those
// whose address does not depend on an unknown value. It is for a replacement, which
// uninstalls the former stack first: the error of the create comes too late.
func (r *nemoStackResource) checkKnownBundles(ctx context.Context, configuration tfsdk.Config) diag.Diagnostics {
	var diags diag.Diagnostics
	var remote types.String
	diags.Append(configuration.GetAttribute(ctx, path.Root("remote"), &remote)...)
	var installations types.Map
	diags.Append(configuration.GetAttribute(ctx, path.Root("installations"), &installations)...)
	stackManifest := &manifest.Manifest{Remote: remote.ValueString()}

	for _, name := range slices.Sorted(maps.Keys(installations.Elements())) {
		if installations.Elements()[name].IsUnknown() {
			continue
		}
		installationPath := path.Root("installations").AtMapKey(name)
		var version, repository, file types.String
		var external types.Object
		diags.Append(configuration.GetAttribute(ctx, installationPath.AtName("version"), &version)...)
		diags.Append(configuration.GetAttribute(ctx, installationPath.AtName("repository"), &repository)...)
		diags.Append(configuration.GetAttribute(ctx, installationPath.AtName("file"), &file)...)
		diags.Append(configuration.GetAttribute(ctx, installationPath.AtName("external"), &external)...)
		if diags.HasError() {
			return diags
		}

		isAddressUnknown := version.IsUnknown() || repository.IsUnknown() || file.IsUnknown() || remote.IsUnknown()
		if isAddressUnknown || !external.IsNull() {
			continue
		}
		address, err := stackManifest.BundleAddress(manifest.Installation{
			Name: name,
			Bundle: manifest.BundleRef{
				Version:    version.ValueString(),
				Repository: repository.ValueString(),
				File:       file.ValueString(),
			},
		})
		if err == nil {
			_, err = r.engine.InspectBundle(ctx, address)
		}
		if err != nil {
			diags.AddAttributeError(installationPath, name+": "+err.Error(), "")
		}
	}
	return diags
}

// planInstallationResults sets the digest and the last run of each installation.
// The last run is unknown if the apply changes the installation.
func planInstallationResults(ctx context.Context, upPlan *plan.Plan, stackRecords *records.StackRecords, configuration nemoStackResourceModel, terraformPlan *tfsdk.Plan) diag.Diagnostics {
	var diags diag.Diagnostics
	for name, installation := range configuration.Installations {
		digest := types.StringNull()
		lastRun := types.StringNull()
		if installation.External == nil {
			digest = types.StringValue(upPlan.Pins[name].BundleDigest)
			lastRun = flattenLastRun(stackRecords, name)
			if changesInstallation(upPlan, name) {
				lastRun = types.StringUnknown()
			}
		}
		installationPath := path.Root("installations").AtMapKey(name)
		diags.Append(terraformPlan.SetAttribute(ctx, installationPath.AtName("digest"), digest)...)
		diags.Append(terraformPlan.SetAttribute(ctx, installationPath.AtName("last_run"), lastRun)...)
	}
	return diags
}

// changesInstallation reports whether an apply runs an installation, or records
// how a run ended that no nemo was waiting for. The plan has a note for the
// second case. It also has a note about the stack if only the address of a bundle
// changes in the records: the last runs are then unknown, so that Terraform applies.
func changesInstallation(upPlan *plan.Plan, installationName string) bool {
	_, isInPlan := upPlan.Node(plan.NodeID(plan.KindInstallation, installationName))
	hasNote := slices.ContainsFunc(upPlan.Notes, func(note errdefs.Diagnostic) bool {
		return note.Subject == installationName || note.Subject == upPlan.Stack
	})
	return isInPlan || hasNote
}

// planStackResults sets the results of the whole stack. The records and the
// outputs are unknown if the apply has something to run or to record. Otherwise
// they keep their value, so that what depends on them does not change.
func planStackResults(ctx context.Context, upPlan *plan.Plan, state, configuration nemoStackResourceModel, terraformPlan *tfsdk.Plan) diag.Diagnostics {
	installed, diags := types.MapValueFrom(ctx, types.StringType, upPlan.Versions)

	isCreate := state.Name.IsNull()
	hasOtherRecordsLocation := state.Records.ValueString() != configuration.Records.ValueString()
	// The first apply after an import records the target, even if it runs nothing.
	hasOtherTarget := upPlan.Target != "" && upPlan.Target != state.lastAppliedTargetID().String()
	hasChange := len(upPlan.Nodes) > 0 || hasRecoveredRun(upPlan, state) || !installed.Equal(state.Installed)
	recordsJSON := state.RecordsJSON
	outputs := state.Outputs
	if isCreate || hasOtherRecordsLocation || hasOtherTarget || hasChange {
		recordsJSON = types.StringUnknown()
		outputs = types.MapUnknown(outputsElementType)
	}
	if len(upPlan.Notes) > 0 {
		recordsJSON = types.StringUnknown()
	}
	if configuration.Records.ValueString() != "" {
		recordsJSON = types.StringNull()
	}

	// Create connects again, and the address may then lead to another target.
	installedOn := state.InstalledOn
	if hasOtherTarget {
		installedOn = types.StringValue(upPlan.Target)
	}
	if isCreate {
		installedOn = types.StringUnknown()
	}

	diags.Append(terraformPlan.SetAttribute(ctx, path.Root("installed"), installed)...)
	diags.Append(terraformPlan.SetAttribute(ctx, path.Root("installed_on"), installedOn)...)
	diags.Append(terraformPlan.SetAttribute(ctx, path.Root("records_json"), recordsJSON)...)
	diags.Append(terraformPlan.SetAttribute(ctx, path.Root("outputs"), outputs)...)
	return diags
}

// hasRecoveredRun reports whether the plan has a note about the run of an installation.
// The other notes are about the stack, and change no output. A stack and an installation
// may have the same name.
func hasRecoveredRun(upPlan *plan.Plan, state nemoStackResourceModel) bool {
	return slices.ContainsFunc(upPlan.Notes, func(note errdefs.Diagnostic) bool {
		_, isPlanned := upPlan.Versions[note.Subject]
		_, isInstalled := state.Installed.Elements()[note.Subject]
		return note.Subject != upPlan.Stack || isPlanned || isInstalled
	})
}

// buildHiddenChangeWarnings returns warnings for the changes of an update that
// no attribute shows. They are the upgrades whose cause is not in the
// configuration of the resource, for example because somebody else changed the
// stack, or because the provider block changed. They are also the networks and
// the volumes that are removed or created again.
//
// Terraform shows only one of the warnings that have the same summary: there is
// one warning for all the upgrades, and one for all the networks and volumes.
func buildHiddenChangeWarnings(upPlan *plan.Plan, stackRecords *records.StackRecords, state, configuration nemoStackResourceModel) diag.Diagnostics {
	upgradeLines := []string{}
	objectLines := []string{}
	for _, node := range upPlan.Nodes {
		if node.Kind != plan.KindInstallation {
			if node.Action == plan.ActionRemove || node.Action == plan.ActionRecreate {
				objectLines = append(objectLines, fmt.Sprintf("%s %s: %s, %s", node.Kind, node.Name, node.Action, node.DescribeAction()))
			}
			continue
		}
		if node.Action != plan.ActionUpgrade {
			continue
		}
		hiddenCauses := []plan.Cause{}
		for _, cause := range node.Causes {
			if isCauseInAttributes(cause, node, state, configuration) {
				continue
			}
			if cause.Code == plan.CauseParameterChanged {
				// Do not show the values: Terraform does not tell which ones are
				// sensitive.
				cause.From = ""
				cause.To = ""
			}
			hiddenCauses = append(hiddenCauses, cause)
		}
		if len(hiddenCauses) > 0 {
			node.Causes = hiddenCauses
			upgradeLines = append(upgradeLines, node.Name+": "+node.DescribeAction())
		}
	}

	var diags diag.Diagnostics
	if len(upgradeLines) > 0 {
		hasSharedRecords := configuration.Records.ValueString() != ""
		if hasSharedRecords && stackRecords != nil && stackRecords.LastOperation.User != "" {
			lastOperationTime := stackRecords.LastOperation.Time.Local().Format(time.DateTime)
			upgradeLines = append(upgradeLines, fmt.Sprintf("The last operation on %s was run by %s at %s.", upPlan.Stack, stackRecords.LastOperation.User, lastOperationTime))
		}
		diags.AddWarning(upPlan.Stack+": reasons for the upgrades", strings.Join(upgradeLines, "\n"))
	}
	if len(objectLines) > 0 {
		diags.AddWarning(upPlan.Stack+": networks and volumes to recreate or remove", strings.Join(objectLines, "\n"))
	}
	return diags
}

// isCauseInAttributes reports whether the plan of Terraform shows the cause of
// an upgrade, as an attribute that changes.
func isCauseInAttributes(cause plan.Cause, node plan.Node, state, configuration nemoStackResourceModel) bool {
	stateInstallation := state.Installations[node.Name]
	configuredInstallation := configuration.Installations[node.Name]
	switch cause.Code {
	case plan.CauseBundleChanged:
		return stateInstallation.Digest.ValueString() != node.Bundle.Digest

	case plan.CauseOverrideChanged:
		return !stateInstallation.Override.Equal(configuredInstallation.Override)

	case plan.CauseLastRunFailed:
		return stateInstallation.LastRun.ValueString() == cause.Subject+" "+cause.To

	case plan.CauseParameterChanged:
		// nemo gives the networks and the volumes to the installer as parameters.
		switch cause.Subject {
		case contract.ParameterNetworks:
			return !reflect.DeepEqual(state.Networks, configuration.Networks)
		case contract.ParameterVolumes:
			return !reflect.DeepEqual(state.Volumes, configuration.Volumes)
		case contract.ParameterVolumeTypes:
			return !reflect.DeepEqual(getVolumeTypes(state.Target), getVolumeTypes(configuration.Target))
		}

		// The parameters of an installation replace those of the stack.
		stateParameter := stateInstallation.Parameters[cause.Subject]
		if stateParameter.IsNull() {
			stateParameter = state.Parameters[cause.Subject]
		}
		configuredParameter := configuredInstallation.Parameters[cause.Subject]
		if configuredParameter.IsNull() {
			configuredParameter = configuration.Parameters[cause.Subject]
		}
		return !stateParameter.Equal(configuredParameter)

	case plan.CauseKnownAfterApply:
		// The value comes from another installation of the plan. It is only worth
		// a warning if there is no other cause.
		return len(node.Causes) > 1

	default:
		return false
	}
}

func getVolumeTypes(model *stackTargetModel) map[string]volumeTypeModel {
	if model == nil {
		return nil
	}
	return model.Volumes
}
