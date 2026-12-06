// Package relay implements the host-MCP relay sidecar: the one container per session that holds the
// host network namespace, serves the channel's Unix sockets, and dials the host loopback endpoints.
//
// It exists because the session container cannot open a host loopback socket by itself. It runs no
// agent code, holds no capability, has a read-only root filesystem, receives no Docker socket, and
// mounts one directory. Its lifetime follows a lease held by `serve`, not the launcher that created
// it, so a command that outlives its launcher keeps working.
package relay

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
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vkuptcov/agents-safe-environment/internal/mcpchannel"
)

// socketMode is the channel's access control, together with the 0700 generation directory and the
// mount itself. The kernel enforces both; no token or handshake would add anything against a peer
// that can already read them.
const socketMode = 0o600

// dialTimeout bounds one dial of a host MCP server. A dial failure affects only the connection that
// caused it, so this never ends the sidecar.
const dialTimeout = 10 * time.Second

// Config is one relay sidecar's whole input.
type Config struct {
	// Generation is the absolute generation directory as seen inside this container. The sidecar
	// mounts the project runtime parent, so this is a subdirectory of its mount and removable.
	Generation string
	// Endpoints are the host destinations as host:port, possibly none. Each is dialed exactly as
	// configured and served on the socket named by mcpchannel.SocketNameFor, so order carries no
	// meaning.
	Endpoints []string
	// InitialLeaseTimeout bounds the wait for the session's first lease. Expiry removes the socket
	// entries but preserves the directory, because a live session may already have it bind-mounted.
	InitialLeaseTimeout time.Duration
	// Log receives endpoint, connection lifecycle, and errors. It never receives MCP payloads or
	// request URLs.
	Log *log.Logger
	// Dial is the host dialer, replaceable in tests. Production leaves it nil.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
}

func (config Config) validate() error {
	if !filepath.IsAbs(config.Generation) {
		return fmt.Errorf("generation directory %q is not absolute", config.Generation)
	}
	if config.InitialLeaseTimeout <= 0 {
		return fmt.Errorf("initial lease timeout must be positive, got %s", config.InitialLeaseTimeout)
	}
	return nil
}

// endpointList builds what the lease sends `serve`: each endpoint's socket name and container listen
// addresses. It fails on an endpoint that is not host:port, and on two endpoints that share a socket
// name, because one socket cannot serve two destinations.
func (config Config) endpointList() (mcpchannel.EndpointList, error) {
	list := mcpchannel.EndpointList{Endpoints: make([]mcpchannel.ListedEndpoint, 0, len(config.Endpoints))}
	owners := make(map[string]string, len(config.Endpoints))
	for _, endpoint := range config.Endpoints {
		host, portText, err := net.SplitHostPort(endpoint)
		if err != nil {
			return mcpchannel.EndpointList{}, fmt.Errorf("endpoint %q is not host:port: %w", endpoint, err)
		}
		port, err := strconv.Atoi(portText)
		if err != nil {
			return mcpchannel.EndpointList{}, fmt.Errorf("endpoint %q has a non-numeric port: %w", endpoint, err)
		}
		name := mcpchannel.SocketNameFor(endpoint)
		if other, taken := owners[name]; taken {
			return mcpchannel.EndpointList{}, fmt.Errorf(
				"endpoints %q and %q share the socket name %s", other, endpoint, name)
		}
		owners[name] = endpoint
		list.Endpoints = append(list.Endpoints, mcpchannel.ListedEndpoint{
			Socket: name,
			Listen: mcpchannel.ListenAddresses(host, port),
		})
	}
	return list, nil
}

func (config Config) dial(ctx context.Context, address string) (net.Conn, error) {
	if config.Dial != nil {
		return config.Dial(ctx, "tcp", address)
	}
	dialer := net.Dialer{Timeout: dialTimeout}
	return dialer.DialContext(ctx, "tcp", address)
}

// Run serves the channel until the session's lease closes, the initial-lease timeout expires, or the
// context is cancelled by a signal.
//
// Only EOF from an established lease permits removing the generation directory: it proves the
// session process holding the bind mount is gone. Every other exit preserves the directory inode, so
// a replacement sidecar can rebind inside the mount a live session still holds.
func Run(ctx context.Context, config Config) error {
	if err := config.validate(); err != nil {
		return err
	}
	logger := config.Log
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}

	list, err := config.endpointList()
	if err != nil {
		return err
	}

	paths := socketPaths(config.Generation, list)
	if err := removeStaleSockets(paths, logger); err != nil {
		return err
	}

	channel, err := bind(config.Generation, list, logger)
	if err != nil {
		return err
	}
	defer channel.close()

	established, leaseEnded := channel.serveControl()
	channel.serveEndpoints(ctx, config, logger)
	logger.Printf("relay bound %d endpoint socket(s) and %s", len(list.Endpoints), mcpchannel.ControlSocketName)

	select {
	case <-established:
		logger.Printf("relay lease established")
	case <-time.After(config.InitialLeaseTimeout):
		return fmt.Errorf("no session lease within %s", config.InitialLeaseTimeout)
	case <-ctx.Done():
		logger.Printf("relay stopping before a lease was established")
		return nil
	}

	select {
	case outcome := <-leaseEnded:
		if outcome.err != nil {
			// A non-EOF read error is an internal failure, not proof the session is gone. The live
			// session may still hold this generation's bind mount, so its inode must survive for a
			// replacement sidecar to rebind. Only clean EOF permits removal.
			logger.Printf("relay lease ended with an error, preserving the generation directory: %v", outcome.err)
			return fmt.Errorf("host MCP lease read failed: %w", outcome.err)
		}
		logger.Printf("relay observed lease EOF; the session is gone")
		// Close the sockets before unlinking the directory that holds them.
		channel.close()
		if err := removeGeneration(config.Generation); err != nil {
			return err
		}
		logger.Printf("relay removed its generation directory")
		return nil
	case <-ctx.Done():
		logger.Printf("relay stopping while leased; preserving the generation directory")
		return nil
	}
}

// removeGeneration removes the sidecar's own generation directory, and only that.
//
// The sidecar mounts the project runtime parent, so an unconstrained RemoveAll on a bad path could
// reach far more than one generation. The generation must therefore be a named child of a parent:
// a path with no parent, or one whose parent is itself, is refused rather than removed.
func removeGeneration(generation string) error {
	parent := filepath.Dir(generation)
	if parent == generation || filepath.Base(generation) == "." || filepath.Base(generation) == string(filepath.Separator) {
		return fmt.Errorf("refusing to remove %q: it is not a named generation directory", generation)
	}
	if err := os.RemoveAll(generation); err != nil {
		return fmt.Errorf("remove generation %q: %w", generation, err)
	}
	return nil
}

// socketPaths returns every path this sidecar owns, endpoint sockets first and control.sock last.
func socketPaths(generation string, list mcpchannel.EndpointList) []string {
	paths := make([]string, 0, len(list.Endpoints)+1)
	for _, endpoint := range list.Endpoints {
		paths = append(paths, filepath.Join(generation, endpoint.Socket))
	}
	return append(paths, filepath.Join(generation, mcpchannel.ControlSocketName))
}

// removeStaleSockets clears entries a previous sidecar left in this owned generation. An unexpected
// non-socket entry is an error and is never removed: this directory is bind-mounted into a live
// session, and deleting something the relay does not recognize is not its call.
func removeStaleSockets(paths []string, logger *log.Logger) error {
	for _, path := range paths {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect %q: %w", path, err)
		}
		if info.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("unexpected non-socket entry %q with mode %v", path, info.Mode())
		}
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove stale socket %q: %w", path, err)
		}
		logger.Printf("relay removed stale socket %s", filepath.Base(path))
	}
	return nil
}

// leaseOutcome is how an established lease ended. A nil err is clean EOF, which alone proves the
// session is gone and permits removing the generation.
type leaseOutcome struct {
	err error
}

// channel is the bound socket set.
type channel struct {
	endpoints    []net.Listener
	endpointPath []string
	control      net.Listener
	controlPath  string
	logger       *log.Logger
	closeOnce    sync.Once

	// list is sent on every lease. It is fixed for this sidecar's life: a larger set is a new sidecar.
	list mcpchannel.EndpointList

	// leaseMu guards the lease state. status is the latest one `serve` reported on the current lease,
	// nil until the first arrives, and cleared when the lease ends.
	leaseMu    sync.Mutex
	leaseHeld  bool
	leaseState *mcpchannel.Status

	// shuttingDown is set before any listener is closed, so a probe accepted during shutdown can
	// never answer Ready even though a lease is still nominally held.
	shuttingDown atomic.Bool
}

// bind binds every endpoint socket and then control.sock, in that order, and starts no accept loop.
// Startup is all-or-nothing: any failure removes the sockets already bound in this attempt, so no
// launcher can mistake a partial set for a ready channel, and control.sock is never published.
func bind(generation string, list mcpchannel.EndpointList, logger *log.Logger) (*channel, error) {
	bound := &channel{logger: logger, list: list}
	for _, endpoint := range list.Endpoints {
		path := filepath.Join(generation, endpoint.Socket)
		listener, err := listenUnix(path)
		if err != nil {
			bound.close()
			return nil, fmt.Errorf("bind endpoint socket %q: %w", path, err)
		}
		bound.endpoints = append(bound.endpoints, listener)
		bound.endpointPath = append(bound.endpointPath, path)
	}
	controlPath := filepath.Join(generation, mcpchannel.ControlSocketName)
	control, err := listenUnix(controlPath)
	if err != nil {
		bound.close()
		return nil, fmt.Errorf("bind control socket %q: %w", controlPath, err)
	}
	bound.control = control
	bound.controlPath = controlPath
	return bound, nil
}

func listenUnix(path string) (net.Listener, error) {
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// Go creates the socket under the process umask, so the mode the channel relies on is applied
	// explicitly rather than assumed.
	if err := os.Chmod(path, socketMode); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}

// close removes this sidecar's socket entries and preserves the generation directory.
//
// The order mirrors the design's "control removed first" rule, which is what keeps readiness
// truthful during shutdown: a launcher must never read Ready from a channel whose endpoints are
// already closing. shuttingDown is set first so a probe in flight answers not-ready; control.sock is
// removed next so no new probe can arrive; the endpoint sockets go last.
func (bound *channel) close() {
	bound.closeOnce.Do(func() {
		bound.shuttingDown.Store(true)

		if bound.control != nil {
			_ = bound.control.Close()
		}
		removePath(bound.controlPath, bound.logger)

		for index, listener := range bound.endpoints {
			_ = listener.Close()
			removePath(bound.endpointPath[index], bound.logger)
		}
	})
}

// removePath unlinks a socket path. A Go unix listener unlinks on close, so this makes removal
// explicit for a path whose listener never bound or was closed already.
func removePath(path string, logger *log.Logger) {
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.Printf("relay could not remove %s: %v", filepath.Base(path), err)
	}
}

// serveControl answers probes and accepts exactly one lease. It reports when that lease is
// established and how it ended: a nil error is clean EOF, the only outcome that permits removing the
// generation.
func (bound *channel) serveControl() (established <-chan struct{}, ended <-chan leaseOutcome) {
	establishedSignal := make(chan struct{})
	endedSignal := make(chan leaseOutcome, 1)
	go func() {
		var establishedOnce sync.Once
		for {
			connection, err := bound.control.Accept()
			if err != nil {
				// A closed listener is the expected shutdown path; anything else ends the loop too,
				// but there is nothing more this control socket can serve either way.
				return
			}
			go bound.handleControl(connection, &establishedOnce, establishedSignal, endedSignal)
		}
	}()
	return establishedSignal, endedSignal
}

func (bound *channel) handleControl(
	connection net.Conn,
	establishedOnce *sync.Once,
	establishedSignal chan struct{},
	endedSignal chan leaseOutcome,
) {
	role := make([]byte, 1)
	_ = connection.SetReadDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.ReadFull(connection, role); err != nil {
		_ = connection.Close()
		return
	}
	_ = connection.SetReadDeadline(time.Time{})
	switch role[0] {
	case mcpchannel.RoleProbe:
		bound.answerProbe(connection)
		_ = connection.Close()
	case mcpchannel.RoleLease:
		if !bound.takeLease() {
			_, _ = connection.Write([]byte{mcpchannel.Refused})
			_ = connection.Close()
			return
		}
		establishedOnce.Do(func() { close(establishedSignal) })
		leaseErr := bound.holdLease(connection)
		_ = connection.Close()
		bound.releaseLease()
		// A second lease can be taken once releaseLease runs, so this is not the only write. The channel has one
		// slot and Run exits after the first outcome, so a later writer only blocks a goroutine about to die.
		endedSignal <- leaseOutcome{err: leaseErr}
	default:
		_ = connection.Close()
	}
}

// answerProbe replies ReadyWithStatus and the latest status only once the lease exists, `serve` has
// reported at least once, and the channel is not shutting down. A launcher therefore never starts a
// command against a channel whose container side has not attached, has not finished binding, or is
// closing.
func (bound *channel) answerProbe(connection net.Conn) {
	bound.leaseMu.Lock()
	status := bound.leaseState
	ready := bound.leaseHeld && status != nil && !bound.shuttingDown.Load()
	bound.leaseMu.Unlock()
	if !ready {
		_, _ = connection.Write([]byte{mcpchannel.NotReady})
		return
	}
	if _, err := connection.Write([]byte{mcpchannel.ReadyWithStatus}); err != nil {
		return
	}
	_ = mcpchannel.WriteFrame(connection, status)
}

// takeLease claims the single lease slot.
func (bound *channel) takeLease() bool {
	bound.leaseMu.Lock()
	defer bound.leaseMu.Unlock()
	if bound.leaseHeld {
		return false
	}
	bound.leaseHeld = true
	return true
}

// releaseLease frees the slot and forgets the status, which describes a session that is gone.
func (bound *channel) releaseLease() {
	bound.leaseMu.Lock()
	defer bound.leaseMu.Unlock()
	bound.leaseHeld = false
	bound.leaseState = nil
}

// holdLease sends the endpoint list, then stores each status frame until the lease ends. A nil error
// is clean EOF and proves the session is gone; any other error, including a malformed frame or a
// failed list write, is an internal failure that must preserve the generation.
func (bound *channel) holdLease(connection net.Conn) error {
	if err := mcpchannel.WriteFrame(connection, bound.list); err != nil {
		return fmt.Errorf("send endpoint list: %w", err)
	}
	reader := bufio.NewReader(connection)
	for {
		var status mcpchannel.Status
		if err := mcpchannel.ReadFrame(reader, &status); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("read lease status: %w", err)
		}
		bound.leaseMu.Lock()
		bound.leaseState = &status
		bound.leaseMu.Unlock()
	}
}

// serveEndpoints starts accepting on every endpoint socket. It runs only after the whole set plus
// control.sock is bound.
func (bound *channel) serveEndpoints(ctx context.Context, config Config, logger *log.Logger) {
	for index, listener := range bound.endpoints {
		go func(index int, listener net.Listener) {
			endpoint := config.Endpoints[index]
			acceptLoop(listener, endpoint, logger, func(connection net.Conn) {
				defer connection.Close()
				// The sidecar shares the host network namespace, so this reaches the host's own
				// loopback. The configured host is passed to the resolver exactly as written, so
				// localhost resolves as it would for host Codex.
				target, err := config.dial(ctx, endpoint)
				if err != nil {
					logger.Printf("relay dial %s failed: %v", endpoint, err)
					return
				}
				defer target.Close()
				logger.Printf("relay connected to %s", endpoint)
				mcpchannel.Pipe(connection, target)
				logger.Printf("relay closed a connection to %s", endpoint)
			})
		}(index, listener)
	}
}

// acceptLoop serves one listener until it is closed, handling each connection in its own goroutine.
//
// A closed listener is the expected end and stops the loop silently. A temporary error -- file-
// descriptor pressure is the realistic one -- must not permanently disable an endpoint that is still
// bound and still reported ready, so the loop backs off briefly and continues rather than returning.
func acceptLoop(listener net.Listener, label string, logger *log.Logger, handle func(net.Conn)) {
	const (
		backoffStart = 5 * time.Millisecond
		backoffMax   = time.Second
	)
	backoff := backoffStart
	for {
		connection, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if temporary, ok := err.(interface{ Temporary() bool }); ok && temporary.Temporary() {
				logger.Printf("relay accept on %s failed temporarily, retrying in %s: %v", label, backoff, err)
				time.Sleep(backoff)
				if backoff *= 2; backoff > backoffMax {
					backoff = backoffMax
				}
				continue
			}
			logger.Printf("relay accept on %s stopped: %v", label, err)
			return
		}
		backoff = backoffStart
		go handle(connection)
	}
}
