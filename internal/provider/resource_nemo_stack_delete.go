package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/errdefs"
	"github.com/sntns/nemo/pkg/plan"
	"github.com/sntns/nemo/pkg/target"
)

// Delete uninstalls the stack. It uses the state, because a destroy has no
// configuration.
func (r *nemoStackResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state nemoStackResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(readPrivateValue(ctx, req.Private, privateLeftTargetsKey, &state.leftTargetIDs)...)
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

	stack, downPlan, diags := r.planDestroy(applyContext, state, state.RemoveVolumesOnDestroy.ValueBool())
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
	if stack.TargetID.IsZero() {
		stack.TargetID = target.ParseIdentity(result.Plan.Target)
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
func (r *nemoStackResource) planDestroy(ctx context.Context, state nemoStackResourceModel, removesVolumes bool) (engine.Stack, *plan.Plan, diag.Diagnostics) {
	var diags diag.Diagnostics
	isImported := state.Installations == nil
	if isImported {
		diags.AddError(
			"The state does not say where "+state.Name.ValueString()+" is installed",
			"The stack was imported, and an import does not read the configuration. Apply once, to write the target in the state, then destroy.",
		)
		return engine.Stack{}, nil, diags
	}

	stack := newStack(r.expandState(state), state.Records, state.RecordsJSON, state.lastAppliedTargetID())
	downPlan, err := r.engine.PlanDown(ctx, stack, engine.DownOptions{
		Events:           newEventCollector(newLogContext()),
		CallerInputs:     r.providerData.callerInputs,
		RemoveVolumes:    removesVolumes,
		PreviousTargetID: state.lastAppliedTargetID(),
	})
	if err != nil {
		diags.Append(convertError(err)...)
		diags.Append(r.explainDeadTarget(ctx, stack, state)...)
		return stack, nil, diags
	}
	diags.Append(r.checkDestroyTarget(ctx, stack, downPlan)...)
	diags.Append(checkUninstallsAreInState(downPlan, state, formatImportID(state))...)
	diags.Append(convertPlanMessages(downPlan)...)
	return stack, downPlan, diags
}

// explainDeadTarget returns an error that says how to forget the stack, if its target does
// not answer. It is for an operation that failed.
func (r *nemoStackResource) explainDeadTarget(ctx context.Context, stack engine.Stack, model nemoStackResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics
	_, err := r.engine.GetTarget(ctx, stack)
	isStopped := ctx.Err() != nil
	isMistake := errors.Is(err, errdefs.ErrInvalid) // nemo has not tried to connect
	if err == nil || isStopped || isMistake {
		return diags
	}
	forgetAdvice := "run terraform state rm nemo_stack.NAME to forget the stack"
	if model.Records.ValueString() != "" {
		forgetAdvice = "run terraform state rm nemo_stack.NAME, then terraform import nemo_stack.NAME " + formatImportID(model)
	}
	diags.AddError(
		stack.Manifest.Name+": the target does not answer",
		fmt.Sprintf("Check its address. The last apply was on %s: only if this one no longer exists, %s. An apply then installs it on the target of the configuration.", stack.TargetID, forgetAdvice),
	)
	return diags
}

// checkDestroyTarget returns an error if the destroy connects to another target
// than the last apply, and if one of the two has the stack. The host of the
// provider block may have changed since, and the same records may have the stack
// of somebody else on the new target.
func (r *nemoStackResource) checkDestroyTarget(ctx context.Context, stack engine.Stack, downPlan *plan.Plan) diag.Diagnostics {
	var diags diag.Diagnostics
	if stack.TargetID.IsZero() || downPlan.Target == "" || downPlan.Target == stack.TargetID.String() {
		return diags
	}
	stackRecords, _, err := r.engine.GetRecords(ctx, stack)
	if err != nil {
		return convertError(err)
	}
	isOnLastTarget := len(listInstallationsOnTarget(stackRecords, stack.TargetID)) > 0
	isOnNewTarget := len(listInstallationsOnTarget(stackRecords, target.ParseIdentity(downPlan.Target))) > 0
	if !isOnLastTarget && !isOnNewTarget {
		return diags
	}
	diags.AddError(
		fmt.Sprintf("The last apply of %s was on %s, and this destroy would connect to %s", stack.Manifest.Name, stack.TargetID, downPlan.Target),
		fmt.Sprintf("Set the host or the context back to the Docker that is %s, in the provider block or in target. If it is in target, apply first. Then destroy again. "+
			"If that Docker no longer exists, run terraform state rm nemo_stack.NAME to forget the stack.", stack.TargetID),
	)
	return diags
}

// checkUninstallsAreInState returns an error if the plan uninstalls an
// installation that is not in the state, because Terraform did not show it to
// the user. A run whose result was lost is in the installations of the state,
// and not in its installed versions. The state does not have what is on a target that an
// update left: there, it returns a warning.
func checkUninstallsAreInState(stackPlan *plan.Plan, state nemoStackResourceModel, importID string) diag.Diagnostics {
	var diags diag.Diagnostics
	installedVersions := state.Installed.Elements()
	isReturn := slices.Contains(state.leftTargetIDs, target.ParseIdentity(stackPlan.Target))
	for _, node := range stackPlan.Nodes {
		if node.Action != plan.ActionUninstall {
			continue
		}
		_, isInstalled := installedVersions[node.Name]
		_, isConfigured := state.Installations[node.Name]
		if isInstalled || isConfigured {
			continue
		}
		if isReturn {
			diags.AddWarning(
				fmt.Sprintf("%s %s will be uninstalled from %s", node.Name, node.Bundle.Version, stackPlan.Target),
				"An apply that failed left it there, and it is no longer in the configuration.",
			)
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
	for _, warning := range stackPlan.Warnings.AddRemedyDetails(formatRemedy) {
		diags.AddWarning(warning.Subject+": "+warning.Summary, warning.Detail)
	}
	for _, note := range stackPlan.Notes.AddRemedyDetails(formatRemedy) {
		diags.AddWarning(note.Subject+": "+note.Summary, note.Detail)
	}
	return diags
}
