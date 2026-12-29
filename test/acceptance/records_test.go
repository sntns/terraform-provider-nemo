package acceptance

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/querycheck"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

// The records are in a shared folder: another configuration reads the stack there, a query
// finds it, and an import takes it back without a restart.
func TestAccStackSharedRecords(t *testing.T) {
	folder := t.TempDir()
	stack := helloStack{
		name:         "acc-records",
		orchestrator: "compose",
		providerHost: getHost(firstDocker),
		greeting:     "hello",
		token:        "first-token",
		attributes:   fmt.Sprintf("records                   = %q\n  remove_volumes_on_destroy = true", folder),
	}
	var containerID string
	readStack := fmt.Sprintf(`
data "nemo_stack" "hello" {
  name    = nemo_stack.hello.name
  records = %q
}
`, folder)

	resource.Test(t, resource.TestCase{
		// The block removed has lifecycle since Terraform 1.7 and OpenTofu 1.10.
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_10_0),
		},
		ProtoV6ProviderFactories: newProviderFactories(t),
		CheckDestroy:             expectNothing(t, firstDocker, stack.name),
		Steps: []resource.TestStep{
			{
				Config: stack.format(t) + readStack,
				Check: resource.ComposeTestCheckFunc(
					rememberContainer(t, firstDocker, stack, &containerID),
					resource.TestCheckResourceAttr("data.nemo_stack.hello", "orchestrator", "compose"),
					resource.TestCheckResourceAttr("data.nemo_stack.hello", "installations.hello.version", "0.1.0"),
					resource.TestCheckResourceAttr("data.nemo_stack.hello", "installations.hello.last_run", "install succeeded"),
				),
			},
			{
				Config: stack.forgetStack(),
				Check:  expectRunning(t, firstDocker, stack),
			},
			{
				Config:             stack.format(t),
				ResourceName:       "nemo_stack.hello",
				ImportState:        true,
				ImportStateId:      stack.name + "," + folder,
				ImportStatePersist: true,
			},
			{
				Config: stack.format(t),
				Check: resource.ComposeTestCheckFunc(
					expectRunning(t, firstDocker, stack),
					expectSameContainer(t, firstDocker, stack, &containerID),
					resource.TestCheckResourceAttr("nemo_stack.hello", "installations.hello.last_run", "install succeeded"),
				),
			},
		},
	})
}

func TestAccStackList(t *testing.T) {
	folder := t.TempDir()
	stack := helloStack{
		name:         "acc-list",
		orchestrator: "compose",
		providerHost: getHost(firstDocker),
		greeting:     "hello",
		token:        "first-token",
		attributes:   fmt.Sprintf("records                   = %q\n  remove_volumes_on_destroy = true", folder),
	}
	identity := map[string]knownvalue.Check{
		"name":    knownvalue.StringExact(stack.name),
		"records": knownvalue.StringExact(folder),
	}
	resource.Test(t, resource.TestCase{
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_14_0),
		},
		ProtoV6ProviderFactories: newProviderFactories(t),
		CheckDestroy:             expectNothing(t, firstDocker, stack.name),
		Steps: []resource.TestStep{
			{
				Config: stack.format(t),
			},
			{
				Query: true,
				Config: fmt.Sprintf(`
list "nemo_stack" "all" {
  provider = nemo

  config {
    records = %q
  }
}
`, folder),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectLength("nemo_stack.all", 1),
					querycheck.ExpectIdentity("nemo_stack.all", identity),
				},
			},
		},
	})
}
