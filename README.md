# Safe Development Environment for Agents

Run Codex, Claude Code, Cline, OMP, or ordinary development commands in an isolated Docker environment for the Git
project you are already in. Install once; normal projects need no configuration.

```bash
codex-safe                 # open Codex
claude-safe                # open Claude Code
cline-safe                 # open Cline; host Ollama is reachable through the default host port
omp-safe                   # open OMP
agents-safe bash           # open a shell
agents-safe make test      # run a project command
```

That is the normal workflow. The first command creates a project container; later commands reuse it while it is
active. Your checkout remains at the same path and is writable, so the tools work on your real project without a
copy, VM, or manual `docker run` command.

## Why use it?

`agents-safe` gives every Git worktree a short-lived Linux development environment with the tools that agents usually
need: Git, Docker and Compose, Buildx, Make, Bash, `rg`, `jq`, `sqlite3`, `curl`, and diagnostics tools. Nested
containers use a private Docker daemon inside the environment.

You can run `docker`, `docker compose`, and builds there as usual. They talk only to that private daemon: its images,
containers, volumes, and socket are separate from the host Docker daemon and disappear with the project session.
Published ports do not conflict with the host or another project session, so two projects can both use same ports, e.g. `-p 8080:8080`.
It helps to simultaneously test the same project in different worktrees.
Containers inside the same project session still share one private daemon and must use distinct published ports.

To view a service from the developer host, run `agents-safe show` in the project. It prints the session state, its
bridge IP, and the services you can reach:

```text
Session:  agents-safe-example-project-aba8b4  running
Address:  172.17.0.3

Services:
  tcp  172.17.0.3:5432  postgres
  tcp  172.17.0.3:8080  web-1 (nested container)
  udp  172.17.0.3:8125  statsd
```

New sessions use `agents-safe-<project>-<suffix>`. The project comes from the primary checkout directory, and the
suffix is three hexadecimal characters from a hash of the UID and full worktree path.

Connect to `<session-IP>:<service-port>`. This works for TCP and UDP services listening on `127.0.0.1` or `0.0.0.0`
in the session, without publishing a host port. Nested containers must still publish their own ports with `-p` or
Compose `ports:`. The service sees the host connection as coming from `127.0.0.1`; do not rely on loopback-only
trust rules for authentication inside a session. See [Host Access to Session Services](docs/design-docs/session-service-access.md).

It is deliberately isolated from the host:

- no host Docker socket;
- no privileged container or shared host namespaces;
- no implicit host-home mount;
- files created in the checkout remain owned by a usable host identity.

Codex and Claude Code share the project container when used for the same worktree, but keep their own host-backed
state. By default, the launcher detects and connects available host Git configuration, Codex state, Claude Code state,
personal skills, and eligible host MCP servers. Explicit flags or `.agents-safe/config.toml` override that resolved
default; an unavailable optional integration stays absent and produces a warning where relevant. When the last command
exits, the environment is removed after a short idle delay. See [Architecture](ARCHITECTURE.md) for the full topology
and security boundary.

It never auto-mounts `~/.ssh`, the host home directory, keychains, or arbitrary secret directories. Dependency caches
are separate: `agents-safe init` detects existing Go build (`GOCACHE`), Go module (`GOMODCACHE`), and uv caches by
default and records them in local `config.toml`; use `--host-caches=none` or an explicit cache list to override this.

## Start in three steps

### 1. Meet the prerequisites

Install the following on a Linux `amd64` or `arm64` host:

- [Go](https://go.dev/dl/) 1.26 or newer;
- [Docker Engine](https://docs.docker.com/engine/install/), usable by your user;
- [Sysbox](https://github.com/nestybox/sysbox), registered as Docker's `sysbox-runc` runtime;
- [Git](https://git-scm.com/downloads) and [Bash](https://www.gnu.org/software/bash/).

Confirm the Sysbox runtime is registered:

```bash
docker info --format '{{json .Runtimes}}' | grep 'sysbox-runc'
```

The output must contain `sysbox-runc`. The first image build also downloads the image and the current Linux Codex and
Claude Code releases, so it needs registry and GitHub access.

### 2. Install the launchers

Clone this repository and run:

```bash
make install
```

This installs `codex-safe`, `claude-safe`, and `agents-safe` into `GOBIN`, or the `bin` directory of the first
`GOPATH` entry when `GOBIN` is unset. It also builds the local image and initializes the two agent installations. Put
the install directory on `PATH` once; then use the commands from any Git project.

### 3. Use it from a Git project

Change into the project or any directory below it, then choose what you want to run:

```bash
cd /path/to/your/git-project

codex-safe
claude-safe
agents-safe bash
agents-safe make test
```

No project configuration is required for these commands. They discover the enclosing Git worktree automatically.
Use `--project PATH` if you want to choose a different worktree:

```bash
codex-safe --project /path/to/your/git-project
agents-safe --project /path/to/your/git-project make test
```

## One project, one shared environment

`codex-safe`, `claude-safe`, and `agents-safe` use the same active container when they target the same Git worktree
and host user. They see the same checkout, processes, and private Docker daemon.

For example, start Codex in one terminal:

```bash
cd /path/to/your/git-project
codex-safe
```

While it is still running, open a second terminal in the same project and enter that container:

```bash
cd /path/to/your/git-project
agents-safe bash
```

From that shell you can inspect what is happening:

```bash
ps aux
docker ps
git status
```

You can also inspect without opening a shell:

```bash
agents-safe ps aux
agents-safe docker ps
```

Starting `claude-safe` from the same worktree attaches Claude Code to that environment too. Every invocation has its
own foreground command, but they share the container until the last command exits and the idle timeout removes it.
Use the same `--project PATH` on each command when invoking them from outside the worktree.

## Use the agents

### Codex

Start an interactive session:

```bash
codex-safe
```

Pass Codex arguments after `--`:

```bash
codex-safe -- exec "summarize the build failure"
```

`codex-safe update` refreshes the shared Linux Codex installation without starting a project session.

Codex state comes from the host `CODEX_HOME`, or `~/.codex` by default. An existing source is mounted at the stable
container path `$HOME/.codex`, which keeps your login, configuration, sessions, and file-based credentials available.
If an explicit `CODEX_HOME` is missing or invalid, startup fails before Docker starts. If only the implicit
`~/.codex` is absent, `codex-safe` warns and uses ephemeral state.

### Claude Code

Start an interactive session:

```bash
claude-safe
```

Pass Claude Code arguments after `--`:

```bash
claude-safe -- --permission-mode plan
```

`claude-safe update` refreshes the independent shared Linux Claude Code installation. Default host state uses
`~/.claude` and `~/.claude.json` when both exist; set `CLAUDE_CONFIG_DIR` to use another Claude state directory.

### Cline with a local Ollama

Start Cline:

```bash
cline-safe
cline-safe -- --model devstral-small-2:latest
```

Ollama runs on the host. By default every session forwards the host loopback port `11434` into the container at the
same address, so a Cline provider configured with `http://127.0.0.1:11434` works unchanged. No configuration is needed.

Host `~/.cline` is shared, including providers, MCP settings, rules, and session transcripts. Cline databases (session
index, tasks, schedules, hub state) are kept per project under `~/.cline/data/agents-safe/`, so a container Cline
never interferes with host Cline. `cline-safe update` refreshes the shared Linux Cline installation.

### OMP

Start OMP:

```bash
omp-safe
omp-safe -- --model <name>
```

Host `~/.omp/agent` is shared, including settings, `models.yml`, `mcp.json`, logins, skills, and session
transcripts; session leases are shared too, so host and container OMP never write one session at once, and the
host's installed plugins are shared read-write from `~/.omp/plugins`. Other host OMP state, such as the daemon,
collaboration, and SSH control sockets, stays outside the container. OMP runs from a read-only managed
installation, and `omp-safe update` refreshes it. OMP seals logins in the host keyring by default, which a session
cannot read; set `auth.encrypt: false` in `~/.omp/agent/config.yml` and start host OMP once, or `omp-safe` warns
about it. `agents-safe init` proposes the loopback ports found in your OMP model configuration as `[host_ports]`
entries; see below.

### Host ports

To forward other host services, such as a model gateway, list them by name in `.agents-safe/common.toml` (shared with
the team) or `.agents-safe/config.toml` (this worktree only):

```toml
[host_ports]
ollama = 11434
stratallm = 4000
```

Each port is reachable inside the container as `localhost:<port>`. Every launcher forwards the same set, so any
product can join any session. A section in `config.toml` replaces the one in `common.toml`, and a present section
replaces the built-in `ollama = 11434`; an empty `[host_ports]` forwards nothing. A port added to the list is
forwarded into a running session by the next launch, which restarts the forwarding sidecar and closes open forwarded
connections. A removed port stays forwarded until the session restarts, and a new host MCP server is forwarded only in
a new session. A session started with `--no-host-ports` cannot grow. See
[Growing the forwarded set](docs/design-docs/host-port-growth.md).

`--no-host-ports` (or `no_host_ports = true` in the `[common]` table) turns off every host forward for the session,
host MCP servers included. Details: [Host Port Forwarding](docs/design-docs/host-port-forwarding.md).


### Any command

Use `agents-safe` for a shell, a test suite, Docker Compose, or any executable available in the image or your
project:

```bash
agents-safe bash
agents-safe make test
agents-safe docker compose up --build
agents-safe ./scripts/check.sh
```

Options belong before the command. Use `--` only when you need to mark the end of launcher options:

```bash
agents-safe -- bash
```

## Configure a project only when it needs more

Most projects need no setup beyond the commands above. If yours needs an extra toolchain or explicit host cache
mounts, initialize a local template once from inside its worktree:

```bash
agents-safe init
```

The command does not start Docker or overwrite existing content. Its default `--host-caches=auto` mode records any
existing Go and uv caches; use `--host-caches=none` when you want no host dependency caches.

Run `agents-safe init` again to check an existing `config.toml`. It lists the mount roles this host now offers
that the file lacks, for example after you install Cline or OMP, and new host ports from OMP configuration, without
changing the file. `agents-safe init --update` appends them and keeps the existing text. A launch lists such gaps
(omitted roles, and for `omp-safe` the OMP ports this worktree does not forward) in one block with the command; on a
terminal it then waits for Enter, and Ctrl-C cancels. See
[Configuration Updates](docs/design-docs/project-launcher-configuration.md#7-configuration-updates).

| Generated file | Purpose | Commit it? |
| --- | --- | --- |
| `.agents-safe/Dockerfile.sample` | Starting point for project tools. | No; rename it first. |
| `.agents-safe/config.toml` | Local image, mounts, caches, and launcher defaults. | No; it contains host paths. |
| `.agents-safe/.gitignore` | Keeps local config ignored and an activated Dockerfile trackable. | Yes. |

Initialization does not change the project-root `.gitignore`. Review the host-specific `config.toml` before a cold
launch because every additional writable mount expands what project code can change on the host.

### Add your project dependencies

Edit the sample, then rename it to activate it:

```bash
mv .agents-safe/Dockerfile.sample .agents-safe/Dockerfile
```

For example, add a system tool while retaining the launcher-selected base environment:

```dockerfile
ARG AGENTS_SAFE_BASE=agents-safe-mvp:local
FROM ${AGENTS_SAFE_BASE}

RUN apt-get update && apt-get install -y --no-install-recommends protobuf-compiler \
    && rm -rf /var/lib/apt/lists/*
```

On the next new session, `agents-safe` builds this image using only `.agents-safe/` as the build context. A failed
build stops the launch; it never silently falls back to the base image. Commit `.agents-safe/Dockerfile` and
`.agents-safe/.gitignore` to give the project the same tool definition on every host.

Use `--image REF` when you want an already-built image for one invocation. An explicit image bypasses automatic
`.agents-safe/Dockerfile` discovery and building.

### Add a host directory deliberately

The worktree is already mounted. To expose one more host directory, add it to `.agents-safe/config.toml`:

```toml
[[common.mounts]]
role = "additional"
source = "/home/user/.cache/example-tool"
target = "/home/user/.cache/example-tool"
read_only = false
comment = "Expose the example-tool cache to the project environment."
```

The directory must already exist and cannot overlap the project or another configured mount. This is an explicit
expansion of host access, so do not add broad directories such as your home.

By default, detected project Python virtual environments are masked, preventing image changes from affecting a host
`.venv`. Set `use_host_python_venv = true` in the config, or pass `--use-host-python-venv`, only when you deliberately
want to use it.

By default the session container is removed when it stops after the idle timeout. Set `keep_container = true` in the
config, or pass `--keep-container`, to keep it: the next launch restarts the stopped container instead of creating a
new one, so installed packages and other changes to the container filesystem survive. Masked
`.venv` directories still live on tmpfs and are recreated on every start. A kept container stays until you remove it
with `docker rm`; the launcher prints a notice whenever it restarts one.

Nested Docker state persists in a named volume even when the session container is removed. By default, switching
branches in the same worktree keeps the same images, build cache, containers, networks and database volumes.
Use separate worktrees when branches need independent state.

```toml
[common]
docker_storage = "worktree"
```

| Scope | Who uses the volume |
| --- | --- |
| `worktree` (default) | One host user in one worktree directory |
| `project` | One host user across all worktrees of the primary checkout |
| `shared` | All users and projects on the host Docker daemon |

All launchers accept a per-launch override such as `agents-safe --docker-storage=project bash`. Avoid running
independent Docker daemons on the same volume at once. Concurrent writes can corrupt Docker state.

**Upgrading from branch storage.** Remove `docker_storage = "branch"` from `.agents-safe/common.toml` or
`.agents-safe/config.toml`, or replace it with `"worktree"`. The old value fails validation. The new volume
starts empty. The launcher leaves old volumes intact and does not migrate their contents.

Running and kept containers retain their original mount. To change it, finish all commands, remove the stopped
container if it was kept, then relaunch. Removing a container discards its writable layer. The named volume
survives. `--force-exec` keeps using the original mount.

For all config fields and precedence rules, see
[Project launcher configuration](docs/design-docs/project-launcher-configuration.md).

## What is shared, and what is not

- One active container is reused per Git worktree and host user. Codex, Claude Code, and `agents-safe` commands can
  run concurrently in it.
- The worktree and its Git metadata are writable, except the worktree's `.agents-safe` directory, which is
  read-only in the session and is edited on the host
  ([why](docs/design-docs/host-port-growth.md#9-read-only-launcher-configuration)). A linked worktree is supported; its
  primary checkout is read-only.
- Codex and Claude state are separate writable mounts. They are persistence stores, not isolation boundaries: every
  process in the shared container can read mounted agent state and file-based credentials allowed by host file modes.
- Personal skills in `~/.agents/skills`, when present, are mounted read-only.
- The host home, Docker socket, and host namespaces are not mounted. Host keychain-only credentials are not
  available.
- Nested Docker images, containers, networks, and storage persist in named volumes selected by `docker_storage`.

An active environment has a fixed creation contract. If you change its image or mount setup while it is running,
finish the active commands and start again. `--force-exec` is an emergency way to run a command in the compatible
existing environment; it does not update that environment's mounts or image.

## Verify the host

After installing on a new Linux/Sysbox host, run the real boundary test from this repository checkout:

```bash
make test-smoke-go
```

It is intentionally separate from normal unit tests and proves the Sysbox, mount, linked-worktree, nested-Docker,
identity, lifecycle, and agent-installation behavior against the real host. See
[the smoke-test guide](tests/smoke/README.md) for requirements and cleanup behavior.

## Limits

This release currently requires Linux with local Docker and Sysbox. It does not support Docker Desktop, macOS,
Windows, rootless or remote Docker. It also does not impose resource limits, restrict network egress, or persist
nested Docker storage. Read [Architecture](ARCHITECTURE.md) and
[Security](docs/security.md) before relying on it for a sensitive workload.

## Develop this repository

```bash
make build
make docker-build
make test
make check-docs
```

The complete command catalog is in [Makefile reference](docs/makefile-reference.md). Design and operational details
are routed from [the documentation index](docs/index.md).
