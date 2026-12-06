package mcpchannel

import (
	"bufio"
	"bytes"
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
