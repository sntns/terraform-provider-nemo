package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/errdefs"
	"github.com/sntns/nemo/pkg/event"
	"github.com/sntns/nemo/pkg/plan"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/target"
)

// Create installs a stack. It returns an error if the stack already exists. If
// Create fails after it has installed something, it saves the stack in the
// state, and Terraform marks the resource as tainted.
func (r *nemoStackResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	// It has the digests of the plan: the bundles are those of the plan, even if a tag
	// moved since.
	configuration, diags := readPlannedConfiguration(ctx, req.Plan, req.Config)
	resp.Diagnostics.Append(diags...)
	var plannedState nemoStackResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plannedState)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := configuration.Timeouts.Create(ctx, 0)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	upContext := ctx
	if timeout > 0 {
		timeoutContext, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		upContext = timeoutContext
	}

	stack := newStack(r.expandConfiguration(configuration), configuration.Records, types.StringNull(), records.TargetID{})
	// Up makes this check too, but it first saves in the records the runs that it finds on
	// the target. They may be those of another stack.
	if err := r.engine.CheckStackIsNew(upContext, stack); errdefs.IsAlreadyExists(err) {
		resp.Diagnostics.AddError(err.Error(), formatExistingStackAdvice(configuration))
		return
	}
	collector := newEventCollector(newLogContext())
	result, err := r.engine.Up(upContext, stack, engine.UpOptions{
		Events:        collector,
		Policy:        plan.PolicyOnChange,
		CallerInputs:  r.providerData.callerInputs,
		CheckStatuses: true,
		CreateOnly:    true,
	})
	if result == nil && errdefs.IsAlreadyExists(err) {
		resp.Diagnostics.AddError(
			err.Error(),
			formatExistingStackAdvice(configuration),
		)
		return
	}
	createDiags := collector.buildDiagnostics(result, err)
	if err != nil && isFullyApplied(result) {
		// The records could not be saved or unlocked. An error would taint the resource, and
		// the next apply would install the whole stack again.
		createDiags = convertToWarnings(createDiags)
		err = nil
	}
	resp.Diagnostics.Append(createDiags...)
	if err != nil && errors.Is(upContext.Err(), context.DeadlineExceeded) {
		resp.Diagnostics.AddAttributeError(
			path.Root("timeouts").AtName("create"),
			"nemo: timeouts.create exceeded",
			"The operations that were still running were stopped. Give a longer timeouts.create if needed.",
		)
	}
	if result == nil {
		return
	}

	// Save what was done in the state, even after a ^C
	stack.TargetID = target.ParseIdentity(result.Plan.Target)
	plannedState.InstalledOn = flattenTargetID(stack.TargetID)
	stackRecords, isRefreshed, diags := r.refreshState(context.WithoutCancel(ctx), stack, &plannedState)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		if isRefreshed && hasNothingToUninstall(stackRecords) {
			return
		}
		resp.Diagnostics.Append(keepVolumesOfTaintedStack(&plannedState, stackRecords)...)
	}
	resp.Diagnostics.Append(saveState(ctx, &plannedState, &resp.State, resp.Identity)...)
}

// isFullyApplied reports whether every node of an apply has succeeded.
func isFullyApplied(result *engine.Result) bool {
	if result == nil {
		return false
	}
	return !slices.ContainsFunc(result.Nodes, func(node plan.NodeResult) bool {
		return node.Status != event.Done && node.Status != event.Unchanged
	})
}

func convertToWarnings(diags diag.Diagnostics) diag.Diagnostics {
	var warnings diag.Diagnostics
	for _, diagnostic := range diags {
		warnings.AddWarning(diagnostic.Summary(), diagnostic.Detail())
	}
	return warnings
}

func formatExistingStackAdvice(configuration nemoStackResourceModel) string {
	return "To manage the existing stack with this resource, run terraform import nemo_stack.NAME " + formatImportID(configuration) + ". " +
		"If the resource already manages it, because an earlier create failed, run terraform untaint nemo_stack.NAME, then apply."
}

// hasNothingToUninstall reports whether a create that failed left nothing on the
// target. It returns false if nemo lost the connection to an installer: the
// result of its run is not known.
func hasNothingToUninstall(stackRecords *records.StackRecords) bool {
	if stackRecords == nil {
		return true
	}
	for _, installation := range stackRecords.Installations {
		if installation.IsPresent() || installation.PendingRun != nil {
			return false
		}
	}
	return true
}

// keepVolumesOfTaintedStack changes the state of a stack whose create failed, so
// that its volumes stay when the next apply destroys it. The user did not ask
// for this destroy. It returns a warning that says what the next apply does.
func keepVolumesOfTaintedStack(state *nemoStackResourceModel, stackRecords *records.StackRecords) diag.Diagnostics {
	state.RemoveVolumesOnDestroy = types.BoolValue(false)

	installedNames := "what is installed"
	if stackRecords != nil && len(stackRecords.ListPresentVersions()) > 0 {
		installedNames = strings.Join(slices.Sorted(maps.Keys(stackRecords.ListPresentVersions())), ", ")
	}
	var diags diag.Diagnostics
	diags.AddWarning(
		fmt.Sprintf("The next apply will uninstall %s and install the whole stack again", installedNames),
		"Terraform marks a resource as tainted when its create fails. The volumes will be kept. To continue from what is installed instead, run terraform untaint nemo_stack.NAME, then apply.",
	)
	return diags
}
