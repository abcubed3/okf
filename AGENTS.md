# AGENTS.md

Instructions for developers and coding agents working in `abcubed3/okf`.

## Overview

- **Project**: `okf` (`github.com/abcubed3/okf`), the Go CLI, library packages, MCP server, and WASM playground for the Open Knowledge Format.
- **Layout**: `cmd/` (`okf`, `okf-wasm`), `internal/` (CLI commands), `pkg/` (parser, validator, assembly, sync, harvester, MCP server, project config, etc.), `skills/` (embedded agent skills), and `scripts/` (installer and cross-repo dispatch scripts).

## Validation Commands

Run from the repository root before opening or updating a pull request:

- `task lint` — runs `go vet ./...`, `go fmt ./...`, and `go fix -diff ./...`.
- `task test` — runs unit tests (`go test ./... -v`).
- `task build` — builds `./okf` with version, commit, and build date metadata.
- `task build:wasm` — builds the WebAssembly playground binary into `dist/wasm/`.
- `task benchmark` — runs micro-benchmarks with memory allocations.
- `sh ./scripts/test_install.sh` — tests the installer script.
- `sh ./scripts/test_dispatch_site_installer.sh` — tests the `okf-site` dispatch script.

## Version Control (`jj`)

- This repository uses **colocated Jujutsu (`jj`) + Git** (`.jj/` alongside `.git/`).
- Prefer `jj` over raw `git` for day-to-day VCS operations: `jj status`, `jj diff`, `jj log`, `jj new`, `jj describe`, `jj commit`, `jj bookmark`, `jj git fetch`, and `jj git push`.
- Always pass `--no-pager` in non-interactive or agent shells (e.g., `jj --no-pager status`).
- **Standard PR workflow**:
  1. `jj --no-pager git fetch`
  2. `jj --no-pager new main -m "describe your change"`
  3. Edit files and run validation commands.
  4. `jj --no-pager bookmark create <name> -r @` (or `jj --no-pager bookmark set <name> -r @`)
  5. `jj --no-pager git push --bookmark <name>`
- **Keep `.git/` colocated**: Do not delete `.git/`. `jj` keeps it synchronized for Go VCS stamping, GoReleaser, and GitHub Actions.
- **Releases**: Use `task release:status` and `task tag:patch` / `task tag:minor` / `task tag:major` / `task tag -- vX.Y.Z`. In colocated `jj` mode, `task tag*` requires an empty working copy `@` (unless `FORCE=true`), creates an annotated Git tag on `@-`, and runs `jj git import` to sync the tag into `jj`.
