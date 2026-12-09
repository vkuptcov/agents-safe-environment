package ompconfig

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// CredentialWarning explains the keyring-sealed credential limitation of a session.
const CredentialWarning = "credentials that OMP sealed in the OS keyring are not readable in the session; " +
	"set auth.encrypt: false in ~/.omp/agent/config.yml and start host OMP once"

const authEncryptEnv = "OMP_AUTH_ENCRYPT"

// AuthEncryptDisabled reports whether OMP is configured with auth.encrypt: false, by OMP's own rule:
// OMP_AUTH_ENCRYPT from the process environment, then from <agentDir>/.env, wins; otherwise the config file.
// Any failure to read or parse means "not disabled".
func AuthEncryptDisabled(agentDir string, lookupEnv func(string) (string, bool)) bool {
	if value, found := lookupEnv(authEncryptEnv); found && value != "" {
		return !isTruthyFlag(value)
	}
	if dotEnv, err := ReadDotEnv(filepath.Join(agentDir, ".env")); err == nil && dotEnv[authEncryptEnv] != "" {
		return !isTruthyFlag(dotEnv[authEncryptEnv])
	}
	config := readConfig(agentDir)
	encrypt, isBool := readDottedValue(config, "auth.encrypt").(bool)
	return isBool && !encrypt
}

// isTruthyFlag mirrors OMP's parseFlag table; every other non-empty value, "True" and "off" included, is false.
func isTruthyFlag(value string) bool {
	switch value {
	case "1", "y", "Y", "true", "TRUE", "yes", "YES", "on", "ON":
		return true
	}
	return false
}

// readConfig loads config.yml, or config.yaml only when config.yml does not exist.
func readConfig(agentDir string) map[string]any {
	content, err := os.ReadFile(filepath.Join(agentDir, "config.yml"))
	if errors.Is(err, fs.ErrNotExist) {
		content, err = os.ReadFile(filepath.Join(agentDir, "config.yaml"))
	}
	if err != nil {
		return nil
	}
	var config map[string]any
	if yaml.Unmarshal(content, &config) != nil {
		return nil
	}
	return config
}

// readDottedValue mirrors OMP's lookup: the nested path first, and the flat literal-dot key at the top level
// when a segment of the nested path is missing.
func readDottedValue(record map[string]any, dottedKey string) any {
	var current any = record
	for _, segment := range strings.Split(dottedKey, ".") {
		table, isTable := current.(map[string]any)
		if !isTable {
			return record[dottedKey]
		}
		next, found := table[segment]
		if !found {
			return record[dottedKey]
		}
		current = next
	}
	return current
}
