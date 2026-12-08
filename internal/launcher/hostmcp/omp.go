package hostmcp

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// ompMCPFiles are the two user-level MCP files OMP reads below its agent directory. Only the first carries the
// enable and disable lists.
var ompMCPFiles = []string{"mcp.json", ".mcp.json"}

// ompFile is a lenient decode of one OMP MCP file. Every field stays raw: valid JSON of an unexpected shape must
// never fail a launch, because OMP itself tolerates it. Only unparsable JSON is an error.
type ompFile struct {
	MCPServers      json.RawMessage `json:"mcpServers"`
	DisabledServers json.RawMessage `json:"disabledServers"`
	EnabledServers  json.RawMessage `json:"enabledServers"`
}

// ompServer is a lenient decode of one mcpServers entry.
type ompServer struct {
	URL     json.RawMessage `json:"url"`
	Type    json.RawMessage `json:"type"`
	Enabled json.RawMessage `json:"enabled"`
}

// discoverOMP reads OMP's user MCP files. Only the trusted host files are read; project-level OMP configuration
// never widens host loopback access. The warnings name entries that are skipped but valid for OMP.
func discoverOMP(agentDir string) (Set, []string, error) {
	if strings.TrimSpace(agentDir) == "" {
		return Set{}, nil, nil
	}
	var sets []Set
	var warnings []string
	for _, name := range ompMCPFiles {
		path := filepath.Join(agentDir, name)
		var decoded ompFile
		found, err := readOptionalJSON(path, "OMP MCP configuration", &decoded)
		if err != nil {
			return Set{}, nil, err
		}
		if !found {
			continue
		}
		var disabled, enabledOverride []string
		if name == ompMCPFiles[0] {
			disabled, enabledOverride = ompNameList(decoded.DisabledServers), ompNameList(decoded.EnabledServers)
		}
		servers, fileWarnings := ompActiveServers(path, decoded.MCPServers, disabled, enabledOverride)
		set, err := selectServers("omp:", servers, func(entry ompURL) (string, *bool) { return entry.url, nil })
		if err != nil {
			return Set{}, nil, err
		}
		sets = append(sets, set)
		warnings = append(warnings, fileWarnings...)
	}
	return Union(sets...), warnings, nil
}

// ompURL is the url of a server that passed OMP's enable and type rules; empty means not forwarded.
type ompURL struct{ url string }

// ompActiveServers applies OMP's enable rule and type rule to one file's servers. A server that is not eligible
// keeps an empty url, which selectServers skips silently.
func ompActiveServers(
	path string, raw json.RawMessage, disabled, enabledOverride []string,
) (map[string]ompURL, []string) {
	var entries map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil, nil
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	slices.Sort(names)

	servers := make(map[string]ompURL, len(names))
	var warnings []string
	for _, name := range names {
		var server ompServer
		if json.Unmarshal(entries[name], &server) != nil {
			continue
		}
		if slices.Contains(disabled, name) ||
			(!ompEnabled(server.Enabled) && !slices.Contains(enabledOverride, name)) {
			continue
		}
		if kind, isString := ompString(server.Type); isString && kind != "" && kind != "http" && kind != "sse" {
			continue
		}
		rawURL, _ := ompString(server.URL)
		if strings.Contains(rawURL, "${") {
			// OMP expands environment variables in a url; the launcher does not, so it cannot know the port.
			warnings = append(warnings, fmt.Sprintf(
				"OMP MCP server %q in %s uses ${...} in its url; not forwarded", name, path))
			continue
		}
		servers[name] = ompURL{url: rawURL}
	}
	return servers, warnings
}

// ompEnabled follows OMP's forms for enabled: a boolean, or the strings true, 1, false, 0 without regard to case.
// Anything else, including an absent value, leaves the server enabled.
func ompEnabled(raw json.RawMessage) bool {
	// A pointer, because JSON null decodes into a bool without error and would read as false.
	var flag *bool
	if json.Unmarshal(raw, &flag) == nil && flag != nil {
		return *flag
	}
	if text, isString := ompString(raw); isString {
		switch strings.ToLower(text) {
		case "false", "0":
			return false
		}
	}
	return true
}

func ompString(raw json.RawMessage) (string, bool) {
	var text string
	return text, json.Unmarshal(raw, &text) == nil
}

// ompNameList reads a list of server names and ignores any other shape, as OMP does.
func ompNameList(raw json.RawMessage) []string {
	var items []any
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	names := make([]string, 0, len(items))
	for _, item := range items {
		if name, isString := item.(string); isString {
			names = append(names, name)
		}
	}
	return names
}
