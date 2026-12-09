# Project configuration test helpers

Writes project launcher configuration files the way `agents-safe init` does, for tests of configuration updates in
the launch adapter and the `agents-safe` binary.

## Non-test files

- `configtest.go` — writes a config.toml snapshot that lacks some mount roles and carries extra text.
