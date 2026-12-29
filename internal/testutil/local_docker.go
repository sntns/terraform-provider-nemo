// Package testutil has what the acceptance tests need of the Docker of this machine, which
// runs the containers of the tests.
package testutil

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/moby/moby/client"
	"github.com/moby/moby/client/pkg/jsonmessage"

	"github.com/sntns/nemo/pkg/errdefs"
)

// MaxContainerSeconds is how long a container of the tests lives at most. Tests that are
// killed leave it, and it then removes itself.
const MaxContainerSeconds = "1800"

// NewLocalDockerClient returns the client of the Docker of DOCKER_HOST, or of the default
// socket. It has to be on this machine: the tests start containers there, and use ports of
// localhost.
func NewLocalDockerClient() (client.APIClient, error) {
	localClient, err := client.New(client.FromEnv)
	if err != nil {
		return nil, err
	}
	address := localClient.DaemonHost()
	isLocal := strings.HasPrefix(address, "unix://") || strings.HasPrefix(address, "npipe://")
	if !isLocal {
		_ = localClient.Close()
		return nil, fmt.Errorf("the acceptance tests start containers on the Docker of this machine, but DOCKER_HOST is %s: set it to a socket, such as unix:///var/run/docker.sock", address)
	}
	return localClient, nil
}

// PullMissingImage pulls an image if the Docker does not have it.
func PullMissingImage(ctx context.Context, dockerClient client.APIClient, image string) error {
	_, err := dockerClient.ImageInspect(ctx, image)
	if err == nil {
		return nil
	}
	if !errdefs.IsNotFound(err) {
		return err
	}
	pullProgress, err := dockerClient.ImagePull(ctx, image, client.ImagePullOptions{})
	if err != nil {
		return fmt.Errorf("pulling %s: %w", image, err)
	}
	defer func() { _ = pullProgress.Close() }()
	if err := pullProgress.Wait(ctx); err != nil {
		return fmt.Errorf("pulling %s: %w", image, err)
	}
	return nil
}

// CopyImage gives an image of a Docker to another one.
func CopyImage(ctx context.Context, from, to client.APIClient, image string) error {
	savedImage, err := from.ImageSave(ctx, []string{image})
	if err != nil {
		return fmt.Errorf("saving %s: %w", image, err)
	}
	defer func() { _ = savedImage.Close() }()
	loadProgress, err := to.ImageLoad(ctx, savedImage)
	if err != nil {
		return fmt.Errorf("loading %s: %w", image, err)
	}
	defer func() { _ = loadProgress.Close() }()
	// Docker reports a load that fails in its messages.
	if err := jsonmessage.DisplayJSONMessagesStream(loadProgress, io.Discard, 0, false, nil); err != nil {
		return fmt.Errorf("loading %s: %w", image, err)
	}
	return nil
}
