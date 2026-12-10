package launcher

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
	"github.com/vkuptcov/agents-safe-environment/internal/mcpchannel"
)

const (
	growthSidecar   = "agents-safe-mcp-key-g-abc123"
	growthSessionID = "agents-safe-aba8b4ca4ff345d5d0443c0c"
	codexIdeaServer = `
[mcp_servers.idea]
url = "http://127.0.0.1:64342/stream"
`
)

var (
	ollamaPort    = projectenv.HostPort{Name: "ollama", Port: 11434}
	stratallmPort = projectenv.HostPort{Name: "stratallm", Port: 4000}
	idHex         = strings.Repeat("d", 64)
)

// growthSession is a launch attempt against a session whose channel directory exists on a private runtime
// directory, with a fake control socket that answers probes.
type growthSession struct {
	attempt    *launchAttempt
	runner     *fakeCommandRunner
	stderr     *strings.Builder
	generation string
}

func newGrowthSession(
	t *testing.T, codexConfig string, ports []projectenv.HostPort, builtin bool, outputs ...commandResult,
) *growthSession {
	t.Helper()
	runner := &fakeCommandRunner{outputs: outputs}
	attempt, stderr := portsAttemptOn(t, runner, codexConfig, ports, builtin)
	attempt.cli = dockercli.New("docker", runner)
	attempt.containerName = growthSessionID
	attempt.launchFingerprint = "same"
	runtimeDir, _ := attempt.docker.LookupEnv("XDG_RUNTIME_DIR")
	generation := filepath.Join(runtimeDir, "agents-safe", "key", "g-abc123")
	if err := os.MkdirAll(generation, 0o700); err != nil {
		t.Fatal(err)
	}
	session := &growthSession{attempt: attempt, runner: runner, stderr: stderr, generation: generation}
	serveProbeStatus(t, filepath.Join(generation, mcpchannel.ControlSocketName), mcpchannel.Status{})
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	return session
}

// serveProbeStatus answers every probe on path with ReadyWithStatus and the given status.
func serveProbeStatus(t *testing.T, path string, status mcpchannel.Status) {
	t.Helper()
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = bufio.NewReader(connection).ReadByte()
			_, _ = connection.Write([]byte{mcpchannel.ReadyWithStatus})
			_ = mcpchannel.WriteFrame(connection, status)
			connection.Close()
		}
	}()
}

// session is the running session container as a joining launch inspects it.
func (session *growthSession) inspection(creationLabel string) dockercli.ContainerInspection {
	inspection := runningInspectionWith("same")
	inspection.Image = "sha256:" + strings.Repeat("2", 64)
	inspection.Config.Labels[hostMCPLabel] = creationLabel
	inspection.Config.Labels[hostMCPChannelLabel] = session.generation
	return inspection
}

func (session *growthSession) join(t *testing.T, creationLabel string) error {
	t.Helper()
	return session.attempt.reuseHostMCP(context.Background(), session.inspection(creationLabel))
}

func sidecarRunning(t *testing.T, label string) commandResult {
	t.Helper()
	return commandResult{output: inspectionJSON(t, idHex, true, "running", map[string]string{hostMCPLabel: label})}
}

var (
	sidecarGone   = commandResult{output: []byte("Error: No such container: x"), err: fakeExitError{code: 1}}
	dockerAnswers = commandResult{output: []byte(idHex + "\n")}
)

func (session *growthSession) sidecarCreate(t *testing.T) []string {
	t.Helper()
	for _, call := range session.runner.combinedCalls {
		if len(call) > 1 && call[1] == "run" {
			return call
		}
	}
	t.Fatalf("calls = %v, want a sidecar create", session.runner.combinedCalls)
	return nil
}

func (session *growthSession) relayEndpoints(t *testing.T) []string {
	t.Helper()
	var endpoints []string
	call := session.sidecarCreate(t)
	for index, argument := range call {
		if argument == "--endpoint" {
			endpoints = append(endpoints, call[index+1])
		}
	}
	return endpoints
}

func (session *growthSession) stopped() bool {
	for _, call := range session.runner.combinedCalls {
		if len(call) > 1 && call[1] == "stop" {
			return true
		}
	}
	return false
}

func TestColdCreateEmptySetStartsRelay(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{}, false, dockerAnswers, dockerAnswers)
	attempt := session.attempt
	attempt.image = "image"
	attempt.hostMCPImageID = "sha256:" + strings.Repeat("c", 64)
	if err := attempt.decideColdChannel(); err != nil {
		t.Fatal(err)
	}
	if !attempt.hostMCP.withChannel() {
		t.Fatal("an empty set with a usable channel directory must get a channel")
	}
	if err := attempt.allocateHostMCPCandidate(false); err != nil {
		t.Fatal(err)
	}
	serveProbeStatus(t, attempt.hostMCP.channel.ControlPath(), mcpchannel.Status{})

	if _, conflict, err := attempt.createSessionWithHostMCP(context.Background(), testSessionName); err != nil || conflict {
		t.Fatalf("createSessionWithHostMCP() = %v, conflict %v", err, conflict)
	}
	if endpoints := session.relayEndpoints(t); len(endpoints) != 0 {
		t.Fatalf("relay endpoints = %v, want a relay with no endpoint", endpoints)
	}
	sessionCreate := session.runner.combinedCalls[1]
	for _, want := range [][]string{
		{"--env", hostMCPEnv + "=" + hostmcp.SessionTarget},
		{"--label", hostMCPLabel + "="},
		{"--label", hostMCPChannelLabel + "=" + attempt.hostMCP.channel.Generation},
	} {
		if !containsSequence(sessionCreate, want...) {
			t.Fatalf("session create = %v, want %v", sessionCreate, want)
		}
	}
	if stderr := session.stderr.String(); stderr != "" {
		t.Fatalf("stderr = %q, want no output for an empty set", stderr)
	}
}

func TestJoinAddsHostPortByReplacingSidecar(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{ollamaPort, stratallmPort}, false,
		sidecarRunning(t, "localhost:11434"), dockerAnswers, sidecarGone, dockerAnswers)
	if err := session.join(t, "localhost:11434"); err != nil {
		t.Fatal(err)
	}
	if got := session.runner.combinedCalls[1][1]; got != "stop" {
		t.Fatalf("second call = %q, want the old sidecar stopped", got)
	}
	if endpoints := strings.Join(session.relayEndpoints(t), ","); endpoints != "localhost:4000,localhost:11434" {
		t.Fatalf("relay endpoints = %q, want the retained and the added entry", endpoints)
	}
	want := "Adding host endpoints to the running session: host_ports:stratallm -> localhost:4000\n" +
		"warning: the relay was restarted; open forwarded connections were closed\n" +
		"Forwarding host endpoints: host_ports:stratallm -> localhost:4000\n" +
		"Forwarding host endpoints: host_ports:ollama -> localhost:11434\n"
	if session.stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", session.stderr.String(), want)
	}
}

func TestJoinWithoutChangesKeepsSidecar(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{ollamaPort}, false, sidecarRunning(t, "localhost:11434"))
	if err := session.join(t, "localhost:11434"); err != nil {
		t.Fatal(err)
	}
	if len(session.runner.combinedCalls) != 1 {
		t.Fatalf("calls = %v, want only the sidecar inspection", session.runner.combinedCalls)
	}
	if want := "Forwarding host endpoints: host_ports:ollama -> localhost:11434\n"; session.stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", session.stderr.String(), want)
	}
}

func TestJoinNeverAddsNewMCPEndpoint(t *testing.T) {
	t.Parallel()
	const warning = "warning: MCP endpoint codex:idea -> 127.0.0.1:64342 is forwarded only in a new session; " +
		"add its port to [host_ports] to forward it now and remove that entry before the next new session\n"
	for name, outputs := range map[string][]commandResult{
		"running sidecar": {sidecarRunning(t, "")},
		"missing sidecar": {sidecarGone, dockerAnswers},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			session := newGrowthSession(t, codexIdeaServer, []projectenv.HostPort{}, false, outputs...)
			if err := session.join(t, ""); err != nil {
				t.Fatal(err)
			}
			if session.stderr.String() != warning {
				t.Fatalf("stderr = %q, want %q", session.stderr.String(), warning)
			}
			if name == "missing sidecar" && len(session.relayEndpoints(t)) != 0 {
				t.Fatalf("relay endpoints = %v, want none", session.relayEndpoints(t))
			}
			if session.stopped() {
				t.Fatal("nothing was added, so no sidecar may be stopped")
			}
		})
	}
}

func TestJoinWarnsNewLocalhostMCPEndpointWithPlainHint(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "[mcp_servers.idea]\nurl = \"http://localhost:64342/stream\"\n",
		[]projectenv.HostPort{}, false, sidecarRunning(t, ""))
	if err := session.join(t, ""); err != nil {
		t.Fatal(err)
	}
	const want = "warning: MCP endpoint codex:idea -> localhost:64342 is forwarded only in a new session; " +
		"add its port to [host_ports] to forward it now\n"
	if session.stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", session.stderr.String(), want)
	}
}

func TestJoinDoesNotReportMCPEndpointClaimedByAddedEntry(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, codexIdeaServer, []projectenv.HostPort{{Name: "idea", Port: 64342}}, false,
		sidecarRunning(t, ""), dockerAnswers, sidecarGone, dockerAnswers)
	if err := session.join(t, ""); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(session.stderr.String(), "MCP endpoint") {
		t.Fatalf("stderr = %q, want no new-MCP warning for a listener the added entry holds", session.stderr.String())
	}
}

// collidingCodexServers are two MCP endpoints that need one container listener, so no session can be
// created with both.
const collidingCodexServers = `
[mcp_servers.byName]
url = "http://localhost:64342/stream"

[mcp_servers.byAddress]
url = "http://127.0.0.1:64342/stream"
`

func TestJoinSucceedsAndWarnsOnCollidingNewMCPEndpoints(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, collidingCodexServers, []projectenv.HostPort{}, false, sidecarRunning(t, ""))
	if err := session.join(t, ""); err != nil {
		t.Fatalf("join error = %v, want a join that warns instead of failing on a creation-only collision", err)
	}
	stderr := session.stderr.String()
	for _, want := range []string{
		"MCP endpoint codex:byName -> localhost:64342",
		"MCP endpoint codex:byAddress -> 127.0.0.1:64342",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
	if session.stopped() {
		t.Fatal("nothing was added, so no sidecar may be stopped")
	}
}

func TestColdCreateFailsOnCollidingDiscoveredEndpoints(t *testing.T) {
	t.Parallel()
	for name, builtin := range map[string]bool{"explicit": false, "built-in": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ports := []projectenv.HostPort{}
			if builtin {
				ports = builtinHostPorts()
			}
			attempt, _ := portsAttempt(t, collidingCodexServers, ports, builtin)
			if err := attempt.planHostMCP(); err != nil {
				t.Fatalf("planHostMCP() error = %v, want the collision deferred to a cold create", err)
			}
			err := attempt.decideColdChannel()
			var collision *hostmcp.CollisionError
			if !errors.As(err, &collision) {
				t.Fatalf("decideColdChannel() error = %v, want a collision", err)
			}
			if !strings.Contains(err.Error(), "codex:byAddress") || !strings.Contains(err.Error(), "codex:byName") {
				t.Fatalf("error = %q, want both servers named", err)
			}
		})
	}
}

func TestJoinWarnsRemovedEntry(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{}, false, sidecarRunning(t, "localhost:4000"))
	if err := session.join(t, "localhost:4000"); err != nil {
		t.Fatal(err)
	}
	const want = "warning: localhost:4000 is no longer configured; it stays forwarded until the session restarts\n" +
		"Forwarding host endpoints: localhost:4000\n"
	if session.stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", session.stderr.String(), want)
	}
	// The relay keeps the entry, but the creation set must stay what this launch would create a session
	// from: an exec retry after a join can go cold, and must not create from the old relay set.
	if len(session.runner.combinedCalls) != 1 || !session.attempt.hostMCP.set.Empty() {
		t.Fatalf("calls = %v, creation set = %q; want the sidecar untouched and the creation set unchanged",
			session.runner.combinedCalls, session.attempt.hostMCP.set.Label())
	}
}

func TestJoinRecreatesMissingSidecarWithRetainedSet(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{stratallmPort}, false, sidecarGone, dockerAnswers)
	if err := session.join(t, "localhost:4000,localhost:11434"); err != nil {
		t.Fatal(err)
	}
	if endpoints := strings.Join(session.relayEndpoints(t), ","); endpoints != "localhost:4000" {
		t.Fatalf("relay endpoints = %q, want the still-configured creation entry only", endpoints)
	}
	if session.stopped() || strings.Contains(session.stderr.String(), "Adding") {
		t.Fatalf("stopped = %v, stderr = %q; want a plain recreate", session.stopped(), session.stderr.String())
	}
}

func stoppedSession(generation, creationLabel, fingerprint string) dockercli.ContainerInspection {
	inspection := stoppedInspection(strings.Repeat("a", 64), false, map[string]string{
		launchConfigLabel:   fingerprint,
		hostMCPLabel:        creationLabel,
		hostMCPChannelLabel: generation,
	})
	return inspection
}

func TestRestartDropsUnconfiguredCreationEntry(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{stratallmPort}, false, dockerAnswers)
	err := session.attempt.prepareHostMCPRestart(
		context.Background(), stoppedSession(session.generation, "localhost:4000,localhost:11434", "same"))
	if err != nil {
		t.Fatal(err)
	}
	if endpoints := strings.Join(session.relayEndpoints(t), ","); endpoints != "localhost:4000" {
		t.Fatalf("relay endpoints = %q, want the creation entry that is still configured", endpoints)
	}
}

func TestForcedRestartUsesCreationLabel(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{stratallmPort}, false, dockerAnswers)
	session.attempt.forceExec = true
	session.attempt.launchFingerprint = "requested"
	err := session.attempt.prepareHostMCPRestart(
		context.Background(), stoppedSession(session.generation, "localhost:11434", "stale"))
	if err != nil {
		t.Fatal(err)
	}
	if endpoints := strings.Join(session.relayEndpoints(t), ","); endpoints != "localhost:11434" {
		t.Fatalf("relay endpoints = %q, want the creation label only, with no growth", endpoints)
	}
}

func TestJoinWithoutChannelWarnsAndRuns(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{ollamaPort, stratallmPort}, false)
	inspection := session.inspection("localhost:11434")
	delete(inspection.Config.Labels, hostMCPChannelLabel)
	if err := session.attempt.reuseHostMCP(context.Background(), inspection); err != nil {
		t.Fatal(err)
	}
	want := "warning: host_ports:stratallm -> localhost:4000 not forwarded: this session has no host port " +
		"channel and must be recreated to forward it\n"
	if session.stderr.String() != want || len(session.runner.combinedCalls) != 0 {
		t.Fatalf("stderr = %q, calls = %v; want one warning naming the missing entry",
			session.stderr.String(), session.runner.combinedCalls)
	}
}

func TestJoinWithoutRuntimeDirStillGrows(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{stratallmPort}, false,
		sidecarRunning(t, ""), dockerAnswers, sidecarGone, dockerAnswers)
	session.attempt.docker.LookupEnv = noRuntimeDir
	if err := session.join(t, ""); err != nil {
		t.Fatal(err)
	}
	if endpoints := strings.Join(session.relayEndpoints(t), ","); endpoints != "localhost:4000" {
		t.Fatalf("relay endpoints = %q, want the added entry", endpoints)
	}
}

func TestJoinWarnsFailedAddress(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{ollamaPort}, false,
		sidecarRunning(t, "localhost:11434"), sidecarRunning(t, "localhost:11434"))
	if err := os.Remove(filepath.Join(session.generation, mcpchannel.ControlSocketName)); err != nil {
		t.Fatal(err)
	}
	serveProbeStatus(t, filepath.Join(session.generation, mcpchannel.ControlSocketName), mcpchannel.Status{
		Addresses: []mcpchannel.AddressStatus{
			{Address: "127.0.0.1:11434", State: mcpchannel.StateBound},
			{Address: "[::1]:11434", State: mcpchannel.StateFailed, Error: "address already in use"},
			{Address: "[::1]:11435", State: mcpchannel.StateSkipped},
		},
	})
	const warning = "warning: host endpoint address [::1]:11434 is not bound inside the session: " +
		"address already in use\n"
	for launch := 1; launch <= 2; launch++ {
		session.stderr.Reset()
		if err := session.join(t, "localhost:11434"); err != nil {
			t.Fatal(err)
		}
		if got := session.stderr.String(); got !=
			warning+"Forwarding host endpoints: host_ports:ollama -> localhost:11434\n" {
			t.Fatalf("launch %d stderr = %q, want one warning for the failed address and the banner", launch, got)
		}
	}
}

func TestForcedJoinOfLegacySessionLeavesRelay(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{stratallmPort}, false)
	session.attempt.forceExec = true
	session.attempt.launchFingerprint = "requested"
	inspection := session.inspection("127.0.0.1:64342")
	inspection.Config.Labels[launchConfigLabel] = "legacy"
	if err := session.attempt.reuseHostMCP(context.Background(), inspection); err != nil {
		t.Fatal(err)
	}
	if len(session.runner.combinedCalls) != 0 || !strings.Contains(session.stderr.String(), "--force-exec") ||
		strings.Contains(session.stderr.String(), "Adding") {
		t.Fatalf("calls = %v, stderr = %q; want the warning only and the relay untouched",
			session.runner.combinedCalls, session.stderr.String())
	}
}

func TestForwardingDisabled(t *testing.T) {
	t.Parallel()
	enabled := launchplan.Plan{HostMCPChannel: true}
	omitted := launchplan.Plan{HostMCPChannel: false}
	for name, test := range map[string]struct {
		noHostPorts bool
		plan        launchplan.Plan
		want        bool
	}{
		"enabled":           {false, enabled, false},
		"flag or config":    {true, enabled, true},
		"omitted channel":   {false, omitted, true},
		"flag and omission": {true, omitted, true},
	} {
		if got := forwardingDisabled(test.noHostPorts, test.plan); got != test.want {
			t.Errorf("%s: forwardingDisabled() = %v, want %v", name, got, test.want)
		}
	}
}

// An omitted host_mcp_channel role disables forwarding at launch level: the creation fingerprint records it,
// so a launch that restores the role no longer matches the running session, and one that keeps it joins
// without any relay work or output.
func TestLaunchTreatsOmittedChannelRoleAsDisabledForwarding(t *testing.T) {
	omitted := simplePlan()
	omitted.HostMCPChannel = false
	restored := simplePlan()
	restored.HostMCPChannel = true
	labels := matchingLabels(t, omitted, 1000)
	containerID := strings.Repeat("a", 64)

	runner := &fakeCommandRunner{outputs: []commandResult{
		{output: inspectionJSON(t, containerID, true, "running", labels)},
	}}
	docker := testDocker(runner)
	stderr := new(bytes.Buffer)
	docker.Stderr = stderr
	if err := docker.Launch(context.Background(), omitted, "image", []string{"true"}, launchplan.Options{}); err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	if len(runner.combinedCalls) != 1 || stderr.Len() != 0 {
		t.Fatalf("calls = %v, stderr = %q; want the one inspection and no output", runner.combinedCalls, stderr.String())
	}

	runner = &fakeCommandRunner{outputs: []commandResult{
		{output: inspectionJSON(t, containerID, true, "running", labels)},
	}}
	err := testDocker(runner).Launch(context.Background(), restored, "image", []string{"true"}, launchplan.Options{})
	if err == nil || !strings.Contains(err.Error(), "creation fingerprint") {
		t.Fatalf("Launch() error = %v, want a fingerprint mismatch for restored forwarding", err)
	}
}

func TestJoinWithoutChannelNamesEveryMissingEntryInPlural(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{ollamaPort, stratallmPort}, false)
	inspection := session.inspection(hostmcp.AbsentLabel)
	delete(inspection.Config.Labels, hostMCPChannelLabel)
	if err := session.attempt.reuseHostMCP(context.Background(), inspection); err != nil {
		t.Fatal(err)
	}
	want := "warning: host_ports:ollama -> localhost:11434; host_ports:stratallm -> localhost:4000 not forwarded: " +
		"this session has no host port channel and must be recreated to forward them\n"
	if session.stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", session.stderr.String(), want)
	}
}

func TestJoinWarnsSkippedEntryAfterRemovedHolder(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{stratallmPort}, false, sidecarRunning(t, "127.0.0.1:4000"))
	if err := session.join(t, "127.0.0.1:4000"); err != nil {
		t.Fatal(err)
	}
	want := "warning: 127.0.0.1:4000 is no longer configured; it stays forwarded until the session restarts\n" +
		"warning: localhost:4000 is not forwarded: 127.0.0.1:4000 holds its listener until the session restarts\n" +
		"Forwarding host endpoints: 127.0.0.1:4000\n"
	if session.stderr.String() != want || len(session.runner.combinedCalls) != 1 {
		t.Fatalf("stderr = %q, calls = %v; want the removal and skip warnings, then the banner, and no relay work",
			session.stderr.String(), session.runner.combinedCalls)
	}
}

func TestJoinWarnsBuiltinPortOmittedByCollision(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, codexOllamaLiteral, builtinHostPorts(), true, sidecarRunning(t, "127.0.0.1:11434"))
	if err := session.join(t, "127.0.0.1:11434"); err != nil {
		t.Fatal(err)
	}
	stderr := session.stderr.String()
	if !strings.HasPrefix(stderr, hostPortsWarningPrefix) || !strings.Contains(stderr, "both need container listener") ||
		!strings.HasSuffix(stderr, "Forwarding host endpoints: codex:models -> 127.0.0.1:11434\n") ||
		len(session.runner.combinedCalls) != 1 {
		t.Fatalf("stderr = %q, calls = %v; want the built-in warning, then the banner, and no relay work",
			stderr, session.runner.combinedCalls)
	}
}

func TestJoinFailsOnCollisionWithConfiguredEntryWithoutTouchingRelay(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "[mcp_servers.models]\nurl = \"http://127.0.0.1:4000/mcp\"\n",
		[]projectenv.HostPort{stratallmPort}, false, sidecarRunning(t, "127.0.0.1:4000"))
	err := session.join(t, "127.0.0.1:4000")
	var collision *hostmcp.CollisionError
	if !errors.As(err, &collision) {
		t.Fatalf("join error = %v, want a collision", err)
	}
	if len(session.runner.combinedCalls) != 1 || session.stopped() {
		t.Fatalf("calls = %v, want only the sidecar inspection", session.runner.combinedCalls)
	}
}

func TestJoinNamesLostForwardingWhenReplacementSidecarFails(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{stratallmPort}, false,
		sidecarRunning(t, ""), dockerAnswers, sidecarGone, commandResult{err: fakeExitError{code: 2}})
	err := session.join(t, "")
	if err == nil || !strings.Contains(err.Error(), "host forwarding for this session is down until the next launch") {
		t.Fatalf("join error = %v, want it to say forwarding is down until the next launch", err)
	}
}

func TestRestartPrintsAddedEntryWithoutRelayWarning(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{ollamaPort, stratallmPort}, false, dockerAnswers)
	err := session.attempt.prepareHostMCPRestart(
		context.Background(), stoppedSession(session.generation, "localhost:11434", "same"))
	if err != nil {
		t.Fatal(err)
	}
	if endpoints := strings.Join(session.relayEndpoints(t), ","); endpoints != "localhost:4000,localhost:11434" {
		t.Fatalf("relay endpoints = %q, want the creation entry and the added one", endpoints)
	}
	want := "Adding host endpoints to the running session: host_ports:stratallm -> localhost:4000\n"
	if session.stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", session.stderr.String(), want)
	}
}

// A creation collision needs nothing from the image, so a cold launch reports it before any image work.
func TestColdLaunchReportsCreationCollisionBeforeImagePreparation(t *testing.T) {
	t.Parallel()
	runner := &fakeCommandRunner{outputs: []commandResult{containerNotFound()}}
	docker := testDocker(runner)
	docker.LookupEnv = runtimeDirLookup(t.TempDir())
	plan := testPlanWithHostMCP(writeCodexHome(t, collidingCodexServers))
	err := docker.Launch(context.Background(), plan, "image", []string{"true"}, launchplan.Options{})
	var collision *hostmcp.CollisionError
	if !errors.As(err, &collision) {
		t.Fatalf("Launch() error = %v, want a creation collision", err)
	}
	if len(runner.listCalls) != 1 || len(runner.combinedCalls) != 0 || len(runner.runCalls) != 0 {
		t.Fatalf("calls = %v, run = %v; want only the existence check before the failure",
			runner.combinedCalls, runner.runCalls)
	}
}

// A join that changes nothing must still drop the candidate generation an earlier cold attempt allocated: the
// launch succeeds, so nothing else would remove it.
func TestJoinThatChangesNothingRemovesTheCandidate(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		channelLabel bool
		outputs      []commandResult
	}{
		"no growth":  {channelLabel: true, outputs: []commandResult{sidecarRunning(t, "localhost:11434")}},
		"no channel": {channelLabel: false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			session := newGrowthSession(t, "", []projectenv.HostPort{ollamaPort}, false, test.outputs...)
			attempt := session.attempt
			if err := attempt.decideColdChannel(); err != nil {
				t.Fatal(err)
			}
			if err := attempt.allocateHostMCPCandidate(true); err != nil {
				t.Fatal(err)
			}
			candidate := attempt.hostMCP.channel.Generation
			if _, err := os.Stat(candidate); err != nil {
				t.Fatalf("candidate directory: %v", err)
			}
			inspection := session.inspection("localhost:11434")
			if !test.channelLabel {
				delete(inspection.Config.Labels, hostMCPChannelLabel)
			}
			if err := attempt.reuseHostMCP(context.Background(), inspection); err != nil {
				t.Fatal(err)
			}
			if attempt.hostMCP.candidate {
				t.Fatal("candidate = true, want the join to have dropped it")
			}
			if _, err := os.Stat(candidate); !os.IsNotExist(err) {
				t.Fatalf("candidate directory stat error = %v, want it removed", err)
			}
		})
	}
}

// The [host_ports] hint is withheld for a new MCP endpoint whose port a configured relay entry holds: the entry
// it asks for would make every later launch fail on the collision.
func TestJoinWithholdsHintForNewMCPEndpointOnAHeldListener(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, collidingCodexServers, []projectenv.HostPort{}, false,
		sidecarRunning(t, "127.0.0.1:64342"))
	if err := session.join(t, "127.0.0.1:64342"); err != nil {
		t.Fatal(err)
	}
	const want = "warning: MCP endpoint codex:byName -> localhost:64342 is forwarded only in a new session\n" +
		"Forwarding host endpoints: codex:byAddress -> 127.0.0.1:64342\n"
	if session.stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", session.stderr.String(), want)
	}
}

// The cold decision prints its warnings when it is made, and an exec retry asks again: the cached answer must
// come back without a second warning.
func TestDecideColdChannelCachesTheDecisionAndWarnsOnce(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, "", builtinHostPorts(), true)
	attempt.docker.LookupEnv = noRuntimeDir
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := attempt.decideColdChannel(); err != nil {
			t.Fatal(err)
		}
	}
	if attempt.hostMCP.withChannel() {
		t.Fatal("withChannel() = true, want the cached no-channel decision")
	}
	if count := strings.Count(stderr.String(), noChannelWarning); count != 1 {
		t.Fatalf("stderr = %q, want the no-channel warning once, got %d", stderr.String(), count)
	}
}

// A replacement session allocates a fresh generation and forgets the sidecar and session of the old one, which
// stays on disk for its own sidecar to remove. Without a replacement a held candidate is kept.
func TestAllocateHostMCPCandidateReplacementStartsAFreshGeneration(t *testing.T) {
	t.Parallel()
	session := newGrowthSession(t, "", []projectenv.HostPort{}, false)
	attempt := session.attempt
	if err := attempt.decideColdChannel(); err != nil {
		t.Fatal(err)
	}
	if err := attempt.allocateHostMCPCandidate(false); err != nil {
		t.Fatal(err)
	}
	first := attempt.hostMCP.channel
	attempt.hostMCP.sidecarStarted = true
	attempt.hostMCP.sessionID = "session"

	if err := attempt.allocateHostMCPCandidate(false); err != nil {
		t.Fatal(err)
	}
	if attempt.hostMCP.channel != first || !attempt.hostMCP.sidecarStarted || attempt.hostMCP.sessionID != "session" {
		t.Fatal("allocating again without a replacement must keep the candidate and its resources")
	}

	if err := attempt.allocateHostMCPCandidate(true); err != nil {
		t.Fatal(err)
	}
	if attempt.hostMCP.channel == first || !attempt.hostMCP.candidate {
		t.Fatalf("channel = %v, want a fresh candidate generation", attempt.hostMCP.channel)
	}
	if attempt.hostMCP.sidecarStarted || attempt.hostMCP.sessionID != "" {
		t.Fatal("a replacement must forget the previous sidecar and session")
	}
	if _, err := os.Stat(first.Generation); err != nil {
		t.Fatalf("previous generation: %v, want it left for its own sidecar", err)
	}
}
