package container

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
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

// fakeOwnedDirectoryFS models directories by owner UID, so tests can cover root-owned parents and read-only mounts.
// Mkdir creates a root-owned directory, as the root bootstrap process does.
type fakeOwnedDirectoryFS struct {
	owners   map[string]int
	mkdirErr map[string]error
	chownErr map[string]error
	chowned  []string
}

func (filesystem *fakeOwnedDirectoryFS) Mkdir(path string, _ fs.FileMode) error {
	if err := filesystem.mkdirErr[path]; err != nil {
		return &fs.PathError{Op: "mkdir", Path: path, Err: err}
	}
	if _, exists := filesystem.owners[path]; exists {
		return &fs.PathError{Op: "mkdir", Path: path, Err: syscall.EEXIST}
	}
	if _, parent := filesystem.owners[filepath.Dir(path)]; !parent {
		return &fs.PathError{Op: "mkdir", Path: path, Err: syscall.ENOENT}
	}
	filesystem.owners[path] = 0
	return nil
}

func (filesystem *fakeOwnedDirectoryFS) Lstat(path string) (fs.FileInfo, error) {
	owner, exists := filesystem.owners[path]
	if !exists {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: syscall.ENOENT}
	}
	return fakeDirectoryInfo{name: filepath.Base(path), uid: owner}, nil
}

func (filesystem *fakeOwnedDirectoryFS) Chown(path string, uid, _ int) error {
	if err := filesystem.chownErr[path]; err != nil {
		return &fs.PathError{Op: "chown", Path: path, Err: err}
	}
	filesystem.chowned = append(filesystem.chowned, path)
	filesystem.owners[path] = uid
	return nil
}

type fakeDirectoryInfo struct {
	name string
	uid  int
}

func (info fakeDirectoryInfo) Name() string       { return info.name }
func (info fakeDirectoryInfo) Size() int64        { return 0 }
func (info fakeDirectoryInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o755 }
func (info fakeDirectoryInfo) ModTime() time.Time { return time.Time{} }
func (info fakeDirectoryInfo) IsDir() bool        { return true }
func (info fakeDirectoryInfo) Sys() any           { return &syscall.Stat_t{Uid: uint32(info.uid)} }

func TestEnsureOwnedDirectoriesOwnership(t *testing.T) {
	t.Parallel()
	const hostUID, otherUID = 1000, 2000
	config := Config{HostUID: hostUID, HostGID: hostUID}
	filesystem := &fakeOwnedDirectoryFS{owners: map[string]int{
		"/home/alex":            hostUID,
		"/home/alex/.omp":       0,
		"/home/alex/.cache":     otherUID,
		"/home/alex/.cache/omp": hostUID,
	}}
	err := ensureOwnedDirectories(config, filesystem,
		"/home/alex/.omp", "/home/alex/.omp/run", "/home/alex/.cache", "/home/alex/.cache/omp")
	if err != nil {
		t.Fatalf("ensureOwnedDirectories() error = %v", err)
	}
	// The Docker-created root-owned parent and the directory bootstrap creates become the host user's; a directory
	// already owned by another user, or by the host user, is left alone.
	want := []string{"/home/alex/.omp", "/home/alex/.omp/run"}
	if !slices.Equal(filesystem.chowned, want) {
		t.Fatalf("chowned = %v, want %v", filesystem.chowned, want)
	}
	if filesystem.owners["/home/alex/.cache"] != otherUID {
		t.Fatalf(".cache owner = %d, want untouched %d", filesystem.owners["/home/alex/.cache"], otherUID)
	}
}

func TestEnsureOwnedDirectoriesSkipsReadOnlyFilesystem(t *testing.T) {
	t.Parallel()
	config := Config{HostUID: 1000, HostGID: 1000}
	filesystem := &fakeOwnedDirectoryFS{
		owners: map[string]int{"/home/alex": 1000, "/home/alex/.omp": 0, "/home/alex/.cache": 0},
		// <home>/.omp is a read-only bind: its owner cannot change and nothing can be created in it. <home>/.cache is
		// a read-only bind owned by root, so its omp child cannot be created either.
		mkdirErr: map[string]error{"/home/alex/.omp/run": syscall.EROFS, "/home/alex/.cache/omp": syscall.EROFS},
		chownErr: map[string]error{"/home/alex/.omp": syscall.EROFS, "/home/alex/.cache": syscall.EROFS},
	}
	err := ensureOwnedDirectories(config, filesystem,
		"/home/alex/.omp", "/home/alex/.omp/run", "/home/alex/.cache", "/home/alex/.cache/omp")
	if err != nil {
		t.Fatalf("ensureOwnedDirectories() error = %v, want read-only paths skipped", err)
	}
	if len(filesystem.chowned) != 0 {
		t.Fatalf("chowned = %v, want none", filesystem.chowned)
	}

	// Any other failure still stops bootstrap.
	filesystem.chownErr["/home/alex/.omp"] = syscall.EPERM
	err = ensureOwnedDirectories(config, filesystem, "/home/alex/.omp")
	if err == nil || !errors.Is(err, syscall.EPERM) {
		t.Fatalf("ensureOwnedDirectories() error = %v, want EPERM", err)
	}
}
