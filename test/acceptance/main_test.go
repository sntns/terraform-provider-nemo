// Package acceptance runs the provider with the Terraform of this machine, or its OpenTofu,
// on real Dockers. make testacc sets TF_ACC, without which no test runs.
package acceptance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/sntns/nemo/pkg/builtins"
	"github.com/sntns/nemo/pkg/engine"

	"github.com/sntns/terraform-provider-nemo/internal/provider"
	"github.com/sntns/terraform-provider-nemo/internal/testutil/daemon"
)

const busyboxImage = "busybox:1.37"

// firstDocker and secondDocker have the same certificate authority. firstDocker is also a
// Swarm of one node.
var firstDocker, secondDocker *daemon.Daemon

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	if os.Getenv(resource.EnvTfAcc) == "" {
		fmt.Printf("these tests start Dockers on this machine, and only run if %s is set: make testacc\n", resource.EnvTfAcc)
		return 0
	}
	home, err := os.MkdirTemp("", "nemo-test-home")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(home) }()
	err = startDockers(context.Background())
	defer stopDockers()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	// Neither the logins nor the records of the person who runs the tests.
	err = errors.Join(
		os.Setenv("DOCKER_CONFIG", filepath.Join(home, ".docker")),
		os.Setenv("NEMO_HOME", filepath.Join(home, ".nemo")),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return m.Run()
}

func startDockers(ctx context.Context) error {
	var err error
	firstDocker, err = daemon.Start(ctx, daemon.Options{Images: []string{busyboxImage}})
	if err != nil {
		return err
	}
	if err := firstDocker.InitSwarm(ctx); err != nil {
		return err
	}
	secondDocker, err = daemon.Start(ctx, daemon.Options{
		Images:      []string{busyboxImage},
		AuthorityOf: firstDocker,
	})
	return err
}

func stopDockers() {
	for _, docker := range []*daemon.Daemon{firstDocker, secondDocker} {
		if docker == nil {
			continue
		}
		if err := docker.Stop(); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
}

// newProviderFactories returns the provider as main.go serves it.
func newProviderFactories(t *testing.T) map[string]func() (tfprotov6.ProviderServer, error) {
	t.Helper()
	nemoEngine, err := engine.New(engine.WithPlugins(builtins.Plugins()))
	if err != nil {
		t.Fatal(err)
	}
	return map[string]func() (tfprotov6.ProviderServer, error){
		"nemo": providerserver.NewProtocol6WithError(provider.New("test", nemoEngine)()),
	}
}

// helloStack is the configuration of a stack with the bundle of testdata/bundles/hello.
type helloStack struct {
	name         string
	orchestrator string
	// providerHost is the host of the provider block, and targetHost that of the resource.
	providerHost string
	targetHost   string
	greeting     string
	token        string
	// attributes are more attributes of the resource.
	attributes string
}

// format returns the text of the configuration. Every host has the TLS files of firstDocker.
func (stack helloStack) format(t *testing.T) string {
	t.Helper()
	bundlePath, err := filepath.Abs("../../testdata/bundles/hello/bundle.json")
	if err != nil {
		t.Fatal(err)
	}
	return stack.formatProvider() + fmt.Sprintf(`
resource "nemo_stack" "hello" {
  name = %q

  target = {
    orchestrator = %q
    %s
  }

  installations = {
    hello = {
      file = %q
      parameters = {
        greeting = %q
      }
    }
  }

  %s
}
`, stack.name, stack.orchestrator, formatHost(stack.targetHost), bundlePath, stack.greeting, stack.attributes)
}

func (stack helloStack) formatProvider() string {
	return fmt.Sprintf(`
provider "nemo" {
  %s

  tls = {
    ca = {
      path = %q
    }
    cert = {
      path = %q
    }
    key = {
      path = %q
    }
  }

  credentials = {
    token = {
      value = %q
    }
  }
}
`,
		formatHost(stack.providerHost),
		filepath.Join(firstDocker.CertificatesPath, "ca.pem"),
		filepath.Join(firstDocker.CertificatesPath, "cert.pem"),
		filepath.Join(firstDocker.CertificatesPath, "key.pem"),
		stack.token,
	)
}

func formatHost(host string) string {
	if host == "" {
		return ""
	}
	return fmt.Sprintf("host = %q", host)
}

// getHost returns the address of a Docker by the IP address of this machine.
func getHost(docker *daemon.Daemon) string {
	return "tcp://127.0.0.1:" + docker.Port
}

// forgetStack is a configuration that takes the stack out of the state, as terraform state
// rm does.
func (stack helloStack) forgetStack() string {
	return stack.formatProvider() + strings.TrimLeft(`
removed {
  from = nemo_stack.hello

  lifecycle {
    destroy = false
  }
}
`, "\n")
}
