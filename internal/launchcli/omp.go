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

// OMPGaps reports, as one item of the launch's configuration-gap block, the loopback ports OMP configuration names
// that the worktree does not forward, so a model or service OMP is set up to use is unreachable from the session.
// Like OMPWarnings, it reads OMP's files only when omp_state resolves.
func OMPGaps(resolved cli.ResolvedConfig) []string {
	hostAgentDir, found := hostOMPAgentDir(resolved)
	if !found {
		return nil
	}
	missing := unforwardedOMPPorts(resolved, hostAgentDir)
	if len(missing) == 0 {
		return nil
	}
	return []string{"OMP configuration names host ports this worktree does not forward: " + strings.Join(missing, ", ")}
}

// hostOMPAgentDir is the host directory the session sees as its OMP agent directory, when omp_state resolves.
func hostOMPAgentDir(resolved cli.ResolvedConfig) (string, bool) {
	containerAgentDir := filepath.Join(resolved.HostHome, ".omp", "agent")
	return resolved.Plan.HostPathForRole(projectenv.RoleOMPState, containerAgentDir)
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
