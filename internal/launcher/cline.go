package launcher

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
