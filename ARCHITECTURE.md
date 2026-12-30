# Architecture

Status: Implemented multi-agent environment with a shared session manager.

Scope: Host-side project discovery and launch, the Sysbox container, its private Docker daemon, and the
container-local command lifetime protocol.

## Runtime Topology

`codex-safe`, `claude-safe`, `cline-safe`, `omp-safe`, and `agents-safe` discover the requested Git worktree, derive
the same mount and identity plan, and create or reuse one managed container with a readable name. Codex, Claude Code,
Cline, and OMP can therefore run concurrently against one worktree and private Docker daemon. The container runs
under Sysbox and never receives the host Docker socket.

```mermaid
flowchart LR
    CLI["Host codex-safe / claude-safe / cline-safe / omp-safe / agents-safe CLI"] --> HostDocker["Host Docker daemon"]
    HostDocker --> Container["Sysbox container"]
    Container --> Supervisor["agents-safe-session serve"]
    Supervisor --> InnerDocker["Private dockerd"]
    Supervisor --> Manager["Session manager socket"]
    CLI --> Wrapper["docker exec agents-safe-session run"]
    Wrapper --> Manager
    Wrapper --> Command["Codex, Claude Code, Cline, OMP, or requested command"]
    Command --> InnerDocker
```

The privileged `serve` process recreates the invoking host identity inside the container, prepares its ephemeral
home, starts the private daemon, and owns the session manager. Each unprivileged `run` wrapper registers before it
starts a command and keeps that registration until the child exits. The manager shuts down the container only
after the last registered command disconnects and the idle timeout expires.

Every session mounts the daemon-local `agents-safe-codex`, `agents-safe-claude`, `agents-safe-cline`, and
`agents-safe-omp` volumes read-only. The image contains no product executable. `make docker-build` initializes all four
volumes after building the local image, while each `<product>-safe update` refreshes its own volume without a rebuild.
Each updater uses an ordinary maintenance container with only its installation volume read-write. Host Codex, Claude,
Cline, and OMP state remain separate writable binds; sharing is limited to the project/runtime resources exposed by
the common creation plan. Host-loopback ports from the launcher configuration ride the same relay as host MCP endpoints.

## Core Modules

This table maps executable code to the design document that owns its durable contract. `make check-docs` verifies
both the module paths and document links.

| Module | Responsibility | Owning design doc |
| --- | --- | --- |
| `cmd/codex-safe/` | Host CLI. | [Safe environment](docs/design-docs/agents-safe.md) |
| `cmd/claude-safe/` | Claude Code host CLI and update dispatch. | [Claude Code integration](docs/design-docs/claude-safe.md) |
| `cmd/cline-safe/` | Cline host CLI and update dispatch. | [Cline integration](docs/design-docs/cline-safe.md) |
| `cmd/omp-safe/` | OMP host CLI and update dispatch. | [OMP integration](docs/design-docs/omp-safe.md) |
| `cmd/agents-safe/` | Host CLI for arbitrary container commands. | [Safe environment](docs/design-docs/agents-safe.md) |
| `internal/cli/` | Shared launcher CLI. | [Safe environment](docs/design-docs/agents-safe.md) |
| `internal/launchcli/` | Composes host and project resolution into the CLI's resolved config; detects and applies `config.toml` updates. | [Launcher configuration][launcher-config] |
| `internal/launchcli/dependencies/` | Resolves host dependency-cache locations without Docker. | [Host-backed dependency caches](docs/design-docs/host-backed-dependency-caches.md) |
| `internal/gitproject/` | Git discovery. | [Safe environment](docs/design-docs/agents-safe.md) |
| `internal/launcher/` | Managed-container lifecycle and host launch orchestration. | [Safe environment](docs/design-docs/agents-safe.md) |
| `internal/launcher/launchplan/` | Validated worktree and bind-mount launch contract. | [Safe environment](docs/design-docs/agents-safe.md) |
| `internal/launcher/ompconfig/` | Host OMP configuration reads. | [OMP integration](docs/design-docs/omp-safe.md) |
| `internal/launcher/projectenv/` | Local config and image definitions. | [Launcher configuration][launcher-config] |
| `internal/launcher/dockercli/` | Typed adapter for the host Docker CLI. | [Safe environment](docs/design-docs/agents-safe.md) |
| `cmd/agents-safe-session/` | Container CLI. | [Session manager](docs/design-docs/go-session-manager.md) |
| `internal/container/` | Container bootstrap. | [Session manager](docs/design-docs/go-session-manager.md) |
| `internal/launcher/hostmcp/` | MCP and host-port endpoints. | [Host MCP Access](docs/design-docs/host-mcp-forwarding.md) |
| `internal/mcpchannel/` | MCP channel wire contract. | [Host MCP Access](docs/design-docs/host-mcp-forwarding.md) |
| `internal/relay/` | Host MCP relay sidecar. | [Host MCP Access](docs/design-docs/host-mcp-forwarding.md) |
| `internal/session/` | Command lifecycle. | [Session manager](docs/design-docs/go-session-manager.md) |
| `internal/terminal/` | Terminal detection. | [Session manager](docs/design-docs/go-session-manager.md) |
| `container/` | Container image and shell defaults. | [Safe environment](docs/design-docs/agents-safe.md) |
| `tests/smoke/` | Real Docker/Sysbox boundary verification. | [Safe environment](docs/design-docs/agents-safe.md) |

[launcher-config]: docs/design-docs/project-launcher-configuration.md

## Data and Trust Boundaries

- The selected worktree is mounted read-write at the same absolute path, except its `.agents-safe` directory, which is
  mounted read-only so the session cannot edit the launcher configuration.
- Local `.agents-safe/config.toml` serializes the validated host-specific mount plan and may add explicit project
  mounts for new containers.
- Tracked `.agents-safe/common.toml` carries portable launcher settings shared by every worktree; it cannot declare
  host paths, and local `config.toml` may override any of its values.
- Git-topology roles are required and fail before Docker access when omitted. Host Git config, Codex home, Claude
  state, personal skills, and host MCP are degradable roles: omission keeps them absent and emits an explicit startup
  warning.
- The shared Git directory remains writable for ordinary refs, objects, and selected-checkout state, while every
  session mounts `<CommonGitDir>/worktrees` read-only. A linked session restores write access only for its own direct
  child GitDir. Worktree topology changes are therefore host-only operations, and a hidden sibling cannot be pruned
  through either a primary- or linked-worktree container.
- A root Python-project marker proactively reserves `.venv`, and existing project-local Python virtual environments
  are masked by session-local tmpfs mounts unless `use_host_python_venv` is explicitly enabled.
- Active-session reuse fails closed on a creation-fingerprint mismatch. The invocation-only `--force-exec` escape
  hatch bypasses only that predicate for an already owned, protocol-compatible running container and uses its
  creation-time resources unchanged.
- The host home is not mounted implicitly. Explicit local project configuration may expose narrower directories;
  supported configuration files otherwise receive only their documented mounts.
- The host Docker socket is never mounted into the container.
- Both shared executable volumes are read-only in project sessions and read-write only in their isolated maintenance
  containers started after `make docker-build` or by the matching product update command.
- The session container shares no host namespace. The optional relay sidecar in
  [Host MCP Access](docs/design-docs/host-mcp-forwarding.md) shares the host network namespace only, runs no agent
  code, and exists only while a session has a host-MCP channel, which every session with forwarding enabled gets.
- Nested Docker state persists at `/var/lib/docker` in a named volume per host UID and canonical worktree path.
  Switching branches keeps the volume. Project and host-wide scopes allow sharing across worktrees and carry
  the risk of concurrent daemons accessing the same state.
- Passwordless sudo grants root only inside the Sysbox container, not on the host.

## Change Boundaries

- Host discovery, mount, naming, reuse, or Docker argument changes belong to
  [Safe Environment for Running Agents](docs/design-docs/agents-safe.md).
- Shared Codex volume, executable path, initialization, and update changes belong to
  [Persistent Container Codex Installation](docs/design-docs/persistent-codex-installation.md).
- Claude state, executable volume, command policy, installation, and update changes belong to
  [Safe Claude Code Integration](docs/design-docs/claude-safe.md).
- Cline state, hub isolation, and executable volume belong to
  [Safe Cline Integration](docs/design-docs/cline-safe.md).
- OMP state and lease sharing, isolation from host OMP processes, the executable volume, OMP MCP endpoints, and the
  ports `agents-safe init` proposes from OMP configuration belong to
  [Safe OMP Integration](docs/design-docs/omp-safe.md).
- The `[host_ports]` section, the built-in Ollama port, and the `--no-host-ports` switch belong to
  [Host Port Forwarding](docs/design-docs/host-port-forwarding.md); adding ports to a live session belongs to
  [Growing the Forwarded Set](docs/design-docs/host-port-growth.md).
- Project initialization, typed local config, and CLI precedence belong to
  [Project Launcher Configuration](docs/design-docs/project-launcher-configuration.md).
- Project-image discovery, automatic builds, BuildKit caching, and compatibility validation belong to
  [Project-Specific Agent Environments](docs/design-docs/project-environments.md).
- Container startup, daemon supervision, registration, command wrapping, and idle shutdown changes belong to
  [Go Session Manager](docs/design-docs/go-session-manager.md).
- Host access to session TCP and UDP services and the `agents-safe show` report belong to
  [Host Access to Session Services](docs/design-docs/session-service-access.md).
- Reaching host MCP servers that listen on loopback belongs to
  [Host MCP Access](docs/design-docs/host-mcp-forwarding.md).
- Runtime or security-boundary changes must update the owning design doc in the same change.
- Non-trivial implementations follow the lifecycle in [Execution Plans](docs/exec-plans/README.md).
- Review findings and deferred work follow [Reviews](docs/reviews/README.md).
- Required automated and real-host checks are selected through [Testing](docs/testing.md).
