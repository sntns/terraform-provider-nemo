package acceptance

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/sntns/terraform-provider-nemo/internal/testutil/daemon"
)

// The resource gives another address: of the same Docker, which is an update, then of
// another one, where the stack is installed after it was uninstalled from the first.
func TestAccStackMove(t *testing.T) {
	stack := helloStack{
		name:         "acc-move",
		orchestrator: "compose",
		targetHost:   getHost(firstDocker),
		greeting:     "hello",
		token:        "first-token",
		attributes:   "remove_volumes_on_destroy = true",
	}
	var containerID string
	sameDocker := stack
	sameDocker.targetHost = "tcp://localhost:" + firstDocker.Port
	otherDocker := stack
	otherDocker.targetHost = getHost(secondDocker)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: newProviderFactories(t),
		CheckDestroy: resource.ComposeTestCheckFunc(
			expectNothing(t, firstDocker, stack.name),
			expectNothing(t, secondDocker, stack.name),
		),
		Steps: []resource.TestStep{
			{
				Config: stack.format(t),
				Check: resource.ComposeTestCheckFunc(
					expectRunning(t, firstDocker, stack),
					rememberContainer(t, firstDocker, stack, &containerID),
				),
			},
			{
				Config:           sameDocker.format(t),
				ConfigPlanChecks: expectUpdate,
				Check:            expectSameContainer(t, firstDocker, stack, &containerID),
			},
			{
				Config: otherDocker.format(t),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("nemo_stack.hello", plancheck.ResourceActionReplace),
					},
				},
				Check: resource.ComposeTestCheckFunc(
					expectNothing(t, firstDocker, stack.name),
					expectRunning(t, secondDocker, stack),
				),
			},
		},
	})
}

// The provider block gives another Docker: the stack is installed there, and stays on the
// first one until somebody goes back to it.
func TestAccStackMoveWithProviderBlock(t *testing.T) {
	stack := helloStack{
		name:         "acc-provider",
		orchestrator: "compose",
		providerHost: getHost(firstDocker),
		greeting:     "hello",
		token:        "first-token",
		attributes:   "remove_volumes_on_destroy = true",
	}
	otherDocker := stack
	otherDocker.providerHost = getHost(secondDocker)

	var containerID string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: newProviderFactories(t),
		CheckDestroy:             expectNothing(t, secondDocker, stack.name),
		Steps: []resource.TestStep{
			{
				Config: stack.format(t),
				Check:  rememberContainer(t, firstDocker, stack, &containerID),
			},
			{
				Config:           otherDocker.format(t),
				ConfigPlanChecks: expectUpdate,
				Check: resource.ComposeTestCheckFunc(
					expectSameContainer(t, firstDocker, stack, &containerID),
					expectRunning(t, secondDocker, stack),
				),
			},
			{
				// nemo still knows what is on the first Docker: nothing runs there again.
				Config:           stack.format(t),
				ConfigPlanChecks: expectUpdate,
				Check:            expectSameContainer(t, firstDocker, stack, &containerID),
			},
			{
				Config: otherDocker.format(t),
			},
		},
	})
}

// The machine no longer exists. The error says how to forget the stack, and this way works.
func TestAccStackOnRemovedDocker(t *testing.T) {
	removedDocker, err := daemon.Start(t.Context(), daemon.Options{
		Images:      []string{busyboxImage},
		AuthorityOf: firstDocker,
	})
	if err != nil {
		t.Fatal(err)
	}
	removeDocker := func() {
		if err := removedDocker.Stop(); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(removeDocker)
	stack := helloStack{
		name:         "acc-removed",
		orchestrator: "compose",
		targetHost:   getHost(removedDocker),
		greeting:     "hello",
		token:        "first-token",
		attributes:   "remove_volumes_on_destroy = true",
	}
	otherDocker := stack
	otherDocker.targetHost = getHost(secondDocker)

	resource.Test(t, resource.TestCase{
		// The block removed has lifecycle since Terraform 1.7 and OpenTofu 1.10.
		TerraformVersionChecks: []tfversion.TerraformVersionCheck{
			tfversion.SkipBelow(tfversion.Version1_10_0),
		},
		ProtoV6ProviderFactories: newProviderFactories(t),
		CheckDestroy:             expectNothing(t, secondDocker, stack.name),
		Steps: []resource.TestStep{
			{
				Config: stack.format(t),
			},
			{
				PreConfig:   removeDocker,
				Config:      otherDocker.format(t),
				ExpectError: regexp.MustCompile(`(?s)the target does not answer.*terraform\s+state\s+rm`),
			},
			{
				Config: stack.forgetStack(),
			},
			{
				Config: otherDocker.format(t),
				Check:  expectRunning(t, secondDocker, stack),
			},
		},
	})
}
