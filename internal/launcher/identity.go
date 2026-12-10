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

// newSessionName appends the first three characters of the project key to the readable prefix.
func newSessionName(prefix, projectKey string) string {
	return prefix + projectKey[:nameSuffixLength]
}
