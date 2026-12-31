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
| `internal/event` | Event types, usage merge helpers, dedup keys, hash, observable command-outcome classification (HTTP 404/4xx are outcomes, not automatic failures), and the incremental/cumulative/duplicate/parent-subagent usage ledger |
| `internal/project` | Bounded read-only project discovery: scoped instructions (`AGENTS.md`, `CLAUDE.md`, `INSTRUCTIONS.md`, `CONTRIBUTING.md`), manifests/README/docs, language/framework/package-manager detection, conventions, dirty paths, deterministic fingerprint cache with invalidation, untrusted prompt section and guidance |
| `internal/state` | Bounded persisted `Run` model: agents, events, steps, commits, changed files, usage, approval hash, setup mode, requirement traceability with evidence provenance, recovery classification, persisted end-of-run summary |
| `internal/planner` | Planner adapter interface and Codex CLI, Claude Code, offline demo adapters; prompt builder, capability probes, and shared live planning lifecycle events |
| `internal/executor` | OpenCode adapter (`opencode run --format json`), JSONL normalization, runtime model/agent capability discovery (mode + permissions), workspace-verified session discovery/fetch, demo executor |
| `internal/routing` | Pure deterministic Auto/manual executor-agent routing from discovered OpenCode capabilities and brief/task intent; proposed roles, rationale, evidence, and consent fields |
| `internal/recovery` | Deterministic failure classification (auth, dependency, model, capability, config, rate-limit, network, command, agent, persistence, unknown) with actionable next steps and safe-retry guidance |
| `internal/queue` | Durable atomic per-workspace FIFO follow-up state machine, consent snapshots/fingerprints, claim/authorize/complete/fail/pause/reconcile, bounded retries and summaries |
| `internal/keepawake` | Optional owned macOS `caffeinate` controller with graceful non-macOS/missing-tool degradation and cleanup |
| `internal/proc` | Arg-array subprocess runner with process-group cancellation, line splitting, bounded output |
| `internal/git` | Git observation snapshots, changed-file detection, commits since base, working diff, selective auto-commit |
| `internal/storage` | Path resolution, atomic restrictive file writes, run journal load/save/list, retention pruning, transcript storage |
| `internal/settings` | Validated global settings, project overrides, trust list, favorites, key bindings, atomic saves; authoritative `FieldSpec` metadata (choices, ranges, formats, defaults) shared by validation, TUI, and CLI |
| `internal/redact` | Control-sequence sanitization, ANSI stripping/width helpers, secret redaction, bounded truncation |
| `internal/tui` | Bubble Tea model, onboarding, home activity overview, planning lifecycle, project profile preview/approval summary, brief, context, preview, approval/routing evidence, run dashboard with grouped operations and collapsible 100+ step plan navigation, filter chooser, durable queue/consent, keep-awake, discoverable settings/option chooser, runs, summary with requirement traceability/recovery, steer, sessions, and logs views, composer, theme, mouse/click zones, and activity rendering |

## Lifecycle

1. **Startup** — `settings` loads global config, resolves the workspace, and
   optionally overlays trusted repository settings. Legacy/reserved keys
   (`auto_commit`, `concurrency`, `log_level`, `compact`, `telemetry`) remain
   accepted for compatibility but are hidden from the TUI settings list in
   favor of canonical rows such as `git_policy` and `delegation`. `delegation`
   defaults to `true`; legacy config files that omit it stay enabled while an
   explicit `false` round-trips, and trusted repository overrides can change it
   independently. `doctor` probes planners and OpenCode without requiring
   either planner.
2. **Task & planning** — the user submits a task. Selected context files are
   copied into a clean temporary planner directory (only selected paths at
   relative paths; bounded by count/bytes). The chosen planner runs read-only
   and returns a structured JSON reply (questions or brief). The exact planner
   payload is viewable from `/preview`; the current task is sent once in the
   Task block, and matching user transcript turns are omitted so the planner
   does not receive duplicated instructions. Before planning, bounded
   read-only project discovery builds a cached, fingerprinted profile of
   scoped instructions, manifests, languages/frameworks/package managers,
   conventions, observed commands, relevant files, and pre-existing dirty
   paths; the profile is rendered as untrusted data in the planner prompt
   (respecting selected context scopes), shown in preview and the approval
   summary, and invalidated when content, renames, config, or workspace
   change. While planning runs, adapters
   emit normalized lifecycle events (context ready, launch, CLI/session/turn,
   waiting, provider/tool events, validation, ready/error/cancelled) that the
   TUI folds into an observed lifecycle view: planner execution profile,
   completed/current stages, observed tool/retry counts, bounded sanitized
   warnings/stderr, and a silent-wait hint. Duplicate event IDs/semantic
   payloads are ignored and late events from a prior request ID cannot mutate
   the next screen; percentages and progress are never invented. In opt-in
   hands-free setup mode, clarification rounds are auto-answered (up to three)
   with explicitly logged assumptions recorded as events; the flow then moves
   to approval automatically and, on a trusted workspace with a destination
   model (or demo) and resolved Auto routing, starts immediately with the
   approval hash still persisted. Otherwise it pauses on approval with the
   reason visible.
3. **Brief review** — the brief is editable (title, objective, scope,
   out-of-scope, constraints, ordered steps, acceptance criteria, tests, commit
   policy, assumptions, risks, final-report guidance) with direct edits, undo,
   revision via planner, change diff, copy/save of the exact execution prompt,
   and cancel. The brief preview distinguishes explicit requirements
   (objective, scope, constraints, steps, acceptance criteria, tests) from
   inferred assumptions, and the planner prompt scales plan detail
   proportionally to small/medium/complex tasks with bounded, evidence-driven
   replanning. Generated text is always treated as data.
4. **Routing & approval** — executor agent policy defaults to `auto`.
   Discovery reads OpenCode agent capabilities (`opencode debug agents`:
   ID/name/description/mode/permissions) locally. `routing.Resolve` is pure and
   deterministic over the configured choice, fresh/stale/error discovery state,
   and approved brief/task intent: Auto prefers a usable read-only primary for
   read-only intent and a tool-capable build primary for implementation/testing/
   parallel intent, with explicit capability fallbacks; hidden/compaction agents
   and subagents are never forced as `--agent` primary. Stale/missing catalogs
   ask or fall back to the default primary without `--agent`; discovery failure
   or a missing OpenCode binary records `discovery_error` evidence. A manual
   choice (including explicit empty for the default primary) is preserved
   exactly with warnings when absent/non-primary. Offline demo bypasses
   routing. Approval shows the exact final prompt, destination model, resolved
   agent and routing rationale/evidence/proposed roles/parallel guidance,
   working directory, permissions, Git policy, setup mode, planner and context
   paths/contents, trust state, resume target, plus a binding hash over all
   material inputs (including routing policy/evidence, delegation state,
   planner model, and concurrency). Proposed roles are labelled separately
   from observed activity. When delegation is enabled, the execution prompt
   adds capability-based guidance from discovered specialist subagents (role
   assignments, simple-task skip, graceful unavailable-specialist fallback,
   non-overlapping scopes, and the configured concurrent-subagent cap); when
   disabled it instructs primary-only execution with no subagents and proposes
   no specialist roles. Any change (brief edit, revision, model, agent/routing
   state, delegation, working dir, settings, trust, planner, context, setup
   mode) marks approval dirty and requires reconfirmation. The approved hash,
   `GitPolicy`, `HandsFree`, `Delegation`, routing policy/rationale/evidence/
   proposed roles, and queue provenance persist on the run.
5. **Execution** — OpenCode runs with an argument array. `standard` permissions
   omit `--auto`; `auto` passes `--auto` only when configured. Stdout JSONL is
   normalized into run events; stderr permission auto-rejections become events
   with recovery hints. Cancellation signals the process group. OpenCode
   `step_start`/`step_finish` events are recorded as model turns
   (`Run.ModelTurns`, usage merged into `Run.Usage` through a ledger that
   handles incremental reports, cumulative snapshots by positive delta,
   duplicate snapshot keys, and parent aggregates that include or exclude
   children) and never create or complete planned `Run.Steps`; planned step
   completion requires an explicitly correlated index boundary. Tool
   responses with HTTP 404/4xx are annotated as observable non-failure
   outcomes so they stay visible without being counted as failures. Large
   plans (100+ steps) are grouped into collapsible phases of ten with current
   step jump/follow, phase skip, and `[`/`]` navigation in the Details tab. The rendered brief instructs the executor to
   report standalone `[[PROMPTHELM_STEP_START:<n>]]` /
   `[[PROMPTHELM_STEP_COMPLETE:<n>]]` markers only after each step's
   verification/completion check, which the streaming adapter parses tolerantly
   into explicit indexed boundary events (including across fragmented output)
   and dedupes. Scoped session totals are attached separately. Delegated child agents are tracked from OpenCode `task`/
   subagent tool states (including running/pending states) under their parent;
   required active children defer step evidence/commits so their edits stay
   with the correct stage. A failed child records the failure on its observed
   step boundary without blocking unrelated verified stages.
6. **Finalization** — for real runs, Git is observed against the pre-run
   snapshot: commits since base and working-tree changes are recorded as
   Git-verified. With Git policy `off` only observation happens; `end` commits
   remaining non-pre-existing changed paths after a completed run; `step`
   commits only at explicitly correlated, verified step boundaries (isolating
   newly changed paths and recording a visible skip reason for implicit,
   ambiguous, delegation-failed, or failed-verification evidence) after pending
   boundary evidence is serialized and required delegated subagents are
   terminal, and commits only genuinely outstanding trailing changes at
   finalization unless a delegated child failed. Steps with no new changes
   complete without empty commits; repeated edits to the same file across
   subtasks each commit when content changed; duplicate, out-of-order, and
   malformed boundaries are handled idempotently. Automatic subjects are
   unbranded and derived from the actual step work label and brief subject,
   preserving conventional prefixes. Any delegated child still
   active when the event stream closes is marked failed explicitly before
   evidence/finalization; failed or unfinished child work stays uncommitted
   with its failure and skipped paths surfaced for review. Executor
   commits are reconciled/deduped with trigger tags (`executor`, `auto-step`,
   `auto-end`), pre-existing dirty paths are never swept in, failed auto-commits
   restore the index and surface the error, and committed paths keep their
   evidence with `Committed` set.
   `Run.Summary` is built from observed facts (Completed vs Remaining, tests,
   Git commits/uncommitted paths, usage) and persisted with a concise outcome,
   explicit next actions, and token/cost usage for completed, failed,
   cancelled, and interrupted runs. Requirements traceability is derived
   deterministically from the approved brief/task with per-item status
   (`verified`, `reported`, `unverified`, `failed`, `skipped`, `pending`,
   `blocked`) and evidence provenance; assumptions stay marked inferred and
   unverified. Failures are classified by `internal/recovery` into an
   actionable recovery line and safe-retry guidance. Reported tests/usage are
   kept distinct from verified evidence.
7. **Follow-up queue** — `/queue` stores a durable per-workspace FIFO under
   `<data>/queues/<workspace-hash>.json` with an exclusive workspace `.lock`,
   atomic restrictive writes, bounded requests/items/stale notices, and
   sanitized text. Explicit consent captures a snapshot of the exact pending
   requests plus the execution scope (workspace, planner/model, agent policy
   and manual resolved choice, permissions, Git policy, delegation,
   concurrency, selected context). Authorization binds the finite batch
   fingerprint; dispatch
   revalidates scope/request hashes, trust, branch, and locks. Each item is
   claimed durably before planning, links its run via queue item/batch IDs, and
   dispatches the next item only after a successful run finalizes (streams
   drained, Git evidence, persistence). Hands-free mode refines and executes
   sequentially after explicit batch consent; manual review pauses each refined
   brief for approval. Failures, permission denials, cancellation, pauses,
   stop-after-current, branch/scope changes, duplicate finalizations, stale
   completions, and restarts pause for review and never launch extra work.
   Interrupted running items reconcile to paused/needs-review on startup and
   are never rerun automatically. Optional macOS keep-awake (`keep_awake`,
   off by default) owns one `caffeinate -i -w <prompthelm-pid>` process while
   any planning, run, or finalization workload is active, shares it across
   overlaps, releases it when the last workload ends or the preference is
   disabled/toggled off/stop/quit, and keeps the manual queue `K` override.
   Status/failure lines state that it prevents idle sleep only (display may
   sleep, screen lock still works), closed lid needs macOS closed-display mode
   (power plus external display and keyboard/mouse), and non-macOS platforms
   degrade gracefully.
8. **Persistence & review** — bounded run journals are written atomically with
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
  streaming delta accumulation and dedup, session discovery/resume, and missing
  data. Live provider accounts and paid model calls are not exercised.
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
- **Delegation and step commits** — `internal/tui/delegation_test.go` uses
  disposable real Git repositories to cover the commit × delegation toggle
  matrix, active-child gating before step evidence/commit, failed and
  unfinished children leaving their own stage/trailing work uncommitted while
  later verified stages commit, pre-existing path isolation, and capability-
  based specialist guidance, disabled primary-only guidance, fallback wording,
  approval fingerprint/state persistence, and settings CLI/config round-trips.
  Executor tests cover early child start from running `task` states.
- **Failure and recovery** — denied permission stderr, missing usage/session
  data, missing OpenCode CLI, failed/cancelled summaries, fresh continuation
  fallback, and persisted next actions are covered in
  `internal/tui/verification_test.go` and `internal/state` tests.
- **Steering** — non-interrupting live follow-up queueing, finalization
  barrier, quick/simple vs detailed views, read-only prompt inspection, stale
  approval reset, cross-workspace compatibility, prompt delta, repaired legacy
  summaries, source brief preservation, and persisted outcomes in
  `internal/tui/steering_test.go`.
- **Terminal UX** — `internal/tui/interface_test.go`, `verification_ui_test.go`,
  `steering_test.go`, `overview_test.go`, `theme_test.go`,
  `dashboard_test.go`, `dashboard_activity_test.go`,
  `settings_discoverability_test.go`, `planning_lifecycle_test.go`,
  `routingui_test.go`, `queue_test.go`, `cmd/prompthelm/pty_test.go`, and
  `cmd/prompthelm/pty_provider_test.go` cover 64x20, 80x24, 120x40, and 250x32
  layouts, frame bounds, live resize/restore, stale hit-area rejection,
  pinned-summary resize, Unicode/wide content, color and mono frames, rapid
  count changes, dashboard Now/Next/blockers and nested tree counts, grouped
  concurrent operations, home idle/active/last-run/history/queue states,
  settings choices/ranges/formats/current-default/repository guidance and
  dynamic picker loading/empty/failure states, keyboard/mouse filter chooser
  selection/reset, silent planning wait and
  duplicate/late lifecycle events, auto/manual/stale/missing/ask routing
  consent evidence, queue consent/sequential execution/failure/restart/cancel/
  stop-after-current/mouse/keep-awake paths, fake-provider PTY flows, safe Git,
  folding, timeline collapse, and `--no-color` output.

## Storage and retention

- Global config: `<config>/config.json` (`0600`, atomic temp+fsync+rename,
  directory `0700`).
- Data: `<data>/runs/*.json` journals, `<data>/transcripts/*.json` opt-in
  redacted transcripts, `<data>/briefs/*.md` saved briefs (follow-ups saved as
  `<run-id>-follow-up.md`), durable per-workspace follow-up queues
  `<data>/queues/<workspace-hash>.json` (plus a short-lived `.lock`),
  `<data>/draft.txt` persisted Home composer draft, and temporary
  `<data>/tmp/` planner staging directories (`prompthelm-plan-*`, falling back
  to the system temp directory when no data dir is available; removed after
  planning).
- Run journals are bounded by `retention.max_events`, pruned by
  `retention.max_runs` and `retention.max_disk_mb`; pruning keeps the active run
  and removes orphan transcripts.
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
  The run header keeps run ID/status, counts, workspace/model, Now/Next,
  blockers, task/step/tokens, and evidence bounded on small frames; nested tree
  counts distinguish live descendants from spawned descendants. Timeline and
  drill filters use a modal chooser with keyboard (`1`-`5`/arrows + `enter`,
  `esc` cancel, All reset) and mouse rows/actions; applying preserves selection
  and scroll, and resize closes it and rebuilds click zones.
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

## Measured performance

Deterministic benchmarks (Apple M3 Pro, arm64) exercise bounded event append,
summary construction, prompt rendering, persisted saves, large-plan rendering,
and plan-event ingestion. Before/after from the same machine:

| Benchmark | Before | After |
| --- | --- | --- |
| `BenchmarkAppendEvents` (many bounded events) | 1,004 ms/op, 58,278 allocs | 282–290 ms/op, 39,854 allocs |
| `BenchmarkBuildSummaryLargeRun` | 16.6 µs/op | 10.4–10.6 µs/op |
| `BenchmarkBuildPromptMedium` | 4.2 µs/op | 2.2 µs/op |
| `BenchmarkSaveRun1200Events` | 34.1 ms/op, 120,844 allocs | 10.6 ms/op, ~1,620 allocs |
| `BenchmarkViewRunningLargePlanDetails` | 5.86 ms/op, 11,809 allocs | 0.59–0.61 ms/op, 2,689 allocs |
| `BenchmarkViewRunningLargePlanActivity` | 4.51 ms/op, 9,069 allocs | 0.51–0.53 ms/op, 2,270 allocs |
| `BenchmarkRunPlanLarge` | 1.08 ms/op | 0.058–0.060 ms/op |

The gains come from in-place bounded event-history trimming, fast necessary
condition checks in redaction/sanitization, and incremental plan-event
handling. Benchmarks live beside the code (`internal/*/perf_test.go`) so
regressions remain reproducible with `go test ./internal/state -run '^$'
-bench . -benchmem` (and the matching packages).
