package launcher

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProjectKeyMatchesDesignExample(t *testing.T) {
	t.Parallel()
	key := ProjectKey(1000, "/home/alex/sources/example-project")
	require.Equal(t, "aba8b4ca4ff345d5d0443c0c", key, "project key must match the documented SHA-256 example")
}

func TestProjectKeySeparatesUsersAndWorktrees(t *testing.T) {
	t.Parallel()
	first := ProjectKey(1000, "/project")
	differentUser := ProjectKey(1001, "/project")
	differentProject := ProjectKey(1000, "/project-feature")
	require.NotEqual(t, first, differentUser, "different host UIDs must not share a project key")
	require.NotEqual(t, first, differentProject, "different project roots must not share a project key")
	require.NotEqual(t, differentUser, differentProject, "different UID and project inputs must remain distinct")
}

func TestNewSessionNameUsesProjectKeyChunks(t *testing.T) {
	t.Parallel()
	key := ProjectKey(1000, "/project")
	require.Equal(t, testSessionName, newSessionName("agents-safe-project-", key, 0))
	require.Equal(t, "agents-safe-project-bb0", newSessionName("agents-safe-project-", key, 1))
}
