// Package daemon runs a Docker in a container, for the acceptance tests. They can then use
// any name, and never see what the Docker of this machine has. A TestMain starts it, and
// stops it after the last test:
//
//	testDaemon, err := daemon.Start(ctx, daemon.Options{Images: []string{"busybox:1.37"}})
//	...
//	defer testDaemon.Stop()
package daemon

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/sntns/nemo/pkg/errdefs"

	"github.com/sntns/terraform-provider-nemo/internal/testutil"
)

const (
	dockerImage = "docker:29-dind"

	// certificatesFolder is where this image writes its certificates. It has a folder for
	// the authority, and one for a client.
	certificatesFolder = "/certs"

	// startTimeout does not count the pull of the images.
	startTimeout = 2 * time.Minute
)

// Options is what the tests need of their Docker.
type Options struct {
	// Images are the images that the Docker has. The Docker of this machine pulls those that
	// it does not have, and gives them.
	Images []string
	// AuthorityOf is a Docker whose certificate authority this one uses too, or nil. The
	// TLS files of either then work for both.
	AuthorityOf *Daemon
}

// Daemon is a Docker in a container.
type Daemon struct {
	// Client is a client of this Docker.
	Client client.APIClient
	// Port is the port of 127.0.0.1 where the Docker answers, with TLS.
	Port string
	// CertificatesPath is a folder of this machine, with ca.pem, cert.pem and key.pem.
	CertificatesPath string

	localClient client.APIClient
	containerID string
	// address is that of the container.
	address string
}

// Start starts a Docker, and waits until it answers.
func Start(ctx context.Context, options Options) (*Daemon, error) {
	localClient, err := testutil.NewLocalDockerClient()
	if err != nil {
		return nil, err
	}
	daemon := &Daemon{localClient: localClient}
	if err := daemon.start(ctx, options); err != nil {
		return nil, errors.Join(fmt.Errorf("starting a Docker for the tests: %w", err), daemon.Stop())
	}
	return daemon, nil
}

func (daemon *Daemon) start(ctx context.Context, options Options) error {
	for _, image := range append([]string{dockerImage}, options.Images...) {
		if err := testutil.PullMissingImage(ctx, daemon.localClient, image); err != nil {
			return err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	if err := daemon.runContainer(ctx, options.AuthorityOf); err != nil {
		return err
	}
	if err := daemon.waitUntilReady(ctx); err != nil {
		return err
	}
	for _, image := range options.Images {
		if err := testutil.CopyImage(ctx, daemon.localClient, daemon.Client, image); err != nil {
			return err
		}
	}
	return nil
}

// runContainer starts the container, with TLS, and publishes its API on a port of localhost.
func (daemon *Daemon) runContainer(ctx context.Context, authority *Daemon) error {
	createdContainer, err := daemon.localClient.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:      dockerImage,
			Entrypoint: []string{"timeout", testutil.MaxContainerSeconds, "dockerd-entrypoint.sh"},
			Labels:     map[string]string{"io.nemo.test": "daemon"},
		},
		HostConfig: &container.HostConfig{
			Privileged: true,
			AutoRemove: true,
			PortBindings: network.PortMap{
				network.MustParsePort("2376/tcp"): {{HostIP: netip.MustParseAddr("127.0.0.1")}},
			},
		},
	})
	if err != nil {
		return err
	}
	daemon.containerID = createdContainer.ID
	if authority != nil {
		if err := daemon.copyAuthority(ctx, authority); err != nil {
			return fmt.Errorf("copying the certificate authority: %w", err)
		}
	}
	_, err = daemon.localClient.ContainerStart(ctx, daemon.containerID, client.ContainerStartOptions{})
	return err
}

// copyAuthority gives the authority of another Docker to this one before it starts. It then
// signs its certificates with it, instead of a new one.
func (daemon *Daemon) copyAuthority(ctx context.Context, authority *Daemon) error {
	copied, err := daemon.localClient.CopyFromContainer(ctx, authority.containerID, client.CopyFromContainerOptions{
		SourcePath: certificatesFolder + "/ca",
	})
	if err != nil {
		return err
	}
	defer func() { _ = copied.Content.Close() }()
	_, err = daemon.localClient.CopyToContainer(ctx, daemon.containerID, client.CopyToContainerOptions{
		DestinationPath: certificatesFolder,
		Content:         copied.Content,
	})
	return err
}

// waitUntilReady waits for the certificates, then for the API. The error of a Docker that is
// not ready has what it printed.
func (daemon *Daemon) waitUntilReady(ctx context.Context) error {
	for {
		err := daemon.connect(ctx)
		if err == nil {
			return nil
		}
		if errdefs.IsNotFound(err) && !daemon.exists(ctx) {
			return fmt.Errorf("the Docker ended as soon as it started, and docker run --rm --privileged %s says why", dockerImage)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the Docker does not answer: %w\n%s", err, daemon.readLogs())
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// exists reports whether Docker still has the container, which removes itself when it ends.
func (daemon *Daemon) exists(ctx context.Context) bool {
	_, err := daemon.localClient.ContainerInspect(ctx, daemon.containerID, client.ContainerInspectOptions{})
	return !errdefs.IsNotFound(err)
}

func (daemon *Daemon) connect(ctx context.Context) error {
	inspectedContainer, err := daemon.localClient.ContainerInspect(ctx, daemon.containerID, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	networkSettings := inspectedContainer.Container.NetworkSettings
	publishedPorts := networkSettings.Ports[network.MustParsePort("2376/tcp")]
	if len(publishedPorts) == 0 {
		return errors.New("its port is not published")
	}
	daemon.Port = publishedPorts[0].HostPort
	for _, endpointSettings := range networkSettings.Networks {
		daemon.address = endpointSettings.IPAddress.String()
	}

	if daemon.CertificatesPath == "" {
		daemon.CertificatesPath, err = os.MkdirTemp("", "nemo-test-certificates")
		if err != nil {
			return err
		}
	}
	if err := daemon.copyCertificates(ctx); err != nil {
		return err
	}
	daemonClient, err := client.New(
		client.WithHost("tcp://127.0.0.1:"+daemon.Port),
		client.WithTLSClientConfig(
			filepath.Join(daemon.CertificatesPath, "ca.pem"),
			filepath.Join(daemon.CertificatesPath, "cert.pem"),
			filepath.Join(daemon.CertificatesPath, "key.pem"),
		),
	)
	if err != nil {
		return err
	}
	if _, err := daemonClient.Ping(ctx, client.PingOptions{}); err != nil {
		_ = daemonClient.Close()
		return err
	}
	daemon.Client = daemonClient
	return nil
}

// copyCertificates writes the certificate of a client in CertificatesPath.
func (daemon *Daemon) copyCertificates(ctx context.Context) error {
	for _, fileName := range []string{"ca.pem", "cert.pem", "key.pem"} {
		copied, err := daemon.localClient.CopyFromContainer(ctx, daemon.containerID, client.CopyFromContainerOptions{
			SourcePath: certificatesFolder + "/client/" + fileName,
		})
		if err != nil {
			return err
		}
		content, err := readFirstFile(copied.Content)
		if err != nil {
			return fmt.Errorf("%s: %w", fileName, err)
		}
		if err := os.WriteFile(filepath.Join(daemon.CertificatesPath, fileName), content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// readFirstFile returns the content of the first file of a tar archive, and closes it.
func readFirstFile(archive io.ReadCloser) ([]byte, error) {
	defer func() { _ = archive.Close() }()
	reader := tar.NewReader(archive)
	if _, err := reader.Next(); err != nil {
		return nil, err
	}
	return io.ReadAll(reader)
}

// RunCommand runs a command in a container of this Docker, and returns what it prints.
func (daemon *Daemon) RunCommand(ctx context.Context, containerID string, command ...string) (string, error) {
	createdExec, err := daemon.Client.ExecCreate(ctx, containerID, client.ExecCreateOptions{
		Cmd:          command,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return "", err
	}
	attachedExec, err := daemon.Client.ExecAttach(ctx, createdExec.ID, client.ExecAttachOptions{})
	if err != nil {
		return "", err
	}
	defer attachedExec.Close()
	var printed strings.Builder
	if _, err := stdcopy.StdCopy(&printed, &printed, attachedExec.Reader); err != nil {
		return "", err
	}
	return printed.String(), nil
}

// readLogs returns what the Docker printed, for the error of a Docker that does not start.
func (daemon *Daemon) readLogs() string {
	logs, err := daemon.localClient.ContainerLogs(context.Background(), daemon.containerID, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       "30",
	})
	if err != nil {
		return err.Error()
	}
	defer func() { _ = logs.Close() }()
	var printed strings.Builder
	if _, err := stdcopy.StdCopy(&printed, &printed, logs); err != nil {
		return err.Error()
	}
	return printed.String()
}

// InitSwarm makes the Docker the manager of a new Swarm.
func (daemon *Daemon) InitSwarm(ctx context.Context) error {
	_, err := daemon.Client.SwarmInit(ctx, client.SwarmInitOptions{
		ListenAddr:    "0.0.0.0:2377",
		AdvertiseAddr: daemon.address,
	})
	if err != nil {
		return fmt.Errorf("creating a Swarm: %w", err)
	}
	return nil
}

// Stop removes the Docker, with all that it has. A second call does nothing.
func (daemon *Daemon) Stop() error {
	if daemon.localClient == nil {
		return nil
	}
	var stopErrors []error
	if daemon.Client != nil {
		stopErrors = append(stopErrors, daemon.Client.Close())
	}
	if daemon.containerID != "" {
		_, err := daemon.localClient.ContainerRemove(context.Background(), daemon.containerID, client.ContainerRemoveOptions{
			Force:         true,
			RemoveVolumes: true,
		})
		// AutoRemove may already be removing it.
		if !errdefs.IsNotFound(err) && !errdefs.IsConflict(err) {
			stopErrors = append(stopErrors, err)
		}
	}
	if daemon.CertificatesPath != "" {
		stopErrors = append(stopErrors, os.RemoveAll(daemon.CertificatesPath))
	}
	stopErrors = append(stopErrors, daemon.localClient.Close())
	daemon.localClient = nil
	return errors.Join(stopErrors...)
}
