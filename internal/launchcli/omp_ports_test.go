package launchcli

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/ompconfig"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

const modelsSource = "~/.omp/agent/models.yml"

// ompPortsFixture is a host with OMP state, a worktree, and a usable runtime directory, so a proposal passes every
// launch check unless a test breaks one.
type ompPortsFixture struct {
	home       string
	agentDir   string
	root       string
	runtimeDir string
	input      OMPPortInput
}

func newOMPPortsFixture(t *testing.T) *ompPortsFixture {
	t.Helper()
	base := t.TempDir()
	fixture := &ompPortsFixture{
		home:     filepath.Join(base, "home"),
		agentDir: filepath.Join(base, "home", ".omp", "agent"),
		root:     filepath.Join(base, "project"),
	}
	gitDir := filepath.Join(fixture.root, ".git")
	for _, dir := range []string{fixture.agentDir, gitDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The socket-path limit leaves little room for the runtime directory, so it gets a short name of its own.
	runtimeDir, err := os.MkdirTemp("", "asrt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	fixture.runtimeDir = runtimeDir
	host := launcher.HostEnvironment{HomeDir: fixture.home, OMPAgentDir: fixture.agentDir}
	project := gitproject.Project{
		Branch:       "main",
		RequestedDir: fixture.root, WorktreeRoot: fixture.root, PrimaryRoot: fixture.root, CommonGitDir: gitDir,
	}
	defaults, err := launcher.DefaultProjectConfig(project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	fixture.input = OMPPortInput{
		Project: project, Host: host, Defaults: defaults, Config: defaults,
		LookupEnv: func(name string) (string, bool) {
			if name == "XDG_RUNTIME_DIR" {
				return runtimeDir, true
			}
			return "", false
		},
	}
	return fixture
}

func (fixture *ompPortsFixture) write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (fixture *ompPortsFixture) models(t *testing.T, providers map[string]string) {
	t.Helper()
	var content strings.Builder
	content.WriteString("providers:\n")
	for _, name := range slices.Sorted(maps.Keys(providers)) {
		fmt.Fprintf(&content, "  %s:\n    baseUrl: %s\n", name, providers[name])
	}
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), content.String())
}

// mcp writes OMP's user MCP file with one server per URL, a trusted source a launch reads.
func (fixture *ompPortsFixture) mcp(t *testing.T, urls ...string) {
	t.Helper()
	servers := make([]string, 0, len(urls))
	for index, url := range urls {
		servers = append(servers, fmt.Sprintf(`"s%d": {"url": %q}`, index, url))
	}
	fixture.write(t, filepath.Join(fixture.agentDir, "mcp.json"),
		`{"mcpServers": {`+strings.Join(servers, ", ")+`}}`)
}

func (fixture *ompPortsFixture) propose(t *testing.T) OMPPortProposal {
	t.Helper()
	proposal, err := ProposeOMPHostPorts(fixture.input)
	if err != nil {
		t.Fatalf("ProposeOMPHostPorts() error = %v", err)
	}
	return proposal
}

func TestProposeAddsProviderPortToBuiltin(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.models(t, map[string]string{"strata": "http://127.0.0.1:47831/v1"})
	proposal := fixture.propose(t)
	want := OMPPortProposal{
		Section: map[string]int{"ollama": 11434, "strata": 47831},
		Added:   []ompconfig.PortCandidate{{Name: "strata", Host: "127.0.0.1", Port: 47831, Source: modelsSource}},
	}
	if !reflect.DeepEqual(proposal, want) {
		t.Fatalf("proposal = %#v, want %#v", proposal, want)
	}
}

func TestProposeNothingWithoutCandidates(t *testing.T) {
	t.Parallel()
	proposal := newOMPPortsFixture(t).propose(t)
	if !reflect.DeepEqual(proposal, OMPPortProposal{}) {
		t.Fatalf("proposal = %#v, want empty", proposal)
	}
}

func TestProposeSkipsPortsAlreadyEffective(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.models(t, map[string]string{"strata": "http://localhost:47831/v1"})
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"), "OLLAMA_HOST=127.0.0.1\n")
	fixture.input.Config.HostPorts = map[string]int{"ollama": 11434, "model": 47831}
	if proposal := fixture.propose(t); !reflect.DeepEqual(proposal, OMPPortProposal{}) {
		t.Fatalf("explicit section: proposal = %#v, want empty", proposal)
	}

	builtin := newOMPPortsFixture(t)
	builtin.write(t, filepath.Join(builtin.agentDir, ".env"), "OLLAMA_HOST=localhost\n")
	if proposal := builtin.propose(t); !reflect.DeepEqual(proposal, OMPPortProposal{}) {
		t.Fatalf("built-in port: proposal = %#v, want empty", proposal)
	}
}

func TestProposeKeepsExplicitEntries(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.models(t, map[string]string{"strata": "http://localhost:47831/v1"})
	fixture.input.Config.HostPorts = map[string]int{"web": 8080}
	proposal := fixture.propose(t)
	if want := map[string]int{"web": 8080, "strata": 47831}; !reflect.DeepEqual(proposal.Section, want) {
		t.Fatalf("section = %#v, want %#v", proposal.Section, want)
	}
}

// TestProposeSuffixesTakenNamesOnce: a name already taken, by an effective entry or an earlier candidate, gets the
// next free numeric suffix, counted once across both.
func TestProposeSuffixesTakenNamesOnce(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), `providers:
  ollama:
    baseUrl: http://localhost:8002
  Ollama:
    baseUrl: http://localhost:8003
  strata:
    baseUrl: http://localhost:47831/v1
    models:
      - baseUrl: http://localhost:47832/v1
`)
	proposal := fixture.propose(t)
	want := map[string]int{"ollama": 11434, "ollama_2": 8002, "ollama_3": 8003, "strata": 47831, "strata_2": 47832}
	if !reflect.DeepEqual(proposal.Section, want) {
		t.Fatalf("section = %#v, want %#v", proposal.Section, want)
	}
	var added []string
	for _, candidate := range proposal.Added {
		added = append(added, candidate.Name)
	}
	if wantAdded := []string{"ollama_2", "ollama_3", "strata", "strata_2"}; !reflect.DeepEqual(added, wantAdded) {
		t.Fatalf("added names = %v, want %v", added, wantAdded)
	}
}

// TestProposeSilentWhenOMPStateIsUnavailable: an explicit omp_state entry on a host whose OMP state is unusable
// resolves to an error, and a host without OMP state has nothing to hide, so init says nothing.
func TestProposeSilentWhenOMPStateIsUnavailable(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	const cause = "host OMP keeps its data in the XDG layout (/xdg/omp exists)"
	host := launcher.HostEnvironment{HomeDir: fixture.home, OMPStateUnavailable: cause}
	defaults, err := launcher.DefaultProjectConfig(fixture.input.Project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	fixture.input.Host, fixture.input.Defaults = host, defaults
	if proposal := fixture.propose(t); !reflect.DeepEqual(proposal, OMPPortProposal{}) {
		t.Fatalf("proposal = %#v, want silence", proposal)
	}
}

func TestProposeCandidateSpellingsAgainstLocalhostMCP(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.mcp(t, "http://localhost:9001/mcp", "http://localhost:9002/mcp", "http://localhost:9003/mcp")
	fixture.models(t, map[string]string{
		"a": "http://localhost:9001/v1",
		"b": "http://127.0.0.1:9002/v1",
		"c": "http://[::1]:9003/v1",
	})
	proposal := fixture.propose(t)
	want := map[string]int{"ollama": 11434, "a": 9001, "b": 9002, "c": 9003}
	if !reflect.DeepEqual(proposal.Section, want) || len(proposal.Warnings) != 0 {
		t.Fatalf("section = %#v, warnings = %#v; want %#v", proposal.Section, proposal.Warnings, want)
	}
}

// TestProposedEntriesMergeAndGrowWithLocalhostMCP checks the proposal against the launch's own rules: a cold launch
// merges each localhost:P entry with the MCP endpoint at localhost:P, and a live session created before that MCP
// endpoint existed admits the entry, which the MCP endpoint alone could not do.
func TestProposedEntriesMergeAndGrowWithLocalhostMCP(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.mcp(t, "http://localhost:9001/mcp", "http://localhost:9002/mcp", "http://localhost:9003/mcp")
	fixture.models(t, map[string]string{
		"a": "http://localhost:9001/v1",
		"b": "http://127.0.0.1:9002/v1",
		"c": "http://[::1]:9003/v1",
	})
	proposal := fixture.propose(t)
	mcp, _, err := hostmcp.DiscoverAll(hostmcp.Sources{OMPAgentDir: fixture.agentDir})
	if err != nil {
		t.Fatal(err)
	}
	var growable hostmcp.Set
	for name, port := range proposal.Section {
		growable.Endpoints = append(growable.Endpoints, hostmcp.PortEndpoint(name, port))
	}
	if _, err := hostmcp.Merge(mcp, growable); err != nil {
		t.Fatalf("cold launch Merge() error = %v", err)
	}
	growth, err := hostmcp.PlanGrowth(hostmcp.Set{}, mcp, growable, false)
	if err != nil {
		t.Fatalf("PlanGrowth() error = %v", err)
	}
	var added []string
	for _, endpoint := range growth.Added {
		added = append(added, endpoint.Address())
	}
	slices.Sort(added)
	want := []string{"localhost:11434", "localhost:9001", "localhost:9002", "localhost:9003"}
	if !reflect.DeepEqual(added, want) {
		t.Fatalf("growth added = %v, want %v", added, want)
	}
}

func TestProposeCandidateSameLiteralAsMCP(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.mcp(t, "http://127.0.0.1:9001/mcp", "http://[::1]:9002/mcp")
	fixture.models(t, map[string]string{"a": "http://127.0.0.1:9001/v1", "b": "http://[::1]:9002/v1"})
	if proposal := fixture.propose(t); !reflect.DeepEqual(proposal, OMPPortProposal{}) {
		t.Fatalf("proposal = %#v, want a silent skip", proposal)
	}
}

func TestProposeCandidateDifferentLiteralFromMCP(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.mcp(t, "http://127.0.0.1:9001/mcp", "http://127.0.0.1:9002/mcp")
	fixture.models(t, map[string]string{"a": "http://localhost:9001/v1", "b": "http://[::1]:9002/v1"})
	proposal := fixture.propose(t)
	want := []string{
		"OMP port a (localhost:9001 in " + modelsSource + ") collides with MCP endpoint 127.0.0.1:9001; not proposed",
		"OMP port b ([::1]:9002 in " + modelsSource + ") collides with MCP endpoint 127.0.0.1:9002; not proposed",
	}
	if proposal.Section != nil || !reflect.DeepEqual(proposal.Warnings, want) {
		t.Fatalf("section = %#v, warnings = %#v; want none and %#v", proposal.Section, proposal.Warnings, want)
	}
}

func TestProposeLeavesShadowedBuiltinOut(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.mcp(t, "http://127.0.0.1:11434/mcp")
	fixture.models(t, map[string]string{"strata": "http://localhost:47831/v1"})
	proposal := fixture.propose(t)
	if want := map[string]int{"strata": 47831}; !reflect.DeepEqual(proposal.Section, want) {
		t.Fatalf("section = %#v, want %#v", proposal.Section, want)
	}
}

// TestProposeNoOMPState: OMP state exists on the host but this configuration does not mount it, so a session's OMP
// would not read these files. Every OMP source is unreadable, so any read would surface as a warning.
func TestProposeNoOMPState(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.models(t, map[string]string{"strata": "http://localhost:47831/v1"})
	fixture.write(t, filepath.Join(fixture.root, ".env"), "OPENAI_BASE_URL=http://localhost:5001/v1\n")
	for _, path := range []string{filepath.Join(fixture.agentDir, "models.yml"), filepath.Join(fixture.root, ".env")} {
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
	}
	fixture.input.Config.Common.Mounts = slices.DeleteFunc(slices.Clone(fixture.input.Config.Common.Mounts),
		func(mount projectenv.MountConfig) bool { return mount.Role == projectenv.RoleOMPState })
	proposal := fixture.propose(t)
	if !reflect.DeepEqual(proposal, OMPPortProposal{}) {
		t.Fatalf("proposal = %#v, want silence", proposal)
	}
}

// TestProposeSilentWhenForwardingIsOff: the developer turned forwarding off, so a port OMP names is not news.
func TestProposeSilentWhenForwardingIsOff(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(*ompPortsFixture)
	}{
		{"no host ports", func(fixture *ompPortsFixture) { fixture.input.Config.Common.NoHostPorts = true }},
		{"channel role omitted", func(fixture *ompPortsFixture) {
			fixture.input.Config.Common.Mounts = slices.DeleteFunc(slices.Clone(fixture.input.Config.Common.Mounts),
				func(mount projectenv.MountConfig) bool { return mount.Role == projectenv.RoleHostMCPChannel })
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			fixture := newOMPPortsFixture(t)
			fixture.models(t, map[string]string{"strata": "http://localhost:47831/v1"})
			test.change(fixture)
			if proposal := fixture.propose(t); !reflect.DeepEqual(proposal, OMPPortProposal{}) {
				t.Fatalf("proposal = %#v, want silence", proposal)
			}
		})
	}
}

// TestProposeSkipNamesReasonWhenItHidesAPort: every reason the developer did not choose is reported when OMP names a
// port the worktree does not forward, without the candidate warnings.
func TestProposeSkipNamesReasonWhenItHidesAPort(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(*testing.T, *ompPortsFixture)
		reason string
	}{
		{"no channel in this terminal", func(_ *testing.T, fixture *ompPortsFixture) {
			fixture.input.LookupEnv = func(string) (string, bool) { return "", false }
		}, "XDG_RUNTIME_DIR"},
		{"unreadable MCP source", func(t *testing.T, fixture *ompPortsFixture) {
			fixture.write(t, filepath.Join(fixture.agentDir, "mcp.json"), "{not json")
		}, "~/.omp/agent/mcp.json"},
		{"colliding explicit entry", func(t *testing.T, fixture *ompPortsFixture) {
			fixture.mcp(t, "http://127.0.0.1:9001/mcp")
			fixture.input.Config.HostPorts = map[string]int{"web": 9001}
		}, "[host_ports]"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			fixture := newOMPPortsFixture(t)
			fixture.models(t, map[string]string{"strata": "http://localhost:47831/v1", "bad": "http://localhost:99999/v1"})
			test.change(t, fixture)
			proposal := fixture.propose(t)
			if !strings.Contains(proposal.Skipped, test.reason) || proposal.Section != nil ||
				proposal.Added != nil || proposal.Warnings != nil {
				t.Fatalf("proposal = %#v, want a skip naming %q", proposal, test.reason)
			}
			if strings.Contains(proposal.Skipped, fixture.home) {
				t.Fatalf("skipped = %q carries the absolute home path", proposal.Skipped)
			}
		})
	}
}

// TestProposeSkipHidesNothing: a skip is silent when OMP names no port, or only ports the worktree already forwards.
func TestProposeSkipHidesNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		models map[string]string
	}{
		{"no OMP candidates", nil},
		{"candidate already effective", map[string]string{"ollama": "http://localhost:11434/v1"}},
	}
	for _, test := range tests {
		for _, broken := range []string{"unreadable MCP source", "no channel in this terminal"} {
			t.Run(test.name+"/"+broken, func(t *testing.T) {
				t.Parallel()
				fixture := newOMPPortsFixture(t)
				if test.models != nil {
					fixture.models(t, test.models)
				}
				if broken == "unreadable MCP source" {
					fixture.write(t, filepath.Join(fixture.agentDir, "mcp.json"), "{not json")
				} else {
					fixture.input.LookupEnv = func(string) (string, bool) { return "", false }
				}
				if proposal := fixture.propose(t); !reflect.DeepEqual(proposal, OMPPortProposal{}) {
					t.Fatalf("proposal = %#v, want silence", proposal)
				}
			})
		}
	}
}

func TestProposeNotesSectionFromCommon(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.models(t, map[string]string{"strata": "http://localhost:47831/v1"})
	fixture.write(t, filepath.Join(fixture.root, projectenv.Directory, projectenv.CommonConfigName),
		"[host_ports]\nweb = 8080\n")
	config, _, err := projectenv.LoadLayers(fixture.root, fixture.input.Defaults)
	if err != nil {
		t.Fatal(err)
	}
	fixture.input.Config = config
	proposal := fixture.propose(t)
	if want := map[string]int{"web": 8080, "strata": 47831}; !reflect.DeepEqual(proposal.Section, want) ||
		!proposal.FromCommon {
		t.Fatalf("proposal = %#v, want section %#v from common.toml", proposal, want)
	}
}

func TestProposeWarnsAboutUnparsableModels(t *testing.T) {
	t.Parallel()
	fixture := newOMPPortsFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), "providers: [unclosed\n")
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"), "LITELLM_BASE_URL=http://localhost:4000\n")
	proposal := fixture.propose(t)
	if want := map[string]int{"ollama": 11434, "litellm": 4000}; !reflect.DeepEqual(proposal.Section, want) {
		t.Fatalf("section = %#v, want %#v", proposal.Section, want)
	}
	if len(proposal.Warnings) != 1 || !strings.HasPrefix(proposal.Warnings[0], modelsSource+" ") {
		t.Fatalf("warnings = %#v, want one naming %s", proposal.Warnings, modelsSource)
	}
}

func TestProposeOutputCarriesNoSecretOrHomePath(t *testing.T) {
	t.Parallel()
	const secret = "sk-very-secret-value"
	fixture := newOMPPortsFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), `providers:
  strata:
    baseUrl: http://user:`+secret+`@localhost:47831/v1?key=`+secret+`
    apiKey: `+secret+`
    headers:
      Authorization: Bearer `+secret+`
  odd:
    baseUrl: http://127.0.0.2:47833/v1
`)
	fixture.write(t, filepath.Join(fixture.root, ".env"), "OPENAI_API_KEY="+secret+"\nOPENAI_BASE_URL=x://\n")
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"), "OLLAMA_HOST=localhost:11500\nAPI="+secret+"\n")
	fixture.write(t, filepath.Join(fixture.agentDir, "mcp.json"),
		`{"mcpServers": {"m": {"url": "http://127.0.0.1:47831/mcp", "headers": {"Authorization": "`+secret+`"}}}}`)
	proposal := fixture.propose(t)
	if len(proposal.Added) != 1 || len(proposal.Warnings) != 2 {
		t.Fatalf("proposal = %#v, want one added port and two warnings", proposal)
	}
	output := fmt.Sprintf("%#v", proposal)
	if strings.Contains(output, secret) || strings.Contains(output, fixture.home) {
		t.Fatalf("proposal carries a secret or the home path: %s", output)
	}
}
