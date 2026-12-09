# Safe OMP Integration

Status: Implemented

Scope:

- the `omp-safe` host command and OMP argv policy;
- which parts of host OMP state a managed session shares, and how the session stays isolated from live host OMP
  processes;
- the Docker-managed OMP installation and its `omp-safe update` path;
- OMP as a fourth source of host-loopback MCP endpoints;
- `agents-safe init` proposing host ports found in OMP configuration.

The common Sysbox boundary, mounts, identity, nested Docker, and lifecycle remain owned by
[Safe Environment](agents-safe.md) and [Go Session Manager](go-session-manager.md). The relay sidecar, channel, and
container listeners remain owned by [Host MCP Access](host-mcp-forwarding.md). Typed configuration and the creation
fingerprint remain owned by [Project Launcher Configuration](project-launcher-configuration.md). Host loopback ports
such as Ollama's are owned by [Host Port Forwarding](host-port-forwarding.md). This document states the changes it
requires in each. It follows [Safe Cline Integration](cline-safe.md) wherever OMP behaves like Cline.

OMP facts below were checked against the OMP source at release v19.4.9.

## Purpose and Intent

### Problem

OMP (oh-my-pi, `omp`, <https://omp.sh/>) is a terminal coding agent. The developer wants to run it the way Codex,
Claude Code, and Cline already run: inside the project's isolated Sysbox container, with its host state, and able to
share one project container with the other products.

There is no managed OMP installation, no OMP state in the container, and no product launcher.

OMP's home directory differs from the other products' in one way that matters. Next to settings, credentials, and
history, `~/.omp` holds the means of reaching live host OMP processes: the per-user daemon's socket and token,
collaboration host sockets with their bearer tokens, SSH control sockets, tiny-model worker sockets. A Unix socket in
a bind-mounted directory is connectable from either side of the mount. Mounting all of `~/.omp`, the way Cline's
`~/.cline` is mounted, would let a session process drive host processes: the daemon runs MCP servers and supervised
services on the host. That is a path out of the sandbox.

### Worked Example

Before:

```text
terminal A: codex-safe            -> managed project container
terminal B: agents-safe -- omp    -> no managed OMP, no OMP state
```

After:

```text
terminal A: omp-safe     -> managed project container, managed OMP, host OMP settings, credentials,
                            and sessions; its own daemon and sockets
terminal B: claude-safe  -> joins the same container
host:       omp-safe update -> installs the latest OMP release into the shared volume
```

OMP reaches host Ollama through the built-in `ollama` host port; see [Host Port Forwarding](host-port-forwarding.md).

### Chosen Shape

- `omp-safe`: a thin product launcher over the same discovery, config resolution, Docker lifecycle, and session
  wrapper as `cline-safe`.
- Installation: a daemon-local named volume `agents-safe-omp`, written only by a maintenance container and mounted
  read-only into every session. `make docker-build` and `omp-safe update` install the latest release, exactly as
  `codex-safe update`, `claude-safe update`, and `cline-safe update` do for their products. A `manager.json` in the
  volume tells OMP that `omp-safe update` owns the installation.
- State: the host OMP agent directory `~/.omp/agent`, the session-lease directory, and the host plugin
  directory `~/.omp/plugins` are shared read-write. The rest of `~/.omp` stays container-local:
  every socket, token, and discovery file of a live host process is outside the shared paths.
- MCP: OMP's global MCP config joins the existing host-MCP endpoint union.
- Ports: `agents-safe init` reads OMP's model providers and endpoint variables and proposes the loopback ports it
  finds as `[host_ports]` entries.
- Shared session: every cold session receives the OMP volume and state mounts, so any product can join a container
  created by `omp-safe`, and the reverse.

### Success Criteria

- `omp-safe` runs OMP in the project container with the host's OMP settings, credentials, and sessions, given the
  host setting `auth.encrypt: false`; without it, `omp-safe` warns that keyring-sealed credentials are unavailable.
- `omp-safe update` replaces the installed OMP with the latest release without touching active sessions.
- Any product can join a container created by `omp-safe`, and `omp-safe` can join theirs.
- With OMP's default directory layout, no container process can reach an IPC endpoint of a host OMP process through
  shared state, and the reverse.
- A session cannot modify the managed OMP installation.
- `agents-safe init` never proposes a port section that fails the next launch from the same terminal.

### Approaches

- **Chosen: share an allowlist of OMP state.** Mount the agent directory and the lease directory; keep the rest
  container-local. Everything a live host process publishes lives outside the allowlist, so new runtime files in
  later OMP releases stay isolated by default.
- **Rejected: share all of `~/.omp` and mask runtime directories with tmpfs.** It needs a mask per socket directory
  (daemon, tiny workers, collaboration hosts, SSH control, update state), and several of those follow the selected
  profile, so a profile created during a session escapes a fixed mask. A new socket directory in a later release
  would be exposed silently.
- **Rejected: container-only OMP state** in a dedicated volume. It needs nothing on the host, but OMP would then be
  the only product whose settings and credentials are not shared with the host.
- **Chosen for ports: discovery in `agents-safe init`.** Found ports become ordinary `[host_ports]` entries that the
  developer sees and edits. Reading OMP's model configuration on every launch was rejected: that file is writable from
  the session, so a session process could widen the next session's forwarded set with only a banner line as notice.
- **Rejected: installing through npm or Bun.** The npm package needs the Bun runtime, a new image dependency. The
  release binary is self-contained.

### Tradeoff

- The installation is one more daemon-local volume (about 300 MB) that every session mounts, whichever product
  created it. The fingerprint schema changes once.
- Host OMP state outside the agent directory is not available in a session: named profiles, the root `~/.omp/.env`,
  worktrees under `~/.omp/wt`, and caches. A session starts those empty. Installed plugins are shared read-write,
  like the agent directory: a session loads the host's plugins and can install or change them, and the host OMP
  loads what a session writes, at the accepted trust level of every product state mount.
- Sharing logins needs plaintext credentials in the host `agent.db` (`auth.encrypt: false`), as Codex and Claude
  already keep theirs. A host that keeps OMP credentials sealed in the OS keyring gets them only on the host.

## Contract

### 1. Public Command

`omp-safe [common launcher flags] [-- OMP ARG...]` always executes the managed OMP binary. Arguments after `--` are
OMP arguments, never an arbitrary executable and never shell text.

- Default argv: none. OMP's default approval mode is already `yolo` (no per-tool prompts), and adding no flag keeps a
  stricter mode the developer set in OMP's settings. `[omp].arguments` are prepended exactly as `[cline].arguments`
  are.
- `omp-safe update`: dispatched before Git discovery. It needs the host Docker daemon and default image, but no project
  and no Sysbox. `omp-safe -- update` remains a normal in-session OMP invocation.

### 2. OMP State

OMP state is optional host state, separate from the installation volume. Two read-write binds at the same paths
inside the container carry it, and one more read-write bind shares the host plugin directory:

| Host source | Contents | How it is mounted |
| --- | --- | --- |
| `~/.omp/agent` | settings (`config.yml`), `models.yml`, `mcp.json`, `.env`, credentials (`agent.db`), history, sessions, skills, rules, hooks | the new optional mount role `omp_state`: one `[[common.mounts]]` entry, like every managed role |
| `~/.omp/run/session-owners` | session lease lock files and draft markers | launcher-derived, with no TOML entry: added whenever `omp_state` resolves |
| `~/.omp/plugins` | installed plugins and their cache | the optional mount role `omp_plugins`: one `[[common.mounts]]` entry, read-write |

The leases are open-file-description locks on files in the lease directory. The kernel honors them across the bind
mount, so a host OMP and a container OMP never write the same session file at once. The directory holds no socket.
This holds when host OMP is 19.0.1 or later; older builds hold leases as abstract sockets, which do not cross the
container's network namespace.

Resolution:

- The role is present when `~/.omp/agent` is a directory, canonicalized without contacting Docker.
- Absent `~/.omp/agent` is degradable: the launcher warns and OMP uses ephemeral container state. A full
  `common.mounts` snapshot in an existing `config.toml` that omits `omp_state` is not silently widened; it warns and
  runs ephemeral, exactly as for the Cline role.
- The `omp_plugins` role is present when `~/.omp/plugins` is a directory, canonicalized like every other optional
  role. It is guarded by the same XDG test as `omp_state`: on a host that moved OMP's data to the XDG layout,
  `~/.omp/plugins` is stale pre-move data, so the role stays absent, and a `config.toml` that lists `omp_plugins`
  explicitly on such a host fails with the existing "mount role is unavailable" error, extended with the same
  cause. When `omp_state` resolves but `~/.omp/plugins` does not exist, the role is still present at
  `plugins` under the canonical `~/.omp`, as for the lease directory, so the source does not change once the
  directory exists: cold creation materializes the directory with mode 0700, so a host that never installed a
  plugin still gets a writable directory from the first launch. A host that never installed OMP at all has no
  entry and no warning: like `host_git_config`, its absence is silent. A full `common.mounts` snapshot that omits
  `omp_plugins` while the host default provides it is not silently widened: it warns that host OMP plugins are
  unavailable.
- The plugins bind is read-write, consistent with the other product state mounts: a session can already change
  code the host OMP loads through `omp_state` hooks and extensions, so a read-only bind would close no escape
  path while breaking in-session plugin installs. Install operations write the registry, cache, and lock files
  in this directory, and the writable bind lets them round-trip to the host.
- A host that moved OMP's data or state to the XDG layout keeps its settings in `~/.omp/agent` but its credentials and
  sessions elsewhere. The launcher applies OMP's own test: `XDG_DATA_HOME` or `XDG_STATE_HOME` is set and `<value>/omp`
  exists. The value is the one host OMP sees, taken in OMP's order: a non-empty value in the launcher's environment,
  else the first non-empty value in `~/.omp/agent/.env`, `~/.omp/.env`, and `~/.env`; OMP applies a `.env` value only
  while the variable is still empty. Host OMP also reads the `.env` of the directory it starts in. That file is
  project-level and is not read: it depends on where host OMP starts, not on where the host keeps OMP's data. Only these
  two keys are read from the three files. An unset variable never selects XDG, even when `~/.local/share/omp` exists,
  because OMP does not use it then. On such a host the default resolver treats the role as absent, with a warning that
  names the cause, so the session is never half-shared. A `config.toml` that lists `omp_state` explicitly fails with the
  existing "mount role is unavailable" error, extended with the same cause. The result depends on the terminal's
  environment and the host's OMP `.env` files, as OMP's own choice does.
- Host `PI_CONFIG_DIR`, `PI_CODING_AGENT_DIR`, `PI_CODING_AGENT_SESSION_DIR`, and `OMP_PROFILE` are not honored.
- The lease directory is derived from `~/.omp` itself, as host OMP derives it: its host source is
  `<canonical ~/.omp>/run/session-owners`, never a path beside the canonical agent directory. With `~/.omp` a real
  directory and only `~/.omp/agent` a symlink, as GNU stow leaves it, the leases stay under the real `~/.omp`.
- The lease directory, and a missing `~/.omp/run` above it, are created on the host with mode `0700` when a cold
  container is created and when a persistent container is restarted, as the worktree registry and the `.agents-safe`
  directory are today. Resolution itself creates nothing.

Container-local, created empty in every container:

- the rest of `<home>/.omp`: `run/daemon`, `run/tiny`, `run/collab-hosts`, `run/daemons`, `ssh-control`, `update`,
  `profiles`, `cache`, `natives`, `wt`, `logs`, the root `.env`, and the install id. The native addon that
  the release binary extracts at startup lands in `<home>/.omp/natives`: OMP's addon loader takes that directory from
  `PI_NATIVES_DIR` or `XDG_DATA_HOME`, never from the cache category;
- OMP's cache category. Every managed command sets `XDG_CACHE_HOME=<home>/.cache`, and the container
  `<home>/.cache/omp` exists, so container OMP resolves its cache there and not under `~/.omp/agent/cache`. Files that
  container OMP stages and installs, such as touch-hook scripts and eval runtimes, therefore never land in the host
  cache. `XDG_CACHE_HOME=<home>/.cache` is also the default location, so other tools in the session see no change.
- `<home>/.omp/plugins` joins this list only when the `omp_plugins` role does not resolve; when it resolves, the
  path is the host's read-write bind.

Bootstrap creates `<home>/.omp`, `<home>/.omp/run`, `<home>/.cache`, and `<home>/.cache/omp` when missing, and gives
each one that root owns to the host user, without recursion. Docker creates `<home>/.omp` and `<home>/.omp/run` as
root-owned parents of the bind targets; left as they are, OMP could not create its runtime directories and other tools
could not write `~/.cache`. A directory that another user already owns is left as it is: it was set up deliberately,
for example as an `additional` bind. A read-only file system at one of these paths is skipped on create and on
ownership change, so a read-only `additional` bind there never stops the cold start of any product.

Credentials need one host setting. OMP keeps the logins made with `/login` (provider API keys, subscription OAuth
tokens, MCP OAuth tokens, web-search keys) in `agent.db`. On a desktop host with a Secret Service keyring, OMP 19.4
seals those rows with a master key held in the keyring. A session has no keyring, so it cannot read them, and a login
made in the session would replace a sealed host row with a plaintext one. Contract:

- The supported host setup is `auth.encrypt: false` in `~/.omp/agent/config.yml`. Host OMP then unseals the existing
  rows on its next start, and host and session share the same logins, stored as Codex and Claude store theirs.
- `omp-safe` resolves the setting before launching, by OMP's own rule: a non-empty `OMP_AUTH_ENCRYPT` from the
  launcher's environment or from `~/.omp/agent/.env` wins, and an empty one falls through; otherwise `auth.encrypt` in
  `~/.omp/agent/config.yml`, or `config.yaml` when only that exists, as a nested key or the flat key `"auth.encrypt"`;
  only a YAML boolean counts. When the result is not `false` (unset, `true`, a non-boolean, or an absent or unparsable
  file), it prints one warning: credentials that OMP sealed in the OS keyring are not readable in the session; set
  `auth.encrypt: false` and start host OMP once. The launch continues. The check runs only when `omp_state` resolves,
  and only in `omp-safe`; the other products never read OMP's `config.yml` at launch. It uses the same YAML module as
  section 6.
- The launcher never forwards the host keyring or its D-Bus session into the container.
- Keys supplied through environment variables or `~/.omp/agent/.env` are not stored in `agent.db` and are unaffected.

`omp-safe -- --profile work` creates a container-local profile that disappears with the container. Named host profiles
are not shared.

The shared agent directory holds content that host OMP acts on: extensions, hooks, tools, MCP server commands,
`config.yml`, `.env`, and the host's own cache under `~/.omp/agent/cache`. A session process can change all of it,
exactly as it can change Claude's hooks in `~/.claude`. For example, a line in `~/.omp/agent/.env` is applied by the
next host OMP, and a script placed in the host cache is preloaded by host OMP. This is the accepted trust level of
every product state mount; the cache move above does not change it.

### 3. Isolation from Host OMP Processes

Contract:

- No IPC endpoint, token, or discovery file of a host OMP process is reachable from the container through shared
  state, and none of a container OMP process is reachable from the host.
- Mechanism: the allowlist of section 2. In v19.4.9 every such file lives outside it:

| Path | What a live process publishes there |
| --- | --- |
| `~/.omp/run/daemon` | daemon socket, token, lock, database; also the touch endpoint and stream sockets |
| `~/.omp/run/collab-hosts` | collaboration host sockets and JSON files with bearer tokens |
| `~/.omp/run/tiny` | tiny-model worker sockets |
| `~/.omp/run/daemons/<hash>` | per-project runtime directory |
| `~/.omp/ssh-control`, `~/.omp/profiles/<name>/ssh-control` | SSH ControlMaster sockets |
| `~/.omp/update`, `~/.omp/profiles/<name>/update` | auto-update status, lock, and log |

- The agent directory holds no socket, IPC endpoint, or discovery file. Its `python-gateway` directory has no caller
  in v19.4.9.
- The container daemon, collaboration hosts, and workers are ordinary container processes. They are not
  session-manager registrations, so they do not extend container lifetime.
- `OMP_DAEMON_TCP` is never set by the launcher.

The isolation contract above is fixed. If an OMP release starts publishing an endpoint inside the agent directory or
the lease directory, this design must change before that release is supported.

### 4. Managed Installation and Updates

The Docker named volume `agents-safe-omp` is mounted at `/opt/agents-safe/omp`, read-only in every session:

```text
/opt/agents-safe/omp/bin/omp        the managed executable, a regular file
/opt/agents-safe/omp/manager.json   {"manager": "agents-safe", "name": "omp-safe update"}
```

OMP publishes one self-contained binary per platform on GitHub Releases of `can1357/oh-my-pi`: `omp-linux-x64` and
`omp-linux-arm64` (glibc). The same artifacts are served by OMP's build service with identical SHA-256 digests.

`make docker-build` and `omp-safe update` run `/usr/local/bin/omp-safe-update` in an ordinary attached container with
the volume read-write. The updater:

1. writes `manager.json` when it is missing or differs, so a run that stopped early is repaired by the next one;
2. reads the latest release of `can1357/oh-my-pi` from the GitHub releases API;
3. selects the asset `omp-linux-<arch>` for the container architecture and its published `sha256` digest;
4. stops if the installed binary already reports that release's version: `omp --version` prints `omp/<version>`, and
   the release tag is `v<version>`; the bare versions are compared;
5. downloads the asset, verifies its SHA-256, and fails without replacing anything on a mismatch or a missing digest;
6. stages the binary inside the volume, runs `--version` on the staged file, and only then atomically replaces
   `bin/omp`.

The updater needs only `curl`, `jq`, and `sha256sum`, which the image already has; no package is added. Updating the
volume does not restart active sessions; the next process start observes the new binary.

OMP looks for `manager.json` two directories above the real path of its executable. When it names a manager, OMP:

- skips the startup check for a newer version;
- never starts its background auto-update;
- answers `omp update` with "installed and kept up to date by omp-safe update".

`bin/omp` must therefore stay a regular file, not a symlink into another directory. No environment override is needed.

### 5. OMP MCP Endpoints

OMP's global MCP config becomes a fourth trusted source for [Host MCP Access](host-mcp-forwarding.md):

- source: `mcpServers` in `~/.omp/agent/mcp.json` and in `~/.omp/agent/.mcp.json`, the two user-level files OMP reads,
  in that order;
- one definition per name, by OMP's own rule: when both files define a server name, the `mcp.json` entry owns it,
  even when that entry is disabled or is not an HTTP server, and the `.mcp.json` entry is ignored. The two entries are
  never merged;
- eligible entries: loopback HTTP URLs, under the same rules as the Codex, Claude, and Cline entries. The transport
  follows OMP's inference: a `type` of `http` or `sse` is remote, and any other present `type` is stdio for OMP; with
  no `type` (absent or `null`), an entry with a non-empty `command` is stdio, even when it also has a `url`, and any
  other entry uses its `url`;
- a `url` that contains `${` is OMP's environment expansion, which the launcher does not perform: the entry is not
  forwarded. It never fails preflight, so valid OMP input cannot block any product's launch. One warning names the
  entry when the URL could be a loopback one. A URL that parses and names a host that contains no `${` and is not a
  loopback host is skipped silently, because it would never be forwarded anyway;
- active entries, by OMP's own rule: a server is skipped when it is listed in `disabledServers`; otherwise it is
  active unless `enabled` is false and the server is not listed in `enabledServers`. Both lists are read from
  `mcp.json` only, never from `.mcp.json`, and apply to the servers of both files. `enabled` follows OMP's forms: a
  boolean, or the strings `"true"`, `"1"`, `"false"`, `"0"` compared without regard to case; any other value is
  ignored and leaves the server active, and never fails preflight;
- banner names: `omp:<server>`;
- `--no-host-ports` skips this source with the others.

A missing, empty, or blank file contributes nothing, and so does valid JSON whose top level is not an object: OMP
ignores both, so neither fails preflight. An unreadable or unparsable file fails preflight, as for the other trusted
sources. Project-level OMP config (`.omp/mcp.json`, root `.mcp.json`), MCP servers inside OMP plugins, and the other
tools' project configs that OMP reads never widen host loopback access.

A new or changed endpoint in this file reaches a live session only through a new session, as for every other MCP
source; see [Growing the Forwarded Set of a Live Session](host-port-growth.md).

### 6. OMP Ports in `agents-safe init`

OMP often talks to a model server or a helper service on the host's loopback. `agents-safe init` finds those ports in
the host's OMP configuration and proposes them as `[host_ports]` entries, so the developer does not copy them by hand.
A launch never forwards a port from these files; the ports reach a session only through the launcher's own
configuration. `omp-safe` reads them at launch only to report the ports `--update` would add
([Boundaries](#boundaries-and-non-goals)).

Example, host `~/.omp/agent/models.yml`:

```yaml
providers:
  strata:
    baseUrl: http://127.0.0.1:47831/v1
    api: openai-completions
```

A worktree without `config.toml` (output about the other generated files is left out):

```text
$ agents-safe init
Initialized /work/project/.agents-safe
Host ports from OMP configuration: strata = 47831 (~/.omp/agent/models.yml)
```

```toml
[host_ports]
ollama = 11434
strata = 47831
```

A worktree whose `config.toml` already exists:

```text
$ agents-safe init
Initialized /work/project/.agents-safe
Existing config.toml preserved; host cache snapshot unchanged.
Updates available for .agents-safe/config.toml:
  host_ports: strata = 47831
Run "agents-safe init --update" to apply them.
```

`agents-safe init --update` then adds `strata = 47831` to the file; see
[Configuration Updates](project-launcher-configuration.md#7-configuration-updates).

Sources, all read on the host, and only those a session's OMP also reads. Init proposes from them; a launch never
forwards from them and reads them only for the gap report ([Boundaries](#boundaries-and-non-goals)):

- model providers: `providers.<name>.baseUrl` and `providers.<name>.models[].baseUrl` in `~/.omp/agent/models.yml`,
  or `models.yaml` when only that exists;
- endpoint variables: `OLLAMA_BASE_URL`, `OLLAMA_HOST`, `LM_STUDIO_BASE_URL`, `LLAMA_CPP_BASE_URL`,
  `LITELLM_BASE_URL`, `BIFROST_BASE_URL`, `HINDSIGHT_API_URL`, `SEARXNG_ENDPOINT`, `ANTHROPIC_BASE_URL`, and
  `OPENAI_BASE_URL`, resolved the way OMP resolves them: the first file that sets a key to a non-empty value wins,
  worktree `.env` first, then `~/.omp/agent/.env`; OMP applies a file value only while the variable is still empty,
  so an empty worktree value does not hide the agent directory value. As in OMP, `OLLAMA_HOST` is read only when
  `OLLAMA_BASE_URL` is empty. OMP on the host also reads `~/.omp/.env` and `~/.env`, but a session sees neither, so
  a port named only there would be forwarded and never used.

Candidates:

- Eligible: an `http` or `https` URL, or a bare `host:port` for `OLLAMA_HOST`, whose host is `localhost`, `127.0.0.1`,
  or `::1`. These are the addresses a `[host_ports]` entry serves: it listens on `127.0.0.1` and `::1` in the
  container and dials `localhost` on the host. The path is ignored.
- Another loopback address, such as `127.0.0.2`, is not proposed: an entry would not serve it. Init prints a warning
  that names the source and the address.
- Other values are ignored silently. A value written as an OMP `!command` or an unexpanded `${VAR}` is ignored; init
  never runs a command.
- One port, one candidate: when several sources name the same port, the first in source order (providers in file
  order, then variables in the order listed above) keeps it.
- Names: a provider keeps its name, lowercased, with every character outside `[a-z0-9_]` replaced by `_`. An
  endpoint variable has a fixed name: `ollama`, `lm_studio`, `llama_cpp`, `litellm`, `bifrost`, `hindsight`,
  `searxng`, `anthropic`, `openai`. A name already taken by a different port gets a numeric suffix.
- Only addresses are read. API keys, headers, and other values in these files never enter the output.

The proposal is validated the way a launch from the same terminal would validate it:

- The effective set is what a launch in this worktree forwards today: the `config.toml` section, else the
  `common.toml` section, else the built-in `ollama = 11434`, after the built-in port yields to a colliding MCP
  endpoint ([Host Port Forwarding](host-port-forwarding.md#5-explicit-requests-and-the-built-in-default)).
- Init resolves the MCP union from the trusted MCP sources, as a launch does, and checks every candidate against it
  and against the effective set with the launch's listener-collision rule.
- A candidate whose port is already in the effective set adds nothing.
- Checks use the entry that would be written, not the address the source spelled: a `[host_ports]` entry is always
  the endpoint `localhost:P`, whatever the source host was. The MCP endpoint's host therefore decides:
  - MCP endpoint at `localhost:P`: the candidate is proposed. A launch merges the two, and only the `[host_ports]`
    entry can grow a live session, because discovered MCP endpoints wait for a new session
    ([Growing the Forwarded Set](host-port-growth.md)).
  - MCP endpoint at `127.0.0.1:P` or `[::1]:P`: the entry would collide with it. When the candidate's own address is
    that same literal, the MCP endpoint already serves it on a cold start, and the candidate is skipped without a
    warning. Otherwise it is skipped with a warning that names both.
- A built-in port that is omitted today because of an MCP collision is not written into the proposal; written there,
  it would become an explicit entry and fail the launch.
- Existing explicit entries are kept as they are.
- The proposed section is the effective set plus every accepted candidate. It is complete, because a `config.toml`
  section replaces both the `common.toml` section and the built-in port.

A written section makes every port it lists an explicit requirement, `ollama` included. A launch that has to create
the host port channel and cannot (no usable `XDG_RUNTIME_DIR`, or a socket path over the limit) then fails, where the
built-in port alone would only warn. Init therefore runs the launch's no-channel check first.

Init proposes nothing, and is silent, when:

- the `omp_state` role does not resolve for this worktree: a host without OMP or the XDG layout, where the host
  default does not offer the role, or, for a `config.toml` that init is writing or that a launch loads, a
  configuration without the role. A session's OMP would not read these files, and a variable such as
  `OPENAI_BASE_URL` in the worktree `.env` may belong to another tool or to a service that runs in the session
  itself. Discovery reads no OMP source then;
- the developer turned forwarding off: `no_host_ports` resolves to true, or, on the same paths, the configuration
  omits the `host_mcp_channel` mount role.

For an existing `config.toml`, an omitted role the host default offers is an available update (see below), so
discovery runs over the configuration with that role added: an omitted `omp_state` makes init read the OMP sources,
and an omitted `host_mcp_channel` does not silence discovery. The ports found are offered together with the role. A
role whose addition a launch would reject is dropped, and discovery runs without it.

Init also proposes nothing for the reasons below. Each is a skip:

- the configuration does not load or resolve, or the host cannot be resolved;
- the no-channel check fails in this terminal;
- a trusted MCP source cannot be read or parsed: the collision check would be incomplete. A launch fails on the same
  file;
- the MCP endpoints collide with each other: a launch that creates a session would fail on them, so no entry written
  here could make it work;
- an explicit `[host_ports]` entry of the effective set collides with an MCP endpoint: a launch fails on it, and a
  proposal that keeps the entry would keep that failure. A colliding built-in port is not this case; it yields to
  the endpoint, as above.

A skip says why in one line, but only when it hid a port: OMP configuration names at least one loopback port candidate
that the worktree's effective `[host_ports]` set does not already forward. Init reads the candidates for this check
(from the `omp_state` directory of the plan, or the host's OMP agent directory when the plan did not resolve; with
neither, there is nothing to read) and compares them by port with the effective set, or counts every candidate when the
configuration did not load. Candidate warnings are not printed in a skip. A skip that hid no port is silent, so a host
that does not use OMP never sees the line.

The line is `OMP host port discovery skipped: <reason>`, printed on standard output. Paths below the home directory
in the reason are written as `~/`.

Output:

- `config.toml` missing: init writes the proposed section into it with the other host-specific lists, and reports the
  ports it added and the file each came from, as `Host ports from OMP configuration: <name> = <port> (<file>), ...`.
- `config.toml` present: plain init never rewrites it. New ports are reported as an available update with the
  command that applies them, `agents-safe init --update`, together with any mount role the file lacks; see
  [Configuration Updates](project-launcher-configuration.md#7-configuration-updates). The update runs this discovery
  over the configuration with those roles added, so `omp_state` and the ports it reveals arrive in one step.
- Nothing new: no section is written and nothing is printed.
- When the effective set comes from `common.toml`, the message also says that the `config.toml` section replaces the
  tracked list: every launch then prints the existing override warning for `host_ports`, and a port added to
  `common.toml` later does not reach this worktree until it is copied.
- An unreadable or unparsable OMP source is a warning that names the file; init continues with the other sources.
- `common.toml` never receives `[host_ports]` from init: the ports belong to this host.

The missing-file path writes ports taken from files a session can edit (`models.yml`, `.env`) and reports them in
one line. This is the risk class of tech-debt item TD-10, recorded there.

Statements of other documents that change with this design:

- [Host Port Forwarding](host-port-forwarding.md): "No discovery of ports from product configuration" becomes
  discovery at init time and in a config-less launch, which `omp-safe` also repeats with a `config.toml` to report a
  gap; "Product and repository
  configuration other than the launcher's own two files never selects a host port" becomes: only the launcher's own
  two files select a host port, and `agents-safe init` may propose entries for them from OMP configuration; "Generated
  files: `agents-safe init` writes the section into neither file" becomes: init writes it into `config.toml` only,
  from this discovery.
- [Project Launcher Configuration](project-launcher-configuration.md):
  - section 1: `config.toml` holds the host-specific lists and, from init, a discovered `[host_ports]` section;
  - section 1: "discovery runs only when `config.toml` itself is missing" becomes: cache discovery runs only then,
    while OMP port discovery also runs on an existing `config.toml`, which init then loads to compute the effective
    set and reads the MCP and OMP files for;
  - the `[host_ports]` section: the second copy of "`agents-safe init` writes the section into neither file";
  - `HostCommonConfig` as the single source of the `config.toml` shape init writes, and the test that the generated
    file holds only mounts and caches: the shape gains the optional `[host_ports]` table.
- A launch without `config.toml` runs this discovery over the in-memory default and forwards what it finds, so the
  config-less launch default stays identical to what init writes, as for product MCP endpoints. With
  `--no-host-ports` it skips the discovery.

Discovery lives in `internal/launchcli/`, next to the init generator, so it can call the launcher's set resolution
and collision rules without an import cycle. Parsing `models.yml` and the `auth.encrypt` check of section 2 use the
Go module `go.yaml.in/yaml/v3`, approved by the owner on 2026-12-07; see [Dependencies](../dependencies.md).

### 7. Shared Session Contract

Every cold session receives all four executable volumes and all resolved state mounts, so the creating product never
determines whether another can join.

The new implicit volume, the new `omp_state` role, and its launcher-derived lease bind increment the fingerprint
`schema_version`. Every container created by an older launcher becomes incompatible once, through the normal mismatch
path. The optional `omp_plugins` role joins the resolved state mounts the same way; it is absent only where `omp_state`
is, so the shared-session invariant still holds.

## Boundaries and Non-Goals

- Ollama itself, its models, and its bind address are host-owned. Forwarding a host loopback port is owned by
  [Host Port Forwarding](host-port-forwarding.md); this design only proposes entries for it at init time. Codex,
  Claude, and Cline model settings are not read.
- A launch with `config.toml` never forwards a port from OMP configuration. `omp-safe` runs the proposal of
  section 6 over the configuration `agents-safe init --update` extends, the layered one before the invocation's
  overrides, and reports the ports it would add, named as it would write them, as one item of the configuration-gap
  block ([Configuration Updates](project-launcher-configuration.md#7-configuration-updates)). The Fix line clears the
  item, unless `config.toml` writes `host_ports` as an inline table or dotted keys; `--update` then refuses and
  prints the entries to add by hand:

  ```text
    - OMP configuration names host ports this worktree does not forward: strata = 47831 (~/.omp/agent/models.yml)
  ```

  A provider added after init reaches a session only after the developer adds its port, by hand or with
  `agents-safe init --update`. A candidate the proposal leaves out is no gap: a port already forwarded, a port an MCP
  endpoint holds (served already, or colliding), and every case where discovery proposes nothing (`omp_state` not
  shared, forwarding turned off for the invocation or in the configuration, no usable runtime directory). A launch
  that forwards nothing (`--no-host-ports`, `common.no_host_ports`, an omitted `host_mcp_channel` role) or does not
  share `omp_state` reads no OMP file for ports. `agents-safe init` reports why it does not add one;
  the launch's own diagnostics report what would fail the launch.
- Host OMP plugins are shared read-write. Named profiles, the root `~/.omp/.env`, and worktrees under `~/.omp/wt`
  are not shared.
- `omp gc` is a host-only operation. Its lock in the agent directory holds a process ID, and a container has its own
  process ID namespace, so a session `omp gc` would break a live host lock. It is not supported through `omp-safe`.
- OMP's approval modes are OMP's business. The launcher adds no approval flags; the container is the boundary.
- OMP's browser tool, Python kernel, and local tiny models depend on runtimes the image may not carry (Chromium,
  Python, ONNX libraries). Making them work is not part of this design.
- OMP's `/collab` relay, its auth broker (`auth.broker.url`), and MCP servers defined inside OMP plugins are not
  forwarded; they are ordinary network traffic under the existing network policy.
- The XDG layout of OMP state on the host, and host `PI_CONFIG_DIR`, `PI_CODING_AGENT_DIR`, and `OMP_PROFILE`, are
  not supported. Host OMP older than 19.0.1 does not share session leases with a session.
- macOS and musl builds are not installed; the image is Ubuntu (glibc) on amd64 or arm64.

## Test Plan

- Launch port gap: with `omp_state` shared, a `models.yml` loopback port missing from `[host_ports]` is an item of
  the gap block; a port forwarded under another name and disabled forwarding are not.
- Command tests: argv precedence, `[omp].arguments`, update dispatch without Git or Sysbox, exit codes; the
  `auth.encrypt` warning for `false` (none), `true`, a missing key, a missing file, an unparsable file, a string
  value, the flat key `"auth.encrypt"`, `config.yaml` used only when `config.yml` is absent, and `OMP_AUTH_ENCRYPT`
  from the environment or `~/.omp/agent/.env` overriding the file; no check when `omp_state` is absent.
- Resolver tests: `omp_state` present, absent, and omitted from a full mount snapshot; on an XDG host (variable set and
  `<value>/omp` present) treated as absent by the default resolver, and an explicit snapshot entry failing with the XDG
  cause; `~/.local/share/omp` with the variable unset not counted as XDG; the variables taken from `~/.omp/agent/.env`,
  `~/.omp/.env`, and `~/.env` in that order after a non-empty launcher value, an empty value falling through; one
  serialized entry; the lease bind derived only with the role, from the canonical `~/.omp` when the whole directory or
  only `~/.omp/agent` is a symlink; no other `~/.omp` path mounted.
- Host-MCP tests: both user files; `disabledServers` and `enabledServers` read from `mcp.json` only and applied to
  the servers of both files; one name in both files (the `mcp.json` entry wins, a disabled or stdio one included);
  OMP's transport inference, including `command` with `url` and no `type`; an empty or blank file and a non-object
  top level contributing nothing without failing preflight; `enabled` as a boolean, as each string form in any case,
  and as another value (server stays active, no preflight failure); with and without `enabledServers`;
  `disabledServers` winning over `enabledServers`; a `${...}` URL skipped, never failing preflight, and warned
  about only when its host is unknown or loopback; deduplication across all four products; collision and parse
  failures.
- Init discovery tests: `localhost`, `127.0.0.1`, `::1`, and a `127.0.0.2` warning; non-loopback values; bare
  `OLLAMA_HOST`; provider and model `baseUrl`; `.env` precedence over the two files, an empty value not hiding a later
  file's value, and `~/.omp/.env` and `~/.env` not read; `!command` and `${VAR}` values ignored; one port named by two
  sources; name sanitizing and suffixes; ports already in the effective set; candidates at `localhost`, `127.0.0.1`, and
  `::1` against an MCP endpoint at `localhost:P` (all proposed, merged on a cold launch, grown into a live session); a
  candidate against an MCP endpoint at the same literal address (skipped silently) and at a different literal (warned,
  skipped); a built-in port shadowed by an MCP endpoint left out of the proposal; for the proposal itself, no
  `omp_state`, no channel, `no_host_ports`, an omitted channel role, and an unreadable MCP source (no proposal, no
  OMP source read without `omp_state`); an existing `config.toml` without `omp_state` or `host_mcp_channel` (the
  role offered with the ports discovery finds once it is added); the `common.toml` override note; a missing
  `config.toml` (written) and a present one (loaded, printed, untouched); an unparsable `models.yml` (warning); and
  no secret from any source in the output.
- Docker request tests: read-only `agents-safe-omp` volume, `XDG_CACHE_HOME`, the lease bind, and the fingerprint
  schema bump.
- Bootstrap tests: `<home>/.omp`, `<home>/.omp/run`, `<home>/.cache`, and `<home>/.cache/omp` owned by the host user;
  a root-owned directory given to the host user, one owned by another user or by the host user left untouched, and a
  read-only file system skipped on create and on ownership change; the managed user creates a directory under
  `<home>/.omp/run` and a sibling under `<home>/.cache`.
- Updater probe in ordinary Docker: a digest mismatch aborts without replacing the binary; a staged binary that fails
  `--version` is not installed; a current binary with a missing or wrong `manager.json` is repaired without a
  download; the installed binary runs `--version`.
- Sysbox smoke tests: OMP state round-trip through `~/.omp/agent`; read-only installation; `omp update` in a session
  refused with the manager message; sockets created on the host under `~/.omp/run/daemon` and `~/.omp/ssh-control`
  not visible in the container; a container daemon, started by `omp ps info` without credentials, present under
  `<home>/.omp/run/daemon` in the container and absent from host `~/.omp`; a session lease held on the host visible in
  the container; and `omp-safe` joining a `codex-safe` container. No credential-free OMP command stages a cache file
  in v19.4.9: touch-hook files are staged only for tool runs in an agent session. The smoke test therefore asserts
  only that host `~/.omp/agent/cache` stays absent; the cache move rests on the Docker request test of
  `XDG_CACHE_HOME` and the bootstrap test of `<home>/.cache/omp`.

## Where the Code Lives

- `cmd/omp-safe/`: public launch and update dispatch.
- `internal/cli/`: shared parsing, product argv selection, and the configuration-gap block with its wait for Enter.
- `internal/launchcli/`: OMP port discovery (`omp_ports.go`), next to the init generator, for init and the
  config-less launch; the launch's OMP port gap (`omp.go`, `OMPGaps`), wired by `cmd/omp-safe` through
  `DependenciesWithGaps`; `init --update` (`config_update.go`).
- `internal/launcher/projectenv/`: the `[omp]` schema, overlays, and the `omp_state` role.
- `internal/launcher/`: `omp.go`, `installation_update.go`, OMP state and lease binds, and exec environment.
- `internal/launcher/hostmcp/`: OMP MCP config source.
- `internal/container/`: ownership of the container-local OMP and cache directories in bootstrap.
- `container/omp-safe-update`, `container/Dockerfile`: updater and session environment.
- `tests/smoke/`: real Docker/Sysbox boundary.
