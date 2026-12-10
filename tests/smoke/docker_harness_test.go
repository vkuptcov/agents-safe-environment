package smoke_test

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"strconv"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
)

const (
	cleanupTimeout     = 15 * time.Second
	idleRemovalTimeout = 20 * time.Second
)

type containerNames struct {
	sentinel string
	nested   string
	compose  string
}

type dockerHarness struct {
	dockerVolumes map[string]bool
	t             *testing.T
	ctx           context.Context
	cancel        context.CancelFunc
	client        *client.Client
	project       string
	daemonID      string
	names         containerNames
}

func newDockerHarness(t *testing.T, project projectLayout) *dockerHarness {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), smokeTimeout)
	dockerClient, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	require.NoError(t, err, "Moby client must initialize from the Docker environment")
	info, err := dockerClient.Info(ctx)
	require.NoError(t, err, "Moby client must inspect the host Docker daemon")
	volumes := map[string]bool{}
	for _, directory := range []string{project.primary, project.worktree} {
		if _, err := os.Stat(directory); os.IsNotExist(err) {
			continue
		}
		discovered, err := gitproject.Discover(ctx, directory)
		require.NoError(t, err)
		resolved, err := launcher.ResolveProjectConfig(discovered, launcher.HostEnvironment{HomeDir: project.hostHome}, goSmokeImage, launchplan.Overrides{}, nil)
		require.NoError(t, err)
		volumes[resolved.Resolution.Plan.DockerStorage.Volume] = true
	}
	harness := &dockerHarness{
		dockerVolumes: volumes,
		t:             t,
		ctx:           ctx,
		cancel:        cancel,
		client:        dockerClient,
		daemonID:      info.ID,
	}
	harness.selectProject(project.worktree)
	return harness
}

// selectProject aligns smoke resources with the checkout passed to the launcher.
func (docker *dockerHarness) selectProject(project string) {
	docker.project = project
	projectKey := launcher.ProjectKey(os.Getuid(), project)
	docker.names = containerNames{
		sentinel: "codex-safe-host-sentinel-" + projectKey,
		nested:   "codex-safe-nested-" + projectKey,
		compose:  "codex-safe-compose-" + projectKey,
	}
}

func (docker *dockerHarness) close() {
	docker.cancel()
	cleanupContext, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	sessions, _ := docker.listManagedContainers(cleanupContext, docker.project, true)
	for _, session := range sessions {
		_ = docker.client.ContainerRemove(cleanupContext, session.ID, container.RemoveOptions{Force: true})
	}
	_ = docker.client.ContainerRemove(cleanupContext, docker.names.sentinel, container.RemoveOptions{Force: true})
	for name := range docker.dockerVolumes {
		_ = docker.client.VolumeRemove(cleanupContext, name, false)
	}
	_ = docker.client.Close()
}

func (docker *dockerHarness) startSentinel() {
	docker.t.Helper()
	created, err := docker.client.ContainerCreate(docker.ctx, &container.Config{
		Image:      goSmokeImage,
		Entrypoint: []string{"/bin/sleep"},
		Cmd:        []string{"300"},
		Labels:     map[string]string{"agents-safe.smoke": "go"},
	}, nil, nil, nil, docker.names.sentinel)
	require.NoError(docker.t, err, "host sentinel container must be created")
	require.NoError(
		docker.t,
		docker.client.ContainerStart(docker.ctx, created.ID, container.StartOptions{}),
		"host sentinel container must start",
	)
}

func (docker *dockerHarness) inspectContainer() container.InspectResponse {
	docker.t.Helper()
	inspection, err := docker.inspectManagedContainer()
	require.NoError(docker.t, err, "Moby client must inspect the managed session")
	for _, mount := range inspection.Mounts {
		if mount.Type == "volume" && mount.Destination == launchplan.DockerDataRoot {
			docker.dockerVolumes[mount.Name] = true
		}
	}
	return inspection
}

func (docker *dockerHarness) managedContainers() []container.Summary {
	docker.t.Helper()
	items, err := docker.listManagedContainers(docker.ctx, docker.project, false)
	require.NoError(docker.t, err, "Moby client must list active managed containers")
	return items
}

func (docker *dockerHarness) listManagedContainers(ctx context.Context, project string, all bool) ([]container.Summary, error) {
	return docker.client.ContainerList(ctx, container.ListOptions{
		All: all,
		Filters: filters.NewArgs(
			filters.Arg("label", "agents-safe.managed=true"),
			filters.Arg("label", "agents-safe.project-path="+project),
			filters.Arg("label", "agents-safe.host-uid="+strconv.Itoa(os.Getuid())),
		),
	})
}

func (docker *dockerHarness) inspectManagedContainer() (container.InspectResponse, error) {
	sessions, err := docker.listManagedContainers(docker.ctx, docker.project, true)
	if err != nil {
		return container.InspectResponse{}, err
	}
	if len(sessions) != 1 {
		return container.InspectResponse{}, fmt.Errorf("found %d managed sessions for %q", len(sessions), docker.project)
	}
	return docker.client.ContainerInspect(docker.ctx, sessions[0].ID)
}

func (docker *dockerHarness) containersNamed(name string) []container.Summary {
	docker.t.Helper()
	items, err := docker.client.ContainerList(docker.ctx, container.ListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("name", "^"+name+"$")),
	})
	require.NoError(docker.t, err, "Moby client must list containers named %q", name)
	return items
}

// writeContainerFile places one file in the managed container's writable layer. The persistent-restart
// test uses it to plant the daemon runtime state a crashed run leaves behind.
func (docker *dockerHarness) writeContainerFile(target string, contents string) {
	docker.t.Helper()
	archive := &bytes.Buffer{}
	writer := tar.NewWriter(archive)
	require.NoError(docker.t, writer.WriteHeader(&tar.Header{
		Name: path.Base(target),
		Mode: 0o644,
		Size: int64(len(contents)),
	}), "tar header for %q must encode", target)
	_, err := writer.Write([]byte(contents))
	require.NoError(docker.t, err, "tar contents for %q must encode", target)
	require.NoError(docker.t, writer.Close(), "tar archive for %q must close", target)
	inspection := docker.inspectContainer()
	require.NoError(docker.t, docker.client.CopyToContainer(
		docker.ctx, inspection.ID, path.Dir(target), archive, container.CopyToContainerOptions{},
	), "Moby client must write %q into the managed container", target)
}

func (docker *dockerHarness) waitForContainer() {
	docker.t.Helper()
	deadline := time.Now().Add(commandTimeout)
	for time.Now().Before(deadline) {
		if len(docker.managedContainers()) == 1 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	docker.t.Fatal("timed out waiting for the managed container")
}

// waitForContainerStop waits for the managed container to leave the running state while still existing,
// which is the resting state of a persistent session after idle shutdown.
func (docker *dockerHarness) waitForContainerStop() container.InspectResponse {
	docker.t.Helper()
	deadline := time.Now().Add(idleRemovalTimeout)
	for time.Now().Before(deadline) {
		inspection, err := docker.inspectManagedContainer()
		require.NoError(docker.t, err, "a persistent session must still exist while waiting for idle stop")
		if !inspection.State.Running {
			return inspection
		}
		time.Sleep(250 * time.Millisecond)
	}
	docker.t.Fatal("timed out waiting for the persistent session to stop")
	return container.InspectResponse{}
}

func (docker *dockerHarness) waitForContainerRemoval() {
	docker.t.Helper()
	docker.waitForProjectContainerRemoval(docker.project)
}

func (docker *dockerHarness) waitForProjectContainerRemoval(project string) {
	docker.t.Helper()
	deadline := time.Now().Add(idleRemovalTimeout)
	for time.Now().Before(deadline) {
		sessions, err := docker.listManagedContainers(docker.ctx, project, true)
		require.NoError(docker.t, err, "Moby client must list sessions while waiting for idle removal")
		if len(sessions) == 0 {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	docker.t.Fatalf("managed container for %q was not removed after idle timeout", project)
}
