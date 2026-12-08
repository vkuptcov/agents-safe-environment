package launcher

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

func TestReuseHostMCPSkipsReconciliationForForcedFingerprintMismatch(t *testing.T) {
	t.Parallel()
	candidate := t.TempDir()
	attempt := &launchAttempt{
		docker:            testDocker(&fakeCommandRunner{}),
		hostMCP:           hostMCPPlan{set: oneEndpointSet(t), channel: hostmcp.Channel{Generation: candidate}, candidate: true},
		forceExec:         true,
		launchFingerprint: "requested",
	}
	inspection := dockercli.ContainerInspection{}
	inspection.Config.Labels = map[string]string{launchConfigLabel: "running"}
	if err := attempt.reuseHostMCP(context.Background(), inspection); err != nil {
		t.Fatalf("reuseHostMCP() error = %v, want forced as-is reuse", err)
	}
	if attempt.hostMCP.candidate {
		t.Fatal("reuseHostMCP() retained an unused candidate")
	}
	if _, err := os.Stat(candidate); !os.IsNotExist(err) {
		t.Fatalf("candidate stat error = %v, want removed", err)
	}
}

func TestReuseHostMCPAfterWaitWarnsForForcedMismatchWithoutEndpoints(t *testing.T) {
	t.Parallel()
	plan := testPlan()
	containerID := strings.Repeat("b", 64)
	labels := matchingLabels(t, plan, 1000)
	labels[launchConfigLabel] = "running"
	runner := &fakeCommandRunner{outputs: []commandResult{{
		output: inspectionJSON(t, containerID, true, "running", labels),
	}}}
	attempt := attemptWith(runner)
	attempt.forceExec = true
	attempt.launchFingerprint = "requested"
	stderr := new(strings.Builder)
	attempt.docker.Stderr = stderr

	if err := attempt.reuseHostMCPAfterWait(context.Background()); err != nil {
		t.Fatalf("reuseHostMCPAfterWait() error = %v", err)
	}
	warning := stderr.String()
	if !strings.Contains(warning, "--force-exec") ||
		!strings.Contains(warning, "running") ||
		!strings.Contains(warning, "requested") {
		t.Fatalf("warning = %q, want forced mismatch details", warning)
	}
}

func testChannel(t *testing.T) hostmcp.Channel {
	t.Helper()
	return hostmcp.Channel{
		Parent:     "/run/user/1000/agents-safe/key",
		Generation: "/run/user/1000/agents-safe/key/g-abc123",
		Name:       "g-abc123",
	}
}

func oneEndpointSet(t *testing.T) hostmcp.Set {
	t.Helper()
	set, err := hostmcp.Discover(writeCodexHome(t, `
[mcp_servers.idea]
url = "http://127.0.0.1:64342/stream"
`))
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	return set
}

// The sidecar's create request is the security surface this feature adds. Every field here is
// asserted because the sidecar gains the host network namespace and nothing else may slip in.
func TestBuildSidecarRequestIsFullyConfined(t *testing.T) {
	t.Parallel()
	docker := hostLauncher(1000, 1001, "/home/developer", "")
	channel := testChannel(t)
	set := oneEndpointSet(t)

	request := docker.buildSidecarRequest(
		sidecarName("key", channel), "sha256:img", channel, set, "/sources/app",
	)
	args, err := dockercli.BuildCreateArgs(request)
	if err != nil {
		t.Fatalf("BuildCreateArgs() error = %v", err)
	}
	joined := strings.Join(args, " ")

	for _, required := range []string{
		"--network=host",
		"--user 1000:1001",
		"--read-only",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--rm",
	} {
		if !strings.Contains(joined, required) {
			t.Errorf("sidecar args missing %q: %#v", required, args)
		}
	}
	for _, forbidden := range []string{"--runtime", "--privileged", "docker.sock", "--workdir"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("sidecar args contain forbidden %q: %#v", forbidden, args)
		}
	}

	// Exactly one mount: the project runtime parent, so the sidecar can remove its generation.
	if got := strings.Count(joined, "--mount"); got != 1 {
		t.Fatalf("sidecar must receive exactly one mount, got %d: %#v", got, args)
	}
	if !strings.Contains(joined, "source="+channel.Parent+",target="+hostmcp.SidecarTarget) {
		t.Errorf("the sidecar's only mount must be the runtime parent: %#v", args)
	}

	// A role marker distinct from agents-safe.managed, which stays reserved for session containers.
	assertLabel(t, args, hostMCPSidecarLabel, "true")
	if strings.Contains(joined, managedLabel+"=true") {
		t.Error("the sidecar must not carry agents-safe.managed=true")
	}
	assertLabel(t, args, hostMCPImageLabel, "sha256:img")
	assertLabel(t, args, hostMCPLabel, set.Label())

	// The command selects relay through the image entrypoint.
	if args[len(args)-len(set.RelayCommand(channel, sidecarInitialLeaseTimeout))] != "relay" {
		t.Errorf("the sidecar command must begin with relay: %#v", args)
	}
}

func TestSidecarNameEmbedsTheGeneration(t *testing.T) {
	t.Parallel()
	channel := testChannel(t)
	name := sidecarName("projkey", channel)
	if name != "agents-safe-mcp-projkey-g-abc123" {
		t.Fatalf("sidecar name = %q", name)
	}
	// Two attempts with different generations compute different sidecar names, so both creates
	// succeed and the session container name stays the sole arbiter.
	other := sidecarName("projkey", hostmcp.Channel{Name: "g-different"})
	if name == other {
		t.Fatal("distinct generations must yield distinct sidecar names")
	}
}

func TestBuildCreateRequestOmitsHostMCPForAnEmptySet(t *testing.T) {
	t.Parallel()
	request, err := hostLauncher(1000, 1001, "/home/developer", "").buildCreateRequest(
		testPlan(), "image", "agents-safe-aba8b4ca4ff345d5d0443c0c", hostMCPPlan{}, "fingerprint", false,
	)
	if err != nil {
		t.Fatalf("buildCreateRequest() error = %v", err)
	}
	for _, environment := range request.Environment {
		if environment.Key == hostMCPEnv {
			t.Fatalf("an empty set must add no %s environment variable", hostMCPEnv)
		}
	}
	for _, mount := range request.Mounts {
		if mount.Target == hostmcp.SessionTarget {
			t.Fatal("an empty set must add no host MCP mount")
		}
	}
	// The diagnostic label records `absent` for a session that forwards nothing.
	assertLabel := func(want string) {
		for _, label := range request.Labels {
			if label.Key == hostMCPLabel && label.Value == want {
				return
			}
		}
		t.Fatalf("expected %s=%s", hostMCPLabel, want)
	}
	assertLabel(hostmcp.AbsentLabel)
}

func TestBuildCreateRequestAddsHostMCPForANonEmptySet(t *testing.T) {
	t.Parallel()
	set := oneEndpointSet(t)
	forwarding := hostMCPPlan{set: set, channel: testChannel(t), cold: &coldDecision{withChannel: true}, candidate: true}
	request, err := hostLauncher(1000, 1001, "/home/developer", "").buildCreateRequest(
		testPlan(), "image", "agents-safe-aba8b4ca4ff345d5d0443c0c", forwarding, "fingerprint", false,
	)
	if err != nil {
		t.Fatalf("buildCreateRequest() error = %v", err)
	}

	var env string
	for _, environment := range request.Environment {
		if environment.Key == hostMCPEnv {
			env = environment.Value
		}
	}
	if env != hostmcp.SessionTarget {
		t.Fatalf("%s must carry the container channel directory, got %q", hostMCPEnv, env)
	}
	mounted := false
	for _, mount := range request.Mounts {
		if mount.Source == forwarding.channel.Generation && mount.Target == hostmcp.SessionTarget {
			mounted = true
		}
	}
	if !mounted {
		t.Fatal("a non-empty set must mount the generation directory at the session target")
	}
	// The channel label is recorded so a reusing launcher can adopt it.
	found := false
	for _, label := range request.Labels {
		if label.Key == hostMCPChannelLabel && label.Value == forwarding.channel.Generation {
			found = true
		}
	}
	if !found {
		t.Fatalf("the channel label must record %q", forwarding.channel.Generation)
	}
}

// planHostMCP with --no-host-ports must not read config.toml at all: a malformed one that would fail
// discovery is proof the read never happened.
func TestPlanHostMCPWithNoHostMCPPerformsNoConfigRead(t *testing.T) {
	t.Parallel()
	codexHome := writeCodexHome(t, "this is not valid TOML [[[")
	attempt := &launchAttempt{
		docker:      hostLauncher(1000, 1000, "/home/developer", ""),
		plan:        testPlanWithHostMCP(codexHome),
		projectKey:  "key",
		noHostPorts: true,
	}
	if err := attempt.planHostMCP(); err != nil {
		t.Fatalf("--no-host-ports must skip discovery entirely, but got %v", err)
	}
	if !attempt.hostMCP.set.Empty() {
		t.Fatal("--no-host-ports must resolve an empty set")
	}
}

// Without the flag, the same malformed config.toml must fail the launch, proving the flag is what
// suppressed the read above rather than discovery silently ignoring the file.
func TestPlanHostMCPWithoutFlagReadsConfig(t *testing.T) {
	t.Parallel()
	codexHome := writeCodexHome(t, "this is not valid TOML [[[")
	attempt := &launchAttempt{
		docker:     hostLauncher(1000, 1000, "/home/developer", ""),
		plan:       testPlanWithHostMCP(codexHome),
		projectKey: "key",
	}
	if err := attempt.planHostMCP(); err == nil {
		t.Fatal("a malformed config.toml must fail discovery when the flag is absent")
	}
}

func TestPlanHostMCPDefersChannelAllocationUntilAfterFingerprint(t *testing.T) {
	validCodexHome := writeCodexHome(t, `
[mcp_servers.idea]
url = "http://127.0.0.1:64342/stream"
`)
	attempt := &launchAttempt{
		docker:     hostLauncher(1000, 1000, "/home/developer", ""),
		plan:       testPlanWithHostMCP(validCodexHome),
		projectKey: "key",
	}
	if err := attempt.planHostMCP(); err != nil {
		t.Fatalf("planHostMCP() error = %v", err)
	}
	if attempt.hostMCP.set.Empty() || attempt.hostMCP.candidate || attempt.hostMCP.channel.Generation != "" {
		t.Fatalf("host MCP plan = %#v, want endpoints without a candidate channel", attempt.hostMCP)
	}
}

func testPlanWithHostMCP(codexHome string) launchplan.Plan {
	plan := testPlan()
	for index := range plan.Provenance {
		if plan.Provenance[index].Mount.Target == "/home/developer/.codex" {
			plan.Provenance[index].Mount.Source = codexHome
			plan.Mounts[index].Source = codexHome
		}
	}
	plan.HostMCPChannel = true
	return plan
}

func writeCodexHome(t *testing.T, config string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return dir
}

func TestClineMCPSourceThroughAbsorbedBind(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	settings := filepath.Join(home, ".cline", "data", "settings")
	if err := os.MkdirAll(settings, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(settings, "cline_mcp_settings.json"),
		[]byte(`{"mcpServers":{"idea":{"url":"http://127.0.0.1:64342/stream"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The cline_state role was absorbed into an explicit bind of the whole home directory.
	plan := testPlanWithHostMCP(writeCodexHome(t, ""))
	homeBind := launchplan.BindMount{Source: home, Target: "/home/developer"}
	plan.Mounts = append(plan.Mounts, homeBind)
	plan.Provenance = append(plan.Provenance, launchplan.MountProvenance{
		Mount: homeBind, Roles: []projectenv.MountRole{projectenv.RoleAdditional, projectenv.RoleClineState},
	})
	attempt := &launchAttempt{docker: hostLauncher(1000, 1000, "/home/developer", ""), plan: plan, projectKey: "key"}
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if got := attempt.hostMCP.set.Label(); got != "127.0.0.1:64342" {
		t.Fatalf("MCP set = %q, want the Cline endpoint read through the absorbed bind", got)
	}
}

func TestHostMCPSourcesTranslatesRolesThroughCarryingBind(t *testing.T) {
	t.Parallel()
	const hostHome = "/home/dev"
	ancestor := launchplan.BindMount{Source: "/data/agents", Target: "/data/agents"}
	tests := []struct {
		name       string
		provenance []launchplan.MountProvenance
		check      func(hostmcp.Sources) (got, want string)
	}{
		{
			name: "codex_home direct",
			provenance: []launchplan.MountProvenance{{
				Mount: launchplan.BindMount{Source: "/data/agents/codex", Target: "/home/dev/.codex"},
				Roles: []projectenv.MountRole{projectenv.RoleCodexHome},
			}},
			check: func(s hostmcp.Sources) (string, string) { return s.CodexHome, "/data/agents/codex" },
		},
		{
			name: "codex_home absorbed by ancestor",
			provenance: []launchplan.MountProvenance{{
				Mount: launchplan.BindMount{Source: "/data/agents", Target: "/home/dev"},
				Roles: []projectenv.MountRole{projectenv.RoleCodexHome},
			}},
			check: func(s hostmcp.Sources) (string, string) { return s.CodexHome, "/data/agents/.codex" },
		},
		{
			name: "claude_config direct",
			provenance: []launchplan.MountProvenance{{
				Mount: launchplan.BindMount{Source: "/data/claude.json", Target: "/home/dev/.claude.json"},
				Roles: []projectenv.MountRole{projectenv.RoleClaudeConfig},
			}},
			check: func(s hostmcp.Sources) (string, string) { return s.ClaudeConfigFile, "/data/claude.json" },
		},
		{
			name: "claude_config absorbed by ancestor",
			provenance: []launchplan.MountProvenance{{
				Mount: ancestor,
				Roles: []projectenv.MountRole{projectenv.RoleClaudeConfig},
			}},
			check: func(s hostmcp.Sources) (string, string) { return s.ClaudeConfigFile, "" },
		},
		{
			name: "claude_config absorbed by home bind",
			provenance: []launchplan.MountProvenance{{
				Mount: launchplan.BindMount{Source: "/data/agents", Target: "/home/dev"},
				Roles: []projectenv.MountRole{projectenv.RoleClaudeConfig},
			}},
			check: func(s hostmcp.Sources) (string, string) { return s.ClaudeConfigFile, "/data/agents/.claude.json" },
		},
		{
			name: "claude_home direct",
			provenance: []launchplan.MountProvenance{{
				Mount: launchplan.BindMount{Source: "/data/claude", Target: "/home/dev/.claude"},
				Roles: []projectenv.MountRole{projectenv.RoleClaudeHome},
			}},
			check: func(s hostmcp.Sources) (string, string) { return s.ClaudeConfigFile, "/data/claude/.claude.json" },
		},
		{
			name: "claude_home absorbed by ancestor",
			provenance: []launchplan.MountProvenance{{
				Mount: launchplan.BindMount{Source: "/data/agents", Target: "/home/dev"},
				Roles: []projectenv.MountRole{projectenv.RoleClaudeHome},
			}},
			check: func(s hostmcp.Sources) (string, string) {
				return s.ClaudeConfigFile, "/data/agents/.claude/.claude.json"
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			docker := testDocker(&fakeCommandRunner{})
			docker.HostHome = hostHome
			attempt := &launchAttempt{docker: docker, plan: launchplan.Plan{Provenance: test.provenance}}
			if got, want := test.check(HostMCPSources(attempt.plan, hostHome)); got != want {
				t.Fatalf("source = %q, want %q", got, want)
			}
		})
	}
}

// A join that adopted a channel leaves its generation in the plan. A cold retry that then decides on no channel
// must not mount it: the request follows the cold decision, not the stale channel.
func TestBuildCreateRequestIgnoresAdoptedChannelWithoutColdDecision(t *testing.T) {
	t.Parallel()
	forwarding := hostMCPPlan{channel: testChannel(t)}
	request, err := hostLauncher(1000, 1001, "/home/developer", "").buildCreateRequest(
		testPlan(), "image", "agents-safe-aba8b4ca4ff345d5d0443c0c", forwarding, "fingerprint", false,
	)
	if err != nil {
		t.Fatalf("buildCreateRequest() error = %v", err)
	}
	for _, environment := range request.Environment {
		if environment.Key == hostMCPEnv {
			t.Fatalf("a session without a channel decision must add no %s", hostMCPEnv)
		}
	}
	for _, mount := range request.Mounts {
		if mount.Target == hostmcp.SessionTarget {
			t.Fatalf("mounts = %v, want no channel mount", request.Mounts)
		}
	}
	if got := sessionHostMCPLabel(forwarding); got != hostmcp.AbsentLabel {
		t.Fatalf("label = %q, want %q", got, hostmcp.AbsentLabel)
	}
}

func TestHostMCPSourcesLocatesOMPAgentDir(t *testing.T) {
	t.Parallel()
	plan := launchplan.Plan{Provenance: []launchplan.MountProvenance{{
		Mount: launchplan.BindMount{Source: "/data/omp/agent", Target: "/home/dev/.omp/agent"},
		Roles: []projectenv.MountRole{projectenv.RoleOMPState},
	}}}
	if got, want := HostMCPSources(plan, "/home/dev").OMPAgentDir, "/data/omp/agent"; got != want {
		t.Fatalf("OMPAgentDir = %q, want %q", got, want)
	}
	if got := HostMCPSources(launchplan.Plan{}, "/home/dev").OMPAgentDir; got != "" {
		t.Fatalf("OMPAgentDir without the role = %q, want empty", got)
	}
}

// An OMP url with ${...} is valid OMP input: it is reported on stderr and never fails the launch.
func TestPlanHostMCPPrintsOMPWarnings(t *testing.T) {
	t.Parallel()
	agentDir := t.TempDir()
	config := `{"mcpServers":{"p":{"url":"http://127.0.0.1:${PORT}/mcp"}}}`
	if err := os.WriteFile(filepath.Join(agentDir, "mcp.json"), []byte(config), 0o600); err != nil {
		t.Fatalf("write mcp.json: %v", err)
	}
	plan := testPlan()
	plan.Provenance = append(plan.Provenance, launchplan.MountProvenance{
		Mount: launchplan.BindMount{Source: agentDir, Target: "/home/developer/.omp/agent"},
		Roles: []projectenv.MountRole{projectenv.RoleOMPState},
	})
	plan.HostMCPChannel = true
	attempt := &launchAttempt{docker: hostLauncher(1000, 1000, "/home/developer", ""), plan: plan, projectKey: "key"}
	stderr := new(strings.Builder)
	attempt.docker.Stderr = stderr
	if err := attempt.planHostMCP(); err != nil {
		t.Fatalf("planHostMCP() error = %v", err)
	}
	want := "warning: OMP MCP server \"p\" in " + filepath.Join(agentDir, "mcp.json") +
		" uses ${...} in its url; not forwarded\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}
