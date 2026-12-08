package ompconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// PortCandidate is a host loopback port that OMP configuration names, as `agents-safe init` may propose it for
// [host_ports]. It carries the address and where it came from, never any other value of the source.
type PortCandidate struct {
	// Name is the [host_ports] key: the sanitized provider name or the variable's fixed name, made unique.
	Name string
	// Host is the loopback host the source spelled: localhost, 127.0.0.1, or ::1.
	Host string
	Port int
	// Source is the display path of the file, relative to the home (~/...) or to the worktree.
	Source string
}

// Display paths of the sources. Output never carries the developer's absolute home path.
const (
	agentDirSource    = "~/.omp/agent/"
	worktreeEnvSource = ".env"
)

// ollamaHostDefaultPort is the port OMP adds to an http OLLAMA_HOST that names none.
const ollamaHostDefaultPort = 11434

// endpointVariables are the variables a session's OMP reads an endpoint from, in proposal order, with the
// [host_ports] name each one gets.
var endpointVariables = []struct {
	key  string
	name string
}{
	{"OLLAMA_BASE_URL", "ollama"},
	{"OLLAMA_HOST", "ollama"},
	{"LM_STUDIO_BASE_URL", "lm_studio"},
	{"LLAMA_CPP_BASE_URL", "llama_cpp"},
	{"LITELLM_BASE_URL", "litellm"},
	{"BIFROST_BASE_URL", "bifrost"},
	{"HINDSIGHT_API_URL", "hindsight"},
	{"SEARXNG_ENDPOINT", "searxng"},
	{"ANTHROPIC_BASE_URL", "anthropic"},
	{"OPENAI_BASE_URL", "openai"},
}

// ReadPortCandidates returns the loopback ports a session's OMP would reach through its model providers and
// endpoint variables: providers from <agentDir>/models.yml (or models.yaml) in file order, then the variables from
// <worktreeRoot>/.env and <agentDir>/.env. One port yields one candidate, the first in that order. A source that
// cannot be read or parsed, and a loopback address a [host_ports] entry does not serve, become warnings; every other
// value is ignored silently. It never runs an OMP !command and never expands a variable.
func ReadPortCandidates(agentDir, worktreeRoot string) (candidates []PortCandidate, warnings []string) {
	collector := candidateCollector{ports: map[int]bool{}, names: map[string]bool{}}
	collector.readModels(agentDir)
	collector.readVariables(agentDir, worktreeRoot)
	return collector.candidates, collector.warnings
}

type candidateCollector struct {
	candidates []PortCandidate
	warnings   []string
	ports      map[int]bool
	names      map[string]bool
}

// readModels reads models.yml, or models.yaml only when models.yml does not exist.
func (collector *candidateCollector) readModels(agentDir string) {
	name := "models.yml"
	content, err := os.ReadFile(filepath.Join(agentDir, name))
	if errors.Is(err, fs.ErrNotExist) {
		name = "models.yaml"
		content, err = os.ReadFile(filepath.Join(agentDir, name))
	}
	source := agentDirSource + name
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		collector.warnings = append(collector.warnings, readFailure(source, err))
		return
	}
	var document yaml.Node
	if err := yaml.Unmarshal(content, &document); err != nil {
		// The parser's message can quote the file, so only the file is named.
		collector.warnings = append(collector.warnings, source+" cannot be parsed as YAML; its ports are not proposed")
		return
	}
	if len(document.Content) == 0 {
		return
	}
	providers := mappingValue(document.Content[0], "providers")
	if providers == nil || providers.Kind != yaml.MappingNode {
		return
	}
	// A yaml.Node keeps the providers in file order, which decides who keeps a port named twice.
	for index := 0; index+1 < len(providers.Content); index += 2 {
		name := sanitizeName(providers.Content[index].Value)
		provider := resolveAlias(providers.Content[index+1])
		collector.add(name, stringValue(mappingValue(provider, "baseUrl")), source, false)
		models := mappingValue(provider, "models")
		if models == nil || models.Kind != yaml.SequenceNode {
			continue
		}
		for _, model := range models.Content {
			collector.add(name, stringValue(mappingValue(resolveAlias(model), "baseUrl")), source, false)
		}
	}
}

// readVariables resolves the endpoint variables as OMP does: the worktree .env first, then the agent .env, and the
// first file that sets a key wins. OLLAMA_HOST counts only when OLLAMA_BASE_URL is empty, as in OMP.
func (collector *candidateCollector) readVariables(agentDir, worktreeRoot string) {
	type setting struct{ value, source string }
	settings := map[string]setting{}
	for _, file := range []struct{ path, source string }{
		{filepath.Join(worktreeRoot, ".env"), worktreeEnvSource},
		{filepath.Join(agentDir, ".env"), agentDirSource + ".env"},
	} {
		values, err := ReadDotEnv(file.path)
		if err != nil {
			collector.warnings = append(collector.warnings, readFailure(file.source, err))
			continue
		}
		for _, variable := range endpointVariables {
			if _, taken := settings[variable.key]; taken {
				continue
			}
			if value, found := values[variable.key]; found {
				settings[variable.key] = setting{value: value, source: file.source}
			}
		}
	}
	for _, variable := range endpointVariables {
		current, found := settings[variable.key]
		if !found {
			continue
		}
		ollamaHost := variable.key == "OLLAMA_HOST"
		if ollamaHost && strings.TrimSpace(settings["OLLAMA_BASE_URL"].value) != "" {
			continue
		}
		collector.add(variable.name, current.value, current.source, ollamaHost)
	}
}

// add records one configured address when it is an eligible loopback URL on a port no earlier source named.
func (collector *candidateCollector) add(name, value, source string, ollamaHost bool) {
	if name == "" {
		return
	}
	host, port, ok := parseAddress(value, ollamaHost)
	if !ok {
		return
	}
	switch host {
	case "localhost", "127.0.0.1", "::1":
	default:
		if address := net.ParseIP(host); address != nil && address.IsLoopback() {
			collector.warnings = append(collector.warnings, fmt.Sprintf(
				"%s: %s is a loopback address [host_ports] does not serve; not proposed",
				source, net.JoinHostPort(host, strconv.Itoa(port))))
		}
		return
	}
	if collector.ports[port] {
		return
	}
	collector.ports[port] = true
	unique := UniqueName(name, collector.names)
	collector.names[unique] = true
	collector.candidates = append(collector.candidates,
		PortCandidate{Name: unique, Host: host, Port: port, Source: source})
}

// parseAddress reads the host and port of an http or https URL, defaulting the port by scheme. For OLLAMA_HOST it
// first applies OMP's normalization: a bare host:port or //host gains http://, a bare :port means 127.0.0.1, and
// http without a port means OMP's Ollama port. An OMP !command or a ${VAR} expansion is not an address.
func parseAddress(value string, ollamaHost bool) (host string, port int, ok bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "!") || strings.Contains(value, "$") {
		return "", 0, false
	}
	httpPort := 80
	if ollamaHost {
		httpPort = ollamaHostDefaultPort
		switch {
		case strings.Contains(value, "://"):
		case strings.HasPrefix(value, "//"):
			value = "http:" + value
		case strings.HasPrefix(value, ":"):
			value = "http://127.0.0.1" + value
		default:
			value = "http://" + value
		}
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", 0, false
	}
	host = strings.ToLower(parsed.Hostname())
	switch {
	case host == "":
		return "", 0, false
	case parsed.Port() != "":
		port, err = strconv.Atoi(parsed.Port())
		return host, port, err == nil && port >= 1 && port <= 65535
	case parsed.Scheme == "http":
		return host, httpPort, true
	default:
		return host, 443, true
	}
}

// UniqueName returns name, or name with the first numeric suffix from _2 on that taken does not hold.
func UniqueName(name string, taken map[string]bool) string {
	if !taken[name] {
		return name
	}
	for suffix := 2; ; suffix++ {
		candidate := name + "_" + strconv.Itoa(suffix)
		if !taken[candidate] {
			return candidate
		}
	}
}

// sanitizeName lowercases a provider name and replaces every character outside [a-z0-9_] with _.
func sanitizeName(name string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			return r
		}
		return '_'
	}, strings.ToLower(name))
}

// mappingValue returns the value of key in a YAML mapping, or nil.
func mappingValue(node *yaml.Node, key string) *yaml.Node {
	node = resolveAlias(node)
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return resolveAlias(node.Content[index+1])
		}
	}
	return nil
}

func resolveAlias(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

// stringValue returns a YAML string scalar, or "" for anything else.
func stringValue(node *yaml.Node) string {
	if node == nil || node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
		return ""
	}
	return node.Value
}

// readFailure names the source by its display path and keeps only the cause, which carries no absolute path.
func readFailure(source string, err error) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return fmt.Sprintf("%s cannot be read: %v; its ports are not proposed", source, err)
}
