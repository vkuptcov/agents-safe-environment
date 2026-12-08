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
	set, _, err := hostmcp.DiscoverAll(hostmcp.Sources{CodexHome: codex, ClineMCPSettings: settings})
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
	set, _, err := hostmcp.DiscoverAll(hostmcp.Sources{ClineMCPSettings: settings})
	require.NoError(t, err)
	require.True(t, set.Empty(), "disabled and stdio Cline servers need no forwarding")
}

func TestDiscoverClineMalformed(t *testing.T) {
	t.Parallel()
	_, _, err := hostmcp.DiscoverAll(hostmcp.Sources{ClineMCPSettings: clineSettings(t, "{")})
	require.ErrorContains(t, err, "parse Cline MCP settings")

	missing := filepath.Join(t.TempDir(), "absent.json")
	set, _, err := hostmcp.DiscoverAll(hostmcp.Sources{ClineMCPSettings: missing})
	require.NoError(t, err)
	require.True(t, set.Empty(), "an absent Cline settings file contributes nothing")
}
