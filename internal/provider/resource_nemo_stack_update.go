package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/errdefs"
	"github.com/sntns/nemo/pkg/plan"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/target"
)

// Update applies the plan that ModifyPlan saved in the private state. If the
// configuration gives another place for the records, it then moves them there.
func (r *nemoStackResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	configuration, diags := readPlannedConfiguration(ctx, req.Plan, req.Config)
	resp.Diagnostics.Append(diags...)
	var plannedState nemoStackResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plannedState)...)
	var state nemoStackResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(readPrivateValue(ctx, req.Private, privateLeftTargetsKey, &state.leftTargetIDs)...)
	encodedPlan, diags := req.Private.GetKey(ctx, privatePlanKey)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, privatePlanKey, nil)...)
	var plannedPaths []string
	resp.Diagnostics.Append(readPrivateValue(ctx, req.Private, privateWriteOnlyKey, &plannedPaths)...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, privateWriteOnlyKey, nil)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Every result is known if there is nothing to run and nothing to record. Only
	// an attribute such as remove_volumes_on_destroy has changed.
	if req.Plan.Raw.IsFullyKnown() {
		resp.Diagnostics.Append(saveState(ctx, &plannedState, &resp.State, resp.Identity)...)
		return
	}

	resp.Diagnostics.Append(checkPlanHasWriteOnlyValues(configuration, plannedPaths)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var reviewedPlan plan.Plan
	if err := json.Unmarshal(encodedPlan, &reviewedPlan); err != nil {
		resp.Diagnostics.AddError("nemo: cannot read the plan in the private state", err.Error())
		return
	}
	stack, movedStack, diags := r.findRecords(ctx, configuration, state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := configuration.Timeouts.Update(ctx, 0)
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

	// Change the stack
	collector := newEventCollector(newLogContext())
	result, err := r.engine.Apply(applyContext, stack, &reviewedPlan, engine.ApplyOptions{
		Events:       collector,
		CallerInputs: r.providerData.callerInputs,
	})
	resp.Diagnostics.Append(collector.buildDiagnostics(result, err)...)
	if err != nil && errors.Is(applyContext.Err(), context.DeadlineExceeded) {
		resp.Diagnostics.AddAttributeError(
			path.Root("timeouts").AtName("update"),
			"nemo: timeouts.update exceeded",
			"The operations that were still running were stopped. Apply again to continue, with a longer timeouts.update if needed.",
		)
	}
	if result == nil {
		return
	}
	stack.TargetID = r.findInstalledTarget(ctx, stack, target.ParseIdentity(result.Plan.Target), err == nil)
	plannedState.InstalledOn = flattenTargetID(stack.TargetID)
	plannedState.leftTargetIDs = findLeftTargets(state, stack.TargetID)

	// Move the records. If the apply or the move failed, they stay where they are
	// and the next apply moves them.
	if movedStack != nil {
		areRecordsMoved := false
		if err == nil {
			movedStack.TargetID = stack.TargetID
			isMoved, diags := r.moveRecords(applyContext, stack, *movedStack, plannedState.leftTargetIDs)
			resp.Diagnostics.Append(diags...)
			areRecordsMoved = isMoved
		}
		if areRecordsMoved {
			stack = *movedStack
		} else {
			plannedState.Records = state.Records
		}
	}

	// Save what was done in the state, even after a ^C
	stackRecords, isRefreshed, diags := r.refreshState(context.WithoutCancel(ctx), stack, &plannedState)
	resp.Diagnostics.Append(diags...)
	if isRefreshed {
		plannedState.leftTargetIDs = keepRecordedTargets(plannedState.leftTargetIDs, stackRecords)
	}
	resp.Diagnostics.Append(writePrivateValue(ctx, resp.Private, privateLeftTargetsKey, plannedState.leftTargetIDs)...)
	resp.Diagnostics.Append(saveState(ctx, &plannedState, &resp.State, resp.Identity)...)
}

// findInstalledTarget returns the target that the stack is on after an apply. It
// is the target of the apply, except if the apply failed before it installed
// anything on another target than the last one: the stack has not moved.
func (r *nemoStackResource) findInstalledTarget(ctx context.Context, stack engine.Stack, appliedTargetID records.TargetID, isSuccessful bool) records.TargetID {
	isOnNoTarget := appliedTargetID.IsZero()
	if isOnNoTarget {
		return stack.TargetID
	}
	if isSuccessful || stack.TargetID.IsZero() {
		return appliedTargetID
	}
	stackRecords, _, err := r.engine.GetRecords(context.WithoutCancel(ctx), stack)
	if err == nil && len(listInstallationsOnTarget(stackRecords, appliedTargetID)) == 0 {
		return stack.TargetID
	}
	return appliedTargetID
}

// findLeftTargets returns the targets that the stack has left after an apply that put it on
// targetID, the last one first.
func findLeftTargets(state nemoStackResourceModel, targetID records.TargetID) []records.TargetID {
	leftTargetIDs := []records.TargetID{}
	for _, previousTargetID := range state.previousTargetIDs() {
		if previousTargetID != targetID {
			leftTargetIDs = append(leftTargetIDs, previousTargetID)
		}
	}
	return leftTargetIDs
}

// keepRecordedTargets returns the targets where the records still have the stack. If it was
// uninstalled from one of them, what comes there later may be the stack of somebody else.
func keepRecordedTargets(targetIDs []records.TargetID, stackRecords *records.StackRecords) []records.TargetID {
	recordedTargetIDs := []records.TargetID{}
	for _, targetID := range targetIDs {
		if len(listInstallationsOnTarget(stackRecords, targetID)) > 0 {
			recordedTargetIDs = append(recordedTargetIDs, targetID)
		}
	}
	return recordedTargetIDs
}

// moveRecords moves the records of the stack to another place, with those of the targets
// that it left. If nobody else has the stack in the first place, all the records move at
// once. Otherwise, those of the left targets go first: if they fail, the next apply moves
// all of them. If the records are copied, but cannot be removed from the first place, the
// stack uses the new ones, and there is a warning.
func (r *nemoStackResource) moveRecords(ctx context.Context, stack, movedStack engine.Stack, leftTargetIDs []records.TargetID) (isMoved bool, diags diag.Diagnostics) {
	stackRecords, _, err := r.engine.GetRecords(ctx, stack)
	if err != nil {
		return false, convertError(err)
	}
	isShared := slices.ContainsFunc(listInstalledTargets(stackRecords), func(targetID records.TargetID) bool {
		return targetID != stack.TargetID && !slices.Contains(leftTargetIDs, targetID)
	})
	if !isShared {
		// CopyRecords copies everything if there is no target.
		stack.TargetID = records.TargetID{}
		movedStack.TargetID = records.TargetID{}
		leftTargetIDs = nil
	}

	collector := newEventCollector(newLogContext())
	for _, leftTargetID := range leftTargetIDs {
		leftStack := stack
		leftStack.TargetID = leftTargetID
		movedLeftStack := movedStack
		movedLeftStack.TargetID = leftTargetID
		err := r.engine.CopyRecords(ctx, leftStack, movedLeftStack, engine.CopyRecordsOptions{
			Events:       collector,
			RemoveSource: true,
		})
		if err != nil {
			return false, collector.buildDiagnostics(nil, err)
		}
	}
	err = r.engine.CopyRecords(ctx, stack, movedStack, engine.CopyRecordsOptions{
		Events:       collector,
		RemoveSource: true,
	})
	if err == nil {
		return true, collector.buildDiagnostics(nil, nil)
	}
	hasRecordsToCopy, checkErr := r.engine.HasRecordsToCopy(ctx, stack, movedStack)
	if checkErr != nil || hasRecordsToCopy {
		return false, collector.buildDiagnostics(nil, err)
	}
	diags.AddWarning(
		fmt.Sprintf("The records of %s were copied, but could not be removed from %s", stack.Manifest.Name, stack.Manifest.Records),
		err.Error()+"\nRemove them, because they are no longer up to date and the nemo command can still read them there.",
	)
	return true, diags
}

// findRecords returns the stack of a configuration, with its records where they
// are now. If the configuration gives another place for them, movedStack is the
// stack with its records in that place. Otherwise, it is nil.
func (r *nemoStackResource) findRecords(ctx context.Context, configuration, state nemoStackResourceModel) (stack engine.Stack, movedStack *engine.Stack, diags diag.Diagnostics) {
	configuredStack := newStack(r.expandConfiguration(configuration), configuration.Records, state.RecordsJSON, state.lastAppliedTargetID())
	if state.Records.ValueString() == configuration.Records.ValueString() {
		return configuredStack, nil, nil
	}

	currentStack := newStack(r.expandConfiguration(configuration), state.Records, state.RecordsJSON, state.lastAppliedTargetID())
	hasRecordsToCopy, err := r.engine.HasRecordsToCopy(ctx, currentStack, configuredStack)
	if errdefs.IsAlreadyExists(err) {
		diags.AddAttributeError(
			path.Root("records"),
			"nemo: "+err.Error(),
			"If an interrupted apply moved the records to the new location, the records there are the latest. To use them, run terraform state rm nemo_stack.NAME, then terraform import nemo_stack.NAME "+formatImportID(configuration)+".",
		)
		return engine.Stack{}, nil, diags
	}
	if err != nil {
		return engine.Stack{}, nil, convertError(err)
	}
	if !hasRecordsToCopy {
		return configuredStack, nil, nil
	}
	diags = r.checkRecordsAreNotShared(ctx, currentStack, state)
	if diags.HasError() {
		return engine.Stack{}, nil, diags
	}
	return currentStack, &configuredStack, nil
}

// checkRecordsAreNotShared returns an error if somebody else has the stack on another target,
// and uses an installation that is on no target, such as a bucket. Its records cannot be
// moved: only one of the two stacks would have it.
func (r *nemoStackResource) checkRecordsAreNotShared(ctx context.Context, stack engine.Stack, state nemoStackResourceModel) diag.Diagnostics {
	stackRecords, _, err := r.engine.GetRecords(ctx, stack)
	if err != nil {
		return convertError(err)
	}
	var diags diag.Diagnostics
	if stackRecords == nil {
		return diags
	}
	previousTargets := []string{}
	for _, targetID := range state.previousTargetIDs() {
		previousTargets = append(previousTargets, targetID.String())
	}
	for _, name := range slices.Sorted(maps.Keys(stackRecords.Installations)) {
		if len(stackRecords.ListTargetsThatShare(name, previousTargets)) > 0 {
			diags.AddAttributeError(
				path.Root("records"),
				fmt.Sprintf("The records of %s cannot move: %s is also used by the stack of another Docker", stack.Manifest.Name, name),
				"Both stacks have their records in "+stack.Manifest.Records+". Keep this location, or uninstall one of the stacks first.",
			)
			return diags
		}
	}
	return diags
}
