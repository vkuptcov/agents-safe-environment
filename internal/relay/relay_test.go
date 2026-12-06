package relay_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/mcpchannel"
	"github.com/vkuptcov/agents-safe-environment/internal/relay"
)

const testBound = 10 * time.Second

// sentinel is a stand-in host MCP server. It answers a request line with a response line, so the
// byte path is assertable in both directions and a half-close is required to complete it.
type sentinel struct {
	listener net.Listener
	dialed   atomic.Int64
}

func newSentinel(t *testing.T) *sentinel {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err, "the sentinel must bind loopback")
	server := &sentinel{listener: listener}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			server.dialed.Add(1)
			go func() {
				defer connection.Close()
				// Read to EOF, not to a newline: the reply is written only after the peer half-closes,
				// so a forwarder that failed to propagate the half-close would hang here and the
				// round trip would time out. This is what makes the half-close assertable.
				request, err := io.ReadAll(connection)
				if err != nil {
					return
				}
				_, _ = fmt.Fprintf(connection, "echo:%s", strings.TrimSpace(string(request)))
			}()
		}
	}()
	return server
}

func (server *sentinel) address() string { return server.listener.Addr().String() }

// shortRoot returns a temporary directory with a deliberately short path.
//
// A Unix socket path cannot exceed 108 bytes, and t.TempDir() embeds the test's own name, so a
// descriptive test name is enough on its own to push control.sock past the limit and fail the bind
// with an opaque "invalid argument". The launcher validates this budget for real at preflight.
func shortRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("", "cs")
	require.NoError(t, err, "the short temporary root must be created")
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	return root
}

// generation creates an owned generation directory, as the launcher would.
func generation(t *testing.T) string {
	t.Helper()
	path := filepath.Join(shortRoot(t), "g-0123456789abcdef")
	require.NoError(t, os.Mkdir(path, 0o700), "the generation directory must be created 0700")
	return path
}

// start runs a relay and returns its generation plus the error it eventually exits with.
func start(t *testing.T, config relay.Config) (context.CancelFunc, <-chan error) {
	t.Helper()
	if config.InitialLeaseTimeout == 0 {
		config.InitialLeaseTimeout = testBound
	}
	config.Log = log.New(io.Discard, "", 0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- relay.Run(ctx, config) }()
	t.Cleanup(cancel)
	return cancel, done
}

// awaitFile waits for the relay to publish a socket.
func awaitFile(t *testing.T, path string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := os.Lstat(path)
		return err == nil
	}, testBound, 5*time.Millisecond, "%s must appear", path)
}

func controlPath(generationDir string) string {
	return filepath.Join(generationDir, mcpchannel.ControlSocketName)
}

// leaseConn is the lease connection `serve` holds, with the frame reader it needs for the list.
type leaseConn struct {
	net.Conn
	reader *bufio.Reader
}

// lease opens the single lease connection `serve` holds for the session's life. It sends the role
// byte only; the list and the status are exchanged by the helpers below.
func lease(t *testing.T, generationDir string) *leaseConn {
	t.Helper()
	connection, err := net.Dial("unix", controlPath(generationDir))
	require.NoError(t, err, "the lease must connect")
	_, err = connection.Write([]byte{mcpchannel.RoleLease})
	require.NoError(t, err, "the lease must send its role byte")
	return &leaseConn{Conn: connection, reader: bufio.NewReader(connection)}
}

// leaseReady opens a lease, reads the list, and reports an empty status, so the channel is ready.
func leaseReady(t *testing.T, generationDir string) *leaseConn {
	t.Helper()
	holder := lease(t, generationDir)
	holder.list(t)
	holder.report(t, mcpchannel.Status{})
	return holder
}

// list reads the endpoint list the relay sends right after the role byte.
func (holder *leaseConn) list(t *testing.T) mcpchannel.EndpointList {
	t.Helper()
	_ = holder.SetReadDeadline(time.Now().Add(testBound))
	var list mcpchannel.EndpointList
	require.NoError(t, mcpchannel.ReadFrame(holder.reader, &list), "the relay must send the endpoint list")
	_ = holder.SetReadDeadline(time.Time{})
	return list
}

// report sends one status frame, as `serve` does after binding and after each retry change.
func (holder *leaseConn) report(t *testing.T, status mcpchannel.Status) {
	t.Helper()
	require.NoError(t, mcpchannel.WriteFrame(holder, status), "the status must be written")
}

// socketFor is the endpoint socket path inside the generation.
func socketFor(generationDir string, address string) string {
	return filepath.Join(generationDir, mcpchannel.SocketNameFor(address))
}

// probe asks the channel whether it is ready, as a launcher does.
func probe(t *testing.T, generationDir string) bool {
	t.Helper()
	ready, _ := probeStatus(t, generationDir)
	return ready
}

// probeStatus is probe plus the status frame that follows a ready answer. It speaks the wire itself, so a relay
// that answered bare Ready, or anything but ReadyWithStatus and NotReady, fails the test instead of passing as a
// bool.
func probeStatus(t *testing.T, generationDir string) (bool, mcpchannel.Status) {
	t.Helper()
	connection, err := net.DialTimeout("unix", controlPath(generationDir), testBound)
	require.NoError(t, err, "the control socket must accept a probe")
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(testBound))
	_, err = connection.Write([]byte{mcpchannel.RoleProbe})
	require.NoError(t, err, "the probe role must be written")
	reader := bufio.NewReader(connection)
	reply, err := reader.ReadByte()
	require.NoError(t, err, "the probe must get an answer")
	switch reply {
	case mcpchannel.ReadyWithStatus:
		var status mcpchannel.Status
		require.NoError(t, mcpchannel.ReadFrame(reader, &status), "the status frame must follow")
		return true, status
	case mcpchannel.NotReady:
		return false, mcpchannel.Status{}
	}
	require.Failf(t, "unexpected probe reply", "reply byte = %q, want %q or %q",
		reply, mcpchannel.ReadyWithStatus, mcpchannel.NotReady)
	return false, mcpchannel.Status{}
}

// nonce drives the byte path: through an endpoint socket, out to the sentinel, and back.
func nonce(t *testing.T, socket string, request string) string {
	t.Helper()
	connection, err := net.Dial("unix", socket)
	require.NoError(t, err, "the endpoint socket must accept a connection")
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(testBound))
	_, err = fmt.Fprintf(connection, "%s\n", request)
	require.NoError(t, err, "the request must be written")
	// The half-close is what lets the sentinel finish reading and answer.
	require.NoError(t, connection.(*net.UnixConn).CloseWrite(), "the write side must half-close")
	answer, err := io.ReadAll(connection)
	require.NoError(t, err, "the response must be readable")
	return strings.TrimSpace(string(answer))
}

func TestRelayCopiesBytesBothWaysWithHalfClose(t *testing.T) {
	server := newSentinel(t)
	generationDir := generation(t)
	_, done := start(t, relay.Config{Generation: generationDir, Endpoints: []string{server.address()}})
	awaitFile(t, controlPath(generationDir))

	socket := socketFor(generationDir, server.address())
	require.Equal(t, "echo:request-nonce", nonce(t, socket, "request-nonce"),
		"the relay must copy the request out and the response back")

	holder := leaseReady(t, generationDir)
	require.NoError(t, holder.Close(), "the lease must close")
	require.NoError(t, <-done, "lease EOF ends the relay cleanly")
}

// A failed bind must publish nothing: control.sock is bound last, so no launcher can mistake a
// failed attempt for a ready channel.
//
// The failure is a real one the launcher's own path-length preflight exists to prevent: the
// generation directory is sized so an endpoint socket name (14 characters, a digest) overflows the
// 108-byte sockaddr_un limit while control.sock (12 characters) would still fit. The digest name is
// longer than control.sock, so the failure can no longer fall between the two binds.
func TestRelayFailedBindPublishesNothing(t *testing.T) {
	root, err := os.MkdirTemp("", "cs")
	require.NoError(t, err, "the short root must be created")
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	// len(dir)+1+14 >= 108 while len(dir)+1+12 < 108 holds for len(dir) = 93.
	const generationLength = 93
	pad := generationLength - len(root) - 1 // minus the separator before the generation name
	require.Positive(t, pad, "the temp root is unexpectedly long: %d", len(root))
	generationDir := filepath.Join(root, "g"+strings.Repeat("x", pad-1))
	require.Len(t, generationDir, generationLength, "the generation path must be sized exactly")
	require.NoError(t, os.Mkdir(generationDir, 0o700), "the sized generation directory must be created")

	require.GreaterOrEqual(t, len(socketFor(generationDir, "127.0.0.1:1")), 108,
		"the endpoint socket must overflow the limit")
	require.Less(t, len(controlPath(generationDir)), 108, "control.sock alone would fit")

	err = relay.Run(context.Background(), relay.Config{
		Generation:          generationDir,
		Endpoints:           []string{"127.0.0.1:1"},
		InitialLeaseTimeout: testBound,
		Log:                 log.New(io.Discard, "", 0),
	})
	require.Error(t, err, "a failed bind must exit nonzero")
	require.Contains(t, err.Error(), "endpoint socket", "the failure is the endpoint-socket bind")

	require.NoFileExists(t, controlPath(generationDir), "control.sock is never published on a failed bind")
	require.DirExists(t, generationDir, "a failed attempt preserves the generation directory")
}

// A non-socket entry where an endpoint socket belongs fails startup and is never removed, because a
// live session's directory is bind-mounted here and deleting an unrecognized entry is not the
// relay's call.
func TestRelayRefusesToRemoveANonSocketEntry(t *testing.T) {
	generationDir := generation(t)
	intruder := socketFor(generationDir, "127.0.0.1:1")
	require.NoError(t, os.Mkdir(intruder, 0o700), "a non-socket entry must occupy the endpoint path")

	err := relay.Run(context.Background(), relay.Config{
		Generation:          generationDir,
		Endpoints:           []string{"127.0.0.1:1"},
		InitialLeaseTimeout: testBound,
		Log:                 log.New(io.Discard, "", 0),
	})
	require.Error(t, err, "an unexpected non-socket entry must fail startup")
	require.Contains(t, err.Error(), "non-socket", "the diagnostic names the unexpected entry")
	require.DirExists(t, intruder, "the relay never removes an entry it does not recognize")
}

func TestRelayProbeReportsNotReadyUntilTheLeaseExists(t *testing.T) {
	server := newSentinel(t)
	generationDir := generation(t)
	_, done := start(t, relay.Config{Generation: generationDir, Endpoints: []string{server.address()}})
	awaitFile(t, controlPath(generationDir))

	require.False(t, probe(t, generationDir), "a bound channel with no lease is not ready")
	holder := leaseReady(t, generationDir)
	require.Eventually(t, func() bool { return probe(t, generationDir) },
		testBound, 5*time.Millisecond, "the channel is ready once the lease exists")

	// Readiness never touches a host MCP server: probing a data socket would hand the real server a
	// connection that immediately closes.
	require.Zero(t, server.dialed.Load(), "no readiness check may dial a host MCP endpoint")

	require.NoError(t, holder.Close(), "the lease must close")
	require.NoError(t, <-done, "lease EOF ends the relay cleanly")
}

func TestRelayRefusesASecondLeaseWhileOneIsHeld(t *testing.T) {
	server := newSentinel(t)
	generationDir := generation(t)
	_, done := start(t, relay.Config{Generation: generationDir, Endpoints: []string{server.address()}})
	awaitFile(t, controlPath(generationDir))

	holder := leaseReady(t, generationDir)
	require.Eventually(t, func() bool { return probe(t, generationDir) },
		testBound, 5*time.Millisecond, "the first lease must establish")

	second := lease(t, generationDir)
	defer second.Close()
	answer := make([]byte, 1)
	_ = second.SetReadDeadline(time.Now().Add(testBound))
	_, err := io.ReadFull(second, answer)
	require.NoError(t, err, "a refused lease must be answered")
	require.Equal(t, mcpchannel.Refused, answer[0], "a second lease is refused while one is held")

	require.NoError(t, holder.Close(), "the lease must close")
	require.NoError(t, <-done, "lease EOF ends the relay cleanly")
}

// Only EOF from an established lease proves the session holding the bind mount is gone.
func TestRelayEstablishedLeaseEOFRemovesTheGenerationAndExits(t *testing.T) {
	server := newSentinel(t)
	generationDir := generation(t)
	_, done := start(t, relay.Config{Generation: generationDir, Endpoints: []string{server.address()}})
	awaitFile(t, controlPath(generationDir))

	holder := leaseReady(t, generationDir)
	require.Eventually(t, func() bool { return probe(t, generationDir) },
		testBound, 5*time.Millisecond, "the lease must establish")
	require.NoError(t, holder.Close(), "the session's lease closes when the container dies")

	require.NoError(t, <-done, "lease EOF ends the relay cleanly")
	require.NoDirExists(t, generationDir, "established-lease EOF removes the generation directory")
}

func TestRelayInitialLeaseTimeoutRemovesSocketsButKeepsTheDirectory(t *testing.T) {
	server := newSentinel(t)
	generationDir := generation(t)
	before, err := os.Stat(generationDir)
	require.NoError(t, err, "the generation must be inspectable")

	err = relay.Run(context.Background(), relay.Config{
		Generation:          generationDir,
		Endpoints:           []string{server.address()},
		InitialLeaseTimeout: 50 * time.Millisecond,
		Log:                 log.New(io.Discard, "", 0),
	})
	require.Error(t, err, "no lease within the bound must exit nonzero")
	require.Contains(t, err.Error(), "no session lease", "the diagnostic names the missing lease")

	require.NoFileExists(t, controlPath(generationDir), "the timeout removes control.sock")
	require.NoFileExists(t, socketFor(generationDir, server.address()),
		"the timeout removes the endpoint sockets")
	after, err := os.Stat(generationDir)
	require.NoError(t, err, "the generation directory is preserved for a live session's bind mount")
	require.Equal(t, inode(t, before), inode(t, after), "the preserved directory keeps its inode")
}

// A signal while leased is a sidecar-only failure: the session is still alive and still holds the
// bind mount, so the directory must survive for a replacement to rebind inside it.
func TestRelaySignalWhileLeasedPreservesTheGenerationInode(t *testing.T) {
	server := newSentinel(t)
	generationDir := generation(t)
	before, err := os.Stat(generationDir)
	require.NoError(t, err, "the generation must be inspectable")

	cancel, done := start(t, relay.Config{Generation: generationDir, Endpoints: []string{server.address()}})
	awaitFile(t, controlPath(generationDir))
	holder := leaseReady(t, generationDir)
	defer holder.Close()
	require.Eventually(t, func() bool { return probe(t, generationDir) },
		testBound, 5*time.Millisecond, "the lease must establish")

	cancel()
	require.NoError(t, <-done, "a signal stops the relay cleanly")

	require.NoFileExists(t, controlPath(generationDir), "a signal removes the socket entries")
	after, err := os.Stat(generationDir)
	require.NoError(t, err, "a signal preserves the generation directory")
	require.Equal(t, inode(t, before), inode(t, after), "the preserved directory keeps its inode")
}

// A replacement sidecar rebinds in a generation the previous one left sockets in.
func TestRelayRemovesStaleSocketsBeforeBinding(t *testing.T) {
	server := newSentinel(t)
	generationDir := generation(t)

	// A stale socket, as a SIGKILLed sidecar would leave behind.
	stale, err := net.Listen("unix", socketFor(generationDir, server.address()))
	require.NoError(t, err, "the stale socket must be created")
	staleListener := stale.(*net.UnixListener)
	staleListener.SetUnlinkOnClose(false)
	require.NoError(t, staleListener.Close(), "the stale socket outlives its listener")

	_, done := start(t, relay.Config{Generation: generationDir, Endpoints: []string{server.address()}})
	awaitFile(t, controlPath(generationDir))
	require.Equal(t, "echo:live", nonce(t, socketFor(generationDir, server.address()), "live"),
		"the replacement rebinds over the stale socket and serves")

	holder := leaseReady(t, generationDir)
	require.NoError(t, holder.Close(), "the lease must close")
	require.NoError(t, <-done, "lease EOF ends the relay cleanly")
}

// The relay mounts the parent, so it could reach a sibling. It must not.
func TestRelayRemovesOnlyItsOwnGenerationNeverAParentOrSibling(t *testing.T) {
	server := newSentinel(t)
	parent := shortRoot(t)
	own := filepath.Join(parent, "g-own")
	sibling := filepath.Join(parent, "g-sibling")
	require.NoError(t, os.Mkdir(own, 0o700), "the owned generation must be created")
	require.NoError(t, os.Mkdir(sibling, 0o700), "the sibling generation must be created")

	_, done := start(t, relay.Config{Generation: own, Endpoints: []string{server.address()}})
	awaitFile(t, controlPath(own))
	holder := leaseReady(t, own)
	require.Eventually(t, func() bool { return probe(t, own) },
		testBound, 5*time.Millisecond, "the lease must establish")
	require.NoError(t, holder.Close(), "the lease must close")
	require.NoError(t, <-done, "lease EOF ends the relay cleanly")

	require.NoDirExists(t, own, "the relay removes its own generation")
	require.DirExists(t, sibling, "the relay never removes a sibling generation")
	require.DirExists(t, parent, "the relay never removes the parent it mounts")
}

// The configured host reaches the resolver exactly as written, so localhost resolves as it would for
// host Codex rather than being silently rewritten to 127.0.0.1.
func TestRelayPassesLocalhostToTheResolverAsWritten(t *testing.T) {
	server := newSentinel(t)
	generationDir := generation(t)
	_, port, err := net.SplitHostPort(server.address())
	require.NoError(t, err, "the sentinel address must split")
	configured := net.JoinHostPort("localhost", port)

	dialed := make(chan string, 1)
	_, done := start(t, relay.Config{
		Generation: generationDir,
		Endpoints:  []string{configured},
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			select {
			case dialed <- address:
			default:
			}
			return (&net.Dialer{}).DialContext(ctx, network, address)
		},
	})
	awaitFile(t, controlPath(generationDir))
	require.Equal(t, "echo:x", nonce(t, socketFor(generationDir, configured), "x"),
		"the localhost endpoint must reach the sentinel")
	require.Equal(t, configured, <-dialed, "the relay dials the configured host as written")

	holder := leaseReady(t, generationDir)
	require.NoError(t, holder.Close(), "the lease must close")
	require.NoError(t, <-done, "lease EOF ends the relay cleanly")
}

// A host MCP server that is down affects only the connection that tried to reach it.
func TestRelaySurvivesADialFailureAndKeepsAccepting(t *testing.T) {
	server := newSentinel(t)
	generationDir := generation(t)
	var fail atomic.Bool
	fail.Store(true)
	_, done := start(t, relay.Config{
		Generation: generationDir,
		Endpoints:  []string{server.address()},
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if fail.Load() {
				return nil, fmt.Errorf("host MCP server is down")
			}
			return (&net.Dialer{}).DialContext(ctx, network, address)
		},
	})
	awaitFile(t, controlPath(generationDir))

	socket := socketFor(generationDir, server.address())
	first, err := net.Dial("unix", socket)
	require.NoError(t, err, "the socket accepts even while the host server is down")
	_, _ = first.Write([]byte("x\n"))
	_ = first.SetReadDeadline(time.Now().Add(testBound))
	// The relay closes this connection with the request still unread, so the peer may see a reset
	// rather than a clean EOF. Either way nothing is relayed back, which is what Codex would report
	// as an unavailable MCP server.
	answer, _ := io.ReadAll(first)
	require.Empty(t, answer, "a failed dial relays nothing back")
	_ = first.Close()

	fail.Store(false)
	require.Equal(t, "echo:back", nonce(t, socket, "back"), "a later connection succeeds once the server returns")

	holder := leaseReady(t, generationDir)
	require.NoError(t, holder.Close(), "the lease must close")
	require.NoError(t, <-done, "lease EOF ends the relay cleanly")
}

func TestRelayRejectsInvalidConfiguration(t *testing.T) {
	for name, config := range map[string]relay.Config{
		"relative generation": {Generation: "relative", Endpoints: []string{"127.0.0.1:1"}, InitialLeaseTimeout: testBound},
		"no timeout":          {Generation: "/tmp/g", Endpoints: []string{"127.0.0.1:1"}},
	} {
		t.Run(name, func(t *testing.T) {
			require.Error(t, relay.Run(context.Background(), config), "invalid configuration must be rejected")
		})
	}
}

func inode(t *testing.T, info os.FileInfo) uint64 {
	t.Helper()
	stat, ok := info.Sys().(*syscall.Stat_t)
	require.True(t, ok, "the directory identity must be readable")
	return stat.Ino
}

// A lease ends its relay, so successive leases belong to successive sidecars: a replacement sidecar
// rebinds in the generation the cancelled one left, and its lease must receive the list just the same.
func TestRelaySendsListOnEveryLease(t *testing.T) {
	generationDir := generation(t)
	endpoints := []string{"localhost:4000", "127.0.0.1:5000"}
	want := mcpchannel.EndpointList{Endpoints: []mcpchannel.ListedEndpoint{
		{Socket: mcpchannel.SocketNameFor("localhost:4000"), Listen: []string{"127.0.0.1:4000", "[::1]:4000"}},
		{Socket: mcpchannel.SocketNameFor("127.0.0.1:5000"), Listen: []string{"127.0.0.1:5000"}},
	}}

	for round := 1; round <= 2; round++ {
		cancel, done := start(t, relay.Config{Generation: generationDir, Endpoints: endpoints})
		awaitFile(t, controlPath(generationDir))
		holder := lease(t, generationDir)
		require.Equal(t, want, holder.list(t), "lease %d must receive the full list", round)
		holder.report(t, mcpchannel.Status{})
		require.Eventually(t, func() bool { return probe(t, generationDir) },
			testBound, 5*time.Millisecond, "lease %d must become ready", round)

		cancel()
		require.NoError(t, <-done, "a signal stops the relay cleanly and preserves the generation")
		require.NoError(t, holder.Close(), "the lease must close")
	}
}

func TestProbeNotReadyUntilFirstStatus(t *testing.T) {
	generationDir := generation(t)
	_, done := start(t, relay.Config{Generation: generationDir})
	awaitFile(t, controlPath(generationDir))

	holder := lease(t, generationDir)
	holder.list(t)
	require.False(t, probe(t, generationDir), "a lease without a status is not ready")

	holder.report(t, mcpchannel.Status{})
	require.Eventually(t, func() bool { return probe(t, generationDir) },
		testBound, 5*time.Millisecond, "the first status makes the channel ready")

	require.NoError(t, holder.Close(), "the lease must close")
	require.NoError(t, <-done, "lease EOF ends the relay cleanly")
}

func TestProbeReturnsLatestStatus(t *testing.T) {
	generationDir := generation(t)
	_, done := start(t, relay.Config{Generation: generationDir, Endpoints: []string{"127.0.0.1:4000"}})
	awaitFile(t, controlPath(generationDir))

	holder := lease(t, generationDir)
	holder.list(t)
	failed := mcpchannel.Status{Addresses: []mcpchannel.AddressStatus{
		{Address: "127.0.0.1:4000", State: mcpchannel.StateFailed, Error: "address in use"},
	}}
	bound := mcpchannel.Status{Addresses: []mcpchannel.AddressStatus{
		{Address: "127.0.0.1:4000", State: mcpchannel.StateBound},
	}}

	holder.report(t, failed)
	require.Eventually(t, func() bool {
		ready, status := probeStatus(t, generationDir)
		return ready && status.Addresses[0].State == mcpchannel.StateFailed
	}, testBound, 5*time.Millisecond, "the probe carries the first status")

	holder.report(t, bound)
	require.Eventually(t, func() bool {
		_, status := probeStatus(t, generationDir)
		return len(status.Addresses) == 1 && status.Addresses[0] == bound.Addresses[0]
	}, testBound, 5*time.Millisecond, "the probe carries the latest status after a retry changed it")

	require.NoError(t, holder.Close(), "the lease must close")
	require.NoError(t, <-done, "lease EOF ends the relay cleanly")
}

// A frame that is not a Status is a read error, so the generation survives like for any other lease
// failure, and the status never becomes ready.
func TestRelayMalformedStatusPreservesTheGeneration(t *testing.T) {
	generationDir := generation(t)
	_, done := start(t, relay.Config{Generation: generationDir})
	awaitFile(t, controlPath(generationDir))

	holder := lease(t, generationDir)
	defer holder.Close()
	holder.list(t)
	_, err := holder.Write([]byte("not json\n"))
	require.NoError(t, err, "the malformed frame must be written")

	require.Error(t, <-done, "a malformed status frame ends the relay with an error")
	require.DirExists(t, generationDir, "a read error preserves the generation directory")
}

func TestRelayRejectsSocketNameCollision(t *testing.T) {
	generationDir := generation(t)
	err := relay.Run(context.Background(), relay.Config{
		Generation:          generationDir,
		Endpoints:           []string{"127.0.0.1:4000", "127.0.0.1:4000"},
		InitialLeaseTimeout: testBound,
		Log:                 log.New(io.Discard, "", 0),
	})
	require.Error(t, err, "two endpoints with one socket name must fail")
	require.Contains(t, err.Error(), "share the socket name", "the diagnostic names the collision")
	require.NoFileExists(t, controlPath(generationDir), "nothing is bound when the set is rejected")
}

func TestRelayRunsWithZeroEndpoints(t *testing.T) {
	generationDir := generation(t)
	_, done := start(t, relay.Config{Generation: generationDir})
	awaitFile(t, controlPath(generationDir))

	entries, err := os.ReadDir(generationDir)
	require.NoError(t, err, "the generation must be listable")
	require.Len(t, entries, 1, "an empty set binds control.sock and nothing else")

	holder := lease(t, generationDir)
	require.Empty(t, holder.list(t).Endpoints, "an empty set sends an empty list")
	holder.report(t, mcpchannel.Status{})
	require.Eventually(t, func() bool { return probe(t, generationDir) },
		testBound, 5*time.Millisecond, "an empty channel becomes ready like any other")

	require.NoError(t, holder.Close(), "the lease must close")
	require.NoError(t, <-done, "lease EOF ends the relay cleanly")
}
