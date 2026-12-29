package provider

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-log/tflogtest"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/errdefs"
	"github.com/sntns/nemo/pkg/event"
	"github.com/sntns/nemo/pkg/plan"
)

// Terraform shows nothing during an apply: its diagnostics are all there is.
func TestBuildDiagnostics(t *testing.T) {
	for name, test := range map[string]struct {
		events   []event.Event
		result   *engine.Result
		err      error
		expected []string
	}{
		"it went well, with a warning": {
			events: []event.Event{
				{
					Kind:   event.Warning,
					NodeID: "installation:api",
					Text:   "its volumes stay",
				},
				{
					Kind:   event.Log,
					NodeID: "installation:api",
					Text:   "installed",
				},
			},
			expected: []string{"WARNING api: its volumes stay"},
		},
		"a warning of its plan, which Terraform showed": {
			events: []event.Event{{Kind: event.Warning, Text: "its records name another target\n  run nemo down there"}},
			result: &engine.Result{
				Plan: &plan.Plan{
					Warnings: errdefs.Diagnostics{
						{
							Subject: "shop",
							Summary: "its records name another target",
							Detail:  "run nemo down there",
						},
					},
				},
			},
		},
		"an installer that did not say why it failed": {
			events: []event.Event{
				{
					Kind:   event.Log,
					NodeID: "installation:database",
					Text:   "no space left on device",
				},
				{
					Kind:   event.Log,
					NodeID: "installation:other",
					Text:   "unasked",
				},
			},
			err: &engine.ApplyError{
				Result: &engine.Result{
					Plan: &plan.Plan{},
					Nodes: []plan.NodeResult{
						{
							ID:     "installation:database",
							Status: event.Failed,
							Error:  "the installer exited with code 1",
						},
						{ID: "installation:api", Status: event.NotRun},
					},
				},
			},
			expected: []string{
				"ERROR database: the installer exited with code 1: Last lines of the log of the installer: no space left on device",
				"ERROR nemo: part of the stack was not applied: not run: api",
			},
		},
		"it was stopped": {
			err:      &engine.ApplyError{Result: &engine.Result{Plan: &plan.Plan{}, Nodes: []plan.NodeResult{{ID: "installation:api", Status: event.Canceled}}}},
			expected: []string{"ERROR nemo: part of the stack was not applied: canceled: api"},
		},
		"all that was to be done failed": {
			err: &engine.ApplyError{
				Result: &engine.Result{
					Plan: &plan.Plan{},
					Nodes: []plan.NodeResult{
						{
							ID:     "installation:api",
							Status: event.Failed,
							Error:  "no such image",
							Err:    errdefs.Diagnostics{{Remedy: errdefs.Remedy{Code: errdefs.RemedyGiveOutput}}},
						},
					},
				},
			},
			expected: []string{"ERROR api: no such image: " + formatRemedy(errdefs.Remedy{Code: errdefs.RemedyGiveOutput})},
		},
	} {
		collector := newEventCollector(t.Context())
		for _, newEvent := range test.events {
			collector.Emit(newEvent)
		}
		var messages []string
		for _, diagnostic := range collector.buildDiagnostics(test.result, test.err) {
			messages = append(messages, strings.TrimSuffix(strings.ToUpper(diagnostic.Severity().String())+" "+diagnostic.Summary()+": "+strings.ReplaceAll(diagnostic.Detail(), "\n", " "), ": "))
		}
		if strings.Join(messages, "\n") != strings.Join(test.expected, "\n") {
			t.Errorf("%s: expected\n%s\ngot\n%s", name, strings.Join(test.expected, "\n"), strings.Join(messages, "\n"))
		}
	}
}

// At INFO, an apply is a line as an installation begins and one as it ends: a
// stack has hundreds of services, and each says several times how it is.
func TestEmitLogLevels(t *testing.T) {
	var logs strings.Builder
	collector := newEventCollector(tflogtest.RootLogger(t.Context(), &logs))
	emitStep := func(resource string, action event.Action, status event.Status, text string) {
		collector.Emit(event.Event{
			Kind:     event.Step,
			Stack:    "shop",
			NodeID:   "installation:api",
			Resource: resource,
			Action:   action,
			Status:   status,
			Text:     text,
		})
	}
	collector.Emit(event.Event{
		Kind:     event.Step,
		Stack:    "shop",
		Resource: "bundle:registry.example.com/api:1.4.0",
		Action:   event.ActionRead,
		Status:   event.Working,
	})
	emitStep("", "upgrade", event.Working, "")
	emitStep("service:api", event.ActionWait, event.Working, "0/2 running")
	emitStep("service:api", event.ActionWait, event.Working, "1/2 running")
	emitStep("service:api", event.ActionWait, event.Done, "2/2 running")
	emitStep("service:web", event.ActionWait, event.Done, "1/1 running")
	emitStep("service:cache", event.ActionWait, event.Failed, "no such image")
	collector.Emit(event.Event{
		Kind:    event.Step,
		Stack:   "shop",
		NodeID:  "load:nginx@sha256:aa",
		Action:  "load",
		Status:  event.Working,
		Current: 10,
		Total:   20,
	})
	emitStep("", "upgrade", event.Done, "")
	entries, err := tflogtest.MultilineJSONDecode(strings.NewReader(logs.String()))
	if err != nil {
		t.Fatal(err)
	}
	var infoLines, debugLines []string
	for _, entry := range entries {
		if entry["@level"] == "debug" {
			debugLines = append(debugLines, entry["@message"].(string))
			continue
		}
		infoLines = append(infoLines, entry["@message"].(string))
		for name := range entry {
			if !strings.HasPrefix(name, "@") {
				t.Errorf("%s: expected no field %s", entry["@message"], name)
			}
		}
	}
	expected := []string{"shop: api: upgrade: working", "shop: api: wait service cache: failed: no such image", "shop: api: upgrade: done (0s, 2 services)"}
	if !slices.Equal(infoLines, expected) || len(debugLines) != 6 {
		t.Errorf("expected at INFO\n%s\ngot\n%s\nand at DEBUG\n%s", strings.Join(expected, "\n"), strings.Join(infoLines, "\n"), strings.Join(debugLines, "\n"))
	}
}

// The text of a log line says what is done, and how it goes.
func TestFormatLogLine(t *testing.T) {
	for expected, newEvent := range map[string]event.Event{
		"shop: up: working": {
			Kind:   event.Step,
			Action: "up",
			Status: event.Working,
		},
		"shop: connect target swarm: working: ssh://prod": {
			Kind:     event.Step,
			Action:   event.ActionConnect,
			Resource: "target:swarm",
			Status:   event.Working,
			Text:     "ssh://prod",
		},
		"shop: api: plan: upgrade": {
			Kind:   event.Plan,
			NodeID: "installation:api",
			Action: "upgrade",
		},
		"shop: api: upgrade: working": {
			Kind:   event.Step,
			NodeID: "installation:api",
			Action: "upgrade",
			Status: event.Working,
		},
		"shop: api: wait service shop_api: working: 1/2 running": {
			Kind:     event.Step,
			NodeID:   "installation:api",
			Action:   event.ActionWait,
			Resource: "service:shop_api",
			Status:   event.Working,
			Text:     "1/2 running",
		},
		"shop: api: upgrade: failed: no space left on device": {
			Kind:   event.Step,
			NodeID: "installation:api",
			Action: "upgrade",
			Status: event.Failed,
			Text:   "the installer exited with code 1",
			Reason: "no space left on device",
		},
		"shop: network shop_default: remove: done": {
			Kind:   event.Step,
			NodeID: "network:shop_default",
			Action: "remove",
			Status: event.Done,
		},
		"shop: api: rendering the services": {
			Kind:   event.Log,
			NodeID: "installation:api",
			Text:   "rendering the services",
		},
		"shop: its records name another target, where api stays": {Kind: event.Warning, Text: "its records name another target, where api stays"},
	} {
		newEvent.Stack = "shop"
		if got := formatLogLine(newEvent); got != expected {
			t.Errorf("expected %q, got %q", expected, got)
		}
	}
}

// Terraform does not tell a provider that a parameter is a sensitive variable.
func TestParameterValuesAreNotLogged(t *testing.T) {
	var logs strings.Builder
	newEventCollector(tflogtest.RootLogger(t.Context(), &logs)).Emit(event.Event{
		Kind:   event.Plan,
		Stack:  "shop",
		NodeID: "installation:api",
		Action: "upgrade",
		Text:   "parameter admin-password: hunter2 → hunter3",
	})
	if messages := logs.String(); !strings.Contains(messages, `"@message":"shop: api: plan: upgrade"`) || strings.Contains(messages, "hunter") {
		t.Errorf("expected the log of the plan without the value, got %s", messages)
	}
}
