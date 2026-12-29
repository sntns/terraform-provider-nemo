package provider

import (
	"fmt"
	"regexp"
	"testing"

	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/sntns/nemo/pkg/orchestrator/orchestratortest"
	"github.com/sntns/nemo/pkg/records"
)

// newStackDataSource reads the stack shop, with another attribute that a test adds.
func newStackDataSource(folder, attribute string) string {
	return fmt.Sprintf(`
data "nemo_stack" "shop" {
  name    = "shop"
  records = %q
  %s
}
`, folder, attribute)
}

func TestStackDataSource(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	world.upFromAnotherClient(t, folder)
	const dataSourceName = "data.nemo_stack.shop"
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config:      newStackDataSource("", ""),
				ExpectError: regexp.MustCompile("records string length must be at least 1"),
			},
			{
				Config: newStackDataSource(folder, ""),
				Check: testresource.ComposeTestCheckFunc(
					testresource.TestCheckResourceAttr(dataSourceName, "orchestrator", "swarm"),
					testresource.TestCheckResourceAttr(dataSourceName, "installations.%", "2"),
					testresource.TestCheckResourceAttr(dataSourceName, "installations.api.version", "1.4.0"),
					testresource.TestCheckResourceAttr(dataSourceName, "installations.api.repository", "registry.example.com/shop/api"),
					testresource.TestCheckResourceAttrSet(dataSourceName, "installations.api.digest"),
					testresource.TestCheckResourceAttr(dataSourceName, "installations.api.last_run", "install succeeded"),
					testresource.TestCheckResourceAttr(dataSourceName, "outputs.database.url", "postgres://shop_database:5432"),
					world.expectOperations("install database", "install api"),
				),
			},
			{
				Config:      newStackDataSource(t.TempDir(), ""),
				ExpectError: regexp.MustCompile("There are no records of stack shop in"),
			},
		},
	})
}

// The records have the stack on two Dockers: the configuration chooses one.
func TestStackDataSourceWithTwoTargets(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	world.upFromAnotherClient(t, folder)
	world.currentTarget = orchestratortest.NewFakeTarget(records.TargetID{Kind: "compose", ID: "p7q1"})
	world.upFromAnotherClient(t, folder)
	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config:      newStackDataSource(folder, ""),
				ExpectError: regexp.MustCompile(`shop is installed on compose p7q1 and swarm k2x9`),
			},
			{
				Config: newStackDataSource(folder, `target = "swarm:k2x9"`),
				Check:  testresource.TestCheckResourceAttr("data.nemo_stack.shop", "orchestrator", "swarm"),
			},
			{
				Config: newStackDataSource(folder, `target = "compose p7q1"`),
				Check:  testresource.TestCheckResourceAttr("data.nemo_stack.shop", "orchestrator", "compose"),
			},
			{
				Config:      newStackDataSource(folder, `target = "swarm:other"`),
				ExpectError: regexp.MustCompile(`stack shop has no target named swarm:other`),
			},
		},
	})
}

// legacy is on no Docker: it does not say what the orchestrator of the stack is.
func TestStackDataSourceWithInstallationOnNoTarget(t *testing.T) {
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
				Config: configuration + newStackDataSource(folder, ""),
				Check: testresource.ComposeTestCheckFunc(
					testresource.TestCheckResourceAttr("data.nemo_stack.shop", "orchestrator", "swarm"),
					testresource.TestCheckResourceAttr("data.nemo_stack.shop", "installations.legacy.last_run", "install succeeded"),
				),
			},
		},
	})
}
