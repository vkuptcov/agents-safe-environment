package hostmcp_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
)

var oneEndpoint = []hostmcp.Endpoint{hostmcp.PortEndpoint("a", 4000)}

// shortRuntimeDir returns a runtime directory with a short path, owned by the invoking user, so a
// long Go test name cannot push a socket path over the sockaddr_un limit the channel guards.
func shortRuntimeDir(t *testing.T) (string, func(string) (string, bool)) {
	t.Helper()
	dir, err := os.MkdirTemp("", "cs")
	require.NoError(t, err, "runtime dir must be created")
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	lookup := func(name string) (string, bool) {
		if name == "XDG_RUNTIME_DIR" {
			return dir, true
		}
		return "", false
	}
	return dir, lookup
}

func TestNewChannelAllocatesAFreshPrivateGeneration(t *testing.T) {
	runtimeDir, lookup := shortRuntimeDir(t)
	first, err := hostmcp.NewChannel(lookup, "0123456789abcdef01234567", oneEndpoint)
	require.NoError(t, err, "a channel must allocate")
	second, err := hostmcp.NewChannel(lookup, "0123456789abcdef01234567", oneEndpoint)
	require.NoError(t, err, "a second channel must allocate")

	require.NotEqual(t, first.Generation, second.Generation,
		"every session creation gets a fresh generation; a directory is never reused")
	require.Equal(t, first.Parent, second.Parent, "successive sessions for one project share the parent")
	require.DirExists(t, first.Generation, "the generation directory is created before either container")

	info, err := os.Stat(first.Generation)
	require.NoError(t, err, "the generation must be inspectable")
	require.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "the generation is 0700, private to the invoking user")
	require.True(t, strings.HasPrefix(first.Parent, filepath.Join(runtimeDir, "agents-safe")),
		"the channel lives under the runtime directory")
}

func TestNewChannelRequiresAnOwnedRuntimeDir(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		_, err := hostmcp.NewChannel(func(string) (string, bool) { return "", false }, "key", oneEndpoint)
		require.Error(t, err, "an unset XDG_RUNTIME_DIR must fail rather than fall back to a shared directory")
		require.Contains(t, err.Error(), "XDG_RUNTIME_DIR")
	})
	t.Run("foreign owner", func(t *testing.T) {
		// /run is root-owned; a non-root test must be refused a channel there.
		if os.Getuid() == 0 {
			t.Skip("root owns /run")
		}
		lookup := func(string) (string, bool) { return "/run", true }
		_, err := hostmcp.NewChannel(lookup, "key", oneEndpoint)
		require.Error(t, err, "a runtime dir owned by another user must be refused")
		require.Contains(t, err.Error(), "invoking user")
	})
}

// The launcher validates the socket-path budget before any container, because the failure is
// otherwise a confusing bind error at container start.
func TestNewChannelRejectsAnOversizedSocketPath(t *testing.T) {
	deep := filepath.Join(os.TempDir(), strings.Repeat("x", 120))
	require.NoError(t, os.MkdirAll(deep, 0o700), "the deep runtime dir must exist")
	t.Cleanup(func() { _ = os.RemoveAll(deep) })
	lookup := func(name string) (string, bool) {
		if name == "XDG_RUNTIME_DIR" {
			return deep, true
		}
		return "", false
	}
	_, err := hostmcp.NewChannel(lookup, "0123456789abcdef01234567", oneEndpoint)
	require.Error(t, err, "a socket path over 108 bytes must be rejected at preflight")
	require.Contains(t, err.Error(), "platform limit")
}

func TestRelayCommandCarriesGenerationAndEndpointsInOrder(t *testing.T) {
	_, lookup := shortRuntimeDir(t)
	set, err := hostmcp.Discover(codexHome(t, `
[mcp_servers.b]
url = "http://localhost:64342/"

[mcp_servers.a]
url = "http://127.0.0.1:8080/"
`))
	require.NoError(t, err, "the set must resolve")
	channel, err := hostmcp.NewChannel(lookup, "0123456789abcdef01234567", set.Endpoints)
	require.NoError(t, err, "the channel must allocate")

	command := set.RelayCommand(channel, 60*time.Second)
	require.Equal(t, "relay", command[0], "the command selects the relay mode")
	require.Contains(t, command, "--generation", "the command names the generation")
	require.Contains(t, command, channel.SidecarGeneration(), "the generation is the sidecar's view")
	require.Contains(t, command, "--initial-lease-timeout", "the command carries the initial-lease bound")

	// The endpoints follow the set's sorted order, which fixes each socket index.
	endpoints := endpointArgs(command)
	require.Equal(t, []string{"127.0.0.1:8080", "localhost:64342"}, endpoints,
		"endpoints are passed in the sorted order that fixes their socket index")
}

func TestAdoptChannelReadsARecordedGeneration(t *testing.T) {
	adopted, err := hostmcp.AdoptChannel("/run/user/1000/codex-safe/key/g-abc123")
	require.NoError(t, err, "a recorded generation must be adoptable")
	require.Equal(t, "g-abc123", adopted.Name, "the generation name is the base")
	require.Equal(t, "/run/user/1000/codex-safe/key", adopted.Parent, "the parent is the directory above")
	require.Equal(t, "/run/user/1000/codex-safe/key/g-abc123", adopted.Generation, "the generation is preserved")
}

func TestAdoptChannelRejectsARelativePath(t *testing.T) {
	_, err := hostmcp.AdoptChannel("relative/g-abc")
	require.Error(t, err, "a relative recorded generation must be rejected")
}

func endpointArgs(command []string) []string {
	var endpoints []string
	for index, argument := range command {
		if argument == "--endpoint" && index+1 < len(command) {
			endpoints = append(endpoints, command[index+1])
		}
	}
	return endpoints
}

func TestEnsureChannelRecreatesARecordedGeneration(t *testing.T) {
	runtimeDir, lookup := shortRuntimeDir(t)
	generation := filepath.Join(runtimeDir, "agents-safe", "key", "g-abc123")

	channel, err := hostmcp.EnsureChannel(lookup, "key", generation)
	require.NoError(t, err, "a recorded generation under the runtime directory must be recreatable")
	require.Equal(t, generation, channel.Generation)
	require.Equal(t, "g-abc123", channel.Name)
	info, err := os.Stat(generation)
	require.NoError(t, err, "the generation directory must exist again")
	require.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "the recreated generation stays private")

	again, err := hostmcp.EnsureChannel(lookup, "key", generation)
	require.NoError(t, err, "an existing generation is accepted as is")
	require.Equal(t, channel, again)
}

func TestEnsureChannelRejectsAGenerationOutsideTheProjectRuntimeDir(t *testing.T) {
	runtimeDir, lookup := shortRuntimeDir(t)
	for name, generation := range map[string]string{
		"other project": filepath.Join(runtimeDir, "agents-safe", "other", "g-abc123"),
		"outside":       filepath.Join(os.TempDir(), "g-abc123"),
		"relative":      "g-abc123",
	} {
		_, err := hostmcp.EnsureChannel(lookup, "key", generation)
		require.Error(t, err, "%s: a generation outside this project's runtime parent must be refused", name)
		require.NoDirExists(t, generation, "%s: nothing may be created for a refused path", name)
	}
}

// An endpoint socket name is longer than control.sock, so a set with no endpoint must validate the length a
// later growth would add, or the first added port fails after the old relay is already stopped.
func TestChannelAvailableChecksEndpointNameLengthForAnEmptySet(t *testing.T) {
	base, _ := shortRuntimeDir(t)
	rejected := 0
	for length := 1; length <= 100; length++ {
		runtimeDir := filepath.Join(base, strings.Repeat("x", length))
		require.NoError(t, os.Mkdir(runtimeDir, 0o700))
		lookup := func(string) (string, bool) { return runtimeDir, true }
		empty := hostmcp.ChannelAvailable(lookup, "0123456789abcdef01234567", nil)
		withEndpoint := hostmcp.ChannelAvailable(lookup, "0123456789abcdef01234567", oneEndpoint)
		require.Equal(t, withEndpoint != nil, empty != nil, "runtime dir of %d bytes: an empty set must fail exactly "+
			"where one endpoint does", length)
		if empty != nil {
			rejected++
		}
	}
	require.NotZero(t, rejected, "the loop must cross the platform limit")
}
