# Dependencies

Ask for explicit owner approval before adding a runtime, build, test, container, or documentation dependency.

## Go Dependencies

- Keep `go.mod` and `go.sum` synchronized.
- Prefer the standard library when it keeps the implementation clear and maintainable.
- Explain the ownership, security, and maintenance reason for every new module.
- Run `go mod tidy` only when the dependency graph intentionally changes, then review the complete diff.

## Go Tooling Dependencies

- Keep Go developer tools in the nested `tools` module so their dependency graphs do not affect the application
  module.
- Add tools with a pinned version through `go get -tool -modfile=tools/go.mod <package>@<version>`.
- Install all declared tools into the ignored project-local `bin/` directory with `make install-tools`.
- Run tools through repository Make targets backed by `bin/`; do not require or prefer a global installation.
- If the tooling graph needs normalization, run `go -C tools mod tidy`; do not run root-level `go mod tidy` with
  the tools modfile because it resolves application packages as though they belonged to the tooling module.
- Do not update a tool's transitive dependencies independently of its pinned release.

### Approved Tools

- `github.com/golangci/golangci-lint/v2/cmd/golangci-lint` v2.12.2 — approved by the owner on 2026-07-17 for the
  repository-wide Go lint gate. Its dependency graph is isolated under `tools/` because it is build-time tooling,
  not an application dependency.

### Approved Modules

- `github.com/BurntSushi/toml` — approved by the owner on 2026-07-17 for
  [Host MCP Access](design-docs/host-mcp-forwarding.md). It parses the user-authored `config.toml`
  during launcher preflight, where a hand-rolled scanner over dotted keys, inline tables, and
  multi-line strings would be a correctness liability. It is a TOML 1.1.0 parser with no transitive
  dependencies, chosen over the faster `pelletier/go-toml/v2` because it is the smaller parser and
  this code runs once per launch in the launcher's trusted computing base. The smoke module carries
  it as an indirect dependency because it imports the launcher packages that use it.

- `go.yaml.in/yaml/v3` v3.0.6 — approved by the owner on 2026-12-07 for
  [Safe OMP Integration](design-docs/omp-safe.md). It parses the user-authored OMP files `config.yml` and
  `models.yml`, where the `auth.encrypt` check and the port discovery of `agents-safe init` need real YAML (nested and
  flat keys, quoting, anchors) that a hand-rolled scanner would get wrong. It is used only by
  `internal/launcher/ompconfig`, runs on the host in the launcher and in `agents-safe init`, and has no runtime
  dependency beyond the standard library. The smoke-test module lists the same version as an indirect requirement,
  because it imports `internal/launcher`.

- `github.com/spf13/pflag` v1.0.10 — approved by the owner on 2026-07-18 for application CLI parsing. Its explicit
  `FlagSet.Changed` state preserves whether `--image` was supplied even when its value equals the default, without a
  manual visit over parsed flags. Both parsers disable interspersed parsing so command arguments retain the previous
  boundary.

## Container Dependencies

Pin base images and downloaded binaries as required by the owning design. Preserve checksum verification for remote
artifacts. Do not add packages merely for local convenience without documenting why they belong in the runtime image.

### Approved Runtime Packages

- `dnsutils`, `file`, `iproute2`, `jq`, `lsof`, `netcat-openbsd`, `procps`, `sqlite3`, `unzip`, and `xz-utils` —
  approved by the owner on 2026-07-22 for evidence-based work inside managed sessions. Together they provide
  structured JSON and SQLite inspection, process and socket visibility, IP/DNS/TCP diagnosis, file identification,
  and common archive extraction without adding project-specific language toolchains or linters. The Cline updater
  `container/cline-safe-update` also uses `jq` to read the npm registry's package metadata.

- `curl` — approved by the owner on 2026-07-21 for product update commands. Isolated maintenance containers use it to
  download the official OpenAI and Anthropic installers and their release assets, and the Cline updater
  `container/cline-safe-update` uses it to download npm registry metadata and the Cline release tarball. It is not
  used during normal session startup.

- `docker-buildx` — approved by the owner on 2026-07-17 for the project-environment image-build contract and
  repository Docker validation inside a managed session. Ubuntu 24.04 packages it as the Docker Buildx CLI plugin;
  it selects the BuildKit backend that provides Dockerfile architecture arguments required by the base image.

- Project Go toolchain — approved by the owner on 2026-07-17 for this repository's
  `.agents-safe/Dockerfile`. It copies Go 1.26.0 from the same digest-pinned image used by the session-builder stage;
  no compiler packages or system build tools are installed into the shared runtime image.

### Approved Runtime Update Channel

- OpenAI's standalone installer at `https://chatgpt.com/codex/install.sh` owns routine Codex updates in the
  `agents-safe-codex` volume. `make docker-build` invokes it after building the local image, and an explicit
  `codex-safe update` invokes it later without rebuilding. Both intentionally resolve the current official Linux
  release and rely on the installer's release checksum verification. No update runs automatically at session startup.

- Anthropic's native installer at `https://claude.ai/install.sh` owns routine Claude Code updates in the
  `agents-safe-claude` volume. `make docker-build` invokes it after the Codex updater, and an explicit
  `claude-safe update` invokes it later without rebuilding. The installer selects the current official Linux release
  and verifies its published manifest checksum. Project sessions disable background self-update and mount the volume
  read-only.

- The npm registry at `https://registry.npmjs.org` owns routine Cline updates in the `agents-safe-cline` volume,
  approved by the owner on 2026-12-04. `container/cline-safe-update` reads the `latest` dist-tag of the `cline`
  package, downloads the matching `@cline/cli-linux-<arch>` tarball, verifies it against the registry's
  `dist.integrity` SHA-512, and installs it into the volume. `make docker-build` invokes it after the Claude
  updater, and an explicit `cline-safe update` invokes it later without rebuilding. No update runs automatically at
  session startup. Neither `npm` nor Node is installed.

- GitHub Releases of `can1357/oh-my-pi` own routine OMP updates in the `agents-safe-omp` volume.
  `container/omp-safe-update` reads the latest release through the unauthenticated GitHub API, downloads the
  `omp-linux-<arch>` asset, verifies it against the SHA-256 digest GitHub publishes for that asset, and installs it
  into the volume. `make docker-build` invokes it after the Cline updater, and an explicit `omp-safe update` invokes
  it later without rebuilding. No update runs automatically at session startup. It needs only `curl`, `jq`, and
  `sha256sum`, which the image already has.

### Approved Smoke-Only Images

- `ghcr.io/astral-sh/uv:0.8.14-python3.13-bookworm-slim@sha256:5b651a2084b59293d8a9327a5b91b2779c955ebeac9bfd40f95fe91e9bc06c43`
  — approved by the owner on 2026-07-21 for the real Sysbox uv-cache tests. It provides the pinned uv/Python
  toolchain only through a temporary test project image; it must not be added to `container/Dockerfile`.
  On 2026-12-09 the owner also approved running the image's static `uv` binary natively on the developer host in
  `TestSysboxUVHostCacheReuse`: the test copies it out of the image through the Moby client, so the host side uses
  the same uv release as the container instead of whatever uv the host has installed.

## Documentation Tooling

The Mermaid validator keeps its npm dependencies inside a Docker build under `harness/mermaid-check/`. The link
validator runs inside its own Python image under `harness/doc-links-check/` and uses only the standard library.
Neither validator requires host-side Python or npm dependencies.
