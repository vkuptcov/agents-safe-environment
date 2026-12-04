package launcher

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

func TestDefaultProjectConfigUsesHostAndGitTopology(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	primary := filepath.Join(base, "primary")
	worktree := filepath.Join(base, "worktree")
	commonGit := filepath.Join(primary, ".git")
	for _, path := range []string{home, primary, worktree, commonGit} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitConfig := filepath.Join(home, ".gitconfig")
	if err := os.WriteFile(gitConfig, []byte("[user]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	codexHome := filepath.Join(home, ".codex")
	claudeHome := filepath.Join(home, ".claude")
	claudeConfig := filepath.Join(home, ".claude.json")
	skills := filepath.Join(home, ".agents", "skills")
	for _, path := range []string{codexHome, claudeHome, skills} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(claudeConfig, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	project := gitproject.Project{
		Branch:       "main",
		RequestedDir: worktree,
		WorktreeRoot: worktree,
		PrimaryRoot:  primary,
		CommonGitDir: commonGit,
		Linked:       true,
	}
	config, err := DefaultProjectConfig(project, HostEnvironment{
		HomeDir:          home,
		GitConfig:        gitConfig,
		CodexHome:        codexHome,
		ClaudeConfigDir:  claudeHome,
		ClaudeConfigFile: claudeConfig,
		PersonalSkills:   skills,
	}, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	roles := make(map[projectenv.MountRole]projectenv.MountConfig, len(config.Common.Mounts))
	for _, mount := range config.Common.Mounts {
		roles[mount.Role] = mount
	}
	if mount := roles[projectenv.RolePrimaryCheckout]; mount.ReadOnly != true || mount.Source != primary {
		t.Errorf("primary mount = %#v, want read-only %q", mount, primary)
	}
	if mount := roles[projectenv.RoleCommonGitDir]; mount.Source != commonGit || mount.ReadOnly {
		t.Errorf("common Git mount = %#v, want writable %q", mount, commonGit)
	}
	if mount := roles[projectenv.RoleCodexHome]; mount.Target != filepath.Join(home, ".codex") {
		t.Errorf("Codex mount = %#v, want target below home", mount)
	}
	if mount := roles[projectenv.RoleClaudeHome]; mount.Source != claudeHome || mount.Target != filepath.Join(home, ".claude") {
		t.Errorf("Claude state mount = %#v", mount)
	}
	if mount := roles[projectenv.RoleClaudeConfig]; mount.Source != claudeConfig || mount.Target != filepath.Join(home, ".claude.json") {
		t.Errorf("Claude global config mount = %#v", mount)
	}
	if mount := roles[projectenv.RoleHostMCPChannel]; mount.Source != projectenv.HostMCPChannelSource {
		t.Errorf("host MCP mount = %#v, want logical source", mount)
	}
	if want := []string{"--sandbox", "danger-full-access"}; !reflect.DeepEqual(config.Codex.Arguments, want) {
		t.Errorf("arguments = %#v, want %#v", config.Codex.Arguments, want)
	}
	if want := []string{"--permission-mode", "auto"}; !reflect.DeepEqual(config.Claude.Arguments, want) {
		t.Errorf("Claude arguments = %#v, want %#v", config.Claude.Arguments, want)
	}
	if config.Common.DockerStorage != projectenv.DockerStorageBranch {
		t.Error("DockerStorage must default to branch")
	}
	if config.Common.UseHostPythonVenv {
		t.Error("UseHostPythonVenv = true, want safe default false")
	}
	if len(config.Common.TmpfsMounts) != 0 {
		t.Errorf("TmpfsMounts = %#v, want no default entry; discovery masks existing venvs at launch", config.Common.TmpfsMounts)
	}
}

func TestResolveHostEnvironmentUsesOneCanonicalOptionalSnapshot(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	codexHome := filepath.Join(home, ".codex")
	claudeHome := filepath.Join(home, ".claude")
	claudeConfig := filepath.Join(home, ".claude.json")
	skills := filepath.Join(home, ".agents", "skills")
	for _, path := range []string{codexHome, claudeHome, skills} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(claudeConfig, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitConfig := filepath.Join(home, ".gitconfig")
	if err := os.WriteFile(gitConfig, []byte("[user]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	environment, err := resolveHostEnvironment(HostEnvironmentInputs{
		UserHomeDir: func() (string, error) { return home, nil },
		LookupEnv:   testLookupEnv(nil),
		DiscoverGitConfig: func(gotHome string) (string, error) {
			if gotHome != home {
				t.Errorf("home = %q, want %q", gotHome, home)
			}
			return gitConfig, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if environment.HomeDir != home || environment.GitConfig != gitConfig || environment.CodexHome != codexHome ||
		environment.ClaudeConfigDir != claudeHome || environment.ClaudeConfigFile != claudeConfig ||
		environment.PersonalSkills != skills {
		t.Fatalf("HostEnvironment = %#v, want paths below %q", environment, home)
	}
}

func TestResolveHostEnvironmentUsesExplicitClaudeConfigDirectory(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	explicit := filepath.Join(home, "claude-work")
	if err := os.Mkdir(explicit, 0o700); err != nil {
		t.Fatal(err)
	}
	environment, err := resolveHostEnvironment(HostEnvironmentInputs{
		UserHomeDir:       func() (string, error) { return home, nil },
		LookupEnv:         testLookupEnv(map[string]string{"CLAUDE_CONFIG_DIR": explicit}),
		DiscoverGitConfig: func(string) (string, error) { return "", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if environment.ClaudeConfigDir != explicit || environment.ClaudeConfigFile != "" {
		t.Fatalf("Claude state = %q, %q", environment.ClaudeConfigDir, environment.ClaudeConfigFile)
	}
}

func TestResolveHostEnvironmentTreatsPartialDefaultClaudeStateAsAbsent(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	environment, err := resolveHostEnvironment(HostEnvironmentInputs{
		UserHomeDir:       func() (string, error) { return home, nil },
		LookupEnv:         testLookupEnv(nil),
		DiscoverGitConfig: func(string) (string, error) { return "", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if environment.ClaudeConfigDir != "" || environment.ClaudeConfigFile != "" {
		t.Fatalf("partial Claude state must be absent: %#v", environment)
	}
}

func testLookupEnv(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, found := values[name]
		return value, found
	}
}

func TestResolveHostEnvironmentRejectsIncompleteInputs(t *testing.T) {
	t.Parallel()
	_, err := resolveHostEnvironment(HostEnvironmentInputs{UserHomeDir: func() (string, error) {
		return "", errors.New("unexpected")
	}})
	if err == nil || err.Error() != "host environment inputs are incomplete" {
		t.Fatalf("resolveHostEnvironment() error = %v, want incomplete inputs", err)
	}
}

func TestResolveProjectConfigSeedsDefaultCachesOnlyWhenConfigAbsent(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	projectRoot := filepath.Join(base, "project")
	gitDir := filepath.Join(projectRoot, ".git")
	cacheDir := filepath.Join(base, "uv-cache")
	for _, path := range []string{home, projectRoot, gitDir, cacheDir} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The launcher-facing directory exists but carries no config.toml, which is exactly the linked-worktree
	// case: the git-ignored config file was never materialized.
	if err := os.Mkdir(filepath.Join(projectRoot, projectenv.Directory), 0o755); err != nil {
		t.Fatal(err)
	}
	project := gitproject.Project{
		Branch:       "main",
		RequestedDir: projectRoot, WorktreeRoot: projectRoot, PrimaryRoot: projectRoot, CommonGitDir: gitDir,
	}
	host := HostEnvironment{HomeDir: home}

	discovered := []projectenv.DependencyCacheConfig{{Kind: projectenv.DependencyCacheUV, Source: cacheDir}}
	calls := 0
	generateConfigless := func(p gitproject.Project, h HostEnvironment) (projectenv.ProjectConfig, error) {
		calls++
		config, err := DefaultProjectConfig(p, h, "default:image")
		if err != nil {
			return projectenv.ProjectConfig{}, err
		}
		config.Common.DependencyCaches = discovered
		return config, nil
	}

	absent, err := ResolveProjectConfig(project, host, "default:image", launchplan.Overrides{}, generateConfigless)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("generator calls = %d, want 1 for a config-less project", calls)
	}
	if len(absent.Config.Common.DependencyCaches) != 1 ||
		absent.Config.Common.DependencyCaches[0].Kind != projectenv.DependencyCacheUV {
		t.Fatalf("config-less caches = %#v, want the discovered uv cache", absent.Config.Common.DependencyCaches)
	}

	// A present config.toml owns the cache list, even when it declares none: the discoverer must not run.
	if err := os.WriteFile(
		filepath.Join(projectRoot, projectenv.Directory, projectenv.ConfigName),
		[]byte("[common]\nimage = \"configured:image\"\n"), 0o600,
	); err != nil {
		t.Fatal(err)
	}
	calls = 0
	present, err := ResolveProjectConfig(project, host, "default:image", launchplan.Overrides{}, generateConfigless)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("generator calls = %d, want 0 when config.toml is present", calls)
	}
	if len(present.Config.Common.DependencyCaches) != 0 {
		t.Fatalf("present-config caches = %#v, want none inherited from discovery", present.Config.Common.DependencyCaches)
	}
}

func TestResolveProjectConfigAppliesOnlyExplicitOverridesAfterTOML(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	projectRoot := filepath.Join(base, "project")
	gitDir := filepath.Join(projectRoot, ".git")
	for _, path := range []string{home, projectRoot, gitDir} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	project := gitproject.Project{
		Branch:       "main",
		RequestedDir: projectRoot, WorktreeRoot: projectRoot, PrimaryRoot: projectRoot, CommonGitDir: gitDir,
	}
	if err := os.Mkdir(filepath.Join(projectRoot, projectenv.Directory), 0o755); err != nil {
		t.Fatal(err)
	}
	config := `[common]
image = "configured:image"
no_host_mcp = true
use_host_python_venv = true
keep_container = true
docker_storage = "project"
`
	if err := os.WriteFile(filepath.Join(projectRoot, projectenv.Directory, projectenv.ConfigName), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	host := HostEnvironment{HomeDir: home}
	withoutFlags, err := ResolveProjectConfig(project, host, "default:image", launchplan.Overrides{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if withoutFlags.Resolution.Plan.DockerStorage.Mode != projectenv.DockerStorageProject {
		t.Fatal("TOML storage ignored")
	}
	if withoutFlags.Config.Common.Image != "configured:image" || !withoutFlags.Options.NoHostPorts ||
		!withoutFlags.Options.UseHostPythonVenv || !withoutFlags.Options.KeepContainer || withoutFlags.Options.ImageOverride {
		t.Fatalf("file resolution = %#v", withoutFlags)
	}

	withFlags, err := ResolveProjectConfig(project, host, "default:image", launchplan.Overrides{
		Image: "flag:image", ImageOverride: true, NoHostPortsOverride: true, UseHostPythonVenvOverride: true,
		KeepContainerOverride: true, DockerStorage: "shared", DockerStorageOverride: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if withFlags.Resolution.Plan.DockerStorage.Mode != projectenv.DockerStorageShared {
		t.Fatal("CLI storage ignored")
	}
	if withFlags.Config.Common.Image != "flag:image" || withFlags.Options.NoHostPorts || withFlags.Options.UseHostPythonVenv ||
		withFlags.Options.KeepContainer || !withFlags.Options.ImageOverride {
		t.Fatalf("explicit resolution = %#v", withFlags)
	}
	if data, err := os.ReadFile(filepath.Join(projectRoot, projectenv.Directory, projectenv.ConfigName)); err != nil || string(data) != config {
		t.Fatalf("config file = %q, %v; overrides must not rewrite it", data, err)
	}
	if _, err := ResolveProjectConfig(project, host, "default:image", launchplan.Overrides{
		Image: " invalid:image ", ImageOverride: true,
	}, nil); err == nil {
		t.Fatal("ResolveProjectConfig() accepted an invalid explicit image")
	}
}

func TestResolveProjectConfigLayersCommonConfigOnBothPaths(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	projectRoot := filepath.Join(base, "project")
	gitDir := filepath.Join(projectRoot, ".git")
	cacheDir := filepath.Join(base, "uv-cache")
	contextPath := filepath.Join(projectRoot, projectenv.Directory)
	for _, path := range []string{home, gitDir, cacheDir, contextPath} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	project := gitproject.Project{
		Branch:       "main",
		RequestedDir: projectRoot, WorktreeRoot: projectRoot, PrimaryRoot: projectRoot, CommonGitDir: gitDir,
	}
	host := HostEnvironment{HomeDir: home}
	if err := os.WriteFile(filepath.Join(contextPath, projectenv.CommonConfigName),
		[]byte("[common]\nkeep_container = true\ndocker_storage = \"project\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	discovered := []projectenv.DependencyCacheConfig{{Kind: projectenv.DependencyCacheUV, Source: cacheDir}}
	calls := 0
	generateConfigless := func(p gitproject.Project, h HostEnvironment) (projectenv.ProjectConfig, error) {
		calls++
		config, err := DefaultProjectConfig(p, h, "default:image")
		config.Common.DependencyCaches = discovered
		return config, err
	}

	// common.toml alone keeps the config-less path: shared values and discovered caches both survive.
	shared, err := ResolveProjectConfig(project, host, "default:image", launchplan.Overrides{}, generateConfigless)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !shared.Options.KeepContainer ||
		shared.Resolution.Plan.DockerStorage.Mode != projectenv.DockerStorageProject ||
		len(shared.Config.Common.DependencyCaches) != 1 || len(shared.Warnings) != 0 {
		t.Fatalf("common-only resolution: calls = %d, config = %#v, warnings = %#v",
			calls, shared.Config.Common, shared.Warnings)
	}

	// config.toml overrides common.toml and reports the differing key; an equal key stays silent.
	if err := os.WriteFile(filepath.Join(contextPath, projectenv.ConfigName),
		[]byte("[common]\nkeep_container = false\ndocker_storage = \"project\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	local, err := ResolveProjectConfig(project, host, "default:image", launchplan.Overrides{}, generateConfigless)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`config.toml overrides common.toml for "common.keep_container"`}
	if local.Options.KeepContainer || !reflect.DeepEqual(local.Warnings, want) {
		t.Fatalf("local override: keep = %t, warnings = %#v, want %#v", local.Options.KeepContainer, local.Warnings, want)
	}

	// Explicit flags still win over both files.
	flagged, err := ResolveProjectConfig(project, host, "default:image", launchplan.Overrides{
		KeepContainer: true, KeepContainerOverride: true, DockerStorage: "branch", DockerStorageOverride: true,
	}, generateConfigless)
	if err != nil {
		t.Fatal(err)
	}
	if !flagged.Options.KeepContainer || flagged.Resolution.Plan.DockerStorage.Mode != projectenv.DockerStorageBranch {
		t.Fatalf("flag override ignored: %#v", flagged.Options)
	}
}
