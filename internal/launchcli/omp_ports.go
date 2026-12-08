package launchcli

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/ompconfig"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// OMPPortInput is what a launch from the same terminal would resolve: the host, the generated defaults, and the
// layered configuration the next launch in this worktree loads.
type OMPPortInput struct {
	Project   gitproject.Project
	Host      launcher.HostEnvironment
	Defaults  projectenv.ProjectConfig
	Config    projectenv.ProjectConfig
	LookupEnv func(string) (string, bool)
}

// OMPPortProposal is the [host_ports] section init proposes from OMP configuration.
type OMPPortProposal struct {
	// Section is the complete proposed section, the effective set plus the accepted candidates; nil when no
	// candidate is new.
	Section map[string]int
	// Added are the accepted candidates, named as Section names them.
	Added []ompconfig.PortCandidate
	// Warnings name candidates and sources that were not used.
	Warnings []string
	// Skipped is why discovery proposed nothing without looking at candidates. It is set only when that hid a port
	// OMP configuration names and the worktree does not forward; every other silent case leaves it empty.
	Skipped string
	// FromCommon reports that the effective set comes from the common.toml section, which a config.toml section
	// replaces.
	FromCommon bool
}

// ProposeOMPHostPorts proposes [host_ports] entries for the loopback ports OMP configuration names, validated the
// way a launch from the same terminal would validate them, so a written section never fails the next launch. Every
// reason not to propose is reported in Skipped or Warnings rather than as an error: discovery never fails init. A
// reason the developer chose (no OMP state shared, forwarding turned off) is silent; any other is reported only when
// it hid a port.
func ProposeOMPHostPorts(in OMPPortInput) (OMPPortProposal, error) {
	effectiveNow := EffectivePortSet(in.Config)
	resolution, err := launchplan.ResolveWithHostHome(in.Project, in.Defaults, in.Config, in.Host.HomeDir)
	if err != nil {
		reason := launcher.WithOMPStateCause(err, in.Host).Error()
		return SkippedOMPPorts(reason, in.Host.HomeDir, in.Host.OMPAgentDir, in.Project.WorktreeRoot, effectiveNow), nil
	}
	plan := resolution.Plan
	agentDir, reads := ompPortSources(plan, in.Config, in.Host.HomeDir)
	if !reads {
		return OMPPortProposal{}, nil
	}
	skipped := func(reason string) OMPPortProposal {
		return SkippedOMPPorts(reason, in.Host.HomeDir, agentDir, plan.ProjectRoot, effectiveNow)
	}
	mcp, mcpWarnings, err := hostmcp.DiscoverAll(launcher.HostMCPSources(plan, in.Host.HomeDir))
	if err != nil {
		return skipped(err.Error()), nil
	}
	effective, current, err := effectiveHostPorts(in.Config, mcp)
	if err != nil {
		return skipped(err.Error()), nil
	}
	// A written section makes every port explicit, so the check a launch applies to explicit entries applies here.
	projectKey := launcher.ProjectKey(os.Getuid(), plan.ProjectRoot)
	if err := hostmcp.ChannelAvailable(in.LookupEnv, projectKey, current.Endpoints); err != nil {
		return skipped(err.Error()), nil
	}

	candidates, warnings := ompconfig.ReadPortCandidates(agentDir, plan.ProjectRoot)
	proposal := OMPPortProposal{Warnings: append(mcpWarnings, warnings...)}
	section := make(map[string]int, len(effective)+len(candidates))
	taken := make(map[string]bool, len(effective))
	effectivePorts := make(map[int]bool, len(effective))
	for _, port := range effective {
		section[port.Name] = port.Port
		taken[port.Name] = true
		effectivePorts[port.Port] = true
	}
	effectiveSet := launcher.HostPortSet(effective)
	accepted := hostmcp.Set{}
	for _, candidate := range candidates {
		if effectivePorts[candidate.Port] {
			continue
		}
		name := uniqueName(candidate.Name, taken)
		// The entry written is always localhost:P, whatever the source spelled, so that is what is checked.
		entry := hostmcp.PortEndpoint(name, candidate.Port)
		_, err := hostmcp.Merge(mcp, effectiveSet, accepted, hostmcp.Set{Endpoints: []hostmcp.Endpoint{entry}})
		var collision *hostmcp.CollisionError
		if errors.As(err, &collision) {
			if warning, warn := collisionWarning(candidate, entry, collision, mcp); warn {
				proposal.Warnings = append(proposal.Warnings, warning)
			}
			continue
		}
		if err != nil {
			return OMPPortProposal{}, err
		}
		accepted.Endpoints = append(accepted.Endpoints, entry)
		taken[name] = true
		section[name] = candidate.Port
		candidate.Name = name
		proposal.Added = append(proposal.Added, candidate)
	}
	if len(proposal.Warnings) == 0 {
		proposal.Warnings = nil
	}
	if len(proposal.Added) == 0 {
		return proposal, nil
	}
	origin, err := projectenv.HostPortsOrigin(plan.ProjectRoot)
	if err != nil {
		return OMPPortProposal{}, err
	}
	proposal.Section = section
	proposal.FromCommon = origin == projectenv.CommonConfigName
	return proposal, nil
}

// ProposeGeneratedHostPorts loads the configuration the next launch in this worktree would use over generated, the
// config.toml init is about to write or a config-less launch builds in memory, and proposes OMP host ports for it.
// A configuration that does not load proposes nothing and, when that hid a port, says why; that never fails.
func ProposeGeneratedHostPorts(
	project gitproject.Project,
	host launcher.HostEnvironment,
	generated projectenv.ProjectConfig,
	lookupEnv func(string) (string, bool),
) (OMPPortProposal, error) {
	defaults, err := launcher.DefaultProjectConfig(project, host, launcher.DefaultImage)
	if err != nil {
		return SkippedOMPPorts(err.Error(), host.HomeDir, host.OMPAgentDir, project.WorktreeRoot, nil), nil
	}
	config, _, err := projectenv.LoadLayers(project.WorktreeRoot, generated)
	if err != nil {
		return SkippedOMPPorts(err.Error(), host.HomeDir, host.OMPAgentDir, project.WorktreeRoot, nil), nil
	}
	return ProposeOMPHostPorts(OMPPortInput{
		Project: project, Host: host, Defaults: defaults, Config: config, LookupEnv: lookupEnv,
	})
}

// EffectivePortSet is the set of ports the worktree's [host_ports] section forwards, built-in port included.
func EffectivePortSet(config projectenv.ProjectConfig) map[int]bool {
	ports, _ := projectenv.ResolveHostPorts(config)
	set := make(map[int]bool, len(ports))
	for _, port := range ports {
		set[port.Port] = true
	}
	return set
}

// SkippedOMPPorts is a proposal that names why discovery proposed nothing, or an empty one when the skip hid no port.
// It hid one when OMP configuration under agentDir and worktreeRoot names a loopback port that effective does not
// hold; a nil effective means the set is unknown and every port counts. Neither directory known means nothing could
// have been hidden. Candidate warnings are dropped: the reason is the one line the developer needs. Paths below
// homeDir are written in the ~/ form: the reason often quotes a file from an error, and init output never carries the
// developer's home path.
func SkippedOMPPorts(reason, homeDir, agentDir, worktreeRoot string, effective map[int]bool) OMPPortProposal {
	if agentDir == "" || !namesMissingPort(agentDir, worktreeRoot, effective) {
		return OMPPortProposal{}
	}
	return OMPPortProposal{Skipped: homeRelative(reason, homeDir)}
}

// namesMissingPort reports that OMP configuration under agentDir and worktreeRoot names a loopback port that effective
// does not hold.
func namesMissingPort(agentDir, worktreeRoot string, effective map[int]bool) bool {
	candidates, _ := ompconfig.ReadPortCandidates(agentDir, worktreeRoot)
	missing := func(candidate ompconfig.PortCandidate) bool { return !effective[candidate.Port] }
	return slices.ContainsFunc(candidates, missing)
}

// ompPortSources is the host OMP agent directory whose files name the ports a launch of plan with config forwards,
// and whether such a launch reads them at all. It reads none when a session's OMP would not read these files (no
// shared OMP state) or when the developer turned forwarding off (no_host_ports or --no-host-ports, or the
// host_mcp_channel role omitted); both are the developer's choice, so the absence is not news. It is the one
// definition the launch gap and the proposal share.
func ompPortSources(plan launchplan.Plan, config projectenv.ProjectConfig, homeDir string) (string, bool) {
	agentDir, shared := hostOMPAgentDir(plan, homeDir)
	if !shared || config.Common.NoHostPorts || !plan.HostMCPChannel {
		return "", false
	}
	return agentDir, true
}

// hostOMPAgentDir is the host directory a session of plan sees as its OMP agent directory, when omp_state resolves.
func hostOMPAgentDir(plan launchplan.Plan, homeDir string) (string, bool) {
	return plan.HostPathForRole(projectenv.RoleOMPState, filepath.Join(homeDir, ".omp", "agent"))
}

// homeRelative writes the paths below homeDir in text in the ~/ form, for init output.
func homeRelative(text, homeDir string) string {
	if homeDir == "" || homeDir == string(filepath.Separator) {
		return text
	}
	return strings.ReplaceAll(text, homeDir+string(filepath.Separator), "~"+string(filepath.Separator))
}

// uniqueName returns name, or name with the first numeric suffix from _2 on that taken does not hold. It runs once
// per candidate against the effective names and the accepted ones, so a name taken twice gets _3, not _2_2.
func uniqueName(name string, taken map[string]bool) string {
	if !taken[name] {
		return name
	}
	for suffix := 2; ; suffix++ {
		candidate := name + "_" + strconv.Itoa(suffix)
		if !taken[candidate] {
			return candidate
		}
	}
}

// effectiveHostPorts returns what a launch in this worktree forwards today, and the creation set it merges into. As
// in a launch, the built-in port yields to a colliding MCP endpoint, so it is left out rather than written as an
// explicit entry that would fail the launch. A collision a launch would fail on proposes nothing.
func effectiveHostPorts(
	config projectenv.ProjectConfig,
	mcp hostmcp.Set,
) (effective []projectenv.HostPort, current hostmcp.Set, err error) {
	if _, err := hostmcp.Merge(mcp); err != nil {
		return nil, hostmcp.Set{}, fmt.Errorf("a new session would fail on host MCP endpoints: %w", err)
	}
	ports, builtin := projectenv.ResolveHostPorts(config)
	current, err = hostmcp.Merge(mcp, launcher.HostPortSet(ports))
	var collision *hostmcp.CollisionError
	switch {
	case errors.As(err, &collision) && builtin:
		return nil, mcp, nil
	case err != nil:
		return nil, hostmcp.Set{}, fmt.Errorf("a new session would fail on the current [host_ports]: %w", err)
	}
	return ports, current, nil
}

// collisionWarning describes a candidate whose entry needs a listener an MCP endpoint holds. When the MCP endpoint is
// at the candidate's own address, it already serves the candidate on a cold start, and nothing is said.
func collisionWarning(
	candidate ompconfig.PortCandidate,
	entry hostmcp.Endpoint,
	collision *hostmcp.CollisionError,
	mcp hostmcp.Set,
) (string, bool) {
	for _, endpoint := range mcp.Endpoints {
		if endpoint.Host == candidate.Host && endpoint.Port == candidate.Port {
			return "", false
		}
	}
	holder := collision.First
	if holder.Address() == entry.Address() {
		holder = collision.Second
	}
	return fmt.Sprintf("OMP port %s (%s in %s) collides with MCP endpoint %s; not proposed",
		candidate.Name, net.JoinHostPort(candidate.Host, strconv.Itoa(candidate.Port)), candidate.Source,
		holder.Address()), true
}
