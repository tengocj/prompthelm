# Adapter contracts

PromptHelm keeps provider integration behind two small interfaces so CLIs can
evolve without turning generated text into shell instructions. All subprocess
invocations use argument arrays; prompts/payloads are passed as one argument or
stdin, never via a shell.

## Planner adapters

Interface: `internal/planner.Adapter` (`Name`, `Probe`, `LoginCommand`, `Plan`).

Contract:

- **Probe** reports installed/version/auth from existing login state only. It
  never launches an interactive login or reads credential files. Missing CLIs
  return an actionable `Setup` hint; login hints show the official command.
- **Only one planner is required.** `demo` is always available and needs no CLI,
  account, or network.
- **Plan** receives the task, transcript, exact payload (`BuildPrompt`), optional
  model, optional previous brief (revision), effective runtime Git policy,
  isolated directory, and selected context. The payload delimits task,
  transcript, and previous brief as untrusted data and requires an actionable
  brief (objective, ordered steps, testable acceptance criteria, commit policy,
  risks, and final report guidance). Adapters run in read-only/tool-restricted
  mode with the isolated directory as working directory; an empty, relative, or
  missing isolated directory is rejected. The planner never sees the working
  tree unless selected files were copied into the isolated directory.
- **Responses** are parsed tolerantly as JSON envelopes (`kind: questions` or
  `brief`) from fenced/prose output. Questions are deduplicated and capped at
  three; briefs missing an objective, steps, or acceptance criteria are rejected
  and surfaced. Generated text is treated as data, and PromptHelm independently
  enforces the selected Git policy regardless of planner prose.
- **Capability drift** is handled by probing help output and failing with an
  actionable error (or choosing documented supported flags), never by silently
  enabling write tools.
- **Observed lifecycle events** — adapters emit normalized, sanitized events
  through the optional `OnEvent` callback with `stage`/`state` metadata and
  planner source/agent IDs: context ready, launching, CLI/builtin started,
  waiting for first response, session/turn started, provider/tool events with
  annotations, retry, warning, stderr (bounded), validating reply, ready,
  error, and cancelled. Events are bounded and terminal stages suppress late
  events; adapters never invent progress percentages. Codex/Claude stream
  parsing forwards provider activity and stderr diagnostics; the offline demo
  emits deterministic synthetic lifecycle and tool events.

Adapters:

- **Codex CLI** (`codex`) — `codex exec --json` with `--sandbox read-only` (or
  `-s read-only`) and the prompt on stdin via `-`, in a clean isolated dir. It
  adds `--color never`, `--ignore-user-config`, `--ephemeral`,
  `--skip-git-repo-check`, `-C`/`--cd`, and `-m`/`--model` when advertised, and
  fails closed if `--json` or a read-only sandbox flag is missing; existing
  `codex login` auth reused; interactive login via `codex login` only on
  explicit request.
- **Claude Code** (`claude`) — `claude -p` (or `--print`) with
  `--tools Read,Glob,Grep` (required; `--allowedTools` alone does not restrict
  write tools), plus `--permission-mode plan`, `--restricted`,
  `--permission-prompts none`, `--no-session-persistence`, stream JSON output,
  and `--model` when advertised; existing auth reused; interactive login via
  `claude auth login` only on explicit request.
- **Demo** (`demo`) — built-in deterministic offline planner: two clarifying
  questions, context-aware brief generation, and revision support. No
  CLI/network.

Fixtures and contract tests live in `internal/planner/testdata` and
`internal/planner/*_test.go`.

## OpenCode executor

Adapter: `internal/executor` (`Probe`, `DiscoverModels`, `DiscoverAgents`,
`BuildRunArgs`, `Runner.Run`, plus read-only session helpers `DiscoverSessions`,
`FetchSession`, `FetchSessionHTTP`, `WithOwnedServer`).

Invocation:

```sh
opencode run --format json [--model <provider/model[#variant]>] \
  [--agent <agent>] [--session <session-id>] [--auto] -- <prompt>
```

- **Capability probe** inspects `opencode --version` and `opencode run --help`.
  `BuildRunArgs` is **fail-closed**: missing required flags (`--format`, and
  flags needed for configured model/agent/session/auto) return an error instead
  of guessing. `standard` omits `--auto`; `auto` passes `--auto` only when
  advertised.
- **Model discovery** runs `opencode models`, strips ANSI/log noise,
  deduplicates, and preserves multi-slash IDs. `ParseModelID` splits provider
  as the first `/` segment, keeps the remainder (including further slashes) as
  the model name, and supports an optional `#variant` suffix.
- **Agent discovery** runs `opencode debug agents` and tolerantly extracts the
  JSON array even when log lines surround it. Each `AgentInfo` preserves the
  agent ID, name, description, mode (`primary`/`all`/`subagent`, or unknown),
  and permission rules (action/resource/effect, including tolerant/wrapped
  payloads). Discovery is local capability metadata only; it never reads
  credential files. A missing OpenCode binary or failed/non-JSON discovery is
  surfaced as an error so Auto routing can fall back explicitly (default
  primary without `--agent`) and manual choices can warn. Missing/unknown
  permissions are treated conservatively when classifying read-only vs
  build-capable candidates; subagents are never promoted to `--agent` primary
  by routing. Binary/version/capability changes after discovery mark the
  catalog stale so Auto asks for fresh discovery.
- **Stream parsing** consumes JSONL from `opencode run --format json` and
  normalizes: `step_start`, `text`, `reasoning`, `tool_use` (including delegated
  child agents and reported tests), retry/error events, background waits, and
  `step_finish` (usage/cost). Incremental `text`/`reasoning` deltas are
  accumulated by message/part identity into one sanitized event per contiguous
  segment instead of one row per token chunk. `step_start`/`step_finish` are
  tagged as model turns (`Run.ModelTurns`), merge usage into `Run.Usage`, and
  never create or complete planned steps (`Run.Steps`); only explicit correlated
  planned step boundaries do. The approved brief's execution prompt asks the
  executor to emit standalone `[[PROMPTHELM_STEP_START:<n>]]` and
  `[[PROMPTHELM_STEP_COMPLETE:<n>]]` marker lines with 1-based step numbers
  (COMPLETE only after that step's verification passes), one explicit step per
  independently actionable subtask.
  The stream parser detects these markers tolerantly (case, bracket/separator
  variants, and markers split across fragmented or delayed text deltas),
  emits `StepStarted`/`StepCompleted` events with numeric `Data["index"]`, and
  dedupes repeated markers; malformed indices are ignored rather than treated
  as implicit boundaries. Unknown event types and plain stdout are tolerated
  as sanitized info events. Events are deduped by stable IDs/hash keys
  (including timestamp, payload data, and usage when no provider ID exists) and
  scoped to the run ID. Callback emission is serialized so stdout/stderr
  concurrency is race-free. Delegated `task`/subagent tool states emit an
  active child `AgentStarted` as soon as the tool is running/pending (and the
  terminal tool event closes it), so orchestration can wait for required child
  work to finish or fail explicitly before stage verification.
- **Git evidence and commits** — Git observation runs against the pre-run
  snapshot regardless of policy. Policy `off` only reports; `end` commits
  remaining changed non-pre-existing paths after a completed run; `step`
  commits only at explicitly correlated verified step boundaries (isolating
  newly changed non-pre-existing paths, with visible skip reasons for implicit,
  ambiguous, failed-delegation, or failed-verification evidence) and only
  genuinely outstanding trailing changes at finalization. Active delegated subagents defer step evidence and
  finalization; a failed child blocks only its affected stage (and trailing
  auto-commit), leaving its work uncommitted and visible, while a child that
  never finishes is explicitly failed when the stream closes. Executor-created
  commits are reconciled with
  `trigger=executor`; PromptHelm commits use `auto-step`/`auto-end` and carry
  their step index and unbranded, work-descriptive subject (conventional
  prefixes preserved). Path staging is explicit; pre-existing dirty paths are
  not swept in; duplicate hashes are deduped.
- **Delegation guidance** — when enabled in settings, the approved prompt
  carries capability-based role assignments from `DiscoverAgents`, simple-task
  skip/fallback guidance, and the configured `concurrency` cap (0 leaves
  scheduling to OpenCode); when disabled it instructs primary-only execution
  with no subagents. The adapter does not invent subagent activity; observed
  child lifecycle comes only from streamed tool events.
- **Session discovery and usage** — `DiscoverSessions` lists sessions whose
  directory matches the workspace with `opencode session list --format json`;
  `FetchSession` verifies the same workspace scope via `opencode session export
  <id>` and reads one session's provider-reported usage/cost. Missing fields
  keep `Known` false so the UI renders `unknown` rather than zero. Helpers are
  read-only, bounded, reject non-loopback HTTP URLs/redirects, and never read
  credential files; an owned local server is started only for an explicit query
  when needed and closed afterwards, sending Basic auth when the server prints a
  password or `OPENCODE_PASSWORD` / `OPENCODE_SERVER_PASSWORD` is set. UI
  attaches session totals as separate `Session (scoped)` evidence, never summed
  with streamed usage.
- **Exact prompt delivery** — the approved execution prompt bytes are passed as
  one argument after `--` (no shell). Fake-CLI tests assert byte equality for
  manual, hands-free, interrupted/continuation, and resumed runs, and verify
  repeated `enter` does not launch a duplicate process.
- **Permissions** — OpenCode noninteractive runs cannot answer prompts in
  `standard` mode. Auto-rejected permission stderr is surfaced as a structured
  event and recovery hint to switch to `permissions=auto` in `/settings`.
  PromptHelm never silently passes `--auto`.
- **Failure modes** — exit 0 without `step_finish` is `incomplete`; non-zero exit
  or error envelope is `failed` with bounded stderr/error text; context
  cancellation stops the process group and yields `cancelled`; missing CLI
  explains setup. Session IDs are preserved when supplied for resume.
- **Resume** — passes `--session <id>` and a continuation prompt; completed
  mutations are not replayed. Without a recorded session ID the UI labels the
  resume as a fresh continuation. Steering non-demo runs resumes only for a
  terminal source run with a valid recorded session id and unchanged workspace
  and model; changing the destination model/workspace or missing/incompatible
  session falls back to an explicit fresh continuation with the reason in the
  prompt. The demo executor keeps synthetic session ids and uses fresh
  synthetic continuations while preserving the original run.
- **Demo executor** — used for offline guided demo; emits synthetic, clearly
  labelled events (including observed step boundaries and scoped usage) and
  never calls OpenCode or Git. Demo finalization skips Git mutations and records
  synthetic evidence in the summary. Auto agent routing bypasses OpenCode for
  demo execution (`demo_simulator` evidence) and passes no `--agent` flag.
- **Queued dispatch** — queued follow-ups/requests reuse the same planner and
  executor contracts. Consent snapshots bind the execution scope and exact
  pending request bytes; each claimed item is planned (or refined against its
  source run) via the normal approval/continuation path, carries queue
  item/batch provenance on the run, and records its bounded outcome/summary
  back into the queue only after finalization. Hands-free queued follow-ups
  refuse stale Auto discovery, a missing destination model, changed consent, or
  an untrusted workspace instead of launching an unverified agent.

Contract tests use fake `opencode` scripts (`internal/executor/executor_test.go`)
and must run clean under `go test -race`.
