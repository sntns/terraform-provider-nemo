package acceptance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/sntns/terraform-provider-nemo/internal/testutil/daemon"
)

// convergeTimeout is how long a Docker may take to show what an apply did: a Swarm removes
// the containers of a service after the service.
const convergeTimeout = 30 * time.Second

// expectRunning checks that the service of a stack runs once on a Docker, with this greeting
// and this token, in one network.
func expectRunning(t *testing.T, docker *daemon.Daemon, stack helloStack) resource.TestCheckFunc {
	return waitFor(func() error {
		containerID, err := findRunningContainer(t.Context(), docker, stack.name)
		if err != nil {
			return err
		}
		printed, err := docker.RunCommand(t.Context(), containerID, "sh", "-c", `echo "$GREETING $(cat /run/secrets/token)"`)
		if err != nil {
			return err
		}
		expected := stack.greeting + " " + stack.token
		if strings.TrimSpace(printed) != expected {
			return fmt.Errorf("expected the greeting and the token %q in the container, got %q", expected, printed)
		}
		networks, err := docker.Client.NetworkList(t.Context(), client.NetworkListOptions{Filters: filterByName(stack.name)})
		if err != nil {
			return err
		}
		if len(networks.Items) != 1 {
			return fmt.Errorf("expected one network of %s, got %+v", stack.name, networks.Items)
		}
		return nil
	})
}

// rememberContainer keeps the container of a stack for expectSameContainer.
func rememberContainer(t *testing.T, docker *daemon.Daemon, stack helloStack, containerID *string) resource.TestCheckFunc {
	return waitFor(func() error {
		var err error
		*containerID, err = findRunningContainer(t.Context(), docker, stack.name)
		return err
	})
}

// expectSameContainer checks that nothing created the container of a stack again.
func expectSameContainer(t *testing.T, docker *daemon.Daemon, stack helloStack, containerID *string) resource.TestCheckFunc {
	return waitFor(func() error {
		foundID, err := findRunningContainer(t.Context(), docker, stack.name)
		if err != nil {
			return err
		}
		if foundID != *containerID {
			return fmt.Errorf("expected the container %s of %s, got %s", *containerID, stack.name, foundID)
		}
		return nil
	})
}

func findRunningContainer(ctx context.Context, docker *daemon.Daemon, stackName string) (string, error) {
	containers, err := listContainers(ctx, docker, stackName)
	if err != nil {
		return "", err
	}
	// A Swarm keeps the stopped containers of the former versions of a service.
	running := []container.Summary{}
	for _, summary := range containers {
		if summary.State == container.StateRunning {
			running = append(running, summary)
		}
	}
	if len(running) != 1 {
		return "", fmt.Errorf("expected one running container of %s, got %+v", stackName, containers)
	}
	return running[0].ID, nil
}

// expectNothing checks that a Docker has nothing of a stack but these volumes.
func expectNothing(t *testing.T, docker *daemon.Daemon, stackName string, expectedVolumes ...string) resource.TestCheckFunc {
	ctx := t.Context()
	return waitFor(func() error {
		containers, err := listContainers(ctx, docker, stackName)
		if err != nil {
			return err
		}
		if len(containers) > 0 {
			return fmt.Errorf("expected no container of %s, got %+v", stackName, containers)
		}
		networks, err := docker.Client.NetworkList(ctx, client.NetworkListOptions{Filters: filterByName(stackName)})
		if err != nil {
			return err
		}
		if len(networks.Items) > 0 {
			return fmt.Errorf("expected no network of %s, got %+v", stackName, networks.Items)
		}
		volumes, err := docker.Client.VolumeList(ctx, client.VolumeListOptions{Filters: filterByName(stackName)})
		if err != nil {
			return err
		}
		volumeNames := []string{}
		for _, volume := range volumes.Items {
			volumeNames = append(volumeNames, volume.Name)
		}
		if !slices.Equal(volumeNames, expectedVolumes) {
			return fmt.Errorf("expected the volumes %q of %s, got %q", expectedVolumes, stackName, volumeNames)
		}
		return expectNoSwarmObject(ctx, docker, stackName)
	})
}

// expectNoSwarmObject checks that a Swarm has no service and no secret of a stack.
func expectNoSwarmObject(ctx context.Context, docker *daemon.Daemon, stackName string) error {
	info, err := docker.Client.Info(ctx, client.InfoOptions{})
	if err != nil {
		return err
	}
	if !info.Info.Swarm.ControlAvailable {
		return nil
	}
	services, err := docker.Client.ServiceList(ctx, client.ServiceListOptions{})
	if err != nil {
		return err
	}
	for _, service := range services.Items {
		if strings.HasPrefix(service.Spec.Name, stackName+"_") {
			return fmt.Errorf("expected no service of %s, got %s", stackName, service.Spec.Name)
		}
	}
	secrets, err := docker.Client.SecretList(ctx, client.SecretListOptions{})
	if err != nil {
		return err
	}
	for _, secret := range secrets.Items {
		if strings.HasPrefix(secret.Spec.Name, stackName+"_") {
			return fmt.Errorf("expected no secret of %s, got %s", stackName, secret.Spec.Name)
		}
	}
	return nil
}

// listContainers returns the containers of the services of a stack, without those of the
// installers.
func listContainers(ctx context.Context, docker *daemon.Daemon, stackName string) ([]container.Summary, error) {
	listed, err := docker.Client.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: filterByName(stackName),
	})
	if err != nil {
		return nil, err
	}
	containers := []container.Summary{}
	for _, summary := range listed.Items {
		if strings.HasPrefix(summary.Command, "httpd") {
			containers = append(containers, summary)
		}
	}
	return containers, nil
}

// filterByName finds what has the name of a stack at the start of its own.
func filterByName(stackName string) client.Filters {
	return client.Filters{}.Add("name", "^/?"+stackName+"[-_]")
}

// waitFor repeats a check until it succeeds, or until convergeTimeout.
func waitFor(check func() error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		deadline := time.Now().Add(convergeTimeout)
		for {
			err := check()
			if err == nil {
				return nil
			}
			if errors.Is(err, context.Canceled) || time.Now().After(deadline) {
				return err
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
}
