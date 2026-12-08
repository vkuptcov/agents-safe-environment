// Package ompconfig is the only code that reads OMP's own configuration files: dotenv files, config.yml, and
// models.yml.
package ompconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

var dotEnvKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ReadDotEnv parses a dotenv file. A missing file yields an empty map. Multi-line values are not supported:
// every line is read on its own. When a key repeats, the last line wins.
func ReadDotEnv(path string) (map[string]string, error) {
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, value, found := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !found || !dotEnvKey.MatchString(key) {
			continue
		}
		values[key] = parseDotEnvValue(strings.TrimSpace(value))
	}
	return values, nil
}

// parseDotEnvValue unwraps a quoted value, ignoring a trailing comment after the closing quote; an unquoted
// value ends at the first " #".
func parseDotEnvValue(value string) string {
	if value != "" && strings.ContainsRune("\"'`", rune(value[0])) {
		if end := strings.IndexByte(value[1:], value[0]); end >= 0 {
			rest := strings.TrimSpace(value[end+2:])
			if rest == "" || strings.HasPrefix(rest, "#") {
				return value[1 : end+1]
			}
		}
	}
	if index := strings.Index(value, " #"); index >= 0 {
		value = value[:index]
	}
	return strings.TrimSpace(value)
}
