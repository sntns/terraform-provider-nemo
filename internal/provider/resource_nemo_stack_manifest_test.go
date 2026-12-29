package provider

import (
	"os"
	"strings"
	"testing"

	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/sntns/nemo/pkg/engine"
	"github.com/sntns/nemo/pkg/manifest"
	"github.com/sntns/nemo/pkg/plan"
)

const manifestConfiguration = `
provider "nemo" {
  host = "tcp://swarm.example.com:2376"
  tls = {
    ca = {
      value = "SECRET-ca"
    }
    cert = {
      path = "cert.pem"
    }
    key = {
      path = "key.pem"
    }
  }
  credentials = {
    vendor-token = {
      value = "SECRET-token"
    }
    of-another-stack = {
      value = "SECRET-other"
    }
    license = {
      env = "SHOP_LICENSE"
    }
  }
  parameters = {
    payment-key = "SECRET-key"
  }
}

resource "nemo_stack" "shop" {
  name    = "shop"
  remote  = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"
  records = "./records"

  target = {
    orchestrator = "swarm"
    volumes = {
      data = {
        driver = "local"
      }
    }
  }

  parameters = {
    region = "eu1"
  }

  timeouts = {
    create = "1h"
  }

  installations = {
    database = {
      version = "16.2.0"
    }
    api = {
      version = "1.4.0"
    }
    vendor = {
      version = "1.0.0"
      parameters = {
        admin-password = "SECRET-password"
        first-password = "SECRET-first"
      }
      credentials = {
        license = {
          env = "SHOP_LICENSE"
        }
      }
    }
    search = {
      external = {
        outputs = {
          url = {
            value_wo = "SECRET-url"
          }
        }
      }
    }
  }
}
`

// The attribute manifest is the whole stack, for nemo stack import. An
// environment variable takes the place of each secret.
func TestStackManifest(t *testing.T) {
	world := newFakeWorld(t)
	world.pushBundle(t, "vendor", "1.0.0", false, map[string]any{
		"definitions": map[string]any{
			"text":   map[string]any{"type": "string"},
			"secret": map[string]any{"type": "string", "writeOnly": true},
		},
		"parameters": map[string]any{
			"admin-password": map[string]any{
				"definition":  "secret",
				"destination": map[string]any{"env": "ADMIN_PASSWORD"},
			},
			"first-password": map[string]any{
				"definition":  "secret",
				"destination": map[string]any{"env": "FIRST_PASSWORD"},
				"applyTo":     []any{"install"},
			},
			"region": map[string]any{
				"definition":  "text",
				"destination": map[string]any{"env": "REGION"},
			},
		},
		"credentials": map[string]any{
			"vendor-token": map[string]any{"env": "VENDOR_TOKEN"},
			"license":      map[string]any{"env": "LICENSE"},
		},
	})
	world.driver.RegisterProgram(formatInstallerImage("vendor", "1.0.0"), succeedInstaller)
	t.Chdir(t.TempDir())
	for _, fileName := range []string{"cert.pem", "key.pem"} {
		if err := os.WriteFile(fileName, []byte("SECRET-pem"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("SHOP_LICENSE", "SECRET-license")

	testresource.UnitTest(t, testresource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: manifestConfiguration,
				Check: func(state *terraform.State) error {
					manifestText := state.RootModule().Resources["nemo_stack.shop"].Primary.Attributes["manifest"]
					world.checkManifestIsApplied(t, manifestText)
					return nil
				},
			},
			{
				Config:   manifestConfiguration,
				PlanOnly: true,
			},
		},
	})
}

const providerInputsConfiguration = `
provider "nemo" {
  installations = {
    vendor = {
      credentials = {
        vendor-token = {
          env = "TOKEN_OF_VENDOR"
        }
      }
      parameters = {
        region = "eu2"
      }
    }
  }
}

resource "nemo_stack" "shop" {
  name    = "shop"
  remote  = "docker://registry.example.com/shop/{{ .Component }}:{{ .Version }}"
  records = "./records"

  target = {
    orchestrator = "swarm"
  }

  credentials = {
    vendor-token = {
      env = "TOKEN_OF_STACK"
    }
  }

  parameters = {
    region = "eu1"
  }

  installations = {
    vendor = {
      version = "1.0.0"
    }
  }
}
`

// The inputs that the provider block gives to one installation win over those of
// the stack, also in the manifest.
func TestStackManifestWithInputsOfOneInstallation(t *testing.T) {
	world := newFakeWorld(t)
	world.pushBundle(t, "vendor", "1.0.0", false, map[string]any{
		"definitions": map[string]any{
			"text": map[string]any{"type": "string"},
		},
		"parameters": map[string]any{
			"region": map[string]any{
				"definition":  "text",
				"destination": map[string]any{"env": "REGION"},
			},
		},
		"credentials": map[string]any{
			"vendor-token": map[string]any{"env": "VENDOR_TOKEN"},
		},
	})
	world.driver.RegisterProgram(formatInstallerImage("vendor", "1.0.0"), succeedInstaller)
	t.Chdir(t.TempDir())
	t.Setenv("TOKEN_OF_STACK", "stack")
	t.Setenv("TOKEN_OF_VENDOR", "vendor")

	testresource.UnitTest(t, testresource.TestCase{
		ProtoV6ProviderFactories: world.newProviderFactories(),
		Steps: []testresource.TestStep{
			{
				Config: providerInputsConfiguration,
				Check: func(state *terraform.State) error {
					manifestText := state.RootModule().Resources["nemo_stack.shop"].Primary.Attributes["manifest"]
					t.Setenv("SHOP_VENDOR_PARAMETERS_REGION", "eu2")
					world.checkUpChangesNothing(t, manifestText)
					return nil
				},
			},
		},
	})
}

// checkManifestIsApplied fails if the manifest has a secret, or if nemo up would
// change something with it.
func (w *fakeWorld) checkManifestIsApplied(t *testing.T, manifestText string) {
	t.Helper()
	if strings.Contains(manifestText, "SECRET") || strings.Contains(manifestText, "of-another-stack") {
		t.Errorf("expected no secret and no unused credential in the manifest, got\n%s", manifestText)
	}
	if err := os.WriteFile("stack.yaml", []byte(manifestText), 0o600); err != nil {
		t.Fatal(err)
	}
	importedManifest, err := manifest.Load("stack.yaml")
	if err != nil {
		t.Fatal(err)
	}

	stack := engine.Stack{Manifest: importedManifest}
	upOptions := engine.UpOptions{Policy: plan.PolicyOnChange}
	_, err = w.engine.PlanUp(t.Context(), stack, upOptions)
	if err == nil || !strings.Contains(err.Error(), "SHOP_TARGET_TLS_CA is not set") {
		t.Errorf("expected an error about the missing variable, got %v", err)
	}
	for name, value := range map[string]string{
		"SHOP_TARGET_TLS_CA":                    "SECRET-ca",
		"SHOP_VENDOR_CREDENTIALS_VENDOR_TOKEN":  "SECRET-token",
		"SHOP_VENDOR_PARAMETERS_ADMIN_PASSWORD": "SECRET-password",
		"SHOP_VENDOR_PARAMETERS_FIRST_PASSWORD": "SECRET-first",
		"SHOP_API_PARAMETERS_PAYMENT_KEY":       "SECRET-key",
	} {
		t.Setenv(name, value)
	}
	w.checkUpChangesNothing(t, manifestText)
}

// checkUpChangesNothing fails if nemo up would change something with this manifest.
func (w *fakeWorld) checkUpChangesNothing(t *testing.T, manifestText string) {
	t.Helper()
	if err := os.WriteFile("stack.yaml", []byte(manifestText), 0o600); err != nil {
		t.Fatal(err)
	}
	importedManifest, err := manifest.Load("stack.yaml")
	if err != nil {
		t.Fatal(err)
	}
	upPlan, err := w.engine.PlanUp(t.Context(), engine.Stack{Manifest: importedManifest}, engine.UpOptions{Policy: plan.PolicyOnChange})
	if err != nil {
		t.Fatal(err)
	}
	if len(upPlan.Nodes)+len(upPlan.Warnings) > 0 || upPlan.Serial == 0 {
		t.Errorf("expected no change from the records of serial %d, got\n%s", upPlan.Serial, upPlan)
	}
}
