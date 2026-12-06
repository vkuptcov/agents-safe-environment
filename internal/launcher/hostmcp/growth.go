package hostmcp

import (
	"slices"

	"github.com/vkuptcov/agents-safe-environment/internal/mcpchannel"
)

// Growth is the outcome of applying one launch's resolution to the endpoint set a live session retained.
// It is a plan, not an action: the launcher applies it and prints the warnings it implies.
type Growth struct {
	// Relay is the set the relay must serve: the retained entries plus the admitted added entries.
	Relay Set
	// Added are growable entries the retained set lacked and the relay set now serves.
	Added []Endpoint
	// Removed are retained entries the launch no longer resolves. They stay in Relay until a restart.
	Removed []Endpoint
	// NewMCP are discovered MCP endpoints the retained set lacks. They never enter Relay: MCP endpoints
	// enter a session only at its creation.
	NewMCP []NewMCPEndpoint
	// Skipped are added entries dropped because a retained entry that is no longer configured holds
	// their listener. They are forwarded after the session restarts.
	Skipped []SkippedEntry
	// BuiltinOmitted is the collision that dropped the built-in port, for the launcher to warn about.
	BuiltinOmitted error
}

// NewMCPEndpoint is a discovered MCP endpoint a live session lacks, with the advice for forwarding it now.
type NewMCPEndpoint struct {
	Endpoint
	// HostPortsHint is the suffix of the warning that names the [host_ports] entry that forwards it now. It is
	// empty when no entry can: following the advice would make every later launch fail on a collision with a
	// relay entry that holds a loopback listener of the port.
	HostPortsHint string
}

// SkippedEntry is an added entry that was not admitted and the retained entry that holds its listener.
type SkippedEntry struct {
	Entry  Endpoint
	Holder Endpoint
}

// resolution indexes what a launch resolves from every source by endpoint address.
type resolution map[string]Endpoint

func resolve(sets ...Set) resolution {
	resolved := make(resolution)
	for _, set := range sets {
		for _, endpoint := range set.Endpoints {
			existing, found := resolved[endpoint.Address()]
			if !found {
				existing = Endpoint{Host: endpoint.Host, Port: endpoint.Port}
			}
			existing.Names = append(existing.Names, endpoint.Names...)
			slices.Sort(existing.Names)
			existing.Names = slices.Compact(existing.Names)
			resolved[endpoint.Address()] = existing
		}
	}
	return resolved
}

// RetainCreation reduces the endpoint set recorded at session creation to the entries this launch
// still resolves from any source, MCP endpoints included. It can only drop creation entries and never
// admits a new one, so a removal takes effect when the sidecar is rebuilt. Names come from the
// resolution, because the recorded label carries none.
func RetainCreation(creation, discovered, growable Set) Set {
	resolved := resolve(discovered, growable)
	retained := make([]Endpoint, 0, len(creation.Endpoints))
	for _, endpoint := range creation.Endpoints {
		if current, found := resolved[endpoint.Address()]; found {
			retained = append(retained, current)
		}
	}
	return Set{Endpoints: retained}
}

// PlanGrowth computes the relay set of a joining or restarting launch: the retained set plus the
// growable entries it lacks. Discovered MCP endpoints are never admitted. builtin reports that the
// growable entries are only the built-in port, whose collision is omitted instead of failing the launch.
//
// An added entry that needs a listener held by a retained entry that is still configured fails with a
// *CollisionError, since the developer wrote both. One held by an entry that is no longer configured is
// skipped, because failing would block every later launch for an entry the developer already removed.
func PlanGrowth(retained, discovered, growable Set, builtin bool) (Growth, error) {
	resolved := resolve(discovered, growable)
	retainedAddresses := make(map[string]bool, len(retained.Endpoints))
	relay := make([]Endpoint, 0, len(retained.Endpoints)+len(growable.Endpoints))
	var growth Growth
	for _, endpoint := range retained.Endpoints {
		retainedAddresses[endpoint.Address()] = true
		current, configured := resolved[endpoint.Address()]
		if !configured {
			growth.Removed = append(growth.Removed, endpoint)
			current = Endpoint{Host: endpoint.Host, Port: endpoint.Port}
		}
		relay = append(relay, current)
	}

	growableAddresses := make(map[string]bool, len(growable.Endpoints))
	for _, candidate := range growable.Endpoints {
		growableAddresses[candidate.Address()] = true
	}
	claimed := make(map[string]Endpoint)
	for _, endpoint := range relay {
		claimSockets(claimed, endpoint)
	}
	for _, candidate := range growable.Endpoints {
		if retainedAddresses[candidate.Address()] {
			continue
		}
		entry := resolved[candidate.Address()]
		held := heldSockets(claimed, entry)
		if len(held) > 0 {
			// One configured holder among several is enough to fail: restarting would hit it, so the warning for
			// an unconfigured holder alone would promise a forwarding that never happens.
			if index := slices.IndexFunc(held, func(held heldListener) bool {
				_, configured := resolved[held.holder.Address()]
				return configured
			}); index >= 0 {
				collision := &CollisionError{First: held[index].holder, Second: entry, Address: held[index].socket}
				if !builtin {
					return Growth{}, collision
				}
				growth.BuiltinOmitted = collision
				continue
			}
			growth.Skipped = append(growth.Skipped, SkippedEntry{Entry: entry, Holder: held[0].holder})
			continue
		}
		claimSockets(claimed, entry)
		relay = append(relay, entry)
		growth.Added = append(growth.Added, entry)
	}

	for _, endpoint := range discovered.Endpoints {
		if retainedAddresses[endpoint.Address()] || growableAddresses[endpoint.Address()] ||
			allSocketsClaimed(claimed, endpoint) {
			continue
		}
		growth.NewMCP = append(growth.NewMCP, NewMCPEndpoint{
			Endpoint:      resolved[endpoint.Address()],
			HostPortsHint: hostPortsHint(claimed, endpoint),
		})
	}
	sortEndpoints(relay)
	growth.Relay = Set{Endpoints: relay}
	return growth, nil
}

func claimSockets(claimed map[string]Endpoint, endpoint Endpoint) {
	for _, address := range endpoint.Listen() {
		claimed[mcpchannel.ListenerKey(address)] = endpoint
	}
}

// heldListener is a listener socket of an endpoint that another endpoint already claims.
type heldListener struct {
	socket string
	holder Endpoint
}

// heldSockets returns every listener socket of the endpoint that another endpoint already claims, in listener
// order.
func heldSockets(claimed map[string]Endpoint, endpoint Endpoint) []heldListener {
	var held []heldListener
	for _, address := range endpoint.Listen() {
		socket := mcpchannel.ListenerKey(address)
		if holder, found := claimed[socket]; found {
			held = append(held, heldListener{socket: socket, holder: holder})
		}
	}
	return held
}

// hostPortsHint is HostPortsHint, withheld when a relay entry already holds a loopback listener of the port: the
// localhost entry the hint asks for would collide with it.
func hostPortsHint(claimed map[string]Endpoint, endpoint Endpoint) string {
	if len(heldSockets(claimed, Endpoint{Host: localhostName, Port: endpoint.Port})) > 0 {
		return ""
	}
	return HostPortsHint(endpoint)
}

// allSocketsClaimed reports that a relay entry already holds every listener socket of the endpoint, so it is
// forwarded already or about to be. The test is on the listener, not the address spelling: an MCP endpoint
// 127.0.0.1:P is covered by a localhost:P entry on its IPv4 socket, but not on the ::1 socket it lacks.
func allSocketsClaimed(claimed map[string]Endpoint, endpoint Endpoint) bool {
	return !slices.ContainsFunc(endpoint.Listen(), func(address string) bool {
		_, found := claimed[mcpchannel.ListenerKey(address)]
		return !found
	})
}

// HostPortsHint is the suffix of the new-MCP warning that tells the developer how to forward the endpoint now,
// or the empty string when no [host_ports] entry can. A [host_ports] entry is a localhost endpoint, so it only
// reaches the three loopback spellings; another loopback address such as 127.0.0.2 is a different endpoint it
// cannot stand in for. A 127.0.0.1 or ::1 endpoint and a localhost entry share a listener, so the entry makes
// the next new session fail on the collision unless it is removed first.
func HostPortsHint(endpoint Endpoint) string {
	const hint = "; add its port to [host_ports] to forward it now"
	switch endpoint.Host {
	case localhostName:
		return hint
	case "127.0.0.1", "::1":
		return hint + " and remove that entry before the next new session"
	}
	return ""
}
