package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-log/tfsdklog"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/errdefs"
	"github.com/sntns/nemo/pkg/event"
	"github.com/sntns/nemo/pkg/plan"
)

// maxInstallerLines is the number of log lines of an installer that a
// diagnostic shows, if the installer did not report why it failed.
const maxInstallerLines = 10

// eventCollector receives the events of one call of the engine. It writes them
// to the logs of Terraform, which are the only thing that the user can see
// during an apply. It also keeps what the diagnostics need: the warnings, and
// the last lines of the installers.
type eventCollector struct {
	logContext context.Context //nolint:containedctx // it has the logger

	mutex        sync.Mutex
	runningNodes map[string]*runningNode
	warnings     []event.Event
	logTail      event.LogTail
}

// runningNode is a node of the plan that an apply works on.
type runningNode struct {
	startedAt         time.Time
	readyServiceCount int
}

func newEventCollector(logContext context.Context) *eventCollector {
	return &eventCollector{
		logContext:   logContext,
		runningNodes: map[string]*runningNode{},
		logTail:      event.LogTail{MaxLines: maxInstallerLines},
	}
}

// newLogContext returns a context that is only used for the logs. The context
// of a request has ten log fields, and Terraform would write them after each
// line, in a different order each time.
func newLogContext() context.Context {
	return tfsdklog.NewRootProviderLogger(
		context.Background(),
		tfsdklog.WithLogName("nemo"),
		tfsdklog.WithoutLocation(),
		tfsdklog.WithStderrFromInit(),
		tfsdklog.WithLevelFromEnv("TF_LOG_PROVIDER"),
	)
}

// Emit implements event.Sink.
func (c *eventCollector) Emit(newEvent event.Event) {
	if newEvent.Kind == event.Plan {
		// Remove the text: it may have a value that Terraform hides. The plan
		// of Terraform shows the change.
		newEvent.Text = ""
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.logEvent(newEvent)
	c.logTail.Emit(newEvent)
	if newEvent.Kind == event.Warning {
		c.warnings = append(c.warnings, newEvent)
	}
}

// logEvent writes the start and the end of a node at INFO. It writes what
// happens to each service, image and bundle at DEBUG, because a stack may have
// hundreds of services. The line of the end of a node has its duration.
func (c *eventCollector) logEvent(newEvent event.Event) {
	line := formatLogLine(newEvent)

	if newEvent.Kind == event.Step && newEvent.NodeID != "" {
		node := c.runningNodes[newEvent.NodeID]
		isNodeStep := newEvent.Resource == ""
		isServiceStep := strings.HasPrefix(newEvent.Resource, "service:")
		if node == nil {
			if isNodeStep && !newEvent.Status.IsEnded() {
				c.runningNodes[newEvent.NodeID] = &runningNode{startedAt: time.Now()}
			}
		} else if isNodeStep && newEvent.Status.IsEnded() {
			duration := time.Since(node.startedAt).Round(time.Second)
			switch node.readyServiceCount {
			case 0:
				line += fmt.Sprintf(" (%s)", duration)
			case 1:
				line += fmt.Sprintf(" (%s, 1 service)", duration)
			default:
				line += fmt.Sprintf(" (%s, %d services)", duration, node.readyServiceCount)
			}
			delete(c.runningNodes, newEvent.NodeID)
		} else if isServiceStep && newEvent.Status == event.Done {
			node.readyServiceCount++
		}
	}

	if newEvent.Kind == event.Warning {
		tflog.Warn(c.logContext, line)
		return
	}
	if newEvent.Kind == event.Log {
		tflog.Debug(c.logContext, line)
		return
	}
	if newEvent.Status == event.Failed {
		tflog.Info(c.logContext, line)
		return
	}
	isLockStep := strings.HasPrefix(newEvent.Resource, "lock:")
	isImageNode := strings.HasPrefix(newEvent.NodeID, plan.LoadImageNodeID(""))
	if isImageNode || newEvent.Resource != "" && !isLockStep {
		tflog.Debug(c.logContext, line)
		return
	}
	tflog.Info(c.logContext, line)
}

// formatLogLine returns the log line of an event, such as "shop: api: wait
// service shop_api: working: 1/2 running".
func formatLogLine(newEvent event.Event) string {
	subject := newEvent.Stack
	if newEvent.NodeID != "" {
		subject += ": " + formatNodeName(newEvent.NodeID)
	}
	if newEvent.Kind == event.Plan {
		subject += ": plan"
	}
	resource := strings.Replace(newEvent.Resource, ":", " ", 1)
	step := strings.TrimSpace(string(newEvent.Action) + " " + resource)
	text := newEvent.Text
	if newEvent.Reason != "" {
		text = newEvent.Reason
	}

	parts := []string{}
	for _, part := range []string{subject, step, string(newEvent.Status), text} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, ": ")
}

// formatNodeName returns the name of a node to show to the user: "api" for
// installation:api, and "network shop_default" for network:shop_default.
func formatNodeName(nodeID string) string {
	kind, name, _ := strings.Cut(nodeID, ":")
	if kind == string(plan.KindInstallation) {
		return name
	}
	return kind + " " + name
}

// buildDiagnostics returns the diagnostics of an apply. It has the warnings
// that the plan did not already show, an error for each node that failed, and
// one error that lists the nodes that did not run.
func (c *eventCollector) buildDiagnostics(result *engine.Result, err error) diag.Diagnostics {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	var diags diag.Diagnostics

	// Warnings
	planWarnings := []string{}
	if result != nil {
		for _, planWarning := range result.Plan.Warnings {
			planWarning.Subject = ""
			planWarnings = append(planWarnings, planWarning.Error())
		}
	}
	for _, warning := range c.warnings {
		if slices.Contains(planWarnings, warning.Text) {
			continue
		}
		summary := warning.Text
		if warning.NodeID != "" {
			summary = formatNodeName(warning.NodeID) + ": " + warning.Text
		}
		diags.AddWarning(summary, "")
	}

	// Error of the call
	if err == nil {
		return diags
	}
	var applyError *engine.ApplyError
	if !errors.As(err, &applyError) {
		if errors.Is(err, errdefs.ErrConflict) && result == nil {
			diags.AddError("nemo: the stack changed since the plan", err.Error())
			return diags
		}
		diags.Append(convertError(err)...)
		if result == nil {
			return diags
		}
		// The nodes have ended, then the records could not be saved or unlocked.
		applyError = &engine.ApplyError{Result: result}
	}

	// Nodes that failed
	for _, failedNode := range applyError.FailedNodes() {
		nodeName := formatNodeName(failedNode.ID)
		details := []string{}
		installerLines := c.logTail.ListLines(event.Event{
			Stack:  applyError.Result.Plan.Stack,
			NodeID: failedNode.ID,
		})
		if len(installerLines) > 0 {
			details = append(details, "Last lines of the log of the installer:")
			details = append(details, installerLines...)
		}
		for _, diagnostic := range errdefs.AsDiagnostics(failedNode.Err) {
			remedy := formatRemedy(diagnostic.Remedy)
			if remedy != "" {
				details = append(details, remedy)
			}
		}
		// Some errors already start with the name of the node.
		nodeError := strings.TrimPrefix(failedNode.Error, nodeName+": ")
		diags.AddError(nodeName+": "+nodeError, strings.Join(details, "\n"))
	}

	// Nodes that were stopped, and nodes that did not start
	canceledNames := []string{}
	notRunNames := []string{}
	for _, node := range applyError.Result.Nodes {
		if node.Status == event.Canceled {
			canceledNames = append(canceledNames, formatNodeName(node.ID))
		}
		if node.Status == event.NotRun {
			notRunNames = append(notRunNames, formatNodeName(node.ID))
		}
	}
	notApplied := []string{}
	if len(canceledNames) > 0 {
		notApplied = append(notApplied, string(event.Canceled)+": "+strings.Join(canceledNames, ", "))
	}
	if len(notRunNames) > 0 {
		notApplied = append(notApplied, string(event.NotRun)+": "+strings.Join(notRunNames, ", "))
	}
	if len(notApplied) > 0 {
		diags.AddError("nemo: part of the stack was not applied", strings.Join(notApplied, "; "))
	}
	return diags
}
