package projectenv

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"
)

// hostPortsHeader matches a [host_ports] table header line, with a bare or quoted key and optionally followed by
// a comment.
var hostPortsHeader = regexp.MustCompile(
	`(?m)^[ \t]*\[[ \t]*(?:host_ports|"host_ports"|'host_ports')[ \t]*\][ \t]*(?:#[^\r\n]*)?\r?$`)

// initIndent is the key indentation init's encoder writes inside a table.
const initIndent = "  "

// ErrNoHostPortsHeader reports that config.toml defines host_ports without a [host_ports] header line, for
// example as an inline table or dotted keys, so lines cannot be inserted into it.
var ErrNoHostPortsHeader = errors.New("config.toml defines host_ports without a [host_ports] header line")

// ReadLocalConfig returns the content and permission bits of config.toml. It applies the loading rule: a missing
// file is an error here, and a symlink or any non-regular entry is refused.
func ReadLocalConfig(projectRoot string) ([]byte, fs.FileMode, error) {
	path, exists, err := locateConfigFile(projectRoot, ConfigName)
	if err != nil {
		return nil, 0, err
	}
	if !exists {
		return nil, 0, missingLocalConfig(projectRoot)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, fmt.Errorf("inspect project launcher config %q: %w", path, err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, fmt.Errorf("read project launcher config %q: %w", path, err)
	}
	return content, info.Mode().Perm(), nil
}

// AppendMounts appends one [[common.mounts]] block per mount, in the shape init writes, after a blank line. No
// [common] header is written: the file may already have one, and a second would redefine the table. Existing
// bytes stay an exact prefix of the result; the only change at their end is a trailing newline added when
// content lacks one. New lines end as the file's first line does. With no mounts the content is returned unchanged.
func AppendMounts(content []byte, mounts []MountConfig) ([]byte, error) {
	if len(mounts) == 0 {
		return content, nil
	}
	for index, mount := range mounts {
		if err := validateMount(index, mount); err != nil {
			return nil, err
		}
	}
	var blocks bytes.Buffer
	if err := toml.NewEncoder(&blocks).Encode(struct {
		Common struct {
			Mounts []MountConfig `toml:"mounts"`
		} `toml:"common"`
	}{Common: struct {
		Mounts []MountConfig `toml:"mounts"`
	}{mounts}}); err != nil {
		return nil, fmt.Errorf("encode mount blocks: %w", err)
	}
	return appendBlock(content, bytes.TrimPrefix(blocks.Bytes(), []byte("[common]\n\n"))), nil
}

// InsertHostPorts inserts one "name = port" line per port directly after the [host_ports] header line, keeping
// every existing line. The new lines copy the indentation of the table's first key, or init's when the table has
// none, and end as the file's first line does. It fails with ErrNoHostPortsHeader when no line is such a header, as
// with an inline or dotted host_ports value.
func InsertHostPorts(content []byte, ports []HostPort) ([]byte, error) {
	section := make(map[string]int, len(ports))
	for _, port := range ports {
		section[port.Name] = port.Port
	}
	if err := validateHostPorts(section); err != nil {
		return nil, err
	}
	header := hostPortsHeader.FindIndex(content)
	if header == nil {
		return nil, ErrNoHostPortsHeader
	}
	eol := lineEnding(content)
	// The header line keeps its own terminator; a header on the last line without one gets a new one.
	end := header[1]
	if end < len(content) && content[end] == '\n' {
		end++
	}
	var result bytes.Buffer
	result.Write(content[:end])
	if end == header[1] {
		result.WriteString(eol)
	}
	indent := tableKeyIndent(content[end:])
	for _, port := range ports {
		result.WriteString(indent + port.Name + " = " + strconv.Itoa(port.Port) + eol)
	}
	result.Write(content[end:])
	return result.Bytes(), nil
}

// tableKeyIndent returns the leading whitespace of the first key line in table, the text after a table header, or
// init's indentation when the table has no key before the next header.
func tableKeyIndent(table []byte) string {
	for len(table) > 0 {
		var line []byte
		line, table, _ = bytes.Cut(table, []byte("\n"))
		text := bytes.TrimSpace(line)
		switch {
		case len(text) == 0 || text[0] == '#':
			continue
		case text[0] == '[':
			return initIndent
		default:
			return string(line[:len(line)-len(bytes.TrimLeft(line, " \t"))])
		}
	}
	return initIndent
}

// lineEnding is the terminator new lines take: CRLF when the file's first line ends in CRLF, else LF.
func lineEnding(content []byte) string {
	if index := bytes.IndexByte(content, '\n'); index > 0 && content[index-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// AppendHostPortsSection appends a complete [host_ports] table, sorted by name and in the shape init writes, after a
// blank line. Existing bytes stay an exact prefix, apart from a trailing newline added when content lacks one.
func AppendHostPortsSection(content []byte, section map[string]int) ([]byte, error) {
	var block bytes.Buffer
	if err := EncodeHostPorts(maps.Clone(section), &block); err != nil {
		return nil, err
	}
	return appendBlock(content, block.Bytes()), nil
}

// appendBlock joins content and block with a blank line, completing a missing final newline first. The block is
// encoded with LF line ends; in a file whose first line ends in CRLF every new line ends in CRLF instead.
func appendBlock(content []byte, block []byte) []byte {
	eol := lineEnding(content)
	if eol != "\n" {
		block = bytes.ReplaceAll(block, []byte("\n"), []byte(eol))
	}
	result := make([]byte, 0, len(content)+len(block)+2*len(eol))
	result = append(result, content...)
	if len(result) > 0 {
		if result[len(result)-1] != '\n' {
			result = append(result, eol...)
		}
		result = append(result, eol...)
	}
	return append(result, block...)
}

// WriteLocalConfig replaces config.toml with content atomically: it writes a temporary file in the same
// directory with the given mode, then renames it over the original. A symlink or non-regular config.toml is
// refused. A failed write is reported as "cannot update .agents-safe/config.toml: <cause>".
func WriteLocalConfig(projectRoot string, content []byte, mode fs.FileMode) error {
	path, exists, err := locateConfigFile(projectRoot, ConfigName)
	if err != nil {
		return err
	}
	if !exists {
		return missingLocalConfig(projectRoot)
	}
	if err := replaceFile(path, content, mode); err != nil {
		return fmt.Errorf("cannot update %s/%s: %w", Directory, ConfigName, err)
	}
	return nil
}

// CheckNotReadOnly reports a worktree whose .agents-safe directory is on a read-only file system, as in a session,
// as an *fs.PathError for the directory, so that this is found before any other check. Other access problems are
// left to the write that meets them.
func CheckNotReadOnly(projectRoot string) error {
	dir := filepath.Join(projectRoot, Directory)
	if err := syscall.Access(dir, 2); errors.Is(err, syscall.EROFS) { // 2 is W_OK.
		return &fs.PathError{Op: "access", Path: dir, Err: err}
	}
	return nil
}

// ReadOnlyUpdateError translates a write that failed on a read-only file system, which is how a session sees the
// worktree's .agents-safe, into an error that names the file and says to run the update on the host. Any other
// error, a permission problem on the host included, is returned unchanged: it is the host's own to fix.
func ReadOnlyUpdateError(err error) error {
	if !errors.Is(err, syscall.EROFS) {
		return err
	}
	cause, path := err, ""
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	switch {
	case errors.As(err, &linkErr):
		cause, path = linkErr, linkErr.New
	case errors.As(err, &pathErr):
		cause, path = pathErr, pathErr.Path
	}
	return fmt.Errorf("cannot update %s: %w; run \"agents-safe init --update\" on the host", updatedFile(path), cause)
}

// updatedFile names the file a failed write was for, relative to the worktree root. The temporary file of an atomic
// replacement stands for config.toml, and so does an unknown path.
func updatedFile(path string) string {
	name := filepath.Base(path)
	switch {
	case path == "" || strings.HasPrefix(name, configTempPrefix):
		name = ConfigName
	case name == Directory:
		return Directory
	}
	return Directory + "/" + name
}

func replaceFile(path string, content []byte, mode fs.FileMode) (err error) {
	temp, err := os.CreateTemp(filepath.Dir(path), configTempPrefix+"*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = temp.Close()
			_ = os.Remove(temp.Name())
		}
	}()
	if err = temp.Chmod(mode); err != nil {
		return err
	}
	if _, err = temp.Write(content); err != nil {
		return err
	}
	if err = temp.Sync(); err != nil {
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// configTempPrefix starts the name of the temporary file an atomic config.toml replacement writes.
const configTempPrefix = "." + ConfigName + ".tmp-"

func missingLocalConfig(projectRoot string) error {
	return fmt.Errorf("project launcher config %q does not exist", filepath.Join(projectRoot, Directory, ConfigName))
}
