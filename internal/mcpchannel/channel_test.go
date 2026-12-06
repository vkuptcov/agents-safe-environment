package mcpchannel

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"reflect"
	"testing"
)

func TestSocketNameForIsStableAndShort(t *testing.T) {
	first := SocketNameFor("localhost:4000")
	if first != SocketNameFor("localhost:4000") {
		t.Fatal("same address gave different names")
	}
	if len(first) != 14 {
		t.Fatalf("name %q has length %d, want 14", first, len(first))
	}
	if first == SocketNameFor("localhost:4001") {
		t.Fatal("two addresses share a name")
	}
}

func TestListenAddresses(t *testing.T) {
	tests := []struct {
		host string
		port int
		want []string
	}{
		{"localhost", 4000, []string{"127.0.0.1:4000", "[::1]:4000"}},
		{"127.0.0.1", 4000, []string{"127.0.0.1:4000"}},
		{"::1", 4000, []string{"[::1]:4000"}},
	}
	for _, test := range tests {
		if got := ListenAddresses(test.host, test.port); !reflect.DeepEqual(got, test.want) {
			t.Errorf("ListenAddresses(%q, %d) = %v, want %v", test.host, test.port, got, test.want)
		}
	}
}

func TestFrameRoundTrip(t *testing.T) {
	var buffer bytes.Buffer
	list := EndpointList{Endpoints: []ListedEndpoint{{Socket: "e1.sock", Listen: []string{"127.0.0.1:1"}}}}
	status := Status{Addresses: []AddressStatus{{Address: "127.0.0.1:1", State: StateFailed, Error: "in use"}}}
	if err := WriteFrame(&buffer, list); err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(&buffer, status); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(&buffer)
	var gotList EndpointList
	var gotStatus Status
	if err := ReadFrame(reader, &gotList); err != nil {
		t.Fatal(err)
	}
	if err := ReadFrame(reader, &gotStatus); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotList, list) || !reflect.DeepEqual(gotStatus, status) {
		t.Fatalf("round trip mismatch: %+v %+v", gotList, gotStatus)
	}
}

// The launcher, the relay, and a session image built from another commit all derive names from this
// function, so its output is part of the on-disk and on-wire contract and must never drift.
func TestSocketNameForGolden(t *testing.T) {
	if got := SocketNameFor("localhost:4000"); got != "e7cdc92bb.sock" {
		t.Fatalf("SocketNameFor(localhost:4000) = %q, want e7cdc92bb.sock", got)
	}
}

// The JSON keys are the wire contract between processes built from different commits.
func TestFrameKeysArePinned(t *testing.T) {
	var buffer bytes.Buffer
	list := EndpointList{Endpoints: []ListedEndpoint{{Socket: "e1.sock", Listen: []string{"127.0.0.1:1"}}}}
	status := Status{Addresses: []AddressStatus{{Address: "127.0.0.1:1", State: StateBound}}}
	if err := WriteFrame(&buffer, list); err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(&buffer, status); err != nil {
		t.Fatal(err)
	}
	want := `{"endpoints":[{"socket":"e1.sock","listen":["127.0.0.1:1"]}]}` + "\n" +
		`{"addresses":[{"address":"127.0.0.1:1","state":"bound","error":""}]}` + "\n"
	if buffer.String() != want {
		t.Fatalf("wire frames = %q, want %q", buffer.String(), want)
	}
}

// Only an EOF at a frame boundary means the peer closed cleanly. A half-written line is a torn frame,
// and a reader that took it for a clean close would treat a crashed peer as a departed one.
func TestReadFrameDistinguishesCleanEOFFromTornFrame(t *testing.T) {
	var status Status
	if err := ReadFrame(bufio.NewReader(bytes.NewReader(nil)), &status); !errors.Is(err, io.EOF) {
		t.Fatalf("empty stream error = %v, want io.EOF", err)
	}
	err := ReadFrame(bufio.NewReader(bytes.NewReader([]byte(`{"addresses":`))), &status)
	if err == nil || errors.Is(err, io.EOF) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("partial line error = %v, want io.ErrUnexpectedEOF and not io.EOF", err)
	}
}

func TestListenerKeyUnifiesSpellingsOfOneSocket(t *testing.T) {
	if first, second := ListenerKey("[0:0:0:0:0:0:0:1]:4000"), ListenerKey("[::1]:4000"); first != second {
		t.Fatalf("IPv6 spellings gave %q and %q, want one key", first, second)
	}
	if got := ListenerKey("[::ffff:127.0.0.1]:4000"); got != "127.0.0.1:4000" {
		t.Fatalf("mapped address gave %q, want 127.0.0.1:4000", got)
	}
	if got := ListenerKey("localhost:4000"); got != "localhost:4000" {
		t.Fatalf("unparsable address gave %q, want itself", got)
	}
}
