// Package fsperm changes file permissions for tests.
package fsperm

import (
	"os"
	"testing"
)

// MakeReadOnly removes write permission from dir for the test, and skips the test when that does not stop writes,
// as for root.
func MakeReadOnly(t testing.TB, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if probe, err := os.CreateTemp(dir, "probe"); err == nil {
		_ = probe.Close()
		_ = os.Remove(probe.Name())
		t.Skip("directory stays writable (running as root)")
	}
}
