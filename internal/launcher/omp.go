package launcher

import "path/filepath"

const (
	// OMPInstallationVolume is the daemon-local volume shared by every managed session.
	OMPInstallationVolume = "agents-safe-omp"
	// OMPInstallationRoot is the fixed path where sessions mount the volume read-only.
	OMPInstallationRoot = "/opt/agents-safe/omp"
	// OMPBinaryPath is the OMP binary used by omp-safe.
	OMPBinaryPath = OMPInstallationRoot + "/bin/omp"

	// ompStateLabel records the host omp_state source for operators; reuse compares only the fingerprint.
	ompStateLabel = "agents-safe.omp-state"
)

// containerOMPAgentDir is the container-local target for host ~/.omp/agent state.
func containerOMPAgentDir(hostHome string) string {
	return filepath.Join(hostHome, ".omp", "agent")
}

// containerOMPPluginsDir is the container-local target for host ~/.omp/plugins.
func containerOMPPluginsDir(hostHome string) string {
	return filepath.Join(hostHome, ".omp", "plugins")
}

// containerXDGCacheHome keeps tool caches out of the shared OMP agent directory.
func containerXDGCacheHome(hostHome string) string {
	return filepath.Join(hostHome, ".cache")
}

// OMPCommand combines project-configured and invocation arguments. OMP needs no default flags in a
// managed session, so the launcher adds none.
func OMPCommand(configuredArgs, invocationArgs []string) []string {
	command := make([]string, 0, len(configuredArgs)+len(invocationArgs)+1)
	command = append(command, OMPBinaryPath)
	command = append(command, configuredArgs...)
	command = append(command, invocationArgs...)
	return command
}
