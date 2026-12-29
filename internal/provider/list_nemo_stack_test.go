package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/querycheck"
	"github.com/hashicorp/terraform-plugin-testing/querycheck/queryfilter"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/sntns/nemo/pkg/engine"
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

	stackList := NewNemoStackListResource(world.engine)
	var listSchema list.ListResourceSchemaResponse
	stackList.ListResourceConfigSchema(t.Context(), list.ListResourceSchemaRequest{}, &listSchema)
	stackResource := &nemoStackResource{engine: world.engine}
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
		Limit:                  2,
		ResourceSchema:         stackSchema.Schema,
		ResourceIdentitySchema: identitySchema.IdentitySchema,
	}
	var stream list.ListResultsStream
	stackList.List(t.Context(), request, &stream)

	stackNames := []string{}
	for result := range stream.Results {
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
