package hostmcp_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
)

func clineSettings(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cline_mcp_settings.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600), "test Cline settings must be written")
	return path
}

func TestDiscoverAllIncludesCline(t *testing.T) {
	t.Parallel()
	settings := clineSettings(t, `{"mcpServers":{
		"idea":{"type":"streamableHttp","url":"http://127.0.0.1:64342/stream"},
		"docs":{"url":"https://developers.example.com/mcp"}
	}}`)
	codex := codexHome(t, "[mcp_servers.idea]\nurl = \"http://127.0.0.1:64342/stream\"\n")
	set, err := hostmcp.DiscoverAll(hostmcp.Sources{CodexHome: codex, ClineMCPSettings: settings})
	require.NoError(t, err)
	require.Equal(t, []string{"127.0.0.1:64342"}, addresses(set))
	require.Equal(t, []string{"cline:idea", "codex:idea"}, set.Endpoints[0].Names)
}

func TestDiscoverClineDisabledAndStdio(t *testing.T) {
	t.Parallel()
	settings := clineSettings(t, `{"mcpServers":{
		"off":{"url":"http://127.0.0.1:7001/mcp","disabled":true},
		"stdio":{"command":"npx","args":["server"]}
	}}`)
	set, err := hostmcp.DiscoverAll(hostmcp.Sources{ClineMCPSettings: settings})
	require.NoError(t, err)
	require.True(t, set.Empty(), "disabled and stdio Cline servers need no forwarding")
}

func TestDiscoverClineMalformed(t *testing.T) {
	t.Parallel()
	_, err := hostmcp.DiscoverAll(hostmcp.Sources{ClineMCPSettings: clineSettings(t, "{")})
	require.ErrorContains(t, err, "parse Cline MCP settings")

	missing := filepath.Join(t.TempDir(), "absent.json")
	set, err := hostmcp.DiscoverAll(hostmcp.Sources{ClineMCPSettings: missing})
	require.NoError(t, err)
	require.True(t, set.Empty(), "an absent Cline settings file contributes nothing")
}

func TestOllamaEndpoint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		url      string
		selected bool
		address  string
		err      string
	}{
		{url: "http://127.0.0.1:11434", selected: true, address: "127.0.0.1:11434"},
		{url: "http://localhost:11434/v1", selected: true, address: "localhost:11434"},
		{url: "http://[::1]:11434", selected: true, address: "[::1]:11434"},
		{url: "http://localhost", selected: true, address: "localhost:80"},
		{url: "http://192.168.1.10:11434"},
		{url: "http://127.0.0.1:70000", err: "invalid port"},
	}
	for _, test := range tests {
		t.Run(test.url, func(t *testing.T) {
			t.Parallel()
			endpoint, selected, err := hostmcp.OllamaEndpoint(test.url)
			if test.err != "" {
				require.ErrorContains(t, err, test.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.selected, selected)
			if selected {
				require.Equal(t, test.address, endpoint.Address())
				require.Equal(t, []string{hostmcp.OllamaName}, endpoint.Names)
			}
		})
	}
}

func TestMergeOllamaCollision(t *testing.T) {
	t.Parallel()
	codex := codexHome(t, "[mcp_servers.local]\nurl = \"http://127.0.0.1:11434/mcp\"\n")
	mcp, err := hostmcp.DiscoverAll(hostmcp.Sources{CodexHome: codex})
	require.NoError(t, err)

	same, _, err := hostmcp.OllamaEndpoint("http://127.0.0.1:11434")
	require.NoError(t, err)
	merged, err := hostmcp.Merge(mcp, hostmcp.Set{Endpoints: []hostmcp.Endpoint{same}})
	require.NoError(t, err)
	require.Equal(t, []string{"127.0.0.1:11434"}, addresses(merged), "an identical destination is shared")

	localhost, _, err := hostmcp.OllamaEndpoint("http://localhost:11434")
	require.NoError(t, err)
	_, err = hostmcp.Merge(mcp, hostmcp.Set{Endpoints: []hostmcp.Endpoint{localhost}})
	var collision *hostmcp.CollisionError
	require.ErrorAs(t, err, &collision, "localhost needs the 127.0.0.1 listener the MCP endpoint holds")
}
