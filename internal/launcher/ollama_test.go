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

const testOllamaURL = "http://127.0.0.1:11434"

func ollamaAttempt(t *testing.T, plan launchplan.Plan) *launchAttempt {
	t.Helper()
	return &launchAttempt{
		docker:     hostLauncher(1000, 1000, "/home/developer", ""),
		plan:       plan,
		projectKey: "key",
		ollamaURL:  testOllamaURL,
	}
}

func TestOllamaForwardCreatesRelayWithoutMCP(t *testing.T) {
	t.Parallel()
	attempt := ollamaAttempt(t, testPlanWithHostMCP(writeCodexHome(t, "")))
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if got := attempt.hostMCP.set.Label(); got != "127.0.0.1:11434" {
		t.Fatalf("relay set = %q, want the Ollama endpoint", got)
	}
	if !attempt.hostMCP.mcp.Empty() || attempt.hostMCP.ollama != "127.0.0.1:11434" {
		t.Fatalf("plan = %#v, want no MCP endpoints and the Ollama address", attempt.hostMCP)
	}
	request, err := attempt.docker.buildCreateRequest(
		attempt.plan, "image", "agents-safe-aba8b4ca4ff345d5d0443c0c",
		hostMCPPlan{mcp: attempt.hostMCP.mcp, set: attempt.hostMCP.set, ollama: attempt.hostMCP.ollama,
			channel: testChannel(t)},
		"fingerprint", false,
	)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{}
	for _, label := range request.Labels {
		labels[label.Key] = label.Value
	}
	if labels[ollamaLabel] != "127.0.0.1:11434" || labels[hostMCPLabel] != "127.0.0.1:11434" {
		t.Fatalf("labels = %#v, want Ollama recorded in both the relay and Ollama labels", labels)
	}
}

func TestOllamaNonLoopbackURLForwardsNothing(t *testing.T) {
	t.Parallel()
	attempt := ollamaAttempt(t, testPlanWithHostMCP(writeCodexHome(t, "")))
	attempt.ollamaURL = "http://192.168.1.10:11434"
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if !attempt.hostMCP.set.Empty() || attempt.hostMCP.ollama != "" {
		t.Fatalf("plan = %#v, want nothing forwarded", attempt.hostMCP)
	}
}

func TestNoHostMCPStillForwardsOllama(t *testing.T) {
	t.Parallel()
	attempt := ollamaAttempt(t, testPlanWithHostMCP(writeCodexHome(t, "this is not valid TOML [[[")))
	attempt.noHostMCP = true
	if err := attempt.planHostMCP(); err != nil {
		t.Fatalf("--no-host-mcp must skip product MCP config, got %v", err)
	}
	if attempt.hostMCP.set.Label() != "127.0.0.1:11434" {
		t.Fatalf("relay set = %q, want Ollama despite --no-host-mcp", attempt.hostMCP.set.Label())
	}
}

func TestOllamaWithoutChannelRoleWarnsAndForwardsNothing(t *testing.T) {
	t.Parallel()
	attempt := ollamaAttempt(t, testPlan())
	stderr := new(strings.Builder)
	attempt.docker.Stderr = stderr
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if !attempt.hostMCP.set.Empty() || !strings.Contains(stderr.String(), "Ollama forwarding is disabled") {
		t.Fatalf("plan = %#v, stderr = %q", attempt.hostMCP, stderr.String())
	}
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
	if got := attempt.hostMCP.mcp.Label(); got != "127.0.0.1:64342" {
		t.Fatalf("MCP set = %q, want the Cline endpoint read through the absorbed bind", got)
	}
}

func TestFingerprintIgnoresOllama(t *testing.T) {
	t.Parallel()
	plan := testPlan()
	without, err := creationFingerprint(plan, "image", false, false, false, hostmcp.Set{})
	if err != nil {
		t.Fatal(err)
	}
	attempt := ollamaAttempt(t, testPlanWithHostMCP(writeCodexHome(t, "")))
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	with, err := creationFingerprint(plan, "image", false, false, false, attempt.hostMCP.mcp)
	if err != nil {
		t.Fatal(err)
	}
	if with != without {
		t.Fatal("the Ollama forward must not change the creation fingerprint hash")
	}
}

func ollamaInspection(fingerprint, ollama string) dockercli.ContainerInspection {
	inspection := dockercli.ContainerInspection{ID: strings.Repeat("a", 64)}
	inspection.State.Running = true
	inspection.Config.Labels = map[string]string{launchConfigLabel: fingerprint}
	if ollama != "" {
		inspection.Config.Labels[ollamaLabel] = ollama
	}
	return inspection
}

func TestReuseContainerWithOllamaWhenNotRequested(t *testing.T) {
	t.Parallel()
	attempt := &launchAttempt{launchFingerprint: "same"}
	if err := attempt.validateRunningFingerprint(ollamaInspection("same", "127.0.0.1:11434")); err != nil {
		t.Fatalf("a container with an unused forward must be reusable: %v", err)
	}
}

func TestRejectReuseWithoutOllamaWhenRequested(t *testing.T) {
	t.Parallel()
	attempt := &launchAttempt{launchFingerprint: "same", hostMCP: hostMCPPlan{ollama: "127.0.0.1:11434"}}
	for _, recorded := range []string{"", hostmcp.AbsentLabel, "localhost:11434"} {
		err := attempt.validateRunningFingerprint(ollamaInspection("same", recorded))
		if err == nil || !strings.Contains(err.Error(), "127.0.0.1:11434") ||
			!strings.Contains(err.Error(), `mode = "on"`) {
			t.Fatalf("recorded %q: error = %v, want the missing endpoint and the mode hint", recorded, err)
		}
	}
	if err := attempt.validateRunningFingerprint(ollamaInspection("same", "127.0.0.1:11434")); err != nil {
		t.Fatalf("a matching forward must be reusable: %v", err)
	}
}

func TestForceExecWithoutOllama(t *testing.T) {
	t.Parallel()
	attempt := &launchAttempt{
		launchFingerprint: "same", forceExec: true, hostMCP: hostMCPPlan{ollama: "127.0.0.1:11434"},
	}
	inspection := ollamaInspection("same", hostmcp.AbsentLabel)
	if err := attempt.validateRunningFingerprint(inspection); err != nil {
		t.Fatalf("--force-exec must bypass the Ollama capability check: %v", err)
	}
	if attempt.forcedFingerprintMismatch(inspection) {
		t.Fatal("an Ollama-only difference must not count as a forced hash mismatch")
	}
}

// --force-exec into a session that lacks only the Ollama forward still restores that session's own dead
// MCP sidecar, because its creation hash matches and reconciliation must not be skipped.
func TestForceExecOllamaOnlyMismatchRestoresDeadMCPSidecar(t *testing.T) {
	t.Parallel()
	runner, attempt, inspection := deadSidecarReuse(t, "127.0.0.1:64342", hostmcp.AbsentLabel)
	attempt.forceExec = true
	attempt.hostMCP = hostMCPPlan{mcp: oneEndpointSet(t), set: oneEndpointSet(t), ollama: "127.0.0.1:11434"}
	stderr := new(strings.Builder)
	attempt.docker.Stderr = stderr
	_ = attempt.reuseHostMCP(context.Background(), inspection)
	requireSidecarCreate(t, runner, "127.0.0.1:64342")
	if !strings.Contains(stderr.String(), "--force-exec") || !strings.Contains(stderr.String(), "Ollama") {
		t.Fatalf("stderr = %q, want a forced Ollama warning", stderr.String())
	}
}

// A product that requests nothing joins a session created with the Ollama forward; the session's dead relay
// is rebuilt from the container's record, not from the joining launch's empty set.
func TestReuseRestoresDeadOllamaSidecarForNonRequestingLaunch(t *testing.T) {
	t.Parallel()
	runner, attempt, inspection := deadSidecarReuse(t, "127.0.0.1:11434", "127.0.0.1:11434")
	attempt.hostMCP = hostMCPPlan{}
	_ = attempt.reuseHostMCP(context.Background(), inspection)
	requireSidecarCreate(t, runner, "127.0.0.1:11434")
}

func TestReuseWithoutRecordedForwardingRemovesCandidate(t *testing.T) {
	t.Parallel()
	candidate := t.TempDir()
	attempt := &launchAttempt{
		docker:  testDocker(&fakeCommandRunner{}),
		hostMCP: hostMCPPlan{channel: hostmcp.Channel{Generation: candidate}, candidate: true},
	}
	inspection := ollamaInspection("same", "")
	inspection.Config.Labels[hostMCPLabel] = hostmcp.AbsentLabel
	if err := attempt.reuseHostMCP(context.Background(), inspection); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(candidate); !os.IsNotExist(err) || attempt.hostMCP.candidate {
		t.Fatalf("candidate = %v, %t; want removed", err, attempt.hostMCP.candidate)
	}
}

// deadSidecarReuse prepares a running session whose recorded relay set is relay and whose sidecar must be
// recreated. Readiness then fails on the fake channel, which is irrelevant: the sidecar create is the proof.
func deadSidecarReuse(t *testing.T, relay, ollama string) (*fakeCommandRunner, *launchAttempt, dockercli.ContainerInspection) {
	t.Helper()
	runtimeDir := t.TempDir()
	generation := filepath.Join(runtimeDir, "agents-safe", "key", "g-abc123")
	if err := os.MkdirAll(generation, 0o700); err != nil {
		t.Fatal(err)
	}
	runner := &fakeCommandRunner{outputs: []commandResult{
		{output: []byte(strings.Repeat("b", 64) + "\n")}, // sidecar create
	}}
	attempt := attemptWith(runner)
	attempt.docker.LookupEnv = runtimeDirLookup(runtimeDir)
	attempt.launchFingerprint = "same"
	inspection := ollamaInspection("same", ollama)
	inspection.Image = "sha256:" + strings.Repeat("2", 64)
	inspection.Config.Labels[hostMCPLabel] = relay
	inspection.Config.Labels[hostMCPChannelLabel] = generation
	return runner, attempt, inspection
}

func requireSidecarCreate(t *testing.T, runner *fakeCommandRunner, endpoint string) {
	t.Helper()
	if len(runner.combinedCalls) == 0 || !containsSequence(runner.combinedCalls[0], "--endpoint", endpoint) {
		t.Fatalf("calls = %#v, want a sidecar create relaying %s", runner.combinedCalls, endpoint)
	}
}

func TestExecSetsClineHubAndDatabasePaths(t *testing.T) {
	t.Parallel()
	docker := hostLauncher(1000, 1000, "/home/developer", "")
	plan := testPlan()
	request, err := docker.buildExecRequest(plan, []string{"cline"}, "container")
	if err != nil {
		t.Fatal(err)
	}
	environment := map[string]string{}
	for _, entry := range request.Environment {
		environment[entry.Key] = entry.Value
	}
	if got := environment["CLINE_HUB_DISCOVERY_PATH"]; got !=
		"/home/developer/.local/state/agents-safe/cline-hub/production.json" {
		t.Errorf("CLINE_HUB_DISCOVERY_PATH = %q", got)
	}
	want := "/home/developer/.cline/data/agents-safe/" + ProjectKey(1000, plan.ProjectRoot) + "/db"
	if got := environment["CLINE_DB_DATA_DIR"]; got != want {
		t.Errorf("CLINE_DB_DATA_DIR = %q, want %q", got, want)
	}
}

func TestCreateRequestMountsClineVolumeReadOnly(t *testing.T) {
	t.Parallel()
	request, err := hostLauncher(1000, 1001, "/home/developer", "").buildCreateRequest(
		testPlan(), "image", "agents-safe-aba8b4ca4ff345d5d0443c0c", hostMCPPlan{}, "fingerprint", false,
	)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, volume := range request.Volumes {
		if volume.Source == ClineInstallationVolume && volume.Target == ClineInstallationRoot && volume.ReadOnly {
			found = true
		}
	}
	labels := map[string]string{}
	for _, label := range request.Labels {
		labels[label.Key] = label.Value
	}
	if !found || labels[ollamaLabel] != hostmcp.AbsentLabel || labels[clineHomeLabel] != mountAbsent {
		t.Fatalf("volumes = %#v, labels = %#v", request.Volumes, labels)
	}
}

// A launch that lost the create race to a cline-safe winner adopts it after waiting; the winner's dead Ollama
// relay is restored from its record even though the adopting launch requests nothing.
func TestCreateRaceAdoptsOllamaWinnerAndRestoresItsRelay(t *testing.T) {
	t.Parallel()
	runtimeDir := t.TempDir()
	generation := filepath.Join(runtimeDir, "agents-safe", "key", "g-abc123")
	if err := os.MkdirAll(generation, 0o700); err != nil {
		t.Fatal(err)
	}
	plan := testPlan()
	labels := matchingLabels(t, plan, 1000)
	labels[hostMCPLabel] = "127.0.0.1:11434"
	labels[ollamaLabel] = "127.0.0.1:11434"
	labels[hostMCPChannelLabel] = generation
	winner := dockercli.ContainerInspection{ID: strings.Repeat("c", 64), Image: "sha256:" + strings.Repeat("2", 64)}
	winner.Config.Labels = labels
	winner.State.Running = true
	winner.State.Status = "running"
	runner := &fakeCommandRunner{outputs: []commandResult{
		{output: encodeInspection(t, winner)},            // post-wait re-inspection
		{output: []byte(strings.Repeat("b", 64) + "\n")}, // sidecar create
	}}
	attempt := attemptWith(runner)
	attempt.docker.LookupEnv = runtimeDirLookup(runtimeDir)
	attempt.containerName = ProjectContainerName(1000, plan.ProjectRoot)
	attempt.launchFingerprint = labels[launchConfigLabel]
	_ = attempt.reuseHostMCPAfterWait(context.Background())
	if len(runner.combinedCalls) < 2 || !containsSequence(runner.combinedCalls[1], "--endpoint", "127.0.0.1:11434") {
		t.Fatalf("calls = %#v, want the winner's Ollama relay recreated", runner.combinedCalls)
	}
	if attempt.hostMCP.candidate {
		t.Fatal("the adopting launch must not keep a candidate of its own")
	}
}

// A stopped persistent session never gains the forward on restart, so the refusal must name the removal that
// lets the next launch create it, rather than asking the user to finish a session that is already finished.
func TestRejectStoppedPersistentContainerWithoutOllamaNamesRemoval(t *testing.T) {
	t.Parallel()
	attempt := &launchAttempt{
		containerName: "agents-safe-key", launchFingerprint: "same", hostMCP: hostMCPPlan{ollama: "127.0.0.1:11434"},
	}
	inspection := ollamaInspection("same", hostmcp.AbsentLabel)
	inspection.State.Running = false
	err := attempt.validateRunningFingerprint(inspection)
	if err == nil || !strings.Contains(err.Error(), "docker rm agents-safe-key") ||
		strings.Contains(err.Error(), "finish the active session") {
		t.Fatalf("error = %v, want the docker rm hint for a stopped persistent session", err)
	}
}

func TestReuseBannerFollowsRecordedOllama(t *testing.T) {
	t.Parallel()
	for recorded, want := range map[string]string{
		"": "", hostmcp.AbsentLabel: "", "127.0.0.1:11434": "127.0.0.1:11434",
	} {
		if got := forwardedOllama(ollamaInspection("same", recorded)); got != want {
			t.Errorf("forwardedOllama(%q) = %q, want %q", recorded, got, want)
		}
	}
}

// A container that disappears right after the wait is left to the exec-retry path for a launch that forwards
// nothing, exactly as before recorded-relay recovery existed.
func TestReuseAfterWaitToleratesVanishedContainerWithoutForwarding(t *testing.T) {
	t.Parallel()
	attempt := attemptWith(&fakeCommandRunner{outputs: []commandResult{containerNotFound()}})
	if err := attempt.reuseHostMCPAfterWait(context.Background()); err != nil {
		t.Fatalf("reuseHostMCPAfterWait() error = %v, want the retryable exec path to handle it", err)
	}
}

// A non-requesting launch restarts a stopped session whose recorded relay carries the Ollama endpoint: the
// relay comes from the record, not from the launch's empty resolution.
func TestRestartRebuildsRelayFromRecordedSet(t *testing.T) {
	t.Parallel()
	runtimeDir := t.TempDir()
	generation := filepath.Join(runtimeDir, "agents-safe", "key", "g-abc123")
	runner := &fakeCommandRunner{outputs: []commandResult{
		{output: []byte(strings.Repeat("b", 64) + "\n")}, // sidecar create
	}}
	attempt := attemptWith(runner)
	attempt.docker.LookupEnv = runtimeDirLookup(runtimeDir)
	attempt.hostMCP = hostMCPPlan{}
	inspection := dockercli.ContainerInspection{ID: strings.Repeat("a", 64), Image: "sha256:" + strings.Repeat("2", 64)}
	inspection.Config.Labels = map[string]string{
		hostMCPLabel: "127.0.0.1:11434", ollamaLabel: "127.0.0.1:11434", hostMCPChannelLabel: generation,
	}
	if err := attempt.prepareHostMCPRestart(context.Background(), inspection); err != nil {
		t.Fatalf("prepareHostMCPRestart() error = %v", err)
	}
	requireSidecarCreate(t, runner, "127.0.0.1:11434")
}
