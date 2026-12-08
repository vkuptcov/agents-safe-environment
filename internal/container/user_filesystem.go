package container

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	homeMode    = 0o700
	bashRCMode  = 0o644
	sudoersMode = 0o440
	dirMode     = 0o755
)

// prepareContainerUserFilesystem creates the invoking user's home and shell/sudo configuration inside the container.
func prepareContainerUserFilesystem(
	ctx context.Context,
	config Config,
	paths containerPaths,
	commands systemCommandRunner,
) error {
	if err := os.MkdirAll(config.HostHome, homeMode); err != nil {
		return fmt.Errorf("create container-local home: %w", err)
	}
	if err := os.Chown(config.HostHome, config.HostUID, config.HostGID); err != nil {
		return fmt.Errorf("set container-local home owner: %w", err)
	}
	if err := os.Chmod(config.HostHome, homeMode); err != nil {
		return fmt.Errorf("set container-local home mode: %w", err)
	}

	if err := ensureOwnedDirectories(config, osOwnedDirectoryFS{},
		filepath.Join(config.HostHome, ".omp"), filepath.Join(config.HostHome, ".omp", "run"),
		filepath.Join(config.HostHome, ".cache"), filepath.Join(config.HostHome, ".cache", "omp"),
	); err != nil {
		return err
	}

	if err := seedBashRC(config, paths); err != nil {
		return err
	}

	sudoers := []byte(fmt.Sprintf("%s ALL=(ALL:ALL) NOPASSWD: ALL\n", config.HostUser))
	if err := writeValidatedSudoers(ctx, paths.sudoersFile, sudoers, commands); err != nil {
		return err
	}
	return nil
}

func writeValidatedSudoers(
	ctx context.Context,
	target string,
	contents []byte,
	commands systemCommandRunner,
) error {
	directory := filepath.Dir(target)
	temporary, err := os.CreateTemp(directory, ".agents-safe-sudoers-*")
	if err != nil {
		return fmt.Errorf("create temporary sudoers policy: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)

	if _, err := temporary.Write(contents); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write temporary sudoers policy: %w", err)
	}
	if err := temporary.Chmod(sudoersMode); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("set temporary sudoers mode: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary sudoers policy: %w", err)
	}

	output, err := commands.CombinedOutput(ctx, "visudo", "--check", "--file="+temporaryPath)
	if err != nil {
		return commandOutputError("visudo", []string{"--check", "--file=" + temporaryPath}, output, err)
	}
	if err := os.Rename(temporaryPath, target); err != nil {
		return fmt.Errorf("install sudoers policy: %w", err)
	}
	return nil
}

func writeAtomicOwned(path string, contents []byte, mode os.FileMode, uid int, gid int) error {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".agents-safe-file-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)

	if _, err := temporary.Write(contents); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Chmod(mode); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Chown(uid, gid); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

// seedBashRC installs the image's Bash configuration only when the user has none. A persistent
// container reruns bootstrap against its retained home, and shell setup added there by the user or
// by an installer is that user's state, not the image's to overwrite.
func seedBashRC(config Config, paths containerPaths) error {
	target := filepath.Join(config.HostHome, ".bashrc")
	if _, err := os.Lstat(target); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect user Bash configuration: %w", err)
	}
	bashRC, err := os.ReadFile(paths.bashRCSource)
	if err != nil {
		return fmt.Errorf("read image Bash configuration: %w", err)
	}
	if err := writeAtomicOwned(target, bashRC, bashRCMode, config.HostUID, config.HostGID); err != nil {
		return fmt.Errorf("install user Bash configuration: %w", err)
	}
	return nil
}

// ensureOwnedDirectories makes each path a directory owned by the host user without recursing. Docker creates
// the parents of bind targets as root, so left alone OMP could not create its runtime directories under
// ~/.omp and other tools could not write ~/.cache. Paths are listed parent first. A symlink is refused:
// chown would follow it out of the home.
//
// Only a root-owned directory changes owner: a directory another user already owns was set up deliberately, for
// example an additional bind of a host directory. A read-only file system is skipped, because a read-only additional
// bind at one of these paths must not stop the cold start of every product.
func ensureOwnedDirectories(config Config, filesystem ownedDirectoryFS, paths ...string) error {
	for _, path := range paths {
		if err := filesystem.Mkdir(path, dirMode); err != nil && !errors.Is(err, fs.ErrExist) {
			if errors.Is(err, syscall.EROFS) {
				continue
			}
			return fmt.Errorf("create %s: %w", path, err)
		}
		info, err := filesystem.Lstat(path)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", path, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s must be a directory, not %s", path, info.Mode().Type())
		}
		if stat, isStat := info.Sys().(*syscall.Stat_t); !isStat || stat.Uid != 0 {
			continue
		}
		if err := filesystem.Chown(path, config.HostUID, config.HostGID); err != nil && !errors.Is(err, syscall.EROFS) {
			return fmt.Errorf("set %s owner: %w", path, err)
		}
	}
	return nil
}

// ownedDirectoryFS is the file-system seam of ensureOwnedDirectories: tests fake root ownership and read-only mounts,
// which an unprivileged test process cannot create.
type ownedDirectoryFS interface {
	Mkdir(path string, mode fs.FileMode) error
	Lstat(path string) (fs.FileInfo, error)
	Chown(path string, uid, gid int) error
}

type osOwnedDirectoryFS struct{}

func (osOwnedDirectoryFS) Mkdir(path string, mode fs.FileMode) error { return os.Mkdir(path, mode) }

func (osOwnedDirectoryFS) Lstat(path string) (fs.FileInfo, error) { return os.Lstat(path) }

func (osOwnedDirectoryFS) Chown(path string, uid, gid int) error { return os.Chown(path, uid, gid) }
