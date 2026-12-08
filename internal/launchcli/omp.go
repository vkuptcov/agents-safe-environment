package launchcli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/ompconfig"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// OMPWarnings warns when OMP may have sealed credentials in a keyring the session cannot reach. It reads OMP's files
// only when omp_state resolves, so a host without shared OMP state is not inspected; the omitted-role warning or gap
// covers that host.
func OMPWarnings(resolved cli.ResolvedConfig) []string {
	hostAgentDir, found := hostOMPAgentDir(resolved)
	if !found || ompconfig.AuthEncryptDisabled(hostAgentDir, os.LookupEnv) {
		return nil
	}
	return []string{ompconfig.CredentialWarning}
}

// OMPGaps reports, as one item of the launch's configuration-gap block, the host ports `agents-safe init --update`
// would add from OMP configuration. It runs the update's own proposal over the launch configuration, so the Fix line
// always clears the item. A port the proposal leaves out (forwarded already, served by an MCP endpoint, colliding,
// or a skipped discovery) is no gap: the launch's own diagnostics report what a launch would fail on.
func OMPGaps(resolved cli.ResolvedConfig) []string {
	proposal, err := ProposeOMPHostPorts(OMPPortInput{
		Project: resolved.Project,
		// The ports proposed depend on the host only through its home directory; the other host fields name skip
		// reasons, and a skip is no gap.
		Host:      launcher.HostEnvironment{HomeDir: resolved.HostHome},
		Defaults:  resolved.HostDefaults,
		Config:    resolved.ProjectConfig,
		LookupEnv: os.LookupEnv,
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

// hostOMPAgentDir is the host directory the session sees as its OMP agent directory, when omp_state resolves.
func hostOMPAgentDir(resolved cli.ResolvedConfig) (string, bool) {
	containerAgentDir := filepath.Join(resolved.HostHome, ".omp", "agent")
	return resolved.Plan.HostPathForRole(projectenv.RoleOMPState, containerAgentDir)
}
