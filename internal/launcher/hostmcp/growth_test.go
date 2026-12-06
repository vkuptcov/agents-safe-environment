package hostmcp_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
)

func mcpEndpoint(host string, port int, name string) hostmcp.Endpoint {
	return hostmcp.Endpoint{Host: host, Port: port, Names: []string{name}}
}

func bare(host string, port int) hostmcp.Endpoint {
	return hostmcp.Endpoint{Host: host, Port: port}
}

func setOf(endpoints ...hostmcp.Endpoint) hostmcp.Set {
	return hostmcp.Set{Endpoints: endpoints}
}

func newMCPEndpoints(growth hostmcp.Growth) []hostmcp.Endpoint {
	var endpoints []hostmcp.Endpoint
	for _, item := range growth.NewMCP {
		endpoints = append(endpoints, item.Endpoint)
	}
	return endpoints
}

func TestRetainCreation(t *testing.T) {
	creation := setOf(bare("127.0.0.1", 8080), bare("localhost", 11434), bare("localhost", 4000))
	discovered := setOf(mcpEndpoint("127.0.0.1", 8080, "codex:a"), mcpEndpoint("127.0.0.1", 9999, "codex:new"))
	growable := setOf(hostmcp.PortEndpoint("ollama", 11434))

	retained := hostmcp.RetainCreation(creation, discovered, growable)

	require.Equal(t, setOf(mcpEndpoint("127.0.0.1", 8080, "codex:a"), hostmcp.PortEndpoint("ollama", 11434)), retained,
		"unresolved entries drop, resolved ones take names from the resolution, and new ones are never admitted")
	require.Empty(t, hostmcp.RetainCreation(creation, hostmcp.Set{}, hostmcp.Set{}).Endpoints,
		"nothing resolved retains nothing")
}

func TestPlanGrowth(t *testing.T) {
	ollama := hostmcp.PortEndpoint("ollama", 11434)
	t.Run("added", func(t *testing.T) {
		growth, err := hostmcp.PlanGrowth(
			setOf(bare("127.0.0.1", 8080)), setOf(mcpEndpoint("127.0.0.1", 8080, "codex:a")), setOf(ollama), false)
		require.NoError(t, err)
		require.Equal(t, []hostmcp.Endpoint{ollama}, growth.Added)
		require.Equal(t, setOf(mcpEndpoint("127.0.0.1", 8080, "codex:a"), ollama), growth.Relay,
			"the relay set is sorted and carries resolved names")
		require.Empty(t, growth.Removed)
		require.Empty(t, growth.NewMCP)
	})
	t.Run("nothing added", func(t *testing.T) {
		growth, err := hostmcp.PlanGrowth(setOf(bare("localhost", 11434)), hostmcp.Set{}, setOf(ollama), false)
		require.NoError(t, err)
		require.Empty(t, growth.Added)
		require.Equal(t, setOf(ollama), growth.Relay)
	})
	t.Run("removed entry stays in the relay set without names", func(t *testing.T) {
		growth, err := hostmcp.PlanGrowth(setOf(bare("127.0.0.1", 8080), bare("localhost", 11434)),
			hostmcp.Set{}, setOf(ollama), false)
		require.NoError(t, err)
		require.Equal(t, []hostmcp.Endpoint{bare("127.0.0.1", 8080)}, growth.Removed)
		require.Equal(t, setOf(bare("127.0.0.1", 8080), ollama), growth.Relay)
	})
	t.Run("new MCP endpoints never enter the relay", func(t *testing.T) {
		local := mcpEndpoint("127.0.0.1", 9999, "codex:new")
		remote := mcpEndpoint("127.0.0.2", 9998, "codex:other")
		growth, err := hostmcp.PlanGrowth(hostmcp.Set{}, setOf(remote, local), hostmcp.Set{}, false)
		require.NoError(t, err)
		require.Equal(t, []hostmcp.Endpoint{remote, local}, newMCPEndpoints(growth))
		require.Equal(t, hostmcp.HostPortsHint(remote), growth.NewMCP[0].HostPortsHint)
		require.Equal(t, hostmcp.HostPortsHint(local), growth.NewMCP[1].HostPortsHint)
		require.Empty(t, growth.Relay.Endpoints)
		const hint = "; add its port to [host_ports] to forward it now"
		require.Equal(t, hint+" and remove that entry before the next new session", hostmcp.HostPortsHint(local),
			"a 127.0.0.1 endpoint shares a listener with a localhost entry, so the entry must go before a new session")
		require.Equal(t, hint, hostmcp.HostPortsHint(bare("localhost", 1)), "localhost is hinted")
		require.Contains(t, hostmcp.HostPortsHint(bare("::1", 1)), "remove that entry", "::1 shares a listener too")
		require.Empty(t, hostmcp.HostPortsHint(remote), "another loopback address is not hinted")
	})
	t.Run("new MCP endpoint whose listeners are all claimed is not reported", func(t *testing.T) {
		local := mcpEndpoint("127.0.0.1", 11434, "codex:a")
		growth, err := hostmcp.PlanGrowth(hostmcp.Set{}, setOf(local), setOf(ollama), false)
		require.NoError(t, err)
		require.Equal(t, []hostmcp.Endpoint{ollama}, growth.Added)
		require.Empty(t, growth.NewMCP, "the localhost entry claims 127.0.0.1:11434 already")
		spelled := mcpEndpoint("0:0:0:0:0:0:0:1", 11434, "codex:b")
		growth, err = hostmcp.PlanGrowth(setOf(bare("::1", 11434)), setOf(spelled), hostmcp.Set{}, false)
		require.NoError(t, err)
		require.Empty(t, growth.NewMCP, "a retained entry on the same listener spelled differently claims it")
	})
	t.Run("new MCP endpoint with a listener nothing claims is reported", func(t *testing.T) {
		local := mcpEndpoint("localhost", 4000, "codex:a")
		growth, err := hostmcp.PlanGrowth(setOf(bare("127.0.0.1", 4000)), setOf(local), hostmcp.Set{}, false)
		require.NoError(t, err)
		require.Equal(t, []hostmcp.Endpoint{local}, newMCPEndpoints(growth), "its ::1 listener is unclaimed")
	})
	t.Run("new MCP endpoint whose port a configured relay entry holds gets no hint", func(t *testing.T) {
		held := mcpEndpoint("127.0.0.1", 4000, "codex:a")
		wanted := mcpEndpoint("localhost", 4000, "claude:user:b")
		growth, err := hostmcp.PlanGrowth(setOf(bare("127.0.0.1", 4000)), setOf(held, wanted), hostmcp.Set{}, false)
		require.NoError(t, err)
		require.Len(t, growth.NewMCP, 1)
		require.Equal(t, wanted, growth.NewMCP[0].Endpoint)
		require.Empty(t, growth.NewMCP[0].HostPortsHint, "a localhost entry would collide with 127.0.0.1:4000")

		other := mcpEndpoint("127.0.0.1", 4001, "codex:c")
		growth, err = hostmcp.PlanGrowth(setOf(bare("::1", 4001)), setOf(other), hostmcp.Set{}, false)
		require.NoError(t, err)
		require.Len(t, growth.NewMCP, 1)
		require.Empty(t, growth.NewMCP[0].HostPortsHint, "the ::1 socket of the port is held too")
	})
	t.Run("empty retained admits every growable entry", func(t *testing.T) {
		growth, err := hostmcp.PlanGrowth(hostmcp.Set{}, hostmcp.Set{}, setOf(ollama), false)
		require.NoError(t, err)
		require.Equal(t, []hostmcp.Endpoint{ollama}, growth.Added)
		require.Equal(t, setOf(ollama), growth.Relay)
	})
	t.Run("collision with a configured entry fails", func(t *testing.T) {
		held := mcpEndpoint("::1", 11434, "codex:a")
		_, err := hostmcp.PlanGrowth(setOf(bare("::1", 11434)), setOf(held), setOf(ollama), false)
		var collision *hostmcp.CollisionError
		require.ErrorAs(t, err, &collision)
		require.Equal(t, "[::1]:11434", collision.Address)
		require.Equal(t, "[::1]:11434", collision.First.Address())
		require.Equal(t, "localhost:11434", collision.Second.Address())
	})
	t.Run("collision with an unconfigured entry is skipped", func(t *testing.T) {
		growth, err := hostmcp.PlanGrowth(setOf(bare("::1", 11434)), hostmcp.Set{}, setOf(ollama), false)
		require.NoError(t, err)
		require.Equal(t, []hostmcp.SkippedEntry{{Entry: ollama, Holder: bare("::1", 11434)}}, growth.Skipped)
		require.Empty(t, growth.Added)
		require.Equal(t, setOf(bare("::1", 11434)), growth.Relay)
	})
	t.Run("two added entries needing one listener fail", func(t *testing.T) {
		_, err := hostmcp.PlanGrowth(hostmcp.Set{}, hostmcp.Set{},
			setOf(mcpEndpoint("::1", 11434, "host_ports:a"), ollama), false)
		var collision *hostmcp.CollisionError
		require.ErrorAs(t, err, &collision)
		require.Equal(t, "[::1]:11434", collision.Address)
	})
	t.Run("collision with any configured holder fails even when another holder is unconfigured", func(t *testing.T) {
		retained := setOf(bare("127.0.0.1", 5000), bare("::1", 5000))
		configured := mcpEndpoint("::1", 5000, "codex:b")
		tool := hostmcp.PortEndpoint("tool", 5000)
		_, err := hostmcp.PlanGrowth(retained, setOf(configured), setOf(tool), false)
		var collision *hostmcp.CollisionError
		require.ErrorAs(t, err, &collision)
		require.Equal(t, "[::1]:5000", collision.First.Address(), "the error names the configured holder")
		require.Equal(t, "[::1]:5000", collision.Address)

		growth, err := hostmcp.PlanGrowth(retained, setOf(configured), setOf(tool), true)
		require.NoError(t, err)
		require.ErrorAs(t, growth.BuiltinOmitted, &collision, "the built-in port is omitted, not skipped")
		require.Empty(t, growth.Skipped)
	})
	t.Run("collision with several unconfigured holders is skipped", func(t *testing.T) {
		retained := setOf(bare("127.0.0.1", 5000), bare("::1", 5000))
		tool := hostmcp.PortEndpoint("tool", 5000)
		growth, err := hostmcp.PlanGrowth(retained, hostmcp.Set{}, setOf(tool), false)
		require.NoError(t, err)
		require.Equal(t, []hostmcp.SkippedEntry{{Entry: tool, Holder: bare("127.0.0.1", 5000)}}, growth.Skipped)
		require.Empty(t, growth.Added)
	})
	t.Run("built-in collision with an unconfigured holder is skipped", func(t *testing.T) {
		growth, err := hostmcp.PlanGrowth(setOf(bare("::1", 11434)), hostmcp.Set{}, setOf(ollama), true)
		require.NoError(t, err)
		require.NoError(t, growth.BuiltinOmitted, "an unconfigured holder is skipped, as for any added entry")
		require.Equal(t, []hostmcp.SkippedEntry{{Entry: ollama, Holder: bare("::1", 11434)}}, growth.Skipped)
	})
	t.Run("built-in collision is omitted", func(t *testing.T) {
		held := mcpEndpoint("::1", 11434, "codex:a")
		growth, err := hostmcp.PlanGrowth(setOf(bare("::1", 11434)), setOf(held), setOf(ollama), true)
		require.NoError(t, err)
		var collision *hostmcp.CollisionError
		require.ErrorAs(t, growth.BuiltinOmitted, &collision)
		require.Empty(t, growth.Added)
		require.Equal(t, setOf(held), growth.Relay)
	})
}

func TestBannerLinePrintsAddressAloneForUnnamedEntry(t *testing.T) {
	t.Parallel()
	set := hostmcp.Set{Endpoints: []hostmcp.Endpoint{
		{Host: "localhost", Port: 4000},
		hostmcp.PortEndpoint("ollama", 11434),
	}}
	got := set.BannerLines()
	if len(got) != 2 || got[0] != "localhost:4000" || got[1] != "host_ports:ollama -> localhost:11434" {
		t.Fatalf("BannerLines() = %q, want the address alone for the unnamed entry", got)
	}
}
