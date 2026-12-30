package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/manifest"
	"github.com/sntns/nemo/pkg/orchestrator"
	"github.com/sntns/nemo/pkg/orchestrator/orchestratortest"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/target"
)

// addressedStack is a stack with the provider block, the attributes, the target and
// the other installations that a test gives.
const addressedStack = `
provider "nemo" {
  %[1]s
  credentials = {
    vendor-token = {
      value = "s3cret"
    }
  }
}

resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"
  %[2]s

  target = {
    %[3]s
  }

  installations = {
    database = {
      version = "16.2.0"
    }
    %[4]s
  }
}
`

const (
	firstAddress  = "orchestrator = \"swarm\"\n    host = \"ssh://vm1\""
	secondAddress = "orchestrator = \"swarm\"\n    host = \"ssh://vm2\""
)

// newFakeWorldWithTwoHosts has the Docker k2x9 at ssh://vm1, p7q1 at ssh://vm2 and m4c8
// at ssh://vm3.
func newFakeWorldWithTwoHosts(t *testing.T) *fakeWorld {
	t.Helper()
	world := newFakeWorld(t)
	world.targetsByAddress = map[string]*orchestratortest.FakeTarget{
		"swarm ssh://vm1": world.target,
		"swarm ssh://vm2": orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "p7q1"}),
		"swarm ssh://vm3": orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "m4c8"}),
	}
	return world
}

// listOperationsWithAddress is listOperations, with the address of each one.
func (w *fakeWorld) listOperationsWithAddress() []string {
	operations := []string{}
	for _, operation := range w.driver.Operations() {
		if operation.Action == "io.cnab.status" {
			continue
		}
		address := "no Docker"
		if operation.Access != nil {
			address = operation.Access.Environment["DOCKER_HOST"]
		}
		operations = append(operations, fmt.Sprintf("%s %s: %s", operation.Action, operation.Installation, address))
	}
	return operations
}

func (w *fakeWorld) expectOperationsWithAddress(expectedOperations ...string) testresource.TestCheckFunc {
	return func(*terraform.State) error {
		operations := w.listOperationsWithAddress()
		if !slices.Equal(operations, expectedOperations) {
			return fmt.Errorf("expected the operations %q, got %q", expectedOperations, operations)
		}
		return nil
	}
}

// expectSortedOperationsWithAddress is expectOperationsWithAddress for operations that run
// at once.
func (w *fakeWorld) expectSortedOperationsWithAddress(expectedOperations ...string) testresource.TestCheckFunc {
	return func(*terraform.State) error {
		operations := slices.Sorted(slices.Values(w.listOperationsWithAddress()))
		if !slices.Equal(operations, slices.Sorted(slices.Values(expectedOperations))) {
			return fmt.Errorf("expected the operations %q, got %q", expectedOperations, operations)
		}
		return nil
	}
}

// The resource gives another Docker: the plan has a replacement, which uninstalls
// the stack from the former one.
func TestStackReplaceOnAnotherTarget(t *testing.T) {
	const createBeforeDestroy = "lifecycle {\n    create_before_destroy = true\n  }"
	for _, test := range []struct {
		name               string
		attributes         func(folder string) string
		newTarget          string
		expectedAction     plancheck.ResourceActionType
		expectedOperations []string
	}{
		{
			name:           "records in the state",
			attributes:     func(string) string { return "" },
			newTarget:      secondAddress,
			expectedAction: plancheck.ResourceActionDestroyBeforeCreate,
			expectedOperations: []string{
				"install database: swarm ssh://vm1",
				"uninstall database: swarm ssh://vm1",
				"install database: swarm ssh://vm2",
			},
		},
		{
			name:           "shared records",
			attributes:     newRecordsAttribute,
			newTarget:      secondAddress,
			expectedAction: plancheck.ResourceActionDestroyBeforeCreate,
			expectedOperations: []string{
				"install database: swarm ssh://vm1",
				"uninstall database: swarm ssh://vm1",
				"install database: swarm ssh://vm2",
			},
		},
		{
			name:           "create before destroy",
			attributes:     func(folder string) string { return newRecordsAttribute(folder) + "\n  " + createBeforeDestroy },
			newTarget:      secondAddress,
			expectedAction: plancheck.ResourceActionCreateBeforeDestroy,
			expectedOperations: []string{
				"install database: swarm ssh://vm1",
				"install database: swarm ssh://vm2",
				"uninstall database: swarm ssh://vm1",
			},
		},
		{
			name:           "another orchestrator at the same address",
			attributes:     func(string) string { return "" },
			newTarget:      "orchestrator = \"compose\"\n    host = \"ssh://vm1\"",
			expectedAction: plancheck.ResourceActionDestroyBeforeCreate,
			expectedOperations: []string{
				"install database: swarm ssh://vm1",
				"uninstall database: swarm ssh://vm1",
				"install database: compose ssh://vm1",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorldWithTwoHosts(t)
			world.targetsByAddress["compose ssh://vm1"] = orchestratortest.NewFakeTarget(records.TargetID{Kind: "compose", ID: "k2x9"})
			attributes := test.attributes(t.TempDir())
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: fmt.Sprintf(addressedStack, "", attributes, firstAddress, ""),
					},
					{
						Config: fmt.Sprintf(addressedStack, "", attributes, test.newTarget, ""),
						ConfigPlanChecks: testresource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{
								plancheck.ExpectResourceAction("nemo_stack.shop", test.expectedAction),
							},
						},
						Check: world.expectOperationsWithAddress(test.expectedOperations...),
					},
				},
			})
		})
	}
}

// Another address leads to the same Docker: nothing is uninstalled, even if the
// former address no longer answers.
func TestStackOtherAddressOfSameTarget(t *testing.T) {
	const providerHost = `host = "ssh://vm1"`
	const otherAddress = "orchestrator = \"swarm\"\n    host = \"tcp://vm1:2376\""
	for _, test := range []struct {
		name                  string
		formerBlock, newBlock string
		formerTarget          string
		newTarget             string
		// newValue is an expression for the credential of the provider block.
		newValue string
	}{
		{
			name:         "another host",
			formerTarget: firstAddress,
			newTarget:    otherAddress,
		},
		{
			name:         "another host, and a secret that is only known during the apply",
			formerTarget: firstAddress,
			newTarget:    otherAddress,
			newValue:     "terraform_data.secret.output",
		},
		{
			name:         "from the provider block to the resource",
			formerBlock:  providerHost,
			formerTarget: noAddress,
			newTarget:    otherAddress,
		},
		{
			name:         "from the resource to the provider block",
			newBlock:     `host = "tcp://vm1:2376"`,
			formerTarget: firstAddress,
			newTarget:    noAddress,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorldWithTwoHosts(t)
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				CheckDestroy: world.expectOperationsWithAddress(
					"install database: swarm ssh://vm1",
					"uninstall database: swarm tcp://vm1:2376",
				),
				Steps: []testresource.TestStep{
					{
						Config: fmt.Sprintf(addressedStack, test.formerBlock, "", test.formerTarget, ""),
					},
					{
						PreConfig: func() {
							delete(world.targetsByAddress, "swarm ssh://vm1")
							world.targetsByAddress["swarm tcp://vm1:2376"] = world.target
						},
						Config: replaceSecret(fmt.Sprintf(addressedStack, test.newBlock, "", test.newTarget, ""), test.newValue),
						ConfigPlanChecks: testresource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{
								plancheck.ExpectResourceAction("nemo_stack.shop", plancheck.ResourceActionUpdate),
							},
						},
					},
				},
			})
		})
	}
}

// The host comes from a machine that the same apply creates again. The plan cannot
// tell which Docker it is, and the former machine is gone before an update.
func TestStackReplaceWithUnknownHost(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	const unknownAddress = "orchestrator = \"swarm\"\n    host = terraform_data.machine.output"
	newConfiguration := func(host string) string {
		return fmt.Sprintf("resource \"terraform_data\" \"machine\" {\n  input = %q\n}\n", host) +
			fmt.Sprintf(addressedStack, "", "", unknownAddress, "")
	}
	testresource.UnitTest(t, testresource.TestCase{
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_4_0),
		},
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newConfiguration("ssh://vm1"),
			},
			{
				Config: newConfiguration("ssh://vm2"),
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("nemo_stack.shop", plancheck.ResourceActionDestroyBeforeCreate),
					},
				},
				Check: world.expectOperationsWithAddress(
					"install database: swarm ssh://vm1",
					"uninstall database: swarm ssh://vm1",
					"install database: swarm ssh://vm2",
				),
			},
		},
	})
}

// The plan refuses a replacement that would lose something. Nothing changes, and the
// stack still works at its former address.
func TestStackReplaceRefusals(t *testing.T) {
	for _, test := range []struct {
		name              string
		formerBlock       string
		formerTarget      string
		otherInstallation string
		usesSharedRecords bool
		// newAttributes are the attributes of the new configuration, if they are others.
		newAttributes      func(folder string) string
		prepare            func(t *testing.T, world *fakeWorld, folder string)
		expectedError      string
		expectedOperations []string
	}{
		{
			name:              "an installation is on no Docker",
			formerTarget:      firstAddress,
			otherInstallation: legacyInstallation,
			expectedError:     `legacy is on no Docker, and this move would uninstall it`,
			expectedOperations: []string{
				"install database: swarm ssh://vm1",
				"install legacy: no Docker",
			},
		},
		{
			name:              "the shared records have the stack of somebody else",
			formerTarget:      firstAddress,
			usesSharedRecords: true,
			prepare: func(t *testing.T, world *fakeWorld, folder string) {
				t.Helper()
				world.targetsByAddress["swarm "] = world.targetsByAddress["swarm ssh://vm2"]
				world.upFromAnotherClient(t, folder)
			},
			expectedError: `shop: the stack already exists, with api, database`,
			expectedOperations: []string{
				"install database: swarm ssh://vm1",
				"install database: swarm ",
				"install api: swarm ",
			},
		},
		{
			name:         "services of the stack that other records have",
			formerTarget: firstAddress,
			prepare: func(_ *testing.T, world *fakeWorld, _ string) {
				world.targetsByAddress["swarm ssh://vm2"].AddService("shop", orchestrator.Service{Name: "postgres", Installation: "database"}, "")
			},
			expectedError:      `shop: the stack already exists, with database`,
			expectedOperations: []string{"install database: swarm ssh://vm1"},
		},
		{
			name:          "an installation on no Docker of somebody else is in the new records",
			formerTarget:  firstAddress,
			newAttributes: newRecordsAttribute,
			prepare: func(t *testing.T, world *fakeWorld, folder string) {
				t.Helper()
				vendorToken := "s3cret"
				otherStack := newSharedStack("shop", folder)
				otherStack.Manifest.Target.Host = "ssh://vm3"
				otherStack.Manifest.Installations = []manifest.Installation{
					{
						Name:        "legacy",
						Bundle:      manifest.BundleRef{Version: "1.0.0"},
						Credentials: []manifest.Credential{{Name: "vendor-token", Source: manifest.Source{Key: "value", Value: vendorToken}}},
					},
				}
				if _, err := world.engine.Up(t.Context(), otherStack, engine.UpOptions{}); err != nil {
					t.Fatal(err)
				}
			},
			expectedError: `shop: the stack already exists, with legacy`,
			expectedOperations: []string{
				"install database: swarm ssh://vm1",
				"install legacy: no Docker",
			},
		},
		{
			name:         "the former Docker no longer exists",
			formerTarget: firstAddress,
			prepare: func(_ *testing.T, world *fakeWorld, _ string) {
				delete(world.targetsByAddress, "swarm ssh://vm1")
			},
			expectedError:      `shop cannot be uninstalled from its former Docker`,
			expectedOperations: []string{"install database: swarm ssh://vm1"},
		},
		{
			name:               "the former address was in the provider block",
			formerBlock:        `host = "ssh://vm1"`,
			formerTarget:       `orchestrator = "swarm"`,
			expectedError:      `shop cannot be uninstalled from its former Docker`,
			expectedOperations: []string{"install database: swarm ssh://vm1"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorldWithTwoHosts(t)
			attributes, folder := "", t.TempDir()
			if test.usesSharedRecords {
				attributes = newRecordsAttribute(folder)
			}
			newAttributes := attributes
			if test.newAttributes != nil {
				newAttributes = test.newAttributes(folder)
			}
			formerConfiguration := fmt.Sprintf(addressedStack, test.formerBlock, attributes, test.formerTarget, test.otherInstallation)
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: formerConfiguration,
					},
					{
						PreConfig: func() {
							if test.prepare != nil {
								test.prepare(t, world, folder)
							}
						},
						Config:      fmt.Sprintf(addressedStack, "", newAttributes, secondAddress, test.otherInstallation),
						ExpectError: regexp.MustCompile(test.expectedError),
					},
					{
						PreConfig: func() {
							// Two installations without a dependency are installed at the same time.
							operations := slices.Sorted(slices.Values(world.listOperationsWithAddress()))
							if expectedOperations := slices.Sorted(slices.Values(test.expectedOperations)); !slices.Equal(operations, expectedOperations) {
								t.Errorf("expected the operations %q, got %q", expectedOperations, operations)
							}
							world.targetsByAddress["swarm ssh://vm1"] = world.target
						},
						Config:   formerConfiguration,
						PlanOnly: true,
					},
				},
			})
		})
	}
}

// A change of the provider block failed half way on another Docker. The resource then
// gives the first Docker, where the stack still is: this is an update.
func TestStackReturnWithAddressAfterFailedMove(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		CheckDestroy: world.expectOperationsWithAddress(
			"install database: swarm ssh://vm1",
			"install database: swarm ssh://vm2",
			"install api: swarm ssh://vm2",
			"uninstall database: swarm ssh://vm1",
		),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, "", noAddress, ""),
			},
			{
				PreConfig:   func() { world.setFailure("api", "disk full") },
				Config:      fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, "", noAddress, apiInstallation),
				ExpectError: regexp.MustCompile("disk full"),
			},
			{
				PreConfig: func() { world.setFailure("api", "") },
				Config:    fmt.Sprintf(addressedStack, "", "", firstAddress, ""),
			},
		},
	})
}

const (
	apiInstallation = "api = {\n      version = \"1.4.0\"\n    }"
	noAddress       = `orchestrator = "swarm"`
)

// The stack left a Docker because of the provider block, and the resource now gives it: the
// stack is still there, so this is an update.
func TestStackReplaceOnLeftTarget(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, "", noAddress, ""),
			},
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, "", noAddress, ""),
			},
			{
				Config: fmt.Sprintf(addressedStack, "", "", firstAddress, ""),
				Check: testresource.ComposeTestCheckFunc(
					testresource.TestCheckResourceAttr("nemo_stack.shop", "installed_on", "swarm k2x9"),
					world.expectOperationsWithAddress(
						"install database: swarm ssh://vm1",
						"install database: swarm ssh://vm2",
					),
				),
			},
		},
	})
}

// The new name is taken: the stack is not uninstalled first.
func TestStackRenameToExistingStack(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	world.target.AddService("store", orchestrator.Service{Name: "postgres", Installation: "database"}, "")
	configuration := fmt.Sprintf(addressedStack, "", "", firstAddress, "")
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				Config:      strings.Replace(configuration, `name   = "shop"`, `name   = "store"`, 1),
				ExpectError: regexp.MustCompile("store: the stack already exists, with database"),
			},
			{
				Config: configuration,
				Check:  world.expectOperationsWithAddress("install database: swarm ssh://vm1"),
			},
		},
	})
}

// replaceSecret makes the credential of the provider block an output of a resource that the
// same apply creates. It does nothing if value is empty.
func replaceSecret(configuration, value string) string {
	if value == "" {
		return configuration
	}
	return "resource \"terraform_data\" \"secret\" {\n  input = \"s3cret\"\n}\n" +
		strings.Replace(configuration, `value = "s3cret"`, "value = "+value, 1)
}

// The stack is uninstalled under its former name first, so the plan refuses the rename if
// the create may be refused.
func TestStackRenameWithUnknownValues(t *testing.T) {
	const unknownHost = "orchestrator = \"swarm\"\n    host = terraform_data.secret.output"
	for _, test := range []struct {
		name          string
		newTarget     string
		newValue      string
		expectedError string
		// isInSharedRecords is true if the records of the new name are where those of shop
		// are, and false if only its services say that it exists.
		isInSharedRecords bool
	}{
		{
			name:          "a secret, and the new name is taken",
			newTarget:     firstAddress,
			newValue:      "terraform_data.secret.output",
			expectedError: "store: the stack already exists, with database",
		},
		{
			name:              "the host, and the shared records have the new name on the same Docker",
			newTarget:         unknownHost,
			newValue:          "terraform_data.secret.output",
			isInSharedRecords: true,
			expectedError:     "store is also installed on swarm k2x9, which may be the new target",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorldWithTwoHosts(t)
			recordsAttribute := ""
			expectedOperations := []string{"install database: swarm ssh://vm1"}
			if test.isInSharedRecords {
				folder := t.TempDir()
				recordsAttribute = newRecordsAttribute(folder)
				storeStack := newSharedStack("store", folder)
				storeStack.Manifest.Target.Host = "ssh://vm1"
				if _, err := world.engine.Up(t.Context(), storeStack, engine.UpOptions{}); err != nil {
					t.Fatal(err)
				}
				expectedOperations = append(expectedOperations, "install database: swarm ssh://vm1")
			} else {
				world.target.AddService("store", orchestrator.Service{Name: "postgres", Installation: "database"}, "")
			}
			configuration := fmt.Sprintf(addressedStack, "", recordsAttribute, firstAddress, "")
			newConfiguration := strings.Replace(fmt.Sprintf(addressedStack, "", recordsAttribute, test.newTarget, ""), `name   = "shop"`, `name   = "store"`, 1)
			testresource.UnitTest(t, testresource.TestCase{
				TerraformVersionChecks: []tfversion.TerraformVersionCheck{
					tfversion.SkipBelow(tfversion.Version1_4_0),
				},
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: configuration,
					},
					{
						Config:      replaceSecret(newConfiguration, test.newValue),
						ExpectError: regexp.MustCompile(strings.ReplaceAll(test.expectedError, " ", `\s+`)),
					},
					{
						Config: configuration,
						Check:  world.expectOperationsWithAddress(expectedOperations...),
					},
				},
			})
		})
	}
}

// The check runs where the installers do, not on the Docker of this computer.
func TestStackRenameWithAnotherInstallerDriver(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	world.missingDriver = "docker"
	configuration := fmt.Sprintf(addressedStack, "", "installer = {\n    driver = \"kubernetes\"\n  }", firstAddress, "")
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				Config: strings.Replace(configuration, `name   = "shop"`, `name   = "store"`, 1),
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("nemo_stack.shop", plancheck.ResourceActionReplace),
					},
				},
			},
		},
	})
}

// An operation that was stopped fails to connect too, and its target still exists.
func TestExplainDeadTargetAfterCancel(t *testing.T) {
	world := newFakeWorldWithTwoHosts(t)
	stackResource := &nemoStackResource{engine: world.engine, providerData: &nemoProviderData{}}
	stack := newStack(&manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Name:          "shop",
		Target:        manifest.Target{Orchestrator: "swarm", Host: "ssh://vm9"},
	}, types.StringNull(), types.StringNull(), records.TargetID{Kind: "swarm", ID: "k2x9"})
	if diags := stackResource.explainDeadTarget(t.Context(), stack, nemoStackResourceModel{}); !diags.HasError() {
		t.Error("expected an error for a target that does not answer")
	}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if diags := stackResource.explainDeadTarget(canceledCtx, stack, nemoStackResourceModel{}); diags.HasError() {
		t.Errorf("expected nothing after a cancel, got %v", diags)
	}
}

// The way that the error gives works, even with an installation on no Docker, which the
// shared records still have.
func TestStackForgetsDeadTargetWithSharedRecords(t *testing.T) {
	for name, installation := range map[string]string{
		"everything on the target":     "",
		"an installation on no Docker": legacyInstallation,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorldWithTwoHosts(t)
			folder := t.TempDir()
			newConfiguration := fmt.Sprintf(addressedStack, "", newRecordsAttribute(folder), secondAddress, installation)
			testresource.UnitTest(t, testresource.TestCase{
				TerraformVersionChecks: []tfversion.TerraformVersionCheck{
					tfversion.SkipBelow(tfversion.Version1_10_0),
				},
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: fmt.Sprintf(addressedStack, "", newRecordsAttribute(folder), firstAddress, installation),
					},
					{
						PreConfig:   func() { delete(world.targetsByAddress, "swarm ssh://vm1") },
						Config:      fmt.Sprintf(addressedStack, "", newRecordsAttribute(folder), firstAddress, installation),
						ExpectError: regexp.MustCompile(`(?s)terraform\s+state\s+rm.*terraform\s+import\s+nemo_stack.NAME`),
					},
					{
						Config: "removed {\n  from = nemo_stack.shop\n  lifecycle {\n    destroy = false\n  }\n}\n",
					},
					{
						Config: fmt.Sprintf("import {\n  to = nemo_stack.shop\n  id = %q\n}\n", "shop,"+folder) + newConfiguration,
						Check:  testresource.TestCheckResourceAttrSet("nemo_stack.shop", "installed.database"),
					},
				},
			})
			databaseOperations := []string{}
			for _, operation := range world.driver.Operations() {
				if operation.Installation == "database" && operation.Action != "io.cnab.status" {
					databaseOperations = append(databaseOperations, operation.Action+" "+operation.Access.Environment["DOCKER_HOST"])
				}
			}
			expectedOperations := []string{"install swarm ssh://vm1", "install swarm ssh://vm2", "uninstall swarm ssh://vm2"}
			if !slices.Equal(databaseOperations, expectedOperations) {
				t.Errorf("expected %q, got %q", expectedOperations, databaseOperations)
			}
		})
	}
}

// Everything of the stack is on no Docker: there is nothing to uninstall from the former
// one, even if it no longer exists.
func TestStackWithNothingOnTarget(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	const configuration = `
provider "nemo" {
  credentials = {
    vendor-token = {
      value = "s3cret"
    }
  }
}

resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"

  target = {
    %s
  }

  installations = {
    %s
  }
}
`
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(configuration, firstAddress, legacyInstallation),
			},
			{
				PreConfig: func() { delete(world.targetsByAddress, "swarm ssh://vm1") },
				Config:    fmt.Sprintf(configuration, secondAddress, legacyInstallation),
				Check:     world.expectOperationsWithAddress("install legacy: no Docker"),
			},
		},
	})
}

// The message of the refusal gives this way: legacy is not touched. It belongs to this
// resource alone, so a destroy uninstalls it, even if the move first failed.
func TestStackMoveWithInstallationOnNoTarget(t *testing.T) {
	for _, usesSharedRecords := range []bool{false, true} {
		for _, isFirstMoveFailed := range []bool{false, true} {
			t.Run(fmt.Sprintf("shared records %v, first move failed %v", usesSharedRecords, isFirstMoveFailed), func(t *testing.T) {
				t.Parallel()
				world := newFakeWorldWithTwoHosts(t)
				recordsAttribute := ""
				if usesSharedRecords {
					recordsAttribute = newRecordsAttribute(t.TempDir())
				}
				movedConfiguration := fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, recordsAttribute, noAddress, legacyInstallation+"\n"+apiInstallation)
				steps := []testresource.TestStep{
					{
						Config: fmt.Sprintf(addressedStack, "", recordsAttribute, firstAddress, legacyInstallation+"\n"+apiInstallation),
					},
					{
						Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, recordsAttribute, noAddress, legacyInstallation+"\n"+apiInstallation),
					},
				}
				expectedOperations := []string{
					"install database: swarm ssh://vm1", "install api: swarm ssh://vm1", "install legacy: no Docker",
					"install database: swarm ssh://vm2", "install api: swarm ssh://vm2",
				}
				if isFirstMoveFailed {
					steps = append(steps, testresource.TestStep{
						PreConfig:   func() { world.setFailure("api", "disk full") },
						Config:      movedConfiguration,
						ExpectError: regexp.MustCompile("disk full"),
					})
					expectedOperations = append(expectedOperations, "install api: swarm ssh://vm2")
				}
				steps = append(steps, testresource.TestStep{
					PreConfig: func() { world.setFailure("api", "") },
					Config:    movedConfiguration,
					Check:     world.expectSortedOperationsWithAddress(expectedOperations...),
				})
				testresource.UnitTest(t, testresource.TestCase{
					ProtoV6ProviderFactories: world.newProviderFactories(),
					CheckDestroy:             world.expectSortedOperationsWithAddress(append(expectedOperations, "uninstall api: swarm ssh://vm2", "uninstall database: swarm ssh://vm2", "uninstall legacy: no Docker")...),
					Steps:                    steps,
				})
			})
		}
	}
}

// The stack that stays on the former Docker may use legacy: the plan of a destroy says that
// it is uninstalled.
func TestWarnLeftTargets(t *testing.T) {
	t.Setenv("VENDOR_TOKEN", "of-the-vendor")
	world := newFakeWorldWithTwoHosts(t)
	folder := t.TempDir()
	stack := newSharedStack("shop", folder)
	stack.Manifest.Target.Host = "ssh://vm1"
	stack.Manifest.Installations = append(stack.Manifest.Installations, manifest.Installation{Name: "legacy", Bundle: manifest.BundleRef{Version: "1.0.0"}})
	stack.Manifest.Credentials = []manifest.Credential{{Name: "vendor-token", Source: manifest.Source{Key: "env", Value: "VENDOR_TOKEN"}}}
	if _, err := world.engine.Up(t.Context(), stack, engine.UpOptions{}); err != nil {
		t.Fatal(err)
	}
	stackResource := &nemoStackResource{engine: world.engine, providerData: &nemoProviderData{}}

	diags := stackResource.warnLeftTargets(t.Context(), nemoStackResourceModel{
		Name:          types.StringValue("shop"),
		Records:       types.StringValue(folder),
		InstalledOn:   types.StringValue("swarm p7q1"),
		leftTargetIDs: []records.TargetID{{Kind: "swarm", ID: "k2x9"}},
	})

	if diags.WarningsCount() != 1 {
		t.Fatalf("expected one warning, got %v", diags)
	}
	if summary := diags[0].Summary(); summary != "shop stays on swarm k2x9, with database" {
		t.Errorf("unexpected summary %q", summary)
	}
	if detail := diags[0].Detail(); !strings.Contains(detail, "it uninstalls legacy, on no Docker") {
		t.Errorf("expected legacy in the detail, got %q", detail)
	}
}

// After a move, legacy leaves the configuration: it is uninstalled once.
func TestStackRemoveInstallationOnNoTargetAfterMove(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, "", noAddress, legacyInstallation),
			},
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, "", noAddress, legacyInstallation),
			},
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, "", noAddress, ""),
				Check: world.expectSortedOperationsWithAddress(
					"install database: swarm ssh://vm1",
					"install database: swarm ssh://vm2",
					"install legacy: no Docker",
					"uninstall legacy: no Docker",
				),
			},
		},
	})
}

// The machine that the stack left no longer exists. With records, the nemo command makes
// nemo forget it, and the plan is then empty.
func TestStackForgetsLeftTarget(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	folder := t.TempDir()
	movedConfiguration := fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, newRecordsAttribute(folder), noAddress, legacyInstallation)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, "", noAddress, legacyInstallation),
			},
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, "", noAddress, legacyInstallation),
			},
			{
				Config: movedConfiguration,
				Check: func(*terraform.State) error {
					stackRecords := world.readRecords(t, folder)
					if targetIDs := listInstalledTargets(stackRecords); len(targetIDs) != 2 {
						return fmt.Errorf("expected the records of both targets, got %v", targetIDs)
					}
					if !stackRecords.Installations["legacy"].IsPresent() {
						return errors.New("expected legacy in the records")
					}
					stack := newSharedStack("shop", folder)
					stack.TargetID = records.TargetID{Kind: "swarm", ID: "k2x9"}
					return world.engine.RemoveRecords(t.Context(), stack, engine.RemoveRecordsOptions{Force: true})
				},
			},
			{
				Config:   movedConfiguration,
				PlanOnly: true,
			},
			{
				Config: movedConfiguration,
				Check: func(*terraform.State) error {
					expectedTargets := []records.TargetID{{Kind: "swarm", ID: "p7q1"}}
					if targetIDs := listInstalledTargets(world.readRecords(t, folder)); !slices.Equal(targetIDs, expectedTargets) {
						return fmt.Errorf("expected the records of %v, got %v", expectedTargets, targetIDs)
					}
					return nil
				},
			},
		},
	})
}

// The stack was uninstalled from the Docker that it left, and somebody else installed
// theirs there since: the return is refused.
func TestStackReturnToTargetOfAnotherClient(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	folder := t.TempDir()
	recordsAttribute := newRecordsAttribute(folder)
	movedConfiguration := fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, recordsAttribute, noAddress, "")
	otherStack := newSharedStack("shop", folder)
	otherStack.Manifest.Target.Host = "ssh://vm1"
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, recordsAttribute, noAddress, ""),
			},
			{
				Config: movedConfiguration,
			},
			{
				PreConfig: func() {
					if _, err := world.engine.Down(t.Context(), otherStack, engine.DownOptions{}); err != nil {
						t.Fatal(err)
					}
				},
				Config: movedConfiguration,
			},
			{
				PreConfig: func() {
					if _, err := world.engine.Up(t.Context(), otherStack, engine.UpOptions{}); err != nil {
						t.Fatal(err)
					}
				},
				Config:      fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, recordsAttribute, noAddress, ""),
				ExpectError: regexp.MustCompile("shop: the stack already exists on swarm k2x9, with database"),
			},
			{
				Config: movedConfiguration,
			},
		},
	})
}

// nemo lost the connection to the installer of legacy: it may be there.
func TestStackReplaceWithPendingInstallationOnNoTarget(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(addressedStack, "", "", firstAddress, ""),
			},
			{
				PreConfig:   func() { world.unreachableRun = "legacy" },
				Config:      fmt.Sprintf(addressedStack, "", "", firstAddress, legacyInstallation),
				ExpectError: regexp.MustCompile("connection lost"),
			},
			{
				PreConfig:   func() { world.unreachableRun = "" },
				Config:      fmt.Sprintf(addressedStack, "", "", secondAddress, legacyInstallation),
				ExpectError: regexp.MustCompile("legacy is on no Docker, and this move would uninstall it"),
			},
			{
				Config: fmt.Sprintf(addressedStack, "", "", firstAddress, legacyInstallation),
			},
		},
	})
}

// A machine that no longer exists: each command says how to forget the stack.
func TestStackOnDeadTarget(t *testing.T) {
	for _, test := range []struct {
		name      string
		newTarget string
		isDestroy bool
	}{
		{
			name:      "same address",
			newTarget: firstAddress,
		},
		{
			name:      "destroy",
			newTarget: firstAddress,
			isDestroy: true,
		},
		{
			name:      "another address",
			newTarget: secondAddress,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorldWithTwoHosts(t)
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: fmt.Sprintf(addressedStack, "", "", firstAddress, ""),
					},
					{
						PreConfig:   func() { delete(world.targetsByAddress, "swarm ssh://vm1") },
						Config:      fmt.Sprintf(addressedStack, "", "", test.newTarget, ""),
						Destroy:     test.isDestroy,
						ExpectError: regexp.MustCompile(`(?s)the target does not answer.*swarm\s+k2x9.*terraform\s+state\s+rm`),
					},
					{
						PreConfig: func() { world.targetsByAddress["swarm ssh://vm1"] = world.target },
						Config:    fmt.Sprintf(addressedStack, "", "", firstAddress, ""),
					},
				},
			})
		})
	}
}

// The new address is only known during the apply, and the stack of somebody else may be
// there: the plan refuses to uninstall this one first.
func TestStackReplaceWithUnknownHostAndSharedRecords(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	folder := t.TempDir()
	const unknownAddress = "orchestrator = \"swarm\"\n    host = terraform_data.machine.output"
	newConfiguration := func(host string) string {
		return fmt.Sprintf("resource \"terraform_data\" \"machine\" {\n  input = %q\n}\n", host) +
			fmt.Sprintf(addressedStack, "", newRecordsAttribute(folder), unknownAddress, "")
	}
	testresource.UnitTest(t, testresource.TestCase{
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_4_0),
		},
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newConfiguration("ssh://vm1"),
			},
			{
				PreConfig: func() {
					otherStack := newSharedStack("shop", folder)
					otherStack.Manifest.Target.Host = "ssh://vm2"
					if _, err := world.engine.Up(t.Context(), otherStack, engine.UpOptions{}); err != nil {
						t.Fatal(err)
					}
				},
				Config:      newConfiguration("ssh://vm2"),
				ExpectError: regexp.MustCompile("shop is also installed on swarm p7q1, which may be the new target"),
			},
			{
				Config: newConfiguration("ssh://vm1"),
				Check: world.expectOperationsWithAddress(
					"install database: swarm ssh://vm1",
					"install database: swarm ssh://vm2",
				),
			},
		},
	})
}

// The framework reads an attribute of an unknown block as null, which would look like
// the same address.
func TestReadTargetAddressUnknownBlock(t *testing.T) {
	var resp resource.SchemaResponse
	(&nemoStackResource{engine: newTestEngine(t)}).Schema(t.Context(), resource.SchemaRequest{}, &resp)
	for _, attributePath := range []*tftypes.AttributePath{
		tftypes.NewAttributePath().WithAttributeName("target"),
		tftypes.NewAttributePath().WithAttributeName("target").WithAttributeName("kubernetes"),
	} {
		t.Run(attributePath.String(), func(t *testing.T) {
			knownValue := decodeValue(t, `{"name": "shop", "target": {"orchestrator": "kubernetes", "kubernetes": {"context": "prod"}}, "installations": {}}`, resp.Schema.Type().TerraformType(t.Context()))
			unknownValue, err := tftypes.Transform(knownValue, func(valuePath *tftypes.AttributePath, value tftypes.Value) (tftypes.Value, error) {
				if valuePath.Equal(attributePath) {
					return tftypes.NewValue(value.Type(), tftypes.UnknownValue), nil
				}
				return value, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			address, diags := readTargetAddress(t.Context(), tfsdk.Config{Schema: resp.Schema, Raw: unknownValue})
			if diags.HasError() {
				t.Fatal(diags)
			}
			if !address.isUnknown() {
				t.Errorf("expected an unknown address, got %+v", address)
			}
		})
	}
}

// Without a host, the socket is the address of the Docker: another one can be another
// Docker. With a host, it only says where the installers find this Docker.
func TestStackOtherSocket(t *testing.T) {
	const socket = "\n    socket = \"/run/user/1000/docker.sock\""
	for _, test := range []struct {
		name           string
		target         string
		expectedAction plancheck.ResourceActionType
	}{
		{name: "without a host", target: "orchestrator = \"swarm\"", expectedAction: plancheck.ResourceActionReplace},
		{name: "with a host", target: firstAddress, expectedAction: plancheck.ResourceActionUpdate},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorldWithTwoHosts(t)
			world.targetsByAddress["swarm "] = world.target
			world.targetsByAddress["swarm unix:///run/user/1000/docker.sock"] = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "r5t8"})
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: fmt.Sprintf(addressedStack, "", "", test.target, ""),
					},
					{
						Config:           fmt.Sprintf(addressedStack, "", "", test.target+socket, ""),
						ConfigPlanChecks: expectAction(test.expectedAction),
					},
				},
			})
		})
	}
}

// Terraform gives neither the state nor the private state to the plan of a tainted
// resource. The destroy still knows where the stack is, and never uses another Docker.
func TestStackReplaceTaintedOnAnotherTarget(t *testing.T) {
	for _, usesSharedRecords := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared records %v", usesSharedRecords), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorldWithTwoHosts(t)
			otherTarget := world.targetsByAddress["swarm ssh://vm2"]
			otherTarget.AddVolume("shop", target.Volume{Name: "shop_data"})
			attributes := "remove_volumes_on_destroy = true"
			if usesSharedRecords {
				attributes += "\n  " + newRecordsAttribute(t.TempDir())
			}
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, attributes, noAddress, ""),
						Check:  testresource.TestCheckResourceAttr("nemo_stack.shop", "installed_on", "swarm k2x9"),
					},
					{
						Taint:       []string{"nemo_stack.shop"},
						Config:      fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, attributes, noAddress, ""),
						ExpectError: regexp.MustCompile(`The last apply of shop was on swarm k2x9`),
					},
					{
						Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, attributes, noAddress, ""),
						Check: testresource.ComposeTestCheckFunc(
							world.expectOperationsWithAddress(
								"install database: swarm ssh://vm1",
								"uninstall database: swarm ssh://vm1",
								"install database: swarm ssh://vm1",
							),
							func(*terraform.State) error {
								if len(otherTarget.RemovedVolumes()) > 0 {
									return fmt.Errorf("expected no change on the other Docker, got %v", otherTarget.RemovedVolumes())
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

// A move to another Docker failed, then succeeds in an apply that also moves the records.
// They still say what is on the former Docker.
func TestStackMoveRecordsOfLeftTarget(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	folder := t.TempDir()
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, "", noAddress, ""),
			},
			{
				PreConfig:   func() { world.setFailure("api", "disk full") },
				Config:      fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, "", noAddress, apiInstallation),
				ExpectError: regexp.MustCompile("disk full"),
			},
			{
				PreConfig: func() { world.setFailure("api", "") },
				Config:    fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, newRecordsAttribute(folder), noAddress, apiInstallation),
				Check: func(*terraform.State) error {
					installedTargets := listInstalledTargets(world.readRecords(t, folder))
					expectedTargets := []records.TargetID{{Kind: "swarm", ID: "k2x9"}, {Kind: "swarm", ID: "p7q1"}}
					if !slices.Equal(installedTargets, expectedTargets) {
						return fmt.Errorf("expected the records of %v, got %v", expectedTargets, installedTargets)
					}
					return nil
				},
			},
		},
	})
}

// The Docker answers, and the configuration has a mistake. Nothing says to forget the
// stack.
func TestExplainDeadTargetWithInvalidManifest(t *testing.T) {
	for _, test := range []struct {
		name          string
		providerBlock string
		configuration string
	}{
		{
			name:          "no remote",
			providerBlock: `{}`,
			configuration: `{"name": "shop", "target": {"orchestrator": "swarm"}, "installations": {"api": {"version": "1.4.0"}}}`,
		},
		{
			name:          "a TLS file that does not exist",
			providerBlock: `{"tls": {"ca": {"path": "/does/not/exist.pem"}}}`,
			configuration: `{"name": "shop", "target": {"orchestrator": "swarm", "host": "tcp://vm1:2376"}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			world := newFakeWorld(t)
			stackResource := &nemoStackResource{
				engine:       world.engine,
				providerData: configureProvider(t, test.providerBlock),
			}
			model := decodeStackModel(t, test.configuration)
			stack := newStack(stackResource.expandConfiguration(model), model.Records, model.RecordsJSON, records.TargetID{})
			diags := stackResource.explainDeadTarget(t.Context(), stack, model)
			if len(diags) > 0 {
				t.Errorf("expected no advice, got %v", diags)
			}
		})
	}
}

// The provider block gives the host, which this plan does not know. The socket only says
// where the installers find this Docker.
func TestStackOtherSocketWithUnknownHost(t *testing.T) {
	t.Parallel()
	const machine = `
resource "terraform_data" "%s" {
  input = "ssh://vm1"
}
`
	world := newFakeWorldWithTwoHosts(t)
	firstMachine := fmt.Sprintf(machine, "first")
	secondMachine := fmt.Sprintf(machine, "second")
	newTarget := noAddress + "\n    socket = \"/run/user/1000/docker.sock\""
	testresource.UnitTest(t, testresource.TestCase{
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_4_0),
		},
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: firstMachine + fmt.Sprintf(addressedStack, "host = terraform_data.first.output", "", noAddress, ""),
			},
			{
				Config:           firstMachine + secondMachine + fmt.Sprintf(addressedStack, "host = terraform_data.second.output", "", newTarget, ""),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
			},
		},
	})
}
