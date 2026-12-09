package hostmcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ompMCPFiles are the two user-level MCP files OMP reads below its agent directory, in OMP's order: the first file
// that defines a server name owns it. Only the first carries the enable and disable lists.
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
	Command json.RawMessage `json:"command"`
	Enabled json.RawMessage `json:"enabled"`
}

// ompOverrides are the user-level disabledServers and enabledServers lists of mcp.json. They apply to a server
// from either file: the denylist always wins, and the allowlist overrides only an entry's enabled: false.
type ompOverrides struct{ disabled, enabled []string }

func (overrides ompOverrides) active(name string, enabled json.RawMessage) bool {
	return !slices.Contains(overrides.disabled, name) &&
		(ompEnabled(enabled) || slices.Contains(overrides.enabled, name))
}

// discoverOMP reads OMP's user MCP files. Only the trusted host files are read; project-level OMP configuration
// never widens host loopback access. The warnings name entries that are skipped but valid for OMP.
func discoverOMP(agentDir string) (Set, []string, error) {
	if strings.TrimSpace(agentDir) == "" {
		return Set{}, nil, nil
	}
	var overrides ompOverrides
	claimed := map[string]bool{}
	servers := map[string]ompURL{}
	var warnings []string
	for index, name := range ompMCPFiles {
		path := filepath.Join(agentDir, name)
		decoded, err := readOMPFile(path)
		if err != nil {
			return Set{}, nil, err
		}
		if index == 0 {
			overrides = ompOverrides{
				disabled: ompNameList(decoded.DisabledServers),
				enabled:  ompNameList(decoded.EnabledServers),
			}
		}
		warnings = append(warnings, claimOMPServers(path, decoded.MCPServers, overrides, claimed, servers)...)
	}
	set, err := selectServers("omp:", servers, func(entry ompURL) (string, *bool) { return entry.url, nil })
	if err != nil {
		return Set{}, nil, err
	}
	return set, warnings, nil
}

// readOMPFile decodes one OMP MCP file as OMP reads it: a missing, empty, or blank file contributes nothing, and
// valid JSON whose top level is not an object carries no servers and no lists. Only unparsable JSON is an error.
func readOMPFile(path string) (ompFile, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ompFile{}, nil
	}
	if err != nil {
		return ompFile{}, fmt.Errorf("read OMP MCP configuration %q: %w", path, err)
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return ompFile{}, nil
	}
	var decoded ompFile
	target := any(&decoded)
	if data[0] != '{' {
		// Valid JSON of another shape carries no servers and no lists for OMP either; it is only checked here.
		target = new(any)
	}
	if err := json.Unmarshal(data, target); err != nil {
		return ompFile{}, fmt.Errorf("parse OMP MCP configuration %q: %w", path, err)
	}
	return decoded, nil
}

// ompURL is the url of a server that passed OMP's enable and transport rules; empty means not forwarded.
type ompURL struct{ url string }

// claimOMPServers adds one file's eligible servers to servers. A name already claimed by an earlier file is
// skipped: OMP keeps the first definition of a name, even a disabled or stdio one. A server that is not eligible
// keeps an empty url, which selectServers skips silently.
func claimOMPServers(
	path string, raw json.RawMessage, overrides ompOverrides, claimed map[string]bool, servers map[string]ompURL,
) []string {
	var entries map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	slices.Sort(names)

	var warnings []string
	for _, name := range names {
		if claimed[name] {
			continue
		}
		claimed[name] = true
		var server ompServer
		if json.Unmarshal(entries[name], &server) != nil {
			continue
		}
		if !overrides.active(name, server.Enabled) || !ompRemoteTransport(server) {
			continue
		}
		rawURL, _ := ompString(server.URL)
		if strings.Contains(rawURL, "${") {
			// OMP expands environment variables in a url; the launcher does not, so it cannot know the port.
			if ompMayBeLoopback(rawURL) {
				warnings = append(warnings, fmt.Sprintf(
					"OMP MCP server %q in %s uses ${...} in its url; not forwarded", name, path))
			}
			continue
		}
		servers[name] = ompURL{url: rawURL}
	}
	return warnings
}

// ompMayBeLoopback reports whether a url with an unexpanded ${...} could name a loopback host once OMP expands it.
// A url whose known host is not loopback would never be forwarded, so it needs no warning.
func ompMayBeLoopback(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return true
	}
	host := parsed.Hostname()
	return host == "" || strings.Contains(host, "${") || isLoopbackHost(strings.ToLower(host))
}

// ompRemoteTransport follows OMP's transport inference: a present type decides, and only "http" and "sse" are
// remote, while any other value falls back to stdio. Without a type, a command means stdio; otherwise the url, if
// any, is used.
func ompRemoteTransport(server ompServer) bool {
	if ompPresent(server.Type) {
		kind, _ := ompString(server.Type)
		return kind == "http" || kind == "sse"
	}
	return !ompTruthy(server.Command)
}

// ompPresent reports a value that JavaScript's ?? keeps: anything but an absent field or null.
func ompPresent(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// ompTruthy mirrors JavaScript truthiness for a JSON value: absent, null, false, 0, and "" are false.
func ompTruthy(raw json.RawMessage) bool {
	var value any
	if !ompPresent(raw) || json.Unmarshal(raw, &value) != nil {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case float64:
		return typed != 0
	case string:
		return typed != ""
	}
	return true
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
