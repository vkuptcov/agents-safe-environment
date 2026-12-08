package launchcli

import (
	"fmt"
	"os"
	"strings"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/ompconfig"
)

// OMPWarnings warns when OMP may have sealed credentials in a keyring the session cannot reach. It reads OMP's files
// only when omp_state resolves, so a host without shared OMP state is not inspected; the omitted-role warning or gap
// covers that host.
func OMPWarnings(resolved cli.ResolvedConfig) []string {
	hostAgentDir, found := hostOMPAgentDir(resolved.Plan, resolved.HostHome)
	if !found || ompconfig.AuthEncryptDisabled(hostAgentDir, os.LookupEnv) {
		return nil
	}
	return []string{ompconfig.CredentialWarning}
}

// OMPGaps reports, as one item of the launch's configuration-gap block, the host ports `agents-safe init --update`
// would add from OMP configuration. It runs the update's own proposal over the configuration the update extends, the
// layered one before the invocation's overrides, so the Fix line clears the item, unless config.toml writes
// host_ports as an inline or dotted value, where the update prints the entries to add by hand. A port the proposal
// leaves out (forwarded already, served by an MCP endpoint, colliding, or a skipped discovery) is no gap: the
// launch's own diagnostics report what a launch would fail on. A launch that reads no OMP file (no shared OMP state,
// or forwarding off for this invocation or in the configuration) reports none, and one that forwards every port OMP
// names, the usual case, skips the proposal's plan resolution and MCP discovery.
func OMPGaps(
	project gitproject.Project,
	host launcher.HostEnvironment,
	resolved launcher.ResolvedProjectConfig,
) []string {
	plan := resolved.Resolution.Plan
	// Overrides never change mounts, so the plan's roles hold for both configurations.
	agentDir, launchReads := ompPortSources(plan, resolved.Config, host.HomeDir)
	_, updateReads := ompPortSources(plan, resolved.Layered, host.HomeDir)
	if !launchReads || !updateReads ||
		!namesMissingPort(agentDir, plan.ProjectRoot, EffectivePortSet(resolved.Layered)) {
		return nil
	}
	proposal, err := ProposeOMPHostPorts(OMPPortInput{
		Project: project, Host: host, Defaults: resolved.Defaults, Config: resolved.Layered, LookupEnv: os.LookupEnv,
	})
	if err != nil || len(proposal.Added) == 0 {
		return nil
	}
	entries := make([]string, 0, len(proposal.Added))
	for _, port := range proposal.Added {
		entries = append(entries, fmt.Sprintf("%s = %d (%s)", port.Name, port.Port, port.Source))
	}
	return []string{"OMP configuration names host ports this worktree does not forward: " + strings.Join(entries, ", ")}
}
