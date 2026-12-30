package smoke_test

import (
	"os"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
)

// Verify the same data survives checkout changes, a kept restart and outer container replacement.
func TestSysboxDockerStorageSurvivesReplacement(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 for real Sysbox storage checks", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	first := fixture.launcher.startKept(fixture.project.worktree, "bash", "-c",
		`docker pull "$1" && docker volume create storage-proof && docker run --rm -v storage-proof:/proof "$1" sh -c 'echo persisted > /proof/marker'`, "bash", nestedImage)
	first.requireExit(t, "seed persistent Docker storage")
	stopped := fixture.docker.waitForContainerStop()
	storageName := dockerStorageVolumeName(t, stopped)
	requireVolumeMount(t, stopped, storageName, launchplan.DockerDataRoot, true)
	volume, err := fixture.docker.client.VolumeInspect(fixture.docker.ctx, storageName)
	require.NoError(t, err)
	require.Equal(t, "worktree", volume.Labels["agents-safe.docker-storage"])
	require.Equal(t, fixture.project.worktree, volume.Labels["agents-safe.project-path"])
	require.NotContains(t, volume.Labels, "agents-safe.git-branch")
	runInDir(t, fixture.project.worktree, "git", "checkout", "-b", "smoke/restart")
	check := `docker image inspect "$1" >/dev/null && docker run --pull=never --rm -v storage-proof:/proof "$1" cat /proof/marker`
	second := fixture.launcher.start(fixture.project.worktree, "bash", "-c", check, "bash", nestedImage)
	second.requireExit(t, "read Docker storage after kept restart")
	require.Equal(t, "persisted\n", second.stdout.String())
	require.Equal(t, stopped.ID, fixture.docker.inspectContainer().ID)
	fixture.docker.waitForContainerStop()
	require.NoError(t, fixture.docker.client.ContainerRemove(fixture.docker.ctx, stopped.ID, container.RemoveOptions{}))
	runInDir(t, fixture.project.worktree, "git", "checkout", "--detach", "HEAD")
	third := fixture.launcher.start(fixture.project.worktree, "bash", "-c", check, "bash", nestedImage)
	third.requireExit(t, "read Docker storage after outer replacement")
	require.Equal(t, "persisted\n", third.stdout.String())
	replaced := fixture.docker.inspectContainer()
	require.NotEqual(t, stopped.ID, replaced.ID)
	requireVolumeMount(t, replaced, storageName, launchplan.DockerDataRoot, true)
	fixture.docker.waitForContainerRemoval()
}

// The cache tests add a worktree after fixture setup. Inspect both running sessions to register
// their volumes for cleanup and verify that sharing a dependency cache leaves Docker state isolated.
func (docker *dockerHarness) requireSeparateWorktreeStorage(otherWorktree string) {
	docker.t.Helper()
	first := dockerStorageVolumeName(docker.t, docker.inspectContainer())
	defer docker.selectProject(docker.project)
	docker.selectProject(otherWorktree)
	second := dockerStorageVolumeName(docker.t, docker.inspectContainer())
	require.NotEqual(docker.t, first, second, "worktrees must have separate Docker volumes")
}

// dockerStorageVolumeName reports the persistent nested-Docker volume the launcher actually mounted.
func dockerStorageVolumeName(t *testing.T, inspection container.InspectResponse) string {
	t.Helper()
	for _, mount := range inspection.Mounts {
		if mount.Destination == launchplan.DockerDataRoot {
			require.EqualValues(t, "volume", mount.Type)
			return mount.Name
		}
	}
	t.Fatalf("no nested Docker storage volume mounted at %q", launchplan.DockerDataRoot)
	return ""
}
