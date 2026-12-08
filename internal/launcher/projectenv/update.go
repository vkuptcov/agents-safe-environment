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
	"syscall"

	"github.com/BurntSushi/toml"
)

// hostPortsHeader matches a [host_ports] table header line, optionally followed by a comment.
var hostPortsHeader = regexp.MustCompile(`(?m)^[ \t]*\[[ \t]*host_ports[ \t]*\][ \t]*(?:#[^\r\n]*)?\r?$`)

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
// content lacks one. With no mounts the content is returned unchanged.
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
// every existing line. It fails when no line is such a header, as with an inline host_ports value.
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
		return nil, errors.New("config.toml has no [host_ports] header line")
	}
	var lines bytes.Buffer
	for _, port := range ports {
		lines.WriteString(port.Name + " = " + strconv.Itoa(port.Port) + "\n")
	}
	var result bytes.Buffer
	result.Write(content[:header[1]])
	result.WriteByte('\n')
	result.Write(lines.Bytes())
	if rest := content[header[1]:]; len(rest) > 0 {
		result.Write(bytes.TrimPrefix(rest, []byte("\n")))
	}
	return result.Bytes(), nil
}

// AppendHostPortsSection appends a complete [host_ports] table, sorted by name, after a blank line. Existing
// bytes stay an exact prefix, apart from a trailing newline added when content lacks one.
func AppendHostPortsSection(content []byte, section map[string]int) ([]byte, error) {
	var block bytes.Buffer
	if err := EncodeHostPorts(maps.Clone(section), &block); err != nil {
		return nil, err
	}
	return appendBlock(content, block.Bytes()), nil
}

// appendBlock joins content and block with a blank line, completing a missing final newline first.
func appendBlock(content []byte, block []byte) []byte {
	result := make([]byte, 0, len(content)+len(block)+2)
	result = append(result, content...)
	if len(result) > 0 {
		if result[len(result)-1] != '\n' {
			result = append(result, '\n')
		}
		result = append(result, '\n')
	}
	return append(result, block...)
}

// WriteLocalConfig replaces config.toml with content atomically: it writes a temporary file in the same
// directory with the given mode, then renames it over the original. A symlink or non-regular config.toml is
// refused. A read-only or unwritable directory yields an error that names the host command.
func WriteLocalConfig(projectRoot string, content []byte, mode fs.FileMode) error {
	path, exists, err := locateConfigFile(projectRoot, ConfigName)
	if err != nil {
		return err
	}
	if !exists {
		return missingLocalConfig(projectRoot)
	}
	if err := replaceFile(path, content, mode); err != nil {
		if errors.Is(err, syscall.EROFS) || errors.Is(err, fs.ErrPermission) {
			return fmt.Errorf("cannot update %s/%s: %w; run \"agents-safe init --update\" on the host",
				Directory, ConfigName, err)
		}
		return fmt.Errorf("update project launcher config %q: %w", path, err)
	}
	return nil
}

func replaceFile(path string, content []byte, mode fs.FileMode) (err error) {
	temp, err := os.CreateTemp(filepath.Dir(path), "."+ConfigName+".tmp-*")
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

func missingLocalConfig(projectRoot string) error {
	return fmt.Errorf("project launcher config %q does not exist", filepath.Join(projectRoot, Directory, ConfigName))
}
