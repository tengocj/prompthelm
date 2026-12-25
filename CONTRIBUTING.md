# Contributing to PromptHelm

Thanks for helping improve PromptHelm. Keep changes small, verifiable, and
consistent with the existing package boundaries and terminal style.

## Development setup

- Go 1.24+
- macOS or Linux
- `git` on PATH for tests and Git evidence
- Optional real CLIs for manual checks: `codex`, `claude`, `opencode`

```sh
gofmt -l internal cmd
go vet ./...
go test ./... -count=1
go test -race ./... -count=1
go build ./...
```

Tests must use fake CLI scripts and sanitized fixtures; do not make paid model
calls, mutate real auth, or depend on personal credentials or paths.

## Project layout

- `cmd/prompthelm` — CLI entrypoint, noninteractive subcommands, PTY tests
- `internal/brief` — brief model, planner reply parsing, rendering, diffing
- `internal/event` — event types, usage, dedup keys
- `internal/state` — bounded run model, agents, tests, evidence
- `internal/planner` — Codex CLI, Claude Code, and offline demo adapters
- `internal/executor` — OpenCode adapter and synthetic demo executor
- `internal/routing` — deterministic Auto/manual executor-agent routing
- `internal/queue` — durable per-workspace FIFO follow-up queue
- `internal/keepawake` — optional macOS `caffeinate` controller
- `internal/proc` — safe process-group execution and line splitting
- `internal/git` — observed repo state, selective auto-commit, diffs
- `internal/storage` — atomic journals, transcripts, briefs, drafts, retention, paths
- `internal/settings` — validated settings, trust, project overrides
- `internal/redact` — sanitization, secret redaction, width/truncation helpers
- `internal/app` — service, doctor, context isolation, demo script
- `internal/tui` — Bubble Tea model, views, composer, theme, run activity
- `docs`, `scripts`, `.github` — public docs, local release checks, CI workflow
- `.opencode/skills` — project-local review skills:
  `terminal-ux-review`, `adapter-contract-testing`, `release-checks`

`bin/` and `dist/` are ignored local build outputs created by
`scripts/release-check.sh`; do not commit them.

## Before opening a change

1. Run the relevant skill workflow if you touched terminal UX, adapter
   contracts, or release tooling.
2. Run `scripts/release-check.sh` (or at least gofmt, vet, tests, race, build).
3. Run PTY tests: `go test ./cmd/prompthelm -run TestPTY -count=1`.
4. Run the offline smoke with no CLIs available:
   `env PATH=/nonexistent ./bin/prompthelm demo` and `doctor --json`.
5. Keep public files free of personal paths, provider IDs, tokens, logs, or
   generated binaries.

## Coding guidelines

- Prefer small, cohesive packages and standard-library solutions; pin/minimize
  dependencies.
- Keep a single Go binary; macOS and Linux are supported targets.
- Treat planner/executor output as untrusted data: sanitize control sequences,
  redact secret shapes, pass arguments as arrays, never use a shell string.
- Never silently enable unrestricted OpenCode permissions. `standard` omits
  `--auto`; noninteractive permission asks are auto-rejected with a hint.
- Approval is explicit; any change to prompt, model, agent, working dir,
  settings, trust, or context reconfirms approval.
- Git evidence must be observed, never assumed. Auto-commit only changed paths
  after a completed run and preserve pre-existing changes.
- No telemetry, no synthetic progress/completion/reasoning, no replaying
  mutations on resume.
- Update tests and docs with behavior changes.

## Commit style

Commits are focused and real. The initial build uses these Build-Step trailers
after a blank line:

```text
feat(core): ...
 
Build-Step: core (project and event model)
```

The six milestones are `core (project and event model)`, `planners (both
adapters)`, `executor (OpenCode)`, `terminal (working TUI and settings)`,
`verification (tests and fixes)`, and `docs (public documentation)`. Fix
commits are welcome.

## Questions and security

Open an issue for design questions. Report security issues privately as
described in [SECURITY.md](SECURITY.md).
