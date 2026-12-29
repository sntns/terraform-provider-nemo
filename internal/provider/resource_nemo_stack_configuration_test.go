package provider

import (
	"fmt"
	"regexp"
	"testing"

	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// ignoredChangesStack is a stack that ignores some changes. The verbs are for the folder
// of its records, a parameter, a write-only parameter, a version, and what it ignores.
const ignoredChangesStack = `
resource "nemo_stack" "shop" {
  name    = "shop"
  remote  = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"
  records = %[1]q

  target = {
    orchestrator = "swarm"
  }

  parameters = {
    log-level = %[2]q
  }

  parameters_wo = {
    payment-key = %[3]q
  }

  installations = {
    database = {
      version = "16.2.0"
    }
    api = {
      version = %[4]q
    }
  }

  lifecycle {
    ignore_changes = %[5]s
  }
}
`

// An apply follows the plan, which has the former value of what the resource ignores. Only
// the write-only values come from the configuration.
func TestStackIgnoredChanges(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	otherFolder := t.TempDir()
	ignoredChanges := `[records, parameters, installations["api"].version]`
	testresource.UnitTest(t, testresource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: fmt.Sprintf(ignoredChangesStack, folder, "info", "first-key", "1.4.0", ignoredChanges),
			},
			{
				Config: fmt.Sprintf(ignoredChangesStack, otherFolder, "debug", "second-key", "2.0.0", ignoredChanges),
				Check: testresource.ComposeTestCheckFunc(
					world.expectOperations("install database", "install api", "upgrade api"),
					testresource.TestCheckResourceAttr("nemo_stack.shop", "records", folder),
					testresource.TestCheckResourceAttr("nemo_stack.shop", "installed.api", "1.4.0"),
					func(*terraform.State) error {
						environment := world.getLastEnvironment(t, "upgrade", "api")
						if environment["LOG_LEVEL"] != "info" || environment["PAYMENT_KEY"] != "second-key" {
							return fmt.Errorf("expected the former log level and the new key, got %q and %q", environment["LOG_LEVEL"], environment["PAYMENT_KEY"])
						}
						if stackRecords := world.readRecords(t, otherFolder); stackRecords != nil {
							return fmt.Errorf("expected the records to stay in the first folder, got %v in the other one", stackRecords.ListPresentVersions())
						}
						return nil
					},
				),
			},
		},
	})
}

// Terraform hides a write-only value from the plan if the resource ignores what contains
// it. The apply is refused: the api would lose its key.
func TestStackIgnoredWriteOnlyValue(t *testing.T) {
	for _, ignoredChanges := range []string{"all", "[installations, parameters_wo]"} {
		t.Run(ignoredChanges, func(t *testing.T) {
			t.Parallel()
			world := newFakeWorld(t)
			configuration := fmt.Sprintf(ignoredChangesStack, t.TempDir(), "info", "first-key", "1.4.0", ignoredChanges)
			testresource.UnitTest(t, testresource.TestCase{
				TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
				ProtoV6ProviderFactories: world.newProviderFactories(),
				Steps: []testresource.TestStep{
					{
						Config:             configuration,
						ExpectNonEmptyPlan: true,
					},
					{
						Config:      configuration,
						ExpectError: regexp.MustCompile(`The plan was made without parameters_wo\["payment-key"\]`),
					},
				},
				CheckDestroy: world.expectOperations("install database", "install api", "uninstall api", "uninstall database"),
			})
		})
	}
}
