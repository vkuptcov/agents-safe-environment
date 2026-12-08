package projectenv

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const updateBase = "[common]\ndocker_storage = \"project\" # keep\n\n  [[common.mounts]]\nrole = \"worktree\"\n" +
	"source = \"/w\"\ntarget = \"/w\"\nread_only = false\ncomment = \"\"\n"

var updateMounts = []MountConfig{
	{Role: RoleClineState, Source: "/h/.cline", Target: "/home/agent/.cline", Comment: "Cline state"},
	{Role: RoleOMPState, Source: "/h/.omp", Target: "/home/agent/.omp"},
}

func TestAppendMountsKeepsOriginalAsPrefix(t *testing.T) {
	t.Parallel()
	got, err := AppendMounts([]byte(updateBase), updateMounts)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(got, []byte(updateBase+"\n  [[common.mounts]]\n")) {
		t.Fatalf("original is not an exact prefix followed by a blank line and a block:\n%s", got)
	}
	if strings.Contains(string(got[len(updateBase):]), "[common]\n") {
		t.Errorf("appended text redefines [common]:\n%s", got)
	}
	config, _, err := LoadLayersWithLocal(t.TempDir(), typedDefaults(t), got)
	if err != nil {
		t.Fatalf("result does not load: %v\n%s", err, got)
	}
	roles := []MountRole{}
	for _, mount := range config.Common.Mounts {
		roles = append(roles, mount.Role)
	}
	want := []MountRole{RoleWorktree, RoleClineState, RoleOMPState}
	if len(roles) != 3 || roles[0] != want[0] || roles[1] != want[1] || roles[2] != want[2] {
		t.Errorf("roles = %v, want %v", roles, want)
	}
	if config.Common.Mounts[1].Comment != "Cline state" || config.Common.Mounts[2].Target != "/home/agent/.omp" {
		t.Errorf("appended mounts decoded wrongly: %#v", config.Common.Mounts)
	}
}

func TestAppendMountsAddsMissingTrailingNewline(t *testing.T) {
	t.Parallel()
	original := strings.TrimSuffix(updateBase, "\n")
	got, err := AppendMounts([]byte(original), updateMounts[:1])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(got, []byte(original+"\n\n  [[common.mounts]]\n")) {
		t.Fatalf("want original plus one newline, blank line, block:\n%s", got)
	}
}

func TestAppendMountsNothingToAddKeepsContent(t *testing.T) {
	t.Parallel()
	got, err := AppendMounts([]byte("x = 1"), nil)
	if err != nil || string(got) != "x = 1" {
		t.Fatalf("got %q, %v; want unchanged", got, err)
	}
}

func TestAppendMountsRejectsInvalidMount(t *testing.T) {
	t.Parallel()
	_, err := AppendMounts([]byte(updateBase), []MountConfig{{Role: RoleOMPState, Source: "rel", Target: "/t"}})
	if err == nil {
		t.Fatal("invalid mount accepted")
	}
}

func TestAppendMountsInlineMountsFailToLoad(t *testing.T) {
	t.Parallel()
	got, err := AppendMounts([]byte("[common]\nmounts = []\n"), updateMounts)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadLayersWithLocal(t.TempDir(), typedDefaults(t), got); err == nil {
		t.Fatalf("inline mounts accepted:\n%s", got)
	}
}

func TestInsertHostPortsAfterHeader(t *testing.T) {
	t.Parallel()
	const head = "[common]\nimage = \"x\"\n\n"
	const header = "[host_ports]"
	const tail = "\nollama = 11434\n\n[codex]\narguments = []\n"
	for _, comment := range []string{"", " # forwarded"} {
		original := head + header + comment + tail
		got, err := InsertHostPorts([]byte(original), []HostPort{{Name: "strata", Port: 47831}, {Name: "b", Port: 5}})
		if err != nil {
			t.Fatal(err)
		}
		want := head + header + comment + "\nstrata = 47831\nb = 5" + tail
		if string(got) != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
		config, _, err := LoadLayersWithLocal(t.TempDir(), typedDefaults(t), got)
		if err != nil {
			t.Fatal(err)
		}
		if config.HostPorts["strata"] != 47831 || config.HostPorts["ollama"] != 11434 {
			t.Errorf("host ports = %v", config.HostPorts)
		}
	}
}

func TestInsertHostPortsHeaderOnLastLineWithoutNewline(t *testing.T) {
	t.Parallel()
	got, err := InsertHostPorts([]byte("[host_ports]"), []HostPort{{Name: "a", Port: 1}})
	if err != nil || string(got) != "[host_ports]\n  a = 1\n" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestInsertHostPortsNeedsHeaderLine(t *testing.T) {
	t.Parallel()
	for _, content := range []string{
		"", "[common]\n", "host_ports = { a = 1 }\n", "host_ports.a = 1\n", "# [host_ports]\n", "[\"host-ports\"]\n",
	} {
		_, err := InsertHostPorts([]byte(content), []HostPort{{Name: "a", Port: 2}})
		if !errors.Is(err, ErrNoHostPortsHeader) {
			t.Errorf("no header line in %q: error = %v, want ErrNoHostPortsHeader", content, err)
		}
	}
}

func TestInsertHostPortsRejectsInvalidPort(t *testing.T) {
	t.Parallel()
	if _, err := InsertHostPorts([]byte("[host_ports]\n"), []HostPort{{Name: "a", Port: 0}}); err == nil {
		t.Fatal("port 0 accepted")
	}
}

func TestInlineHostPortsFailToLoadAfterInsert(t *testing.T) {
	t.Parallel()
	content := "[common]\nimage = \"x\"\n\n[host_ports]\n"
	if _, err := InsertHostPorts([]byte(content), nil); err != nil {
		t.Fatalf("empty insert: %v", err)
	}
	// An inline table has no header line, so the caller appends a section, which redefines host_ports.
	inline := []byte("host_ports = { ollama = 11434 }\n")
	got, err := AppendHostPortsSection(inline, map[string]int{"ollama": 11434, "strata": 47831})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadLayersWithLocal(t.TempDir(), typedDefaults(t), got); err == nil {
		t.Fatalf("inline host_ports accepted:\n%s", got)
	}
}

func TestAppendHostPortsSectionSortedAfterBlankLine(t *testing.T) {
	t.Parallel()
	got, err := AppendHostPortsSection(
		[]byte("[codex]\narguments = []"), map[string]int{"zeta": 9, "ollama": 11434, "a": 1})
	if err != nil {
		t.Fatal(err)
	}
	want := "[codex]\narguments = []\n\n[host_ports]\n  a = 1\n  ollama = 11434\n  zeta = 9\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if _, _, err := LoadLayersWithLocal(t.TempDir(), typedDefaults(t), got); err != nil {
		t.Fatal(err)
	}
}

func TestAppendHostPortsSectionRejectsInvalid(t *testing.T) {
	t.Parallel()
	if _, err := AppendHostPortsSection(nil, map[string]int{"Bad": 1}); err == nil {
		t.Fatal("bad name accepted")
	}
}

func TestLoadLayersWithLocalUsesSuppliedContent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeConfig(t, root, "[common]\nimage = \"on-disk\"\n")
	writeLayer(t, root, CommonConfigName, "[common]\nkeep_container = true\n")
	config, warnings, err := LoadLayersWithLocal(root, typedDefaults(t), []byte("[common]\nimage = \"memory\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if config.Common.Image != "memory" || !config.Common.KeepContainer {
		t.Errorf("config = %#v, want in-memory config.toml over common.toml", config.Common)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v", warnings)
	}
}

func TestLoadLayersWithLocalWorksWithoutDirectory(t *testing.T) {
	t.Parallel()
	config, _, err := LoadLayersWithLocal(t.TempDir(), typedDefaults(t), []byte("[common]\nimage = \"m\"\n"))
	if err != nil || config.Common.Image != "m" {
		t.Fatalf("got %v, %v", config.Common.Image, err)
	}
}

func TestLoadLayersWithLocalReportsParseError(t *testing.T) {
	t.Parallel()
	if _, _, err := LoadLayersWithLocal(t.TempDir(), typedDefaults(t), []byte("[common")); err == nil {
		t.Fatal("broken TOML accepted")
	}
}

func TestReadLocalConfigReturnsContentAndMode(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeConfig(t, root, "a = 1\n")
	path := filepath.Join(root, Directory, ConfigName)
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	content, mode, err := ReadLocalConfig(root)
	if err != nil || string(content) != "a = 1\n" || mode != 0o640 {
		t.Fatalf("got %q, %v, %v", content, mode, err)
	}
}

func TestReadLocalConfigRefusesMissingSymlinkAndDirectory(t *testing.T) {
	t.Parallel()
	missing := t.TempDir()
	if _, _, err := ReadLocalConfig(missing); err == nil {
		t.Error("missing .agents-safe accepted")
	}
	noFile := t.TempDir()
	if err := os.Mkdir(filepath.Join(noFile, Directory), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadLocalConfig(noFile); err == nil {
		t.Error("missing config.toml accepted")
	}
	linked := t.TempDir()
	writeLayer(t, linked, "target.toml", "a = 1\n")
	dir := filepath.Join(linked, Directory)
	if err := os.Symlink(filepath.Join(dir, "target.toml"), filepath.Join(dir, ConfigName)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadLocalConfig(linked); err == nil {
		t.Error("symlink accepted")
	}
	special := t.TempDir()
	if err := os.MkdirAll(filepath.Join(special, Directory, ConfigName), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadLocalConfig(special); err == nil {
		t.Error("directory accepted")
	}
}

func TestWriteLocalConfigReplacesContentKeepsModeNoTempFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeConfig(t, root, "old\n")
	dir := filepath.Join(root, Directory)
	if err := os.Chmod(filepath.Join(dir, ConfigName), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteLocalConfig(root, []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	content, mode, err := ReadLocalConfig(root)
	if err != nil || string(content) != "new\n" || mode != 0o600 {
		t.Fatalf("got %q, %v, %v", content, mode, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "tmp") || strings.HasPrefix(entry.Name(), ".config") {
			t.Errorf("leftover temp file %q", entry.Name())
		}
	}
}

func TestWriteLocalConfigRefusesSymlink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeLayer(t, root, "target.toml", "keep\n")
	dir := filepath.Join(root, Directory)
	if err := os.Symlink(filepath.Join(dir, "target.toml"), filepath.Join(dir, ConfigName)); err != nil {
		t.Fatal(err)
	}
	if err := WriteLocalConfig(root, []byte("new\n"), 0o644); err == nil {
		t.Fatal("symlink replaced")
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "target.toml")); string(data) != "keep\n" {
		t.Errorf("target changed: %q", data)
	}
}

func TestWriteLocalConfigReadOnlyDirectory(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, "old\n")
	dir := filepath.Join(root, Directory)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if f, err := os.CreateTemp(dir, "probe"); err == nil {
		_ = f.Close()
		t.Skip("directory stays writable (running as root)")
	}
	err := WriteLocalConfig(root, []byte("new\n"), 0o644)
	if err == nil {
		t.Fatal("write into read-only directory succeeded")
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("error %v does not wrap the cause", err)
	}
	// A permission problem is the host's own; only a read-only file system points at a session.
	if !strings.Contains(err.Error(), "cannot update .agents-safe/config.toml: ") ||
		strings.Contains(err.Error(), "on the host") {
		t.Errorf("error %q, want the plain cause without the host hint", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, ConfigName)); string(data) != "old\n" {
		t.Errorf("config changed: %q", data)
	}
}

func TestInsertHostPortsRecognisesQuotedHeaders(t *testing.T) {
	t.Parallel()
	for _, header := range []string{
		`["host_ports"]`, `['host_ports']`, `  [ "host_ports" ]  # forwarded`, "[\t'host_ports'\t]",
	} {
		original := "[common]\nimage = \"x\"\n\n" + header + "\nweb = 8080\n"
		got, err := InsertHostPorts([]byte(original), []HostPort{{Name: "strata", Port: 47831}})
		if err != nil {
			t.Errorf("%s: %v", header, err)
			continue
		}
		want := "[common]\nimage = \"x\"\n\n" + header + "\nstrata = 47831\nweb = 8080\n"
		if string(got) != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
		config, _, err := LoadLayersWithLocal(t.TempDir(), typedDefaults(t), got)
		if err != nil || config.HostPorts["strata"] != 47831 || config.HostPorts["web"] != 8080 {
			t.Errorf("%s: host ports = %v, %v", header, config.HostPorts, err)
		}
	}
}

func TestInsertHostPortsCopiesKeyIndentation(t *testing.T) {
	t.Parallel()
	ports := []HostPort{{Name: "strata", Port: 47831}}
	for name, test := range map[string]struct{ original, want string }{
		"init shape": {
			original: "[host_ports]\n  ollama = 11434\n",
			want:     "[host_ports]\n  strata = 47831\n  ollama = 11434\n",
		},
		"first key after comments and blank lines": {
			original: "[host_ports]\n# forwarded\n\n\tweb = 8080\n    other = 1\n",
			want:     "[host_ports]\n\tstrata = 47831\n# forwarded\n\n\tweb = 8080\n    other = 1\n",
		},
		"empty table takes init's indentation": {
			original: "[host_ports]\n\n[codex]\narguments = []\n",
			want:     "[host_ports]\n  strata = 47831\n\n[codex]\narguments = []\n",
		},
		"keys of the next table do not count": {
			original: "[host_ports]\n[codex]\narguments = []\n",
			want:     "[host_ports]\n  strata = 47831\n[codex]\narguments = []\n",
		},
	} {
		got, err := InsertHostPorts([]byte(test.original), ports)
		if err != nil || string(got) != test.want {
			t.Errorf("%s: got %q, %v; want %q", name, got, err, test.want)
		}
	}
}

func TestUpdateWritesCRLFLinesIntoCRLFFile(t *testing.T) {
	t.Parallel()
	original := "[common]\r\nimage = \"x\"\r\n\r\n[host_ports]\r\n  web = 8080\r\n"
	inserted, err := InsertHostPorts([]byte(original), []HostPort{{Name: "strata", Port: 47831}})
	if err != nil {
		t.Fatal(err)
	}
	want := "[common]\r\nimage = \"x\"\r\n\r\n[host_ports]\r\n  strata = 47831\r\n  web = 8080\r\n"
	if string(inserted) != want {
		t.Errorf("inserted = %q, want %q", inserted, want)
	}
	withoutNewline := "[common]\r\nimage = \"x\""
	section, err := AppendHostPortsSection([]byte(withoutNewline), map[string]int{"ollama": 11434})
	if err != nil {
		t.Fatal(err)
	}
	if want := withoutNewline + "\r\n\r\n[host_ports]\r\n  ollama = 11434\r\n"; string(section) != want {
		t.Errorf("appended section = %q, want %q", section, want)
	}
	mounts, err := AppendMounts([]byte(original), updateMounts[:1])
	if err != nil {
		t.Fatal(err)
	}
	added := strings.TrimPrefix(string(mounts), original)
	if !strings.HasPrefix(added, "\r\n  [[common.mounts]]\r\n") ||
		strings.Contains(strings.ReplaceAll(added, "\r\n", ""), "\n") {
		t.Errorf("appended mounts = %q, want CRLF lines only", added)
	}
	if _, _, err := LoadLayersWithLocal(t.TempDir(), typedDefaults(t), mounts); err != nil {
		t.Errorf("CRLF result does not load: %v", err)
	}
}

func TestReadOnlyUpdateErrorNamesTheFileAndTheHost(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("/w", Directory)
	readOnly := func(path string) error { return &fs.PathError{Op: "open", Path: path, Err: syscall.EROFS} }
	for name, test := range map[string]struct {
		err  error
		want string
	}{
		"config.toml temp file": {
			err:  fmt.Errorf("update: %w", readOnly(filepath.Join(dir, ".config.toml.tmp-1"))),
			want: "cannot update .agents-safe/config.toml: open /w/.agents-safe/.config.toml.tmp-1: ",
		},
		"rename over config.toml": {
			err: &os.LinkError{Op: "rename", Old: filepath.Join(dir, ".config.toml.tmp-1"),
				New: filepath.Join(dir, ConfigName), Err: syscall.EROFS},
			want: "cannot update .agents-safe/config.toml: rename ",
		},
		"auxiliary file init creates": {
			err:  fmt.Errorf("create local project-environment file: %w", readOnly(filepath.Join(dir, DockerfileSampleName))),
			want: "cannot update .agents-safe/Dockerfile.sample: open /w/.agents-safe/Dockerfile.sample: ",
		},
	} {
		err := ReadOnlyUpdateError(test.err)
		if !errors.Is(err, syscall.EROFS) || !strings.HasPrefix(err.Error(), test.want) ||
			!strings.HasSuffix(err.Error(), `; run "agents-safe init --update" on the host`) {
			t.Errorf("%s: error = %q, want prefix %q and the host hint", name, err, test.want)
		}
	}
	permission := &fs.PathError{Op: "open", Path: filepath.Join(dir, ConfigName), Err: syscall.EACCES}
	if err := ReadOnlyUpdateError(permission); err.Error() != permission.Error() ||
		strings.Contains(err.Error(), "on the host") {
		t.Errorf("permission error = %v, want it unchanged", err)
	}
}
