# PromptHelm architecture

PromptHelm is a Go 1.24 single-binary terminal application. It turns a user
conversation into an editable execution brief, gates execution on explicit
approval, and reports only observed evidence from OpenCode and Git.

## Package map

| Package | Responsibility |
|---|---|
| `cmd/prompthelm` | CLI entrypoint, flags, noninteractive commands (`doctor`, `demo`, `settings`, `runs`, `models`, `agents`, `connect`), PTY tests |
| `internal/app` | `Service` (paths/settings/run persistence/finalization), context isolation, doctor report, offline demo script, resume and steering/continuation prompt helpers |
| `internal/brief` | Structured brief model, planner JSON reply parsing, rendering, editing, diff, validation |
| `internal/event` | Event types, usage merge helpers, dedup keys, hash |
| `internal/state` | Bounded persisted `Run` model: agents, events, steps, commits, changed files, usage, approval hash, setup mode, persisted end-of-run summary |
| `internal/planner` | Planner adapter interface and Codex CLI, Claude Code, offline demo adapters; prompt builder and capability probes |
| `internal/executor` | OpenCode adapter (`opencode run --format json`), JSONL normalization, runtime model/agent discovery, workspace-verified session discovery/fetch, demo executor |
| `internal/proc` | Arg-array subprocess runner with process-group cancellation, line splitting, bounded output |
| `internal/git` | Git observation snapshots, changed-file detection, commits since base, working diff, selective auto-commit |
| `internal/storage` | Path resolution, atomic restrictive file writes, run journal load/save/list, retention pruning, transcript storage |
| `internal/settings` | Validated global settings, project overrides, trust list, favorites, key bindings, atomic saves |
| `internal/redact` | Control-sequence sanitization, ANSI stripping/width helpers, secret redaction, bounded truncation |
| `internal/tui` | Bubble Tea model, onboarding, home, planning, brief, context, preview, approval, run, settings, runs, summary, steer, sessions, and logs views, composer, theme, mouse/click zones, and activity rendering |

## Lifecycle

1. **Startup** — `settings` loads global config, resolves the workspace, and
   optionally overlays trusted repository settings. Legacy/reserved keys
   (`auto_commit`, `concurrency`, `log_level`, `compact`, `telemetry`) remain
   accepted for compatibility but are hidden from the TUI settings list in
   favor of canonical rows such as `git_policy`. `doctor` probes planners and
   OpenCode without requiring either planner.
2. **Task & planning** — the user submits a task. Selected context files are
   copied into a clean temporary planner directory (only selected paths at
   relative paths; bounded by count/bytes). The chosen planner runs read-only
   and returns a structured JSON reply (questions or brief). The exact planner
   payload is viewable from `/preview`; the current task is sent once in the
   Task block, and matching user transcript turns are omitted so the planner
   does not receive duplicated instructions. In opt-in hands-free setup mode,
   clarification rounds are auto-answered (up to three) with explicitly logged
   assumptions recorded as events; the flow then moves to approval
   automatically.
3. **Brief review** — the brief is editable (title, objective, scope,
   out-of-scope, constraints, ordered steps, acceptance criteria, tests, commit
   policy, assumptions, risks, final-report guidance) with direct edits, undo,
   revision via planner, change diff, copy/save of the exact execution prompt,
   and cancel.
   Generated text is always treated as data.
4. **Approval** — approval shows the exact final prompt, destination model,
   agent, working directory, permissions, Git policy, setup mode, planner and
   context paths and contents, trust state, resume target, plus a binding hash over all material inputs (including planner
   model and concurrency). Any change (brief edit, revision, model, agent,
   working dir, settings, trust, planner, context, setup mode) marks approval
   dirty and requires reconfirmation. The approved hash, `GitPolicy`, and
   `HandsFree` flag persist on the run.
5. **Execution** — OpenCode runs with an argument array. `standard` permissions
   omit `--auto`; `auto` passes `--auto` only when configured. Stdout JSONL is
   normalized into run events; stderr permission auto-rejections become events
   with recovery hints. Cancellation signals the process group. OpenCode
   `step_start`/`step_finish` events are recorded as model turns
   (`Run.ModelTurns`, usage merged into `Run.Usage`) and never create or complete
   planned `Run.Steps`; planned step completion requires an explicitly
   correlated index boundary. Scoped session totals are attached separately.
6. **Finalization** — for real runs, Git is observed against the pre-run
   snapshot: commits since base and working-tree changes are recorded as
   Git-verified. With Git policy `off` only observation happens; `end` commits
   remaining non-pre-existing changed paths after a completed run; `step`
   commits only at explicitly correlated, verified step boundaries (isolating
   newly changed paths and recording a visible skip reason for implicit or
   ambiguous evidence) and commits trailing changes at finalization. Executor
   commits are reconciled/deduped with trigger tags (`executor`, `auto-step`,
   `auto-end`), pre-existing dirty paths are never swept in, failed auto-commits
   restore the index and surface the error, and committed paths keep their
   evidence with `Committed` set.
   `Run.Summary` is built from observed facts (Completed vs Remaining, tests,
   Git commits/uncommitted paths, usage) and persisted with a concise outcome,
   explicit next actions, and token/cost usage for completed, failed,
   cancelled, and interrupted runs. Reported tests/usage are kept distinct from
   verified evidence.
7. **Persistence & review** — bounded run journals are written atomically with
   retention pruning. TUI heartbeats periodically persist observed progress so
   an interrupted run keeps its timeline. `s`/`/summary` shows the persisted
   summary and action menu; `/sessions` discovers workspace-scoped OpenCode
   sessions and can attach provider totals separately from streamed usage.
   `/runs` can view activity or prepare a resume approval; resume continues the
   OpenCode session without replaying completed mutations. `/logs` shows the
   separate sanitized detailed log within the same retention/privacy rules.
   Repeated consecutive timeline events collapse with an explicit `×N` count.
   Steering (`u` on run/summary or `/steer`) shows the approved prompt, verified
   work, outcome, and next actions. Because the runner has no live prompt
   injection channel, an active run is explicitly stopped and awaited through
   `finalizeDoneMsg` before a follow-up is prepared; repeated enter while
   waiting cannot launch a duplicate. A continuation is a new run
   (`ResumeOf`, `FollowUp`, `Continuation`, `ContinuationReason`) while the
   original stays untouched. It resumes the recorded session only when the
   source run is terminal and workspace/model match; otherwise the reason for a
   fresh continuation is visible in the UI and exact prompt. Approval is always
   reset and rebound to the follow-up/mode/reason; the prompt delta is shown.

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
  and skip Git verification/auto-commit. Missing usage fields stay `unknown`
  while supplied zeroes remain zero; streamed usage and session usage are never
  summed together.
- Usage/cost fields are pointers; unknown values are shown as unknown. No
  synthetic progress, completion, or reasoning is invented.

## Verification matrix

Automated tests keep the contract honest without paid provider calls:

- **Provider contracts** — fake `codex`, `claude`, and `opencode` scripts in
  `internal/tui/provider_flow_test.go` and `internal/tui/verification_test.go`
  plus adapter contract tests in `internal/planner` and `internal/executor`.
  They assert failure modes, capability flags, permission hints, model turns,
  session discovery/resume, and missing data.
- **End-to-end flows** — `TestVerification*` in `internal/tui/verification_test.go`
  drives informal task → clarification → refinement → approval → exact
  OpenCode delivery for both planners with manual and hands-free paths. It
  captures OpenCode argv and prompt bytes after `--` to prove the approved
  artifact is passed unchanged, verifies rapid repeated `enter` launches one
  run, and checks that planner commit prose is normalized/aligned while runtime
  Git policy is enforced independently.
- **Git evidence** — `internal/app/git_policy_test.go`,
  `internal/git/git_test.go`, `internal/app/overview_test.go`, and
  `TestVerificationStepBoundaryWaitsForExplicitCompletion` cover `off`/`end`/
  `step` policies, explicit correlated step boundaries, multiple model turns
  inside a step without premature commits (explicit boundaries are injected
  while CLI-driven model turns are also verified not to create steps), path
  isolation/skip reasons, executor commit reconciliation, index rollback on
  failure, and idempotent evidence application.
- **Failure and recovery** — denied permission stderr, missing usage/session
  data, missing OpenCode CLI, failed/cancelled summaries, fresh continuation
  fallback, and persisted next actions are covered in
  `internal/tui/verification_test.go` and `internal/state` tests.
- **Steering** — live stop/wait barrier, read-only prompt inspection, stale
  approval reset, cross-workspace compatibility, prompt delta, repaired legacy
  summaries, source brief preservation, and persisted outcomes in
  `internal/tui/steering_test.go`.
- **Terminal UX** — `internal/tui/interface_test.go`, `verification_ui_test.go`,
  `steering_test.go`, `overview_test.go`, `theme_test.go`,
  `cmd/prompthelm/pty_test.go`, and `cmd/prompthelm/pty_provider_test.go` cover
  64x20, 80x24, 120x40, and 250x32 layouts, frame bounds, live resize/restore,
  stale hit-area rejection, pinned-summary resize, Unicode/wide content,
  keyboard and mouse action-bar parity, fake-provider PTY flows, safe Git,
  folding, timeline collapse, and `--no-color` output.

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
- Mouse support (action-bar buttons, click select, double-click open/choose,
  star favorite, wheel scroll) is enabled via Bubble Tea cell-motion reporting;
  click zones are computed from rendered row positions and cleared/recomputed on
  every resize so narrow layouts cannot hit stale wide controls. Agent subtrees
  fold with `←`/`→` or `h`/`l` and click toggles.
- Terminal escapes in provider text are sanitized; frame helpers clip/pad by
  display width; terminal restore is covered by PTY tests.

## Offline demo

`demo` planner is deterministic and built in. It asks two clarifying questions,
generates a brief, and supports revision instructions. When the planner is
`demo` and no real model is selected (or `--demo` is used), execution is the
synthetic `DemoRun`, which emits labelled synthetic events (child agent,
background job, test result, file change, step boundaries, usage) and never
touches the network, CLIs, or Git. The noninteractive `prompthelm demo`
walkthrough also covers hands-free setup, approval binding, agent/session
separation, Git policies, and persisted summary evidence without mutating a
repository.
