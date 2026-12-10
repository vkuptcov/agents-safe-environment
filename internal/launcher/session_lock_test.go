package launcher

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSessionLockSerializesSameWorktree(t *testing.T) {
	key := ProjectKey(1000, t.TempDir())
	lock, err := lockSession(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	second, err := lockSession(ctx, key)
	if second != nil {
		_ = second.Close()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("same-worktree lock error = %v, want deadline", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	second, err = lockSession(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	_ = second.Close()
}
