package launcher

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

const (
	projectKeyHexLength = 24
	nameSuffixLength    = 3
)

// ProjectKey returns the stable project-and-user key for an already-validated
// host identity and canonical project root.
func ProjectKey(hostUID int, projectRoot string) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte(strconv.Itoa(hostUID)))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(projectRoot))
	return hex.EncodeToString(hash.Sum(nil))[:projectKeyHexLength]
}

// newSessionName appends a random suffix to the plan's readable prefix. A suffix that collides with an
// existing container is resolved by the create loop, which draws a new one.
func newSessionName(prefix string) string {
	return prefix + strings.ToLower(rand.Text()[:nameSuffixLength])
}
