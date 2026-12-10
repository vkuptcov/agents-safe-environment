package launcher

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

const (
	projectKeyHexLength = 24
	nameSuffixLength    = 3
)

// ProjectKey returns the stable project-and-user key for an already-validated
// host identity and canonical project root.
func ProjectKey(hostUID int, projectRoot string) string {
	digest := sha256.Sum256([]byte(strconv.Itoa(hostUID) + "\x00" + projectRoot))
	return hex.EncodeToString(digest[:])[:projectKeyHexLength]
}

// newSessionName appends three characters of the project key to the readable prefix: the first three for the
// preferred name, then consecutive chunks after a collision with another worktree's container.
func newSessionName(prefix, projectKey string, candidate int) string {
	start := candidate * nameSuffixLength
	return prefix + projectKey[start:start+nameSuffixLength]
}
