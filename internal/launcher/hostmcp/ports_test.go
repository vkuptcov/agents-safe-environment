package hostmcp_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
)

func TestPortEndpointListensOnBothLoopbacks(t *testing.T) {
	endpoint := hostmcp.PortEndpoint("ollama", 11434)

	require.Equal(t, "localhost:11434", endpoint.Address())
	require.Equal(t, []string{"127.0.0.1:11434", "[::1]:11434"}, endpoint.Listen())
	require.Equal(t, []string{"host_ports:ollama"}, endpoint.Names)
}

func TestMergeSharesPortWithLocalhostMCPServer(t *testing.T) {
	port := hostmcp.Set{Endpoints: []hostmcp.Endpoint{hostmcp.PortEndpoint("ollama", 11434)}}
	mcp := hostmcp.Set{Endpoints: []hostmcp.Endpoint{{Host: "localhost", Port: 11434, Names: []string{"codex:x"}}}}

	merged, err := hostmcp.Merge(port, mcp)

	require.NoError(t, err)
	require.Len(t, merged.Endpoints, 1, "one destination is one relay endpoint")
	require.Equal(t, []string{"codex:x", "host_ports:ollama"}, merged.Endpoints[0].Names)
}

func TestMergeRejectsPortAgainstLoopbackLiteral(t *testing.T) {
	port := hostmcp.Set{Endpoints: []hostmcp.Endpoint{hostmcp.PortEndpoint("ollama", 11434)}}
	mcp := hostmcp.Set{Endpoints: []hostmcp.Endpoint{{Host: "127.0.0.1", Port: 11434, Names: []string{"codex:x"}}}}

	_, err := hostmcp.Merge(port, mcp)

	var collision *hostmcp.CollisionError
	require.ErrorAs(t, err, &collision)
	require.True(t, strings.HasPrefix(err.Error(), "host endpoints"), "got %q", err.Error())
	require.Contains(t, err.Error(), "host_ports:ollama")
	require.Contains(t, err.Error(), "codex:x")
}

func TestParseLabelRoundTripsPortEndpoints(t *testing.T) {
	set, err := hostmcp.Merge(hostmcp.Set{Endpoints: []hostmcp.Endpoint{
		hostmcp.PortEndpoint("ollama", 11434),
		hostmcp.PortEndpoint("stratallm", 4000),
	}})
	require.NoError(t, err)

	parsed, err := hostmcp.ParseLabel(set.Label())

	require.NoError(t, err)
	require.Len(t, parsed.Endpoints, 2)
	require.Equal(t, "localhost:4000", parsed.Endpoints[0].Address())
	require.Equal(t, "localhost:11434", parsed.Endpoints[1].Address())
}

func TestChannelAvailable(t *testing.T) {
	t.Run("unset runtime directory", func(t *testing.T) {
		err := hostmcp.ChannelAvailable(func(string) (string, bool) { return "", false }, "key", oneEndpoint)
		require.Error(t, err)
		require.Contains(t, err.Error(), "XDG_RUNTIME_DIR")
	})
	t.Run("valid directory creates nothing", func(t *testing.T) {
		dir, lookup := shortRuntimeDir(t)
		require.NoError(t, hostmcp.ChannelAvailable(lookup, "key", oneEndpoint))
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Empty(t, entries, "the pre-check must not create anything under the runtime directory")
	})
	t.Run("over-long runtime path", func(t *testing.T) {
		deep := filepath.Join(os.TempDir(), strings.Repeat("x", 120))
		require.NoError(t, os.MkdirAll(deep, 0o700))
		t.Cleanup(func() { _ = os.RemoveAll(deep) })
		lookup := func(string) (string, bool) { return deep, true }
		err := hostmcp.ChannelAvailable(lookup, "0123456789abcdef01234567", oneEndpoint)
		require.Error(t, err)
		require.Contains(t, err.Error(), "platform limit")
	})
}

func TestMergeRejectsListenersThatDifferOnlyInSpelling(t *testing.T) {
	cases := map[string][2]hostmcp.Endpoint{
		"expanded IPv6 against localhost": {
			hostmcp.PortEndpoint("ollama", 11434),
			{Host: "0:0:0:0:0:0:0:1", Port: 11434, Names: []string{"codex:x"}},
		},
		"expanded IPv6 against the short literal": {
			{Host: "::1", Port: 8080, Names: []string{"codex:x"}},
			{Host: "0:0:0:0:0:0:0:1", Port: 8080, Names: []string{"claude:y"}},
		},
		"IPv4-mapped against IPv4": {
			{Host: "127.0.0.1", Port: 8080, Names: []string{"codex:x"}},
			{Host: "::ffff:127.0.0.1", Port: 8080, Names: []string{"claude:y"}},
		},
	}
	for name, pair := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := hostmcp.Merge(hostmcp.Set{Endpoints: pair[:]})

			var collision *hostmcp.CollisionError
			require.ErrorAs(t, err, &collision)
		})
	}
}
