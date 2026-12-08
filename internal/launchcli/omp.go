package launchcli

import (
	"fmt"
	"os"
	"strings"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/ompconfig"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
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
// would add from OMP configuration. It runs the update's own proposal over the launch configuration, so the Fix line
// always clears the item. A port the proposal leaves out (forwarded already, served by an MCP endpoint, colliding,
// or a skipped discovery) is no gap: the launch's own diagnostics report what a launch would fail on. A launch
// without shared OMP state or forwarding reads no OMP file, and one that forwards every port OMP names, the usual
// case, skips the proposal's plan resolution and MCP discovery.
func OMPGaps(
	project gitproject.Project,
	host launcher.HostEnvironment,
	defaults, config projectenv.ProjectConfig,
	plan launchplan.Plan,
) []string {
	agentDir, shared := hostOMPAgentDir(plan, host.HomeDir)
	if !shared || config.Common.NoHostPorts || !plan.HostMCPChannel ||
		!namesMissingPort(agentDir, plan.ProjectRoot, EffectivePortSet(config)) {
		return nil
	}
	proposal, err := ProposeOMPHostPorts(OMPPortInput{
		Project: project, Host: host, Defaults: defaults, Config: config, LookupEnv: os.LookupEnv,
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
