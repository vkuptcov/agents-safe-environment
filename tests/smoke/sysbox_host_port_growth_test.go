package smoke_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// holdScript keeps a session open: it signals readiness and waits for the release marker, so a later launch
// joins a running session instead of creating one.
const holdScript = `: > "$1"
while [[ ! -e "$2" ]]; do sleep 1; done`

// readOnlyProbeScript tries to create a file in the worktree's .agents-safe and records the outcome, the
// directory's entry count, and whether it exists.
const readOnlyProbeScript = `dir="$4/.agents-safe"
if ( : > "$dir/agent-write" ) 2>/dev/null; then write=allowed; else write=denied; fi
if [[ -d "$dir" ]]; then exists=yes; else exists=no; fi
printf 'write=%s\nexists=%s\nentries=%s\n' "$write" "$exists" "$(ls -A "$dir" 2>/dev/null | wc -l)" > "$1"
: > "$2"
while [[ ! -e "$3" ]]; do sleep 1; done`

// holdSession starts a command that keeps the session running and returns once it is connected.
func (fixture *smokeFixture) holdSession(name string) (*launcherProcess, probeArtifacts) {
	fixture.t.Helper()
	hold := newProbeArtifacts(fixture.project.worktree, name)
	process := fixture.launcher.start(fixture.project.worktree, "bash", "-c", holdScript, "bash", hold.ready, hold.release)
	fixture.waitForFile(hold.ready, process)
	return process, hold
}

// joinedProbe is a second launch that joined a running session and probed one forwarded port through both
// loopback names. It stays connected until released, so the session cannot idle out under the assertions.
type joinedProbe struct {
	process  *launcherProcess
	probe    probeArtifacts
	observed map[string]string
}

func (fixture *smokeFixture) joinAndProbe(name, port string) joinedProbe {
	fixture.t.Helper()
	probe := newProbeArtifacts(fixture.project.worktree, name)
	process := fixture.launcher.start(fixture.project.worktree,
		"bash", "-c", probeLoopbackNames(port, "127.0.0.1", "localhost"), "bash", probe.report, probe.ready, probe.release)
	fixture.waitForFile(probe.ready, process)
	return joinedProbe{process: process, probe: probe, observed: parseReport(fixture.t, probe.report)}
}

func (joined joinedProbe) require(fixture *smokeFixture, sentinel *hostMCPSentinel, description string) {
	fixture.t.Helper()
	require.Equal(fixture.t, sentinel.response, joined.observed["127.0.0.1"], "%s must answer on 127.0.0.1", description)
	require.Equal(fixture.t, sentinel.response, joined.observed["localhost"], "%s must answer on localhost", description)
}

func (fixture *smokeFixture) releaseAll(hold probeArtifacts, holder *launcherProcess, joined joinedProbe) {
	fixture.t.Helper()
	fixture.release(joined.probe.release, joined.process, "joining launch")
	fixture.release(hold.release, holder, "session holder")
	fixture.docker.waitForContainerRemoval()
}

// TestSysboxHostPortGrowsRunningSession proves a launch adds a [host_ports] entry to a running session: the
// new port answers, the earlier port keeps answering, and the container keeps its ID and its nested container.
func TestSysboxHostPortGrowsRunningSession(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox host-port growth test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	first, later := newHostMCPSentinel(t), newHostMCPSentinel(t)
	writeHostPortsConfig(t, fixture.project.worktree, "first = "+first.port())
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	// The holder also starts a nested container, which a relay rebuild must not disturb.
	const nestedName = "agents-safe-growth-nested"
	hold := newProbeArtifacts(fixture.project.worktree, "grow-hold")
	holder := fixture.launcher.start(fixture.project.worktree, "bash", "-c",
		`docker run --detach --name "$3" "$4" sleep 600 >/dev/null && `+holdScript, "bash",
		hold.ready, hold.release, nestedName, nestedImage)
	fixture.waitForFile(hold.ready, holder)
	sessionID := fixture.docker.inspectContainer().ID

	writeHostPortsConfig(t, fixture.project.worktree, "first = "+first.port(), "late = "+later.port())
	joined := fixture.joinAndProbe("grow-join", later.port())

	joined.require(fixture, later, "the added port")
	require.Equal(t, sessionID, fixture.docker.inspectContainer().ID, "growth must keep the session container")
	nested := fixture.launcher.start(fixture.project.worktree,
		"bash", "-c", `docker inspect --format '{{.State.Running}}' "$1"`, "bash", nestedName)
	nested.requireExit(t, "nested container check")
	require.Equal(t, "true\n", nested.stdout.String(), "the nested container must survive growth")

	fixture.release(joined.probe.release, joined.process, "joining launch")
	require.Contains(t, joined.process.stderr.String(),
		"Adding host endpoints to the running session: host_ports:late -> localhost:"+later.port())
	require.Contains(t, joined.process.stderr.String(),
		"warning: the relay was restarted; open forwarded connections were closed")

	// The earlier port still answers after the rebuild, through a fresh launch.
	again := fixture.joinAndProbe("grow-again", first.port())
	again.require(fixture, first, "the port that existed at creation")
	fixture.release(again.probe.release, again.process, "second joining launch")
	fixture.release(hold.release, holder, "session holder")
	fixture.docker.waitForContainerRemoval()
}

// TestSysboxHostPortGrowsFromEmptySection proves a session created with an empty [host_ports] section still has
// a channel and relay, so a port added later is reachable.
func TestSysboxHostPortGrowsFromEmptySection(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox host-port growth test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	sentinel := newHostMCPSentinel(t)
	writeHostPortsConfig(t, fixture.project.worktree)
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	holder, hold := fixture.holdSession("empty-hold")
	fixture.requireOneHostMCPSidecar()

	writeHostPortsConfig(t, fixture.project.worktree, "late = "+sentinel.port())
	joined := fixture.joinAndProbe("empty-join", sentinel.port())

	joined.require(fixture, sentinel, "a port added to an empty section")
	fixture.releaseAll(hold, holder, joined)
	require.Contains(t, joined.process.stderr.String(),
		"Adding host endpoints to the running session: host_ports:late -> localhost:"+sentinel.port())
}

// TestSysboxHostPortRemovalStaysForwardedWithWarning proves a port removed from the configuration keeps
// answering in the live session and that the launch names it.
func TestSysboxHostPortRemovalStaysForwardedWithWarning(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox host-port growth test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	sentinel := newHostMCPSentinel(t)
	writeHostPortsConfig(t, fixture.project.worktree, "gone = "+sentinel.port())
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	holder, hold := fixture.holdSession("removal-hold")
	writeHostPortsConfig(t, fixture.project.worktree)
	joined := fixture.joinAndProbe("removal-join", sentinel.port())

	joined.require(fixture, sentinel, "a port removed from the configuration")
	fixture.releaseAll(hold, holder, joined)
	require.Contains(t, joined.process.stderr.String(),
		"warning: localhost:"+sentinel.port()+" is no longer configured; it stays forwarded until the session restarts")
}

// TestSysboxNoHostPortsSessionCannotGrow proves a --no-host-ports session records forwarding as disabled, so a
// later launch that enables forwarding is a creation fingerprint mismatch and the session is left alone.
func TestSysboxNoHostPortsSessionCannotGrow(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox host-port growth test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	sentinel := newHostMCPSentinel(t)
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	hold := newProbeArtifacts(fixture.project.worktree, "disabled-hold")
	holder := fixture.launcher.startAgentsRaw(
		"--no-host-ports", "--project", fixture.project.worktree, "--image", goSmokeImage, "--",
		"bash", "-c", holdScript, "bash", hold.ready, hold.release,
	)
	fixture.waitForFile(hold.ready, holder)

	writeHostPortsConfig(t, fixture.project.worktree, "late = "+sentinel.port())
	rejected := fixture.launcher.start(fixture.project.worktree, "true")
	select {
	case <-rejected.done:
	case <-time.After(commandTimeout):
		t.Fatalf("timed out waiting for the rejected launch\n%s", rejected.diagnostics())
	}
	require.Error(t, rejected.err, "enabling forwarding in a --no-host-ports session must fail")
	require.Contains(t, rejected.stderr.String(), "creation fingerprint",
		"the launch must fail with the creation fingerprint mismatch\n%s", rejected.diagnostics())
	require.Empty(t, fixture.listHostMCPSidecars(), "the refused launch must not create a relay sidecar")

	fixture.release(hold.release, holder, "session holder")
	fixture.docker.waitForContainerRemoval()
}

// TestSysboxNewMCPEndpointIsNotForwardedToRunningSession proves a loopback MCP server added to the Codex
// configuration after creation does not grow the session: it stays unreachable and the launch warns, with the
// [host_ports] hint.
func TestSysboxNewMCPEndpointIsNotForwardedToRunningSession(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox host-port growth test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	sentinel := newHostMCPSentinel(t)
	writeHostPortsConfig(t, fixture.project.worktree)
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	holder, hold := fixture.holdSession("mcp-hold")
	writeCodexConfig(t, fixture.project.codexHome, sentinel.port())
	joined := fixture.joinAndProbe("mcp-join", sentinel.port())

	require.Equal(t, "unreachable", joined.observed["127.0.0.1"], "a new MCP endpoint must not be forwarded")
	require.Equal(t, "unreachable", joined.observed["localhost"], "a new MCP endpoint must not be forwarded")
	fixture.releaseAll(hold, holder, joined)
	stderr := joined.process.stderr.String()
	require.Contains(t, stderr, "warning: MCP endpoint ")
	require.Contains(t, stderr, "127.0.0.1:"+sentinel.port()+
		" is forwarded only in a new session; add its port to [host_ports] to forward it now")
	require.NotContains(t, stderr, "Adding host endpoints", "a new MCP endpoint must not be added")
}

// TestSysboxAgentsSafeDirectoryIsReadOnly proves the worktree's existing .agents-safe is mounted read-only, so
// the session cannot edit the launcher configuration.
func TestSysboxAgentsSafeDirectoryIsReadOnly(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox read-only configuration test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	observed, release := fixture.probeAgentsSafeDirectory("agents-safe-readonly")

	require.Equal(t, "denied", observed["write"], "the session must not write into .agents-safe")
	require.Equal(t, "yes", observed["exists"], "the existing .agents-safe must be visible in the session")
	directory := filepath.Join(fixture.project.worktree, projectenv.Directory)
	requireMount(t, fixture.docker.inspectContainer(), directory, directory, false)
	_, err := os.Stat(filepath.Join(directory, "agent-write"))
	require.True(t, os.IsNotExist(err), "a denied write must leave no file on the host")
	release()
}

// TestSysboxAbsentAgentsSafeDirectoryIsCreatedReadOnly proves a worktree without .agents-safe gets an empty
// directory owned by the host user, mounted read-only, so the agent cannot create it.
func TestSysboxAbsentAgentsSafeDirectoryIsCreatedReadOnly(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox read-only configuration test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	directory := filepath.Join(fixture.project.worktree, projectenv.Directory)
	require.NoError(t, os.RemoveAll(directory), "the worktree's .agents-safe must be removed before launch")
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	observed, release := fixture.probeAgentsSafeDirectory("agents-safe-absent")

	require.Equal(t, "denied", observed["write"], "the session must not write into the created .agents-safe")
	require.Equal(t, "yes", observed["exists"], "the launcher must create the missing .agents-safe")
	require.Equal(t, "0", strings.TrimSpace(observed["entries"]), "the created .agents-safe must be empty")
	requireHostOwnership(t, directory)
	requireMount(t, fixture.docker.inspectContainer(), directory, directory, false)
	release()
}

// probeAgentsSafeDirectory runs the read-only probe in a session and returns its report and a function that
// releases the session, so the caller can inspect the container while it lives.
func (fixture *smokeFixture) probeAgentsSafeDirectory(name string) (map[string]string, func()) {
	fixture.t.Helper()
	probe := newProbeArtifacts(fixture.project.worktree, name)
	command := fixture.launcher.start(fixture.project.worktree,
		"bash", "-c", readOnlyProbeScript, "bash", probe.report, probe.ready, probe.release, fixture.project.worktree)
	fixture.waitForFile(probe.ready, command)
	return parseReport(fixture.t, probe.report), func() {
		fixture.release(probe.release, command, "read-only probe")
		fixture.docker.waitForContainerRemoval()
	}
}
