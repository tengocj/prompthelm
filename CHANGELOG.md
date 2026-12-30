# Changelog

All notable changes to PromptHelm are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions use
semantic versioning.

## [Unreleased]

### Changed
- Settings inputs now make choices, ranges, and formats discoverable before
  submission: finite-choice and boolean rows open a chooser that labels current
  and default values (and repository inherit/override state), numeric rows show
  bounds, text/model/agent guidance covers formats and validation recovery, and
  model/agent pickers label current/default values with loading, empty, and
  failure states.
- Home and run dashboards now surface current activity: Home summarizes idle,
  active, last-run, history, and live follow-up queue state; the run dashboard
  groups concurrent running/failed/waiting operations with glyph-and-word status
  cues and the active Home action switches to `Live run`, while compact 64x20
  keeps its agent/timeline budget.
- OpenCode compatibility now targets current CLI behavior: `session export` for
  session fetch, Basic-auth/password handling and `{"data": ...}` envelopes for
  the loopback session API, contiguous text/reasoning delta coalescing, and
  retry metadata (`nextRetryAt`, error type) normalization.
- Live Agents and run views now keep background waits, approval-wait
  reconciliation, terminal cleanup, reload dedupe, and model-turn counts
  consistent across duplicate/missing/out-of-order events and concurrent runs;
  deterministic activity ordering, compact headings, selected-row reveal across
  jumps/resizes, clean ellipses/wrapping, reserved scroll indicators, and
  status-aware footers keep background/approval sections and failing agents
  readable at 64x20, 80x24, and 120x40.
- Run journals now sanitize step boundaries and Git evidence fields, preserve
  approved prompt hashes across reloads when valid, escape C1 controls as ASCII
  caret notation, cap pending provider text accumulation, and avoid racing owned
  server password parsing against port readiness.
- Audited public docs against current source: corrected shortcuts, hands-free
  auto-start conditions, data paths (drafts, tmp staging, transcripts), CLI
  flags, adapter arguments, run tabs/filter chooser wording, and the release
  checklist's offline demo section count; docs now explicitly separate
  fake-CLI/offline verification from unverified live provider runs.
- Simplified planning prompts by omitting the current task's matching user turn
  from the transcript so Codex/Claude do not receive the same instruction twice.
- Consolidated TUI settings and status around canonical `git_policy`: legacy
  and reserved compatibility keys remain accepted by config files and the CLI,
  while the TUI hides redundant/inert rows and approval/run views show one Git
  policy instead of repeating auto-commit state.
- Removed duplicate palette/help entries for `/followup` and `/resume` while
  keeping both slash aliases working.
- `f` in run activity and agent drill-down now opens a keyboard/mouse filter
  chooser (All/Tools/Errors/Text/Tests) instead of cycling; selection preserves
  agent/scroll state, All resets, and resize rebuilds hit zones.
- Run dashboard head packs Now/Next/blockers/evidence counts legibly at narrow
  widths and clips long Unicode IDs/workspaces by display width; nested agent
  rows and detail distinguish live descendants from spawned descendants.
- Planner CLI stream diagnostics are surfaced as observed lifecycle stages
  (profile, stages, tool/retry counts, bounded warnings/stderr, silent-wait
  hint) without invented percentages; duplicate/late events are ignored and
  cancel still restores the composer draft.
- `executor_agent` defaults to `auto`; legacy settings omitting the field load
  as Auto while an explicit empty value remains manual OpenCode default primary
  (shown consistently as `(default primary)`).
- Read-only review intent now outranks incidental test/build mentions (for
  example "review changes and run tests" or "review build pipeline"), and
  `read-only`/`read only` no longer implies parallel work. Approval shows all
  bounded routing evidence inline while remaining scrollable.
- Resuming a paused queue item that already consumed its max attempts is
  rejected explicitly instead of becoming a permanently undispatched pending
  item; keep-awake monitors/reaps an unexpectedly exited `caffeinate` child,
  and queue lock recovery is ownership-safe against concurrent contenders.

### Added
- Opt-in macOS keep-awake preference (`keep_awake`, off by default) persists in
  global settings and toggles at runtime: PromptHelm automatically owns and
  releases one `caffeinate -i -w <prompthelm-pid>` assertion across overlapping
  planning/run/finalization workloads, protects it from premature release, and
  keeps the manual queue `K` override as an explicit fallback. Status/failure
  lines state that only idle sleep is prevented (display may sleep, screen lock
  still works) and that closed-lid operation requires macOS closed-display mode
  (power plus external display and keyboard/mouse); behavior is documented in
  `docs/macos-keep-awake.md` and isolated from non-macOS platforms.
- `prompthelm settings options [KEY] [--json]` exposes authoritative setting
  choices, ranges, formats, defaults, and guidance shared with validation and
  the TUI; `settings set` validation errors state expected values and point to
  the matching options command while `settings list --json` stays compatible.
- Focused tests for settings metadata/validation parity, CLI option discovery
  and recovery guidance, TUI settings discoverability and dynamic pickers, and
  dashboard/Home activity states across idle, active, completed, failed,
  concurrent-operation, history, queue, and inspected terminal geometries.
- Auto executor-agent routing from freshly discovered OpenCode capabilities and
  approved brief/task intent, with deterministic capability matching, explicit
  read-only/build fallbacks, stale/missing/subagent-only handling, manual
  override preservation, approval consent evidence, and clearly labelled
  proposed roles.
- Durable atomic per-workspace FIFO follow-up queue (`/queue`) with explicit
  finite-batch consent snapshots, hands-free sequential batch execution,
  manual per-brief approval, bounded retries, pause/stop-after-current/cancel/
  clear controls, stale/duplicate/restart reconciliation, and persisted
  provenance/outcome summaries.
- Optional owned macOS keep-awake (`caffeinate`) toggle for long queue batches
  with terminal-open guidance and cleanup on toggle off/stop/quit/completion;
  gracefully degrades on other platforms or missing `caffeinate`.
- Planning lifecycle package/TUI tests, routing TUI/unit tests, queue TUI/unit
  tests, dashboard multi-size/color/rapid-count/filter-chooser tests, and
  provider capability parsing tests.
- Initial public-ready 0.1.0 implementation:
  - Read-only planning adapters for Codex CLI, Claude Code, and a fully offline
    guided demo planner; existing auth reuse and explicit interactive login.
  - Context picker with bounded selected-file copy into a clean isolated planner
    directory and exact planner payload preview.
  - Editable execution brief (objective, scope, constraints, ordered steps,
    acceptance criteria, tests, commit policy, assumptions) with planner
    revision, diff, copy, save, and cancel.
  - Explicit approval gate for exact prompt, destination OpenCode model, agent,
    and working directory, with reconfirmation on any change.
  - Runtime OpenCode model/agent discovery with search/filter/favorites and
    multi-slash model ID support; fail-closed argument builder.
  - Executor JSONL normalization for text/reasoning/tool/child/progress/retry/
    permission/test/usage events, deduplication, incomplete-stream handling,
    process-group cancellation, and session resume without replay.
  - Observed activity TUI: active/background/inactive agents, parent/child
    roles, tool counts, retries, errors, elapsed/last activity, timeline filters,
    agent drill-down, saved runs, and Git diff; 80x24 legible and split panes on
    wide terminals.
  - Evidence honesty: reported tests vs Git-verified commits/changed files,
    unknown usage/cost when absent, no synthetic progress or reasoning.
  - Selective Git auto-commit (off by default), preserving pre-existing changes;
    bounded atomic run storage with retention and opt-in redacted transcripts.
  - Restrictive atomic config, trusted repository overrides, and full CLI
    settings management.
  - Noninteractive `help`, `version`, `doctor`, `demo`, `settings`, `runs`,
    `models`, `agents`, and `connect` commands.
  - Test suites for all packages, fake-CLI adapter contracts, TUI flows, and
    PTY integration tests at 80x24, 120x40, and 64x20.
  - Public documentation, least-privilege CI workflow, local release checks, and
    project-local review skills.
  - Hardened read-only planner contract: untrusted-data delimiters across task,
    transcript, and prior brief; required objective/steps/acceptance; capped,
    deduplicated questions; risk and final-report guidance; isolated-directory
    validation; adapter flag probing; context-aware offline demo revisions and
    hands-free three-round fallback.
  - Reconcile handoff around one exact editable execution prompt: direct edits,
    conversational refinement with delta/undo, copy/save, approval binding over
    all material inputs, invalidation on change, resume/session binding, and
    duplicate-start guards for manual and hands-free runs.
  - Live run overview with stable phase/elapsed/model/token header, nested agent
    tree and drill-down, plan/tests/changes/diffs/commits/events/logs views,
    collapsed repeated events, sanitized retained logs, workspace-verified
    session evidence, explicit planned step boundaries, and honest separation of
    OpenCode model turns from planned step completion.
  - Steering with approved-prompt inspection, explicit stop-and-wait for live
    runs, follow-up deltas, approval reset, compatible session resume or visible
    fresh-continuation reason, and persisted outcome summaries for cancelled and
    failed runs.
  - Verification matrix with fake Codex/Claude/OpenCode CLIs covering both
    planners, manual/hands-free delivery, exact prompt bytes, duplicate
    prevention, conflicting Git prose, multiple model turns per step, denied
    permissions, missing data, recovery, interruption/continuation, and Git
    policies, plus multi-size/no-color/mouse/PTY coverage.
