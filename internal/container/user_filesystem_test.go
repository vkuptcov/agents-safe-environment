package container

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestPrepareContainerUserFilesystem(t *testing.T) {
	root := t.TempDir()
	config := testConfig(t)
	config.HostUID = os.Getuid()
	config.HostGID = os.Getgid()
	config.HostHome = filepath.Join(root, "home", "alex")
	if err := os.MkdirAll(filepath.Dir(config.HostHome), 0o755); err != nil {
		t.Fatalf("create home parent: %v", err)
	}
	bashRCSource := filepath.Join(root, "bashrc")
	if err := os.WriteFile(bashRCSource, []byte("complete -r\n"), 0o644); err != nil {
		t.Fatalf("write Bash source: %v", err)
	}
	sudoersDirectory := filepath.Join(root, "sudoers.d")
	if err := os.Mkdir(sudoersDirectory, 0o755); err != nil {
		t.Fatalf("create sudoers directory: %v", err)
	}
	paths := defaultContainerPaths()
	paths.bashRCSource = bashRCSource
	paths.sudoersFile = filepath.Join(sudoersDirectory, "codex-safe-host")
	commands := &recordingSuccessRunner{}

	if err := prepareContainerUserFilesystem(context.Background(), config, paths, commands); err != nil {
		t.Fatalf("prepareContainerUserFilesystem() error = %v", err)
	}
	assertFile(t, config.HostHome, homeMode, config.HostUID, config.HostGID, "")
	assertFile(
		t,
		filepath.Join(config.HostHome, ".bashrc"),
		bashRCMode,
		config.HostUID,
		config.HostGID,
		"complete -r\n",
	)
	assertFile(t, paths.sudoersFile, sudoersMode, os.Getuid(), os.Getgid(), "alex ALL=(ALL:ALL) NOPASSWD: ALL\n")
	if len(commands.calls) != 1 || !strings.HasPrefix(commands.calls[0], "visudo|") {
		t.Fatalf("validation calls = %#v", commands.calls)
	}
}

func TestPrepareContainerUserFilesystemDoesNotInstallInvalidSudoers(t *testing.T) {
	root := t.TempDir()
	config := testConfig(t)
	config.HostUID = os.Getuid()
	config.HostGID = os.Getgid()
	config.HostHome = filepath.Join(root, "home")
	bashRCSource := filepath.Join(root, "bashrc")
	if err := os.WriteFile(bashRCSource, nil, 0o644); err != nil {
		t.Fatalf("write Bash source: %v", err)
	}
	paths := defaultContainerPaths()
	paths.bashRCSource = bashRCSource
	paths.sudoersFile = filepath.Join(root, "sudoers")

	err := prepareContainerUserFilesystem(context.Background(), config, paths, failingCommandRunner{})
	if err == nil {
		t.Fatal("prepareContainerUserFilesystem() accepted failed visudo validation")
	}
	if _, statErr := os.Stat(paths.sudoersFile); !os.IsNotExist(statErr) {
		t.Fatalf("sudoers target exists after validation failure: %v", statErr)
	}
}

type recordingSuccessRunner struct {
	calls []string
}

func (runner *recordingSuccessRunner) CombinedOutput(
	_ context.Context,
	name string,
	arguments ...string,
) ([]byte, error) {
	runner.calls = append(runner.calls, commandKey(name, arguments...))
	return nil, nil
}

type failingCommandRunner struct{}

func (failingCommandRunner) CombinedOutput(
	context.Context,
	string,
	...string,
) ([]byte, error) {
	return []byte("invalid policy"), fakeCommandError{code: 1}
}

func assertFile(t *testing.T, path string, mode os.FileMode, uid int, gid int, contents string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %q: %v", path, err)
	}
	if got := info.Mode().Perm(); got != mode {
		t.Fatalf("%q mode = %o, want %o", path, got, mode)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("%q stat type = %T", path, info.Sys())
	}
	if int(stat.Uid) != uid || int(stat.Gid) != gid {
		t.Fatalf("%q owner = %d:%d, want %d:%d", path, stat.Uid, stat.Gid, uid, gid)
	}
	if info.IsDir() {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %q: %v", path, err)
	}
	if string(data) != contents {
		t.Fatalf("%q contents = %q, want %q", path, data, contents)
	}
}

// A persistent container reruns bootstrap against its retained home. Shell configuration the user
// or an installer added there must survive; the image template only seeds a missing file.
func TestPrepareContainerUserFilesystemPreservesExistingBashRC(t *testing.T) {
	root := t.TempDir()
	config := testConfig(t)
	config.HostUID = os.Getuid()
	config.HostGID = os.Getgid()
	config.HostHome = filepath.Join(root, "home", "alex")
	if err := os.MkdirAll(filepath.Dir(config.HostHome), 0o755); err != nil {
		t.Fatalf("create home parent: %v", err)
	}
	bashRCSource := filepath.Join(root, "bashrc")
	if err := os.WriteFile(bashRCSource, []byte("complete -r\n"), 0o644); err != nil {
		t.Fatalf("write Bash source: %v", err)
	}
	sudoersDirectory := filepath.Join(root, "sudoers.d")
	if err := os.Mkdir(sudoersDirectory, 0o755); err != nil {
		t.Fatalf("create sudoers directory: %v", err)
	}
	paths := defaultContainerPaths()
	paths.bashRCSource = bashRCSource
	paths.sudoersFile = filepath.Join(sudoersDirectory, "codex-safe-host")
	commands := &recordingSuccessRunner{}

	if err := prepareContainerUserFilesystem(context.Background(), config, paths, commands); err != nil {
		t.Fatalf("first bootstrap error = %v", err)
	}
	bashRC := filepath.Join(config.HostHome, ".bashrc")
	customized := "complete -r\nexport PATH=\"$HOME/.local/bin:$PATH\"\n"
	if err := os.WriteFile(bashRC, []byte(customized), 0o644); err != nil {
		t.Fatalf("customize .bashrc: %v", err)
	}
	if err := prepareContainerUserFilesystem(context.Background(), config, paths, commands); err != nil {
		t.Fatalf("second bootstrap error = %v", err)
	}
	assertFile(t, bashRC, bashRCMode, config.HostUID, config.HostGID, customized)
}

func ompBootstrapFixture(t *testing.T) (Config, containerPaths) {
	t.Helper()
	root := t.TempDir()
	config := testConfig(t)
	config.HostUID = os.Getuid()
	config.HostGID = os.Getgid()
	config.HostHome = filepath.Join(root, "home", "alex")
	if err := os.MkdirAll(config.HostHome, homeMode); err != nil {
		t.Fatalf("create home: %v", err)
	}
	bashRCSource := filepath.Join(root, "bashrc")
	if err := os.WriteFile(bashRCSource, nil, 0o644); err != nil {
		t.Fatalf("write Bash source: %v", err)
	}
	sudoersDirectory := filepath.Join(root, "sudoers.d")
	if err := os.Mkdir(sudoersDirectory, 0o755); err != nil {
		t.Fatalf("create sudoers directory: %v", err)
	}
	paths := defaultContainerPaths()
	paths.bashRCSource = bashRCSource
	paths.sudoersFile = filepath.Join(sudoersDirectory, "codex-safe-host")
	return config, paths
}

func TestPrepareContainerUserFilesystemOwnsOMPAndCacheParents(t *testing.T) {
	config, paths := ompBootstrapFixture(t)
	// Pre-existing parents keep their mode; only missing ones are created with 0755.
	existing := filepath.Join(config.HostHome, ".omp")
	if err := os.Mkdir(existing, 0o750); err != nil {
		t.Fatalf("create .omp: %v", err)
	}
	if err := os.Chmod(existing, 0o750); err != nil {
		t.Fatalf("chmod .omp: %v", err)
	}
	nested := filepath.Join(config.HostHome, ".cache", "omp")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("create cache/omp: %v", err)
	}
	keep := filepath.Join(nested, "x")
	if err := os.WriteFile(keep, []byte("kept"), 0o600); err != nil {
		t.Fatalf("write nested file: %v", err)
	}

	if err := prepareContainerUserFilesystem(context.Background(), config, paths, &recordingSuccessRunner{}); err != nil {
		t.Fatalf("prepareContainerUserFilesystem() error = %v", err)
	}
	for path, mode := range map[string]os.FileMode{
		existing:                                 0o750,
		filepath.Join(existing, "run"):           0o755,
		filepath.Join(config.HostHome, ".cache"): 0o755,
		nested:                                   0o755,
	} {
		assertFile(t, path, mode, config.HostUID, config.HostGID, "")
	}
	assertFile(t, keep, 0o600, config.HostUID, config.HostGID, "kept")
}

func TestPrepareContainerUserFilesystemRejectsSymlinkedCacheParent(t *testing.T) {
	config, paths := ompBootstrapFixture(t)
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(config.HostHome, ".cache")); err != nil {
		t.Fatalf("symlink .cache: %v", err)
	}
	err := prepareContainerUserFilesystem(context.Background(), config, paths, &recordingSuccessRunner{})
	if err == nil {
		t.Fatal("prepareContainerUserFilesystem() accepted a symlinked .cache")
	}
	if entries, _ := os.ReadDir(target); len(entries) != 0 {
		t.Fatalf("symlink target was modified: %v", entries)
	}
}
