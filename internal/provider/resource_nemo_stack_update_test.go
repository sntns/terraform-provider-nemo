package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/sntns/nemo/pkg/driver"
	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/event"
	"github.com/sntns/nemo/pkg/orchestrator"
	"github.com/sntns/nemo/pkg/orchestrator/orchestratortest"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/target"
)

// twoInstallationsStack is a stack with database and, if the first verb is not
// empty, another installation. The second verb is for attributes.
const twoInstallationsStack = `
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
  %[2]s

  target = {
    orchestrator = "swarm"
  }

  installations = {
    database = {
      version = "16.2.0"
    }
    %[1]s
  }
}
`

const legacyInstallation = `legacy = {
      version = "1.0.0"
    }`

func TestStackUpdateRemoveInstallation(t *testing.T) {
	for _, usesSharedRecords := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared records %v", usesSharedRecords), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			attributes := ""
			if usesSharedRecords {
				attributes = newRecordsAttribute(t.TempDir())
			}
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: fmt.Sprintf(twoInstallationsStack, legacyInstallation, attributes),
					},
					{
						Config: fmt.Sprintf(twoInstallationsStack, "", attributes),
						Check: testresource.ComposeTestCheckFunc(
							testresource.TestCheckResourceAttr("nemo_stack.shop", "installed.%", "1"),
							func(*terraform.State) error {
								operations := world.listOperations()
								if len(operations) != 3 || operations[2] != "uninstall legacy" {
									return fmt.Errorf("expected only the uninstall of legacy after the create, got %q", operations)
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

// An attribute that changes nothing on the target runs no installer.
func TestStackUpdateWithoutChangeOnTarget(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(),
			},
			{
				Config:           newShopStack("remove_volumes_on_destroy = true"),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
				Check: testresource.ComposeTestCheckFunc(
					world.expectOperations("install database", "install api"),
					testresource.TestCheckResourceAttr("nemo_stack.shop", "remove_volumes_on_destroy", "true"),
				),
			},
		},
	})
}

// An update that fails half way does not taint the stack. The state has what is
// installed, and the next apply continues.
func TestStackFailedUpdate(t *testing.T) {
	for _, usesSharedRecords := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared records %v", usesSharedRecords), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			attributes := []string{}
			if usesSharedRecords {
				attributes = append(attributes, newRecordsAttribute(t.TempDir()))
			}
			changedConfiguration := strings.Replace(newShopStack(attributes...), `"info"`, `"debug"`, 1)
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: newShopStack(attributes...),
					},
					{
						PreConfig:   func() { world.setFailure("api", "disk full") },
						Config:      changedConfiguration,
						ExpectError: regexp.MustCompile("disk full"),
					},
					{
						PreConfig:        func() { world.setFailure("api", "") },
						Config:           changedConfiguration,
						ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
						Check: testresource.ComposeTestCheckFunc(
							world.expectOperations("install database", "install api", "upgrade api", "upgrade api"),
							testresource.TestCheckResourceAttr("nemo_stack.shop", "installations.api.last_run", "upgrade succeeded"),
						),
					},
				},
			})
		})
	}
}

// The update worked, then the records cannot be read again: the state has the
// new configuration, and the next refresh reads the results.
func TestStackUpdateThenRecordsDown(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	configuration := newShopStack(newRecordsAttribute(t.TempDir()))
	changedConfiguration := strings.Replace(configuration, `"info"`, `"debug"`, 1)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				PreConfig: func() {
					world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), func(context.Context, driver.Operation, event.Sink) driver.Exit {
						world.setStoreDown(true)
						return driver.Exit{}
					})
				},
				Config: changedConfiguration,
				// The error is that of the refresh after the apply.
				ExpectError: regexp.MustCompile(`(?s)post-apply.*503 Service Unavailable`),
			},
			{
				PreConfig: func() {
					world.setStoreDown(false)
					world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), succeedInstaller)
				},
				Config:           changedConfiguration,
				ConfigPlanChecks: expectAction(plancheck.ResourceActionNoop),
				Check: testresource.ComposeTestCheckFunc(
					world.expectOperations("install database", "install api", "upgrade api"),
					testresource.TestCheckResourceAttr("nemo_stack.shop", "installations.api.last_run", "upgrade succeeded"),
				),
			},
		},
	})
}

func TestStackUpdateTimeout(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	attribute := "timeouts = {\n    update = \"1s\"\n  }"
	changedConfiguration := strings.Replace(newShopStack(attribute), `"info"`, `"debug"`, 1)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(attribute),
			},
			{
				PreConfig: func() {
					world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), func(ctx context.Context, _ driver.Operation, _ event.Sink) driver.Exit {
						<-ctx.Done()
						return driver.Exit{}
					})
				},
				Config:      changedConfiguration,
				ExpectError: regexp.MustCompile("timeouts.update exceeded"),
			},
			{
				PreConfig: func() {
					world.driver.RegisterProgram(formatInstallerImage("api", "1.4.0"), succeedInstaller)
				},
				Config: changedConfiguration,
			},
		},
	})
}

// Another client installs something in the shared records. The plan only
// uninstalls it if the state shows it.
func TestStackUpdateAfterAnotherClient(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	attributes := newRecordsAttribute(folder)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(twoInstallationsStack, "", attributes),
			},
			{
				Config: fmt.Sprintf(twoInstallationsStack, "", attributes+"\n  remove_volumes_on_destroy = true"),
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						afterPlan(func() { world.upFromAnotherClient(t, folder) }),
					},
				},
				ExpectError: regexp.MustCompile("api 1.4.0 would be uninstalled, but it is not in the state"),
			},
			{
				Config: fmt.Sprintf(twoInstallationsStack, "", attributes),
				Check: func(*terraform.State) error {
					operations := world.listOperations()
					if lastOperation := operations[len(operations)-1]; lastOperation != "uninstall api" {
						return fmt.Errorf("expected the uninstall of api, got %q", operations)
					}
					return nil
				},
			},
		},
	})
}

// A credential that changed upgrades the installations that take it. If it has
// a version, the versions are compared.
func TestStackUpdateCredential(t *testing.T) {
	newCredential := func(attributes string) string {
		return "credentials = {\n    vendor-token = {\n      " + attributes + "\n    }\n  }"
	}
	testCases := []struct {
		name                 string
		providerBlock        string
		changedProviderBlock string
		attribute            string
		changedAttribute     string
		isWriteOnly          bool
		isUpgraded           bool
	}{
		{
			name:             "value",
			attribute:        newCredential(`value = "one"`),
			changedAttribute: newCredential(`value = "two"`),
			isUpgraded:       true,
		},
		{
			name:             "write-only value",
			attribute:        newCredential(`value_wo = "one"`),
			changedAttribute: newCredential(`value_wo = "two"`),
			isWriteOnly:      true,
			isUpgraded:       true,
		},
		{
			name:             "version of a write-only value",
			attribute:        newCredential("value_wo = \"one\"\n      value_wo_version = \"1\""),
			changedAttribute: newCredential("value_wo = \"two\"\n      value_wo_version = \"2\""),
			isWriteOnly:      true,
			isUpgraded:       true,
		},
		{
			name:             "write-only value with the same version",
			attribute:        newCredential("value_wo = \"one\"\n      value_wo_version = \"1\""),
			changedAttribute: newCredential("value_wo = \"two\"\n      value_wo_version = \"1\""),
			isWriteOnly:      true,
		},
		{
			name:                 "value in the provider block",
			providerBlock:        newCredential(`value = "one"`),
			changedProviderBlock: newCredential(`value = "two"`),
			isUpgraded:           true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			world.driver.RegisterProgram(formatInstallerImage("legacy", "1.0.0"), succeedInstaller)
			var versionChecks []tfversion.TerraformVersionCheck
			if testCase.isWriteOnly {
				versionChecks = append(versionChecks, tfversion.SkipBelow(tfversion.Version1_11_0))
			}
			expectedOperations := []string{"install legacy"}
			if testCase.isUpgraded {
				expectedOperations = append(expectedOperations, "upgrade legacy")
			}
			providerCredential := newCredential(`value = "of-the-block"`)
			steps := []testresource.TestStep{
				{
					Config: fmt.Sprintf(credentialStack, testCase.providerBlock, testCase.attribute),
				},
				{
					Config: fmt.Sprintf(credentialStack, testCase.changedProviderBlock, testCase.changedAttribute),
					Check: testresource.ComposeTestCheckFunc(
						world.expectOperations(expectedOperations...),
						func(*terraform.State) error {
							token := world.driver.Operations()[len(expectedOperations)-1].Environment["VENDOR_TOKEN"]
							if testCase.isUpgraded && token != "two" {
								return fmt.Errorf("expected the installer to have the new credential, got %q", token)
							}
							return nil
						},
					),
				},
			}
			if testCase.providerBlock == "" {
				// For the destroy.
				steps = append(steps, testresource.TestStep{
					Config: fmt.Sprintf(credentialStack, providerCredential, testCase.changedAttribute),
				})
			}
			testresource.UnitTest(t, testresource.TestCase{
				TerraformVersionChecks:   versionChecks,
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps:                    steps,
			})
		})
	}
}

// Another name is another stack: the first one is uninstalled.
func TestStackRename(t *testing.T) {
	for _, usesSharedRecords := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared records %v", usesSharedRecords), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			configuration := newShopStack()
			if usesSharedRecords {
				configuration = newShopStack(newRecordsAttribute(t.TempDir()))
			}
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: configuration,
					},
					{
						Config:           strings.Replace(configuration, `name   = "shop"`, `name   = "store"`, 1),
						ConfigPlanChecks: expectAction(plancheck.ResourceActionReplace),
						Check:            world.expectOperations("install database", "install api", "uninstall api", "uninstall database", "install database", "install api"),
					},
				},
			})
		})
	}
}

// The records leave the state for a shared folder, go to another one, and come
// back: nothing is installed again.
func TestStackMoveRecords(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		CheckDestroy:             world.expectOperations("install database", "install api", "uninstall api", "uninstall database"),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(),
			},
			{
				Config: newShopStack(newRecordsAttribute(folder)),
				Check:  testresource.TestCheckNoResourceAttr("nemo_stack.shop", "records_json"),
			},
			{
				Config: newShopStack(newRecordsAttribute(t.TempDir())),
			},
			{
				// The first folder has no records of the stack any more.
				Config: newShopStack(newRecordsAttribute(folder)),
			},
			{
				Config: newShopStack(),
				Check:  testresource.TestCheckResourceAttrSet("nemo_stack.shop", "records_json"),
			},
		},
	})
}

// The shared folder has the stack of another target too, which stays there.
func TestStackMoveRecordsOfTwoTargets(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(newRecordsAttribute(folder)),
			},
			{
				PreConfig: func() {
					world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
					world.upFromAnotherClient(t, folder)
					world.currentTarget = world.target
				},
				Config: newShopStack(newRecordsAttribute(t.TempDir())),
				Check: func(*terraform.State) error {
					stackRecords := world.readRecords(t, folder)
					targetIDs := stackRecords.ListTargets()
					if len(targetIDs) != 1 || targetIDs[0].ID != "other" {
						return fmt.Errorf("expected only the other target in the first folder, got %v", targetIDs)
					}
					return nil
				},
			},
		},
	})
}

// Records are never written over those of another stack.
func TestStackMoveRecordsOverOthers(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	newFakeWorld(t).upFromAnotherClient(t, folder)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(),
			},
			{
				Config:      newShopStack(newRecordsAttribute(folder)),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`stack shop has\s+different\s+records\s+in\s+two\s+locations`),
			},
			{
				Config:   newShopStack(),
				PlanOnly: true,
			},
		},
	})
}

// The update fails, so the records stay where they are, and the next apply moves
// them.
func TestStackMoveRecordsAfterFailedUpdate(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	changedConfiguration := strings.Replace(newShopStack(newRecordsAttribute(folder)), `"info"`, `"debug"`, 1)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(),
			},
			{
				PreConfig:   func() { world.setFailure("api", "disk full") },
				Config:      changedConfiguration,
				ExpectError: regexp.MustCompile("disk full"),
			},
			{
				PreConfig: func() {
					world.setFailure("api", "")
					if stackRecords := world.readRecords(t, folder); stackRecords != nil {
						t.Errorf("expected no records in the folder, got serial %d", stackRecords.Serial)
					}
				},
				Config: changedConfiguration,
				Check: func(*terraform.State) error {
					if world.readRecords(t, folder) == nil {
						return errors.New("expected the records in the folder")
					}
					return nil
				},
			},
		},
	})
}

// The host leads to another Docker: the stack is installed there. A destroy then
// only concerns the new one.
func TestStackMoveToAnotherTarget(t *testing.T) {
	for _, usesSharedRecords := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared records %v", usesSharedRecords), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			configuration := newShopStack()
			folder := t.TempDir()
			if usesSharedRecords {
				configuration = newShopStack(newRecordsAttribute(folder))
			}
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				CheckDestroy:             world.expectOperations("install database", "install api", "install database", "install api", "uninstall api", "uninstall database"),
				Steps: []testresource.TestStep{
					{
						Config: configuration,
					},
					{
						PreConfig: func() {
							world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
						},
						Config: configuration,
						Check: testresource.ComposeTestCheckFunc(
							world.expectOperations("install database", "install api", "install database", "install api"),
							func(*terraform.State) error {
								if !usesSharedRecords {
									return nil
								}
								targetIDs := world.readRecords(t, folder).ListTargets()
								if len(targetIDs) != 1 || targetIDs[0].ID != "other" {
									return fmt.Errorf("expected only the new target in the records, got %v", targetIDs)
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

// The move to another Docker stops half way: the stack is now on the new one. The
// next apply continues there, or a destroy cleans it.
func TestStackFailedMove(t *testing.T) {
	for _, usesSharedRecords := range []bool{false, true} {
		for _, isDestroyed := range []bool{false, true} {
			t.Run(fmt.Sprintf("shared records %v, destroyed %v", usesSharedRecords, isDestroyed), func(t *testing.T) {
				t.Parallel()
				world := newFakeWorld(t)
				configuration := newShopStack()
				if usesSharedRecords {
					configuration = newShopStack(newRecordsAttribute(t.TempDir()))
				}
				expectedOperations := []string{"install database", "install api", "install database", "install api"}
				if !isDestroyed {
					expectedOperations = append(expectedOperations, "install api")
				}
				testresource.UnitTest(t, testresource.TestCase{
					ProtoV6ProviderFactories: world.newProviderFactories(),
					CheckDestroy:             world.expectOperations(append(expectedOperations, "uninstall api", "uninstall database")...),
					Steps: []testresource.TestStep{
						{
							Config: configuration,
						},
						{
							PreConfig: func() {
								world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
								world.setFailure("api", "disk full")
							},
							Config:      configuration,
							ExpectError: regexp.MustCompile("disk full"),
						},
						{
							PreConfig: func() { world.setFailure("api", "") },
							Config:    configuration,
							Destroy:   isDestroyed,
						},
					},
				})
			})
		}
	}
}

// The move to another Docker stops half way, and the user goes back to the first
// one, whose stack did not change. The failed move also added an installation.
func TestStackReturnAfterFailedMove(t *testing.T) {
	const apiInstallation = `api = {
      version = "1.4.0"
    }`
	for _, usesSharedRecords := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared records %v", usesSharedRecords), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			recordsAttribute := ""
			if usesSharedRecords {
				recordsAttribute = newRecordsAttribute(t.TempDir())
			}
			configuration := fmt.Sprintf(twoInstallationsStack, "", recordsAttribute)
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				CheckDestroy:             world.expectOperations("install database", "install database", "install api", "uninstall database"),
				Steps: []testresource.TestStep{
					{
						Config: configuration,
					},
					{
						PreConfig: func() {
							world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
							world.setFailure("api", "disk full")
						},
						Config:      fmt.Sprintf(twoInstallationsStack, apiInstallation, recordsAttribute),
						ExpectError: regexp.MustCompile("disk full"),
					},
					{
						PreConfig: func() {
							world.currentTarget = world.target
							world.setFailure("api", "")
						},
						Config: configuration,
					},
				},
			})
		})
	}
}

func TestFindLeftTargets(t *testing.T) {
	first := records.TargetID{Kind: "swarm", ID: "first"}
	second := records.TargetID{Kind: "swarm", ID: "second"}
	third := records.TargetID{Kind: "swarm", ID: "third"}
	for _, test := range []struct {
		name         string
		state        nemoStackResourceModel
		targetID     records.TargetID
		isSuccessful bool
		expected     []records.TargetID
	}{
		{
			name:         "first apply after an import",
			targetID:     first,
			isSuccessful: true,
			expected:     []records.TargetID{},
		},
		{
			name:     "failed update without a move",
			state:    nemoStackResourceModel{InstalledOn: types.StringValue(first.String())},
			targetID: first,
			expected: []records.TargetID{},
		},
		{
			name:     "failed move",
			state:    nemoStackResourceModel{InstalledOn: types.StringValue(first.String())},
			targetID: second,
			expected: []records.TargetID{first},
		},
		{
			name:     "second failed move",
			state:    nemoStackResourceModel{InstalledOn: types.StringValue(second.String()), leftTargetIDs: []records.TargetID{first}},
			targetID: third,
			expected: []records.TargetID{first, second},
		},
		{
			name:         "successful return",
			state:        nemoStackResourceModel{InstalledOn: types.StringValue(second.String()), leftTargetIDs: []records.TargetID{first}},
			targetID:     first,
			isSuccessful: true,
			expected:     []records.TargetID{},
		},
		{
			name:         "successful move",
			state:        nemoStackResourceModel{InstalledOn: types.StringValue(first.String())},
			targetID:     second,
			isSuccessful: true,
			expected:     []records.TargetID{},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			leftTargetIDs := findLeftTargets(test.state, test.targetID, test.isSuccessful)
			if !slices.Equal(leftTargetIDs, test.expected) {
				t.Errorf("expected %v, got %v", test.expected, leftTargetIDs)
			}
		})
	}
}

// The move fails before anything is installed on the new Docker: the stack has
// not moved, and a destroy works on the first one.
func TestStackMoveThatInstallsNothing(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	world.pushBundle(t, "vendor", "1.0.0", true, map[string]any{})
	world.driver.RegisterProgram(formatInstallerImage("vendor", "1.0.0"), succeedInstaller)
	// The installer image of this bundle does not exist.
	world.pushBundle(t, "broken", "1.0.0", true, map[string]any{})
	configuration := fmt.Sprintf(vendorStack, "")
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		CheckDestroy:             world.expectOperations("install vendor", "uninstall vendor"),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				PreConfig: func() {
					world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
				},
				Config:      strings.Replace(configuration, "vendor = {", "broken = {", 1),
				ExpectError: regexp.MustCompile("Error: broken: "),
			},
			{
				PreConfig: func() { world.currentTarget = world.target },
				Config:    configuration,
				Destroy:   true,
			},
		},
	})
}

// The host leads to a Docker where somebody else has the same stack, in the same
// records: nothing changes there. The records may move at the same time.
func TestStackMoveToTargetOfAnotherClient(t *testing.T) {
	for _, movesRecords := range []bool{false, true} {
		t.Run(fmt.Sprintf("moves records %v", movesRecords), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			folder := t.TempDir()
			firstConfiguration := newShopStack(newRecordsAttribute(folder))
			if movesRecords {
				firstConfiguration = newShopStack()
			}
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				CheckDestroy:             world.expectOperations("install database", "install api", "install database", "install api", "uninstall api", "uninstall database"),
				Steps: []testresource.TestStep{
					{
						Config: firstConfiguration,
					},
					{
						PreConfig: func() {
							world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
							world.upFromAnotherClient(t, folder)
						},
						Config:      newShopStack(newRecordsAttribute(folder)),
						ExpectError: regexp.MustCompile("shop: the stack already exists on swarm other, with api, database"),
					},
					{
						PreConfig: func() { world.currentTarget = world.target },
						Config:    firstConfiguration,
						PlanOnly:  true,
					},
				},
			})
		})
	}
}

// The stack of the shared folder uses an installation that is on no Docker, and
// the stack of another Docker uses it too: the records do not move.
func TestStackMoveRecordsOfSharedInstallation(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	configuration := fmt.Sprintf(twoInstallationsStack, legacyInstallation, newRecordsAttribute(folder))
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				PreConfig: func() {
					world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
					world.upFromAnotherClient(t, folder)
					world.currentTarget = world.target
				},
				Config:      fmt.Sprintf(twoInstallationsStack, legacyInstallation, newRecordsAttribute(t.TempDir())),
				ExpectError: regexp.MustCompile(`legacy is also used by the stack of another\s+Docker`),
			},
			{
				Config:   configuration,
				PlanOnly: true,
			},
		},
	})
}

// The records are copied, but cannot be removed from the former folder: the
// stack uses the new ones.
func TestStackMoveRecordsWithoutRemove(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	configuration := newShopStack(newRecordsAttribute(t.TempDir()))
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		CheckDestroy:             world.expectOperations("install database", "install api", "uninstall api", "uninstall database"),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(newRecordsAttribute(t.TempDir())),
			},
			{
				PreConfig: func() { world.cannotDeleteRecords = true },
				Config:    configuration,
			},
			{
				PreConfig: func() { world.cannotDeleteRecords = false },
				Config:    configuration,
				PlanOnly:  true,
			},
		},
	})
}

// The first apply after an import changes nothing, but it records on which Docker
// the stack is: a destroy on another one is then refused.
func TestStackDestroyOnAnotherTargetAfterImport(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	configuration := newShopStack(newRecordsAttribute(folder))
	testresource.UnitTest(t, testresource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_10_0)},
		ProtoV6ProviderFactories: world.newProviderFactories(),
		CheckDestroy:             world.expectOperations("install database", "install api", "uninstall api", "uninstall database"),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				Config: `
removed {
  from = nemo_stack.shop

  lifecycle {
    destroy = false
  }
}
`,
			},
			{
				Config:             configuration,
				ResourceName:       "nemo_stack.shop",
				ImportState:        true,
				ImportStateId:      "shop," + folder,
				ImportStatePersist: true,
			},
			{
				Config: configuration,
			},
			{
				PreConfig: func() {
					world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
				},
				Config:      configuration,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`last apply of shop was on swarm k2x9, and this destroy would`),
			},
			{
				PreConfig: func() { world.currentTarget = world.target },
				Config:    configuration,
				Destroy:   true,
			},
		},
	})
}

// The shared folder has the same stack on another Docker, and one of its
// installations is on no Docker, such as a bucket: both stacks use it, so this
// destroy leaves it.
func TestStackDestroySharedInstallation(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		CheckDestroy: func(*terraform.State) error {
			if operations := world.listOperations(); slices.Contains(operations, "uninstall legacy") {
				return fmt.Errorf("expected legacy to stay, got %q", operations)
			}
			return nil
		},
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(twoInstallationsStack, legacyInstallation, newRecordsAttribute(folder)),
				Check: func(*terraform.State) error {
					world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "other"})
					world.upFromAnotherClient(t, folder)
					world.currentTarget = world.target
					return nil
				},
			},
		},
	})
}

// After an import by name, the first apply runs every installer again. A destroy
// before it is refused.
func TestStackApplyAfterImport(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	world.upFromAnotherClient(t, folder)
	configuration := newShopStack(newRecordsAttribute(folder))
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config:             configuration,
				ResourceName:       "nemo_stack.shop",
				ImportState:        true,
				ImportStateId:      "shop," + folder,
				ImportStatePersist: true,
			},
			{
				Config:      configuration,
				Destroy:     true,
				ExpectError: regexp.MustCompile("The state does not say where shop is installed"),
			},
			{
				Config: configuration,
				Check:  world.expectOperations("install database", "install api", "upgrade api"),
			},
		},
	})
}

// terraform query -generate-config-out writes an import block with the identity.
func TestStackApplyAfterImportByIdentity(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	world.upFromAnotherClient(t, folder)
	importBlock := fmt.Sprintf(`
import {
  to = nemo_stack.shop
  identity = {
    name    = "shop"
    records = %q
  }
}
`, folder)
	testresource.UnitTest(t, testresource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_12_0)},
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(newRecordsAttribute(folder)) + importBlock,
				Check:  world.expectOperations("install database", "install api", "upgrade api"),
			},
		},
	})
}

// The subnet of the network changes: the plan says that the network is created again. The
// stack then uses a network that is not its own, and a destroy leaves it.
func TestStackNetworks(t *testing.T) {
	newNetwork := func(attributes string) string {
		return newShopStack("networks = {\n    default = {\n      " + attributes + "\n    }\n  }")
	}
	newSubnet := func(subnet string) string {
		return newNetwork(fmt.Sprintf("ipam = {\n        config = [\n          {\n            subnet = %q\n          },\n        ]\n      }", subnet))
	}
	t.Parallel()
	world := newFakeWorld(t)
	world.target.AddNetwork("another", target.Network{Name: "shared"})
	expectNetworks := func(hasOwnNetwork bool) testresource.TestCheckFunc {
		return func(*terraform.State) error {
			if world.target.HasNetwork("shop_default") != hasOwnNetwork {
				return fmt.Errorf("expected the network shop_default: %v, got %v", hasOwnNetwork, !hasOwnNetwork)
			}
			if !world.target.HasNetwork("shared") {
				return errors.New("expected the network shared to stay")
			}
			return nil
		}
	}
	countRecreations := func() int {
		count := 0
		for _, call := range world.target.Calls() {
			if strings.HasPrefix(call, "recreate network/shop_default") {
				count++
			}
		}
		return count
	}
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		CheckDestroy:             expectNetworks(false),
		Steps: []testresource.TestStep{
			{
				Config: newSubnet("10.20.0.0/20"),
				Check:  expectNetworks(true),
			},
			{
				Config: newSubnet("10.30.0.0/20"),
				Check: func(*terraform.State) error {
					if count := countRecreations(); count != 1 {
						return fmt.Errorf("expected the network to be created again once, got %d times in %q", count, world.target.Calls())
					}
					return nil
				},
			},
			{
				// A service may still be on the former network for a moment: nemo
				// removes it with the next change.
				Config: newNetwork("external = true\n      name = \"shared\""),
				Check:  expectNetworks(true),
			},
			{
				PreConfig: func() { world.target.AttachToNetwork("shop_default") },
				Config:    newNetwork("external = true\n      name = \"shared\""),
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("nemo_stack.shop", plancheck.ResourceActionUpdate),
					},
				},
				Check: expectNetworks(false),
			},
			{
				Config:      newNetwork("external = true\n      driver = \"overlay\""),
				ExpectError: regexp.MustCompile("only name is accepted with external"),
			},
		},
	})
}

// The provider block leads to a Docker where another configuration has the same stack,
// with its records in its own state. Only the Docker says that it is there.
func TestStackMoveToTargetOfAnotherState(t *testing.T) {
	for _, isUninstalledFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("uninstalled first %v", isUninstalledFirst), func(t *testing.T) {
			t.Parallel()
			world := newFakeWorldWithTwoHosts(t)
			folder := t.TempDir()
			firstConfiguration := fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, newRecordsAttribute(folder), noAddress, "")
			newConfiguration := fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, newRecordsAttribute(folder), noAddress, "")
			expectedOperations := []string{"install database: swarm ssh://vm1"}
			if isUninstalledFirst {
				newConfiguration = fmt.Sprintf(addressedStack, "", newRecordsAttribute(folder), secondAddress, "")
				expectedOperations = append(expectedOperations, "uninstall database: swarm ssh://vm1")
			}
			testresource.UnitTest(t, testresource.TestCase{
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: firstConfiguration,
					},
					{
						PreConfig: func() {
							world.targetsByAddress["swarm ssh://vm2"].AddService("shop", orchestrator.Service{Name: "shop_database", Installation: "database"}, "")
							if !isUninstalledFirst {
								return
							}
							stack := newSharedStack("shop", folder)
							stack.Manifest.Target.Host = "ssh://vm1"
							if _, err := world.engine.Down(t.Context(), stack, engine.DownOptions{}); err != nil {
								t.Fatal(err)
							}
						},
						Config:      newConfiguration,
						ExpectError: regexp.MustCompile(`(?s)shop: the stack already exists, with database.*interrupted.*terraform\s+import`),
					},
					{
						Config:   firstConfiguration,
						PlanOnly: true,
						// After the uninstall, the plan installs it again.
						ExpectNonEmptyPlan: isUninstalledFirst,
						Check:              world.expectOperationsWithAddress(expectedOperations...),
					},
				},
			})
		})
	}
}

// The host was wrong, and the apply has installed the stack there. The user sets it back:
// the services of the first Docker are those of this stack.
func TestStackReturnAfterMove(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	firstConfiguration := fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, "", noAddress, "")
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: firstConfiguration,
			},
			{
				PreConfig: func() {
					world.target.AddService("shop", orchestrator.Service{Name: "shop_database", Installation: "database"}, "")
				},
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, "", noAddress, ""),
			},
			{
				Config: firstConfiguration,
				Check:  testresource.TestCheckResourceAttr("nemo_stack.shop", "installed_on", "swarm k2x9"),
			},
		},
	})
}

// Each of the two locations may have the stack of somebody else on the new Docker.
func TestStackMoveWithItsRecords(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	firstRecords := newRecordsAttribute(t.TempDir())
	secondRecords := newRecordsAttribute(t.TempDir())
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, firstRecords, noAddress, ""),
			},
			{
				Config:      fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, secondRecords, noAddress, ""),
				ExpectError: regexp.MustCompile("shop cannot change its records and its target in the same apply"),
			},
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, secondRecords, noAddress, ""),
			},
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, secondRecords, noAddress, ""),
				Check:  testresource.TestCheckResourceAttr("nemo_stack.shop", "installed_on", "swarm p7q1"),
			},
		},
	})
}

// A move failed half way, and an installation was then removed from the configuration.
// Back on the first Docker, it is uninstalled from there.
func TestStackReturnAfterRemovedInstallation(t *testing.T) {
	t.Parallel()
	world := newFakeWorldWithTwoHosts(t)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, "", noAddress, apiInstallation),
			},
			{
				PreConfig:   func() { world.setFailure("api", "disk full") },
				Config:      fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, "", noAddress, apiInstallation),
				ExpectError: regexp.MustCompile("disk full"),
			},
			{
				PreConfig: func() { world.setFailure("api", "") },
				Config:    fmt.Sprintf(addressedStack, `host = "ssh://vm2"`, "", noAddress, ""),
			},
			{
				Config: fmt.Sprintf(addressedStack, `host = "ssh://vm1"`, "", noAddress, ""),
				Check: func(*terraform.State) error {
					operations := world.listOperationsWithAddress()
					if !slices.Contains(operations, "uninstall api: swarm ssh://vm1") {
						return fmt.Errorf("expected the uninstall of api from vm1, got %q", operations)
					}
					return nil
				},
			},
		},
	})
}
