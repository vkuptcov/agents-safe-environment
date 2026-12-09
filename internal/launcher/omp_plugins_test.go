package launcher

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

func TestResolveHostEnvironmentOMPPluginsDir(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	absent, err := resolveHostEnvironment(ompHostInputs(home, nil))
	if err != nil {
		t.Fatal(err)
	}
	if absent.OMPPluginsDir != "" {
		t.Fatalf("absent host = %q, want no plugins directory", absent.OMPPluginsDir)
	}
	// OMP installed but no plugin ever installed: ~/.omp exists without plugins, so the role is absent.
	if err := os.Mkdir(filepath.Join(home, ".omp"), 0o700); err != nil {
		t.Fatal(err)
	}
	installed, err := resolveHostEnvironment(ompHostInputs(home, nil))
	if err != nil {
		t.Fatal(err)
	}
	if installed.OMPPluginsDir != "" {
		t.Fatalf("installed host = %q, want no plugins directory", installed.OMPPluginsDir)
	}
	// OMP state resolves but no plugin was ever installed: the role resolves anyway and cold creation
	// materializes ~/.omp/plugins, so in-session installs persist from the first launch.
	if err := os.Mkdir(filepath.Join(home, ".omp", "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	stateOnly, err := resolveHostEnvironment(ompHostInputs(home, nil))
	if err != nil {
		t.Fatal(err)
	}
	if stateOnly.OMPPluginsDir != filepath.Join(home, ".omp", "plugins") {
		t.Fatalf("state-only host plugins = %q, want %q", stateOnly.OMPPluginsDir, filepath.Join(home, ".omp", "plugins"))
	}
	plugins := filepath.Join(home, ".omp", "plugins")
	if err := os.MkdirAll(plugins, 0o700); err != nil {
		t.Fatal(err)
	}
	withPlugins, err := resolveHostEnvironment(ompHostInputs(home, nil))
	if err != nil {
		t.Fatal(err)
	}
	if withPlugins.OMPPluginsDir != plugins {
		t.Fatalf("plugins = %q, want %q", withPlugins.OMPPluginsDir, plugins)
	}
}

// A symlinked ~/.omp, as a dotfiles layout leaves it, must give the same plugins source before and after cold
// creation materializes the directory; otherwise a written config.toml stops matching the host default.
func TestResolveHostEnvironmentOMPPluginsStableUnderSymlinkedRoot(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dotfiles := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dotfiles, "omp", "agent"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dotfiles, "omp"), filepath.Join(home, ".omp")); err != nil {
		t.Fatal(err)
	}
	before, err := resolveHostEnvironment(ompHostInputs(home, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := materializeOMPPluginsDir(before.OMPPluginsDir); err != nil {
		t.Fatal(err)
	}
	after, err := resolveHostEnvironment(ompHostInputs(home, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dotfiles, "omp", "plugins")
	if before.OMPPluginsDir != want || after.OMPPluginsDir != want {
		t.Fatalf("plugins before/after materialization = %q/%q, want %q", before.OMPPluginsDir, after.OMPPluginsDir, want)
	}
}

func TestResolveHostEnvironmentOMPPluginsGuardedOnXDGHost(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	xdg := t.TempDir()
	for _, path := range []string{filepath.Join(home, ".omp", "plugins"), filepath.Join(xdg, "omp")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	host, err := resolveHostEnvironment(ompHostInputs(home, map[string]string{"XDG_DATA_HOME": xdg}))
	if err != nil {
		t.Fatal(err)
	}
	if host.OMPPluginsDir != "" || host.OMPStateUnavailable == "" {
		t.Fatalf("XDG host plugins = %q, cause = %q; want the role guarded like omp_state",
			host.OMPPluginsDir, host.OMPStateUnavailable)
	}
}

func TestDefaultProjectConfigOMPPlugins(t *testing.T) {
	t.Parallel()
	project, host := ompTestProject(t)
	host.OMPPluginsDir = filepath.Join(host.HomeDir, ".omp", "plugins")
	if err := os.MkdirAll(host.OMPPluginsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config, err := DefaultProjectConfig(project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	var found []projectenv.MountConfig
	for _, mount := range config.Common.Mounts {
		if mount.Role == projectenv.RoleOMPPlugins {
			found = append(found, mount)
		}
	}
	if len(found) != 1 || found[0].Source != host.OMPPluginsDir ||
		found[0].Target != filepath.Join(host.HomeDir, ".omp", "plugins") || found[0].ReadOnly ||
		found[0].Comment != "Optional: persist host OMP plugins." {
		t.Fatalf("omp_plugins mounts = %#v", found)
	}
}

func TestResolveOMPPluginsDegradation(t *testing.T) {
	t.Parallel()
	project, host := ompTestProject(t)
	host.OMPPluginsDir = filepath.Join(host.HomeDir, ".omp", "plugins")
	defaults, err := DefaultProjectConfig(project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := defaults
	isPlugins := func(mount projectenv.MountConfig) bool { return mount.Role == projectenv.RoleOMPPlugins }
	snapshot.Common.Mounts = slices.DeleteFunc(slices.Clone(defaults.Common.Mounts), isPlugins)
	resolution, err := launchplan.ResolveWithHostHome(project, defaults, snapshot, host.HomeDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := resolution.Plan.MountForRole(projectenv.RoleOMPPlugins); found {
		t.Fatal("an omitted omp_plugins role must not be silently widened")
	}
	if !slices.Contains(resolution.Degradations, launchplan.Degradation{Role: projectenv.RoleOMPPlugins}) {
		t.Fatalf("degradations = %#v, want omp_plugins", resolution.Degradations)
	}
	if message := launchplan.DegradationMessage(projectenv.RoleOMPPlugins); message !=
		"mount role \"omp_plugins\" is omitted; host OMP plugins are unavailable" {
		t.Fatalf("message = %q", message)
	}
}

func TestResolveProjectConfigExplicitOMPPluginsOnXDGHost(t *testing.T) {
	t.Parallel()
	project, host := ompTestProject(t)
	host.OMPPluginsDir = filepath.Join(host.HomeDir, ".omp", "plugins")
	withState, err := DefaultProjectConfig(project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	var encoded strings.Builder
	if err := projectenv.EncodeLocal(withState, &encoded); err != nil {
		t.Fatal(err)
	}
	contextPath := filepath.Join(project.WorktreeRoot, projectenv.Directory)
	if err := os.MkdirAll(contextPath, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(contextPath, projectenv.ConfigName)
	if err := os.WriteFile(configPath, []byte(encoded.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	host.OMPPluginsDir = ""
	host.OMPStateUnavailable = "host OMP keeps its data in the XDG layout (/x/omp exists)"
	_, err = ResolveProjectConfig(project, host, "test:image", launchplan.Overrides{}, nil)
	want := `mount role "omp_plugins" is unavailable in this host default: host OMP keeps its data in the XDG layout`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestResolveOMPPluginsMissingHostSource(t *testing.T) {
	t.Parallel()
	project, host := ompTestProject(t)
	// An OMP host without a plugins directory: the default carries the role and the plan resolves even though
	// the source does not exist yet; cold creation materializes it.
	host.OMPPluginsDir = filepath.Join(host.HomeDir, ".omp", "plugins")
	defaults, err := DefaultProjectConfig(project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	resolution, err := launchplan.ResolveWithHostHome(project, defaults, defaults, host.HomeDir)
	if err != nil {
		t.Fatal(err)
	}
	mount, found := resolution.Plan.MountForRole(projectenv.RoleOMPPlugins)
	if !found || mount.Source != host.OMPPluginsDir {
		t.Fatalf("mount = %v, %v, want %q", mount, found, host.OMPPluginsDir)
	}
	if resolution.Plan.OMPPluginsDir != host.OMPPluginsDir {
		t.Fatalf("plan OMPPluginsDir = %q, want %q", resolution.Plan.OMPPluginsDir, host.OMPPluginsDir)
	}
}

func TestMaterializeOMPPluginsDir(t *testing.T) {
	t.Parallel()
	t.Run("creates missing directory 0700", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "plugins")
		if err := materializeOMPPluginsDir(dir); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Fatalf("%q = %v, %v, want a 0700 directory", dir, info, err)
		}
	})
	t.Run("keeps an existing directory", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "plugins")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := materializeOMPPluginsDir(dir); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("empty path is a no-op", func(t *testing.T) {
		t.Parallel()
		if err := materializeOMPPluginsDir(""); err != nil {
			t.Fatal(err)
		}
	})
	for _, kind := range []string{"symlink", "file"} {
		t.Run(kind+" source fails closed", func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "plugins")
			if kind == "symlink" {
				if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), dir); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(dir, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := materializeOMPPluginsDir(dir); err == nil {
				t.Fatal("materializeOMPPluginsDir() succeeded, want an error")
			}
		})
	}
}

// A missing plugins source must not fail the dependency-cache overlap check, which canonicalizes every
// configured source.
func TestResolveOMPPluginsMissingHostSourceWithDependencyCache(t *testing.T) {
	t.Parallel()
	project, host := ompTestProject(t)
	host.OMPPluginsDir = filepath.Join(host.HomeDir, ".omp", "plugins")
	defaults, err := DefaultProjectConfig(project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(t.TempDir(), "uv-cache")
	if err := os.Mkdir(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := defaults
	config.Common.DependencyCaches = []projectenv.DependencyCacheConfig{
		{Kind: projectenv.DependencyCacheUV, Source: cacheDir},
	}
	if _, err := launchplan.ResolveWithHostHome(project, defaults, config, host.HomeDir); err != nil {
		t.Fatal(err)
	}
}
