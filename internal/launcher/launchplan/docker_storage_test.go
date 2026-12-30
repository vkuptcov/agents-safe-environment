package launchplan

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

const testHostUID = 1000

func mustResolveStorage(t *testing.T, project gitproject.Project, mode projectenv.DockerStorageMode) DockerStorage {
	t.Helper()
	storage, err := resolveDockerStorage(project, mode, testHostUID)
	require.NoError(t, err)
	return storage
}

func TestDockerStorageVolumeNamesStayBounded(t *testing.T) {
	root := "/repos/" + strings.Repeat("Project", 10)
	project := gitproject.Project{PrimaryRoot: root, WorktreeRoot: root}
	local := mustResolveStorage(t, project, projectenv.DockerStorageWorktree)
	require.Regexp(t, "^agents-safe-docker-worktree-[a-z0-9-]{15}-[0-9a-f]{12}-v2$", local.Volume)
	scoped := mustResolveStorage(t, project, projectenv.DockerStorageProject)
	require.Regexp(t, "^agents-safe-docker-[a-z0-9-]{15}-[0-9a-f]{12}-v2$", scoped.Volume)
}

func TestDockerStorageSelectsVolumeByScope(t *testing.T) {
	primary := gitproject.Project{PrimaryRoot: "/work/api", WorktreeRoot: "/work/api"}
	linked := gitproject.Project{PrimaryRoot: primary.PrimaryRoot, WorktreeRoot: "/work/other", Linked: true}

	// The primary checkout must not mount the volume shared by the entire project.
	local := mustResolveStorage(t, primary, projectenv.DefaultDockerStorage)
	require.Equal(t, "agents-safe-docker-worktree-api-51ccea33ddcf-v2", local.Volume)
	require.Equal(t, primary.WorktreeRoot, local.ProjectRoot)
	other := mustResolveStorage(t, linked, projectenv.DefaultDockerStorage)
	require.Equal(t, "agents-safe-docker-worktree-other-6c52f604a665-v2", other.Volume)
	require.Equal(t, linked.WorktreeRoot, other.ProjectRoot)

	scoped := mustResolveStorage(t, linked, projectenv.DockerStorageProject)
	require.Equal(t, "agents-safe-docker-api-51ccea33ddcf-v2", scoped.Volume)
	require.Equal(t, primary.PrimaryRoot, scoped.ProjectRoot)
	require.Equal(t, scoped, mustResolveStorage(t, primary, projectenv.DockerStorageProject))

	shared := mustResolveStorage(t, linked, projectenv.DockerStorageShared)
	require.Equal(t, "agents-safe-docker-shared-v2", shared.Volume)
	require.Empty(t, shared.ProjectRoot)
	otherUser, err := resolveDockerStorage(gitproject.Project{}, projectenv.DockerStorageShared, testHostUID+1)
	require.NoError(t, err)
	require.Equal(t, shared, otherUser)
}

func TestDockerStorageIsolatesPathsAndUsers(t *testing.T) {
	for _, mode := range []projectenv.DockerStorageMode{projectenv.DockerStorageWorktree, projectenv.DockerStorageProject} {
		t.Run(string(mode), func(t *testing.T) {
			project := gitproject.Project{PrimaryRoot: "/work/api", WorktreeRoot: "/work/api"}
			otherUser, err := resolveDockerStorage(project, mode, testHostUID+1)
			require.NoError(t, err)
			require.NotEqual(t, mustResolveStorage(t, project, mode).Volume, otherUser.Volume)
			for _, paths := range [][2]string{
				{"/work/api", "/clients/api"},
				{"/work/foo.bar", "/work/foo-bar"},
				{"/work/Ä", "/work/Ö"},
				{"/work/very-long-worktree-1", "/work/very-long-worktree-2"},
			} {
				first := gitproject.Project{PrimaryRoot: paths[0], WorktreeRoot: paths[0]}
				second := gitproject.Project{PrimaryRoot: paths[1], WorktreeRoot: paths[1]}
				require.NotEqual(t, mustResolveStorage(t, first, mode).Volume, mustResolveStorage(t, second, mode).Volume)
			}
		})
	}
}

func TestDockerStorageRejectsUnknownScope(t *testing.T) {
	_, err := resolveDockerStorage(gitproject.Project{WorktreeRoot: "/work/api"}, "unknown", testHostUID)
	require.Error(t, err)
}
