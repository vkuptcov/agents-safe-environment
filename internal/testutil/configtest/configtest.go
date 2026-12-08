// Package configtest writes project launcher configuration files for tests.
package configtest

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// WriteSnapshot writes root's config.toml as init writes it from defaults on a host that lacked the omitted roles,
// followed by extra, and returns the content.
func WriteSnapshot(
	t testing.TB, root string, defaults projectenv.ProjectConfig, extra string, omitted ...projectenv.MountRole,
) []byte {
	t.Helper()
	config := defaults
	omit := func(mount projectenv.MountConfig) bool { return slices.Contains(omitted, mount.Role) }
	config.Common.Mounts = slices.DeleteFunc(slices.Clone(config.Common.Mounts), omit)
	var content bytes.Buffer
	if err := projectenv.EncodeLocal(config, &content); err != nil {
		t.Fatal(err)
	}
	content.WriteString(extra)
	path := filepath.Join(root, projectenv.Directory, projectenv.ConfigName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return content.Bytes()
}
