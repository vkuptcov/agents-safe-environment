package launchcli

import (
	"os"
	"path/filepath"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/ompconfig"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// OMPWarnings warns when OMP may have sealed credentials in a keyring the session cannot reach. It reads OMP's
// files only when omp_state resolves, so a host without shared OMP state is not inspected.
func OMPWarnings(resolved cli.ResolvedConfig) []string {
	containerAgentDir := filepath.Join(resolved.HostHome, ".omp", "agent")
	hostAgentDir, found := resolved.Plan.HostPathForRole(projectenv.RoleOMPState, containerAgentDir)
	if !found || ompconfig.AuthEncryptDisabled(hostAgentDir, os.LookupEnv) {
		return nil
	}
	return []string{ompconfig.CredentialWarning}
}
