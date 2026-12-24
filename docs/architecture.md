# PromptHelm architecture

PromptHelm is a Go 1.24 single-binary terminal application. It turns a user
conversation into an editable execution brief, gates execution on explicit
approval, and reports only observed evidence from OpenCode and Git.

## Package map

| Package | Responsibility |
|---|---|
| `cmd/prompthelm` | CLI entrypoint, flags, noninteractive commands (`doctor`, `demo`, `settings`, `runs`, `models`, `agents`, `connect`), PTY tests |
| `internal/app` | `Service` (paths/settings/run persistence/finalization), context isolation, doctor report, offline demo script, resume prompt helpers |
| `internal/brief` | Structured brief model, planner JSON reply parsing, rendering, editing, diff, validation |
| `internal/event` | Event types, usage merge helpers, dedup keys, hash |
| `internal/state` | Bounded persisted `Run` model: agents, events, tests, commits, changed files, usage |
| `internal/planner` | Planner adapter interface and Codex CLI, Claude Code, offline demo adapters; prompt builder and capability probes |
| `internal/executor` | OpenCode adapter (`opencode run --format json`), JSONL normalization, runtime model/agent discovery, demo executor |
| `internal/proc` | Arg-array subprocess runner with process-group cancellation, line splitting, bounded output |
| `internal/git` | Git observation snapshots, changed-file detection, commits since base, working diff, selective auto-commit |
| `internal/storage` | Path resolution, atomic restrictive file writes, run journal load/save/list, retention pruning, transcript storage |
| `internal/settings` | Validated global settings, project overrides, trust list, favorites, key bindings, atomic saves |
| `internal/redact` | Control-sequence sanitization, ANSI stripping/width helpers, secret redaction, bounded truncation |
| `internal/tui` | Bubble Tea model, onboarding, home, planning, brief, context, preview, approval, run, settings, and runs views, composer, theme, and activity rendering |

## Lifecycle

1. **Startup** — `settings` loads global config, resolves the workspace, and
   optionally overlays trusted repository settings. `doctor` probes planners and
   OpenCode without requiring either planner.
2. **Task & planning** — the user submits a task. Selected context files are
   copied into a clean temporary planner directory (only selected paths at
   relative paths; bounded by count/bytes). The chosen planner runs read-only
   and returns a structured JSON reply (questions or brief). The exact planner
   payload is viewable from `/preview`.
3. **Brief review** — the brief is editable (title, objective, scope,
   out-of-scope, constraints, ordered steps, acceptance criteria, tests, commit
   policy, assumptions) with revision via planner, diff, copy, save, and cancel.
   Generated text is always treated as data.
4. **Approval** — approval shows the exact final prompt, destination model,
   agent, working directory, permissions, auto-commit, planner/context. Any
   change (brief edit, revision, model, agent, working dir, settings, trust,
   planner, context) marks approval dirty and requires reconfirmation.
5. **Execution** — OpenCode runs with an argument array. `standard` permissions
   omit `--auto`; `auto` passes `--auto` only when configured. Stdout JSONL is
   normalized into run events; stderr permission auto-rejections become events
   with recovery hints. Cancellation signals the process group.
6. **Finalization** — for real runs, Git is observed against the pre-run
   snapshot: commits since base and working-tree changes are recorded as
   Git-verified. If auto-commit is enabled and the run completed with changes
   and no new commits, only the changed paths are staged/committed. Pre-existing
   changes are preserved. Reported tests/usage are kept distinct from verified
   evidence.
7. **Persistence & resume** — bounded run journals are written atomically with
   retention pruning. TUI heartbeats periodically persist observed progress so
   an interrupted run keeps its timeline. `/runs` can view activity or prepare a
   resume approval; resume continues the OpenCode session without replaying
   completed mutations.

## Event model and evidence

- Events carry IDs/dedup keys, timestamps, run ID, source, agent ID/parent ID,
  status, text, and optional structured data/usage. `state.Run.Append` dedupes
  and bounds stored events while tracking totals/drops.
- Agent updates are derived from observed events: active/waiting/done/failed/
  inactive statuses, tasks, parent/child roles, elapsed time, last activity,
  tool calls, retries, attempts, and errors.
- `BackgroundJobs` and `InactiveAgents` are rendered separately from active
  agents.
- Test results from the executor are labelled **reported**. Commits and changed
  files are Git-observed (**Git-verified**). Demo runs are explicitly synthetic
  and skip Git verification/auto-commit.
- Usage/cost fields are pointers; unknown values are shown as unknown. No
  synthetic progress, completion, or reasoning is invented.

## Storage and retention

- Global config: `<config>/config.json` (`0600`, atomic temp+fsync+rename,
  directory `0700`).
- Data: `<data>/runs/*.json` journals, `<data>/briefs/*.md` saved briefs,
  optional `<data>/runs/*.transcript.txt`, temporary `<data>/tmp/`.
- Run journals are bounded by `retention.max_events`, pruned by
  `retention.max_runs` and `retention.max_disk_mb`; pruning keeps the active run.
- Environment overrides: `PROMPTHELM_CONFIG_DIR`, `PROMPTHELM_DATA_DIR`,
  `XDG_CONFIG_HOME`, `XDG_DATA_HOME`.

## Terminal design

- Bubble Tea + Lip Gloss only (plus `creack/pty` for tests); custom composer for
  multiline paste, wrapping, scroll gutters, and Unicode safety.
- Restrained ANSI 256 palette with `harbor`, `contrast`, and `mono` themes; no
  background fills; every status glyph is paired with a text label
  (`✓ ◆ ▲ ✕ ○ ★`).
- 80x24 stays legible with a stacked activity view; ≥100 columns switches to a
  split pane (agents/evidence left, selected agent detail/timeline right).
- Terminal escapes in provider text are sanitized; frame helpers clip/pad by
  display width; terminal restore is covered by PTY tests.

## Offline demo

`demo` planner is deterministic and built in. It asks two clarifying questions,
generates a brief, and supports revision instructions. When the planner is
`demo` and no real model is selected (or `--demo` is used), execution is the
synthetic `DemoRun`, which emits labelled synthetic events (child agent,
background job, test result, file change, usage) and never touches the network,
CLIs, or Git.
