package smoke_test

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
)

// ompProbeScript records what a session sees of OMP state and the host plugins share, the managed installation,
// host runtime endpoints, and session leases. Arguments: report, ready marker, release marker. It runs before any
// OMP process, so every runtime directory it finds missing is one the host's files never reached.
const ompProbeScript = `: > "$1"
report() { printf '%s=%s\n' "$1" "$2" >> "$REPORT"; }
REPORT="$1"
report state_read "$(cat "$HOME/.omp/agent/host-marker.txt" 2>/dev/null || echo unreadable)"
if printf 'from-container' > "$HOME/.omp/agent/container-marker.txt" 2>/dev/null; then
  report state_write ok
else
  report state_write denied
fi
report plugins_read "$(cat "$HOME/.omp/plugins/host-plugin-marker.txt" 2>/dev/null || echo unreadable)"
if printf 'from-container' > "$HOME/.omp/plugins/container-marker.txt" 2>/dev/null; then
  report plugins_write ok
else
  report plugins_write denied
fi
if touch /opt/agents-safe/omp/write-probe 2>/dev/null; then report install_write writable; else report install_write readonly; fi
report manager "$(tr -d '\n' < /opt/agents-safe/omp/manager.json 2>/dev/null || echo missing)"
for name in run/daemon/host.token ssh-control/host.sock; do
  if [[ -e "$HOME/.omp/$name" ]]; then report "visible_$name" yes; else report "visible_$name" no; fi
done
if flock -n "$HOME/.omp/run/session-owners/held.lock" true 2>/dev/null; then report lease_held free; else report lease_held locked; fi
if flock -n "$HOME/.omp/run/session-owners/idle.lock" true 2>/dev/null; then report lease_idle free; else report lease_idle locked; fi
: > "$2"
while [[ ! -e "$3" ]]; do sleep 1; done`

func requireOMPSmoke(t *testing.T, fixture *smokeFixture) {
	t.Helper()
	if _, err := os.Stat(fixture.launcher.ompBinary); err != nil {
		t.Skip("bin/omp-safe is missing; run make build first")
	}
}

// useDefaultOMPLayout removes the XDG data and state variables from the test process, so the launcher resolves the
// default ~/.omp layout whatever the developer's shell exports.
func useDefaultOMPLayout(t *testing.T) {
	t.Helper()
	for _, name := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME"} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
}

// holdHostLock takes flock(2) on path in a host process, as a host OMP holds a session lease, and returns once the
// lock is held. The lock is released when the test ends.
func holdHostLock(t *testing.T, path string) {
	t.Helper()
	flock, err := exec.LookPath("flock")
	if err != nil {
		t.Skip("host flock is missing; install util-linux")
	}
	holder := exec.Command(flock, "--exclusive", path, "bash", "-c", `echo locked; read -r _`)
	stdin, err := holder.StdinPipe()
	require.NoError(t, err, "lock holder stdin must open")
	stdout, err := holder.StdoutPipe()
	require.NoError(t, err, "lock holder stdout must open")
	require.NoError(t, holder.Start(), "host lock holder must start")
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = holder.Wait()
	})
	line := make([]byte, len("locked\n"))
	_, err = io.ReadFull(stdout, line)
	require.NoError(t, err, "host lock holder must report the lock")
	require.Equal(t, "locked\n", string(line))
}

// TestSysboxOMPStateInstallationAndIsolation proves the OMP product boundary on a real Sysbox host: host
// ~/.omp/agent round-trips through the session, host ~/.omp/plugins is shared read-write, the managed installation
// is read-only and answers `omp update` with the manager message, no host OMP runtime endpoint is visible, a lease
// a host process holds is seen as held, a container OMP daemon starts container-locally, and the session writes
// only its own state and installed plugins under host ~/.omp.
func TestSysboxOMPStateInstallationAndIsolation(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox OMP test", goSmokeEnv)
	}
	useDefaultOMPLayout(t)
	fixture := newSmokeFixture(t)
	requireOMPSmoke(t, fixture)
	ompHome := filepath.Join(fixture.project.hostHome, ".omp")
	agentDir := filepath.Join(ompHome, "agent")
	pluginsDir := filepath.Join(ompHome, "plugins")
	leaseDir := filepath.Join(ompHome, "run", "session-owners")
	// A host OMP's runtime endpoints, which must stay outside the session.
	hostDaemon := filepath.Join(ompHome, "run", "daemon", "host.token")
	hostSSH := filepath.Join(ompHome, "ssh-control", "host.sock")
	// auth.encrypt: false keeps omp-safe's keyring warning out of the way.
	writeFile(t, filepath.Join(agentDir, "config.yml"), "auth.encrypt: false\n")
	writeFile(t, filepath.Join(agentDir, "host-marker.txt"), "from-host")
	writeFile(t, filepath.Join(pluginsDir, "host-plugin-marker.txt"), "from-host")
	writeFile(t, hostDaemon, "secret-token")
	writeFile(t, hostSSH, "")
	require.NoError(t, os.MkdirAll(leaseDir, 0o700), "host lease directory must be created")
	writeFile(t, filepath.Join(leaseDir, "idle.lock"), "")
	heldLease := filepath.Join(leaseDir, "held.lock")
	writeFile(t, heldLease, "")
	holdHostLock(t, heldLease)
	writeHostPortsConfig(t, fixture.project.worktree)
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	probe := newProbeArtifacts(fixture.project.worktree, "omp")
	hold := fixture.launcher.start(fixture.project.worktree, "bash", "-c", ompProbeScript, "bash",
		probe.report, probe.ready, probe.release)
	fixture.waitForFile(probe.ready, hold)
	observed := parseReport(t, probe.report)
	require.Equal(t, "from-host", observed["state_read"], "the session must read host ~/.omp/agent")
	require.Equal(t, "ok", observed["state_write"], "the session must write host ~/.omp/agent")
	require.Equal(t, "from-host", observed["plugins_read"], "the session must read host ~/.omp/plugins")
	require.Equal(t, "ok", observed["plugins_write"], "the session must write host ~/.omp/plugins")
	require.Equal(t, "readonly", observed["install_write"], "the OMP installation must be read-only")
	require.Equal(t, `{"manager":"agents-safe","name":"omp-safe update"}`, observed["manager"],
		"the installation must carry the manager marker")
	require.Equal(t, "no", observed["visible_run/daemon/host.token"], "a host OMP daemon file must not be visible")
	require.Equal(t, "no", observed["visible_ssh-control/host.sock"], "a host OMP SSH control socket must not be visible")
	require.Equal(t, "locked", observed["lease_held"], "a lease a host process holds must be locked in the session")
	require.Equal(t, "free", observed["lease_idle"], "an unheld lease must be lockable in the session")
	require.Equal(t, "from-container", readFile(t, filepath.Join(agentDir, "container-marker.txt")),
		"state written in the session must reach the host")
	require.Equal(t, "from-container", readFile(t, filepath.Join(pluginsDir, "container-marker.txt")),
		"plugins written in the session must reach the host")

	inspection := fixture.docker.inspectContainer()
	requireMount(t, inspection, agentDir, agentDir, true)
	requireMount(t, inspection, leaseDir, leaseDir, true)
	requireMount(t, inspection, pluginsDir, pluginsDir, true)
	requireVolumeMount(t, inspection, launcher.OMPInstallationVolume, launcher.OMPInstallationRoot, false)

	version := fixture.launcher.startBinary(fixture.launcher.ompBinary, fixture.project.worktree, true, nil, "--version")
	version.requireExit(t, "omp-safe version")
	require.Regexp(t, `omp/\d+\.\d+\.\d+`, version.stdout.String(), "omp-safe must run the managed OMP binary")
	require.Equal(t, inspection.ID, fixture.docker.inspectContainer().ID, "omp-safe must reuse the held session")

	// The manager marker makes OMP refuse its own update. The exit status is OMP's business; the message is not.
	update := fixture.launcher.startBinary(fixture.launcher.ompBinary, fixture.project.worktree, true, nil, "update")
	select {
	case <-update.done:
	case <-time.After(commandTimeout):
		t.Fatalf("timed out waiting for omp update\n%s", update.diagnostics())
	}
	require.Contains(t, update.stdout.String()+update.stderr.String(), "kept up to date by omp-safe update",
		"omp update in a session must answer with the manager message\n%s", update.diagnostics())

	// `omp ps info` connects to the per-user daemon and starts one when none runs. It needs no credentials and no
	// model: the client writes the daemon token before it spawns the daemon, and the unknown unit then fails the
	// command, whose exit status is OMP's business.
	daemon := fixture.launcher.startBinary(fixture.launcher.ompBinary, fixture.project.worktree, true, nil,
		"ps", "info", "agents-safe-smoke-probe")
	daemon.waitDone(t, "omp ps info")
	inside := fixture.launcher.start(fixture.project.worktree, "bash", "-c",
		`if [[ -f "$HOME/.omp/run/daemon/token" ]]; then echo daemon_token=container; else echo daemon_token=missing; fi`)
	inside.requireExit(t, "container daemon probe")
	require.Contains(t, inside.stdout.String(), "daemon_token=container",
		"omp ps must start a container-local daemon\n%s\n%s", daemon.diagnostics(), inside.diagnostics())

	// Nothing a container OMP process publishes may land in the host's runtime directories.
	requireDirEntries(t, filepath.Join(ompHome, "run", "daemon"), "host.token")
	requireDirEntries(t, filepath.Join(ompHome, "ssh-control"), "host.sock")
	requireDirEntries(t, filepath.Join(ompHome, "run"), "daemon", "session-owners")
	requireDirEntries(t, ompHome, "agent", "plugins", "run", "ssh-control")
	// No credential-free OMP command stages a cache file in v19.4.9: touch-hook files are staged only for tool runs
	// in an agent session. This check therefore guards only against a cache write at startup; it does not prove that
	// container OMP resolves its cache under <home>/.cache/omp.
	_, err := os.Stat(filepath.Join(agentDir, "cache"))
	require.True(t, os.IsNotExist(err), "container OMP must not create its cache in host ~/.omp/agent: %v", err)

	fixture.release(probe.release, hold, "OMP probe hold command")
	fixture.docker.waitForContainerRemoval()
	requireHostOwnership(t, agentDir, leaseDir)
}

// TestSysboxOMPSharesSessionsWithOtherLaunchers proves the one-set contract for omp-safe with codex-safe: each
// enters a session the other created, in both orders, with no per-product configuration. The session codex-safe
// creates is kept, so omp-safe restarts that same container; the one omp-safe creates is kept the same way.
func TestSysboxOMPSharesSessionsWithOtherLaunchers(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox OMP test", goSmokeEnv)
	}
	for _, testCase := range []struct{ creator, joiner string }{
		{"codex-safe", "omp-safe"},
		{"omp-safe", "codex-safe"},
	} {
		t.Run(testCase.creator+" then "+testCase.joiner, func(t *testing.T) {
			useDefaultOMPLayout(t)
			fixture := newSmokeFixture(t)
			requireOMPSmoke(t, fixture)
			if _, err := os.Stat(fixture.launcher.productBinary); err != nil {
				t.Skip("bin/codex-safe is missing; run make build first")
			}
			writeFile(t, filepath.Join(fixture.project.hostHome, ".omp", "agent", "config.yml"), "auth.encrypt: false\n")
			writeHostPortsConfig(t, fixture.project.worktree)
			t.Cleanup(func() { fixture.removeHostMCPSidecars() })

			created := fixture.launcher.startBinaryWithFlags(fixture.launcher.binaryNamed(testCase.creator),
				fixture.project.worktree, true, []string{"--keep-container"}, true, nil, launcherCommand(testCase.creator)...)
			created.requireExit(t, testCase.creator+" creator")
			creatorID := fixture.docker.waitForContainerStop().ID

			joined := fixture.launcher.startBinary(fixture.launcher.binaryNamed(testCase.joiner),
				fixture.project.worktree, true, nil, launcherCommand(testCase.joiner)...)
			joined.requireExit(t, testCase.joiner+" joiner")
			require.NotEmpty(t, strings.TrimSpace(joined.stdout.String()),
				"%s must run its command in the shared session\n%s", testCase.joiner, joined.diagnostics())
			require.Contains(t, joined.stderr.String(), "restarting persistent session container",
				"%s must restart the kept session\n%s", testCase.joiner, joined.diagnostics())
			require.Equal(t, creatorID, fixture.docker.inspectContainer().ID,
				"%s must join the container %s created, not replace it\n%s",
				testCase.joiner, testCase.creator, joined.diagnostics())
		})
	}
}

// requireDirEntries asserts that a host directory holds exactly the named entries.
func requireDirEntries(t *testing.T, directory string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	require.NoError(t, err, "host directory %q must be readable", directory)
	found := make([]string, 0, len(entries))
	for _, entry := range entries {
		found = append(found, entry.Name())
	}
	require.ElementsMatch(t, names, found, "host directory %q must hold only what the host put there", directory)
}
