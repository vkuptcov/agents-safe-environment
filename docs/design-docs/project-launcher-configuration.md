# Project Launcher Configuration

Status: Implemented

Scope:

- the generated `.agents-safe/config.toml` schema;
- the tracked, portable `.agents-safe/common.toml` layer;
- project-config and CLI precedence for `codex-safe`, `claude-safe`, `cline-safe`, `omp-safe`, and `agents-safe`;
- `.agents-safe/.gitignore` creation.

Image builds remain owned by [Project-Specific Agent Environments](project-environments.md). Mount topology and
container reuse remain owned by [Safe Environment](agents-safe.md); product command/state policy is split between that
document and [Safe Claude Code Integration](claude-safe.md).

## Purpose and Intent

### Proposal

`agents-safe init` writes two typed project config files: a tracked `common.toml` with the portable launcher settings
shared by every worktree and clone, and an ignored `config.toml` with the host-specific mount and cache snapshot.
Later invocations read both files, `config.toml` over `common.toml`, apply only explicitly supplied CLI overrides,
validate the result, and launch with the resolved values.

This gives the user two things immediately:

- visibility: the project file shows the image, mount plan, host-forwarding choice, and launcher-specific arguments;
- persistence: editing a value once replaces the need to pass the same flag on every invocation;
- sharing: a value committed in `common.toml` applies to every worktree of the project without re-initialization.

Parameters have three lifecycle classes:

| Class | Parameters | Running-container behavior |
| --- | --- | --- |
| Creation-time | image, mounts, host MCP, dependency caches | Must match; a mismatch fails without replacement. |
| Command-time | Codex, Claude Code, and generic argv; managed Go and uv cache routing | Applied through `docker exec`. |
| Adoption-time | invocation-only `--force-exec` | May accept the active container's existing creation contract. |

`--project` is a bootstrap parameter: it selects the worktree and deterministic container identity before config
resolution begins.

### Default Values

| Area | Default | Meaning |
| --- | --- | --- |
| Bootstrap | `--project .` | Discover the Git worktree from the current directory. |
| Common | `image = "agents-safe-mvp:local"` | Base or direct session image. |
| Common | `no_host_ports = false` | Forward eligible host MCP servers and host ports. |
| Common | `use_host_python_venv = false` | Mask discovered project-local Python virtual environments. |
| Common | `docker_storage = "branch"` | Nested Docker named-volume scope: `branch`, `project`, or `shared`. |
| Common | `keep_container = false` | Remove the session container after idle shutdown; `true` keeps and restarts it. |
| Common | resolved logical mount snapshot | Complete project/Git topology and available host integrations. |
| Codex | `arguments = ['--sandbox', 'danger-full-access']` | Use the Sysbox container as the sandbox boundary. |
| Claude | `arguments = ['--permission-mode', 'auto']` | Delegate permission decisions to Claude Code's automatic mode. |
| Cline | `arguments = []` | Run Cline as is. |
| OMP | `arguments = []` | Run OMP as is; its default approval mode is already `yolo`. |
| Agents | no default argv | Require a command on every `agents-safe` invocation. |
| Host ports | no section: `ollama = 11434` | Forward host Ollama; see [the design](host-port-forwarding.md). |

### Resolution Order

```mermaid
flowchart TD
    Project["1. Resolve --project<br/>and discover the worktree"]
    Defaults["2. Build typed defaults<br/>for this project and host"]
    Common["3a. Overlay common.toml<br/>portable keys only"]
    File{"3b. config.toml exists?"}
    Overlay["Overlay config.toml<br/>mounts replace the whole list"]
    Flags["4. Apply explicitly supplied<br/>launcher flags"]
    Validate["5. Validate and classify<br/>the resolved parameters"]
    Normalize["6. Normalize logical roles<br/>to physical mounts"]
    Running{"7. Container running?"}
    Compatible{"Creation-time<br/>parameters match?"}
    Force{"--force-exec?"}
    Reject["Fail closed<br/>finish the active session first"]
    Create["Create container with<br/>creation-time parameters"]
    Command["8. Apply command-time parameters<br/>through docker exec"]

    Project --> Defaults --> Common --> File
    File -->|yes| Overlay --> Flags
    File -->|no| Flags
    Flags --> Validate --> Normalize --> Running
    Running -->|no| Create --> Command
    Running -->|yes| Compatible
    Compatible -->|yes| Command
    Compatible -->|no| Force
    Force -->|yes| Command
    Force -->|no| Reject
```

`--project` is the only bootstrap option: it must be resolved before the project config can be found. At the CLI
layer, an omitted flag changes nothing; only a flag explicitly present in argv overrides the file.

`--force-exec` is not a project-config override. It is an invocation-only adoption decision made after resolution and
fingerprinting: the current plan is still computed for diagnostics, but the owned, protocol-compatible active
container's creation-time resources remain in effect. The ordinary exec request is still built from the current
resolved plan; the override does not reconstruct command-time values from container inspection.

Host paths are resolved once per invocation. The canonical home used to build mount targets is carried through the
resolved CLI configuration into lazy launcher construction, so container environment and exec requests use the same
snapshot without repeating Git-config discovery.

### Worked Example

For this repository, `agents-safe init` generates the tracked `common.toml`:

```toml
[common]
docker_storage = "branch"
image = "agents-safe-mvp:local"
no_host_ports = false
use_host_python_venv = false
keep_container = false

[codex]
arguments = ["--sandbox", "danger-full-access"]

[claude]
arguments = ["--permission-mode", "auto"]

[cline]
arguments = []

[omp]
arguments = []

[agents]
```

and the ignored `config.toml`, which contains only host-specific lists:

```toml
[[common.mounts]]
role = "host_git_config"
source = "/home/alex/.gitconfig"
target = "/home/alex/.gitconfig"
read_only = true
comment = "Optional: expose host Git identity and includes read-only."

[[common.mounts]]
role = "primary_checkout"
source = "/home/alex/sources/agents-safe-environment"
target = "/home/alex/sources/agents-safe-environment"
read_only = true
comment = "Required: expose the primary checkout for Git topology."

[[common.mounts]]
role = "common_git_dir"
source = "/home/alex/sources/agents-safe-environment/.git"
target = "/home/alex/sources/agents-safe-environment/.git"
read_only = false
comment = "Required: keep shared Git metadata writable."

[[common.mounts]]
role = "worktree"
source = "/home/alex/sources/agents-safe-environment-init-command-support"
target = "/home/alex/sources/agents-safe-environment-init-command-support"
read_only = false
comment = "Required: expose the selected worktree writable."

[[common.mounts]]
role = "codex_home"
source = "/home/alex/.codex"
target = "/home/alex/.codex"
read_only = false
comment = "Optional: persist host Codex state."

[[common.mounts]]
role = "claude_home"
source = "/home/alex/.claude"
target = "/home/alex/.claude"
read_only = false
comment = "Optional: persist host Claude Code state."

[[common.mounts]]
role = "claude_config"
source = "/home/alex/.claude.json"
target = "/home/alex/.claude.json"
read_only = false
comment = "Optional: persist host Claude Code global configuration."

[[common.mounts]]
role = "personal_skills"
source = "/home/alex/.agents/skills"
target = "/home/alex/.agents/skills"
read_only = true
comment = "Optional: expose personal skills read-only."

[[common.mounts]]
role = "host_mcp_channel"
source = "runtime://host-mcp-channel"
target = "/run/agents-safe-host-mcp"
read_only = false
comment = "Optional: forward eligible host MCP endpoints."
```

Detected dependency caches are appended to `config.toml` as `[[common.dependency_caches]]` entries.

### Success Criteria

- The first screen explains what is configured and the exact application order.
- The generated file always contains the three required project/Git roles; Docker also receives the non-configurable
  derived registry guard, the read-only `.agents-safe` mount, and, for a linked checkout, its active-GitDir override.
- Project values persist until the user edits the file; explicit CLI values affect one invocation.
- A committed `common.toml` value applies to every worktree that has no differing `config.toml` value.
- Removing a required mount fails before Docker access; removing a degradable mount starts with an explicit warning.
- A running container is reused only when all creation-time parameters match, unless that invocation explicitly uses
  `--force-exec`.
- Invalid or stale paths fail before Docker creation.
- An explicit Codex sandbox choice is never overridden by configured defaults.
- An explicit Claude permission mode is never overridden by configured defaults.

### Tradeoff

The file is an explicit host-specific snapshot. This makes the effective project settings inspectable and editable,
but a host-path change requires the user to update the file rather than silently accepting newly discovered state.

## Contract

### 1. Generated Files

`agents-safe init [--project PATH]` creates missing files without overwriting user content:

```text
<worktree>/.agents-safe/Dockerfile.sample
<worktree>/.agents-safe/common.toml
<worktree>/.agents-safe/config.toml
<worktree>/.agents-safe/.gitignore
```

`Dockerfile.sample` is an embedded text resource. `common.toml` is the TOML serialization of the portable typed
defaults: every `[common]` scalar plus the `[codex]`, `[claude]`, `[cline]`, `[omp]`, and `[agents]` sections.
It never contains `[host_ports]`. `config.toml` is the TOML serialization of the host-specific lists:
`common.mounts`, the discovered `common.dependency_caches`, and `common.tmpfs_mounts` when set, plus, when init finds
loopback ports in host OMP configuration, a `[host_ports]` section; init never writes portable keys into it, so a new
worktree cannot shadow the shared values by default. Each file is created only when missing; an
existing `common.toml` (for example one checked out from Git) is never rewritten. The two files are handled
independently: a missing `common.toml` in an already initialized worktree is created from the portable defaults
without cache discovery. Cache discovery runs only when `config.toml` itself is missing, while OMP port discovery
also runs when it exists: init then loads the layered configuration, reads the MCP and OMP files, and reports
available updates without rewriting the file; `agents-safe init --update` applies them (section 7). See
[Safe OMP Integration](omp-safe.md#6-omp-ports-in-agents-safe-init). Init reports each created file separately.
Initialization reads project and host filesystem state but does not contact Docker or start a container.

`.agents-safe/.gitignore` contains:

```gitignore
*
!.gitignore
!Dockerfile
!common.toml
```

The worktree-root `.gitignore` is not modified. Only `.agents-safe/.gitignore`, `common.toml`, and an activated
`Dockerfile` are trackable by default. An existing `.agents-safe/.gitignore` is not rewritten; projects initialized
before `common.toml` existed add the `!common.toml` line manually.

### 2. Typed Schema

```go
type ProjectConfig struct {
	Common CommonConfig  `toml:"common"`
	Codex  ProductConfig `toml:"codex"`
	Claude ProductConfig `toml:"claude"`
	Cline  ProductConfig `toml:"cline"`
	OMP    ProductConfig `toml:"omp"`
	Agents AgentsConfig  `toml:"agents"`
	// HostPorts maps a name to a host loopback port. A nil map means no layer had the section.
	HostPorts map[string]int `toml:"host_ports"`
}

type CommonConfig struct {
	DockerStorage DockerStorageMode `toml:"docker_storage"`
	Image         string            `toml:"image"`
	NoHostPorts   bool              `toml:"no_host_ports"`
	Mounts        []MountConfig     `toml:"mounts"`
}

// ProductConfig is the shape of every product section.
type ProductConfig struct {
	Arguments []string `toml:"arguments"`
}

// AgentsConfig is an empty reserved section.
type AgentsConfig struct{}

type MountRole string

type MountConfig struct {
	Role     MountRole `toml:"role"`
	Source   string    `toml:"source"`
	Target   string    `toml:"target"`
	ReadOnly bool      `toml:"read_only"`
	Comment  string    `toml:"comment"`
}
```

`CommonConfig` applies to all launchers. Each `ProductConfig` section contains its product's default argv.
`AgentsConfig` is an empty reserved section until `agents-safe` has launcher-specific defaults. `MountRole` gives role
constants and downstream launch-plan APIs one shared domain type. `MountConfig.Comment` is serialized documentation and
does not affect Docker arguments.

`[host_ports]` is a table of `name = port` entries, valid in `common.toml` and in `config.toml`:

```toml
[host_ports]
ollama = 11434
stratallm = 4000
```

- Absent section: with no section in either file, the built-in set is `ollama = 11434`.
- Layering: a section in `config.toml` replaces the section of `common.toml` completely. Entries are not merged by
  name, and a present section replaces the built-in set.
- Generated files: `agents-safe init` writes the section into a new `config.toml` only, from the ports it finds in
  host OMP configuration; it never writes `common.toml`. Plain init never rewrites an existing `config.toml`;
  `agents-safe init --update` adds entries to it (section 7).
- Validation: names use lowercase letters, digits, and `_`; ports run from 1 to 65535; two names for one port fail.
- Fingerprint: the ports are not a fingerprint input. A launch adds a changed list to a live session; see
  [Growing the Forwarded Set](host-port-growth.md).

`common.no_host_ports` turns off every host forward, MCP servers and ports alike. `common.no_host_mcp` remains
accepted in either file as a silent alias; a file that sets both keys fails validation. Forwarding, the built-in
port, and the switch are owned by [Host Port Forwarding](host-port-forwarding.md).

The implemented Go and uv cache contract of [Host-Backed Dependency Caches](host-backed-dependency-caches.md) extends
`CommonConfig` and increments the creation-time fingerprint schema to version 2:

```go
type CommonConfig struct {
	PortableCommonConfig // may appear in common.toml
	HostCommonConfig     // host paths; config.toml only
}

type PortableCommonConfig struct {
	DockerStorage     DockerStorageMode `toml:"docker_storage"`
	Image             string            `toml:"image"`
	NoHostPorts       bool              `toml:"no_host_ports"`
	UseHostPythonVenv bool              `toml:"use_host_python_venv"`
	KeepContainer     bool              `toml:"keep_container"`
}

type HostCommonConfig struct {
	Mounts           []MountConfig           `toml:"mounts"`
	TmpfsMounts      []TmpfsMountConfig      `toml:"tmpfs_mounts,omitempty"`
	DependencyCaches []DependencyCacheConfig `toml:"dependency_caches"`
}

type TmpfsMountConfig struct {
	Target  string `toml:"target"`
	Mode    string `toml:"mode"`
	Comment string `toml:"comment"`
}
```

`dependency_caches` is creation-time configuration. Its host-side resolvers, kind-derived sharing policies,
path-preserving targets, managed container routing, and validation policy remain owned by the cache design; this
document owns its typed schema, overlay behavior, and participation in container reuse. `go_build`, `go_modules`, and
`uv` are implemented; the field is part of the version 2 fingerprint. Maven and Gradle are deferred.

`tmpfs_mounts` is an optional explicit base for the Python-environment isolation plan and is empty by default; the
generated config preconfigures no venv target. Targets must be canonical absolute paths strictly inside the selected
worktree and cannot contain Docker's `--tmpfs` option delimiter (`:`); modes are three- or four-digit octal strings.
Duplicate and overlapping targets fail before Docker access. Each configured target must exist as a directory when
privileged container bootstrap reapplies the mask; otherwise startup fails closed. The proactive root `.venv`
reservation below is the only target the launcher may materialize. Comments are serialized documentation and do not
affect creation.

`docker_storage` is the typed `DockerStorageMode`; it defaults to `"branch"` and accepts only `"branch"`,
`"project"`, and `"shared"`, validated against the single `DockerStorageModeOrder` vocabulary. Explicit
`--docker-storage MODE` overrides TOML for all three public launchers; omitted config retains the default.
`agents-safe init` writes this default explicitly. Empty and unknown values fail configuration validation before
Docker access. The selection is resolved dynamically on launch, so changing branch affects branch storage even
when the config file is unchanged. Both scope and volume name are creation-time fingerprint inputs in schema 8.
See [Inner Docker contract](agents-safe.md#6-inner-docker-contract) for names, persistence, and concurrency risks.

`keep_container` defaults to `false` and selects whether the session container is created with Docker's `--rm`. It
is creation-only and excluded from the fingerprint: an existing container's persistence is read from its own Docker
state, so toggling the value never makes an otherwise matching container unusable. The explicit `--keep-container`
flag overrides the file for one launch. The restart contract is owned by
[Safe environment](agents-safe.md#persistent-session-containers).

`use_host_python_venv` is a creation-time policy and defaults to `false`. After TOML and explicit CLI overrides are
applied, the safe default first checks regular root Python-project markers. A match reserves `<worktree>/.venv` with
mode `1777`, even before `pyvenv.cfg` exists. The stable marker set is `pyproject.toml`, `setup.py`, `setup.cfg`,
`requirements.txt`, `Pipfile`, `uv.lock`, `poetry.lock`, `pdm.lock`, `tox.ini`, `pytest.ini`, and `.python-version`;
symlinks, directories, and nested markers do not trigger proactive reservation.

The launcher then scans the selected worktree for existing directories containing a regular `pyvenv.cfg`, appends new
targets with mode `1777`, and removes exact duplicates. Discovery does not follow symlinks, skips Git metadata, stops
descending after finding an environment, and fails closed on unreadable or non-regular markers. Every resolved target
receives a session-local `tmpfs` after the worktree bind.

If the proactive root target is absent, resolution records one-time materialization intent without changing the host.
Only a cold-create path creates the empty host directory, after active-session reuse has been ruled out. The transient
intent is not sent to the container and is not fingerprinted; the target and mode already describe the immutable
session contract. A later launcher sees the directory, resolves the same target/mode pair, and reuses the session.

`use_host_python_venv = true` skips configured targets, proactive reservation, and discovery, so the image sees project
virtual environments exactly as the host does. `--use-host-python-venv` and `--use-host-python-venv=false` explicitly
override the file for one invocation. Reusable Python downloads remain a separate uv-cache concern.

### 3. File Layering

The base is the complete default `ProjectConfig`, or the config-less generator output when `config.toml` is absent.
That output is what `agents-safe init` would write, OMP host ports included: a launch without `config.toml` runs OMP
port discovery ([Safe OMP Integration](omp-safe.md#6-omp-ports-in-agents-safe-init)) and forwards the ports it finds
with the built-in port, as it forwards product MCP endpoints. A `common.toml` `[host_ports]` section still replaces
the generated one; a port that leaves out is reported as a configuration gap (section 7). A config-less launch given
`--no-host-ports` skips the discovery and reads no OMP file.
Only local `config.toml` presence selects the base: a worktree with just `common.toml` still uses the generator and
keeps its auto-discovered dependency caches, while an existing `config.toml` suppresses discovery even when it omits
`dependency_caches`.
Two optional files overlay it in fixed order, each with the same presence-aware decoder:

1. `.agents-safe/common.toml` — tracked, portable layer;
2. `.agents-safe/config.toml` — ignored, host-specific layer.

Both files must be regular, non-symlink files, reject unknown keys and keys not spelled in the schema's lowercase
form (the TOML decoder otherwise matches names case-insensitively, which would let `[[Common.Mounts]]` slip past
the rule below and hide overrides from the warnings), and are validated after their overlay; errors name the file. `common.toml` accepts every key except the path-bearing `common.mounts`, `common.tmpfs_mounts`, and
`common.dependency_caches`, which fail with an error pointing to `config.toml`. The embedded `HostCommonConfig` half
of `CommonConfig` is the single source of that rule and of the host-specific lists of the `config.toml` shape `init`
writes; the optional `[host_ports]` table is written beside them from the discovered proposal. `config.toml`
accepts every key and may override any value set by `common.toml`.

When `config.toml` sets a key to a value different from the one `common.toml` sets, the launcher emits one warning per
key on `stderr`, in the same pre-Docker diagnostic phase as mount-role warnings. The warnings are part of the
resolved config and are emitted on every launch path, not only config-less ones:

```text
<binary>: warning: config.toml overrides common.toml for "common.keep_container"
```

Warnings are sorted by key. Identical duplicate values and keys present in only one file produce no warning. The
warning compares decoded values generically for every key, never TOML bytes, and does not affect the creation-time fingerprint: only the resolved config is
fingerprinted, so the schema version is unchanged.

Within each overlay:

- omitted scalar or section: retain the value from the lower layer;
- present scalar: replace the lower-layer value;
- omitted `common.mounts`: retain the resolved default mount snapshot;
- present `common.mounts`: replace the entire list; mounts are never merged by index, role, source, or target.
- omitted `common.tmpfs_mounts`: retain the empty default base;
- present `common.tmpfs_mounts`: replace that complete configured base before launch-time marker discovery.

The config is authoritative when present. The launcher does not silently reinsert a deleted entry or replace a stale
path. It compares the resolved list with the host-derived default roles: a missing required role fails, while a
missing degradable role remains absent and produces the warning defined below. Present entries always undergo full
path and mode validation.

The dependency-cache configuration extension adds presence-aware cache-list layering:

- in-memory `common.dependency_caches` defaults are always empty; the config-less generator base is the only source
  of discovered caches;
- with `config.toml` present, omitted `common.dependency_caches` and a present empty list both resolve to no caches;
- a present non-empty list replaces the whole list and is never merged by kind or index;
- the decoding overlay uses `*[]DependencyCacheConfig` to represent presence without retaining or creating a default
  cache snapshot.

`agents-safe init` may place its one-time discovered cache snapshot into the config passed to the encoder. Later file
loads never run discovery or synthesize entries when `dependency_caches` is omitted.

### 4. Parameter Classes and Active Containers

The creation-time fingerprint is the SHA-256 digest of one versioned canonical structure:

| Field | Canonical value |
| --- | --- |
| `schema_version` | Integer `11`; incremented whenever encoding or implicit creation behavior changes. |
| `image_reference` | Resolved requested image reference, before resolving or building an immutable image ID. |
| `image_override` | Explicit `--image` bypasses the project Dockerfile, even when its reference is unchanged. |
| `mounts` | Ordered physical binds with validated `source`, absolute `target`, and `read_only`. |
| `no_host_ports` | Resolved "forwarding disabled": `--no-host-ports`, `common.no_host_ports`, or an omitted `host_mcp_channel` role. |
| `use_host_python_venv` | Resolved host-virtual-environment policy after TOML and explicit CLI overrides. |
| `docker_storage` | Resolved scope: `branch`, `project`, or `shared`; default `branch`. |
| `docker_storage_volume` | Deterministic named volume derived from project and optional branch identity. |
| `keep_container` | Not a fingerprint field: persistence is read from the container, never compared. |

The host-backed dependency-cache implementation increments `schema_version` to `2` and appends one field after
`docker_storage_volume`:

| Field | Canonical value |
| --- | --- |
| `dependency_caches` | Canonical cache entries in deterministic kind order. |

Each canonical entry contains kind, physical source, and the managed tool-routing contract. Sharing policy is not a
separate field because it is fixed by kind. The cache target is not duplicated in this entry: the normalized `mounts`
field records the configured host-visible target, while the routing contract points to that target explicitly.

This is an extension of the existing canonical structure, not a second digest. Path-preserving physical cache binds
also participate in `mounts`; `dependency_caches` additionally captures the tool identity and behavior that the bind
list cannot express. Cache contents, timestamps, size, and hit rate remain excluded.

Changing from schema version 1 to 2 makes every container created by an older launcher incompatible after upgrade,
including projects whose resolved cache list is empty. The first version 2 invocation therefore follows the normal
active-container mismatch path instead of reusing version 1 state.

Schema version 3 introduces the implicit read-only `agents-safe-codex` volume mount. The mount is launcher policy and
is not duplicated in the configured physical-bind list, so the schema bump prevents reuse of a version 2 container
that lacks it. Codex release contents and version remain outside the fingerprint.

Schema version 4 introduces Claude state roles, the implicit read-only `agents-safe-claude` volume, and the union of
Codex/Claude host-MCP endpoints. It prevents reuse of a version 3 container that cannot accept `claude-safe`. Product
release contents and versions remain outside the fingerprint, so updating either volume does not invalidate a live
session.

Schema version 5 covers `use_host_python_venv`, the configured `tmpfs_mounts` base, proactive root `.venv`
reservation, and launch-time virtual-environment discovery. It prevents reuse of a version 4 session that can still
access host environments or lacks the resolved tmpfs targets. Adding proactive reservation does not require a new
schema number: an affected Python project gains a canonical tmpfs target and therefore a different digest, while an
unaffected project's creation contract is unchanged.

| Field | Canonical value |
| --- | --- |
| `tmpfs_mounts` | Ordered target/mode/owned entries from config, proactive root reservation, and `pyvenv.cfg` discovery. |

Schema version 12 adds the optional `omp_plugins` role, which shares the host `~/.omp/plugins` directory
with the session. Every session created by an earlier launcher mismatches once after the upgrade. See
[Safe OMP Integration](omp-safe.md#2-omp-state).

Schema version 11 adds the implicit read-only `agents-safe-omp` volume, the optional `omp_state` role, and the
launcher-derived read-write bind of the OMP session-lease directory. Every session created by an earlier launcher
mismatches once after the upgrade. See [Safe OMP Integration](omp-safe.md#7-shared-session-contract).

Schema version 10 stops hashing the forwarded endpoint set, which a launch can grow after creation, and lets
`no_host_ports` carry "forwarding disabled": the switch, `common.no_host_ports`, or an omitted `host_mcp_channel` role.
It also adds the read-only `.agents-safe` mount of the active worktree to the physical mounts. Every session created by
an earlier launcher mismatches once after the upgrade. See
[Growing the Forwarded Set](host-port-growth.md#7-creation-fingerprint).

Schema version 9 adds the implicit read-only `agents-safe-cline` volume and the optional `cline_state` role, renames
the `no_host_mcp` input to `no_host_ports`, and makes `host_mcp_endpoints` hold the merged set of discovered MCP
endpoints and `[host_ports]` entries; version 10 removed that field. See
[Host Port Forwarding](host-port-forwarding.md#4-session-reuse).

Schema version 8 adds persistent nested Docker scope and named-volume identity; schema 7 introduced endpoint-local
`route_localnet`. Older saved sessions require recreation to gain the storage mount; force reuse keeps their original
resources and does not migrate storage.

Schema version 6 makes virtual-environment tmpfs masks executable and adds `owned` to each canonical `tmpfs_mounts`
entry. The version bump prevents reuse of a version 5 session whose masks are still `noexec`, and `owned` keeps the
distinction inside the digest: a configured scratch target that later becomes a discovered virtual environment
changes its container contract without changing its target or mode, so it must fail the reuse predicate instead of
silently keeping the non-executable, root-owned mask of the running session.

The worktree-registry guard keeps schema version 6 because its unconditional physical bind is already encoded in
`mounts`. Every pre-guard session therefore mismatches once without a format bump. Registry existence, materialization,
entry count, and host-side pruning do not affect later fingerprints because the same read-only bind remains in every
plan; a linked plan also always contains the selected active-GitDir override.

`mounts` uses the exact deterministic order passed to Docker after alias and nesting normalization. It excludes the
materialized `host_mcp_channel` bind because that bind has a random generation-directory source. The endpoint set is
not a creation-time input: whether the channel exists is captured by `no_host_ports`, and what the relay forwards can
grow. `no_host_ports` is a separate field so disabled forwarding and enabled forwarding with an empty set have
distinct fingerprints.

The canonical structure is encoded from ordered structs and slices, never maps or TOML bytes. The
`agents-safe.launch-config` container label stores the resulting 64-character lowercase hexadecimal SHA-256 digest.
The following values are deliberately excluded:

- logical mount roles, comments, redundant aliases, and original TOML ordering;
- configured and invocation command argv, including Codex sandbox and Claude permission arguments;
- the invocation working directory, which every `docker exec` supplies independently;
- built image IDs, Dockerfile contents, and mutable-tag resolution results;
- the forwarded endpoint set, host-MCP server names, host-port names, random channel-generation paths, and sidecar
  container/image identities;
- one-time host materialization state for the unconditional worktree registry source;
- separate project-identity, host-UID, ownership, and manager-protocol fields, which are validated independently
  before the fingerprint; project paths still appear naturally in the normalized mount entries.

A running container is normally reusable only when its ownership, protocol, and creation-time fingerprint match the
current request.

On mismatch, the launcher fails with the active container's deterministic name and full ID, the running and requested
fingerprints, asks the user to finish the active session, and names `--force-exec` as the explicit escape hatch. It
never silently uses stale creation-time settings, stops another command, or replaces the container. After the active
container exits and is removed, the next invocation creates one from the resolved config.

When `--force-exec` is present, only creation-fingerprint equality is bypassed. Ownership and manager-protocol checks
remain mandatory. The launcher warns with both fingerprints, executes against the active container's existing
creation-time state, and does not reconcile host-MCP forwarding or any other immutable resource from the current
plan. It then builds the same command-time exec request as an ordinary matching-fingerprint launch. The flag is not
serialized and is excluded from the fingerprint.

Command-time parameters are the configured and invocation argv for `codex-safe`, `claude-safe`, or `agents-safe`.
They are not part of the creation-time fingerprint and are applied to every command through `docker exec`, including
commands entering a reused container.

Every future config field must declare one of these classes. A creation-time field must participate in the
fingerprint; a command-time field must not.

The dependency-cache implementation must update the typed schema, presence-aware overlay, schema-version constant,
canonical fingerprint structure, and both owning design docs in one change.

### 5. CLI and Command Precedence

After file layering, only explicitly supplied launcher flags override the config. In particular:

- an omitted `--no-host-ports` preserves `common.no_host_ports`;
- `--no-host-ports` sets it to `true` for one invocation;
- `--no-host-ports=false` sets it to `false` for one invocation;
- no flag sets a host port: the `[host_ports]` section is the only source;
- an omitted `--image` preserves `common.image` and does not set explicit-image intent;
- an explicit `--image` replaces the image and bypasses `.agents-safe/Dockerfile` for that invocation;

`codex.arguments` is default argv in native Codex form. Invocation arguments are combined using the
[Codex command policy](agents-safe.md#codex-executable-and-process): when invocation arguments explicitly select a
sandbox policy, the configured default sandbox pair is suppressed. Other arguments remain separate argv elements;
the launcher does not invoke a shell.

`claude.arguments` is default argv in native Claude Code form. When invocation arguments explicitly select a
permission mode, the configured `--permission-mode auto` default is suppressed. Other configured and
invocation arguments remain in order as separate argv elements. The complete state and command contract is owned by
[Safe Claude Code Integration](claude-safe.md).

### 6. Mount Serialization

`common.mounts` serializes logical mount roles whose topology and required modes are owned by
[Safe Environment](agents-safe.md#3-mount-plan). It is not a one-to-one copy of Docker's physical bind mounts:
validation first checks the complete logical topology, then normalization removes exact aliases and redundant nested
mounts without weakening their requested access mode. `role` makes validation independent of list position and
explains why access exists. Supported roles are:

- `host_git_config`, `primary_checkout`, `common_git_dir`, `worktree`;
- `codex_home`, `claude_home`, `claude_config`, `cline_state`, `omp_state`, `omp_plugins`,
  `personal_skills`, `host_mcp_channel`;
- `additional` for an explicit user-added mount.

Default roles have one fixed absence policy. `MountConfig.Comment` begins with `Required:` or `Optional:` so the
generated file exposes that policy, but editing the comment never changes it. `ro` and `rw` below are the required
logical access modes; normalization may satisfy several logical roles with one physical `rw` mount.

| Role | Default when | Mode | If absent | Motivation |
| --- | --- | --- | --- | --- |
| `worktree` | Always. | `rw` | Stop. | No project files or valid working directory. |
| `primary_checkout` | Always. | See below. | Stop. | Preserve primary-checkout topology. |
| `common_git_dir` | Always. | `rw` | Stop. | Shared Git refs, objects, locks, and selected-checkout state must remain writable. |
| `host_git_config` | Host file exists. | `ro` | Warn and continue. | Host identity/includes/defaults disappear. |
| `codex_home` | Host directory exists. | `rw` | Warn and continue. | Otherwise use ephemeral state. |
| `claude_home` | Complete default state or explicit config directory exists. | `rw` | Warn and continue. | Otherwise use ephemeral Claude state. |
| `claude_config` | Default `~/.claude.json` exists with `~/.claude`. | `rw` | Warn and continue. | Preserve native global configuration. |
| `cline_state` | Host `~/.cline` exists. | `rw` | Warn and continue. | Otherwise use ephemeral Cline state. |
| `omp_state` | Host `~/.omp/agent` exists and host OMP does not use the XDG layout. | `rw` | Warn and continue. | Otherwise use ephemeral OMP state. |
| `omp_plugins` | Host OMP does not use the XDG layout and either `~/.omp/plugins` or `~/.omp/agent` exists. | `rw` | Warn and continue. | Otherwise run without host OMP plugins. |
| `personal_skills` | Skills directory exists. | `ro` | Warn and continue. | Otherwise omit personal skills. |
| `host_mcp_channel` | Host MCP enabled. | `rw` | Warn and continue. | Project works without forwarded host services. |
| `additional` | Never generated. | configured `ro` or `rw` | Ignore. | User-requested access only. |

The three project/Git roles are always generated and required. Three physical guards are launcher-derived and cannot be
serialized or removed: `<CommonGitDir>/worktrees` is always `ro`, the active worktree's `.agents-safe` is always `ro`,
and a linked checkout's active GitDir is `rw` after
validation proves it is a canonical direct registry child. Their resulting plans are:

| Checkout kind | Serialized topology | Derived guards | Physical result |
| --- | --- | --- | --- |
| Regular | root `rw`; nested `<root>/.git` `rw` | registry `ro`; `.agents-safe` `ro` | Root `rw`, registry and `.agents-safe` `ro`. |
| Linked worktree | linked root `rw`; primary `ro`; common `.git` `rw` | registry `ro`; `.agents-safe` `ro`; active GitDir `rw` | Six binds; nested Git parents precede children. |

For a regular checkout, the exact `worktree`/`primary_checkout` alias is deduplicated and the writable worktree mount
already exposes the nested writable `.git` directory, so no separate `common_git_dir` bind is needed. The narrower
registry guard remains. For a linked worktree, none of the three serialized roles or three derived guards is redundant.
`docker inspect` therefore shows the normalized physical result, not necessarily one entry per serialized logical
role; derived guards intentionally have no TOML role.

One more bind is launcher-derived and has no TOML role: when `omp_state` resolves, the host OMP session-lease
directory `<canonical ~/.omp>/run/session-owners` is bound `rw` at `<home>/.omp/run/session-owners`, so host and
session OMP share session leases without sharing the rest of `~/.omp`. See
[Safe OMP Integration](omp-safe.md#2-omp-state).

The launcher stops when any of the three required project/Git roles is missing because the authoritative file no
longer describes a complete topology that can be validated and normalized safely. It does not reconstruct a deleted
role from host discovery. It continues when the loss is limited to an optional host integration; the warning keeps
that degradation visible rather than silently changing behavior.

An omitted role is reported on `stderr` with a deterministic one-line text, after config validation and before any
Docker inspection, build, or create operation. The texts, in this role order:

```text
mount role "host_git_config" is omitted; host Git identity and includes are unavailable
mount role "codex_home" is omitted; host Codex state is unavailable; using ephemeral state
mount role "claude_home" is omitted; host Claude Code state is unavailable; using ephemeral state
mount role "claude_config" is omitted; host Claude Code global configuration is unavailable
mount role "cline_state" is omitted; host Cline state is unavailable; using ephemeral state
mount role "omp_state" is omitted; host OMP state is unavailable; using ephemeral state
mount role "omp_plugins" is omitted; host OMP plugins are unavailable
mount role "personal_skills" is omitted; personal skills are unavailable
mount role "host_mcp_channel" is omitted; host MCP forwarding is disabled
```

The form depends on the cause:

- A role that the current default snapshot holds and the configuration omits is an item of the configuration-gap
  block of section 7, in every launcher, because the shared container loses that creation-time mount. This covers
  every role above except a product-state role the host never had.
- A product-state role that the host never had, so the default snapshot omitted it, is not a gap: only its product
  launcher prints it, as the warning line `<binary>: warning: <text>`, with a more specific cause appended when the
  host has one (for example the XDG layout of OMP state). The `omp_plugins` role is silent even here: a host without
  OMP state gets no line from any launcher.
- Other optional host state absent from the default snapshot is not reported.

Ordinary warning lines print once per invocation. Gap items print in the block before the launch and again when it
returns (section 7).

A present mount whose source is stale or invalid is not treated as an omission. It fails closed so a typo or host-path
change cannot silently broaden or redirect access. Optionality authorizes deletion of the entry, not invalid content.

An omitted degradable role is still a creation-time mount-plan change. A cold launch may start after warning, but a
running container created with that mount remains incompatible and is left untouched until its active session ends.

Filesystem sources and targets are validated absolute paths. Required roles must match the discovered project and
host identity. In a regular checkout, `worktree` and `primary_checkout` must be the same writable path and
`common_git_dir` must be its writable `.git` directory. In a linked worktree, the primary checkout must be read-only
and its nested common Git directory writable. Other security-sensitive read-only modes cannot be weakened. Conflicting
duplicate targets, root sources, missing sources, invalid modes, and unsafe overlaps fail before Docker creation.

Configured bind and dependency-cache sources are resolved through host symlinks only for overlap checks against the
protected registry. Their exact configured source remains in the physical plan and fingerprint, and container targets
are never host-resolved. Any configured source, target, cache, or tmpfs that could expose or cover protected metadata
fails preflight; only the launcher-derived active GitDir is exempt.

Normalization deduplicates exact source/target/mode aliases and removes a nested mount only when its nearest retained
ancestor exposes the same source subtree with the required mode. This preserves intermediate access changes such as
`rw` -> `ro` -> `rw` in the Git guard chain and never replaces `ro` with broader `rw` access. The creation-time
fingerprint is computed from this normalized physical mount list, not from redundant logical aliases.

The `host_mcp_channel` role is conditional. Its `runtime://host-mcp-channel` source is not treated as a filesystem
path. The launcher materializes it when `common.no_host_ports` is `false`, the role remains in the resolved list, and
a usable channel directory exists, whatever the endpoint set holds, so that an empty set can grow. Otherwise the
session has no channel mount. Channel creation and lifetime remain owned by
[Host MCP Access](host-mcp-forwarding.md).

The active worktree's `.agents-safe` directory is a launcher-derived read-only bind at its own absolute path. It is not
a serialized role; the launcher adds it to every plan, creates an empty directory when it is absent, and includes it in
the normalized physical mounts and therefore in the fingerprint. A linked worktree's primary checkout is already
read-only as a whole, so it needs no mount of its own. See
[Growing the Forwarded Set](host-port-growth.md#9-read-only-launcher-configuration).

Mount changes apply only when a container is created. A different normalized physical mount plan causes a
creation-time fingerprint mismatch while the previous container is running.

### 7. Configuration Updates

A `config.toml` is a snapshot of the host integrations that existed when init wrote it. A later launcher can offer
more: a new product's state role (`cline_state`, `omp_state`, the `omp_plugins` role, and any role added
after them), or host ports that OMP configuration names. A snapshot is never widened silently. The launcher detects
what it would add and tells the developer to run one command, `agents-safe init --update`, which adds it.

An update is available for an existing `config.toml` when:

- **mount roles:** an optional managed role is in this host's default snapshot but not in the resolved
  configuration. These are exactly the roles the launcher reports as omitted in section 6. Required roles are not
  updates: their absence fails the launch. A role whose present entry is stale or invalid is not an update either: it
  fails closed as before. A role is offered only when a launch accepts the configuration with it added (see the
  checks below). All missing roles are tried together first; when that fails, each role is tried in canonical order
  on top of the roles already kept, and a role that fails is dropped. A configuration a launch already rejects offers
  no roles;
- **host ports:** OMP port discovery ([Safe OMP Integration](omp-safe.md#6-omp-ports-in-agents-safe-init)), run over
  the configuration as it would be with those roles added, proposes ports the worktree does not forward. With
  `omp_state` among the added roles, its ports are found in the same run.

Where the developer learns about it:

- A product launch reports configuration gaps in one block, printed on standard error after every warning of
  configuration resolution and immediately before the launcher contacts Docker. The launcher's host-forwarding
  preflight (MCP discovery, the built-in port) runs after the block and prints its own diagnostics there. A gap is
  something `agents-safe init --update` can add: an omitted role the host default offers (the `Degradations` of
  section 6) and, for `omp-safe`, the host ports the update would add from OMP configuration, computed by the same
  proposal over the configuration the update extends: the layered configuration before the invocation's overrides
  (see [Safe OMP Integration](omp-safe.md#boundaries-and-non-goals)). There is no port item when forwarding is off
  for the invocation (`--no-host-ports`, which reads no OMP file) or in that configuration (`common.no_host_ports`,
  an omitted `host_mcp_channel` role), even when `--no-host-ports=false` turns it on for one invocation: the update
  adds no port to such a file. These items are not also printed as separate warning lines. The product's own state
  role that the host never had is not a gap: it keeps its ordinary warning line.

  ```text
  omp-safe: host configuration is not fully connected:
    - mount role "omp_state" is omitted; host OMP state is unavailable; using ephemeral state
    - OMP configuration names host ports this worktree does not forward: strata = 47831 (~/.omp/agent/models.yml)
  Fix: run "agents-safe init --update" on the host, then start a new session.
  Press Enter to start anyway, Ctrl-C to cancel.
  ```

  - When standard input and standard error are both terminals, the launch waits for Enter. Input typed before the
    block, such as a pasted line or a second Enter, is discarded first (Linux amd64 and arm64; elsewhere it is kept),
    so only an Enter typed after the prompt confirms. A newline or a carriage return counts as Enter; input after it
    stays for the agent. Ctrl-C at the prompt ends the launcher before any Docker work, with exit status 130. End of
    input or a read error cancels, with exit status 1 and the line `<binary>: launch cancelled`.
  - On such a terminal the header line is bold yellow, before and after the launch, unless `NO_COLOR` is set (to any
    value) or `TERM` is `dumb` or empty.
  - Otherwise the block is printed without the last line and without colour, and the launch does not wait.
  - When the launch returns, after the session ends or fails, the block is printed again without the last line, so it
    is the last thing on the screen. A launcher that cannot be constructed never reached Docker, and its error line
    follows the first block without a repeat.
  - With no gap there is no block, no wait, and no repeat.

  A launch given `--project` names the worktree, so the command updates the worktree that was launched:

  ```text
  Fix: run "agents-safe init --update --project /work/project" on the host, then start a new session.
  ```

  The worktree root is one POSIX shell word, so the command can be pasted: it stays bare when it holds only letters,
  digits, and `_./+-:@%,=`; otherwise it is single-quoted, with each `'` written as `'\''`
  (`--project '/work/my repo'`). A root that holds `"` is printed without the outer double quotes.

  The block runs no extra check, so it can name a role that `--update` then drops. The Fix line clears a port item
  unless `config.toml` writes `host_ports` as an inline table or dotted keys: `--update` then refuses and prints
  the entries to add by hand. A role the developer removed on
  purpose is a gap on every launch and makes an interactive launch wait each time.
- `agents-safe init` on a worktree whose `config.toml` exists prints the available updates and the command, and does
  not change the file:

  ```text
  Updates available for .agents-safe/config.toml:
    mount roles: cline_state, omp_state
    host_ports: strata = 47831
  Run "agents-safe init --update" to apply them.
  ```

  When the ports would replace a `common.toml` `[host_ports]` section, the `host_ports` line says so. Nothing is
  printed when nothing is available.
- `agents-safe init`, with or without `--update`, prints one line on standard output for each dropped role, because
  it explains why the role is not offered:

  ```text
  mount role "cline_state" cannot be added: conflicting mounts for target "~/.cline"
  ```

  Paths below the home directory are written in the `~/` form.

The checks a launch applies, used for the roles offered and for the result of `--update`: the configuration resolves
to a launch plan, and it passes the read-only part of a new session's host-forwarding preflight. That part reads the
MCP sources the plan enables, as a launch does, and validates the creation set they form with `[host_ports]`. When
that set needs the host MCP channel, as a cold launch decides it (discovered MCP endpoints, or `[host_ports]` entries
other than the built-in port alone), the channel must be available to the terminal that runs init; otherwise the
check fails with the launch's own error, for example `XDG_RUNTIME_DIR is not set ...`. A role whose addition makes
the channel required is then dropped with that cause, and `--update` on a configuration that already needs it fails.
An empty set or the built-in port alone does not need the channel: a cold launch only warns, and the check passes.

`agents-safe init --update`:

- creates missing files exactly as `agents-safe init` does. A `config.toml` it creates holds everything already, so
  the flag changes only an existing file;
- appends each missing role as a `[[common.mounts]]` block at the end of `config.toml`, in the same shape init writes,
  in the canonical role order. Existing entries, other sections, comments, and formatting are not changed;
- for host ports: when `config.toml` has no `[host_ports]` table, appends the complete proposed section, built-in
  `ollama` included as an explicit entry; when it has one, inserts the new `name = port` lines directly after its
  header and keeps the existing lines. The header may quote the key (`["host_ports"]`, `['host_ports']`) and carry a
  comment. Inserted lines copy the indentation of the table's first key line, or init's two spaces when the table
  has no key; appended blocks and sections use init's encoder shape. New lines end in CRLF when the file's first
  line does;
- checks before writing, in two steps. The configuration with the update merged in memory must pass the checks a
  launch applies. When it does not, nothing is written and the command fails with the cause alone: adding the blocks
  by hand would fail the same way. The edited text must then load with the other layer to that configuration. A file
  whose text cannot be extended, for example one that writes `mounts` or `host_ports` as an inline value or dotted
  keys, is not changed; the command fails and prints the blocks to add by hand. For a `host_ports` value without a
  header line the port entries are introduced as entries to add to the existing `host_ports` value;
- writes `config.toml` atomically, keeping its mode. A symlink or non-regular file is refused, as for loading;
- prints what it added, and, when it added mount roles:

  ```text
  The added mounts need a new container: a launch fails on the old one while its sessions run, and a kept container must be removed after they end.
  ```

  Mounts are a creation-fingerprint input, so a launch into a running session of the worktree fails the fingerprint
  check, and a container kept with `keep_container` must be removed with `docker rm`;
- with nothing to add, prints that `config.toml` is up to date, but only when the file passes the checks a launch
  applies: a configuration a launch rejects fails the command with the same cause, also when port discovery was
  skipped because of it. "Up to date" is not printed after a dropped role, or after a port discovery skip that hid a
  port for another reason (for example no usable `XDG_RUNTIME_DIR`): the drop line or the skip line is the result;
- inside a session, where `.agents-safe` is mounted read-only, any write fails with `EROFS`, including creating a
  missing auxiliary file such as `Dockerfile.sample`. The error is
  `cannot update .agents-safe/<file>: <cause>; run "agents-safe init --update" on the host`. A permission error
  (`EACCES`) on the host is reported as the plain cause, without the hint.

`--host-caches` keeps its meaning for a created `config.toml`; dependency caches of an existing file are not updated.
A role the developer removed on purpose is offered again by every launch and every init; there is no list of declined
roles.

### 8. Validation and Failure Behavior

The config must be a regular, non-symlink TOML file. Unknown or non-lowercase keys, invalid types, an empty image, unsafe product argv,
missing required mount roles, and invalid present mounts fail before Docker launch. Missing degradable roles emit
warnings and remain absent. All launchers validate the complete file, including the other products' sections.

Both files are loaded on every invocation. Creation-time changes require a matching container or a cold create;
command-time changes apply to the current command.

`config.toml` is local machine state and remains ignored. `common.toml` is project-controlled input, like the tracked
`Dockerfile`: it can only select values the launcher already validates and cannot add host paths. Neither file is
writable from the session, because the worktree's `.agents-safe` directory is mounted read-only; edits happen on the
host. This guards against mistakes by an agent, not against a hostile one, and a configured mount that exposes
`.agents-safe` at another path is not covered. Every writable source in `config.toml` is still accessible to project
code.

## Boundaries and Non-Goals

- Internal Docker runtime, timeout, naming, relay, and lifecycle constants are not user configuration.
- `--project`, positional agent commands, and one-invocation product arguments are not serialized.
- Config changes do not mutate a running container, except that a changed `[host_ports]` list grows its forwarded
  set on the next launch.
- Neither file may contain credentials; `config.toml` is host-specific, `common.toml` is portable.

## Test Plan

- Initialization serializes the exact portable `common.toml`, the mounts/caches-only `config.toml`, and the exact
  local ignore file, and preserves an existing `common.toml`.
- Layering tests cover defaults -> `common.toml` -> `config.toml` -> CLI on persisted and config-less paths,
  rejected path-bearing keys in `common.toml`, and the differing-value shadowing warning.
- The resolution-order tests distinguish omitted flags from explicit boolean values.
- Scalar overlay, omitted mounts, whole-list mount replacement, and validation of all three required project/Git
  roles are covered.
- Dependency-cache overlay tests prove omitted and present-empty lists both resolve empty, while a present non-empty
  list replaces the whole list without merging.
- Dependency-cache initialization resolves host paths once; ordinary loads never probe the container or rediscover
  host defaults.
- Removing each required role fails before Docker access; removing each degradable role emits the exact warning and
  omits that mount from the effective plan.
- A regular checkout serializes all three required roles and resolves to the writable root plus the read-only registry
  and `.agents-safe`; a linked worktree resolves to its six expected physical mounts in safe parent-before-child Git
  order.
- Derived guard tests cover an absent registry, invalid linked GitDir topology, nearest-ancestor mode transitions,
  symlink-aware configured-source checks, and cache/tmpfs overlap rejection.
- An invalid or stale mount snapshot fails before Docker creation.
- Configuration gaps at launch: the block lists only omitted roles the host default offers and product gaps, after
  every other warning and before Docker; it waits for Enter only with terminal stdin and stderr; Ctrl-C and end of
  input cancel before Docker; it repeats after the launch returns; no gap prints nothing; the `Fix:` command carries
  `--project` when the launch had it, shell-quoted when the root needs it.
- Configuration updates: init on an existing `config.toml` lists
  available roles and ports, prints a line for each role whose addition fails resolution, the MCP preflight, or a
  required channel this terminal cannot make (not for the built-in port alone), and leaves the file unchanged;
  `--update` appends roles in canonical order, appends or extends `[host_ports]` (bare and quoted headers,
  indentation, CRLF), preserves existing text byte for byte, refuses inline values with hand-add blocks (also over a
  `common.toml` section), refuses symlinks and a result a launch rejects without blocks, fails on a current
  configuration a launch rejects, does not say "up to date" after a hiding skip, keeps the file mode, is idempotent,
  and names the host only for `EROFS` from either writer.
- Creation-time fingerprints are stable, exclude comments and command argv, and cover every immutable config field.
- Schema version 4 fingerprints include canonical cache entries and both implicit product volumes; since schema 10
  the host-MCP endpoint set is not hashed. Product argv and executable versions remain excluded.
- Managed command routing points each configured tool to its mounted target and overrides conflicting image defaults.
- A running-container fingerprint mismatch fails without reuse, stop, or replacement.
- Config image and explicit CLI-image intent retain distinct project-Dockerfile behavior.
- Explicit invocation sandbox arguments suppress the configured default sandbox pair.
- Explicit invocation permission arguments suppress Claude's configured automatic-mode default.
- Host-MCP mount presence follows forwarding being enabled and a usable channel directory.
- Real Sysbox smoke compares the normalized physical plan with session-container `docker inspect` output and traces
  every bind back to serialized logical roles or the launcher-derived guards.

Implementation requires focused Go tests, `make lint`, `make test`, `make check-docs`, and `make test-smoke-go` on a
host with Sysbox.

## Where the code lives

The authoritative ownership map is in [Architecture](../../ARCHITECTURE.md#core-modules). This design changes:

- `cmd/agents-safe/`, `cmd/codex-safe/`, and `cmd/claude-safe/`: launcher-specific typed defaults; `agents-safe init
  --update`;
- `internal/launchcli/`: configuration update detection and application;
- `internal/cli/`: config and explicit-CLI precedence; the launch configuration-gap block;
- `internal/launcher/projectenv/`: initialization, TOML loading, and project-config validation;
- `internal/launcher/launchplan/`: required mount-role validation;
- `internal/launcher/`: image, mount, host-MCP, and command application.
