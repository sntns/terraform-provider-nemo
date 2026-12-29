package provider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/sntns/nemo/pkg/driver"
	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/event"
	"github.com/sntns/nemo/pkg/orchestrator"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/records/memory"
	"github.com/sntns/nemo/pkg/target"
)

// These tests run the real terraform command. The provider is in this process,
// with an engine whose Docker, installers and registry are fakes.

// shopStack is a stack with two installations. The first verb is for the
// attributes that a test adds.
const shopStack = `
resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"
  %s

  target = {
    orchestrator = "swarm"
  }

  installations = {
    database = {
      version = "16.2.0"
    }
    api = {
      version = "1.4.0"
      parameters = {
        log-level = "info"
      }
    }
  }
}
`

func newShopStack(attributes ...string) string {
	return fmt.Sprintf(shopStack, strings.Join(attributes, "\n  "))
}

// newRecordsAttribute puts the records in a shared folder.
func newRecordsAttribute(folder string) string {
	return fmt.Sprintf("records = %q", folder)
}

// expectOperations fails unless the installers ran these operations, in this
// order.
func (w *fakeWorld) expectOperations(expectedOperations ...string) testresource.TestCheckFunc {
	return func(*terraform.State) error {
		operations := w.listOperations()
		if !slices.Equal(operations, expectedOperations) {
			return fmt.Errorf("expected the operations %q, got %q", expectedOperations, operations)
		}
		return nil
	}
}

// expectNoStack fails if the state has a stack.
func expectNoStack(state *terraform.State) error {
	for address := range state.RootModule().Resources {
		if strings.HasPrefix(address, "nemo_stack.") {
			return fmt.Errorf("expected no stack in the state, got %s", address)
		}
	}
	return nil
}

func TestStackCreateAndDestroy(t *testing.T) {
	for _, usesSharedRecords := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared records %v", usesSharedRecords), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			configuration := newShopStack()
			checkRecords := testresource.TestCheckResourceAttrSet("nemo_stack.shop", "records_json")
			if usesSharedRecords {
				configuration = newShopStack(newRecordsAttribute(t.TempDir()))
				checkRecords = testresource.TestCheckNoResourceAttr("nemo_stack.shop", "records_json")
			}
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				CheckDestroy:             world.expectOperations("install database", "install api", "uninstall api", "uninstall database"),
				Steps: []testresource.TestStep{
					{
						Config: configuration,
						Check: testresource.ComposeTestCheckFunc(
							world.expectOperations("install database", "install api"),
							checkRecords,
							testresource.TestCheckResourceAttr("nemo_stack.shop", "installed.%", "2"),
							testresource.TestCheckResourceAttr("nemo_stack.shop", "installed.database", "16.2.0"),
							testresource.TestCheckResourceAttr("nemo_stack.shop", "outputs.database.url", "postgres://shop_database:5432"),
							testresource.TestCheckResourceAttr("nemo_stack.shop", "installations.api.last_run", "install succeeded"),
							testresource.TestCheckResourceAttr("nemo_stack.shop", "installations.api.digest", "sha256:"+strings.Repeat("a", 64)),
							testresource.TestMatchResourceAttr("nemo_stack.shop", "manifest", regexp.MustCompile("(?s)^installations:.*name: shop\n")),
						),
					},
					{
						Config:   configuration,
						PlanOnly: true,
					},
				},
			})
		})
	}
}

// A create refuses a stack that is there. It leaves no state, for the next
// apply would destroy that stack.
func TestStackCreateExisting(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	world.target.AddService("shop", orchestrator.Service{Installation: "database", Name: "shop_database"}, "")
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		CheckDestroy:             world.expectOperations(),
		Steps: []testresource.TestStep{
			{
				Config:      newShopStack(),
				ExpectError: regexp.MustCompile(`(?s)the stack already exists, with database.*terraform\s+import\s+nemo_stack.NAME\s+shop`),
			},
			{
				Config: "# nothing",
				Check:  expectNoStack,
			},
		},
	})
}

// A create that fails half way is tainted, which is the rule of Terraform. The
// next apply uninstalls what is there and starts again, and keeps the volumes.
func TestStackFailedCreate(t *testing.T) {
	for _, usesSharedRecords := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared records %v", usesSharedRecords), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			world.setFailure("api", "disk full")
			world.target.AddVolume("shop", target.Volume{Name: "shop_data"})
			configuration := newShopStack("remove_volumes_on_destroy = true")
			if usesSharedRecords {
				configuration = newShopStack("remove_volumes_on_destroy = true", newRecordsAttribute(t.TempDir()))
			}
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config:      configuration,
						ExpectError: regexp.MustCompile("api: install failed: disk full"),
					},
					{
						PreConfig: func() { world.setFailure("api", "") },
						Config:    configuration,
						ConfigPlanChecks: testresource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{
								plancheck.ExpectResourceAction("nemo_stack.shop", plancheck.ResourceActionReplace),
							},
						},
						Check: testresource.ComposeTestCheckFunc(
							world.expectOperations("install database", "install api", "uninstall api", "uninstall database", "install database", "install api"),
							func(*terraform.State) error {
								if removedVolumes := world.target.RemovedVolumes(); len(removedVolumes) > 0 {
									return fmt.Errorf("expected the volumes to be kept, got %q removed", removedVolumes)
								}
								return nil
							},
						),
					},
				},
			})
		})
	}
}

// The stack is installed, then its records cannot be read again: it stays in the
// state, and the next refresh reads its results.
func TestStackCreateThenRecordsDown(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), func(context.Context, driver.Operation, event.Sink) driver.Exit {
		world.setStoreDown(true)
		return driver.Exit{}
	})
	configuration := newShopStack(newRecordsAttribute(t.TempDir()))
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				// Terraform refreshes after the apply, and this refresh fails.
				Config:      configuration,
				ExpectError: regexp.MustCompile("503 Service Unavailable"),
			},
			{
				PreConfig: func() { world.setStoreDown(false) },
				Config:    configuration,
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: testresource.ComposeTestCheckFunc(
					world.expectOperations("install database", "install api"),
					testresource.TestCheckResourceAttr("nemo_stack.shop", "installed.%", "2"),
				),
			},
			{
				PreConfig: func() {
					world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), succeedInstaller)
				},
				Config: configuration,
			},
		},
	})
}

// The whole stack is installed, then the last write of the records or the release of their
// lock fails. An error would taint the resource, and the next apply would install
// everything again.
func TestStackCreateThenRecordsFail(t *testing.T) {
	testCases := map[string]func(world *fakeWorld, isFailing bool){
		"last write": func(world *fakeWorld, isFailing bool) {
			world.refusedStatus = ""
			if isFailing {
				world.refusedStatus = records.Succeeded
			}
		},
		"unlock": func(world *fakeWorld, isFailing bool) {
			world.losesUnlock = isFailing
		},
	}
	for name, setFailing := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			setFailing(world, true)
			configuration := newShopStack(newRecordsAttribute(t.TempDir()))
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: configuration,
						Check:  world.expectOperations("install database", "install api"),
					},
					{
						PreConfig: func() {
							world.mu.Lock()
							defer world.mu.Unlock()
							setFailing(world, false)
						},
						Config: configuration,
						Check:  world.expectOperations("install database", "install api"),
					},
				},
			})
		})
	}
}

// An installer fails, then the records cannot be saved: both errors are shown.
func TestStackFailedCreateThenRecordsFail(t *testing.T) {
	for _, expectedError := range []string{"api: .*no port", "cannot save the records"} {
		t.Run(expectedError, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			world.setFailure("api", "no port")
			world.refusedStatus = records.Failed
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config:      newShopStack(newRecordsAttribute(t.TempDir())),
						ExpectError: regexp.MustCompile(expectedError),
					},
				},
			})
		})
	}
}

// The connection is lost while an installer runs: the stack is in the state, and
// the next apply reads the result and replaces the stack.
func TestStackCreateConnectionLost(t *testing.T) {
	for _, installationName := range []string{"database", "api"} {
		for _, usesSharedRecords := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, shared records %v", installationName, usesSharedRecords), func(t *testing.T) {
				t.Parallel()
				world := newFakeWorld(t)
				world.unreachableRun = installationName
				configuration := newShopStack()
				if usesSharedRecords {
					configuration = newShopStack(newRecordsAttribute(t.TempDir()))
				}
				testresource.UnitTest(t, testresource.TestCase{
					ProtoV6ProviderFactories: world.newProviderFactories(),
					Steps: []testresource.TestStep{
						{
							Config:      configuration,
							ExpectError: regexp.MustCompile("connection lost"),
						},
						{
							PreConfig: func() { world.unreachableRun = "" },
							Config:    configuration,
							ConfigPlanChecks: testresource.ConfigPlanChecks{
								PreApply: []plancheck.PlanCheck{
									plancheck.ExpectResourceAction("nemo_stack.shop", plancheck.ResourceActionReplace),
								},
							},
							Check: testresource.TestCheckResourceAttr("nemo_stack.shop", "installed.%", "2"),
						},
					},
				})
			})
		}
	}
}

// Somebody removed the stack and its records: the next plan creates it.
func TestStackRemovedElsewhere(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	configuration := newShopStack(newRecordsAttribute(folder))
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				PreConfig: func() {
					removeFolderContent(t, folder)
					world.target.UninstallInstallation("shop", "api")
					world.target.UninstallInstallation("shop", "database")
				},
				Config: configuration,
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("nemo_stack.shop", plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

// A stack that only has external installations is never in the records.
func TestStackWithNothingToInstall(t *testing.T) {
	t.Parallel()
	configuration := fmt.Sprintf(`
resource "nemo_stack" "shop" {
  name    = "shop"
  records = %q

  installations = {
    database = {
      external = {}
    }
  }
}
`, t.TempDir())
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: newFakeWorld(t).newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				Config:   configuration,
				PlanOnly: true,
			},
		},
	})
}

func TestStackImport(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	configuration := newShopStack(newRecordsAttribute(folder))
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				Config:        configuration,
				ResourceName:  "nemo_stack.shop",
				ImportState:   true,
				ImportStateId: "shop," + folder,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					attributes := states[0].Attributes
					if len(states) != 1 || attributes["installed.api"] != "1.4.0" || attributes["outputs.database.url"] == "" {
						return fmt.Errorf("expected the stack of the records, got %v", attributes)
					}
					return nil
				},
			},
			{
				Config:        configuration,
				ResourceName:  "nemo_stack.shop",
				ImportState:   true,
				ImportStateId: "other," + folder,
				ExpectError:   regexp.MustCompile("Cannot import non-existent remote object"),
			},
			{
				// This was the import ID of version 0.7.
				Config:        configuration,
				ResourceName:  "nemo_stack.shop",
				ImportState:   true,
				ImportStateId: "tcp://10.1.0.10:2376/shop",
				ExpectError:   regexp.MustCompile("invalid stack name tcp://10.1.0.10:2376/shop"),
			},
			{
				Config:        configuration,
				ResourceName:  "nemo_stack.shop",
				ImportState:   true,
				ImportStateId: "," + folder,
				ExpectError:   regexp.MustCompile("the name of the stack is required"),
			},
			{
				// Without the place of its records, nothing can be checked.
				Config:        configuration,
				ResourceName:  "nemo_stack.shop",
				ImportState:   true,
				ImportStateId: "shop,",
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 || states[0].Attributes["name"] != "shop" {
						return fmt.Errorf("expected the stack shop, got %v", states)
					}
					_, hasRecords := states[0].Attributes["records"]
					if hasRecords {
						return fmt.Errorf("expected no records, got %v", states)
					}
					return nil
				},
			},
		},
	})
}

// A write-only value reaches its installer, and is not in the state.
func TestStackWriteOnlyValues(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	testresource.UnitTest(t, testresource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: `
provider "nemo" {
  credentials = {
    vendor-token = {
      value = "SECRET-of-the-block"
    }
  }
}

resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"

  target = {
    orchestrator = "swarm"
  }

  parameters_wo = {
    payment-key = "SECRET-key"
  }

  installations = {
    database = {
      version = "16.2.0"
    }
    api = {
      version = "1.4.0"
    }
    legacy = {
      version = "1.0.0"
      credentials = {
        vendor-token = {
          value_wo = "SECRET-token"
        }
      }
    }
  }
}
`,
				Check: func(state *terraform.State) error {
					if text := state.String(); strings.Contains(text, "SECRET") {
						return fmt.Errorf("expected no secret in the state, got\n%s", text)
					}
					if key := world.getLastEnvironment(t, "install", "api")["PAYMENT_KEY"]; key != "SECRET-key" {
						return fmt.Errorf("expected the installer of api to have its key, got %q", key)
					}
					if token := world.getLastEnvironment(t, "install", "legacy")["VENDOR_TOKEN"]; token != "SECRET-token" {
						return fmt.Errorf("expected the installer of legacy to have its token, got %q", token)
					}
					return nil
				},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if token := world.getLastEnvironment(t, "uninstall", "legacy")["VENDOR_TOKEN"]; token != "SECRET-of-the-block" {
				return fmt.Errorf("expected a destroy to use the token of the provider block, got %q", token)
			}
			return nil
		},
	})
}

// A destroy that lacks a credential uninstalls nothing, and says where to give
// it.
func TestStackDestroyWithoutCredential(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	const providerBlock = `
provider "nemo" {
  credentials = {
    vendor-token = {
      value = "s3cret"
    }
  }
}
`
	const legacyStack = `
resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"

  target = {
    orchestrator = "swarm"
  }

  credentials = {
    vendor-token = {
      value = "s3cret"
    }
  }

  installations = {
    legacy = {
      version = "1.0.0"
    }
  }
}
`
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		CheckDestroy:             world.expectOperations("install legacy", "uninstall legacy"),
		Steps: []testresource.TestStep{
			{
				Config: legacyStack,
			},
			{
				Config:      legacyStack,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Add vendor-token to the credentials of the provider block`),
			},
			{
				Config: providerBlock + legacyStack,
				Check:  world.expectOperations("install legacy"),
			},
		},
	})
}

// A create that takes longer than its limit is stopped, and what it did is in
// the state.
func TestStackCreateTimeout(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), func(ctx context.Context, operation driver.Operation, _ event.Sink) driver.Exit {
		if operation.Action == "install" {
			<-ctx.Done()
		}
		return driver.Exit{}
	})
	configuration := newShopStack("timeouts = {\n    create = \"1s\"\n  }")
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config:      configuration,
				ExpectError: regexp.MustCompile(`timeouts.create exceeded`),
			},
			{
				PreConfig: func() {
					world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), succeedInstaller)
				},
				Config: configuration,
				Check: func(*terraform.State) error {
					if operations := world.listOperations(); !slices.Contains(operations, "uninstall database") {
						return fmt.Errorf("expected the first stack to be uninstalled, got %q", operations)
					}
					return nil
				},
			},
		},
	})
}

// A state of the provider 0.7 is refused, with what to do.
func TestStackUpgradeState(t *testing.T) {
	stateUpgrader := (&nemoStackResource{}).UpgradeState(t.Context())[0]
	var resp resource.UpgradeStateResponse
	stateUpgrader.StateUpgrader(t.Context(), resource.UpgradeStateRequest{}, &resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics[0].Detail(), "Destroy the stack with version 0.7") {
		t.Errorf("expected an error that says what to do, got %v", resp.Diagnostics)
	}
}

func succeedInstaller(context.Context, driver.Operation, event.Sink) driver.Exit {
	return driver.Exit{}
}

// getLastEnvironment returns the environment of the last run of an action.
func (w *fakeWorld) getLastEnvironment(t *testing.T, action, installationName string) map[string]string {
	t.Helper()
	for _, operation := range slices.Backward(w.driver.Operations()) {
		if operation.Action == action && operation.Installation == installationName {
			return operation.Environment
		}
	}
	t.Errorf("expected a run of %s %s, got %q", action, installationName, w.listOperations())
	return nil
}

func removeFolderContent(t *testing.T, folder string) {
	t.Helper()
	filePaths, err := filepath.Glob(filepath.Join(folder, "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, filePath := range filePaths {
		if err := os.RemoveAll(filePath); err != nil {
			t.Fatal(err)
		}
	}
}

// Another configuration has the stack on this Docker, with its records in its own state.
// The create is refused, and writes nothing in the shared records.
func TestStackRefusedCreateWritesNoRecords(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	otherStack := newSharedStack("shop", "")
	otherStack.Records = memory.New(nil)
	if _, err := world.engine.Up(t.Context(), otherStack, engine.UpOptions{}); err != nil {
		t.Fatal(err)
	}
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config:      newShopStack(newRecordsAttribute(folder)),
				ExpectError: regexp.MustCompile("the stack already exists"),
			},
		},
	})
	if stackRecords := world.readRecords(t, folder); stackRecords != nil {
		t.Errorf("expected no records, got %v", stackRecords.ListPresentVersions())
	}
}
