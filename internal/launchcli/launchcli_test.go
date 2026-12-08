package launchcli

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

func TestResolveConfigSurfacesLayerWarningsWithPersistedConfig(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	projectRoot := filepath.Join(base, "project")
	gitDir := filepath.Join(projectRoot, ".git")
	contextPath := filepath.Join(projectRoot, projectenv.Directory)
	for _, path := range []string{home, gitDir, contextPath} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	for name, content := range map[string]string{
		projectenv.CommonConfigName: "[common]\nimage = \"common:image\"\n",
		projectenv.ConfigName:       "[common]\nimage = \"local:image\"\n",
	} {
		if err := os.WriteFile(filepath.Join(contextPath, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	project := gitproject.Project{
		Branch:       "main",
		RequestedDir: projectRoot, WorktreeRoot: projectRoot, PrimaryRoot: projectRoot, CommonGitDir: gitDir,
	}

	resolved, err := ResolveConfig(project, "default:image", launchplan.Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`config.toml overrides common.toml for "common.image"`}
	if resolved.Image != "local:image" || !reflect.DeepEqual(resolved.Warnings, want) {
		t.Fatalf("ResolveConfig() image = %q, warnings = %#v; want local image and %#v", resolved.Image, resolved.Warnings, want)
	}
}

// TestResolveConfigFillsOMPGaps: the OMP launch dependencies fill the view's gaps with the OMP port gap, the update's
// proposal over the launch configuration, the worktree .env included.
func TestResolveConfigFillsOMPGaps(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	projectRoot := filepath.Join(base, "project")
	gitDir := filepath.Join(projectRoot, ".git")
	agentDir := filepath.Join(home, ".omp", "agent")
	contextPath := filepath.Join(projectRoot, projectenv.Directory)
	for _, path := range []string{agentDir, gitDir, contextPath} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runtimeDir, err := os.MkdirTemp("", "asrt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	for name, value := range map[string]string{
		"HOME": home, "CODEX_HOME": "", "CLAUDE_CONFIG_DIR": "", "XDG_DATA_HOME": "", "XDG_STATE_HOME": "",
		"GIT_CONFIG_GLOBAL": filepath.Join(home, ".gitconfig"), "XDG_RUNTIME_DIR": runtimeDir,
		"OMP_AUTH_ENCRYPT": "false",
	} {
		t.Setenv(name, value)
	}
	for path, content := range map[string]string{
		filepath.Join(contextPath, projectenv.ConfigName): "[common]\nimage = \"local:image\"\n",
		filepath.Join(projectRoot, ".env"):                "OPENAI_BASE_URL=http://localhost:8000/v1\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	project := gitproject.Project{
		Branch:       "main",
		RequestedDir: projectRoot, WorktreeRoot: projectRoot, PrimaryRoot: projectRoot, CommonGitDir: gitDir,
	}

	resolved, err := DependenciesWithGaps(OMPGaps).ResolveConfig(project, "default:image", launchplan.Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"OMP configuration names host ports this worktree does not forward: openai = 8000 (.env)"}
	if !reflect.DeepEqual(resolved.Gaps, want) {
		t.Fatalf("ResolveConfig() gaps = %#v, want %#v", resolved.Gaps, want)
	}
}

// TestConfiglessLaunchForwardsOMPPorts: without config.toml a launch uses what agents-safe init would write, so the
// loopback ports OMP configuration names are forwarded, as product MCP endpoints are, and no gap is reported.
func TestConfiglessLaunchForwardsOMPPorts(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	projectRoot := filepath.Join(base, "project")
	gitDir := filepath.Join(projectRoot, ".git")
	agentDir := filepath.Join(home, ".omp", "agent")
	for _, path := range []string{agentDir, gitDir} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runtimeDir, err := os.MkdirTemp("", "asrt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	for name, value := range map[string]string{
		"HOME": home, "CODEX_HOME": "", "CLAUDE_CONFIG_DIR": "", "XDG_DATA_HOME": "", "XDG_STATE_HOME": "",
		"GIT_CONFIG_GLOBAL": filepath.Join(home, ".gitconfig"), "XDG_RUNTIME_DIR": runtimeDir,
		"OMP_AUTH_ENCRYPT": "false",
	} {
		t.Setenv(name, value)
	}
	models := "providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n"
	if err := os.WriteFile(filepath.Join(agentDir, "models.yml"), []byte(models), 0o600); err != nil {
		t.Fatal(err)
	}
	project := gitproject.Project{
		Branch:       "main",
		RequestedDir: projectRoot, WorktreeRoot: projectRoot, PrimaryRoot: projectRoot, CommonGitDir: gitDir,
	}

	resolved, err := DependenciesWithGaps(OMPGaps).ResolveConfig(project, "default:image", launchplan.Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"ollama": 11434, "strata": 47831}
	if !reflect.DeepEqual(resolved.ProjectConfig.HostPorts, want) || len(resolved.Gaps) != 0 {
		t.Fatalf("ResolveConfig() host ports = %#v, gaps = %#v; want %#v and no gap",
			resolved.ProjectConfig.HostPorts, resolved.Gaps, want)
	}
}
