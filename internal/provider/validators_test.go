package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func formatDiagnostics(diagnostics []*tfprotov6.Diagnostic) string {
	texts := []string{}
	for _, diagnostic := range diagnostics {
		texts = append(texts, diagnostic.Attribute.String()+": "+diagnostic.Summary+": "+diagnostic.Detail)
	}
	return strings.Join(texts, "\n")
}

// stackProvider has the resource nemo_stack, which the provider does not have
// yet. It only validates.
type stackProvider struct{ *nemoProvider }

func (p stackProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource { return schemaOnlyStack{&nemoStackResource{engine: p.engine}} },
	}
}

type schemaOnlyStack struct{ *nemoStackResource }

func (schemaOnlyStack) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "nemo_stack"
}
func (schemaOnlyStack) Create(context.Context, resource.CreateRequest, *resource.CreateResponse) {}
func (schemaOnlyStack) Read(context.Context, resource.ReadRequest, *resource.ReadResponse)       {}
func (schemaOnlyStack) Update(context.Context, resource.UpdateRequest, *resource.UpdateResponse) {}
func (schemaOnlyStack) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func TestValidateProviderBlock(t *testing.T) {
	testCases := []struct {
		name          string
		providerBlock string
		expectedError string
	}{
		{
			name: "every attribute",
			providerBlock: `{
				"host": "tcp://10.0.0.1:2376",
				"tls": {"ca": {"path": "ca.pem"}},
				"kubernetes": {"kubeconfig": {"value": "text"}},
				"credentials": {"token": {"env": "TOKEN"}},
				"parameters": {"password": "s3cret"},
				"installations": {"api": {"credentials": {"token": {"command": "read-token"}}}}
			}`,
		},
		{
			name:          "a host and a context",
			providerBlock: `{"host": "ssh://prod", "context": "prod"}`,
			expectedError: `AttributeName("host"): Invalid Attribute Combination: Attribute "context" cannot be specified when "host" is specified`,
		},
		{
			name:          "an empty host",
			providerBlock: `{"host": ""}`,
			expectedError: `AttributeName("host"): Invalid Attribute Value Length: Attribute host string length must be at least 1, got: 0`,
		},
		{
			name:          "an empty context of a cluster",
			providerBlock: `{"kubernetes": {"context": ""}}`,
			expectedError: `AttributeName("kubernetes").AttributeName("context"): Invalid Attribute Value Length: Attribute kubernetes.context string length must be at least 1, got: 0`,
		},
		{
			name:          "two sources",
			providerBlock: `{"credentials": {"token": {"value": "one", "env": "TWO"}}}`,
			expectedError: `AttributeName("credentials").ElementKeyString("token"): Set exactly one of env, path, command, value: These attributes are set: env, value.`,
		},
		{
			name:          "a TLS file without a source",
			providerBlock: `{"tls": {"key": {}}}`,
			expectedError: `AttributeName("tls").AttributeName("key"): Set exactly one of env, path, command, value: None of these attributes is set.`,
		},
		{
			name:          "a kubeconfig without a source",
			providerBlock: `{"kubernetes": {"kubeconfig": {}}}`,
			expectedError: `AttributeName("kubernetes").AttributeName("kubeconfig"): Set exactly one of env, path, command, value: None of these attributes is set.`,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			nemoProvider := New("test", newTestEngine(t))()
			server := providerserver.NewProtocol6(nemoProvider)()
			blockType := getProviderSchema(t, nemoProvider).Type().TerraformType(t.Context())
			configuration, err := tfprotov6.NewDynamicValue(blockType, decodeValue(t, testCase.providerBlock, blockType))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := server.ValidateProviderConfig(t.Context(), &tfprotov6.ValidateProviderConfigRequest{Config: &configuration})
			if err != nil {
				t.Fatal(err)
			}
			if got := formatDiagnostics(resp.Diagnostics); got != testCase.expectedError {
				t.Errorf("expected\n%s\ngot\n%s", testCase.expectedError, got)
			}
		})
	}
}

func TestValidateStack(t *testing.T) {
	testCases := []struct {
		name          string
		attributes    string
		expectedError string
	}{
		{
			name:       "nothing wrong",
			attributes: `"installations": {"api": {"version": "1.0.0", "credentials": {"token": {"value_wo": "one", "value_wo_version": "1"}}}}`,
		},
		{
			name:          "a parameter that is also secret",
			attributes:    `"installations": {"api": {"version": "1.0.0", "parameters": {"key": "a"}, "parameters_wo": {"key": "b"}}}`,
			expectedError: `AttributeName("installations").ElementKeyString("api").AttributeName("parameters_wo"): Set key once: It is also in parameters.`,
		},
		{
			name:          "a parameter of the stack that is also secret",
			attributes:    `"parameters": {"key": "a"}, "parameters_wo": {"key": "b"}, "installations": {}`,
			expectedError: `AttributeName("parameters_wo"): Set key once: It is also in parameters.`,
		},
		{
			name:       "a parameter that is null, and secret",
			attributes: `"parameters": {"key": null, "other": "a"}, "parameters_wo": {"key": "b", "other": null}, "installations": {}`,
		},
		{
			name:          "a version of no parameter",
			attributes:    `"parameters_wo_version": "1", "installations": {}`,
			expectedError: `AttributeName("parameters_wo_version"): Invalid Attribute Combination: Attribute "parameters_wo" must be specified when "parameters_wo_version" is specified`,
		},
		{
			name:          "a bundle by its version and its file",
			attributes:    `"installations": {"api": {"version": "1.0.0", "file": "bundle.json"}}`,
			expectedError: `AttributeName("installations").ElementKeyString("api"): Set exactly one of version, file, external: These attributes are set: version, file.`,
		},
		{
			name:          "a duration that is not one",
			attributes:    `"installer": {"deadline": "an hour"}, "installations": {}`,
			expectedError: `AttributeName("installer").AttributeName("deadline"): Set a duration such as 30m or 1h: time: invalid duration "an hour"`,
		},
		{
			name:          "a negative duration",
			attributes:    `"installer": {"driver": "kubernetes", "kubernetes": {"namespace": "nemo", "ttl": "-1h"}}, "installations": {}`,
			expectedError: `AttributeName("installer").AttributeName("kubernetes").AttributeName("ttl"): Set a duration such as 30m or 1h: The duration is negative.`,
		},
		{
			name:          "two sources for an output",
			attributes:    `"installations": {"database": {"external": {"outputs": {"url": {"value": "one", "env": "TWO"}}}}}`,
			expectedError: `AttributeName("installations").ElementKeyString("database").AttributeName("external").AttributeName("outputs").ElementKeyString("url"): Set exactly one of env, path, command, value, value_wo: These attributes are set: env, value.`,
		},
		{
			name:          "an orchestrator that nemo does not have",
			attributes:    `"target": {"orchestrator": "nomad"}, "installations": {}`,
			expectedError: `AttributeName("target").AttributeName("orchestrator"): Invalid Attribute Value Match: Attribute target.orchestrator value must be one of: ["compose" "kubernetes" "swarm"], got: "nomad"`,
		},
		{
			name:          "an empty host",
			attributes:    `"target": {"orchestrator": "swarm", "host": ""}, "installations": {}`,
			expectedError: `AttributeName("target").AttributeName("host"): Invalid Attribute Value Length: Attribute target.host string length must be at least 1, got: 0`,
		},
		{
			name:          "an empty context of the cluster of the installers",
			attributes:    `"installer": {"driver": "kubernetes", "kubernetes": {"namespace": "nemo", "context": ""}}, "installations": {}`,
			expectedError: `AttributeName("installer").AttributeName("kubernetes").AttributeName("context"): Invalid Attribute Value Length: Attribute installer.kubernetes.context string length must be at least 1, got: 0`,
		},
		{
			name:          "a host and a context",
			attributes:    `"target": {"orchestrator": "swarm", "host": "ssh://prod", "context": "prod"}, "installations": {}`,
			expectedError: `AttributeName("target").AttributeName("host"): Invalid Attribute Combination: Attribute "target.context" cannot be specified when "target.host" is specified`,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			server := providerserver.NewProtocol6(stackProvider{&nemoProvider{engine: newTestEngine(t)}})()
			schemas, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
			if err != nil {
				t.Fatal(err)
			}
			stackType := schemas.ResourceSchemas["nemo_stack"].ValueType()
			configuration, err := tfprotov6.NewDynamicValue(stackType, decodeValue(t, `{"name": "shop", `+testCase.attributes+`}`, stackType))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := server.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{
				TypeName:           "nemo_stack",
				Config:             &configuration,
				ClientCapabilities: &tfprotov6.ValidateResourceConfigClientCapabilities{WriteOnlyAttributesAllowed: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := formatDiagnostics(resp.Diagnostics); got != testCase.expectedError {
				t.Errorf("expected\n%s\ngot\n%s", testCase.expectedError, got)
			}
		})
	}
}
