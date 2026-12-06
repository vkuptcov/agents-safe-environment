package container

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vkuptcov/agents-safe-environment/internal/mcpchannel"
)

const (
	// hostMCPEnv carries the container-side channel directory, fixed at container creation. The
	// forwarded endpoint set is not in it: the relay sends the set on the lease, so it can grow while
	// the session lives. An absent or empty value is the zero-cost path: no listener, no lease, and
	// `serve` starts exactly as before.
	hostMCPEnv = "AGENTS_SAFE_HOST_MCP"

	// LeaseRetryInterval is how long `serve` waits between lease attempts. It must stay well below
	// the sidecar's initial-lease timeout, or a replacement sidecar gives up before the session's
	// next attempt and recovery livelocks. It is exported so the launcher can assert the design's
	// timeout inequality across both packages in one place. The same interval paces the background
	// retry of listen addresses that failed to bind.
	LeaseRetryInterval = 2 * time.Second

	// PreLeaseDeadline bounds account reconciliation, filesystem preparation, and the first lease
	// together.
	//
	// It is what makes the design's timeout ordering real rather than decorative. Nothing on this
	// path is otherwise bounded, so without it a slow useradd or visudo could outlast the sidecar's
	// initial-lease timeout, and no finite value on the sidecar side could prevent the session from
	// never being leased. It is the session's half of the cold-start bound; the launcher's
	// session-create timeout is the other half.
	PreLeaseDeadline = 20 * time.Second
)

// retryInterval is the pace startHostMCP gives a channel. It is a variable only so tests can shorten
// it; each channel copies it once at start, so a running channel never observes a later change.
var retryInterval = LeaseRetryInterval

// hostMCPChannelFromEnvironment returns the channel directory. A missing or empty variable means this
// session has no channel and takes no lease.
func hostMCPChannelFromEnvironment(lookup func(string) (string, bool)) (dir string, enabled bool, err error) {
	raw, found := lookup(hostMCPEnv)
	if !found || strings.TrimSpace(raw) == "" {
		return "", false, nil
	}
	if !filepath.IsAbs(raw) {
		return "", false, fmt.Errorf("%s %q is not an absolute path", hostMCPEnv, raw)
	}
	return raw, true, nil
}

// forwardedListener is one bound container address. Its socket is swapped atomically when the entry
// that owns the address changes, so accepted connections need no lock and an existing listener
// never has to be closed and rebound.
type forwardedListener struct {
	listener net.Listener
	// socket is the bare socket file name of the owning entry, or "" while no entry owns the address.
	socket atomic.Value
}

func (forwarded *forwardedListener) currentSocket() string {
	socket, _ := forwarded.socket.Load().(string)
	return socket
}

// hostMCPChannel is the session side of the channel: one listener per concrete address, plus the
// lease that gives the sidecar its lifetime signal and carries the endpoint list.
//
// The lease is replaced by the background loop and read by close, so it lives behind the mutex. Both
// run for the session's whole life, and the loop reconnecting while the supervisor shuts down is
// ordinary rather than exotic.
type hostMCPChannel struct {
	dir      string
	log      *log.Logger
	interval time.Duration

	// sessionContext is the lifetime of the listeners' accept loops and of every later bind.
	sessionContext context.Context

	// loopContext is sessionContext that close() also cancels. The background loops use it for every
	// bind and reconnect handshake, so close() interrupts a relay that accepts and never answers.
	loopContext context.Context
	stopLoops   context.CancelFunc

	// done is closed by close(). The retry loop selects on it during every wait and every failed
	// attach, so closing the channel terminates recovery even when reconnection keeps failing --
	// which it always does once the sidecar has removed control.sock.
	done chan struct{}

	mutex  sync.Mutex
	lease  net.Conn
	closed bool

	// statusMutex serialises status frames on the lease, which the retry loop and the lease loop both
	// write.
	statusMutex sync.Mutex

	// stateMutex guards everything below it. It is held across a bind, which is immediate, so a
	// retry and a new list never bind the same address twice.
	stateMutex sync.Mutex
	// listeners, statuses, derived, and owner are keyed by listenerKey, not by the address as written, so
	// `[0:0:0:0:0:0:0:1]:4000` and `[::1]:4000` are one listener. The launcher detects collisions on the same
	// canonical socket, and a list that respells an address must find its listener rather than bind it twice.
	listeners map[string]*forwardedListener
	// addresses is the latest list's addresses in list order, which is the order of the status. Each is the
	// spelling the latest list uses, and the status reports that spelling.
	addresses []string
	statuses  map[string]mcpchannel.AddressStatus
	// derived records addresses that belong to a multi-address entry, the only ones whose
	// unavailable family is skipped rather than failed.
	derived map[string]bool
	// owner maps an address to the socket of the entry that owns it in the latest list.
	owner map[string]string
}

// currentLease returns the lease currently held, or nil once the channel is closed.
func (channel *hostMCPChannel) currentLease() net.Conn {
	channel.mutex.Lock()
	defer channel.mutex.Unlock()
	return channel.lease
}

func (channel *hostMCPChannel) isClosed() bool {
	channel.mutex.Lock()
	defer channel.mutex.Unlock()
	return channel.closed
}

// adoptLease installs a reconnected lease. It reports false once the channel is closed, so a lease
// that arrives during shutdown is closed rather than leaked.
func (channel *hostMCPChannel) adoptLease(connection net.Conn) bool {
	channel.mutex.Lock()
	defer channel.mutex.Unlock()
	if channel.closed {
		_ = connection.Close()
		return false
	}
	channel.lease = connection
	return true
}

// startHostMCP opens the lease, receives the endpoint list, and binds it, in that order.
//
// It runs after account bootstrap and before dockerd, which keeps that daemon's own ready timeout
// out of the cold-start budget the sidecar's initial-lease timeout must exceed. Neither the lease
// nor the listeners need dockerd, so the placement costs nothing. An empty dir means the session has
// no channel.
//
// The two contexts are deliberately different. sessionContext is the channel's own lifetime, which
// is the session's. bootstrapContext bounds only the first lease acquisition and bind: without that
// split, a sidecar that never binds would leave serve retrying forever instead of failing bootstrap
// with its own diagnostic.
//
// A bind failure at bootstrap is fatal, and the lease is then closed without a status: a session that
// promised forwarding and cannot deliver it fails rather than starting Codex against endpoints that
// will not answer.
func startHostMCP(
	sessionContext context.Context,
	bootstrapContext context.Context,
	dir string,
	logger *log.Logger,
) (*hostMCPChannel, error) {
	if dir == "" {
		return nil, nil
	}
	loopContext, stopLoops := context.WithCancel(sessionContext)
	channel := &hostMCPChannel{
		loopContext:    loopContext,
		stopLoops:      stopLoops,
		dir:            dir,
		log:            logger,
		interval:       retryInterval,
		sessionContext: sessionContext,
		done:           make(chan struct{}),
		listeners:      map[string]*forwardedListener{},
		statuses:       map[string]mcpchannel.AddressStatus{},
		derived:        map[string]bool{},
		owner:          map[string]string{},
	}
	lease, reader, list, err := channel.dialLease(bootstrapContext)
	if err != nil {
		stopLoops()
		return nil, err
	}
	channel.lease = lease
	if err := channel.applyList(bootstrapContext, list, true); err != nil {
		channel.close()
		return nil, err
	}
	if err := channel.sendStatus(); err != nil {
		channel.log.Printf("host MCP: send status: %v", err)
	}
	go channel.holdLease(reader)
	go channel.retryFailedAddresses()
	return channel, nil
}

// listenerKey names the socket an address binds, whatever its spelling: `0:0:0:0:0:0:0:1` and `::1` are one
// key, and so are `::ffff:127.0.0.1` and `127.0.0.1`. It matches the launcher's collision check.
func listenerKey(address string) string {
	parsed, err := netip.ParseAddrPort(address)
	if err != nil {
		return address
	}
	return netip.AddrPortFrom(parsed.Addr().Unmap(), parsed.Port()).String()
}

// applyList reconciles the listeners with one endpoint list.
//
// Listeners are keyed by listenerKey. An address the session already listens on keeps its listener and
// only has its socket reassigned to the entry that now owns it, which is what lets `127.0.0.1:4000`
// pass from a removed MCP server to a new `[host_ports]` entry without a rebind. New addresses are
// bound. A configured literal is all-or-nothing at bootstrap, because the user named that address and
// a silent substitution would answer a question they did not ask. The localhost legs are the
// exception: they are derived rather than requested, so a leg whose address family the container
// lacks is logged and skipped, and at least one leg must bind. Failing there would let an unrelated
// host setting break every session for a user whose only mistake was writing the most natural form
// of the URL. After bootstrap the session already holds work, so a failed address is reported and
// retried instead of failing anything.
func (channel *hostMCPChannel) applyList(
	bindContext context.Context,
	list mcpchannel.EndpointList,
	bootstrap bool,
) error {
	channel.stateMutex.Lock()
	defer channel.stateMutex.Unlock()
	if channel.isClosed() {
		return nil
	}

	owner := map[string]string{}
	channel.owner = owner
	channel.addresses = channel.addresses[:0]
	channel.derived = map[string]bool{}
	for _, endpoint := range list.Endpoints {
		for _, address := range endpoint.Listen {
			key := listenerKey(address)
			if _, seen := owner[key]; !seen {
				channel.addresses = append(channel.addresses, address)
			}
			owner[key] = endpoint.Socket
			channel.derived[key] = len(endpoint.Listen) > 1
		}
	}
	// A listener keeps serving even when no entry owns its address; it then closes each connection.
	for key, forwarded := range channel.listeners {
		forwarded.socket.Store(owner[key])
	}
	// Status describes the latest list only, so an address the list dropped is no longer retried.
	for key := range channel.statuses {
		if _, listed := owner[key]; !listed {
			delete(channel.statuses, key)
		}
	}

	var config net.ListenConfig
	for _, address := range channel.addresses {
		key := listenerKey(address)
		if channel.listeners[key] != nil {
			// A reused listener is bound whatever status its address had when it last left the list.
			channel.statuses[key] = mcpchannel.AddressStatus{Address: address, State: mcpchannel.StateBound}
			continue
		}
		if channel.derived[key] && channel.statuses[key].State == mcpchannel.StateSkipped {
			continue
		}
		listener, err := config.Listen(bindContext, "tcp", address)
		if err != nil {
			if channel.derived[key] && addressFamilyUnavailable(err) {
				channel.log.Printf("host MCP: skipping %s, its address family is unavailable here", address)
				channel.statuses[key] = mcpchannel.AddressStatus{Address: address, State: mcpchannel.StateSkipped}
				continue
			}
			if bootstrap {
				return fmt.Errorf("bind host MCP listener %s: %w", address, err)
			}
			channel.log.Printf("host MCP: cannot bind %s, retrying every %s: %v", address, channel.interval, err)
			channel.statuses[key] = mcpchannel.AddressStatus{
				Address: address, State: mcpchannel.StateFailed, Error: err.Error(),
			}
			continue
		}
		channel.startForwarding(address, listener)
	}
	if bootstrap {
		for _, endpoint := range list.Endpoints {
			if len(endpoint.Listen) > 1 && !channel.anyBound(endpoint.Listen) {
				return fmt.Errorf("no host MCP listener could bind for %s", strings.Join(endpoint.Listen, ", "))
			}
		}
	}
	return nil
}

func (channel *hostMCPChannel) anyBound(addresses []string) bool {
	for _, address := range addresses {
		if channel.listeners[listenerKey(address)] != nil {
			return true
		}
	}
	return false
}

// startForwarding records a bound listener and starts its accept loop. The caller holds stateMutex.
func (channel *hostMCPChannel) startForwarding(address string, listener net.Listener) {
	key := listenerKey(address)
	forwarded := &forwardedListener{listener: listener}
	forwarded.socket.Store(channel.owner[key])
	channel.listeners[key] = forwarded
	channel.statuses[key] = mcpchannel.AddressStatus{Address: address, State: mcpchannel.StateBound}
	go channel.forward(channel.sessionContext, forwarded, address)
}

// currentStatus snapshots the status of every address of the latest list, in list order.
func (channel *hostMCPChannel) currentStatus() mcpchannel.Status {
	channel.stateMutex.Lock()
	defer channel.stateMutex.Unlock()
	status := mcpchannel.Status{Addresses: make([]mcpchannel.AddressStatus, 0, len(channel.addresses))}
	for _, address := range channel.addresses {
		entry := channel.statuses[listenerKey(address)]
		entry.Address = address
		status.Addresses = append(status.Addresses, entry)
	}
	return status
}

// sendStatus reports the current status on the lease. With no lease there is nobody to tell, and the
// next lease's first status carries the same information.
func (channel *hostMCPChannel) sendStatus() error {
	channel.statusMutex.Lock()
	defer channel.statusMutex.Unlock()
	lease := channel.currentLease()
	if lease == nil {
		return nil
	}
	return mcpchannel.WriteFrame(lease, channel.currentStatus())
}

// retryFailedAddresses rebinds failed addresses in the background and reports every change. A port a
// process inside the session held during growth is usually free again soon, and the developer should
// not have to relaunch to get the forwarding they already asked for.
func (channel *hostMCPChannel) retryFailedAddresses() {
	ticker := time.NewTicker(channel.interval)
	defer ticker.Stop()
	for {
		select {
		case <-channel.sessionContext.Done():
			return
		case <-channel.done:
			return
		case <-ticker.C:
		}
		if channel.retryOnce() {
			if err := channel.sendStatus(); err != nil {
				channel.log.Printf("host MCP: send status: %v", err)
			}
		}
	}
}

// retryOnce tries every failed address once and reports whether any status changed.
func (channel *hostMCPChannel) retryOnce() bool {
	channel.stateMutex.Lock()
	defer channel.stateMutex.Unlock()
	if channel.isClosed() {
		return false
	}
	var config net.ListenConfig
	changed := false
	for _, address := range channel.addresses {
		key := listenerKey(address)
		previous := channel.statuses[key]
		if previous.State != mcpchannel.StateFailed {
			continue
		}
		listener, err := config.Listen(channel.loopContext, "tcp", address)
		if err != nil {
			if err.Error() != previous.Error {
				channel.statuses[key] = mcpchannel.AddressStatus{
					Address: address, State: mcpchannel.StateFailed, Error: err.Error(),
				}
				changed = true
			}
			continue
		}
		channel.log.Printf("host MCP: bound %s after retrying", address)
		channel.startForwarding(address, listener)
		changed = true
	}
	return changed
}

// addressFamilyUnavailable reports whether a bind failed because the container's network namespace
// has no such address family, rather than because the address is taken or forbidden.
func addressFamilyUnavailable(err error) bool {
	var systemError *net.OpError
	if !errors.As(err, &systemError) {
		return false
	}
	message := systemError.Err.Error()
	return strings.Contains(message, "address family not supported") ||
		strings.Contains(message, "cannot assign requested address")
}

// forward accepts on one container address and pipes each connection to the socket of the entry that
// owns the address at that moment.
//
// A dial failure affects only the connection that caused it, so a host MCP server that restarts is
// reachable again on the next connection without restarting the container. A closed listener ends
// the loop; a temporary accept error backs off and continues rather than silently disabling a
// listener that is still bound. An address no entry owns is never unbound, because a process inside
// the session may already have been told about it; its connections are closed and logged instead.
func (channel *hostMCPChannel) forward(ctx context.Context, forwarded *forwardedListener, address string) {
	const (
		backoffStart = 5 * time.Millisecond
		backoffMax   = time.Second
	)
	backoff := backoffStart
	for {
		connection, err := forwarded.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if temporary, ok := err.(interface{ Temporary() bool }); ok && temporary.Temporary() {
				channel.log.Printf("host MCP: accept on %s failed temporarily, retrying in %s: %v", address, backoff, err)
				time.Sleep(backoff)
				if backoff *= 2; backoff > backoffMax {
					backoff = backoffMax
				}
				continue
			}
			channel.log.Printf("host MCP: accept on %s stopped: %v", address, err)
			return
		}
		backoff = backoffStart
		go func() {
			defer connection.Close()
			socket := forwarded.currentSocket()
			if socket == "" {
				channel.log.Printf("host MCP: %s is no longer forwarded; closing the connection", address)
				return
			}
			var dialer net.Dialer
			target, err := dialer.DialContext(ctx, "unix", filepath.Join(channel.dir, socket))
			if err != nil {
				channel.log.Printf("host MCP: %s could not reach its channel: %v", address, err)
				return
			}
			defer target.Close()
			mcpchannel.Pipe(connection, target)
		}()
	}
}

// dialLease acquires the lease and the endpoint list for the first time.
//
// The initial acquisition is synchronous and bounded by the caller's deadline: only an established
// lease that is later lost enters the background retry loop. A sidecar that has not yet bound
// control.sock is tolerated by retrying inside the deadline; one that never binds fails bootstrap
// with that diagnostic rather than leaving the launcher to blame a readiness timeout.
func (channel *hostMCPChannel) dialLease(
	ctx context.Context,
) (net.Conn, *bufio.Reader, mcpchannel.EndpointList, error) {
	control := filepath.Join(channel.dir, mcpchannel.ControlSocketName)
	var last error
	for {
		connection, reader, list, err := attachLease(ctx, control)
		if err == nil {
			channel.log.Printf("host MCP: lease established")
			return connection, reader, list, nil
		}
		last = err
		select {
		case <-ctx.Done():
			return nil, nil, list, fmt.Errorf(
				"open host MCP lease on %s: %w (last attempt: %v)", control, ctx.Err(), last)
		case <-time.After(channel.interval):
		}
	}
}

// attachLease connects, announces the lease role, and reads the endpoint list. The read is bounded by
// ctx too, because a relay that accepts and never answers must not outlast the bootstrap deadline.
func attachLease(ctx context.Context, control string) (net.Conn, *bufio.Reader, mcpchannel.EndpointList, error) {
	var list mcpchannel.EndpointList
	var dialer net.Dialer
	connection, err := dialer.DialContext(ctx, "unix", control)
	if err != nil {
		return nil, nil, list, err
	}
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	if _, err := connection.Write([]byte{mcpchannel.RoleLease}); err != nil {
		_ = connection.Close()
		return nil, nil, list, err
	}
	reader := bufio.NewReader(connection)
	if err := mcpchannel.ReadFrame(reader, &list); err != nil {
		_ = connection.Close()
		return nil, nil, list, fmt.Errorf("read host MCP endpoint list: %w", err)
	}
	return connection, reader, list, nil
}

// holdLease keeps the lease attached for the session's life, reopening it in the background when the
// sidecar dies. A later launcher recreates the sidecar under the same name, and this retry is what
// lets the replacement be leased without replacing the session container. Listeners are not touched
// while the lease is down: they keep forwarding to whatever sockets they last knew.
func (channel *hostMCPChannel) holdLease(reader *bufio.Reader) {
	ctx := channel.loopContext
	control := filepath.Join(channel.dir, mcpchannel.ControlSocketName)
	for {
		lease := channel.currentLease()
		if lease == nil {
			return
		}
		// The relay sends nothing after the list; reading to EOF is how the loss is noticed.
		_, _ = io.Copy(io.Discard, reader)
		_ = lease.Close()
		// A lost lease is dropped, so a status change during the gap is not written to a dead connection.
		channel.mutex.Lock()
		if channel.lease == lease {
			channel.lease = nil
		}
		channel.mutex.Unlock()
		if ctx.Err() != nil || channel.isClosed() {
			return
		}
		channel.log.Printf("host MCP: lease lost; retrying every %s", channel.interval)
		for {
			// close() is checked on every wait, not only after a successful attach. Once the channel
			// is closing, the sidecar has removed control.sock, so every attach below would fail and
			// this loop would otherwise retry forever.
			select {
			case <-ctx.Done():
				return
			case <-channel.done:
				return
			case <-time.After(channel.interval):
			}
			connection, newReader, list, err := attachLease(ctx, control)
			if err != nil {
				continue
			}
			// The list is applied before the lease is adopted. With no lease installed, a concurrent
			// retry cannot send the new relay a first status built from the previous list, which would
			// make it answer Ready before this list is bound.
			if err := channel.applyList(ctx, list, false); err != nil {
				channel.log.Printf("host MCP: apply endpoint list: %v", err)
			}
			if !channel.adoptLease(connection) {
				return
			}
			reader = newReader
			channel.log.Printf("host MCP: lease re-established")
			if err := channel.sendStatus(); err != nil {
				channel.log.Printf("host MCP: send status: %v", err)
			}
			break
		}
	}
}

func (channel *hostMCPChannel) close() {
	if channel == nil {
		return
	}
	channel.mutex.Lock()
	alreadyClosed := channel.closed
	channel.closed = true
	lease := channel.lease
	channel.lease = nil
	channel.mutex.Unlock()
	if alreadyClosed {
		return
	}

	// Signal the retry loop before closing the lease, so a loop woken by the lease closing sees the
	// channel is done rather than trying to reconnect to a sidecar that is gone.
	close(channel.done)
	channel.stopLoops()
	if lease != nil {
		_ = lease.Close()
	}
	channel.stateMutex.Lock()
	defer channel.stateMutex.Unlock()
	for _, forwarded := range channel.listeners {
		_ = forwarded.listener.Close()
	}
}
