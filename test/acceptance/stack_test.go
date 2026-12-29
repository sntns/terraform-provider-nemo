package acceptance

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/moby/moby/client"
)

var expectUpdate = resource.ConfigPlanChecks{
	PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction("nemo_stack.hello", plancheck.ResourceActionUpdate),
	},
}

// A destroy leaves the volumes, which have the data of the user.
func TestAccStack(t *testing.T) {
	for _, orchestrator := range []string{"compose", "swarm"} {
		t.Run(orchestrator, func(t *testing.T) {
			stack := helloStack{
				name:         "acc-" + orchestrator,
				orchestrator: orchestrator,
				providerHost: getHost(firstDocker),
				greeting:     "hello",
				token:        "first-token",
			}
			otherGreeting := stack
			otherGreeting.greeting = "bonjour"
			otherToken := otherGreeting
			otherToken.token = "second-token"

			volumeName := stack.name + "_data"
			t.Cleanup(func() {
				ctx := context.WithoutCancel(t.Context())
				_, err := firstDocker.Client.VolumeRemove(ctx, volumeName, client.VolumeRemoveOptions{Force: true})
				if err != nil {
					t.Error(err)
				}
			})
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: newProviderFactories(t),
				CheckDestroy:             expectNothing(t, firstDocker, stack.name, volumeName),
				Steps: []resource.TestStep{
					{
						Config: stack.format(t),
						Check: resource.ComposeTestCheckFunc(
							expectRunning(t, firstDocker, stack),
							resource.TestCheckResourceAttr("nemo_stack.hello", "installed.hello", "0.1.0"),
						),
					},
					{
						Config:           otherGreeting.format(t),
						ConfigPlanChecks: expectUpdate,
						Check:            expectRunning(t, firstDocker, otherGreeting),
					},
					{
						Config:           otherToken.format(t),
						ConfigPlanChecks: expectUpdate,
						Check:            expectRunning(t, firstDocker, otherToken),
					},
				},
			})
		})
	}
}

// Somebody stops the container: the next plan sees it, and the apply starts it again.
func TestAccStackRepair(t *testing.T) {
	stack := helloStack{
		name:         "acc-repair",
		orchestrator: "compose",
		providerHost: getHost(firstDocker),
		greeting:     "hello",
		token:        "first-token",
		attributes:   "remove_volumes_on_destroy = true",
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: newProviderFactories(t),
		CheckDestroy:             expectNothing(t, firstDocker, stack.name),
		Steps: []resource.TestStep{
			{
				Config: stack.format(t),
			},
			{
				PreConfig: func() {
					containers, err := listContainers(t.Context(), firstDocker, stack.name)
					if err != nil {
						t.Fatal(err)
					}
					for _, summary := range containers {
						if _, err := firstDocker.Client.ContainerStop(t.Context(), summary.ID, client.ContainerStopOptions{}); err != nil {
							t.Fatal(err)
						}
					}
				},
				Config:           stack.format(t),
				ConfigPlanChecks: expectUpdate,
				Check:            expectRunning(t, firstDocker, stack),
			},
		},
	})
}

// The network of the stack has the subnet of the configuration, also after a change.
func TestAccStackNetworks(t *testing.T) {
	stack := helloStack{
		name:         "acc-networks",
		orchestrator: "compose",
		providerHost: getHost(firstDocker),
		greeting:     "hello",
		token:        "first-token",
	}
	newSubnet := func(subnet string) helloStack {
		changedStack := stack
		changedStack.attributes = `remove_volumes_on_destroy = true

  networks = {
    default = {
      ipam = {
        config = [
          {
            subnet = "` + subnet + `"
          },
        ]
      }
    }
  }`
		return changedStack
	}
	expectSubnet := func(subnet string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			inspected, err := firstDocker.Client.NetworkInspect(t.Context(), stack.name+"_default", client.NetworkInspectOptions{})
			if err != nil {
				return err
			}
			if len(inspected.Network.Containers) != 1 {
				return fmt.Errorf("expected the container of the stack in its network, got %+v", inspected.Network.Containers)
			}
			for _, pool := range inspected.Network.IPAM.Config {
				if pool.Subnet.String() == subnet {
					return nil
				}
			}
			return fmt.Errorf("expected the subnet %s, got %+v", subnet, inspected.Network.IPAM.Config)
		}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: newProviderFactories(t),
		CheckDestroy:             expectNothing(t, firstDocker, stack.name),
		Steps: []resource.TestStep{
			{
				Config: newSubnet("10.210.0.0/24").format(t),
				Check:  expectSubnet("10.210.0.0/24"),
			},
			{
				Config:           newSubnet("10.211.0.0/24").format(t),
				ConfigPlanChecks: expectUpdate,
				Check: resource.ComposeTestCheckFunc(
					expectSubnet("10.211.0.0/24"),
					expectRunning(t, firstDocker, stack),
				),
			},
		},
	})
}
