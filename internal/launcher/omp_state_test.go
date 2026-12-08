package launcher

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

func ompHostInputs(home string, env map[string]string) HostEnvironmentInputs {
	return HostEnvironmentInputs{
		UserHomeDir:       func() (string, error) { return home, nil },
		LookupEnv:         testLookupEnv(env),
		DiscoverGitConfig: func(string) (string, error) { return "", nil },
	}
}

func TestResolveHostEnvironmentOMPAgentDir(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	absent, err := resolveHostEnvironment(ompHostInputs(home, nil))
	if err != nil {
		t.Fatal(err)
	}
	if absent.OMPAgentDir != "" || absent.OMPStateUnavailable != "" {
		t.Fatalf("absent = %q, cause %q", absent.OMPAgentDir, absent.OMPStateUnavailable)
	}
	// OMP installed but never run: ~/.omp exists without agent, so the role is absent with no cause.
	if err := os.Mkdir(filepath.Join(home, ".omp"), 0o700); err != nil {
		t.Fatal(err)
	}
	installed, err := resolveHostEnvironment(ompHostInputs(home, nil))
	if err != nil {
		t.Fatal(err)
	}
	if installed.OMPAgentDir != "" || installed.OMPStateUnavailable != "" {
		t.Fatalf("installed = %q, cause %q", installed.OMPAgentDir, installed.OMPStateUnavailable)
	}
	entries, err := os.ReadDir(filepath.Join(home, ".omp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("~/.omp entries = %v, %v, want untouched", entries, err)
	}
	agent := filepath.Join(home, ".omp", "agent")
	if err := os.MkdirAll(agent, 0o700); err != nil {
		t.Fatal(err)
	}
	present, err := resolveHostEnvironment(ompHostInputs(home, nil))
	if err != nil {
		t.Fatal(err)
	}
	if present.OMPAgentDir != agent {
		t.Fatalf("OMPAgentDir = %q, want %q", present.OMPAgentDir, agent)
	}
}

func TestResolveHostEnvironmentOMPXDG(t *testing.T) {
	t.Parallel()
	for _, variable := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME"} {
		t.Run(variable, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			data := filepath.Join(t.TempDir(), "data")
			for _, path := range []string{filepath.Join(home, ".omp", "agent"), filepath.Join(data, "omp")} {
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			host, err := resolveHostEnvironment(ompHostInputs(home, map[string]string{variable: data}))
			if err != nil {
				t.Fatal(err)
			}
			if host.OMPAgentDir != "" || !strings.Contains(host.OMPStateUnavailable, filepath.Join(data, "omp")) {
				t.Fatalf("agent %q, cause %q", host.OMPAgentDir, host.OMPStateUnavailable)
			}
		})
	}
	t.Run("unset variable ignores the default XDG directory", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		for _, path := range []string{filepath.Join(home, ".omp", "agent"), filepath.Join(home, ".local", "share", "omp")} {
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		host, err := resolveHostEnvironment(ompHostInputs(home, nil))
		if err != nil {
			t.Fatal(err)
		}
		if host.OMPAgentDir == "" || host.OMPStateUnavailable != "" {
			t.Fatalf("agent %q, cause %q", host.OMPAgentDir, host.OMPStateUnavailable)
		}
	})
}

// TestResolveHostEnvironmentOMPXDGFromDotEnv follows OMP, which also takes XDG_DATA_HOME and XDG_STATE_HOME from its
// host-level .env files: a non-empty launcher value first, then ~/.omp/agent/.env, ~/.omp/.env, and ~/.env, the first
// non-empty value winning.
func TestResolveHostEnvironmentOMPXDGFromDotEnv(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		env   map[string]string
		files map[string]string
		xdg   bool
	}{
		"agent .env": {files: map[string]string{".omp/agent/.env": "XDG_DATA_HOME=@xdg\n"}, xdg: true},
		"root .env":  {files: map[string]string{".omp/.env": "XDG_STATE_HOME=@xdg\n"}, xdg: true},
		"home .env":  {files: map[string]string{".env": "XDG_DATA_HOME=@xdg\n"}, xdg: true},
		"empty launcher value falls through": {
			env: map[string]string{"XDG_DATA_HOME": ""}, files: map[string]string{".env": "XDG_DATA_HOME=@xdg\n"}, xdg: true,
		},
		"launcher value wins": {
			env: map[string]string{"XDG_DATA_HOME": "@plain"}, files: map[string]string{".env": "XDG_DATA_HOME=@xdg\n"},
		},
		"earlier file wins": {files: map[string]string{
			".omp/agent/.env": "XDG_DATA_HOME=@plain\n", ".env": "XDG_DATA_HOME=@xdg\n",
		}},
		"empty earlier value falls through": {
			files: map[string]string{".omp/agent/.env": "XDG_DATA_HOME=\n", ".omp/.env": "XDG_DATA_HOME=@xdg\n"}, xdg: true,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			base := t.TempDir()
			xdg, plain := filepath.Join(base, "xdg"), filepath.Join(base, "plain")
			for _, path := range []string{filepath.Join(home, ".omp", "agent"), filepath.Join(xdg, "omp"), plain} {
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			expand := strings.NewReplacer("@xdg", xdg, "@plain", plain).Replace
			for file, content := range test.files {
				if err := os.WriteFile(filepath.Join(home, file), []byte(expand(content)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env := map[string]string{}
			for key, value := range test.env {
				env[key] = expand(value)
			}
			host, err := resolveHostEnvironment(ompHostInputs(home, env))
			if err != nil {
				t.Fatal(err)
			}
			if got := host.OMPStateUnavailable != ""; got != test.xdg || (host.OMPAgentDir == "") != test.xdg {
				t.Fatalf("agent %q, cause %q; want XDG %v", host.OMPAgentDir, host.OMPStateUnavailable, test.xdg)
			}
		})
	}
}

func ompTestProject(t *testing.T) (gitproject.Project, HostEnvironment) {
	t.Helper()
	project, host := clineTestProject(t)
	host.ClineHome = ""
	host.OMPAgentDir = filepath.Join(host.HomeDir, ".omp", "agent")
	if err := os.MkdirAll(host.OMPAgentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return project, host
}

func TestDefaultProjectConfigOMPState(t *testing.T) {
	t.Parallel()
	project, host := ompTestProject(t)
	config, err := DefaultProjectConfig(project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	var found []projectenv.MountConfig
	for _, mount := range config.Common.Mounts {
		if mount.Role == projectenv.RoleOMPState {
			found = append(found, mount)
		}
	}
	if len(found) != 1 || found[0].Source != host.OMPAgentDir ||
		found[0].Target != filepath.Join(host.HomeDir, ".omp", "agent") || found[0].ReadOnly ||
		found[0].Comment != "Optional: persist host OMP agent state." {
		t.Fatalf("omp_state mounts = %#v", found)
	}
}

func TestResolveProjectConfigExplicitOMPStateOnXDGHost(t *testing.T) {
	t.Parallel()
	project, host := ompTestProject(t)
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
	host.OMPAgentDir = ""
	host.OMPStateUnavailable = "host OMP keeps its data in the XDG layout (/x/omp exists)"
	_, err = ResolveProjectConfig(project, host, "test:image", launchplan.Overrides{}, nil)
	want := `mount role "omp_state" is unavailable in this host default: host OMP keeps its data in the XDG layout`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestResolveOMPStateDegradation(t *testing.T) {
	t.Parallel()
	project, host := ompTestProject(t)
	defaults, err := DefaultProjectConfig(project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := defaults
	isOMP := func(mount projectenv.MountConfig) bool { return mount.Role == projectenv.RoleOMPState }
	snapshot.Common.Mounts = slices.DeleteFunc(slices.Clone(defaults.Common.Mounts), isOMP)
	resolution, err := launchplan.ResolveWithHostHome(project, defaults, snapshot, host.HomeDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := resolution.Plan.MountForRole(projectenv.RoleOMPState); found {
		t.Fatal("an omitted omp_state role must not be silently widened")
	}
	if !slices.Contains(resolution.Degradations, launchplan.Degradation{Role: projectenv.RoleOMPState}) {
		t.Fatalf("degradations = %#v, want omp_state", resolution.Degradations)
	}
	if message := launchplan.DegradationMessage(projectenv.RoleOMPState); message !=
		"mount role \"omp_state\" is omitted; host OMP state is unavailable; using ephemeral state" {
		t.Fatalf("message = %q", message)
	}
}
