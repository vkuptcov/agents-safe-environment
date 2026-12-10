package launcher

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// lockSession serializes local launchers around discovery, create and restart. A fixed per-user
// directory keeps the lock independent of the shell environment, launch mode and branch.
func lockSession(ctx context.Context, projectKey string) (*os.File, error) {
	uid := os.Geteuid()
	dir := filepath.Join("/tmp", "agents-safe-locks-"+strconv.Itoa(uid))
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("create session lock directory %q: %w", dir, err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("inspect session lock directory %q: %w", dir, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || int(stat.Uid) != uid || info.Mode().Perm() != 0o700 {
		return nil, fmt.Errorf("session lock directory %q must be private and owned by UID %d", dir, uid)
	}
	path := filepath.Join(dir, projectKey+".lock")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open session lock: %w", err)
	}
	if err := waitForSessionLock(ctx, file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("acquire session lock: %w", err)
	}
	// Keep the lock file on disk. Unlinking it while another launcher is waiting on the same
	// inode would let a third launcher create a new inode and acquire an independent lock.
	return file, nil
}

func waitForSessionLock(ctx context.Context, file *os.File) error {
	for ctx.Err() == nil {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return err
		}
		if err := waitForContainerPoll(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}
