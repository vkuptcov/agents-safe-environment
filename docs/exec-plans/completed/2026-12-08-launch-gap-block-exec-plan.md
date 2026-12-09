# Launch Configuration-Gap Block Execution Plan

Status: completed

Created: 2026-12-08

Design: [Project Launcher Configuration, section 7](../../design-docs/project-launcher-configuration.md#7-configuration-updates)
(the configuration-gap block) and [Safe OMP Integration](../../design-docs/omp-safe.md#boundaries-and-non-goals).

Scope: `internal/cli/`, `internal/launchcli/`, `cmd/omp-safe/`, tests; the design docs are already updated.

## Objective

A launch whose host configuration is not fully connected shows the gaps in one block right before Docker work,
waits for Enter on an interactive terminal, and repeats the block after the session ends, so the notice is not lost
among build logs and the agent's full-screen interface.

## Done Criteria

- The block copy, order, colour, wait, cancel exit statuses, and repeat match section 7 exactly.
- Gap items are no longer printed as separate warning lines; the old `run "agents-safe init --update" to add mount
  roles` line is gone; the OMP port item has no `; run ...` suffix.
- Gates pass: `gofmt`, `go vet ./...`, `make test`, `make lint`, `make check-docs`.

## Phases

### Task 1: Gap block

Status: done

- [x] Tests first (see Implementation Decisions), then implement; commit `Show configuration gaps in one block and
  wait for Enter before launch`.

## Implementation Decisions

- `cli.Config.Warnings` stays for ordinary product warnings (OMP credentials). Product gap items arrive in
  `cli.ResolvedConfig.Gaps`, filled by the `launchcli.ProductGaps` hook that `launchcli.DependenciesWithGaps`
  installs; `launchcli.OMPGaps` returns the port item, and `launchcli.OMPWarnings` returns only the credential
  warning. `cmd/omp-safe` wires both.
- Gap items = `DegradationMessage` of each `resolved.Degradations` role (canonical order), then `resolved.Gaps`.
  The product's absent state role (`AppendAbsentDegradation`) keeps its warning line.
- Order in `cli.Run`: degradation warnings for non-gap roles, `resolved.Warnings`, `cfg.Warnings`, then the block,
  then the wait, then `NewLauncher`/`Launch`; after `Launch` returns (success or error, error line first) print the
  block again without the prompt line.
- Interactivity: stdin and stderr both character devices (`os.File.Stat` and `fs.ModeCharDevice`; no new
  dependency). Test seam: `cli.Dependencies.Terminal`, a `cli.Terminal` with `Stdin io.Reader` and
  `Interactive func() bool`, nil members meaning the process defaults.
- Wait: read stdin one byte at a time until `\n` (no buffered over-read that would eat input meant for the agent).
  `io.EOF` before `\n` → `<binary>: launch cancelled`, exit 1. Ctrl-C: the default SIGINT disposition already ends
  the process before any Docker work; exit status 130 is the shell's; no handler needed. Verify no signal handler is
  installed before this point.
- Colour: header line wrapped in `\x1b[1;33m` ... `\x1b[0m` only when interactive.

## Validation Gates

`gofmt`, `go vet ./...`, `make test`, `make lint` (with the scratch cache env), `make check-docs`. Review: Fable and
Codex Astra over the commit.

## Progress Notes

- 2026-12-08: plan created; owner chose the block with a pause until Enter.
- 2026-12-08: Task 1 implemented. Interactivity uses the existing `internal/terminal.IsTerminal` (TCGETS) instead
  of `fs.ModeCharDevice`, so `/dev/null` and other non-terminal character devices do not wait; the default also
  requires Run's stderr writer to be an `*os.File`. `launchplan.AppendAbsentDegradation` and
  `cli.ResolvedConfig.UpdateCommand` lost their only callers and were removed.
- 2026-12-08: implemented in 3b37f06; review by Fable and Codex Astra, fixes in 3a35fbf; findings and responses in
  `docs/reviews/feature-review/2026-12-07-omp-safe-design-review.md` (Launch Configuration-Gap Block Review).
- 2026-12-08: simplified in 08df012 without a behaviour change; the interfaces above now carry the current names.
- 2026-12-08: 879a8f0 makes a launch without `config.toml` forward the OMP ports `agents-safe init` would write
  (`launchcli.ProposeGeneratedHostPorts` over the in-memory default), so such a launch reports no port gap.
- 2026-12-08: final review of 6164302..08df012 by Fable and Codex Astra; fixes in the commit `Address final review of
  configuration updates and launch gaps`. The port gap is judged on the layered configuration before the
  invocation's overrides (`launcher.ResolvedProjectConfig.Layered`), so `--no-host-ports=false` over
  `common.no_host_ports = true` no longer reports a gap `--update` cannot clear; `ProductGaps` receives the whole
  `launcher.ResolvedProjectConfig`; one predicate (`ompPortSources`) decides for the gap and the proposal whether
  OMP files are read; a config-less `--no-host-ports` launch skips OMP port discovery; `cmd/omp-safe` builds its
  dependencies in a tested `dependencies()`. Findings and responses:
  `.superpowers/sdd/2026-12-08-config-updates-exec-plan/final-all-fix-report.md`.
- 2026-12-09: owner accepted after `make test-smoke-go` and a real host launch passed; moved to `completed/`.
