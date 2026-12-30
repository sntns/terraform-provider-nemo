package provider

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sntns/nemo/pkg/errdefs"
	"github.com/sntns/nemo/pkg/records"
)

// What to do is an attribute to write: nobody types a flag, nor has a manifest.
func TestConvertErrorRemedy(t *testing.T) {
	testCases := []struct {
		remedy         errdefs.Remedy
		expectedDetail string
	}{
		{
			remedy: errdefs.Remedy{
				Code:         errdefs.RemedyGiveCredential,
				Installation: "api",
				Inputs:       []string{"token"},
			},
			expectedDetail: `Add token to the credentials of the stack or of installations["api"]. Or add it to the credentials of the provider block, which are also used to uninstall.`,
		},
		{
			remedy: errdefs.Remedy{
				Code:         errdefs.RemedyGiveCredentialAgain,
				Installation: "api",
				Inputs:       []string{"token"},
			},
			expectedDetail: `Add token to the credentials of the provider block, the only ones that are used to uninstall.`,
		},
		{
			remedy: errdefs.Remedy{
				Code:         errdefs.RemedyGiveParameterAgain,
				Installation: "api",
				Inputs:       []string{"url", "key"},
			},
			expectedDetail: `Add url, key to the parameters of the provider block, the only ones that are used to uninstall.`,
		},
		{
			remedy: errdefs.Remedy{
				Code:         errdefs.RemedyGiveOutput,
				Installation: "database",
			},
			expectedDetail: `Add this output to external.outputs of installations["database"].`,
		},
		{
			remedy: errdefs.Remedy{
				Code:         errdefs.RemedyBindDependency,
				Installation: "api",
				Dependency:   "db",
			},
			expectedDetail: `Set dependencies = { db = "INSTALLATION" } in installations["api"]. If the dependency is provided outside the stack, declare it as an installation with external.`,
		},
		{
			remedy: errdefs.Remedy{
				Code:   errdefs.RemedyUninstallFromTarget,
				Stack:  "shop",
				Target: "swarm k2x9",
			},
			expectedDetail: `If another configuration installed it there, uninstall it with this one. If this resource left it there, do it with the nemo command. To uninstall it from there, write the attribute manifest of the resource in a file, and run nemo down -f FILE --host ADDRESS --target swarm:k2x9, or with --context CONTEXT instead of --host. If swarm k2x9 no longer exists, run nemo stack rm shop --target swarm:k2x9 --records RECORDS --force, where RECORDS is the attribute records. If the resource has no records, first set it and apply.`,
		},
		{
			remedy: errdefs.Remedy{
				Code:         errdefs.RemedyRestoreInstaller,
				Installation: "api",
				Stack:        "shop",
			},
			expectedDetail: `If the bundle no longer exists anywhere, remove by hand the resources with both labels io.nemo.stack=shop and io.nemo.installation=api, then run terraform state rm nemo_stack.NAME to remove the whole stack from the state.`,
		},
		{
			remedy: errdefs.Remedy{
				Code:   errdefs.RemedyReadRunResult,
				Stack:  "shop",
				Target: "swarm k2x9",
			},
			expectedDetail: `Set target.host or target.context to the Docker of swarm k2x9 and apply, to read the result of the run. Then set the current one again.`,
		},
		{
			remedy: errdefs.Remedy{
				Code:          errdefs.RemedyCopyBundle,
				BundleAddress: "oci:/srv/my bundles/api.oci",
			},
			expectedDetail: "To copy the bundle: nemo bundle copy " + quoteForShell("oci:/srv/my bundles/api.oci") + " docker://REGISTRY/REPOSITORY",
		},
		{
			remedy:         errdefs.Remedy{Code: errdefs.RemedyFindRecords},
			expectedDetail: `Destroy the stack where its records are: in the state of another configuration, in a shared location, or in the folder ~/.nemo of a user.`,
		},
	}
	for _, testCase := range testCases {
		t.Run(string(testCase.remedy.Code), func(t *testing.T) {
			diagnostic := errdefs.NewErrorDiagnostic("api", errdefs.ErrPrecondition, "refused").WithRemedy(testCase.remedy)

			diags := convertError(errdefs.Diagnostics{diagnostic})

			if diags[0].Summary() != "api: refused" {
				t.Errorf("expected the summary %q, got %q", "api: refused", diags[0].Summary())
			}
			if diags[0].Detail() != testCase.expectedDetail {
				t.Errorf("expected the detail\n%s\ngot\n%s", testCase.expectedDetail, diags[0].Detail())
			}
		})
	}
}

func TestConvertErrorAttribute(t *testing.T) {
	testCases := []struct {
		manifestPlace string
		// expectedPath is empty for what is not an attribute of the resource.
		expectedPath string
		expectedName string
	}{
		{manifestPlace: "remote", expectedPath: "remote", expectedName: "remote"},
		{manifestPlace: "records", expectedPath: "records", expectedName: "records"},
		{manifestPlace: "target", expectedPath: "target", expectedName: "target"},
		{manifestPlace: "target.host", expectedPath: "target.host", expectedName: "target.host"},
		{manifestPlace: "target.volumes.data", expectedPath: `target.volumes["data"]`, expectedName: `target.volumes["data"]`},
		{manifestPlace: "target.kubernetes.context", expectedPath: "target.kubernetes.context", expectedName: "target.kubernetes.context"},
		{manifestPlace: "target.kubernetes.kubeconfig", expectedName: "kubernetes.kubeconfig of the provider block"},
		{manifestPlace: "target.tls", expectedName: "tls of the provider block"},
		{manifestPlace: "target.tls.ca", expectedName: "tls.ca of the provider block"},
		{manifestPlace: "installer.deadline", expectedPath: "installer.deadline", expectedName: "installer.deadline"},
		{manifestPlace: "installer.kubernetes.kubeconfig", expectedName: "installer.kubernetes.kubeconfig of the provider block"},
		{manifestPlace: "installer.kubernetes.gracePeriod", expectedPath: "installer.kubernetes.grace_period", expectedName: "installer.kubernetes.grace_period"},
		{manifestPlace: "installer.kubernetes.gillImage", expectedPath: "installer.kubernetes.gill_image", expectedName: "installer.kubernetes.gill_image"},
		{manifestPlace: "api", expectedName: "api"},
		{manifestPlace: "network:shop_default", expectedName: "network:shop_default"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.manifestPlace, func(t *testing.T) {
			diags := convertError(errdefs.NewInvalidFieldError(testCase.manifestPlace, "wrong"))
			if diags[0].Summary() != testCase.expectedName+": wrong" {
				t.Errorf("expected the summary %q, got %q", testCase.expectedName+": wrong", diags[0].Summary())
			}
			attributePath := ""
			diagnosticWithPath, hasPath := diags[0].(diag.DiagnosticWithPath)
			if hasPath {
				attributePath = diagnosticWithPath.Path().String()
			}
			if attributePath != testCase.expectedPath {
				t.Errorf("expected the path %q, got %q", testCase.expectedPath, attributePath)
			}
		})
	}
}

func TestConvertErrorOfChangedStack(t *testing.T) {
	collector := newEventCollector(t.Context())
	diags := collector.buildDiagnostics(nil, errdefs.Errorf(errdefs.ErrConflict, "stack shop changed since the plan was made. Plan again"))
	expectedDiags := diag.Diagnostics{
		diag.NewErrorDiagnostic("nemo: the stack changed since the plan", "stack shop changed since the plan was made. Plan again"),
	}
	if !diags.Equal(expectedDiags) {
		t.Errorf("expected %v, got %v", expectedDiags, diags)
	}
}

func TestQuoteForWindows(t *testing.T) {
	testCases := map[string]string{
		`C:\my stacks`:           `"C:\my stacks"`,
		"a&b":                    `"a&b"`,
		"oci:/$(calc.exe)":       "'oci:/$(calc.exe)'",
		`\\server\c$\my records`: `'\\server\c$\my records'`,
		`C:\ana's $files`:        `'C:\ana''s $files'`,
		"oci:/$&calc":            "ARGUMENT",
		"a’; calc; ‘":            "ARGUMENT",
	}
	for argument, expected := range testCases {
		t.Run(argument, func(t *testing.T) {
			if quoted := quoteForWindows(argument); quoted != expected {
				t.Errorf("expected %s, got %s", expected, quoted)
			}
		})
	}
}

func TestConvertErrorOfRemainingLock(t *testing.T) {
	quotedID := "'1; rm -rf ~'"
	if runtime.GOOS == "windows" {
		quotedID = `"1; rm -rf ~"`
	}
	for lockID, expectedArgument := range map[string]string{
		"7":           "7",
		"1; rm -rf ~": quotedID,
	} {
		lockError := fmt.Errorf("locking: %w", &records.LockError{
			Stack:           "shop",
			Info:            records.LockInfo{ID: lockID, Who: "ana"},
			OutlivesProcess: true,
		})

		diags := convertError(lockError)

		expectedDetail := "If that command is no longer running, remove the lock with nemo stack unlock shop " + expectedArgument + " --records RECORDS, where RECORDS is the attribute records of the resource."
		if diags[0].Detail() != expectedDetail {
			t.Errorf("expected the detail %q, got %q", expectedDetail, diags[0].Detail())
		}
	}
}

func TestFormatImportID(t *testing.T) {
	expectedIDs := map[string]string{
		"":                 "shop",
		"./records":        "shop,./records",
		"/Volumes/my disk": "'shop,/Volumes/my disk'",
		"it's; id":         `'shop,it'\''s; id'`,
	}
	if runtime.GOOS == "windows" {
		expectedIDs = map[string]string{
			`D:\records`:  `shop,D:\records`,
			`D:\my disk`:  `"shop,D:\my disk"`,
			`say "hello"`: `"shop,say ""hello"""`,
		}
	}
	for recordsLocation, expected := range expectedIDs {
		importID := formatImportID(nemoStackResourceModel{
			Name:    types.StringValue("shop"),
			Records: types.StringValue(recordsLocation),
		})
		if importID != expected {
			t.Errorf("expected %s, got %s", expected, importID)
		}
	}
}
