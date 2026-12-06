package launcher

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
	"github.com/vkuptcov/agents-safe-environment/internal/mcpchannel"
)

const (
	hostMCPLabel        = "agents-safe.host-mcp"
	hostMCPChannelLabel = "agents-safe.host-mcp-channel"
	hostMCPSidecarLabel = "agents-safe.host-mcp-sidecar"
	hostMCPImageLabel   = "agents-safe.host-mcp-image"
	hostMCPEnv          = "AGENTS_SAFE_HOST_MCP"

	// sidecarInitialLeaseTimeout must exceed both the cold sidecar-create-to-first-lease bound and
	// serve's lease retry interval, or a sidecar gives up on a session that is still starting and
	// each later launcher repeats the same failed cycle.
	sidecarInitialLeaseTimeout = 60 * time.Second

	// readinessTimeout must in turn exceed the sidecar's, or the launcher can give up while a sidecar
	// that would still be leased is waiting.
	readinessTimeout = 90 * time.Second

	// sessionCreateTimeout is the launcher's half of the cold-start bound. Together with serve's own
	// 20s pre-lease deadline it makes that bound a fact rather than an assumption.
	sessionCreateTimeout = 20 * time.Second

	readinessPollInterval = 50 * time.Millisecond
)

// hostMCPPlan is one launch attempt's forwarding decision: the endpoint sets it resolved and the
// channel it will use. A launch with forwarding disabled leaves it zero, which is the zero-cost path
// through every step below.
type hostMCPPlan struct {
	// enabled is true unless forwarding is disabled. A joining launch grows a session only when enabled.
	enabled bool
	// discovered are the MCP endpoints found in the product configurations. They enter a session only at
	// its creation.
	discovered hostmcp.Set
	// growable are the [host_ports] entries, or the built-in port: the only entries that grow a live session.
	growable hostmcp.Set
	// set is the creation set: discovered merged with growable, minus a built-in port that collides. After a
	// join it is the relay set the session now forwards.
	set hostmcp.Set
	// creationErr is a non-built-in collision in the creation set. It fails only a cold create, because a
	// joining launch never merges discovered endpoints into the relay set.
	creationErr error
	// builtinOmitted is the collision that dropped the built-in port from the creation set.
	builtinOmitted error
	// channelErr is why no channel can be allocated, or nil. Only a cold create consults it.
	channelErr error
	// channelDecided records that the cold create already decided between a channel and none, so a retry
	// does not repeat its warnings.
	channelDecided bool
	// withChannel is the cold create's decision: the session gets a channel and a relay.
	withChannel bool
	channel     hostmcp.Channel
	// candidate is true while this attempt owns the channel it allocated. It becomes false once the
	// attempt adopts a running session's channel instead, because a launcher removes only what its
	// own attempt created.
	candidate bool
	// sidecarStarted records that this attempt created and started its candidate sidecar, so a
	// launch that fails afterwards can stop it promptly instead of leaving it to its initial-lease
	// timeout.
	sidecarStarted bool
	// sessionID is set once this attempt's session container is created. A post-create failure must
	// stop that session before the generation is removed, or the session would keep the directory
	// bind-mounted while its host pathname disappears, breaking a later sidecar's recovery.
	sessionID string
}

// removeCandidate discards a generation this attempt allocated and then did not use, after which the attempt
// no longer owns a candidate.
func (forwarding *hostMCPPlan) removeCandidate() error {
	if !forwarding.candidate {
		return nil
	}
	if err := forwarding.channel.Remove(); err != nil {
		return err
	}
	forwarding.candidate = false
	return nil
}

// cleanupCandidate unwinds a candidate this attempt allocated but did not hand off: it stops the
// session container it created, then the candidate sidecar it started, then removes the generation
// directory.
//
// It removes only this attempt's own resources and adopts nothing, so a launch that already adopted
// a running session's channel is left untouched. Three rules keep it safe:
//
//   - The session is stopped before the generation is removed, so a still-running session never has
//     its bind-mounted channel unlinked from under it.
//   - The generation is removed only if every stop succeeded, so a container that could not be
//     stopped keeps its directory.
//   - Cleanup runs on a context detached from the launch's, so a cancelled or timed-out launch still
//     unwinds rather than skipping the stops and unlinking a live channel anyway.
func (attempt *launchAttempt) cleanupCandidate(parent context.Context) error {
	if !attempt.hostMCP.candidate {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), containerStateTimeout)
	defer cancel()

	var errs []error
	if attempt.hostMCP.sessionID != "" {
		if err := attempt.cli.Stop(ctx, attempt.containerName, containerStopTimeout); err != nil {
			errs = append(errs, fmt.Errorf("stop session after failed host MCP launch: %w", err))
		}
	}
	if attempt.hostMCP.sidecarStarted {
		name := sidecarName(attempt.projectKey, attempt.hostMCP.channel)
		if err := attempt.stopSidecar(ctx, name); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		if err := attempt.hostMCP.removeCandidate(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// sidecarName is the relay sidecar's deterministic name.
//
// The generation makes each launch attempt's name distinct, so two attempts both create a sidecar
// and the session container's name remains the sole arbiter of creation. It also keeps successive
// sessions distinct, so a departing sidecar cannot hold the name an arriving one needs.
func sidecarName(projectKey string, channel hostmcp.Channel) string {
	return "agents-safe-mcp-" + projectKey + "-" + channel.Name
}

// planHostMCP resolves the forwarded endpoint sets before the creation fingerprint is computed.
//
// The creation set is the discovered Codex, Claude, and Cline MCP endpoints merged with the configured host
// ports. Disabled forwarding skips both and reads no product file. A collision is deferred, not returned:
// a joining launch never merges the two sets, so only a cold create fails on it (see decideColdChannel).
func (attempt *launchAttempt) planHostMCP() error {
	if forwardingDisabled(attempt.noHostPorts, attempt.plan) {
		// Disabled forwarding and an omitted logical channel role perform no product config read.
		return nil
	}
	discovered, err := hostmcp.DiscoverAll(attempt.hostMCPSources())
	if err != nil {
		return err
	}
	growable := hostmcp.Set{Endpoints: make([]hostmcp.Endpoint, 0, len(attempt.hostPorts))}
	for _, port := range attempt.hostPorts {
		growable.Endpoints = append(growable.Endpoints, hostmcp.PortEndpoint(port.Name, port.Port))
	}
	plan := &attempt.hostMCP
	plan.enabled = true
	plan.discovered = discovered
	plan.growable = growable
	plan.set, err = hostmcp.Merge(discovered, growable)
	var collision *hostmcp.CollisionError
	if errors.As(err, &collision) && attempt.hostPortsBuiltin {
		plan.builtinOmitted = err
		plan.set, err = discovered, nil
	}
	plan.creationErr = err
	plan.channelErr = hostmcp.ChannelAvailable(attempt.docker.lookupEnv(), attempt.projectKey, plan.set.Endpoints)
	return nil
}

// decideColdChannel settles, before any cold-create resource is made, whether the new session gets a
// channel and a relay. It runs once per launch.
//
// Every session with forwarding enabled gets a channel, so a session created with nothing to forward can
// still grow. Without a usable channel directory, explicit entries fail the launch; an empty set or the
// built-in port alone creates the session without a channel and says it cannot grow.
func (attempt *launchAttempt) decideColdChannel() error {
	plan := &attempt.hostMCP
	if !plan.enabled || plan.channelDecided {
		return nil
	}
	plan.channelDecided = true
	if plan.creationErr != nil {
		return plan.creationErr
	}
	if plan.builtinOmitted != nil {
		attempt.warnBuiltinHostPort(plan.builtinOmitted)
	}
	if plan.channelErr == nil {
		plan.withChannel = true
		return nil
	}
	explicit := !plan.discovered.Empty() || (!attempt.hostPortsBuiltin && !plan.growable.Empty())
	if explicit {
		return plan.channelErr
	}
	if attempt.hostPortsBuiltin {
		attempt.warnBuiltinHostPort(plan.channelErr)
	}
	fmt.Fprintln(attempt.docker.Stderr,
		"warning: no host port channel is available; this session cannot forward ports added later")
	return nil
}

// warnBuiltinHostPort reports that the built-in host port is not forwarded and why.
func (attempt *launchAttempt) warnBuiltinHostPort(cause error) {
	endpoint := hostmcp.PortEndpoint(projectenv.BuiltinHostPortName, projectenv.BuiltinHostPort)
	fmt.Fprintf(attempt.docker.Stderr, "warning: built-in host port %s (%s) is not forwarded: %v\n",
		projectenv.BuiltinHostPortName, endpoint.Address(), cause)
}

// hostMCPSources locates the trusted product configurations through the binds this launch resolved.
func (attempt *launchAttempt) hostMCPSources() hostmcp.Sources {
	hostHome := attempt.docker.HostHome
	sources := hostmcp.Sources{ProjectRoot: attempt.plan.ProjectRoot}
	sources.CodexHome, _ = attempt.hostPathForRole(projectenv.RoleCodexHome, containerCodexHome(hostHome))
	if path, found := attempt.hostPathForRole(projectenv.RoleClaudeConfig, filepath.Join(hostHome, ".claude.json")); found {
		sources.ClaudeConfigFile = path
	} else if path, found := attempt.hostPathForRole(
		projectenv.RoleClaudeHome, filepath.Join(containerClaudeConfigDir(hostHome), ".claude.json"),
	); found {
		sources.ClaudeConfigFile = path
	}
	sources.ClineMCPSettings, _ = attempt.hostPathForRole(
		projectenv.RoleClineState,
		filepath.Join(containerClineHome(hostHome), "data", "settings", "cline_mcp_settings.json"),
	)
	return sources
}

// hostPathForRole maps a fixed container path to its host path through the bind that carries the role.
// Normalization may absorb a role into an ancestor bind, so the bind's source is not the role's own directory;
// the container path is made relative to the bind's target and joined to its source. It reports false when the
// role is absent or the path lies outside the carrying bind.
func (attempt *launchAttempt) hostPathForRole(role projectenv.MountRole, containerPath string) (string, bool) {
	mount, found := attempt.plan.MountForRole(role)
	if !found {
		return "", false
	}
	relative, err := filepath.Rel(mount.Target, containerPath)
	if err != nil || !filepath.IsLocal(relative) {
		return "", false
	}
	return filepath.Join(mount.Source, relative), true
}

// allocateHostMCPCandidate performs the first host-side mutation for a cold forwarding session.
// It must run only after the fingerprint has ruled out running-container adoption.
func (attempt *launchAttempt) allocateHostMCPCandidate() error {
	if !attempt.hostMCP.withChannel || attempt.hostMCP.candidate {
		return nil
	}
	channel, err := hostmcp.NewChannel(
		attempt.docker.lookupEnv(), attempt.projectKey, attempt.hostMCP.set.Endpoints,
	)
	if err != nil {
		return err
	}
	attempt.hostMCP.channel = channel
	attempt.hostMCP.candidate = true
	return nil
}

// reallocateHostMCPCandidate allocates a fresh generation for a replacement session. A previous
// generation may still belong to a departing sidecar, so it is never removed or reused here.
func (attempt *launchAttempt) reallocateHostMCPCandidate() error {
	if !attempt.hostMCP.withChannel {
		return nil
	}
	channel, err := hostmcp.NewChannel(
		attempt.docker.lookupEnv(), attempt.projectKey, attempt.hostMCP.set.Endpoints,
	)
	if err != nil {
		return err
	}
	attempt.hostMCP.channel = channel
	attempt.hostMCP.candidate = true
	attempt.hostMCP.sidecarStarted = false
	attempt.hostMCP.sessionID = ""
	return nil
}

// channelProtocolLabel names the image label that declares which relay/serve channel protocol the image
// implements. A growing session needs protocol 2, so an older image must be rebuilt, not reused.
const (
	channelProtocolLabel   = "agents-safe.channel-protocol"
	channelProtocolVersion = "2"
)

// resolveHostMCPImage pins this launch to one immutable image ID, so the session container and its
// sidecar cannot end up on different builds of a private protocol. It also enforces the image's channel
// protocol label, so an image that predates the lease list fails here, before any container exists. It runs
// only when the session gets a channel: without one there is no sidecar and no protocol.
func (attempt *launchAttempt) resolveHostMCPImage(ctx context.Context) error {
	if !attempt.hostMCP.withChannel {
		return nil
	}
	imageID, err := attempt.cli.ResolveImageID(ctx, attempt.image)
	if err != nil {
		return err
	}
	inspection, err := attempt.cli.InspectImage(ctx, imageID)
	if err != nil {
		return err
	}
	if inspection.Config.Labels[channelProtocolLabel] != channelProtocolVersion {
		return fmt.Errorf(
			"image %q does not declare %s %s; rebuild it (make docker-build)",
			attempt.image, channelProtocolLabel, channelProtocolVersion,
		)
	}
	attempt.hostMCPImageID = imageID
	return nil
}

// createSessionWithHostMCP creates this attempt's sidecar and then its session container, in the
// order the design fixes: the generation directory exists, then the sidecar, then the session.
func (attempt *launchAttempt) createSessionWithHostMCP(
	ctx context.Context,
) (string, bool, error) {
	if err := attempt.allocateHostMCPCandidate(); err != nil {
		return "", false, err
	}
	if attempt.hostMCP.withChannel {
		name := sidecarName(attempt.projectKey, attempt.hostMCP.channel)
		if err := attempt.ensureSidecar(
			ctx, name, attempt.hostMCPImageID, attempt.hostMCP.channel, attempt.hostMCP.set,
		); err != nil {
			return "", false, err
		}
		// The candidate sidecar is now this attempt's to clean up if the launch fails from here.
		attempt.hostMCP.sidecarStarted = true
	}
	// When this session has a channel, the session create is the launcher's half of the cold-start
	// bound: a wedged `docker run` that outlasts it would let the sidecar reach its initial-lease
	// timeout before serve could ever lease. Bound it so that bound is a fact, not an assumption. A
	// session without a channel keeps the parent context and its existing behavior.
	createCtx := ctx
	if attempt.hostMCP.withChannel {
		bounded, cancel := context.WithTimeout(ctx, sessionCreateTimeout)
		defer cancel()
		createCtx = bounded
	}
	containerID, conflict, err := attempt.createContainer(createCtx)
	if err != nil || conflict {
		return containerID, conflict, err
	}
	// The session now exists, so a later failure must stop it before removing the generation.
	attempt.hostMCP.sessionID = containerID
	if err := attempt.awaitSessionReady(ctx, containerID); err != nil {
		return "", false, err
	}
	if err := attempt.awaitHostMCPReady(ctx, containerID); err != nil {
		return "", false, err
	}
	return containerID, false, nil
}

// awaitHostMCPReady blocks until the channel is ready, then prints the forwarded set.
//
// A non-empty set is always printed before the command starts, because this feature widens the
// security boundary and that must never be silent.
func (attempt *launchAttempt) awaitHostMCPReady(ctx context.Context, sessionID string) error {
	if !attempt.hostMCP.withChannel {
		return nil
	}
	name := sidecarName(attempt.projectKey, attempt.hostMCP.channel)
	if _, err := attempt.awaitChannelReady(ctx, attempt.hostMCP.channel, name, sessionID); err != nil {
		return err
	}
	attempt.printForwardedEndpoints()
	return nil
}

// printForwardedEndpoints prints one banner line per endpoint of the forwarded set.
func (attempt *launchAttempt) printForwardedEndpoints() {
	for _, line := range attempt.hostMCP.set.BannerLines() {
		fmt.Fprintf(attempt.docker.Stderr, "Forwarding host endpoints: %s\n", line)
	}
}

// discardHostMCPCandidate stops and awaits only this attempt's own sidecar and removes only its own
// generation, for the race loser that must keep its candidate transient. It adopts nothing: the
// winner's resources are not this attempt's to touch. Once its generation is removed, this attempt
// no longer owns a candidate; a later cold retry allocates a fresh one.
func (attempt *launchAttempt) discardHostMCPCandidate(ctx context.Context) error {
	if err := attempt.cleanupCandidate(ctx); err != nil {
		return err
	}
	attempt.hostMCP.sidecarStarted = false
	return nil
}

// reuseHostMCPAfterWait re-inspects a container that became reusable while this attempt waited, and
// applies post-wait adoption to it. A launch with forwarding disabled remains a no-op unless --force-exec
// must report that it is bypassing a fingerprint mismatch.
func (attempt *launchAttempt) reuseHostMCPAfterWait(ctx context.Context) error {
	if !attempt.hostMCP.enabled && !attempt.forceExec {
		return nil
	}
	inspection, found, err := attempt.inspectOwnedContainer(ctx)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("managed container %q vanished before host MCP reuse", attempt.containerName)
	}
	if err := attempt.validateRunningFingerprint(inspection); err != nil {
		return err
	}
	return attempt.reuseHostMCP(ctx, inspection)
}

// reuseHostMCP validates a running session's forwarding against this launch's resolution, adopts its
// channel, and recreates a sidecar that has died.
func (attempt *launchAttempt) reuseHostMCP(ctx context.Context, inspection dockercli.ContainerInspection) error {
	if attempt.forcedFingerprintMismatch(inspection) {
		// --force-exec only bypasses fingerprint equality. The current launch may have resolved a
		// different endpoint set, channel shape, or no forwarding at all, so host-MCP reconciliation
		// must not modify the already-running container's creation-time contract.
		running := inspection.Config.Labels[launchConfigLabel]
		fmt.Fprintf(
			attempt.docker.Stderr,
			"warning: --force-exec: executing in managed session container %q (ID %q) despite "+
				"creation fingerprint mismatch (running %q, requested %q); "+
				"the container's existing creation-time configuration remains in effect\n",
			attempt.containerName, inspection.ID, running, attempt.launchFingerprint,
		)
		if err := attempt.hostMCP.removeCandidate(); err != nil {
			return err
		}
		return nil
	}
	if !attempt.hostMCP.enabled {
		return nil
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
			return err
		}
	}
	status, err := attempt.awaitChannelReady(ctx, adopted, name, inspection.ID)
	if err != nil {
		return err
	}
	attempt.hostMCP.set = growth.Relay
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
	recorded, err := hostmcp.ParseLabel(inspection.Config.Labels[hostMCPLabel])
	if err != nil {
		recorded = hostmcp.Set{}
	}
	var missing []string
	for _, endpoint := range attempt.hostMCP.growable.Endpoints {
		if !slices.ContainsFunc(recorded.Endpoints, func(other hostmcp.Endpoint) bool {
			return other.Address() == endpoint.Address()
		}) {
			missing = append(missing, endpointText(endpoint))
		}
	}
	if len(missing) == 0 {
		return
	}
	fmt.Fprintf(attempt.docker.Stderr,
		"warning: %s not forwarded: this session has no host port channel and must be recreated to forward them\n",
		strings.Join(missing, "; "))
}

// endpointText is "<names> -> <address>", the form the banner uses.
func endpointText(endpoint hostmcp.Endpoint) string {
	return strings.Join(endpoint.Names, ", ") + " -> " + endpoint.Address()
}

// printGrowth reports what a join did to the relay, in the order the design fixes, and then the banner.
// Every added entry is printed here, before the launch's command starts.
func (attempt *launchAttempt) printGrowth(growth hostmcp.Growth, status mcpchannel.Status) {
	stderr := attempt.docker.Stderr
	for _, endpoint := range growth.Added {
		fmt.Fprintf(stderr, "Adding host endpoints to the running session: %s\n", endpointText(endpoint))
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
		hint := ""
		if hostmcp.HintsHostPorts(endpoint) {
			hint = "; add its port to [host_ports] to forward it now"
		}
		fmt.Fprintf(stderr, "warning: MCP endpoint %s is forwarded only in a new session%s\n",
			endpointText(endpoint), hint)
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
	attempt.printForwardedEndpoints()
}

// prepareHostMCPRestart rebuilds the forwarding resources a stopped persistent session needs before
// it can be started again, in the cold-create order: the generation directory, then the sidecar.
// Channel readiness is awaited by the caller's ordinary post-wait reuse step once the session runs.
//
// The stopped session still bind-mounts the generation it recorded, but its sidecar removed that
// directory on lease EOF, so the directory must exist again before `docker start`, and bootstrap
// will not complete without a relay to lease from. Unlike a running session, a stopped one therefore
// cannot be force-adopted "as is": under --force-exec the relay is rebuilt from the endpoints the
// container recorded, never from the current launch's resolution, which may differ or forward
// nothing. A container that recorded no channel needs nothing.
func (attempt *launchAttempt) prepareHostMCPRestart(
	ctx context.Context,
	inspection dockercli.ContainerInspection,
) error {
	generation := inspection.Config.Labels[hostMCPChannelLabel]
	if generation == "" {
		// A session without a channel has no relay to rebuild.
		return nil
	}
	creation, err := hostmcp.ParseLabel(inspection.Config.Labels[hostMCPLabel])
	if err != nil {
		return err
	}
	relay := creation
	if !attempt.forcedFingerprintMismatch(inspection) {
		plan := attempt.hostMCP
		growth, err := hostmcp.PlanGrowth(
			hostmcp.RetainCreation(creation, plan.discovered, plan.growable),
			plan.discovered, plan.growable, attempt.hostPortsBuiltin,
		)
		if err != nil {
			return err
		}
		relay = growth.Relay
	}
	channel, err := hostmcp.EnsureChannel(attempt.docker.lookupEnv(), attempt.projectKey, generation)
	if err != nil {
		return err
	}
	_, err = attempt.adoptChannelAndEnsureSidecar(ctx, inspection, channel, relay)
	return err
}

// adoptChannel makes the session's own channel this attempt's, discarding the candidate it allocated,
// and pins this attempt to the session's own image: not the reference this later launcher was given,
// which may name a tag that has moved since. It returns the image ID.
func (attempt *launchAttempt) adoptChannel(
	inspection dockercli.ContainerInspection,
	channel hostmcp.Channel,
) (string, error) {
	if err := attempt.hostMCP.removeCandidate(); err != nil {
		return "", err
	}
	attempt.hostMCP.channel = channel
	imageID := inspection.Image
	if imageID == "" {
		return "", errors.New("the session records no image ID")
	}
	attempt.hostMCPImageID = imageID
	return imageID, nil
}

// adoptChannelAndEnsureSidecar adopts the session's channel and ensures a relay sidecar serving set
// for it. It returns the sidecar name.
func (attempt *launchAttempt) adoptChannelAndEnsureSidecar(
	ctx context.Context,
	inspection dockercli.ContainerInspection,
	channel hostmcp.Channel,
	set hostmcp.Set,
) (string, error) {
	imageID, err := attempt.adoptChannel(inspection, channel)
	if err != nil {
		return "", err
	}
	name := sidecarName(attempt.projectKey, channel)
	if err := attempt.ensureSidecar(ctx, name, imageID, channel, set); err != nil {
		return "", err
	}
	return name, nil
}

// buildSidecarRequest encodes the relay sidecar's create request.
//
// Every confinement here is load-bearing. The sidecar gains exactly one thing over the session
// container -- the host network namespace, which is the capability this feature exists to provide --
// and nothing else.
func (docker *DockerLauncher) buildSidecarRequest(
	name string,
	imageID string,
	channel hostmcp.Channel,
	set hostmcp.Set,
	projectRoot string,
) dockercli.CreateRequest {
	labels := slices.Concat(
		// A role marker distinct from agents-safe.managed, which stays reserved for session
		// containers and their discovery filters.
		[]dockercli.KeyValue{{Key: hostMCPSidecarLabel, Value: "true"}},
		docker.ownershipLabels(projectRoot),
		[]dockercli.KeyValue{
			{Key: hostMCPLabel, Value: set.Label()},
			{Key: hostMCPChannelLabel, Value: channel.Generation},
			{Key: hostMCPImageLabel, Value: imageID},
		},
	)
	return dockercli.CreateRequest{
		Image:          imageID,
		Name:           name,
		User:           strconv.Itoa(docker.HostUID) + ":" + strconv.Itoa(docker.HostGID),
		NetworkMode:    "host",
		ReadOnlyRootfs: true,
		CapDrop:        []string{"ALL"},
		SecurityOpt:    []string{"no-new-privileges"},
		// No Runtime: the sidecar is the only container this project creates with the Docker
		// default, because it runs no nested workload.
		Labels:  labels,
		Mounts:  []dockercli.Mount{{Source: channel.Parent, Target: hostmcp.SidecarTarget}},
		Command: set.RelayCommand(channel, sidecarInitialLeaseTimeout),
	}
}

// ensureSidecar creates the relay sidecar, adopting one that is already running and awaiting the
// release of a name a departing sidecar still holds.
//
// A running container under this name is this session's own sidecar: the name embeds a random
// generation, so holding it requires already knowing it, and the only way to learn it is through the
// host Docker daemon, which means the invoking user. A stopped one is Docker's asynchronous --rm
// removal, not a competing owner, so it is awaited rather than treated as a conflict.
func (attempt *launchAttempt) ensureSidecar(
	ctx context.Context,
	name string,
	imageID string,
	channel hostmcp.Channel,
	set hostmcp.Set,
) error {
	request := attempt.docker.buildSidecarRequest(name, imageID, channel, set, attempt.plan.ProjectRoot)
	_, conflict, err := attempt.cli.Create(ctx, request)
	if err != nil {
		return fmt.Errorf("create host MCP relay sidecar: %w", err)
	}
	if !conflict {
		return nil
	}

	inspection, found, err := attempt.cli.Inspect(ctx, name)
	if err != nil {
		return fmt.Errorf("inspect host MCP relay sidecar %q: %w", name, err)
	}
	if found && inspection.State.Running {
		return nil
	}
	// Wait boundedly for Docker to release the name. If the sidecar becomes running while we wait it
	// is ours and is adopted; only a released name is retried, exactly once, rather than proceeding
	// into a readiness timeout that would report the wrong cause.
	outcome, err := attempt.awaitSidecarName(ctx, name, true)
	if err != nil {
		return err
	}
	if outcome == sidecarBecameRunning {
		return nil
	}
	if _, conflict, err = attempt.cli.Create(ctx, request); err != nil {
		return fmt.Errorf("recreate host MCP relay sidecar: %w", err)
	}
	if conflict {
		return fmt.Errorf(
			"host MCP relay sidecar name %q was still in use after waiting %s for Docker to release it",
			name, containerStateTimeout)
	}
	return nil
}

// sidecarNameOutcome distinguishes the two ways a bounded name wait can succeed. Conflating them
// makes a launcher retry a create that then falsely conflicts with a sidecar that just became this
// session's own.
type sidecarNameOutcome int

const (
	sidecarNameReleased sidecarNameOutcome = iota
	sidecarBecameRunning
)

// awaitSidecarName waits, boundedly, for a sidecar name to be released. adoptOnRunning selects what
// a running observation means: during recovery it means the sidecar is this session's own and is
// adopted; after a Stop it is a transient state on the way to removal and the wait continues.
func (attempt *launchAttempt) awaitSidecarName(
	ctx context.Context,
	name string,
	adoptOnRunning bool,
) (sidecarNameOutcome, error) {
	waitContext, cancel := context.WithTimeout(ctx, containerStateTimeout)
	defer cancel()
	ticker := time.NewTicker(containerPollInterval)
	defer ticker.Stop()
	for {
		inspection, found, err := attempt.cli.Inspect(waitContext, name)
		if err != nil {
			return sidecarNameReleased, fmt.Errorf("inspect host MCP relay sidecar %q: %w", name, err)
		}
		if !found {
			return sidecarNameReleased, nil
		}
		if adoptOnRunning && inspection.State.Running {
			// It came back to life between our create and this inspect: it is ours, and it serves.
			return sidecarBecameRunning, nil
		}
		select {
		case <-waitContext.Done():
			return sidecarNameReleased, fmt.Errorf(
				"host MCP relay sidecar name %q was not released after %s (state %q)",
				name, containerStateTimeout, inspection.State.Status)
		case <-ticker.C:
		}
	}
}

// stopSidecar stops and awaits a candidate this attempt created and then lost the race with, or is
// unwinding after a failed launch. It removes only this attempt's own sidecar and adopts nothing.
//
// After a Stop, the container is on its way out, so a transient running observation is ignored: this
// waits for the name to be released. A stop failure on an already-removed container is success,
// which Stop already reports, so a not-found here is the expected end.
func (attempt *launchAttempt) stopSidecar(ctx context.Context, name string) error {
	if err := attempt.cli.Stop(ctx, name, containerStopTimeout); err != nil {
		return err
	}
	// adoptOnRunning is false: after a Stop the container is on its way out, so wait for the name to
	// be released rather than mistaking a transient running observation for adoption.
	if _, err := attempt.awaitSidecarName(ctx, name, false); err != nil {
		return err
	}
	return nil
}

// awaitChannelReady probes control.sock until the channel reports ready and returns the bind status the
// session reported.
//
// It watches both containers while it waits. A session that dies during bootstrap -- because a
// listener could not bind, or its lease could not open -- would otherwise leave the launcher
// probing a socket nobody will ever publish and reporting a readiness timeout instead of the real
// diagnostic.
func (attempt *launchAttempt) awaitChannelReady(
	ctx context.Context,
	channel hostmcp.Channel,
	sidecar string,
	sessionID string,
) (mcpchannel.Status, error) {
	// One deadline governs the whole wait, including the probe dials and the liveness inspections, so
	// a hung Docker inspection or a wedged probe cannot exceed the advertised readiness bound.
	readyCtx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	var lastProbe error
	for {
		ready, status, err := probeChannelReady(readyCtx, channel.ControlPath())
		if err == nil && ready {
			return status, nil
		}
		lastProbe = err
		if err := attempt.requireHostMCPContainersAlive(readyCtx, sidecar, sessionID); err != nil {
			return mcpchannel.Status{}, err
		}
		select {
		case <-readyCtx.Done():
			return mcpchannel.Status{}, fmt.Errorf(
				"host MCP channel %q did not report ready within %s (last probe: %v)",
				channel.ControlPath(), readinessTimeout, lastProbe)
		case <-time.After(readinessPollInterval):
		}
	}
}

// requireHostMCPContainersAlive fails the wait as soon as either container is gone, naming the one
// that died so the user sees the cause rather than the symptom.
func (attempt *launchAttempt) requireHostMCPContainersAlive(ctx context.Context, sidecar, sessionID string) error {
	for _, container := range []struct{ role, reference string }{
		{"session", sessionID},
		{"relay sidecar", sidecar},
	} {
		inspection, found, err := attempt.cli.Inspect(ctx, container.reference)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf(
				"the host MCP %s container %q exited while the launcher waited for the channel; "+
					"check `docker logs %s` for its diagnostic",
				container.role, container.reference, container.reference)
		}
		if !inspection.State.Running {
			return fmt.Errorf(
				"the host MCP %s container %q is %q while the launcher waited for the channel; "+
					"check `docker logs %s` for its diagnostic",
				container.role, container.reference, inspection.State.Status, container.reference)
		}
	}
	return nil
}

// probeChannelReady asks the channel whether every endpoint is bound and the lease exists, and returns the
// bind status the session reported. A relay that answers with the legacy ready byte carries no status.
//
// Readiness is never probed on a data socket: connecting to one would make the relay dial the real
// host MCP server and hand it a connection that immediately closes, which is a visible, confusing
// event on a server the launcher does not own.
func probeChannelReady(ctx context.Context, controlPath string) (bool, mcpchannel.Status, error) {
	var dialer net.Dialer
	connection, err := dialer.DialContext(ctx, "unix", controlPath)
	if err != nil {
		return false, mcpchannel.Status{}, err
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := connection.Write([]byte{mcpchannel.RoleProbe}); err != nil {
		return false, mcpchannel.Status{}, err
	}
	reader := bufio.NewReader(connection)
	answer, err := reader.ReadByte()
	if err != nil {
		return false, mcpchannel.Status{}, err
	}
	switch answer {
	case mcpchannel.ReadyWithStatus:
		var status mcpchannel.Status
		if err := mcpchannel.ReadFrame(reader, &status); err != nil {
			return false, mcpchannel.Status{}, err
		}
		return true, status, nil
	case mcpchannel.Ready:
		return true, mcpchannel.Status{}, nil
	}
	return false, mcpchannel.Status{}, nil
}

// adoptedChannel reads a running session's channel from its label, so a reusing launcher works with
// the directory that session's sidecar actually serves.
func adoptedChannel(inspection dockercli.ContainerInspection) (hostmcp.Channel, error) {
	generation := inspection.Config.Labels[hostMCPChannelLabel]
	if generation == "" {
		return hostmcp.Channel{}, errors.New("the running session records no host MCP channel")
	}
	return hostmcp.AdoptChannel(generation)
}
