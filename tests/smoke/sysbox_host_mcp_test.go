package smoke_test

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// hostMCPSentinel is a host loopback server standing in for a Codex MCP server. It binds 127.0.0.1
// only, so a container without the two-hop forward cannot reach it, and answers one request line
// with one response line so the byte path is assertable from inside the container.
type hostMCPSentinel struct {
	listener net.Listener
	response string
}

func newHostMCPSentinel(t *testing.T) *hostMCPSentinel {
	t.Helper()
	sentinel, err := listenHostMCPSentinel(t, "127.0.0.1:0")
	require.NoError(t, err, "the host MCP sentinel must bind loopback")
	return sentinel
}

// listenHostMCPSentinel binds the sentinel at address and reports a bind failure to the caller, so a test that
// needs one fixed port can skip when the host already uses it.
func listenHostMCPSentinel(t *testing.T, address string) (*hostMCPSentinel, error) {
	t.Helper()
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	sentinel := &hostMCPSentinel{
		listener: listener,
		response: fmt.Sprintf("mcp-%d", time.Now().UnixNano()%1_000_000),
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer connection.Close()
				_ = connection.SetDeadline(time.Now().Add(30 * time.Second))
				if _, err := bufio.NewReader(connection).ReadString('\n'); err != nil {
					return
				}
				_, _ = fmt.Fprintf(connection, "%s\n", sentinel.response)
			}()
		}
	}()
	return sentinel, nil
}

func (sentinel *hostMCPSentinel) port() string {
	_, port, _ := net.SplitHostPort(sentinel.listener.Addr().String())
	return port
}

// writeCodexConfig writes a config.toml into the fixture's Codex home with one loopback MCP server.
func writeCodexConfig(t *testing.T, codexHome, port string) {
	t.Helper()
	config := fmt.Sprintf("[mcp_servers.smoke]\nurl = \"http://127.0.0.1:%s/mcp\"\n", port)
	require.NoError(t, os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(config), 0o600),
		"the Codex config.toml must be written")
}

// probeMCP is the container command: connect to the exact loopback address the URL names, using
// bash's own /dev/tcp so no extra package is required, and record the sentinel's reply.
//
// The connection runs in a subshell. A failed /dev/tcp redirect is a fatal error for the shell that
// runs it, so isolating it in `( ... )` keeps a refused connection -- the expected --no-host-ports
// outcome -- from killing the whole script before it records the result and waits for release.
func probeMCP(port string) string {
	return fmt.Sprintf(`reply=$( (exec 3<>/dev/tcp/127.0.0.1/%[1]s && printf 'ping\n' >&3 && IFS= read -r line <&3 && printf '%%s' "$line") 2>/dev/null )
if [[ -n "$reply" ]]; then
  printf 'result=%%s\n' "$reply" > "$1"
else
  printf 'result=unreachable\n' > "$1"
fi
: > "$2"
while [[ ! -e "$3" ]]; do sleep 1; done`, port)
}

// probeLoopbackNames is the container command for a forwarded host port: it connects to the port through each
// loopback name a client may use and records one `<name>=<reply|unreachable>` line per name, so both
// 127.0.0.1 and localhost are proven. bash's /dev/tcp tries every address `localhost` resolves to.
func probeLoopbackNames(port string, names ...string) string {
	return fmt.Sprintf(`: > "$1"
for name in %[2]s; do
  reply=$( (exec 3<>/dev/tcp/$name/%[1]s && printf 'ping\n' >&3 && IFS= read -r line <&3 && printf '%%s' "$line") 2>/dev/null )
  printf '%%s=%%s\n' "$name" "${reply:-unreachable}" >> "$1"
done
: > "$2"
while [[ ! -e "$3" ]]; do sleep 1; done`, port, strings.Join(names, " "))
}

// writeHostPortsConfig writes the tracked common.toml of a checkout with one [host_ports] section holding the
// given `name = port` entries. No entry writes an explicit empty section, which forwards nothing and cancels
// the built-in port.
func writeHostPortsConfig(t *testing.T, root string, entries ...string) {
	t.Helper()
	content := "[host_ports]\n"
	for _, entry := range entries {
		content += entry + "\n"
	}
	writeFile(t, filepath.Join(root, projectenv.Directory, projectenv.CommonConfigName), content)
}

// startAgentsRaw runs agents-safe with arbitrary leading arguments, so a test can place --no-host-ports
// before the project separator.
func (launcher *launcherHarness) startAgentsRaw(arguments ...string) *launcherProcess {
	launcher.t.Helper()
	process := exec.Command(launcher.agentsBinary, arguments...)
	process.Env = launcher.launcherEnv(nil)
	running := &launcherProcess{command: process, done: make(chan struct{})}
	process.Stdout = &running.stdout
	process.Stderr = &running.stderr
	require.NoError(launcher.t, process.Start(), "agents-safe must start: %v", arguments)
	go func() {
		running.err = process.Wait()
		close(running.done)
	}()
	return running
}

// TestSysboxHostMCPForwardsLoopbackServer is the decisive end-to-end proof: an enabled loopback MCP
// server in the base config.toml answers inside the container at the same address its URL names,
// through the container forwarder and the confined host relay sidecar.
func TestSysboxHostMCPForwardsLoopbackServer(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox host-MCP test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	sentinel := newHostMCPSentinel(t)
	writeCodexConfig(t, fixture.project.codexHome, sentinel.port())
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	report := filepath.Join(fixture.project.worktree, "host-mcp.report")
	ready := filepath.Join(fixture.project.worktree, "host-mcp.ready")
	release := filepath.Join(fixture.project.worktree, "host-mcp.release")
	command := fixture.launcher.startAgents(
		fixture.project.worktree,
		"bash", "-c", probeMCP(sentinel.port()), "bash", report, ready, release,
	)
	fixture.waitForFile(ready, command)

	observed := parseReport(t, report)
	require.Equal(t, sentinel.response, observed["result"],
		"the container must reach the host MCP server at the address its URL names, through both hops")

	// Security gate: the sidecar shares only the host network namespace and is otherwise fully
	// confined. Every other property is what keeps this one boundary widening from becoming more.
	sidecar := fixture.requireOneHostMCPSidecar()
	require.Equal(t, "host", string(sidecar.HostConfig.NetworkMode), "the sidecar shares the host network namespace")
	require.True(t, sidecar.HostConfig.ReadonlyRootfs, "the sidecar has a read-only root filesystem")
	require.Contains(t, []string(sidecar.HostConfig.CapDrop), "ALL", "the sidecar drops every capability")
	require.Contains(t, sidecar.HostConfig.SecurityOpt, "no-new-privileges", "the sidecar carries no-new-privileges")
	require.False(t, sidecar.HostConfig.Privileged, "the sidecar is never privileged")
	require.NotEqual(t, "sysbox-runc", sidecar.HostConfig.Runtime, "the sidecar takes the Docker default runtime")
	require.Len(t, sidecar.Mounts, 1, "the sidecar receives exactly one mount")
	for _, mount := range sidecar.Mounts {
		require.NotContains(t, mount.Source, "docker.sock", "the sidecar never receives a Docker socket")
	}
	require.Equal(t, "true", sidecar.Config.Labels["agents-safe.host-mcp-sidecar"], "the sidecar carries its role label")
	require.NotEqual(t, "true", sidecar.Config.Labels["agents-safe.managed"],
		"the sidecar must not carry the managed label reserved for session containers")

	// The session container itself is unchanged: it shares no host namespace and stays under Sysbox.
	session := fixture.docker.inspectContainer()
	require.NotEqual(t, "host", string(session.HostConfig.NetworkMode),
		"the session container never shares the host network")
	require.Equal(t, "sysbox-runc", session.HostConfig.Runtime, "the session container still runs under Sysbox")

	fixture.release(release, command, "host-MCP forwarding command")
	fixture.docker.waitForContainerRemoval()
}

// TestSysboxHostMCPNoHostPortsMakesSentinelUnreachable proves --no-host-ports forwards nothing: the same
// loopback sentinel is unreachable from inside the container, and no sidecar is created.
func TestSysboxHostMCPNoHostPortsMakesSentinelUnreachable(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox host-MCP test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	sentinel := newHostMCPSentinel(t)
	writeCodexConfig(t, fixture.project.codexHome, sentinel.port())
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	report := filepath.Join(fixture.project.worktree, "no-host-ports.report")
	ready := filepath.Join(fixture.project.worktree, "no-host-ports.ready")
	release := filepath.Join(fixture.project.worktree, "no-host-ports.release")
	command := fixture.launcher.startAgentsRaw(
		"--no-host-ports", "--project", fixture.project.worktree, "--image", goSmokeImage, "--",
		"bash", "-c", probeMCP(sentinel.port()), "bash", report, ready, release,
	)
	fixture.waitForFile(ready, command)

	observed := parseReport(t, report)
	require.Equal(t, "unreachable", observed["result"],
		"--no-host-ports must leave the host MCP server unreachable from the container")
	require.Empty(t, fixture.listHostMCPSidecars(), "--no-host-ports must create no relay sidecar")

	fixture.release(release, command, "no-host-ports command")
	fixture.docker.waitForContainerRemoval()
}

// TestSysboxHostPortsNoHostPortsMakesConfiguredPortUnreachable proves --no-host-ports also disables a port
// from a [host_ports] section: the stub server stays unreachable on both loopback names, the session records
// no endpoint for it, and no relay sidecar exists.
func TestSysboxHostPortsNoHostPortsMakesConfiguredPortUnreachable(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox host-ports test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	sentinel := newHostMCPSentinel(t)
	writeHostPortsConfig(t, fixture.project.worktree, "llm = "+sentinel.port())
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	report := filepath.Join(fixture.project.worktree, "no-host-ports-llm.report")
	ready := filepath.Join(fixture.project.worktree, "no-host-ports-llm.ready")
	release := filepath.Join(fixture.project.worktree, "no-host-ports-llm.release")
	command := fixture.launcher.startAgentsRaw(
		"--no-host-ports", "--project", fixture.project.worktree, "--image", goSmokeImage, "--",
		"bash", "-c", probeLoopbackNames(sentinel.port(), "127.0.0.1", "localhost"), "bash", report, ready, release,
	)
	fixture.waitForFile(ready, command)

	observed := parseReport(t, report)
	require.Equal(t, "unreachable", observed["127.0.0.1"],
		"--no-host-ports must leave a configured host port unreachable on 127.0.0.1")
	require.Equal(t, "unreachable", observed["localhost"],
		"--no-host-ports must leave a configured host port unreachable on localhost")
	require.Empty(t, fixture.listHostMCPSidecars(), "--no-host-ports must create no relay sidecar")
	require.NotContains(t, fixture.docker.inspectContainer().Config.Labels["agents-safe.host-mcp"], "localhost:"+sentinel.port(),
		"--no-host-ports must record no forwarded endpoint for the configured port")

	fixture.release(release, command, "no-host-ports configured-port command")
	fixture.docker.waitForContainerRemoval()
}

// TestSysboxHostPortsBuiltinOllamaPort proves the built-in default: with no [host_ports] section in any
// configuration file, a stub server on host port 11434 answers inside the container. The test skips when the
// host already uses that port, because the built-in port cannot be moved.
func TestSysboxHostPortsBuiltinOllamaPort(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox host-ports test", goSmokeEnv)
	}
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		t.Skip("the built-in host port needs XDG_RUNTIME_DIR for the relay channel; the launcher forwards nothing without it")
	}
	sentinel, err := listenHostMCPSentinel(t, "127.0.0.1:"+strconv.Itoa(projectenv.BuiltinHostPort))
	if err != nil {
		t.Skipf("host port %d is already in use, so the built-in port cannot be probed: %v", projectenv.BuiltinHostPort, err)
	}
	fixture := newSmokeFixture(t)
	// The fixture cancels the built-in port with an explicit empty section; this test needs it back.
	for _, root := range []string{fixture.project.primary, fixture.project.worktree} {
		require.NoError(t, os.Remove(filepath.Join(root, projectenv.Directory, projectenv.CommonConfigName)),
			"the fixture's empty [host_ports] section must be removed to restore the built-in default")
	}
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	port := strconv.Itoa(projectenv.BuiltinHostPort)
	report := filepath.Join(fixture.project.worktree, "builtin-port.report")
	ready := filepath.Join(fixture.project.worktree, "builtin-port.ready")
	release := filepath.Join(fixture.project.worktree, "builtin-port.release")
	command := fixture.launcher.start(fixture.project.worktree,
		"bash", "-c", probeLoopbackNames(port, "127.0.0.1", "localhost"), "bash", report, ready, release)
	fixture.waitForFile(ready, command)

	observed := parseReport(t, report)
	require.Equal(t, sentinel.response, observed["127.0.0.1"], "the built-in port must answer on 127.0.0.1")
	require.Equal(t, sentinel.response, observed["localhost"], "the built-in port must answer on localhost")
	require.Contains(t, fixture.docker.inspectContainer().Config.Labels["agents-safe.host-mcp"], "localhost:"+port,
		"the session label must record the built-in endpoint")
	fixture.requireOneHostMCPSidecar()

	fixture.release(release, command, "built-in host-port command")
	require.Contains(t, command.stderr.String(),
		"Forwarding host endpoints: host_ports:"+projectenv.BuiltinHostPortName+" -> localhost:"+port,
		"the launcher must announce the built-in port")
	fixture.docker.waitForContainerRemoval()
}

func (fixture *smokeFixture) requireOneHostMCPSidecar() container.InspectResponse {
	fixture.t.Helper()
	var sidecar container.InspectResponse
	require.Eventually(fixture.t, func() bool {
		ids := fixture.listHostMCPSidecars()
		if len(ids) != 1 {
			return false
		}
		inspection, err := fixture.docker.client.ContainerInspect(fixture.docker.ctx, ids[0])
		if err != nil {
			return false
		}
		sidecar = inspection
		return true
	}, 30*time.Second, 100*time.Millisecond, "exactly one host-MCP sidecar must be running")
	return sidecar
}

// listHostMCPSidecars returns only this fixture's own sidecars, filtered by the project path and
// host UID it was created for. A test must never touch another project's forwarding session, which
// may be live on a shared developer machine.
func (fixture *smokeFixture) listHostMCPSidecars() []string {
	fixture.t.Helper()
	items, err := fixture.docker.client.ContainerList(fixture.docker.ctx, container.ListOptions{
		All: true,
		Filters: filters.NewArgs(
			filters.Arg("label", "agents-safe.host-mcp-sidecar=true"),
			filters.Arg("label", "agents-safe.project-path="+fixture.project.worktree),
			filters.Arg("label", "agents-safe.host-uid="+strconv.Itoa(os.Getuid())),
		),
	})
	require.NoError(fixture.t, err, "host-MCP sidecars must be listable")
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

// removeHostMCPSidecars removes only this fixture's own sidecars and only the channel directories
// under this project's key. It never removes the shared channel root, which belongs to every project
// of the invoking user.
func (fixture *smokeFixture) removeHostMCPSidecars() {
	for _, id := range fixture.listHostMCPSidecars() {
		_ = fixture.docker.client.ContainerRemove(fixture.docker.ctx, id, container.RemoveOptions{Force: true})
	}
	if runtimeDir := os.Getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
		projectKey := launcher.ProjectKey(os.Getuid(), fixture.project.worktree)
		_ = os.RemoveAll(filepath.Join(runtimeDir, "agents-safe", projectKey))
	}
}
