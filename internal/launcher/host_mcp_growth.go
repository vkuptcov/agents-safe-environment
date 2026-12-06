package launcher

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
	"github.com/vkuptcov/agents-safe-environment/internal/mcpchannel"
)

// growHostMCP applies a joining launch's resolution to a running session's relay and reports it. It leaves
// attempt.hostMCP.set as the creation set: an exec retry can still go cold and must create from it.
func (attempt *launchAttempt) growHostMCP(ctx context.Context, inspection dockercli.ContainerInspection) error {
	// Joining makes any candidate generation of this attempt unused, whatever the join then changes: the launch
	// succeeds, so no later cleanup would remove it.
	if err := attempt.hostMCP.removeCandidate(); err != nil {
		return err
	}
	if inspection.Config.Labels[hostMCPChannelLabel] == "" {
		attempt.warnSessionCannotGrow(inspection)
		return nil
	}

	adopted, err := adoptedChannel(inspection)
	if err != nil {
		return err
	}
	name := sidecarName(attempt.projectKey, adopted)
	sidecar, found, err := attempt.cli.Inspect(ctx, name)
	if err != nil {
		return fmt.Errorf("inspect host MCP relay sidecar %q: %w", name, err)
	}
	running := found && sidecar.State.Running
	retained, err := attempt.retainedRelaySet(inspection, sidecar, running)
	if err != nil {
		return err
	}
	growth, err := hostmcp.PlanGrowth(
		retained, attempt.hostMCP.discovered, attempt.hostMCP.growable, attempt.hostPortsBuiltin,
	)
	if err != nil {
		return err
	}
	// Only a changed relay set or a missing sidecar touches the relay: a launch that adds nothing leaves
	// every open forwarded connection alone.
	if len(growth.Added) > 0 || !running {
		if _, err := attempt.adoptChannel(inspection, adopted); err != nil {
			return err
		}
		if len(growth.Added) > 0 {
			if err := attempt.stopSidecar(ctx, name); err != nil {
				return err
			}
		}
		if err := attempt.ensureSidecar(ctx, name, attempt.hostMCPImageID, adopted, growth.Relay); err != nil {
			if len(growth.Added) > 0 {
				return fmt.Errorf(
					"host forwarding for this session is down until the next launch: the old relay was stopped "+
						"and its replacement failed: %w", err)
			}
			return err
		}
	}
	status, err := attempt.awaitChannelReady(ctx, adopted, name, inspection.ID)
	if err != nil {
		return err
	}
	attempt.printGrowth(growth, status)
	return nil
}

// retainedRelaySet is the set a joining launch grows from: the running sidecar's own label, or, when no
// sidecar runs, the session's creation set reduced to what this launch still resolves, so an entry that
// left the configuration is gone once the relay is rebuilt.
func (attempt *launchAttempt) retainedRelaySet(
	inspection, sidecar dockercli.ContainerInspection,
	running bool,
) (hostmcp.Set, error) {
	if running {
		return hostmcp.ParseLabel(sidecar.Config.Labels[hostMCPLabel])
	}
	creation, err := hostmcp.ParseLabel(inspection.Config.Labels[hostMCPLabel])
	if err != nil {
		return hostmcp.Set{}, err
	}
	return hostmcp.RetainCreation(creation, attempt.hostMCP.discovered, attempt.hostMCP.growable), nil
}

// warnSessionCannotGrow names the growable entries a session without a channel lacks. The command still
// starts: the session works, it only cannot gain the entries.
func (attempt *launchAttempt) warnSessionCannotGrow(inspection dockercli.ContainerInspection) {
	// An unreadable label intentionally yields an empty set, so every growable entry is named.
	recorded, err := hostmcp.ParseLabel(inspection.Config.Labels[hostMCPLabel])
	if err != nil {
		recorded = hostmcp.Set{}
	}
	var missing []string
	for _, endpoint := range attempt.hostMCP.growable.Endpoints {
		if !slices.ContainsFunc(recorded.Endpoints, func(other hostmcp.Endpoint) bool {
			return other.Address() == endpoint.Address()
		}) {
			missing = append(missing, endpoint.Describe())
		}
	}
	if len(missing) == 0 {
		return
	}
	pronoun := "it"
	if len(missing) > 1 {
		pronoun = "them"
	}
	fmt.Fprintf(attempt.docker.Stderr,
		"warning: %s not forwarded: this session has no host port channel and must be recreated to forward %s\n",
		strings.Join(missing, "; "), pronoun)
}

// printGrowth reports what a join did to the relay, in the order the design fixes, and then the banner.
// Every added entry is printed here, before the launch's command starts.
func (attempt *launchAttempt) printGrowth(growth hostmcp.Growth, status mcpchannel.Status) {
	stderr := attempt.docker.Stderr
	for _, endpoint := range growth.Added {
		fmt.Fprintf(stderr, "Adding host endpoints to the running session: %s\n", endpoint.Describe())
	}
	if len(growth.Added) > 0 {
		fmt.Fprintln(stderr, "warning: the relay was restarted; open forwarded connections were closed")
	}
	for _, endpoint := range growth.Removed {
		fmt.Fprintf(stderr,
			"warning: %s is no longer configured; it stays forwarded until the session restarts\n",
			endpoint.Address())
	}
	for _, endpoint := range growth.NewMCP {
		fmt.Fprintf(stderr, "warning: MCP endpoint %s is forwarded only in a new session%s\n",
			endpoint.Describe(), hostmcp.HostPortsHint(endpoint))
	}
	for _, skipped := range growth.Skipped {
		fmt.Fprintf(stderr, "warning: %s is not forwarded: %s holds its listener until the session restarts\n",
			skipped.Entry.Address(), skipped.Holder.Address())
	}
	if growth.BuiltinOmitted != nil {
		attempt.warnBuiltinHostPort(growth.BuiltinOmitted)
	}
	for _, address := range status.Addresses {
		if address.State == mcpchannel.StateFailed {
			fmt.Fprintf(stderr, "warning: host endpoint address %s is not bound inside the session: %s\n",
				address.Address, address.Error)
		}
	}
	attempt.printForwardedEndpoints(growth.Relay)
}
