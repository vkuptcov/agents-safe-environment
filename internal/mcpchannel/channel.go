// Package mcpchannel holds the wire contract of the host-MCP channel: the socket names inside one
// generation directory, and the control protocol spoken on control.sock. A connection opens with one
// role byte; the lease and the probe reply then carry newline-delimited JSON frames.
//
// The launcher, the relay sidecar, and the session's `serve` are three processes implementing one
// private protocol across a bind mount. They agree here, in a package with no dependencies of its
// own, so the container image can build the sidecar without pulling in launcher-side code and the
// two ends cannot drift apart.
package mcpchannel

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"time"
)

// ControlSocketName is bound last and removed first. Its existence is a truthful signal that the
// whole endpoint set is bound, which is why nothing else may be named this.
const ControlSocketName = "control.sock"

// A control connection announces its role with one byte. A probe reads one reply byte, and
// ReadyWithStatus is followed by one Status frame. The lease then carries frames in both directions:
// the relay sends one EndpointList, and the session sends a Status after binding and after each
// change. The lease's EOF is the session's death certificate.
const (
	// RoleLease is sent by `serve` on the single connection it holds for the session's life.
	RoleLease byte = 'L'
	// RoleProbe is sent by a launcher asking whether the channel is ready.
	RoleProbe byte = 'P'
	// Ready is the answer of a legacy (protocol 1) relay once every endpoint socket is bound. The current relay
	// answers ReadyWithStatus, and a launcher still accepts Ready from the legacy relay of a session it adopts.
	Ready byte = 'R'
	// NotReady answers a probe before the lease exists.
	NotReady byte = 'N'
	// Refused answers a second lease while one is already held.
	Refused byte = 'X'
	// ReadyWithStatus answers a probe like Ready and is followed by one Status frame.
	ReadyWithStatus byte = 'S'
)

// Listen address states reported in a Status.
const (
	// StateBound means the listener exists.
	StateBound = "bound"
	// StateFailed means binding failed; AddressStatus.Error says why.
	StateFailed = "failed"
	// StateSkipped means the address family is unavailable in the container.
	StateSkipped = "skipped"
)

// SocketNameFor is the endpoint's socket file name, a short digest of its address. The name depends
// on the address alone, so an endpoint keeps its socket when the set around it grows or reorders.
func SocketNameFor(address string) string {
	sum := sha256.Sum256([]byte(address))
	return "e" + hex.EncodeToString(sum[:4]) + ".sock"
}

// ListenAddresses returns the concrete container addresses an endpoint host requires. A loopback IP
// literal listens on that literal only; only the name localhost expands to both loopback addresses,
// because the container's resolver may answer with either.
func ListenAddresses(host string, port int) []string {
	text := strconv.Itoa(port)
	if host == "localhost" {
		return []string{net.JoinHostPort("127.0.0.1", text), net.JoinHostPort("::1", text)}
	}
	return []string{net.JoinHostPort(host, text)}
}

// ListenerKey names the socket a listener address binds, whatever its spelling: `0:0:0:0:0:0:0:1` and `::1` are
// one key, and so are `::ffff:127.0.0.1` and `127.0.0.1`. The launcher detects collisions and `serve` keys its
// listeners on it, so both sides agree on when two addresses are one socket. An unparsable address is its own key.
func ListenerKey(address string) string {
	parsed, err := netip.ParseAddrPort(address)
	if err != nil {
		return address
	}
	return netip.AddrPortFrom(parsed.Addr().Unmap(), parsed.Port()).String()
}

// EndpointList is what the relay sends `serve` on the lease: the full endpoint set.
type EndpointList struct {
	Endpoints []ListedEndpoint `json:"endpoints"`
}

// ListedEndpoint is one endpoint of an EndpointList.
type ListedEndpoint struct {
	// Socket is the bare socket file name inside the channel directory.
	Socket string `json:"socket"`
	// Listen are the container addresses `serve` binds for this endpoint.
	Listen []string `json:"listen"`
}

// Status is what `serve` reports back on the lease: the state of every listen address.
type Status struct {
	Addresses []AddressStatus `json:"addresses"`
}

// AddressStatus is the state of one listen address.
type AddressStatus struct {
	Address string `json:"address"`
	State   string `json:"state"`
	Error   string `json:"error"`
}

// WriteFrame writes one JSON value as a single newline-terminated line.
func WriteFrame(w io.Writer, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = w.Write(append(encoded, '\n'))
	return err
}

// ReadFrame reads one newline-terminated JSON line into value. It returns io.EOF only when the stream
// ends at a frame boundary; a stream that ends inside a line returns io.ErrUnexpectedEOF, so a peer
// that crashed mid-write is not mistaken for one that closed cleanly.
func ReadFrame(r *bufio.Reader, value any) error {
	line, err := r.ReadBytes('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && len(line) > 0 {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	return json.Unmarshal(line, value)
}

// Pipe moves bytes between the two hops of the channel until each side closes, propagating a
// half-close rather than tearing the peer down, so a request/response exchange completes in both
// directions.
//
// Both forwarders are byte pipes. Neither parses HTTP, MCP frames, or TLS, which is what lets
// streamable HTTP, Server-Sent Events, and long-lived MCP sessions pass through unchanged and with
// no timeout of their own.
func Pipe(first, second net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(first, second)
		CloseWrite(first)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(second, first)
		CloseWrite(second)
		done <- struct{}{}
	}()
	<-done
	<-done
}

// CloseWrite half-closes a connection that supports it, so the peer sees EOF on its read side while
// this side can still receive.
func CloseWrite(connection net.Conn) {
	if half, ok := connection.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
}

// probeTimeout bounds one probe exchange once connected, so a relay that accepts and never answers cannot hang
// the caller past its own context.
const probeTimeout = 5 * time.Second

// Probe asks the channel whether every endpoint is bound and the lease exists, and returns the bind status the
// session reported. A relay that answers with the legacy Ready byte carries no status, and any other answer is
// not ready.
//
// Readiness is never probed on a data socket: connecting to one would make the relay dial the real
// host MCP server and hand it a connection that immediately closes, which is a visible, confusing
// event on a server the launcher does not own.
func Probe(ctx context.Context, controlPath string) (ready bool, status Status, err error) {
	var dialer net.Dialer
	connection, err := dialer.DialContext(ctx, "unix", controlPath)
	if err != nil {
		return false, Status{}, err
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(probeTimeout))
	if _, err := connection.Write([]byte{RoleProbe}); err != nil {
		return false, Status{}, err
	}
	reader := bufio.NewReader(connection)
	answer, err := reader.ReadByte()
	if err != nil {
		return false, Status{}, err
	}
	switch answer {
	case ReadyWithStatus:
		if err := ReadFrame(reader, &status); err != nil {
			return false, Status{}, err
		}
		return true, status, nil
	case Ready:
		return true, Status{}, nil
	}
	return false, Status{}, nil
}
