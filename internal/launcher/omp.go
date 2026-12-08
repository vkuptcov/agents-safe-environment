package launcher

import "path/filepath"

// containerOMPAgentDir is the container-local target for host ~/.omp/agent state.
func containerOMPAgentDir(hostHome string) string {
	return filepath.Join(hostHome, ".omp", "agent")
}
