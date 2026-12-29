package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/plan"
	"github.com/sntns/nemo/pkg/target"
)

// Delete uninstalls the stack. It uses the state, because a destroy has no
// configuration.
func (r *nemoStackResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state nemoStackResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	lastAppliedTargetID, diags := readPrivateTarget(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	state.lastAppliedTargetID = lastAppliedTargetID
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := state.Timeouts.Delete(ctx, 0)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	applyContext := ctx
	if timeout > 0 {
		timeoutContext, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		applyContext = timeoutContext
	}

	stack, downPlan, diags := r.planDestroy(applyContext, state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		if errors.Is(applyContext.Err(), context.DeadlineExceeded) {
			resp.Diagnostics.AddAttributeError(
				path.Root("timeouts").AtName("delete"),
				"nemo: timeouts.delete exceeded",
				"Nothing was uninstalled. If a longer timeouts.delete is needed, apply it, then destroy again.",
			)
		}
		return
	}

	// Uninstall the stack
	collector := newEventCollector(newLogContext())
	result, err := r.engine.Apply(applyContext, stack, downPlan, engine.ApplyOptions{
		Events:       collector,
		CallerInputs: r.providerData.callerInputs,
	})
	resp.Diagnostics.Append(collector.buildDiagnostics(result, err)...)
	if err != nil && errors.Is(applyContext.Err(), context.DeadlineExceeded) {
		resp.Diagnostics.AddAttributeError(
			path.Root("timeouts").AtName("delete"),
			"nemo: timeouts.delete exceeded",
			"The operations that were still running were stopped. Destroy again to continue. If a longer timeouts.delete is needed, apply it first.",
		)
	}
	if result == nil {
		return
	}

	// Save what was done in the state, even after a ^C
	appliedTargetID := target.ParseIdentity(result.Plan.Target)
	if !appliedTargetID.IsZero() && (err == nil || stack.TargetID.IsZero()) {
		stack.TargetID = appliedTargetID
	}
	stackRecords, _, err := r.engine.GetRecords(context.WithoutCancel(ctx), stack)
	if err != nil {
		resp.Diagnostics.AddError(
			"The records of "+state.Name.ValueString()+" cannot be read again",
			err.Error()+"\nnemo cannot check what is left of the stack. It stays in the state: destroy again.",
		)
		return
	}
	resp.Diagnostics.Append(flattenRecords(ctx, stack, stackRecords, &state)...)

	// If there is no error, Terraform removes the resource from the state itself.
	if resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

// planDestroy makes the plan of a destroy. It has the warnings of the plan in
// its diagnostics.
func (r *nemoStackResource) planDestroy(ctx context.Context, state nemoStackResourceModel) (engine.Stack, *plan.Plan, diag.Diagnostics) {
	var diags diag.Diagnostics
	isImported := state.Installations == nil
	if isImported {
		diags.AddError(
			"The state does not say where "+state.Name.ValueString()+" is installed",
			"The stack was imported, and an import does not read the configuration. Apply once, to write the target in the state, then destroy.",
		)
		return engine.Stack{}, nil, diags
	}

	stack := newStack(r.expandState(state), state.Records, state.RecordsJSON, state.lastAppliedTargetID)
	downPlan, err := r.engine.PlanDown(ctx, stack, engine.DownOptions{
		Events:           newEventCollector(newLogContext()),
		CallerInputs:     r.providerData.callerInputs,
		RemoveVolumes:    state.RemoveVolumesOnDestroy.ValueBool(),
		PreviousTargetID: state.lastAppliedTargetID,
	})
	if err != nil {
		return stack, nil, convertError(err)
	}
	diags.Append(r.checkDestroyTarget(ctx, stack, downPlan)...)
	diags.Append(checkUninstallsAreInState(downPlan, state, formatImportID(state))...)
	diags.Append(convertPlanMessages(downPlan)...)
	return stack, downPlan, diags
}

// checkDestroyTarget returns an error if the stack is installed on another
// target than the one of the plan. The host of the provider block may have
// changed since the last apply, and the same records may have a stack of
// somebody else on the new target.
func (r *nemoStackResource) checkDestroyTarget(ctx context.Context, stack engine.Stack, downPlan *plan.Plan) diag.Diagnostics {
	var diags diag.Diagnostics
	if stack.TargetID.IsZero() || downPlan.Target == "" || downPlan.Target == stack.TargetID.String() {
		return diags
	}
	stackRecords, _, err := r.engine.GetRecords(ctx, stack)
	if err != nil {
		return convertError(err)
	}
	if stackRecords == nil || len(stackRecords.ListPresentVersions()) == 0 {
		return diags
	}
	diags.AddError(
		fmt.Sprintf("%s is installed on %s, and this destroy would connect to %s", stack.Manifest.Name, stack.TargetID, downPlan.Target),
		fmt.Sprintf("Set the host or the context of the provider block to %s, then destroy again. If it no longer exists, run terraform state rm nemo_stack.NAME.", stack.TargetID),
	)
	return diags
}

// checkUninstallsAreInState returns an error if the plan uninstalls an
// installation that is not in the state, because Terraform did not show it to
// the user. A run whose result was lost is in the installations of the state,
// and not in its installed versions.
func checkUninstallsAreInState(stackPlan *plan.Plan, state nemoStackResourceModel, importID string) diag.Diagnostics {
	var diags diag.Diagnostics
	installedVersions := state.Installed.Elements()
	for _, node := range stackPlan.Nodes {
		if node.Action != plan.ActionUninstall {
			continue
		}
		_, isInstalled := installedVersions[node.Name]
		_, isConfigured := state.Installations[node.Name]
		if isInstalled || isConfigured {
			continue
		}
		diags.AddError(
			fmt.Sprintf("%s %s would be uninstalled, but it is not in the state", node.Name, node.Bundle.Version),
			fmt.Sprintf("The records of %s contain this installation: another client installed it since the last refresh, or the import did not give the location of the records. "+
				"Plan again with a refresh, or import %s. To keep %s, add it to the configuration.", stackPlan.Stack, importID, node.Name),
		)
	}
	return diags
}

// convertPlanMessages converts the warnings and the notes of a plan into
// warnings of Terraform.
func convertPlanMessages(stackPlan *plan.Plan) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, warning := range stackPlan.Warnings {
		diags.AddWarning(warning.Subject+": "+warning.Summary, warning.Detail)
	}
	for _, note := range stackPlan.Notes {
		diags.AddWarning(note.Subject+": "+note.Summary, note.Detail)
	}
	return diags
}
