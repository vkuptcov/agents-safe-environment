package smoke_test

import (
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestSysboxSessionServiceAccess exercises the host/session and nested-Docker boundaries through
// the public launcher. The in-session services start after the network rules are installed.
func TestSysboxSessionServiceAccess(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox service-access test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	ready := filepath.Join(fixture.project.worktree, "service-access.ready")
	ruleset := filepath.Join(fixture.project.worktree, "service-access.input-rules")
	release := filepath.Join(fixture.project.worktree, "service-access.release")
	nestedLoopback := "service-access-loopback"
	nestedWildcard := "service-access-wildcard"
	nestedPrivate := "service-access-private"
	nestedUDP := "service-access-udp"

	script := `set -euo pipefail
ready=$1; release=$2; image=$3; loopback_name=$4; wildcard_name=$5; private_name=$6; ruleset=$7; udp_name=$8
node -e 'const net=require("net"); for (const [host,port] of [["127.0.0.1",18080],["0.0.0.0",18081]]) net.createServer(s=>s.end(s.remoteAddress)).listen(port,host); const udp=require("dgram").createSocket("udp4"); udp.on("message",(m,r)=>udp.send(r.address,r.port,r.address)); udp.bind(18085,"127.0.0.1")' &
node_pid=$!
trap 'docker rm -f "$loopback_name" "$wildcard_name" "$private_name" "$udp_name" >/dev/null 2>&1 || true; kill "$node_pid" 2>/dev/null || true' EXIT
docker run -d --rm --name "$loopback_name" --hostname "$loopback_name" -p 127.0.0.1:18082:80 "$image" nc -lk -p 80 -e /bin/hostname >/dev/null
docker run -d --rm --name "$wildcard_name" --hostname "$wildcard_name" -p 0.0.0.0:18083:80 "$image" nc -lk -p 80 -e /bin/hostname >/dev/null
docker run -d --rm --name "$private_name" --hostname "$private_name" "$image" nc -lk -p 18084 -e /bin/hostname >/dev/null
docker run -d --rm --name "$udp_name" --hostname "$udp_name" -p 127.0.0.1:18086:80/udp "$image" sh -c 'while true; do nc -u -l -p 80 -e /bin/hostname; done' >/dev/null
sudo iptables -t filter -S INPUT > "$ruleset"
: > "$ready"
while [[ ! -e "$release" ]]; do sleep 1; done`
	process := fixture.launcher.start(
		fixture.project.worktree, "bash", "-c", script, "bash",
		ready, release, nestedImage, nestedLoopback, nestedWildcard, nestedPrivate, ruleset, nestedUDP,
	)
	fixture.waitForFile(ready, process)
	defer fixture.release(release, process, "service access command")

	inspection := fixture.docker.inspectContainer()
	bridge := inspection.NetworkSettings.Networks["bridge"]
	require.NotNil(t, bridge, "managed session must use Docker's bridge network")
	address := bridge.IPAddress
	require.NotEmpty(t, address, "managed session must have a bridge IPv4 address")

	for _, probe := range []struct {
		port int
		want string
	}{
		{18080, "127.0.0.1"},
		{18081, "127.0.0.1"},
		{18082, nestedLoopback},
		{18083, nestedWildcard},
	} {
		addressAndPort := net.JoinHostPort(address, strconv.Itoa(probe.port))
		require.Eventually(t, func() bool {
			connection, err := net.DialTimeout("tcp", addressAndPort, 2*time.Second)
			if err != nil {
				return false
			}
			defer connection.Close()
			_ = connection.SetReadDeadline(time.Now().Add(2 * time.Second))
			body, err := io.ReadAll(connection)
			return err == nil && strings.TrimSpace(string(body)) == probe.want
		}, 30*time.Second, 200*time.Millisecond, "host must receive %q from %s", probe.want, addressAndPort)
	}

	for _, probe := range []struct {
		port int
		want string
	}{
		{18085, "127.0.0.1"},
		{18086, nestedUDP},
	} {
		addressAndPort := net.JoinHostPort(address, strconv.Itoa(probe.port))
		require.Eventually(t, func() bool {
			return udpExchange(addressAndPort) == probe.want
		}, 30*time.Second, 200*time.Millisecond, "host must receive UDP %q from %s", probe.want, addressAndPort)
	}

	// The nested container publishes nothing, so its port stays inside its own namespace. The
	// translation must not invent a path to it.
	private := net.JoinHostPort(address, "18084")
	connection, err := net.DialTimeout("tcp", private, 2*time.Second)
	if err == nil {
		_ = connection.Close()
		t.Fatalf("unpublished nested port answered at %s", private)
	}

	// route_localnet makes the kernel deliver anything addressed to 127.0.0.0/8 on the ingress
	// device, whatever the NAT rules say, so the filter guard is the only thing keeping a sibling
	// container on the host bridge out of this session's loopback services.
	inputRules, err := os.ReadFile(ruleset)
	require.NoError(t, err, "the session must record its filter INPUT chain")
	require.Regexp(t, `-A INPUT ! -s [0-9.]+/32 -d 127\.0\.0\.0/8 -i \w+ -j DROP`, string(inputRules),
		"the session must drop non-gateway traffic to its loopback range\n%s", inputRules)

	show := exec.Command(fixture.launcher.agentsBinary, "show", "--project", fixture.project.worktree)
	show.Env = fixture.launcher.launcherEnv(nil)
	shown, err := show.CombinedOutput()
	require.NoError(t, err, "show must exit 0 while the session is held\n%s", shown)
	quoted := regexp.QuoteMeta(address)
	for _, pattern := range []string{
		`tcp\s+` + quoted + `:18080\s`,
		`udp\s+` + quoted + `:18085\s`,
		quoted + `:18082\s+` + nestedLoopback + ` \(nested container\)`,
		`udp\s+` + quoted + `:18086\s+` + nestedUDP + ` \(nested container\)`,
	} {
		require.Regexp(t, pattern, string(shown), "show output must list the service")
	}
	require.NotContains(t, string(shown), ":18084", "show must not list the unpublished nested port")
	require.NotContains(t, string(shown), "agents-safe-ses", "show must hide the session supervisor")

	require.Empty(t, inspection.NetworkSettings.Ports, "the session must not publish any host port")
	require.Empty(t, inspection.HostConfig.PortBindings, "the session must not request any host port binding")
	hostSysctl, err := os.ReadFile("/proc/sys/net/ipv4/conf/docker0/route_localnet")
	require.NoError(t, err, "the host bridge sysctl must be readable to prove it stayed off")
	require.Equal(t, "0", strings.TrimSpace(string(hostSysctl)),
		"route_localnet must stay disabled on the host bridge")
}

// udpExchange sends one datagram and returns the trimmed reply, or "" when none arrives in time.
func udpExchange(address string) string {
	connection, err := net.Dial("udp", address)
	if err != nil {
		return ""
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := connection.Write([]byte("ping\n")); err != nil {
		return ""
	}
	buffer := make([]byte, 512)
	count, err := connection.Read(buffer)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(buffer[:count]))
}
