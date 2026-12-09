# Design Docs Index

Use [README.md](README.md) for design-doc format and maintenance rules.

## Current Design Specs

- [Safe Environment for Running Agents](agents-safe.md): host launcher, product CLI and state integration,
  Sysbox boundary, mounts, identity, nested Docker, and lifecycle contract.
- [Host Access to Session Services](session-service-access.md): automatic host access to session loopback services
  and published nested-Docker TCP ports.
- [Safe Claude Code Integration](claude-safe.md): Claude product launcher, host state, managed installation and updates,
  and coexistence with Codex in one project container.
- [Safe Cline Integration](cline-safe.md): Cline product launcher, hub isolation, managed installation and updates,
  and Cline MCP endpoints in the shared session.
- [Safe OMP Integration](omp-safe.md): OMP product launcher, isolation of its daemon and runtime files, managed
  installation and updates, and OMP MCP endpoints and provider ports in the shared session.
- [Go Session Manager for Shared Agent Containers](go-session-manager.md): container-local registration,
  supervision, command execution, and idle shutdown.
- [Host MCP Access from Shared Agent Containers](host-mcp-forwarding.md): Codex-plus-Claude discovery of loopback MCP
  servers, the Unix-socket channel and its two forwarding hops, the per-session host relay, and the widened network
  boundary.
- [Host Port Forwarding into Shared Agent Containers](host-port-forwarding.md): the `[host_ports]` section, the
  built-in Ollama port, the `--no-host-ports` switch, and one forwarded set for every product.
- [Growing the Forwarded Set of a Live Session](host-port-growth.md): adding `[host_ports]` entries to a running or
  stopped session by rebuilding its relay, growth-only semantics, the lease-carried endpoint list, and the read-only
  `.agents-safe` mount.
- [Project-Specific Agent Environments](project-environments.md): project-owned derived images, automatic builds,
  BuildKit-owned caching, compatibility validation, and active-session reuse.
- [Project Launcher Configuration](project-launcher-configuration.md): typed project defaults, TOML serialization,
  CLI precedence, creation-time reuse fingerprinting, and local `.agents-safe/.gitignore` behavior.
- [Host-Backed Dependency Caches](host-backed-dependency-caches.md): explicit uv, Go, Maven, and Gradle cache
  directories, tool-specific sharing policies, and host-state trust boundaries.
- [Persistent Container Codex Installation and Updates](persistent-codex-installation.md): Docker-managed Linux Codex
  installation, build-time initialization, official standalone updates, and concurrent read-only reuse.
