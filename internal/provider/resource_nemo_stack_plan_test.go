package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/sntns/nemo/pkg/errdefs"
	"github.com/sntns/nemo/pkg/plan"
	"github.com/sntns/nemo/pkg/records"
	"github.com/sntns/nemo/pkg/status"
)

// afterPlan runs a function between a plan and its apply.
type afterPlan func()

func (f afterPlan) CheckPlan(context.Context, plancheck.CheckPlanRequest, *plancheck.CheckPlanResponse) {
	f()
}

// expectAction checks the action of the plan on the stack.
func expectAction(action plancheck.ResourceActionType) testresource.ConfigPlanChecks {
	return testresource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("nemo_stack.shop", action)},
	}
}

// unknownStack is a stack whose configuration can have a value that Terraform
// only knows during the apply: terraform_data.late.output, which is "debug".
// The verbs are for the content of the provider block, for the name, for
// attributes of the stack and for those of api.
const unknownStack = `
provider "nemo" {
  %s
}

resource "nemo_stack" "shop" {
  name   = %s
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
      %s
    }
  }
}
`

const (
	lateValue = `
resource "terraform_data" "late" {
  input = "debug"
}
`
	// replacedLateValue is the same resource, replaced: its output is unknown
	// again.
	replacedLateValue = `
resource "terraform_data" "late" {
  input            = "debug"
  triggers_replace = "again"
}
`
)

// A value is only known during the apply: at a create, and at the update of a
// stack that had a known value.
func TestStackPlanUnknownValue(t *testing.T) {
	testCases := []struct {
		name               string
		configuration      string
		knownConfiguration string
		isWriteOnly        bool
		// expectedOperations are those of the update.
		expectedOperations []string
	}{
		{
			name:               "parameter",
			configuration:      fmt.Sprintf(unknownStack, "", `"shop"`, "", "parameters = {\n log-level = terraform_data.late.output\n }"),
			knownConfiguration: fmt.Sprintf(unknownStack, "", `"shop"`, "", "parameters = {\n log-level = \"info\"\n }"),
			expectedOperations: []string{"upgrade api"},
		},
		{
			name:               "host of the provider block",
			configuration:      fmt.Sprintf(unknownStack, "host = terraform_data.late.output", `"shop"`, "", ""),
			knownConfiguration: fmt.Sprintf(unknownStack, `host = "debug"`, `"shop"`, "", ""),
		},
		{
			name:               "name",
			configuration:      fmt.Sprintf(unknownStack, "", "terraform_data.late.output", "", ""),
			knownConfiguration: fmt.Sprintf(unknownStack, "", `"other"`, "", ""),
			expectedOperations: []string{"uninstall api", "uninstall database", "install database", "install api"},
		},
		{
			name:               "version of a write-only parameter",
			configuration:      fmt.Sprintf(unknownStack, "", `"shop"`, "", "parameters_wo = {\n payment-key = \"k2\"\n }\n parameters_wo_version = terraform_data.late.output"),
			knownConfiguration: fmt.Sprintf(unknownStack, "", `"shop"`, "", "parameters_wo = {\n payment-key = \"k1\"\n }\n parameters_wo_version = \"1\""),
			isWriteOnly:        true,
			expectedOperations: []string{"upgrade api"},
		},
		{
			name:               "write-only parameter, same version",
			configuration:      fmt.Sprintf(unknownStack, "", `"shop"`, "", "parameters_wo = {\n payment-key = terraform_data.late.output\n }\n parameters_wo_version = \"1\""),
			knownConfiguration: fmt.Sprintf(unknownStack, "", `"shop"`, "", "parameters_wo = {\n payment-key = \"debug\"\n }\n parameters_wo_version = \"1\""),
			isWriteOnly:        true,
		},
		{
			name:               "write-only parameter without version",
			configuration:      fmt.Sprintf(unknownStack, "", `"shop"`, "", "parameters_wo = {\n payment-key = terraform_data.late.output\n }"),
			knownConfiguration: fmt.Sprintf(unknownStack, "", `"shop"`, "", "parameters_wo = {\n payment-key = \"k1\"\n }"),
			isWriteOnly:        true,
			expectedOperations: []string{"upgrade api"},
		},
		{
			name:               "whole map of parameters",
			configuration:      fmt.Sprintf(unknownStack, "", `"shop"`, "", "parameters = terraform_data.late.output == \"debug\" ? { log-level = \"debug\" } : {}"),
			knownConfiguration: fmt.Sprintf(unknownStack, "", `"shop"`, "", "parameters = {\n log-level = \"info\"\n }"),
			expectedOperations: []string{"upgrade api"},
		},
		{
			name:               "option of a volume",
			configuration:      fmt.Sprintf(unknownStack, "", `"shop"`, "volumes = {\n data = {\n driver_opts = {\n type = terraform_data.late.output\n }\n }\n }", ""),
			knownConfiguration: fmt.Sprintf(unknownStack, "", `"shop"`, "", ""),
			expectedOperations: []string{"upgrade database", "upgrade api"},
		},
		{
			name:               "whole map of networks",
			configuration:      fmt.Sprintf(unknownStack, "", `"shop"`, "networks = terraform_data.late.output == \"debug\" ? { default = { internal = false } } : null", ""),
			knownConfiguration: fmt.Sprintf(unknownStack, "", `"shop"`, "", ""),
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			var versionChecks []tfversion.TerraformVersionCheck
			if testCase.isWriteOnly {
				versionChecks = append(versionChecks, tfversion.SkipBelow(tfversion.Version1_11_0))
			}
			testresource.UnitTest(t, testresource.TestCase{
				TerraformVersionChecks:   versionChecks,
				ProtoV6ProviderFactories: newFakeWorld(t).newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: lateValue + testCase.configuration,
					},
					{
						Config:   lateValue + testCase.configuration,
						PlanOnly: true,
					},
				},
			})

			world := newFakeWorld(t)
			testresource.UnitTest(t, testresource.TestCase{
				TerraformVersionChecks:   versionChecks,
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config: lateValue + testCase.knownConfiguration,
					},
					{
						Config: replacedLateValue + testCase.configuration,
						Check:  world.expectOperations(append([]string{"install database", "install api"}, testCase.expectedOperations...)...),
					},
				},
			})
		})
	}
}

// A whole block is only known during the apply.
func TestStackPlanUnknownInstallations(t *testing.T) {
	t.Parallel()
	const configuration = lateValue + `
resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"

  target = terraform_data.late.output == "debug" ? { orchestrator = "swarm" } : null

  installations = {
    for name in [terraform_data.late.output] : "database" => { version = "16.2.0" } if name == "debug"
  }
}
`
	world := newFakeWorld(t)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
				Check:  world.expectOperations("install database"),
			},
			{
				Config:   configuration,
				PlanOnly: true,
			},
		},
	})
}

// The plan shows what the apply changes: what is known has its value, and the
// last run of an installation is only unknown if the apply runs it.
func TestStackPlanAttributes(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	databasePath := tfjsonpath.New("installations").AtMapKey("database").AtMapKey("last_run")
	apiPath := tfjsonpath.New("installations").AtMapKey("api").AtMapKey("last_run")
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(),
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue("nemo_stack.shop", databasePath),
						plancheck.ExpectKnownValue("nemo_stack.shop", tfjsonpath.New("installed").AtMapKey("api"), knownvalue.StringExact("1.4.0")),
					},
				},
			},
			{
				Config: strings.Replace(newShopStack(), `"info"`, `"debug"`, 1),
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("nemo_stack.shop", plancheck.ResourceActionUpdate),
						plancheck.ExpectKnownValue("nemo_stack.shop", databasePath, knownvalue.StringExact("install succeeded")),
						plancheck.ExpectUnknownValue("nemo_stack.shop", apiPath),
						plancheck.ExpectUnknownValue("nemo_stack.shop", tfjsonpath.New("outputs")),
					},
				},
				Check: testresource.ComposeTestCheckFunc(
					world.expectOperations("install database", "install api", "upgrade api"),
					testresource.TestCheckResourceAttr("nemo_stack.shop", "installations.api.last_run", "upgrade succeeded"),
				),
			},
		},
	})
}

// A tag moves between the plan and the apply: nothing that the plan did not show
// is installed. Terraform refuses it itself, with a text that blames the
// provider.
func TestStackTagMovesAfterPlan(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	const databaseAddress = "docker://registry.example.com/shop/database:16.2.0"
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(),
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						afterPlan(func() {
							world.registry.Push(databaseAddress, "sha256:"+strings.Repeat("e", 64), world.bundles[databaseAddress])
						}),
					},
				},
				ExpectError: regexp.MustCompile("Provider produced inconsistent final plan"),
			},
			{
				Config: "# nothing",
				Check:  world.expectOperations(),
			},
		},
	})
}

// A destroy that lacks a credential is refused when it is planned.
func TestStackPlanDestroyWithoutCredential(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	configuration := fmt.Sprintf(credentialStack, "", `credentials = {
    vendor-token = {
      value = "s3cret"
    }
  }`)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				Config:      strings.Replace(configuration, `name   = "shop"`, `name   = "store"`, 1),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile("credential vendor-token is required to uninstall"),
			},
			{
				Config: fmt.Sprintf(credentialStack, `credentials = {
    vendor-token = {
      value = "s3cret"
    }
  }`, ""),
				Check: world.expectOperations("install legacy"),
			},
		},
	})
}

// credentialStack is a stack whose only bundle takes a credential for every
// action. The verbs are for the content of the provider block, and for
// attributes of the stack.
const credentialStack = `
provider "nemo" {
  %s
}

resource "nemo_stack" "shop" {
  name   = "shop"
  remote = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"
  %s

  target = {
    orchestrator = "swarm"
  }

  installations = {
    legacy = {
      version = "1.0.0"
    }
  }
}
`

// The bundle that says that its services failed is upgraded.
func TestStackPlanFailedStatus(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: newShopStack(),
			},
			{
				PreConfig: func() { world.setStatus("database", "Failed") },
				Config:    newShopStack(),
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("nemo_stack.shop", plancheck.ResourceActionUpdate),
						plancheck.ExpectUnknownValue("nemo_stack.shop", tfjsonpath.New("installations").AtMapKey("database").AtMapKey("last_run")),
					},
				},
				Check: func(*terraform.State) error {
					world.setStatus("database", "Ready")
					return world.expectOperations("install database", "install api", "upgrade database", "upgrade api")(nil)
				},
			},
		},
	})
}

// The private state is in clear in a plan file.
func TestEncodePlanWithoutMessages(t *testing.T) {
	upPlan := &plan.Plan{
		Stack: "shop",
		Nodes: []plan.Node{
			{
				ID:     "installation:api",
				Action: plan.ActionUpgrade,
				Causes: []plan.Cause{{Code: plan.CauseParameterChanged, Subject: "log-level", From: "SECRET", To: "info"}},
			},
		},
		Warnings: errdefs.Diagnostics{{Summary: "SECRET"}},
		Notes:    errdefs.Diagnostics{{Summary: "SECRET"}},
		Statuses: map[string]status.Result{
			"api": {
				State:       status.Failed,
				Report:      status.Report{Status: status.Failed, Message: "SECRET"},
				Reason:      "SECRET",
				PrintedText: "SECRET",
			},
		},
	}
	encodedPlan, err := encodePlan(upPlan)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encodedPlan), "SECRET") {
		t.Errorf("expected no message in the plan, got %s", encodedPlan)
	}
	var decodedPlan plan.Plan
	if err := json.Unmarshal(encodedPlan, &decodedPlan); err != nil {
		t.Fatal(err)
	}
	if decodedPlan.Statuses["api"].State != status.Failed || decodedPlan.Nodes[0].Action != plan.ActionUpgrade {
		t.Errorf("expected the status and the action to stay, got %s", encodedPlan)
	}
}

// The plan of a destroy does not list the volumes: on a Swarm, this runs an image
// that the records name, and nobody has approved the plan yet.
func TestStackPlanDestroyVolumes(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	configuration := newShopStack("remove_volumes_on_destroy = true")
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
			},
			{
				PreConfig: func() { world.volumeListCount = 0 },
				Config:    strings.Replace(configuration, `name   = "shop"`, `name   = "store"`, 1),
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						afterPlan(func() {
							if world.volumeListCount != 0 {
								t.Errorf("expected the plan not to list the volumes, got %d calls", world.volumeListCount)
							}
						}),
					},
				},
				Check: func(*terraform.State) error {
					if world.volumeListCount == 0 {
						return errors.New("expected the destroy to list the volumes")
					}
					return nil
				},
			},
		},
	})
}

func TestBuildHiddenChangeWarnings(t *testing.T) {
	newInstallation := func(logLevel string) map[string]installationModel {
		return map[string]installationModel{
			"api": {
				Digest:     types.StringValue("sha256:aa"),
				LastRun:    types.StringValue("install succeeded"),
				Parameters: map[string]types.String{"log-level": types.StringValue(logLevel)},
			},
		}
	}
	newUpgrade := func(causes ...plan.Cause) []plan.Node {
		return []plan.Node{
			{
				ID:     "installation:api",
				Kind:   plan.KindInstallation,
				Name:   "api",
				Action: plan.ActionUpgrade,
				Bundle: &plan.BundleRef{Digest: "sha256:aa"},
				Causes: causes,
			},
		}
	}
	testCases := []struct {
		name             string
		nodes            []plan.Node
		configuration    nemoStackResourceModel
		expectedWarnings string
	}{
		{
			name:          "parameter that the configuration changes",
			nodes:         newUpgrade(plan.Cause{Code: plan.CauseParameterChanged, Subject: "log-level", From: "info", To: "debug"}),
			configuration: nemoStackResourceModel{Installations: newInstallation("debug")},
		},
		{
			name:  "networks and volumes that the configuration changes",
			nodes: newUpgrade(plan.Cause{Code: plan.CauseParameterChanged, Subject: "nemo-networks"}, plan.Cause{Code: plan.CauseParameterChanged, Subject: "nemo-volumes"}, plan.Cause{Code: plan.CauseParameterChanged, Subject: "nemo-volume-types"}),
			configuration: nemoStackResourceModel{
				Installations: newInstallation("info"),
				Networks:      map[string]networkModel{"default": {External: types.BoolValue(true)}},
				Volumes:       map[string]volumeModel{"data": {External: types.BoolValue(true)}},
				Target:        &stackTargetModel{Volumes: map[string]volumeTypeModel{"data": {}}},
			},
		},
		{
			name:             "networks and volumes that somebody else changed",
			nodes:            newUpgrade(plan.Cause{Code: plan.CauseParameterChanged, Subject: "nemo-networks"}, plan.Cause{Code: plan.CauseParameterChanged, Subject: "nemo-volumes"}, plan.Cause{Code: plan.CauseParameterChanged, Subject: "nemo-volume-types"}),
			configuration:    nemoStackResourceModel{Installations: newInstallation("info")},
			expectedWarnings: "shop: reasons for the upgrades\napi: parameter nemo-networks changed; parameter nemo-volumes changed; parameter nemo-volume-types changed",
		},
		{
			name:             "parameter that somebody else changed",
			nodes:            newUpgrade(plan.Cause{Code: plan.CauseParameterChanged, Subject: "log-level", From: "hunter2", To: "info"}),
			configuration:    nemoStackResourceModel{Installations: newInstallation("info")},
			expectedWarnings: "shop: reasons for the upgrades\napi: parameter log-level changed",
		},
		{
			name:             "credential",
			nodes:            newUpgrade(plan.Cause{Code: plan.CauseCredentialChanged, Subject: "vendor-token"}),
			configuration:    nemoStackResourceModel{Installations: newInstallation("info")},
			expectedWarnings: "shop: reasons for the upgrades\napi: credential vendor-token changed",
		},
		{
			name: "network",
			nodes: []plan.Node{
				{
					ID:     "network:shop_default",
					Kind:   plan.KindNetwork,
					Name:   "shop_default",
					Action: plan.ActionRemove,
					Causes: []plan.Cause{{Code: plan.CauseUnused}},
				},
			},
			expectedWarnings: "shop: networks and volumes to recreate or remove\nnetwork shop_default: remove, unused",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			state := nemoStackResourceModel{Installations: newInstallation("info")}
			upPlan := &plan.Plan{Stack: "shop", Nodes: testCase.nodes}
			diags := buildHiddenChangeWarnings(upPlan, &records.StackRecords{}, state, testCase.configuration)
			var warnings []string
			for _, diagnostic := range diags {
				warnings = append(warnings, diagnostic.Summary()+"\n"+diagnostic.Detail())
			}
			if text := strings.Join(warnings, "\n"); text != testCase.expectedWarnings {
				t.Errorf("expected the warnings %q, got %q", testCase.expectedWarnings, text)
			}
		})
	}
}

// The tag 1.0 names the bundle 1.0.0. The error says so, and not that the stack changed.
func TestStackPlanOtherBundleVersion(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	world.registry.Push("docker://registry.example.com/shop/legacy:1.0", "sha256:"+strings.Repeat("e", 64), world.bundles["docker://registry.example.com/shop/legacy:1.0.0"])
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config:      strings.Replace(newShopStack(), `"16.2.0"`+"\n    }", `"16.2.0"`+"\n    }\n    legacy = {\n      version = \"1.0\"\n    }", 1),
				ExpectError: regexp.MustCompile(`Error: legacy: \S+ has version 1\.0\.0`),
			},
		},
	})
}

// The plan of a create checks the location of the records too.
func TestStackPlanCreateWithWrongRecords(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config:      newShopStack(newRecordsAttribute("records")),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`for a\s+folder,\s+write\s+./records`),
			},
		},
	})
}

const bundleFileStack = `
resource "nemo_stack" "shop" {
  name = "shop"

  target = {
    orchestrator = "swarm"
  }

  installations = {
    database = {
      file = "./database.json"
    }
  }
}

resource "terraform_data" "dependent" {
  triggers_replace = nemo_stack.shop.outputs["database"]["url"]
}
`

// The same bundle file is in another folder, as for a CI that has a new folder each time.
// Only its address changes in the records: what uses the outputs is not replaced.
func TestStackPlanBundleFileInOtherFolder(t *testing.T) {
	world := newFakeWorld(t)
	folders := []string{}
	for range 2 {
		folder, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		folders = append(folders, folder)
		world.registry.Push(filepath.Join(folder, "database.json"), "sha256:"+strings.Repeat("d", 64), world.bundles["docker://registry.example.com/shop/database:16.2.0"])
	}
	t.Chdir(folders[0])
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: bundleFileStack,
			},
			{
				PreConfig: func() { t.Chdir(folders[1]) },
				Config:    bundleFileStack,
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("nemo_stack.shop", plancheck.ResourceActionUpdate),
						plancheck.ExpectResourceAction("terraform_data.dependent", plancheck.ResourceActionNoop),
					},
				},
				Check: world.expectOperations("install database"),
			},
		},
	})
}

// A parameter is only known during the apply, but not the address of the bundles. The
// plan of a replacement checks them, because it uninstalls the former stack first.
func TestStackPlanUnknownValueWithWrongBundle(t *testing.T) {
	const lateParameter = `parameters = {
        log-level = terraform_data.late.output
      }`
	configuration := fmt.Sprintf(unknownStack, "", `"shop"`, "", "")
	for _, test := range []struct {
		name          string
		stackName     string
		version       string
		expectedError string
	}{
		{name: "replacement", stackName: "store", version: "99.0.0", expectedError: `api:.*99\.0\.0`},
		{name: "wrong name", stackName: "My Store", version: "1.4.0", expectedError: "invalid stack name My Store"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			newConfiguration := fmt.Sprintf(unknownStack, "", `"`+test.stackName+`"`, "", lateParameter) + lateValue
			newConfiguration = strings.Replace(newConfiguration, `"1.4.0"`, `"`+test.version+`"`, 1)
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
						Config:      newConfiguration,
						ExpectError: regexp.MustCompile(test.expectedError),
					},
					{
						Config: configuration,
						Check:  world.expectOperations("install database", "install api"),
					},
				},
			})
		})
	}
}

// Another resource of the same apply pushes the bundle: the plan of a create does not
// refuse it.
func TestStackPlanBundleOfSameApply(t *testing.T) {
	t.Parallel()
	const lateParameter = `parameters = {
        log-level = terraform_data.late.output
      }`
	world := newFakeWorld(t)
	configuration := fmt.Sprintf(unknownStack, "", `"shop"`, "", lateParameter) + lateValue
	configuration = strings.Replace(configuration, "    api = {", "    vendor = {\n      version = \"1.0.0\"\n    }\n    api = {", 1)
	testresource.UnitTest(t, testresource.TestCase{
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_4_0),
		},
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: configuration,
				ConfigPlanChecks: testresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						afterPlan(func() {
							world.pushBundle(t, "vendor", "1.0.0", true, map[string]any{})
							world.driver.RegisterProgram(formatInstallerImage("vendor", "1.0.0"), succeedInstaller)
						}),
					},
				},
				Check: testresource.TestCheckResourceAttr("nemo_stack.shop", "installed.vendor", "1.0.0"),
			},
		},
	})
}
