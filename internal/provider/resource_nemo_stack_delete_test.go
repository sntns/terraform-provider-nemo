package provider

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/sntns/nemo/pkg/driver"
	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/event"
	"github.com/sntns/nemo/pkg/manifest"
	"github.com/sntns/nemo/pkg/orchestrator/orchestratortest"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/target"
)

// vendorStack is a stack with one bundle, which nemo did not build. The verb is
// for the attributes of its installation.
const vendorStack = `
resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"

  target = {
    orchestrator = "swarm"
  }

  installations = {
    vendor = {
      version = "1.0.0"
      %s
    }
  }
}
`

// A secret parameter of a bundle that nemo did not build applies to every
// action: a destroy reads it in the provider block, because it is not in the
// state. A bundle that nemo built needs no parameter to uninstall.
func TestStackDestroyWithSecretParameter(t *testing.T) {
	testCases := []struct {
		name             string
		isBuiltByNemo    bool
		providerBlock    string
		isRefused        bool
		expectedPassword string
	}{
		{
			name:          "bundle that nemo built",
			isBuiltByNemo: true,
		},
		{
			name:      "not given",
			isRefused: true,
		},
		{
			name: "given as a credential",
			providerBlock: `
provider "nemo" {
  credentials = {
    admin-password = {
      value = "hunter2"
    }
  }
}
`,
			isRefused: true,
		},
		{
			name: "given for every installation",
			providerBlock: `
provider "nemo" {
  parameters = {
    admin-password = "hunter2"
  }
}
`,
			expectedPassword: "hunter2",
		},
		{
			name: "given for this installation too",
			providerBlock: `
provider "nemo" {
  parameters = {
    admin-password = "hunter2"
  }
  installations = {
    vendor = {
      parameters = {
        admin-password = "closer"
      }
    }
  }
}
`,
			expectedPassword: "closer",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			passwordParameter := map[string]any{
				"definition":  "secret",
				"destination": map[string]any{"env": "ADMIN_PASSWORD"},
				"required":    true,
			}
			if testCase.isBuiltByNemo {
				passwordParameter["applyTo"] = []any{"install", "upgrade"}
			}
			world.pushBundle(t, "vendor", "1.0.0", testCase.isBuiltByNemo, map[string]any{
				"definitions": map[string]any{"secret": map[string]any{"type": "string", "writeOnly": true}},
				"parameters":  map[string]any{"admin-password": passwordParameter},
			})
			world.driver.RegisterProgram(formatInstallerImage("vendor", "1.0.0"), succeedInstaller)

			stack := fmt.Sprintf(vendorStack, `parameters_wo = {
        admin-password = "first"
      }`)
			steps := []testresource.TestStep{
				{
					Config: testCase.providerBlock + stack,
				},
			}
			if testCase.isRefused {
				steps = append(steps,
					testresource.TestStep{
						Config:      testCase.providerBlock + stack,
						Destroy:     true,
						ExpectError: regexp.MustCompile(`(?s)admin-password.*parameters\s+of\s+the\s+provider\s+block`),
					},
					testresource.TestStep{
						Config: `
provider "nemo" {
  parameters = {
    admin-password = ""
  }
}
` + stack,
						Check: world.expectOperations("install vendor"),
					},
				)
			}
			testresource.UnitTest(t, testresource.TestCase{
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps:                    steps,
				CheckDestroy: func(*terraform.State) error {
					password := world.getLastEnvironment(t, "uninstall", "vendor")["ADMIN_PASSWORD"]
					if password != testCase.expectedPassword {
						return fmt.Errorf("expected the password %q for the uninstall, got %q", testCase.expectedPassword, password)
					}
					return nil
				},
			})
		})
	}
}

// A parameter that is not a secret is in the state, for a destroy to read it.
func TestStackDestroyWithParameter(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	world.pushBundle(t, "vendor", "1.0.0", false, map[string]any{
		"definitions": map[string]any{"text": map[string]any{"type": "string"}},
		"parameters": map[string]any{
			"purge": map[string]any{
				"definition":  "text",
				"destination": map[string]any{"env": "PURGE"},
				"required":    true,
				"applyTo":     []any{"uninstall"},
			},
		},
	})
	world.driver.RegisterProgram(formatInstallerImage("vendor", "1.0.0"), succeedInstaller)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(vendorStack, `parameters = {
        purge = "all"
      }`),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if purge := world.getLastEnvironment(t, "uninstall", "vendor")["PURGE"]; purge != "all" {
				return fmt.Errorf("expected PURGE=all for the uninstall, got %q", purge)
			}
			return nil
		},
	})
}

// The volumes of a stack stay after a destroy, unless its configuration says to
// remove them.
func TestStackDestroyVolumes(t *testing.T) {
	for _, isRemoved := range []bool{false, true} {
		t.Run(fmt.Sprintf("remove_volumes_on_destroy = %v", isRemoved), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: newShopStack(fmt.Sprintf("remove_volumes_on_destroy = %v", isRemoved)),
						Check: func(*terraform.State) error {
							world.target.AddVolume("shop", target.Volume{Name: "shop_data"})
							return nil
						},
					},
				},
				CheckDestroy: func(*terraform.State) error {
					if hasVolume := world.target.HasVolume("shop_data"); hasVolume == isRemoved {
						return fmt.Errorf("unexpected volume after the destroy: present %v", hasVolume)
					}
					return nil
				},
			})
		})
	}
}

// The records cannot be read after the uninstalls: nothing says that the stack is
// gone, so it stays in the state.
func TestStackDestroyThenRecordsDown(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	world.driver.RegisterProgram(formatInstallerImage("legacy", "1.0.0"), func(_ context.Context, operation driver.Operation, _ event.Sink) driver.Exit {
		if operation.Action == "uninstall" {
			world.setStoreDown(true)
		}
		return driver.Exit{}
	})
	configuration := fmt.Sprintf(`
provider "nemo" {
  credentials = {
    vendor-token = {
      value = "s3cret"
    }
  }
}

resource "nemo_stack" "shop" {
  name    = "shop"
  remote  = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"
  records = %q

  target = {
    orchestrator = "swarm"
  }

  installations = {
    legacy = {
      version = "1.0.0"
    }
  }
}
`, t.TempDir())
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		CheckDestroy:             world.expectOperations("install legacy", "uninstall legacy"),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				Config:      configuration,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)records of shop cannot be read again.*503 Service\s+Unavailable`),
			},
			{
				PreConfig: func() {
					world.setStoreDown(false)
				},
				Config:  configuration,
				Destroy: true,
			},
		},
	})
}

// The provider block leads to another Docker than the one of the stack: a destroy
// changes nothing, even if that Docker has a stack with the same name in the
// same records. It works again once the provider block is right.
func TestStackDestroyOnAnotherTarget(t *testing.T) {
	for _, usesSharedRecords := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared records %v", usesSharedRecords), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			otherTarget := orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
			configuration := newShopStack()
			recordsFolder := ""
			if usesSharedRecords {
				recordsFolder = t.TempDir()
				configuration = newShopStack(newRecordsAttribute(recordsFolder))
			}
			expectedError := regexp.MustCompile(`last apply of shop was on swarm k2x9, and this destroy would`)
			if usesSharedRecords {
				// Terraform first plans the configuration, which is refused too.
				expectedError = regexp.MustCompile("the stack already exists on swarm other|this destroy would")
			}
			expectedOperations := []string{"install database", "install api"}
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: configuration,
					},
					{
						PreConfig: func() {
							world.currentTarget = otherTarget
							if usesSharedRecords {
								world.upFromAnotherClient(t, recordsFolder)
								expectedOperations = append(expectedOperations, "install database", "install api")
							}
						},
						Config:      configuration,
						Destroy:     true,
						ExpectError: expectedError,
					},
					{
						PreConfig: func() {
							if operations := world.listOperations(); !slices.Equal(operations, expectedOperations) {
								t.Errorf("expected the operations %q, got %q", expectedOperations, operations)
							}
							world.currentTarget = world.target
						},
						Config:  configuration,
						Destroy: true,
					},
				},
				CheckDestroy: func(*terraform.State) error {
					expectedOperations = append(expectedOperations, "uninstall api", "uninstall database")
					return world.expectOperations(expectedOperations...)(nil)
				},
			})
		})
	}
}

// Somebody uninstalled the stack, and the provider block now leads to a Docker
// where somebody else has the same one: a destroy leaves it.
func TestPlanDestroyOnTargetOfAnotherClient(t *testing.T) {
	world := newFakeWorld(t)
	folder := t.TempDir()
	world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
	world.upFromAnotherClient(t, folder)
	state := nemoStackResourceModel{
		lastAppliedTargetID: records.TargetID{Kind: "swarm", ID: "k2x9"},
		Name:                types.StringValue("shop"),
		Remote:              types.StringValue("docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"),
		Records:             types.StringValue(folder),
		Target:              &stackTargetModel{Orchestrator: types.StringValue("swarm")},
		Installations: map[string]installationModel{
			"database": {Version: types.StringValue("16.2.0")},
			"api":      {Version: types.StringValue("1.4.0")},
		},
		Installed: types.MapValueMust(types.StringType, nil),
	}
	stackResource := nemoStackResource{engine: world.engine, providerData: &nemoProviderData{}}

	_, _, diags := stackResource.planDestroy(t.Context(), state, false)

	expectedError := "The last apply of shop was on swarm k2x9, and this destroy would connect to swarm other"
	if len(diags) != 1 || diags[0].Summary() != expectedError {
		t.Errorf("expected the error %q, got %v", expectedError, diags)
	}
}

// upFromAnotherClient installs the stack shop with the nemo command of somebody
// else.
func (w *fakeWorld) upFromAnotherClient(t *testing.T, recordsFolder string) {
	t.Helper()
	otherManifest := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Name:          "shop",
		Remote:        "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}",
		Records:       recordsFolder,
		Target:        manifest.Target{Orchestrator: "swarm"},
		Installations: []manifest.Installation{
			{
				Name:   "database",
				Bundle: manifest.BundleRef{Version: "16.2.0"},
			},
			{
				Name:   "api",
				Bundle: manifest.BundleRef{Version: "1.4.0"},
			},
		},
	}
	if _, err := w.engine.Up(t.Context(), engine.Stack{Manifest: otherManifest}, engine.UpOptions{}); err != nil {
		t.Fatal(err)
	}
}

// A destroy that takes longer than its limit is stopped, and the next one
// continues.
func TestStackDestroyTimeout(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), func(ctx context.Context, operation driver.Operation, _ event.Sink) driver.Exit {
		if operation.Action == "uninstall" {
			<-ctx.Done()
		}
		return driver.Exit{}
	})
	configuration := newShopStack("timeouts = {\n    delete = \"1s\"\n  }")
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				Config:      configuration,
				Destroy:     true,
				ExpectError: regexp.MustCompile("timeouts.delete exceeded"),
			},
			{
				PreConfig: func() {
					world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), succeedInstaller)
				},
				Config:  configuration,
				Destroy: true,
			},
		},
	})
}

func TestPlanDestroyRefusals(t *testing.T) {
	shopInstallations := map[string]installationModel{
		"database": {Version: types.StringValue("16.2.0")},
	}
	otherInstallations := map[string]installationModel{
		"api": {Version: types.StringValue("1.4.0")},
	}
	testCases := []struct {
		name          string
		installations map[string]installationModel
		installed     types.Map
		expectedError string
	}{
		{
			name:          "imported and not applied",
			installed:     types.MapValueMust(types.StringType, nil),
			expectedError: "The state does not say where shop is installed",
		},
		{
			name:          "installed by another client",
			installations: otherInstallations,
			installed:     types.MapValueMust(types.StringType, nil),
			expectedError: "database 16.2.0 would be uninstalled, but it is not in the state",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			world := newFakeWorld(t)
			state := nemoStackResourceModel{
				Name:          types.StringValue("shop"),
				Remote:        types.StringValue("docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"),
				Records:       types.StringValue(t.TempDir()),
				Target:        &stackTargetModel{Orchestrator: types.StringValue("swarm")},
				Installations: shopInstallations,
				Installed:     testCase.installed,
			}
			stackResource := nemoStackResource{engine: world.engine, providerData: &nemoProviderData{}}
			stack := newStack(stackResource.expandState(state), state.Records, state.RecordsJSON, state.lastAppliedTargetID)
			if _, err := world.engine.Up(t.Context(), stack, engine.UpOptions{}); err != nil {
				t.Fatal(err)
			}

			state.Installations = testCase.installations
			_, _, diags := stackResource.planDestroy(t.Context(), state, false)
			if len(diags) != 1 || diags[0].Summary() != testCase.expectedError {
				t.Errorf("expected the error %q, got %v", testCase.expectedError, diags)
			}
		})
	}
}
