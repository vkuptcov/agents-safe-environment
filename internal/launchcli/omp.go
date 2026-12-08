package launchcli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/ompconfig"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// OMPWarnings warns when OMP may have sealed credentials in a keyring the session cannot reach, and when OMP
// configuration names a loopback port the worktree does not forward, so a model or service OMP is set up to use is
// unreachable from the session. It reads OMP's files only when omp_state resolves, so a host without shared OMP
// state is not inspected; the omitted-role warning and the update hint cover that host.
func OMPWarnings(resolved cli.ResolvedConfig) []string {
	containerAgentDir := filepath.Join(resolved.HostHome, ".omp", "agent")
	hostAgentDir, found := resolved.Plan.HostPathForRole(projectenv.RoleOMPState, containerAgentDir)
	if !found {
		return nil
	}
	var warnings []string
	if !ompconfig.AuthEncryptDisabled(hostAgentDir, os.LookupEnv) {
		warnings = append(warnings, ompconfig.CredentialWarning)
	}
	if missing := unforwardedOMPPorts(resolved, hostAgentDir); len(missing) != 0 {
		warnings = append(warnings, fmt.Sprintf(
			"OMP configuration names host ports this worktree does not forward: %s; run %s to add them",
			strings.Join(missing, ", "), resolved.UpdateCommand))
	}
	return warnings
}

// unforwardedOMPPorts lists, as `name = port (source)`, the loopback ports OMP configuration names that the
// worktree's [host_ports] set does not hold. Forwarding turned off is the developer's choice and lists nothing.
// Files OMP cannot parse are reported by agents-safe init, not here.
func unforwardedOMPPorts(resolved cli.ResolvedConfig, hostAgentDir string) []string {
	if resolved.Options.NoHostPorts || !resolved.Plan.HostMCPChannel {
		return nil
	}
	effective := EffectivePortSet(resolved.ProjectConfig)
	candidates, _ := ompconfig.ReadPortCandidates(hostAgentDir, resolved.Plan.ProjectRoot)
	var missing []string
	for _, candidate := range candidates {
		if effective[candidate.Port] {
			continue
		}
		effective[candidate.Port] = true
		missing = append(missing, fmt.Sprintf("%s = %d (%s)", candidate.Name, candidate.Port, candidate.Source))
	}
	return missing
}
