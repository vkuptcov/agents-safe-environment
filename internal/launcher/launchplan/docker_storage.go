package launchplan

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// DockerDataRoot is the nested daemon's data directory. The launcher mounts persistent storage here and
// recognizes an existing session's storage by the same target, so both must name one path.
const DockerDataRoot = "/var/lib/docker"

// DockerStorageFormat versions the nested daemon's data-root layout and suffixes every volume name, so a new format
// starts on fresh volumes while older images keep theirs. Unsuffixed volumes are format 1 (containerd image store).
const DockerStorageFormat = 2

// DockerStorage is the resolved nested Docker storage selection for one launch. It is immutable for the
// lifetime of a container: creation mounts Volume, and a saved container keeps its creation-time mount.
type DockerStorage struct {
	Mode   projectenv.DockerStorageMode
	Volume string
	// ProjectRoot is the canonical owner path for volume labels. Shared volumes have no owner.
	ProjectRoot string
}

// resolveDockerStorage hashes the full owner path and host UID because the readable name part is normalized and
// truncated. Worktree volumes get their own prefix because the primary checkout is itself a worktree.
func resolveDockerStorage(
	project gitproject.Project,
	mode projectenv.DockerStorageMode,
	hostUID int,
) (DockerStorage, error) {
	prefix := "agents-safe-docker-"
	suffix := "-v" + strconv.Itoa(DockerStorageFormat)
	storage := DockerStorage{Mode: mode}
	switch mode {
	case projectenv.DockerStorageShared:
		storage.Volume = prefix + "shared" + suffix
		return storage, nil
	case projectenv.DockerStorageWorktree:
		storage.ProjectRoot = project.WorktreeRoot
		prefix += "worktree-"
	case projectenv.DockerStorageProject:
		storage.ProjectRoot = project.PrimaryRoot
	default:
		return DockerStorage{}, fmt.Errorf("unsupported nested Docker storage scope %q", mode)
	}
	readable := namePart(filepath.Base(storage.ProjectRoot), 15)
	digest := sha256.Sum256([]byte(strconv.Itoa(hostUID) + "\x00" + storage.ProjectRoot))
	storage.Volume = prefix + readable + "-" + hex.EncodeToString(digest[:6]) + suffix
	return storage, nil
}

// namePart normalizes a directory name for use in a Docker resource name.
func namePart(value string, limit int) string {
	var part strings.Builder
	for _, character := range strings.ToLower(value) {
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' {
			part.WriteRune(character)
		} else {
			part.WriteByte('-')
		}
		if part.Len() == limit {
			break
		}
	}
	result := strings.Trim(part.String(), "-")
	if result == "" {
		return "unnamed"
	}
	return result
}
