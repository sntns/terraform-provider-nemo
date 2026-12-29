package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/querycheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck/queryfilter"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/manifest"
)

// terraform query finds the stacks that a shared folder has the records of. One that was
// uninstalled still has records, and is left out.
func TestStackList(t *testing.T) {
	t.Parallel()
	world := newFakeWorld(t)
	folder := t.TempDir()
	world.upFromAnotherClient(t, folder)
	uninstalledStack := newSharedStack("former", folder)
	if _, err := world.engine.Up(t.Context(), uninstalledStack, engine.UpOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := world.engine.Down(t.Context(), uninstalledStack, engine.DownOptions{}); err != nil {
		t.Fatal(err)
	}

	identity := map[string]knownvalue.Check{
		"name":    knownvalue.StringExact("shop"),
		"records": knownvalue.StringExact(folder),
	}
	isShop := queryfilter.ByResourceIdentity(identity)
	testresource.UnitTest(t, testresource.TestCase{
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_14_0),
		},
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Query: true,
				Config: fmt.Sprintf(`
provider "nemo" {}

list "nemo_stack" "all" {
  provider         = nemo
  include_resource = true

  config {
    records = %q
  }
}
`, folder),
				QueryResultChecks: []querycheck.QueryResultCheck{
					querycheck.ExpectLength("nemo_stack.all", 1),
					querycheck.ExpectIdentity("nemo_stack.all", identity),
					querycheck.ExpectResourceDisplayName("nemo_stack.all", isShop, knownvalue.StringExact("shop")),
					querycheck.ExpectResourceKnownValues("nemo_stack.all", isShop, []querycheck.KnownValueCheck{
						{
							Path:       tfjsonpath.New("target").AtMapKey("orchestrator"),
							KnownValue: knownvalue.StringExact("swarm"),
						},
						{
							Path:       tfjsonpath.New("installations").AtMapKey("api").AtMapKey("repository"),
							KnownValue: knownvalue.StringExact("registry.example.com/shop/api"),
						},
						{
							Path:       tfjsonpath.New("installations").AtMapKey("api").AtMapKey("version"),
							KnownValue: knownvalue.StringExact("1.4.0"),
						},
					}),
				},
			},
		},
	})
}

// A stack whose records cannot be read has an error, and does not hide the others. The
// list stops at the limit of the query.
func TestStackListLimit(t *testing.T) {
	world := newFakeWorld(t)
	folder := t.TempDir()
	for _, stackName := range []string{"broken", "shop", "store"} {
		if _, err := world.engine.Up(t.Context(), newSharedStack(stackName, folder), engine.UpOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(folder, "broken", "stack.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	stackNames := []string{}
	for _, result := range world.listStacks(t, folder, 2) {
		stackNames = append(stackNames, result.DisplayName)
		isBroken := result.DisplayName == "broken"
		if result.Diagnostics.HasError() != isBroken {
			t.Errorf("expected an error for broken only, got for %s: %v", result.DisplayName, result.Diagnostics)
		}
	}
	if expected := []string{"broken", "shop"}; !slices.Equal(stackNames, expected) {
		t.Errorf("expected the stacks %q, got %q", expected, stackNames)
	}
}

// The configuration to import names a bundle as its installation does: with its tag, or
// with its file.
func TestStackListAddresses(t *testing.T) {
	world := newFakeWorld(t)
	folder := t.TempDir()
	bundleFile := filepath.Join(t.TempDir(), "legacy.cnab")
	world.registry.Push("docker://registry.example.com/shop/database:v16.2.0", "sha256:"+strings.Repeat("d", 64), world.bundles["docker://registry.example.com/shop/database:16.2.0"])
	world.registry.Push(bundleFile, "sha256:"+strings.Repeat("a", 64), world.bundles["docker://registry.example.com/shop/api:1.4.0"])
	stack := newSharedStack("shop", folder)
	stack.Manifest.Installations = []manifest.Installation{
		{
			Name:   "database",
			Bundle: manifest.BundleRef{Version: "v16.2.0"},
		},
		{
			Name:   "api",
			Bundle: manifest.BundleRef{File: bundleFile},
		},
	}
	if _, err := world.engine.Up(t.Context(), stack, engine.UpOptions{}); err != nil {
		t.Fatal(err)
	}

	results := world.listStacks(t, folder, 0)

	if len(results) != 1 || results[0].Diagnostics.HasError() {
		t.Fatalf("expected one stack, got %v", results)
	}
	var databaseVersion, apiFile, apiVersion types.String
	installationsPath := path.Root("installations")
	results[0].Resource.GetAttribute(t.Context(), installationsPath.AtMapKey("database").AtName("version"), &databaseVersion)
	results[0].Resource.GetAttribute(t.Context(), installationsPath.AtMapKey("api").AtName("file"), &apiFile)
	results[0].Resource.GetAttribute(t.Context(), installationsPath.AtMapKey("api").AtName("version"), &apiVersion)
	if databaseVersion.ValueString() != "v16.2.0" || apiFile.ValueString() != bundleFile || !apiVersion.IsNull() {
		t.Errorf("expected the tag v16.2.0 and the file %s, got %s, %s and the version %s", bundleFile, databaseVersion, apiFile, apiVersion)
	}
}

// The stack was on two Dockers, and the last command uninstalled it from one.
func TestStackListAfterDownOnOneOfTwoTargets(t *testing.T) {
	world := newFakeWorldWithTwoHosts(t)
	folder := t.TempDir()
	firstStack := newSharedStack("shop", folder)
	firstStack.Manifest.Target.Host = "ssh://vm1"
	secondStack := newSharedStack("shop", folder)
	secondStack.Manifest.Target.Host = "ssh://vm2"
	// One installation is on no Docker, so it stays after the first uninstall.
	t.Setenv("VENDOR_TOKEN", "s3cret")
	for _, stack := range []engine.Stack{firstStack, secondStack} {
		stack.Manifest.Installations = append(stack.Manifest.Installations, manifest.Installation{
			Name:   "legacy",
			Bundle: manifest.BundleRef{Version: "1.0.0"},
		})
		stack.Manifest.Credentials = []manifest.Credential{
			{
				Name:   "vendor-token",
				Source: manifest.Source{Key: "env", Value: "VENDOR_TOKEN"},
			},
		}
		if _, err := world.engine.Up(t.Context(), stack, engine.UpOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := world.engine.Down(t.Context(), secondStack, engine.DownOptions{}); err != nil {
		t.Fatal(err)
	}

	results := world.listStacks(t, folder, 0)

	if len(results) != 1 || results[0].Diagnostics.HasError() {
		t.Fatalf("expected one stack, got %v", results)
	}
	var databaseVersion types.String
	results[0].Resource.GetAttribute(t.Context(), path.Root("installations").AtMapKey("database").AtName("version"), &databaseVersion)
	if databaseVersion.ValueString() != "16.2.0" {
		t.Errorf("expected the installation of the other Docker, got the version %s", databaseVersion)
	}
}

// listStacks returns the results of a query on a shared folder. If limit is 0, there is
// none.
func (w *fakeWorld) listStacks(t *testing.T, folder string, limit int64) []list.ListResult {
	t.Helper()
	stackList := NewNemoStackListResource(w.engine)
	var listSchema list.ListResourceSchemaResponse
	stackList.ListResourceConfigSchema(t.Context(), list.ListResourceSchemaRequest{}, &listSchema)
	stackResource := &nemoStackResource{engine: w.engine}
	var stackSchema resource.SchemaResponse
	stackResource.Schema(t.Context(), resource.SchemaRequest{}, &stackSchema)
	var identitySchema resource.IdentitySchemaResponse
	stackResource.IdentitySchema(t.Context(), resource.IdentitySchemaRequest{}, &identitySchema)
	request := list.ListRequest{
		Config: tfsdk.Config{
			Schema: listSchema.Schema,
			Raw:    decodeValue(t, fmt.Sprintf(`{"records": %q}`, folder), listSchema.Schema.Type().TerraformType(t.Context())),
		},
		IncludeResource:        true,
		Limit:                  limit,
		ResourceSchema:         stackSchema.Schema,
		ResourceIdentitySchema: identitySchema.IdentitySchema,
	}
	var stream list.ListResultsStream
	stackList.List(t.Context(), request, &stream)
	return slices.Collect(stream.Results)
}
