package provider

import (
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/sntns/nemo/pkg/driver/drivertest"
	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/engine/enginetest"
	"github.com/sntns/nemo/pkg/orchestrator/orchestratortest"
	"github.com/sntns/nemo/pkg/records"
)

func TestFilterVersionTags(t *testing.T) {
	// Some tags of a repository are not versions.
	tags := []string{"latest", "1.10.0", "v1.2.0", "1.9.3", "2.0.0-rc.1", "sha-1a2b3c", "1.4.0", "1.10", "01.2.3"}
	testCases := []struct {
		constraint    string
		expectedTags  []string
		expectedError string
	}{
		{
			constraint:   "",
			expectedTags: []string{"v1.2.0", "1.4.0", "1.9.3", "1.10.0"},
		},
		{
			constraint:   "~> 1.4",
			expectedTags: []string{"1.4.0", "1.9.3", "1.10.0"},
		},
		{
			constraint:   ">= 2.0.0-rc.0",
			expectedTags: []string{"2.0.0-rc.1"},
		},
		{
			constraint:    ">= 3",
			expectedError: `no tag is a version allowed by the constraint ">= 3"`,
		},
		{
			constraint:    "not a constraint",
			expectedError: `version_constraint "not a constraint": malformed constraint: not a constraint`,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.constraint, func(t *testing.T) {
			versionTags, err := filterVersionTags(tags, testCase.constraint)

			errorText := ""
			if err != nil {
				errorText = err.Error()
			}
			if errorText != testCase.expectedError {
				t.Fatalf("expected the error %q, got %q", testCase.expectedError, errorText)
			}
			if !slices.Equal(versionTags, testCase.expectedTags) {
				t.Errorf("expected %q, got %q", testCase.expectedTags, versionTags)
			}
		})
	}
}

func TestReadBundle(t *testing.T) {
	registry := &enginetest.Registry{}
	registry.Push("docker://registry.example.com/shop/api:1.4.0", "sha256:aa", []byte("{}"))
	registry.Push("docker://registry.example.com/shop/api:1.5.0", "sha256:bb", []byte("{}"))
	registry.Push("docker://registry.example.com/shop/api:latest", "sha256:bb", []byte("{}"))
	registry.Push("docker://registry.example.com/shop/beta:1.0.0-rc.1", "sha256:cc", []byte("{}"))
	fakeTarget := orchestratortest.NewFakeTarget(records.TargetID{Kind: "swarm", ID: "k2x9"})
	nemoEngine, err := engine.New(engine.WithPlugins(enginetest.Plugins(registry, drivertest.NewFakeDriver(), fakeTarget)))
	if err != nil {
		t.Fatal(err)
	}
	testCases := []struct {
		name          string
		configuration string
		expectedState string
		expectedError string
	}{
		{
			name:          "every version",
			configuration: `{"repository": "registry.example.com/shop/api"}`,
			expectedState: `{"repository": "registry.example.com/shop/api", "version": "1.5.0", "versions": ["1.4.0", "1.5.0"]}`,
		},
		{
			name:          "no version that the constraint allows",
			configuration: `{"repository": "registry.example.com/shop/api", "version_constraint": ">= 2"}`,
			expectedError: `AttributeName("version_constraint"): No version of the bundle: registry.example.com/shop/api: no tag is a version allowed by the constraint ">= 2"`,
		},
		{
			name:          "only pre-releases, without a constraint",
			configuration: `{"repository": "registry.example.com/shop/beta"}`,
			expectedError: `AttributeName("version_constraint"): No version of the bundle: registry.example.com/shop/beta: no tag is a version. A pre-release needs a version_constraint that names one`,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			server := providerserver.NewProtocol6(New("test", nemoEngine)())()
			schemas, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
			if err != nil {
				t.Fatal(err)
			}
			bundleType := schemas.DataSourceSchemas["nemo_bundle"].ValueType()
			configuration, err := tfprotov6.NewDynamicValue(bundleType, decodeValue(t, testCase.configuration, bundleType))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := server.ReadDataSource(t.Context(), &tfprotov6.ReadDataSourceRequest{
				TypeName: "nemo_bundle",
				Config:   &configuration,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := formatDiagnostics(resp.Diagnostics); got != testCase.expectedError {
				t.Fatalf("expected the error\n%s\ngot\n%s", testCase.expectedError, got)
			}
			if testCase.expectedError != "" {
				return
			}
			state, err := resp.State.Unmarshal(bundleType)
			if err != nil {
				t.Fatal(err)
			}
			if expected := decodeValue(t, testCase.expectedState, bundleType); !state.Equal(expected) {
				t.Errorf("expected\n%s\ngot\n%s", expected, state)
			}
		})
	}
}
