package hostmcp_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
)

// ompDir writes the given files into a fresh OMP agent directory.
func ompDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	return dir
}

func discoverOMP(t *testing.T, files map[string]string) (hostmcp.Set, []string) {
	t.Helper()
	set, warnings, err := hostmcp.DiscoverAll(hostmcp.Sources{OMPAgentDir: ompDir(t, files)})
	require.NoError(t, err)
	return set, warnings
}

func TestDiscoverOMPReadsBothFiles(t *testing.T) {
	t.Parallel()
	set, warnings := discoverOMP(t, map[string]string{
		"mcp.json":  `{"mcpServers":{"a":{"url":"http://127.0.0.1:7001/mcp"}}}`,
		".mcp.json": `{"mcpServers":{"b":{"type":"sse","url":"http://localhost:7002/sse"}}}`,
	})
	require.Empty(t, warnings)
	require.Equal(t, []string{"127.0.0.1:7001", "localhost:7002"}, addresses(set))
	require.Equal(t, []string{"omp:a"}, set.Endpoints[0].Names)
}

func TestDiscoverOMPIgnoresListsInDotMCP(t *testing.T) {
	t.Parallel()
	set, _ := discoverOMP(t, map[string]string{
		".mcp.json": `{"disabledServers":["b"],"mcpServers":{"b":{"url":"http://127.0.0.1:7002/mcp"}}}`,
	})
	require.Equal(t, []string{"127.0.0.1:7002"}, addresses(set))
}

func TestDiscoverOMPEnabledForms(t *testing.T) {
	t.Parallel()
	tests := map[string]bool{
		`true`: true, `false`: false, `"TRUE"`: true, `"1"`: true, `"False"`: false, `"0"`: false,
		`"yes"`: true, `2`: true, `null`: true, `{}`: true,
	}
	for value, active := range tests {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			set, _ := discoverOMP(t, map[string]string{
				"mcp.json": `{"mcpServers":{"s":{"url":"http://127.0.0.1:7001/mcp","enabled":` + value + `}}}`,
			})
			require.Equal(t, active, !set.Empty())
		})
	}
}

func TestDiscoverOMPLists(t *testing.T) {
	t.Parallel()
	const server = `"mcpServers":{"s":{"url":"http://127.0.0.1:7001/mcp","enabled":false}}`
	tests := map[string]struct {
		body   string
		active bool
	}{
		"enabledServers overrides enabled false": {`"enabledServers":["s"],` + server, true},
		"disabledServers skips": {
			`"disabledServers":["s"],"mcpServers":{"s":{"url":"http://127.0.0.1:7001/mcp"}}`, false,
		},
		"disabledServers beats enabledServers": {
			`"disabledServers":["s"],"enabledServers":["s"],` + server, false,
		},
		"disabledServers string is ignored": {
			`"disabledServers":"s","mcpServers":{"s":{"url":"http://127.0.0.1:7001/mcp"}}`, true,
		},
		"enabledServers string is ignored": {`"enabledServers":"s",` + server, false},
		"disabledServers object is ignored": {
			`"disabledServers":{"s":1},"mcpServers":{"s":{"url":"http://127.0.0.1:7001/mcp"}}`, true,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			set, _ := discoverOMP(t, map[string]string{"mcp.json": "{" + test.body + "}"})
			require.Equal(t, test.active, !set.Empty())
		})
	}
}

func TestDiscoverOMPType(t *testing.T) {
	t.Parallel()
	set, _ := discoverOMP(t, map[string]string{"mcp.json": `{"mcpServers":{
		"h":{"type":"http","url":"http://127.0.0.1:7001/mcp"},
		"s":{"type":"sse","url":"http://127.0.0.1:7002/mcp"},
		"n":{"url":"http://127.0.0.1:7003/mcp"},
		"x":{"type":"stdio","url":"http://127.0.0.1:7004/mcp"}
	}}`})
	require.Equal(t, []string{"127.0.0.1:7001", "127.0.0.1:7002", "127.0.0.1:7003"}, addresses(set))
}

func TestDiscoverOMPOddValuesNeverFail(t *testing.T) {
	t.Parallel()
	set, warnings := discoverOMP(t, map[string]string{"mcp.json": `{"mcpServers":{
		"a":"text","b":null,"c":{"url":5,"type":7},"d":{"url":"http://127.0.0.1:7001/mcp","type":7}
	}}`})
	require.Empty(t, warnings)
	require.Equal(t, []string{"127.0.0.1:7001"}, addresses(set))
	set, _ = discoverOMP(t, map[string]string{"mcp.json": `{"mcpServers":[1]}`})
	require.True(t, set.Empty())
}

func TestDiscoverOMPEnvironmentExpansionWarns(t *testing.T) {
	t.Parallel()
	dir := ompDir(t, map[string]string{
		"mcp.json": `{"mcpServers":{"p":{"url":"http://127.0.0.1:${PORT}/mcp"}}}`,
	})
	set, warnings, err := hostmcp.DiscoverAll(hostmcp.Sources{OMPAgentDir: dir})
	require.NoError(t, err)
	require.True(t, set.Empty())
	require.Equal(t, []string{
		`OMP MCP server "p" in ` + filepath.Join(dir, "mcp.json") + ` uses ${...} in its url; not forwarded`,
	}, warnings)
}

func TestDiscoverOMPDeduplicatesWithCodex(t *testing.T) {
	t.Parallel()
	codex := codexHome(t, "[mcp_servers.idea]\nurl = \"http://127.0.0.1:7001/mcp\"\n")
	set, _, err := hostmcp.DiscoverAll(hostmcp.Sources{
		CodexHome: codex,
		OMPAgentDir: ompDir(t, map[string]string{
			"mcp.json": `{"mcpServers":{"idea":{"url":"http://127.0.0.1:7001/mcp"}}}`,
		}),
	})
	require.NoError(t, err)
	require.Equal(t, []string{"127.0.0.1:7001"}, addresses(set))
	require.Equal(t, []string{"codex:idea", "omp:idea"}, set.Endpoints[0].Names)
}

func TestDiscoverOMPFiles(t *testing.T) {
	t.Parallel()
	_, _, err := hostmcp.DiscoverAll(hostmcp.Sources{OMPAgentDir: ompDir(t, map[string]string{"mcp.json": "{"})})
	require.ErrorContains(t, err, "parse OMP MCP configuration")
	set, warnings := discoverOMP(t, nil)
	require.True(t, set.Empty())
	require.Empty(t, warnings)
}

func TestDiscoverOMPNullTypeIsAbsent(t *testing.T) {
	t.Parallel()
	set, _ := discoverOMP(t, map[string]string{
		"mcp.json": `{"mcpServers":{"s":{"type":null,"url":"http://127.0.0.1:7001/mcp"}}}`,
	})
	require.Equal(t, []string{"127.0.0.1:7001"}, addresses(set))
}
