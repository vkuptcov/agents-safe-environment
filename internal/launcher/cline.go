package launcher

import (
	"path/filepath"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
)

const (
	// ClineInstallationVolume is the daemon-local volume shared by every managed session.
	ClineInstallationVolume = "agents-safe-cline"
	// ClineInstallationRoot is the fixed path where sessions mount the volume read-only.
	ClineInstallationRoot = "/opt/agents-safe/cline"
	// ClineBinaryPath is the self-contained Cline CLI binary used by cline-safe.
	ClineBinaryPath = ClineInstallationRoot + "/bin/cline"
)

// ClineCommand combines project-configured and invocation arguments. Cline already defaults to tool
// auto-approval, so the launcher adds no arguments of its own.
func ClineCommand(configuredArgs, invocationArgs []string) []string {
	command := make([]string, 0, len(configuredArgs)+len(invocationArgs)+1)
	command = append(command, ClineBinaryPath)
	command = append(command, configuredArgs...)
	command = append(command, invocationArgs...)
	return command
}

// containerClineHome is the container-local target for host ~/.cline state.
func containerClineHome(hostHome string) string {
	return filepath.Join(hostHome, ".cline")
}

// clineSessionEnvironment isolates the container's Cline hub from host Cline. The hub's discovery record names a
// loopback address that exists only in its own network namespace, so it stays container-local. Its databases
// live per project under the shared state: a second hub on host databases would interrupt host runs and
// duplicate host schedules.
func clineSessionEnvironment(hostHome, projectKey string) []dockercli.KeyValue {
	return []dockercli.KeyValue{
		{Key: "CLINE_HUB_DISCOVERY_PATH", Value: filepath.Join(
			hostHome, ".local", "state", "agents-safe", "cline-hub", "production.json")},
		{Key: "CLINE_DB_DATA_DIR", Value: filepath.Join(
			containerClineHome(hostHome), "data", "agents-safe", projectKey, "db")},
	}
}
