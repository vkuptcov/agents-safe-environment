package launcher

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

func TestResolveHostEnvironmentClineHome(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	inputs := HostEnvironmentInputs{
		UserHomeDir:       func() (string, error) { return home, nil },
		LookupEnv:         testLookupEnv(nil),
		DiscoverGitConfig: func(string) (string, error) { return "", nil },
	}
	absent, err := resolveHostEnvironment(inputs)
	if err != nil {
		t.Fatal(err)
	}
	if absent.ClineHome != "" {
		t.Fatalf("ClineHome = %q, want absent", absent.ClineHome)
	}
	clineHome := filepath.Join(home, ".cline")
	if err := os.Mkdir(clineHome, 0o700); err != nil {
		t.Fatal(err)
	}
	present, err := resolveHostEnvironment(inputs)
	if err != nil {
		t.Fatal(err)
	}
	if present.ClineHome != clineHome {
		t.Fatalf("ClineHome = %q, want %q", present.ClineHome, clineHome)
	}
}

func TestDefaultProjectConfigClineStateAndOllamaDefaults(t *testing.T) {
	t.Parallel()
	project, host := clineTestProject(t)
	config, err := DefaultProjectConfig(project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(config.Common.Mounts, func(mount projectenv.MountConfig) bool {
		return mount.Role == projectenv.RoleClineState
	})
	if index < 0 {
		t.Fatal("cline_state mount is missing")
	}
	mount := config.Common.Mounts[index]
	if mount.Source != host.ClineHome || mount.Target != filepath.Join(host.HomeDir, ".cline") || mount.ReadOnly {
		t.Fatalf("cline_state mount = %#v", mount)
	}
	if config.Ollama != (projectenv.OllamaConfig{Mode: projectenv.OllamaModeAuto, URL: projectenv.DefaultOllamaURL}) {
		t.Errorf("ollama = %#v, want auto with the default URL", config.Ollama)
	}
	if !config.Cline.OllamaEnabled || config.Codex.OllamaEnabled || config.Claude.OllamaEnabled ||
		config.Agents.OllamaEnabled {
		t.Errorf("product Ollama defaults = cline %t codex %t claude %t agents %t, want only cline",
			config.Cline.OllamaEnabled, config.Codex.OllamaEnabled, config.Claude.OllamaEnabled,
			config.Agents.OllamaEnabled)
	}
}

func TestProjectConfigClineStateDegradation(t *testing.T) {
	t.Parallel()
	project, host := clineTestProject(t)
	defaults, err := DefaultProjectConfig(project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	// An existing full snapshot written before cline_state existed keeps every other role.
	snapshot := defaults
	snapshot.Common.Mounts = slices.DeleteFunc(slices.Clone(defaults.Common.Mounts), func(mount projectenv.MountConfig) bool {
		return mount.Role == projectenv.RoleClineState
	})
	resolution, err := launchplan.ResolveWithHostHome(project, defaults, snapshot, host.HomeDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := resolution.Plan.MountForRole(projectenv.RoleClineState); found {
		t.Fatal("an omitted cline_state role must not be silently widened")
	}
	if !slices.Contains(resolution.Degradations, launchplan.Degradation{Role: projectenv.RoleClineState}) {
		t.Fatalf("degradations = %#v, want cline_state", resolution.Degradations)
	}
	if message := launchplan.DegradationMessage(projectenv.RoleClineState); message !=
		"mount role \"cline_state\" is omitted; host Cline state is unavailable; using ephemeral state" {
		t.Fatalf("message = %q", message)
	}
}

func TestResolveExistingConfigWithoutNewSections(t *testing.T) {
	t.Parallel()
	project, host := clineTestProject(t)
	contextPath := filepath.Join(project.WorktreeRoot, projectenv.Directory)
	if err := os.MkdirAll(contextPath, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		projectenv.CommonConfigName: "[common]\nimage = \"old:image\"\n\n[codex]\narguments = []\n\n[agents]\n",
		projectenv.ConfigName:       "[common]\ndependency_caches = []\n",
	} {
		if err := os.WriteFile(filepath.Join(contextPath, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	resolved, err := ResolveProjectConfig(project, host, "default:image", launchplan.Overrides{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Config.Ollama.Mode != projectenv.OllamaModeAuto || resolved.Config.Ollama.URL != projectenv.DefaultOllamaURL ||
		!resolved.Config.Cline.OllamaEnabled {
		t.Fatalf("resolved = %#v", resolved.Config)
	}
}

func clineTestProject(t *testing.T) (gitproject.Project, HostEnvironment) {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	projectRoot := filepath.Join(base, "project")
	gitDir := filepath.Join(projectRoot, ".git")
	clineHome := filepath.Join(home, ".cline")
	for _, path := range []string{home, gitDir, clineHome} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	project := gitproject.Project{
		Branch:       "main",
		RequestedDir: projectRoot, WorktreeRoot: projectRoot, PrimaryRoot: projectRoot, CommonGitDir: gitDir,
	}
	return project, HostEnvironment{HomeDir: home, ClineHome: clineHome}
}
