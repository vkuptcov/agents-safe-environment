# Shared launcher CLI

Parses the common `codex-safe`, `claude-safe`, and `agents-safe` flags, discovers the selected Git project, builds its
launch plan, and delegates the command to the managed-container launcher. Each product binary supplies only its
command policy and user-facing configuration.

Before the launch it prints the warning lines, then the configuration-gap block: the omitted roles the host default
offers and the product's own gaps, with the `agents-safe init --update` command that adds them. When standard input
and standard error are terminals, it discards input typed ahead and reads standard input for the Enter that confirms
the launch. See [Configuration Updates](../../docs/design-docs/project-launcher-configuration.md#7-configuration-updates).

## Non-test files

- `cli.go` — shared flag parsing, dependency orchestration, warnings and the gap block, the wait for Enter, and
  exit-code propagation.
