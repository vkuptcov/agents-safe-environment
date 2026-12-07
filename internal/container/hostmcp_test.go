package container

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vkuptcov/agents-safe-environment/internal/mcpchannel"
)

const testBound = 10 * time.Second

// testRetry is the shortened pace tests give the channel, so reconnection and retry are observable
// without waiting the production two seconds.
const testRetry = 20 * time.Millisecond

func discardLog() *log.Logger { return log.New(io.Discard, "", 0) }

// fastRetry shortens the channel's retry pace for one test.
func fastRetry(t *testing.T) {
	t.Helper()
	previous := retryInterval
	retryInterval = testRetry
	t.Cleanup(func() { retryInterval = previous })
}

// shortRoot keeps the channel's socket paths inside the 108-byte sockaddr_un limit, which a
// descriptive Go test name embedded by t.TempDir() is enough to breach on its own.
func shortRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("", "cs")
	if err != nil {
		t.Fatalf("temporary root: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	return root
}

// fakeLease is the relay's end of one lease: the connection and a reader for the status frames.
type fakeLease struct {
	connection net.Conn
	reader     *bufio.Reader
}

// nextStatus reads the next status frame, failing the test when none arrives in time.
func (lease *fakeLease) nextStatus(t *testing.T) mcpchannel.Status {
	t.Helper()
	_ = lease.connection.SetReadDeadline(time.Now().Add(testBound))
	var status mcpchannel.Status
	if err := mcpchannel.ReadFrame(lease.reader, &status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	return status
}

// fakeSidecar stands in for the relay: it serves control.sock, sends the current list on every lease,
// and serves endpoint sockets that answer a connection with "<socket name>:<request>", so a test can
// tell which socket a listener dialled.
type fakeSidecar struct {
	dir     string
	control net.Listener
	leases  chan *fakeLease

	mutex sync.Mutex
	list  mcpchannel.EndpointList
}

func newFakeSidecar(t *testing.T) *fakeSidecar {
	t.Helper()
	dir := shortRoot(t)
	sidecar := &fakeSidecar{dir: dir, leases: make(chan *fakeLease, 8)}
	control, err := net.Listen("unix", filepath.Join(dir, mcpchannel.ControlSocketName))
	if err != nil {
		t.Fatalf("bind control socket: %v", err)
	}
	sidecar.control = control
	t.Cleanup(func() { _ = control.Close() })
	go func() {
		for {
			connection, err := control.Accept()
			if err != nil {
				return
			}
			role := make([]byte, 1)
			if _, err := io.ReadFull(connection, role); err != nil || role[0] != mcpchannel.RoleLease {
				_ = connection.Close()
				continue
			}
			sidecar.mutex.Lock()
			list := sidecar.list
			sidecar.mutex.Unlock()
			if err := mcpchannel.WriteFrame(connection, list); err != nil {
				_ = connection.Close()
				continue
			}
			sidecar.leases <- &fakeLease{connection: connection, reader: bufio.NewReader(connection)}
		}
	}()
	return sidecar
}

// addSocket serves one endpoint socket under its bare name and returns that name.
func (sidecar *fakeSidecar) addSocket(t *testing.T, name string) string {
	t.Helper()
	endpoint, err := net.Listen("unix", filepath.Join(sidecar.dir, name))
	if err != nil {
		t.Fatalf("bind endpoint socket: %v", err)
	}
	t.Cleanup(func() { _ = endpoint.Close() })
	go func() {
		for {
			connection, err := endpoint.Accept()
			if err != nil {
				return
			}
			go func() {
				defer connection.Close()
				// Read to EOF, not to a newline, so a forwarder that dropped the half-close would hang
				// here instead of replying: that is what makes half-close propagation assertable.
				request, err := io.ReadAll(connection)
				if err != nil {
					return
				}
				_, _ = fmt.Fprintf(connection, "%s:%s", name, strings.TrimSpace(string(request)))
			}()
		}
	}()
	return name
}

// setList replaces the list sent on the next lease.
func (sidecar *fakeSidecar) setList(entries ...mcpchannel.ListedEndpoint) {
	sidecar.mutex.Lock()
	defer sidecar.mutex.Unlock()
	sidecar.list = mcpchannel.EndpointList{Endpoints: entries}
}

func (sidecar *fakeSidecar) nextLease(t *testing.T) *fakeLease {
	t.Helper()
	select {
	case lease := <-sidecar.leases:
		return lease
	case <-time.After(testBound):
		t.Fatal("serve must open a lease")
		return nil
	}
}

func listenerCount(channel *hostMCPChannel) int {
	channel.stateMutex.Lock()
	defer channel.stateMutex.Unlock()
	return len(channel.listeners)
}

func listenerFor(channel *hostMCPChannel, address string) *forwardedListener {
	channel.stateMutex.Lock()
	defer channel.stateMutex.Unlock()
	return channel.listeners[mcpchannel.ListenerKey(address)]
}

func entry(socket string, listen ...string) mcpchannel.ListedEndpoint {
	return mcpchannel.ListedEndpoint{Socket: socket, Listen: listen}
}

// freePort reserves a loopback port and releases it, so a test can bind it deliberately.
func freePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	_ = listener.Close()
	return port
}

func freeAddress(t *testing.T) string { return net.JoinHostPort("127.0.0.1", freePort(t)) }

// start runs startHostMCP against the sidecar and closes the channel with the test.
func start(t *testing.T, sidecar *fakeSidecar) *hostMCPChannel {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	channel, err := startHostMCP(ctx, ctx, sidecar.dir, discardLog())
	if err != nil {
		t.Fatalf("startHostMCP() error = %v", err)
	}
	t.Cleanup(channel.close)
	return channel
}

// exchange sends one request to address and returns the reply, half-closing as Codex's HTTP client
// would so the request/response exchange completes in both directions.
func exchange(t *testing.T, address string) string {
	t.Helper()
	connection, err := net.DialTimeout("tcp", address, testBound)
	if err != nil {
		t.Fatalf("the container listener %s must accept: %v", address, err)
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(testBound))
	if _, err := fmt.Fprintf(connection, "request\n"); err != nil {
		t.Fatalf("write request: %v", err)
	}
	mcpchannel.CloseWrite(connection)
	answer, err := io.ReadAll(connection)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return strings.TrimSpace(string(answer))
}

func statusOf(status mcpchannel.Status, address string) mcpchannel.AddressStatus {
	for _, candidate := range status.Addresses {
		if candidate.Address == address {
			return candidate
		}
	}
	return mcpchannel.AddressStatus{}
}

func TestServeBindsFromLeaseList(t *testing.T) {
	sidecar := newFakeSidecar(t)
	socket := sidecar.addSocket(t, "ea.sock")
	address := freeAddress(t)
	sidecar.setList(entry(socket, address))

	start(t, sidecar)
	lease := sidecar.nextLease(t)

	// Codex would dial exactly the address its URL names.
	if got := exchange(t, address); got != "ea.sock:request" {
		t.Fatalf("response = %q, want the entry's socket reply", got)
	}
	status := lease.nextStatus(t)
	if got := statusOf(status, address); got.State != mcpchannel.StateBound {
		t.Fatalf("status of %s = %+v, want bound", address, got)
	}
}

// An empty list is a session with a channel and nothing to forward: the lease is still held, and the
// relay still gets its first status.
func TestServeEmptyListHoldsLease(t *testing.T) {
	sidecar := newFakeSidecar(t)
	channel := start(t, sidecar)
	lease := sidecar.nextLease(t)

	if status := lease.nextStatus(t); len(status.Addresses) != 0 {
		t.Fatalf("status = %+v, want no addresses", status)
	}
	if got := listenerCount(channel); got != 0 {
		t.Fatalf("listeners = %d, want none", got)
	}
	// A held lease reads as silence. EOF here would tell the relay the session is gone.
	_ = lease.connection.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := lease.reader.ReadByte(); err == nil || err == io.EOF {
		t.Fatalf("lease read = %v, want a timeout from a lease that stays open", err)
	}
}

// serve opens exactly one lease and holds it for the session's life.
func TestServeOpensExactlyOneLease(t *testing.T) {
	sidecar := newFakeSidecar(t)
	start(t, sidecar)
	sidecar.nextLease(t)
	select {
	case <-sidecar.leases:
		t.Fatal("serve must open exactly one lease")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestServeSecondListAddsListenersAndKeepsOld(t *testing.T) {
	fastRetry(t)
	sidecar := newFakeSidecar(t)
	first := sidecar.addSocket(t, "ea.sock")
	second := sidecar.addSocket(t, "eb.sock")
	firstAddress, secondAddress := freeAddress(t), freeAddress(t)
	sidecar.setList(entry(first, firstAddress))
	start(t, sidecar)
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)

	// The relay is rebuilt with a larger set; the old lease dies with it.
	sidecar.setList(entry(first, firstAddress), entry(second, secondAddress))
	_ = lease.connection.Close()
	next := sidecar.nextLease(t)
	status := next.nextStatus(t)

	if len(status.Addresses) != 2 || statusOf(status, secondAddress).State != mcpchannel.StateBound {
		t.Fatalf("status = %+v, want both addresses bound", status)
	}
	if got := exchange(t, firstAddress); got != "ea.sock:request" {
		t.Fatalf("existing listener answered %q after growth", got)
	}
	if got := exchange(t, secondAddress); got != "eb.sock:request" {
		t.Fatalf("new listener answered %q", got)
	}
}

// An address that passes from a removed entry to a new one keeps its listener, which now dials the
// new owner's socket. Rebinding would be a bind failure the developer never caused.
func TestServeMovesListenerToNewOwner(t *testing.T) {
	fastRetry(t)
	sidecar := newFakeSidecar(t)
	old := sidecar.addSocket(t, "eold.sock")
	replacement := sidecar.addSocket(t, "enew.sock")
	address := freeAddress(t)
	sidecar.setList(entry(old, address))
	channel := start(t, sidecar)
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)
	if got := exchange(t, address); got != "eold.sock:request" {
		t.Fatalf("before the move: %q", got)
	}
	before := listenerFor(channel, address)

	sidecar.setList(entry(replacement, address))
	_ = lease.connection.Close()
	status := sidecar.nextLease(t).nextStatus(t)

	if got := statusOf(status, address); got.State != mcpchannel.StateBound {
		t.Fatalf("a moved address must stay bound, got %+v", got)
	}
	if got := exchange(t, address); got != "enew.sock:request" {
		t.Fatalf("after the move: %q, want the new owner's socket", got)
	}
	if listenerFor(channel, address) != before {
		t.Fatal("the listener must be kept, not rebound")
	}
}

// The launcher detects collisions on the canonical listener socket, so serve must key listeners the same way:
// an address respelled by a later list is the same listener, not a second bind against itself.
func TestServeKeysListenersByCanonicalSocket(t *testing.T) {
	fastRetry(t)
	port := freePort(t)
	if probe, err := net.Listen("tcp", "[::1]:"+port); err != nil {
		t.Skipf("no IPv6 loopback: %v", err)
	} else {
		_ = probe.Close()
	}
	sidecar := newFakeSidecar(t)
	old := sidecar.addSocket(t, "eold.sock")
	replacement := sidecar.addSocket(t, "enew.sock")
	expanded, compact := "[0:0:0:0:0:0:0:1]:"+port, "[::1]:"+port
	sidecar.setList(entry(old, expanded))
	channel := start(t, sidecar)
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)
	before := listenerFor(channel, compact)
	if before == nil {
		t.Fatal("the expanded spelling must bind the canonical listener")
	}

	sidecar.setList(entry(replacement, compact))
	_ = lease.connection.Close()
	status := sidecar.nextLease(t).nextStatus(t)

	if got := statusOf(status, compact); got.State != mcpchannel.StateBound {
		t.Fatalf("status = %+v, want the current spelling reported bound, not a failed second bind", status)
	}
	if listenerFor(channel, expanded) != before || listenerCount(channel) != 1 {
		t.Fatalf("want the one listener kept, got %d", listenerCount(channel))
	}
	if got := exchange(t, compact); got != "enew.sock:request" {
		t.Fatalf("after the respelling: %q, want the new owner's socket", got)
	}
}

// An address that leaves the list keeps its listener; when it returns, its status must say bound again.
func TestServeReturningAddressIsReportedBound(t *testing.T) {
	fastRetry(t)
	sidecar := newFakeSidecar(t)
	first := sidecar.addSocket(t, "ea.sock")
	second := sidecar.addSocket(t, "eb.sock")
	address, other := freeAddress(t), freeAddress(t)
	sidecar.setList(entry(first, address))
	start(t, sidecar)
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)

	sidecar.setList(entry(second, other))
	_ = lease.connection.Close()
	lease = sidecar.nextLease(t)
	if status := lease.nextStatus(t); len(status.Addresses) != 1 || statusOf(status, address).Address != "" {
		t.Fatalf("status = %+v, want only the second list's address", status)
	}

	sidecar.setList(entry(first, address), entry(second, other))
	_ = lease.connection.Close()
	status := sidecar.nextLease(t).nextStatus(t)

	if got := statusOf(status, address); got.State != mcpchannel.StateBound {
		t.Fatalf("returning address status = %+v, want bound", got)
	}
}

// serve never closes a listener nobody owns; it closes each connection instead.
func TestServeListenerWithoutOwnerClosesConnections(t *testing.T) {
	fastRetry(t)
	sidecar := newFakeSidecar(t)
	socket := sidecar.addSocket(t, "ea.sock")
	address := freeAddress(t)
	sidecar.setList(entry(socket, address))

	var logs strings.Builder
	var logMutex sync.Mutex
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	channel, err := startHostMCP(ctx, ctx, sidecar.dir, log.New(&lockedWriter{&logMutex, &logs}, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer channel.close()
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)

	sidecar.setList()
	_ = lease.connection.Close()
	sidecar.nextLease(t).nextStatus(t)

	connection, err := net.DialTimeout("tcp", address, testBound)
	if err != nil {
		t.Fatalf("an unowned listener must stay bound: %v", err)
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(testBound))
	if data, err := io.ReadAll(connection); err != nil || len(data) != 0 {
		t.Fatalf("the connection must be closed without data, got %q / %v", data, err)
	}
	logMutex.Lock()
	defer logMutex.Unlock()
	if !strings.Contains(logs.String(), "no longer forwarded") {
		t.Fatalf("the closed connection must be logged, got %q", logs.String())
	}
}

type lockedWriter struct {
	mutex  *sync.Mutex
	target *strings.Builder
}

func (writer *lockedWriter) Write(data []byte) (int, error) {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.target.Write(data)
}

// A literal that cannot bind at bootstrap fails serve, and the relay learns of it from the lease
// closing, not from a status.
func TestServeFatalBootstrapSendsNoStatus(t *testing.T) {
	sidecar := newFakeSidecar(t)
	socket := sidecar.addSocket(t, "ea.sock")
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy a port: %v", err)
	}
	defer taken.Close()
	sidecar.setList(entry(socket, taken.Addr().String()))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err = startHostMCP(ctx, ctx, sidecar.dir, discardLog())
	if err == nil || !strings.Contains(err.Error(), "bind host MCP listener") {
		t.Fatalf("the diagnostic must name the bind failure, got %v", err)
	}
	lease := sidecar.nextLease(t)
	_ = lease.connection.SetReadDeadline(time.Now().Add(testBound))
	var status mcpchannel.Status
	if err := mcpchannel.ReadFrame(lease.reader, &status); !errors.Is(err, io.EOF) {
		t.Fatalf("lease read = %v / %+v, want a clean EOF with no status", err, status)
	}
}

// A bind that fails during growth must not fail anything: the session already holds work. It is
// reported, retried in the background, and reported again once it binds.
func TestServeReportsAndRetriesOccupiedLegDuringGrowth(t *testing.T) {
	fastRetry(t)
	sidecar := newFakeSidecar(t)
	first := sidecar.addSocket(t, "ea.sock")
	second := sidecar.addSocket(t, "eb.sock")
	firstAddress := freeAddress(t)
	sidecar.setList(entry(first, firstAddress))
	start(t, sidecar)
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)

	occupier, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy a port: %v", err)
	}
	occupiedAddress := occupier.Addr().String()
	sidecar.setList(entry(first, firstAddress), entry(second, occupiedAddress))
	_ = lease.connection.Close()
	next := sidecar.nextLease(t)
	status := next.nextStatus(t)

	if got := statusOf(status, occupiedAddress); got.State != mcpchannel.StateFailed || got.Error == "" {
		t.Fatalf("status of the occupied address = %+v, want failed with its error", got)
	}
	if got := statusOf(status, firstAddress); got.State != mcpchannel.StateBound {
		t.Fatalf("a failing neighbour must not unbind %s: %+v", firstAddress, got)
	}

	_ = occupier.Close()
	changed := next.nextStatus(t)
	if got := statusOf(changed, occupiedAddress); got.State != mcpchannel.StateBound {
		t.Fatalf("status after the port was freed = %+v, want bound", got)
	}
	if got := exchange(t, occupiedAddress); got != "eb.sock:request" {
		t.Fatalf("retried listener answered %q", got)
	}
}

// Listeners are the session's, not the lease's. A dead relay must not take forwarding down with it.
func TestServeListenerSurvivesLeaseLoss(t *testing.T) {
	sidecar := newFakeSidecar(t)
	socket := sidecar.addSocket(t, "ea.sock")
	address := freeAddress(t)
	sidecar.setList(entry(socket, address))
	start(t, sidecar)
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)

	_ = lease.connection.Close()
	// The production retry interval applies, so no new lease can arrive during this exchange.
	if got := exchange(t, address); got != "ea.sock:request" {
		t.Fatalf("the listener must keep forwarding with no lease, got %q", got)
	}
}

// The localhost legs are derived rather than requested, so one unavailable family is survivable.
//
// 240.0.0.1 is unassignable and its bind fails with "cannot assign requested address", the same
// class of error addressFamilyUnavailable matches for a missing IPv6 stack, so it stands in for a
// loopback leg whose family the container lacks. The skip must be logged and reported, and the
// available leg must still bind and serve.
func TestServeLocalhostSkipsAnUnavailableLegAndReportsIt(t *testing.T) {
	sidecar := newFakeSidecar(t)
	socket := sidecar.addSocket(t, "ea.sock")
	port := freePort(t)
	good, skipped := net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("240.0.0.1", port)
	sidecar.setList(entry(socket, good, skipped))

	var logs strings.Builder
	var logMutex sync.Mutex
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	channel, err := startHostMCP(ctx, ctx, sidecar.dir, log.New(&lockedWriter{&logMutex, &logs}, "", 0))
	if err != nil {
		t.Fatalf("a derived leg that cannot bind must be skipped, not fail serve: %v", err)
	}
	defer channel.close()
	status := sidecar.nextLease(t).nextStatus(t)

	if got := listenerCount(channel); got != 1 {
		t.Fatalf("listeners = %d, want only the available leg", got)
	}
	if got := statusOf(status, skipped); got.State != mcpchannel.StateSkipped {
		t.Fatalf("status of the unavailable leg = %+v, want skipped", got)
	}
	logMutex.Lock()
	defer logMutex.Unlock()
	if !strings.Contains(logs.String(), "skipping") || !strings.Contains(logs.String(), "240.0.0.1") {
		t.Fatalf("the skipped leg must be logged, got %q", logs.String())
	}
}

// A localhost endpoint with both loopback families available binds both and forwards on each, which
// is the ordinary case the skip above is the exception to.
func TestServeLocalhostBindsBothLoopbackLegs(t *testing.T) {
	if !ipv6LoopbackAvailable(t) {
		t.Skip("this host has no usable [::1], so the dual-bind case cannot be exercised")
	}
	sidecar := newFakeSidecar(t)
	socket := sidecar.addSocket(t, "ea.sock")
	port := freePort(t)
	legs := []string{net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("::1", port)}
	sidecar.setList(entry(socket, legs...))
	channel := start(t, sidecar)
	if got := listenerCount(channel); got != 2 {
		t.Fatalf("listeners = %d, want both loopback legs", got)
	}
	for _, address := range legs {
		if got := exchange(t, address); got != "ea.sock:request" {
			t.Fatalf("leg %s answered %q", address, got)
		}
	}
}

func ipv6LoopbackAvailable(t *testing.T) bool {
	t.Helper()
	listener, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		return false
	}
	_ = listener.Close()
	return true
}

// If no leg binds at all there is nothing to forward, and that is a launch failure.
func TestServeFailsWhenNoDerivedLegCanBind(t *testing.T) {
	sidecar := newFakeSidecar(t)
	socket := sidecar.addSocket(t, "ea.sock")
	port := freePort(t)
	sidecar.setList(entry(socket, net.JoinHostPort("240.0.0.1", port), net.JoinHostPort("240.0.0.2", port)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := startHostMCP(ctx, ctx, sidecar.dir, discardLog()); err == nil {
		t.Fatal("an endpoint with no bindable leg must fail serve")
	}
}

// A sidecar that never binds must fail bootstrap with the lease's own diagnostic, not leave serve
// retrying forever for the launcher to blame on a readiness timeout.
func TestServeInitialLeaseIsBoundedByTheBootstrapDeadline(t *testing.T) {
	fastRetry(t)
	dir := shortRoot(t)
	sessionContext, cancelSession := context.WithCancel(context.Background())
	defer cancelSession()
	bootstrapContext, cancelBootstrap := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelBootstrap()

	started := time.Now()
	_, err := startHostMCP(sessionContext, bootstrapContext, dir, discardLog())
	if err == nil {
		t.Fatal("a lease that never opens must fail bootstrap")
	}
	if !strings.Contains(err.Error(), "open host MCP lease") {
		t.Fatalf("the diagnostic must name the lease, got %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("the initial lease must return close to its 150ms deadline, waited %s", elapsed)
	}
}

// A relay that accepts the lease and never sends the list must not outlast the bootstrap deadline.
func TestServeListReadIsBoundedByTheBootstrapDeadline(t *testing.T) {
	dir := shortRoot(t)
	control, err := net.Listen("unix", filepath.Join(dir, mcpchannel.ControlSocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	go func() {
		for {
			connection, err := control.Accept()
			if err != nil {
				return
			}
			defer connection.Close()
		}
	}()
	sessionContext, cancelSession := context.WithCancel(context.Background())
	defer cancelSession()
	bootstrapContext, cancelBootstrap := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelBootstrap()

	started := time.Now()
	if _, err := startHostMCP(sessionContext, bootstrapContext, dir, discardLog()); err == nil {
		t.Fatal("a relay that never sends the list must fail bootstrap")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("the list read must honour the deadline, waited %s", elapsed)
	}
}

// Closing the channel must terminate the lease retry loop even while every reconnect is failing --
// which is exactly what happens once the sidecar has removed control.sock.
func TestServeCloseTerminatesLeaseRetry(t *testing.T) {
	fastRetry(t)
	sidecar := newFakeSidecar(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	channel, err := startHostMCP(ctx, ctx, sidecar.dir, discardLog())
	if err != nil {
		t.Fatal(err)
	}
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)

	// The sidecar dies and removes control.sock, so every reattach fails.
	_ = sidecar.control.Close()
	_ = os.Remove(filepath.Join(sidecar.dir, mcpchannel.ControlSocketName))
	_ = lease.connection.Close()
	time.Sleep(5 * testRetry)

	// The sidecar comes back before close, so the retry loop can attach again. Only close
	// can stop it; a loop that survives close keeps dialing the revived socket and the counter keeps growing.
	revived, err := net.Listen("unix", filepath.Join(sidecar.dir, mcpchannel.ControlSocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer revived.Close()
	var accepted atomic.Int64
	go func() {
		for {
			connection, err := revived.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			_ = connection.Close()
		}
	}()

	channel.close()
	// A dial that began before close may still land, so the count is taken after it settles.
	time.Sleep(2 * testRetry)
	settled := accepted.Load()
	time.Sleep(10 * testRetry)
	if after := accepted.Load(); after != settled {
		t.Fatalf("a closed channel kept retrying its lease: %d connections after close settled, %d later", settled, after)
	}
}

// An absent channel is the zero-cost path.
func TestServeWithoutChannelOpensNoLeaseAndNoListener(t *testing.T) {
	channel, err := startHostMCP(context.Background(), context.Background(), "", discardLog())
	if err != nil {
		t.Fatalf("no channel must not fail: %v", err)
	}
	if channel != nil {
		t.Fatal("no channel directory must create no channel")
	}
	channel.close()
}

func TestHostMCPChannelFromEnvironment(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		dir, enabled, err := hostMCPChannelFromEnvironment(func(string) (string, bool) { return "", false })
		if err != nil || enabled || dir != "" {
			t.Fatalf("an absent variable means no channel, got %q / %v / %v", dir, enabled, err)
		}
	})
	t.Run("blank", func(t *testing.T) {
		_, enabled, err := hostMCPChannelFromEnvironment(func(string) (string, bool) { return "  ", true })
		if err != nil || enabled {
			t.Fatalf("a blank variable means no channel, got %v / %v", enabled, err)
		}
	})
	t.Run("directory", func(t *testing.T) {
		dir, enabled, err := hostMCPChannelFromEnvironment(
			func(string) (string, bool) { return "/run/agents-safe-host-mcp", true })
		if err != nil || !enabled || dir != "/run/agents-safe-host-mcp" {
			t.Fatalf("decoded = %q / %v / %v", dir, enabled, err)
		}
	})
	t.Run("relative", func(t *testing.T) {
		if _, _, err := hostMCPChannelFromEnvironment(func(string) (string, bool) { return "host-mcp", true }); err == nil {
			t.Fatal("a relative directory must fail bootstrap")
		}
	})
}

// The relay answers Ready only after the first status, so the first status on a new lease must describe
// the list that lease delivered. A retry that frees a failed address just as the lease is replaced must
// not send the previous list's status in its place.
func TestServeFirstStatusOnNewLeaseCarriesNewList(t *testing.T) {
	fastRetry(t)
	sidecar := newFakeSidecar(t)
	first := sidecar.addSocket(t, "ea.sock")
	second := sidecar.addSocket(t, "eb.sock")
	third := sidecar.addSocket(t, "ec.sock")
	firstAddress := freeAddress(t)
	sidecar.setList(entry(first, firstAddress))
	start(t, sidecar)
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)

	occupier, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	occupied := occupier.Addr().String()
	sidecar.setList(entry(first, firstAddress), entry(second, occupied))
	_ = lease.connection.Close()
	lease = sidecar.nextLease(t)
	lease.nextStatus(t)

	// The retry succeeds and the relay is replaced at the same moment.
	newAddress := freeAddress(t)
	sidecar.setList(entry(first, firstAddress), entry(second, occupied), entry(third, newAddress))
	_ = occupier.Close()
	_ = lease.connection.Close()
	status := sidecar.nextLease(t).nextStatus(t)
	if got := statusOf(status, newAddress); got.State != mcpchannel.StateBound {
		t.Fatalf("the first status on the new lease = %+v, want it to carry the new list's address", status)
	}
}

// One two-leg localhost entry grown into a live session with one leg occupied: the free leg binds and
// serves, the occupied leg is reported failed and retried, and neither takes the other down.
func TestServeLiveGrowthOfLocalhostEntryWithOneOccupiedLeg(t *testing.T) {
	fastRetry(t)
	sidecar := newFakeSidecar(t)
	socket := sidecar.addSocket(t, "ea.sock")
	start(t, sidecar)
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)

	occupier, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skipf("127.0.0.2 is unavailable: %v", err)
	}
	_, port, _ := net.SplitHostPort(occupier.Addr().String())
	free, occupied := net.JoinHostPort("127.0.0.1", port), occupier.Addr().String()
	sidecar.setList(entry(socket, free, occupied))
	_ = lease.connection.Close()
	next := sidecar.nextLease(t)
	status := next.nextStatus(t)

	if got := statusOf(status, free); got.State != mcpchannel.StateBound {
		t.Fatalf("free leg = %+v, want bound", got)
	}
	if got := statusOf(status, occupied); got.State != mcpchannel.StateFailed {
		t.Fatalf("occupied leg = %+v, want failed", got)
	}
	if got := exchange(t, free); got != "ea.sock:request" {
		t.Fatalf("free leg answered %q", got)
	}
	_ = occupier.Close()
	if got := statusOf(next.nextStatus(t), occupied); got.State != mcpchannel.StateBound {
		t.Fatalf("occupied leg after release = %+v, want bound", got)
	}
}

// Closing the channel ends the background bind retry: a freed port must stay unbound.
func TestServeRetryStopsAfterClose(t *testing.T) {
	fastRetry(t)
	sidecar := newFakeSidecar(t)
	socket := sidecar.addSocket(t, "ea.sock")
	channel := start(t, sidecar)
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)

	occupier, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	occupied := occupier.Addr().String()
	sidecar.setList(entry(socket, occupied))
	_ = lease.connection.Close()
	next := sidecar.nextLease(t)
	if got := statusOf(next.nextStatus(t), occupied); got.State != mcpchannel.StateFailed {
		t.Fatalf("occupied address = %+v, want failed", got)
	}

	channel.close()
	_ = occupier.Close()
	time.Sleep(10 * testRetry)
	if connection, err := net.DialTimeout("tcp", occupied, 200*time.Millisecond); err == nil {
		_ = connection.Close()
		t.Fatal("a closed channel must not bind a failed address")
	}
}

// close() must interrupt a reconnect handshake with a relay that accepts and never sends the list.
func TestServeCloseInterruptsStalledReconnect(t *testing.T) {
	fastRetry(t)
	sidecar := newFakeSidecar(t)
	channel := start(t, sidecar)
	lease := sidecar.nextLease(t)
	lease.nextStatus(t)

	// Replace the relay with one that accepts and stays silent.
	_ = sidecar.control.Close()
	_ = os.Remove(filepath.Join(sidecar.dir, mcpchannel.ControlSocketName))
	silent, err := net.Listen("unix", filepath.Join(sidecar.dir, mcpchannel.ControlSocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		if connection, err := silent.Accept(); err == nil {
			accepted <- connection
		}
	}()
	_ = lease.connection.Close()
	connection := <-accepted
	defer connection.Close()

	channel.close()
	_ = connection.SetReadDeadline(time.Now().Add(testBound))
	buffer := make([]byte, 8)
	for {
		if _, err := connection.Read(buffer); err != nil {
			if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
				t.Fatal("close() must abandon the stalled handshake")
			}
			return
		}
	}
}
