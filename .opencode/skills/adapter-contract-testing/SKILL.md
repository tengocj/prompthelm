---
name: adapter-contract-testing
description: Contract-test PromptHelm planner and executor adapters against fake CLIs and hostile streams. Use when changing internal/planner, internal/executor, internal/app, or provider flags/parsing.
---

# Adapter contract testing (PromptHelm)

PromptHelm shells out to real CLIs, so contract tests must use deterministic
fake executables and sanitized fixtures. Never call paid models, mutate real
auth, or read credentials during tests.

## Planner adapter contract (Codex CLI, Claude Code, offline demo)

- Probe reports installed/version/auth from existing login state only; never
  runs an interactive login unless explicitly requested (`--login` / `l`).
- Login hint is actionable; missing CLI explains setup; only one planner is
  ever required, and the demo works with an empty `PATH`.
- Planning runs read-only/tool-restricted in a clean isolated directory that
  contains only selected context files at relative paths; verify the prompt
  payload and argument arrays (no shell string interpolation).
- Generated planner text is treated as data: parse JSON envelopes tolerantly
  (fenced/prose), reject missing objective, and never execute it.
- Cover option drift: `testdata/` help snapshots and flag detection; fail with
  an actionable error or fallback, never silently enable write tools.

## OpenCode executor contract

Use fake `opencode` scripts on a temp `PATH` that log their argv and emit JSONL:

- Model discovery strips ANSI/log noise, deduplicates, preserves multi-slash
  IDs (`provider/team/model`) and optional `#variant`.
- Agent discovery tolerates logs before/after the JSON array.
- `BuildRunArgs` is fail-closed on missing discovered flags, passes model and
  agent as separate args, keeps multi-slash model IDs intact, sends the exact
  prompt as one final argument, and only passes `--auto` in `auto` mode.
- Standard permissions omit `--auto`; non-interactive permission prompts are
  auto-rejected with a structured event and recovery hint.
- Parse `step_start`, `text`, `reasoning`, `tool_use`, `retry`, background
  wait, `error`, and `step_finish`; ignore unknown events; tolerate plain
  stdout. Normalize control sequences and redact secrets.
- Incomplete streams (exit 0 without `step_finish`), non-zero exits, missing
  CLI, and context cancellation produce distinct statuses (`incomplete`,
  `failed`, `cancelled`) and preserve session IDs.
- Duplicate events are deduped by `state.Run`; callback emission is safe when
  stdout and stderr are processed concurrently (`go test -race`).
- Resume passes `--session` and does not replay completed mutations; demo
  resume preserves the old session ID.

## Commands to run

```sh
go test ./internal/planner ./internal/executor ./internal/app -count=1
go test -race ./internal/planner ./internal/executor ./internal/app -count=1
```

Keep fixtures under `testdata/` sanitized: no personal IDs, home paths,
tokens, or provider credentials.
