package provider

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/sntns/nemo/pkg/builtins"
	"github.com/sntns/nemo/pkg/engine"
)

func newTestEngine(t *testing.T) *engine.Engine {
	t.Helper()
	nemoEngine, err := engine.New(engine.WithPlugins(builtins.Plugins()))
	if err != nil {
		t.Fatal(err)
	}
	return nemoEngine
}

func getProviderSchema(t *testing.T, nemoProvider provider.Provider) schema.Schema {
	t.Helper()
	var resp provider.SchemaResponse
	nemoProvider.Schema(t.Context(), provider.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	return resp.Schema
}

// decodeValue returns a value of Terraform from JSON. The attributes that the
// JSON does not have are null.
func decodeValue(t *testing.T, document string, valueType tftypes.Type) tftypes.Value {
	t.Helper()
	value, err := tfprotov6.DynamicValue{JSON: []byte(document)}.Unmarshal(valueType)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// configureProvider returns what a provider block gives to the resources.
func configureProvider(t *testing.T, providerBlock string) *nemoProviderData {
	t.Helper()
	nemoProvider := New("test", newTestEngine(t))()
	providerSchema := getProviderSchema(t, nemoProvider)
	req := provider.ConfigureRequest{
		Config: tfsdk.Config{
			Schema: providerSchema,
			Raw:    decodeValue(t, providerBlock, providerSchema.Type().TerraformType(t.Context())),
		},
	}
	var resp provider.ConfigureResponse
	nemoProvider.Configure(t.Context(), req, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	providerData, ok := resp.ResourceData.(*nemoProviderData)
	if !ok {
		t.Fatalf("expected *nemoProviderData, got %T", resp.ResourceData)
	}
	return providerData
}

func TestSchemas(t *testing.T) {
	nemoEngine := newTestEngine(t)
	nemoProvider := New("test", nemoEngine)()
	diags := getProviderSchema(t, nemoProvider).ValidateImplementation(t.Context())
	if diags.HasError() {
		t.Errorf("provider: %v", diags)
	}

	var stackSchema resource.SchemaResponse
	(&nemoStackResource{engine: nemoEngine}).Schema(t.Context(), resource.SchemaRequest{}, &stackSchema)
	diags = stackSchema.Schema.ValidateImplementation(t.Context())
	if diags.HasError() {
		t.Errorf("nemo_stack: %v", diags)
	}

	for _, newDataSource := range nemoProvider.DataSources(t.Context()) {
		var dataSourceSchema datasource.SchemaResponse
		newDataSource().Schema(t.Context(), datasource.SchemaRequest{}, &dataSourceSchema)
		diags := dataSourceSchema.Schema.ValidateImplementation(t.Context())
		if diags.HasError() {
			t.Errorf("data source: %v", diags)
		}
	}
}

func TestProviderMetadata(t *testing.T) {
	var resp provider.MetadataResponse
	New("0.8.0", newTestEngine(t))().Metadata(t.Context(), provider.MetadataRequest{}, &resp)
	if resp.TypeName != "nemo" || resp.Version != "0.8.0" {
		t.Errorf("expected nemo 0.8.0, got %s %s", resp.TypeName, resp.Version)
	}
}

func TestConfigure(t *testing.T) {
	providerData := configureProvider(t, `{
		"credentials": {
			"vendor-token": {"env": "VENDOR_TOKEN"},
			"without-value": {}
		},
		"parameters": {
			"admin-password": "s3cret",
			"without-value": null
		},
		"installations": {
			"api": {
				"credentials": {"vendor-token": {"value": "of-the-api"}},
				"parameters": {"payment-key": "k1"}
			}
		}
	}`)
	callerInputs, err := json.MarshalIndent(providerData.callerInputs, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	const expected = `{
  "Parameters": null,
  "Credentials": null,
  "Installations": {
    "api": {
      "Parameters": {
        "payment-key": {
          "value": "k1"
        }
      },
      "Credentials": [
        {
          "name": "vendor-token",
          "source": {
            "value": "of-the-api"
          }
        }
      ]
    }
  },
  "AllStacks": {
    "Parameters": {
      "admin-password": {
        "value": "s3cret"
      }
    },
    "Credentials": [
      {
        "name": "vendor-token",
        "source": {
          "env": "VENDOR_TOKEN"
        }
      }
    ]
  }
}`
	if string(callerInputs) != expected {
		t.Errorf("expected\n%s\ngot\n%s", expected, callerInputs)
	}
}

// A value of the block may come from a resource that is not created yet.
func TestConfigureUnknownValue(t *testing.T) {
	nemoProvider := New("test", newTestEngine(t))()
	providerSchema := getProviderSchema(t, nemoProvider)
	blockType, ok := providerSchema.Type().TerraformType(t.Context()).(tftypes.Object)
	if !ok {
		t.Fatal("expected an object")
	}
	attributes := map[string]tftypes.Value{}
	for name, attributeType := range blockType.AttributeTypes {
		attributes[name] = tftypes.NewValue(attributeType, nil)
	}
	attributes["host"] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)

	var resp provider.ConfigureResponse
	nemoProvider.Configure(context.Background(), provider.ConfigureRequest{
		Config: tfsdk.Config{
			Schema: providerSchema,
			Raw:    tftypes.NewValue(blockType, attributes),
		},
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	providerData, ok := resp.ResourceData.(*nemoProviderData)
	if !ok || !providerData.hasUnknownValues {
		t.Errorf("expected a block with unknown values, got %+v", resp.ResourceData)
	}
}
