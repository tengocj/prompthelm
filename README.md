# PromptHelm

PromptHelm turns a conversation into a reviewed coding brief and runs it with
[OpenCode](https://opencode.ai). Plan read-only with the official Codex CLI or
Claude Code (or use the built-in offline demo), edit the resulting brief,
approve the exact prompt, destination model, and working directory, then watch
the run as observed parent, child, and background activity.

The run dashboard keeps the observed Now/Next state and blockers readable at a
narrow terminal, opens a keyboard/mouse filter chooser instead of cycling
filters, and labels proposed routing decisions separately from observed work.
Auto agent routing chooses an OpenCode primary agent from freshly discovered
runtime capabilities (or asks for fresh discovery/choice); a manual choice is
preserved exactly. Planning shows a live observed lifecycle while waiting, and
an optional durable FIFO follow-up queue can run a consented hands-free batch
sequentially without launching extra work after failures, pauses, or restarts.
The Home screen summarizes idle/active/last-run state, live operations, and
follow-up queue status; settings expose finite choices, ranges, and formats
before submission with current and default values clearly distinguished.

It is a single Go binary with a restrained terminal interface that stays
legible at 80x24 and uses split panes on wider terminals. It has no server and
sends no telemetry. Existing CLI logins are reused as-is. Transcripts are
opt-in.

## Planning and evidence model

- **Project discovery** runs read-only and bounded when planning: it reads
  scoped `AGENTS.md`/`CLAUDE.md`/`INSTRUCTIONS.md`/`CONTRIBUTING.md`, manifests,
  README/docs, detects languages, frameworks, package managers, conventions,
  observed commands, and pre-existing dirty paths, and caches a deterministic
  fingerprint that invalidates on content/rename/config/workspace changes.
  Discovered repository text is always shown and sent as untrusted data.
- **Editable briefs** distinguish explicit requirements from inferred
  assumptions; the planner scales detail proportionally to small, medium, and
  complex tasks and revises only the parts affected by corrections/evidence.
- **Command outcomes** treat HTTP 404/4xx tool responses as observable
  outcomes (visible, not automatically failures). Usage is deduplicated and
  normalized across incremental, cumulative, duplicate, and parent/subagent
  report shapes without inflating totals; unknown cost stays unknown.
- **Traceability and recovery** correlate brief/task requirements with observed
  step, test, and Git evidence (`verified`, `reported`, `unverified`, `failed`,
  `skipped`, `pending`, `blocked`), and classify failures into actionable
  categories with safe-retry guidance. Completion summaries never overclaim.

## See it in action

These short animations are recorded from the real TUI using the built-in
offline demo. Every task, event, workspace, and model label is synthetic
(`demo/synthetic`); no real CLI, account, network, model provider, or private
repository is involved.

### Plan, approve, and run

![Animated walkthrough of the offline demo: PromptHelm asks a clarifying question, builds an editable brief, shows the approval screen, and streams a synthetic run to completion](docs/media/guided-demo.gif)

The guided demo asks a clarifying question, turns the answer into an editable
brief, shows the exact approval and binding hash, then streams a synthetic run
with parent, child, background, and approval-wait activity. The bundled demo
needs no planner CLI, OpenCode install, account, or network.

### Inspect activity, tests, changes, and the summary

![Animated walkthrough of the run inspector: filter the timeline to errors, switch to the Tests and Changes tabs, and open the end-of-run summary](docs/media/inspect-run.gif)

Press `f` to filter the timeline (for example to `Errors`), `3` / `4` / `5` for
the Tests, Changes, and Commits tabs, and `s` for the summary. Evidence is
labeled honestly: reported tests are shown separately from Git-verified
changes, and remaining blockers stay visible.

### Follow up without replaying completed work

![Animated walkthrough of a follow-up: press u, toggle the concise and detailed views with ctrl+d, type a correction, review the refined brief, approve it, and watch a linked continuation run complete](docs/media/follow-up.gif)

Press `u` on a completed run, describe the correction, review the refined
brief, and approve it. The continuation records its link to the original run
and starts a fresh synthetic session while preserving the original run. While a
run is still active, pressing `u`, typing a follow-up, and pressing `enter`
queues and authorizes it without stopping the run; it starts automatically only
after the predecessor finalizes. The default follow-up view is concise, and
`ctrl+d` toggles the detailed technical view (verified paths/commits,
continuation plan, prompt delta, and approved prompt) without losing the draft.

Try the same flow locally with a throwaway synthetic workspace:

```sh
mkdir -p /tmp/prompthelm-demo/calculator
printf 'package calc\n\nfunc Add(a, b int) int { return a + b }\n' > /tmp/prompthelm-demo/calculator/calc.go
cd /tmp/prompthelm-demo/calculator
prompthelm --demo
```

See the [Two-minute offline demo](#two-minute-offline-demo) for the full key
walkthrough and follow-up steps.

## What you need

- **Go 1.24+** to build and install from this checkout.
- **One planner** (only one is required):
  - **Codex CLI** (`codex`) for read-only planning with an existing ChatGPT /
    Codex login.
  - **Claude Code** (`claude`) for read-only planning with existing Claude
    Code.
  - **Demo** (built in) for a completely offline run with a synthetic planner
    and executor.
- **OpenCode CLI** (`opencode`) for real execution. It is not needed for the
  offline demo.
- **Git** is optional. When the workspace is a Git repository, changed files
  and commits are verified locally with Git. Commit policy is `off` (observe
  only) by default; `end` and `step` are opt-in.

PromptHelm never asks for API keys or credentials. Login is only launched when
you explicitly request it.

## Install from this checkout

Run these commands from the repository checkout:

```sh
cd /path/to/prompthelm
go install ./cmd/prompthelm
prompthelm version
```

`go install` places the binary in the Go binary directory, usually
`$(go env GOPATH)/bin` (or `$(go env GOBIN)` when set). If `prompthelm` is not
found, see [PATH troubleshooting](#prompthelm-command-not-found) below.

To build a local binary without installing it on your PATH:

```sh
go build -o bin/prompthelm ./cmd/prompthelm
./bin/prompthelm version
```

`bin/` and `dist/` are ignored local build outputs used by the repository's
release checks (`scripts/release-check.sh` builds both). Upgrading is the same
as installing: pull or update the checkout and run
`go install ./cmd/prompthelm` again.

## Two-minute offline demo

The offline demo needs no CLI, account, network, or Git, and it never modifies
your working tree. All events are clearly marked synthetic.

```sh
prompthelm demo                # print the deterministic demo walkthrough
prompthelm demo --interactive  # launch the guided demo in the TUI
```

You can also launch it with `prompthelm --demo`. In the interactive demo:

1. Press `enter` to submit the prefilled task, "Add a safe divide helper to the
   calculator".
2. The offline planner asks two clarifying questions. Type an answer and press
   `enter`.
3. Review the editable brief, then press `a` to open approval and `enter` to
   approve and run the synthetic executor. To try opt-in hands-free setup,
   turn it on before planning (`h` on onboarding or `/hands-free`, or set
   `hands_free=true`; `h` also toggles it on the brief or approval screen for
   the current session). PromptHelm logs assumptions for clarification rounds
   and auto-enters approval; when it was on during planning, on a trusted
   workspace with a destination model (or the demo), it starts the run
   immediately, still recording the approval hash. Otherwise it pauses on
   approval with the reason (untrusted workspace, missing model, or fresh Auto
   discovery needed).
4. The synthetic executor runs in about one second.
5. Watch the run activity: the root task evolves as it delegates to concurrent
   `test-runner` and `reviewer` children, a background `lint: go vet` job
   waits, an approval wait (`demo-perm-1`) is resolved, the first test run
   fails, the root reports an edit to `calc.go` and retries, a `verifier` child
   re-runs tests and passes, and the reviewer finishes.
6. Inspect the result:
   - `tab` switches focus between the Agents tree and the timeline.
   - `↑` / `↓` select an agent; `enter` opens its drill-down.
   - `f` opens the filter chooser (`all`, `tools`, `errors`, `text`, `tests`);
     use arrows or `1`-`5` to move the highlight, then `enter`, or click a row.
     `esc` cancels; choose `All events` to reset.
   - `1`-`5` switch monitor tabs (Activity/Logs, Details, Tests, Changes,
     Commits); `[` / `]` select a plan step. On large plans (100+ steps) the
     Details tab groups steps into collapsible phases: `c` collapses/expands
     the current phase, `C` all phases, `{` / `}` jump phases, `n` jumps to
     the current step, and `f` follows live progress.
   - `/` searches observed events; `x` jumps to the failed agent/event.
   - `←` / `→` (or `h` / `l`) fold and expand an agent subtree; clicking a row
     selects it and double-clicking drills in. The mouse wheel scrolls lists and
     run panes.
   - `s` (or `/summary`) opens the persisted summary and action menu, which
     separates **Completed (observed)** from **Remaining / unresolved**, lists
     per-requirement traceability with evidence provenance and explicit
     unverified assumptions, and shows Git/usage evidence and classified
     recovery guidance honestly (`↑↓` / `pgup` / `pgdown` scroll long summaries
     without losing your place; `end` pins the end across terminal resizes).
   - `u` starts a follow-up: type a correction or remaining work, the offline
     planner refines it into an editable brief, press `a` and `enter` to
     approve a linked continuation run (the demo emits a `resume_of` link,
     nested verifier, resolved blocker, and reported passing tests) without
     modifying the original run. During an active run, `enter` instead queues
     the follow-up without interrupting the run; `ctrl+d` toggles the concise
     and detailed follow-up views while preserving the draft.
   - `/sessions` discovers workspace-verified OpenCode sessions; attaching one
     records session totals separately from streamed step usage.
   - `/logs` opens the separate sanitized run log built from the bounded
     journal (or the opt-in stored transcript when transcripts are enabled).
   - `d` opens the observed Git diff (`r` opens saved runs, `p` opens the
     planner payload preview; the exact approved prompt is under `u` /
     `/steer` with `ctrl+p`, or `v` on brief/approval).
   - `esc` returns to the run or home; `ctrl+c` cancels an active run.

The demo labels its evidence as synthetic: reported tests come from the demo
executor, and file changes/commits are **not** Git-verified. Nothing in the
demo mutates your repository (Git policy `off` is shown but no commit runs).

## First launch in a real project

```sh
cd ~/projects/calculator
prompthelm
```

PromptHelm uses the current directory unless you pass `--dir DIR` or set the
`workspace` setting. On first launch, when no planner has been saved yet, the
planner selection screen appears (the offline demo is selected by default).
Installed versions and auth status in the illustrative frame below are
examples; your probe reports what is actually installed:

```text
◆ PROMPTHELM │ welcome                                              offline demo
────────────────────────────────────────────────────────────────────────────────
Turn a conversation into a reviewed coding brief.
Plan read-only, edit the brief, approve the exact prompt, then run OpenCode.

Choose a planner — only one is required
  ✓ codex   OpenAI via Codex · read-only plan mode, uses your existing `codex login`
    ✓ installed 1.2.3 · auth ok (Logged in using ChatGPT)
  ✓ claude  Anthropic via Claude · read-only plan mode, uses your existing Claude auth
    ✓ installed 1.0.0 · auth ok (logged in (api_key))
▸ ✓ demo    Offline demo · built in, guided, no CLI, account, or network
    ✓ installed offline · auth ok (offline demo ready)

Executor   OpenCode · ✓ installed v1.0.0
Setup      model (choose with m) · agent auto · standard permissions
Policy     off · setup mode off · scope global · workspace untrusted
Your workspace: ~/projects/calculator

↑↓ select · enter continue · m model · s settings · h hands-free · l login · r probe · t trust · ? help · q quit
```

Select a planner with `↑` / `↓` (or `j` / `k`) and press `enter`.

Onboarding keys:

- `m` chooses the destination OpenCode model (`s` opens settings; `h` toggles
  hands-free setup for this session).
- `l` runs the official interactive login for the selected planner (`codex
  login` or `claude auth login`). It does not run unless you press `l`.
- `r` probes installed planners and OpenCode again.
- `t` reviews and trusts repository overrides when `.prompthelm/config.json`
  exists and is not trusted yet.
- `?` opens help; `q` quits; `home` / `end` jump to the first/last planner.

In `/connect`, the planner list has the same `↑`/`↓`, `home`/`end`, `enter`,
`l`, `r`, `t`, `?`, and `q` keys (without `m`, `s`, or `h`), and `esc` returns
to Home.

Once a planner is selected, the Home composer opens. The normal flow is:

1. **Describe the task** at the composer. Paste works, `ctrl+j`,
   `alt+enter`, or `shift+enter` inserts a newline, and `enter` submits. A line
   starting with `/` runs a slash command instead of a task. `ctrl+k` opens the
   searchable command palette. `ctrl+u` clears the composer; `esc` preserves a
   non-empty draft (drafts also persist across restarts).
2. **Optionally choose context** with `ctrl+o` (or `/context`). PromptHelm
   copies only the files you select (up to 24 files and 128 KiB total, each
   file up to 128 KiB) into a clean temporary directory (under the PromptHelm
   data dir's `tmp/`, or the system temp directory when no data dir is
   available) at the same relative paths. The planner never sees the rest of
   your working tree.
3. **Answer clarifying questions** if the planner asks any. `enter` sends the
   answer; `esc` cancels and restores your task to the composer; `ctrl+c` also
   cancels. While the planner is working, the planning screen shows an observed
   lifecycle: the exact planner profile (Codex sandbox, Claude read-only plan
   mode, or the offline demo), stages reported by the adapter, tool/retry
   counts, bounded warnings/stderr, and a silent-wait hint after several
   seconds without output. Duplicate and late events are ignored; no invented
   percentages are shown. `esc` cancels planning and restores the task to the
   composer; follow-up planning preserves the steer draft and source run.
4. **Review the brief.** It contains title, objective, scope, out-of-scope,
   constraints, ordered steps (one explicit step per independently actionable
   subtask, each with a concrete work label and verification/completion
   boundary), acceptance criteria, tests, commit policy,
   assumptions, risks/mitigations, and final-report expectations. You can edit
   a field (`e` or `enter`), ask the planner to revise it (`r`), view the diff
   (`d`), undo the last edit/revision (`u`), copy the exact execution prompt
   (`c`), save it (`s`), view the exact prompt (`v`), or view the planner
   payload (`p`). Direct edits are preserved on failed revisions and included
   in the previous-brief comparison; a successful revision records an undo
   snapshot. `esc` cancels the brief and restores the task; when reviewing a
   follow-up, `esc` returns to steer with the draft and source run preserved.
5. **Approve** with `a`. The approval screen shows the exact prompt, destination
   model, agent and resolved routing decision/rationale/evidence, working
   directory, permissions, Git commit policy, setup mode, planner, selected
   context, and a short binding hash. Press `enter` or `a` to run, `v` for the
   exact prompt full-screen, `p` for the planner payload preview, `u` to undo
   the last brief edit/revision, `t` to review repository trust, `m`/`g`/`w` to
   choose the model/agent/working directory, or `b`/`esc` to return to the
   brief. Press `h` to toggle hands-free setup for this session (the screen
   marks approval changed and asks you to reconfirm before running). The same
   exact prompt is used for approval, copy/save, and the executor input.
6. **Watch and inspect the run.** See the
   [live run and agent inspector](#live-run-and-agent-inspector) below. Press
   `s` (or `/summary`) for the persisted end-of-run summary.

Any change after approval (editing or revising the brief, changing the model,
agent, working directory, permissions, Git policy, setup mode, planner, context,
or trust) invalidates approval and asks you to reconfirm; the binding hash
changes whenever any material execution input changes. If a remembered hash no
longer matches the current configuration, approving re-binds it before the run
starts and persists the exact approved hash on the run. `esc` backs out of
screens without losing your task. `ctrl+c` cancels active planning or an active
run, or quits when nothing is running; on the Brief screen use `esc` instead
(`ctrl+c` quits when no run is active).

## Connect Codex/ChatGPT, Claude Code, and OpenCode

You can configure and verify everything from the terminal without the TUI:

```sh
prompthelm connect codex
prompthelm connect claude
prompthelm doctor
```

`prompthelm connect [codex|claude|demo]` shows installed versions, auth status,
and actionable setup hints; it does not start a login unless you pass `--login`.
`prompthelm doctor` prints a text report and `prompthelm doctor --json` prints
the same report as JSON. Doctor exits non-zero only when settings are invalid;
missing optional tools are reported but do not fail because the offline demo
always works.

PromptHelm's automated suite verifies probes, argument contracts, output
parsing, and complete end-to-end flows with fake `codex`, `claude`, and
`opencode` CLIs in temporary workspaces. The live provider paths (real
Codex/ChatGPT, Claude Code, OpenCode provider accounts, and paid model calls)
are **not verified by the automated suite**; verify your own installation with
`prompthelm connect <planner>` and a small task after setting it up.

### Codex CLI (ChatGPT / Codex login)

1. Install the Codex CLI and make sure `codex` is on your `PATH`:
   <https://developers.openai.com/codex/cli/>
2. Sign in using the official CLI if you are not already logged in:

   ```sh
   codex login
   ```

3. Verify that PromptHelm can see it:

   ```sh
   codex --version
   codex login status
   prompthelm connect codex
   ```

PromptHelm runs Codex in read-only sandbox mode (`codex exec --json --sandbox
read-only`) from the clean isolated context directory, passing the prompt on
stdin via `-`. It adds `--color never`, `--ignore-user-config`, `--ephemeral`,
`--skip-git-repo-check`, `-C`/`--cd`, and `-m`/`--model` only when the
installed CLI advertises them, and fails closed if `--json` or a read-only
sandbox flag is missing. It reuses your existing Codex login;
`prompthelm connect codex --login` runs `codex login` for you only when
requested.

### Claude Code

1. Install Claude Code and make sure `claude` is on your `PATH`:
   <https://docs.claude.com/en/docs/claude-code/overview>
2. Sign in using the official CLI if you are not already logged in:

   ```sh
   claude auth login
   ```

3. Verify that PromptHelm can see it:

   ```sh
   claude --version
   claude auth status
   prompthelm connect claude
   ```

PromptHelm runs Claude Code with `claude -p --tools Read,Glob,Grep` from the
clean isolated context directory. The `--tools` allowlist is required (it
actually restricts available tools; `--allowedTools` alone would not prevent
writes). It adds `--permission-mode plan`, `--restricted`,
`--permission-prompts none`, `--no-session-persistence`, and stream JSON output
when the installed CLI advertises them, and fails with guidance if `--tools` is
missing. It reuses your existing Claude login;
`prompthelm connect claude --login` runs `claude auth login` only when
requested.

### OpenCode setup and model selection

1. Install OpenCode from <https://opencode.ai/docs/> and make sure `opencode`
   is on your `PATH`.
2. Configure at least one provider using OpenCode's own login/configuration:

   ```sh
   opencode auth login
   ```

3. Verify OpenCode and its discovery commands:

   ```sh
   opencode --version
   opencode models
   opencode debug agents
   prompthelm models
   prompthelm agents
   ```

`prompthelm models [--json] [filter]` and `prompthelm agents [--json]` run
OpenCode's discovery commands and print the sanitized results. PromptHelm does
not bundle providers or model names; if discovery is empty, configure a
provider in OpenCode and retry.

In the TUI, choose the destination model with `/model` or `m` on the approval
screen:

- Type to filter provider/model IDs.
- `↑` / `↓` (or `ctrl+p` / `ctrl+n`), `home` / `end`, `pgup` / `pgdown` move.
- `enter` selects the model.
- `ctrl+r` refreshes discovery.
- `ctrl+f` toggles a favorite (`★`), `ctrl+t` shows favorites only.
- `ctrl+u` clears the filter; `esc` backs out.

Model IDs with multiple slashes are preserved verbatim, and an optional
`#variant` suffix is supported. For example, with a synthetic placeholder ID:

```sh
prompthelm settings set executor_model "provider-b/team/model-b#high"
prompthelm settings set executor_agent "build"
```

Use `/agents` (or `g` on approval) to pick an OpenCode agent, or explicitly
select the manual default primary (no `--agent` override). Auto is the default
policy and uses OpenCode capability discovery. Real execution requires a
selected destination model; the offline demo uses the synthetic
`demo/synthetic` model. Unknown or
unavailable discovery data is shown as unavailable and can be refreshed with
`ctrl+r` in the picker.

## Privacy: what leaves your machine

PromptHelm itself has no server and sends no telemetry. Data only goes to the
tools you configure:

- **Planner (Codex CLI or Claude Code):** your task, conversation turns,
  previous brief when revising, effective Git policy, and the selected context
  files are sent to the planner CLI. The payload delimits task, transcript, and
  previous brief as untrusted data. PromptHelm copies only selected context
  files into a clean temporary directory and runs the planner there in
  read-only/tool-restricted mode. The planner
  provider receives whatever the planner CLI sends according to its own
  configuration.
- **OpenCode and its provider:** when you approve and run, the exact approved
  prompt and working directory are sent to `opencode run --format json`.
  OpenCode, its configured provider, tools, and any delegated subagents may
  read files in the working directory and send data to their provider. In
  `standard` permission mode, non-interactive permission asks may be
  auto-rejected. In `auto` mode, OpenCode's `--auto` flag is passed. Agent
  discovery calls `opencode debug agents` locally to read capability metadata
  (IDs, mode, permissions); it never reads credential files. Auto routing
  compares those capabilities with the approved brief/task intent and records
  its rationale and proposed roles in the approval binding and run.
- **PromptHelm's local data:**
  - Global config: `~/.config/prompthelm/config.json` (directory `0700`, file
    `0600`, written atomically). Override the config root with
    `PROMPTHELM_CONFIG_DIR` or `XDG_CONFIG_HOME` as described in
    [Settings and repository overrides](#settings-and-repository-overrides).
  - Data: `~/.local/share/prompthelm` contains bounded run journals
    (`runs/<run-id>.json`), saved briefs (`briefs/<run-id>.md`, or
    `<run-id>-follow-up.md` for a saved follow-up), optional redacted
    transcripts (`transcripts/<run-id>.json`), the persisted Home composer
    draft (`draft.txt`), and the durable per-workspace follow-up queue
    (`queues/<workspace-hash>.json` plus a short-lived `.lock`). Queue requests,
    consent snapshots, authorization hashes, attempts, outcomes
    (summary/tests/Git/tokens), and stale-notice records are sanitized and
    bounded. Planner context staging directories (`prompthelm-plan-*`) are
    temporary directories under `<data>/tmp/` (falling back to the system temp
    directory when no data dir is available) and are removed after planning.
    Override the data root with `PROMPTHELM_DATA_DIR`.
  - Repository overrides: `.prompthelm/config.json` in a workspace, applied
    only after you trust that repository.
- **Redaction and sanitization:** provider text, planner stderr/warnings,
  queued requests, evidence, and summaries are sanitized for terminal
  escape/control sequences, and common secret shapes (bearer tokens, API-key
  prefixes, `password=...`, private-key blocks) are redacted before display
  and persistence. This is best-effort, not a guarantee against every secret;
  avoid putting credentials in tasks or context. Planning lifecycle events stay
  local and are bounded; only the planner CLI sends its own payload upstream.
- **Transcripts:** off by default. When enabled with `transcripts=true`, a
  redacted local transcript is written for each run.
- **Telemetry:** off by default; the `telemetry` setting is reserved and
  PromptHelm sends no telemetry regardless of its value.
- **Clipboard:** `c` / `/copy` uses the local platform clipboard command
  (`pbcopy`, `wl-copy`, `xclip`, or `xsel`). If none is available, PromptHelm
  reports the error with guidance.
- **Git:** diffs, changed files, commits, and optional auto-commits are
  computed locally with Git. The commit policy is off by default.
- **Keep-awake (optional, macOS):** disabled by default (`keep_awake=false`).
  When enabled in `/settings` or with `prompthelm settings set keep_awake true`,
  PromptHelm automatically owns one local `caffeinate -i -w <prompthelm-pid>`
  process while a planning turn, run, or finalization is active and releases it
  when the last workload ends, is cancelled, or fails. Overlapping workloads
  share the one assertion. `K` in the queue/consent screen toggles a manual
  override, and the preference can be changed at runtime without restarting.
  The owned process is stopped on disable, stop, quit, or unexpected
  termination; failures (missing `caffeinate`, early exit) are shown in the
  status line. It prevents **idle system sleep only** while the terminal stays
  open and PromptHelm runs: the display may still dim/sleep and screen locking
  still works. Closed-lid operation needs macOS closed-display mode (typically
  power, an external display, and an external keyboard/mouse); lid-close,
  low-battery, forced, and thermal sleep can still occur. Other platforms report
  that keep-awake is unavailable and continue normally. See
  [docs/macos-keep-awake.md](docs/macos-keep-awake.md).

## Approval, permissions, setup mode, and Git commit policies

The approval screen shows the exact prompt that will be sent to OpenCode as one
argument (never through a shell), the destination model, agent and resolved
routing rationale/evidence/proposed roles/parallel guidance with the delegation
state, working directory, permissions, Git commit policy, setup mode, planner,
context, and a short binding hash. The prompt, destination model, agent,
routing policy/decision evidence, delegation setting, working directory,
permissions, Git policy, hands-free state, planner, planner model, selected
context, and concurrency are all part of the approval fingerprint.

```text
◆ PROMPTHELM │ approve                                              offline demo
────────────────────────────────────────────────────────────────────────────────
Approve execution
Destination model demo/synthetic (offline simulation — nothing is executed or
written)
Agent (default primary) · delegation on
Working directory ~/projects/calculator
Permissions standard · OpenCode non-interactive auto-rejects permission asks
Git policy off (off by default; observe only — leaves changes uncommitted)
Setup mode off · scope global · approval 9f2c1a4b7d03 (opt-in
auto-plan/approve/run; hash binds config)
Planner demo · context 0 file(s)
Exact prompt sent to OpenCode as one argument (data only, no shell):

# Add a safe divide helper to the calculator

## Objective
Add a safe divide helper to the calculator

## Scope
- Make the smallest coherent change that satisfies the objective.
- Keep existing public behavior unless the objective requires a change.
↓ more below — pgdown to scroll
◆ Brief ready (v1) — review, edit, or approve
enter approve & run · v exact prompt · u undo · h hands-free · t trust · ↑↓/pgup/pgdn scroll · m model · g agent · w working dir · b brief · p payload · esc brief
```

From approval:

- `enter` (or `a`) approves and runs immediately.
- `h` toggles hands-free setup for this session (the visible scope updates
  immediately; the approval is marked changed and `enter` reconfirms/re-binds
  the binding hash).
- `m` chooses the destination model, `g` chooses the executor agent, and `w`
  edits the working directory. The agent picker starts with `Auto (capability
  routing)` and `(default primary)`, followed by discovered OpenCode agents.
  Changing any of them invalidates approval.
- `u` undoes the last brief edit/revision and returns to approval with the
  approval rebound; `v` opens the exact prompt full-screen (`c` copies the exact
  bytes; `enter` or `a` approves and runs from there); `p` shows the planner
  payload preview; `t` reviews repository trust.
- `b` or `esc` returns to the brief.
- `↑` / `↓` (or `j` / `k`), `pgup` / `pgdown`, and `space` scroll the prompt.

Permissions:

- `standard` (default) does **not** pass `--auto`. Because OpenCode runs
  non-interactively, permission asks are auto-rejected; PromptHelm shows the
  event and a recovery hint. Switch to `auto` in `/settings` (or
  `prompthelm settings set permissions auto`), then re-approve the run.
- `auto` passes `--auto` only when the installed OpenCode advertises it. It is
  never enabled silently.
- If the installed OpenCode is missing a required flag, PromptHelm fails with
  an actionable error instead of guessing.

### Setup mode (hands-free)

Hands-free setup is opt-in and off by default. It can be configured globally
(`hands_free`), overridden per trusted repository, or toggled for the current
session with `/hands-free` (also `h` on the onboarding, brief, or approval
screens). The UI always shows `Setup mode on/off · scope global|repository|session`.

When hands-free is on, PromptHelm still runs the real flow but removes waiting
points:

- Clarification questions are answered automatically for up to three rounds
  with explicit logged assumptions (visible in the transcript and as
  `hands-free` events in the run journal). If the planner still has questions
  after three rounds, PromptHelm requests a brief one last time and synthesizes
  a scoped fallback brief from the task, context, and assumptions rather than
  blocking on a question screen.
- At the end of planning (with hands-free enabled during planning),
  PromptHelm validates the brief and opens approval automatically. On a trusted
  workspace with a destination model (or the demo) and resolved Auto routing,
  it rechecks the approval fingerprint and starts the run immediately; the
  approval hash is still computed and persisted on the run with
  `HandsFree: true`, so provenance is never lost. If the workspace is
  untrusted, no destination model is selected, or Auto routing asks for fresh
  discovery, it pauses on approval with a visible reason for review. Toggling
  `h` after the brief is already open updates setup mode and requires
  reconfirmation, but does not retroactively auto-start that brief.
- Interactive follow-up refinements stay editable in the brief for review;
  queued hands-free follow-ups auto-approve through the queue consent flow.

### Auto agent routing

`executor_agent` defaults to `auto`. With fresh `opencode debug agents` data,
Auto routing deterministically picks a usable primary agent from discovered
capabilities and the approved brief/task intent:

- Read-only/review/research intent prefers a primary with read-only permissions
  (for example a plan agent); implementation/testing/parallel intent prefers a
  primary that allows edit/shell tools. If the matching kind is unavailable,
  PromptHelm falls back explicitly with a visible `read_only_fallback` or
  `build_fallback` reason.
- Hidden/compaction agents and subagents are never forced as `--agent` primary
  candidates. If only subagents exist, routing asks (`only_subagent_candidates`)
  instead of silently choosing one.
- Stale discovery (for example the OpenCode binary/version changed after
  discovery) asks for fresh discovery before launch. A discovery failure or
  missing OpenCode falls back to OpenCode's default primary with no `--agent`
  flag and records `discovery_error` evidence. Both are visible in approval and
  retention of the run's evidence.
- A saved manual agent name is preserved exactly, even if it is missing or is a
  subagent (`configured_agent_missing`/`configured_agent_subagent` warning).
  An explicitly empty value means the manual OpenCode default primary (no
  `--agent`). A legacy settings file that omits `executor_agent` loads as
  `auto`.
- Offline demo execution bypasses OpenCode routing with `demo_simulator`
  evidence and no OpenCode call.

The approval screen, Home Agent row, picker, and Queue consent all show the
policy and resolved decision. Proposed roles from routing are labelled
`[proposed, not observed]` and never appear as observed activity.

### Delegation and specialist subagents

`delegation` defaults to `true` and can be overridden per trusted repository.
When enabled, the execution prompt includes capability-based delegation
guidance built from fresh `opencode debug agents` discovery:

- Matching specialist subagents are listed as proposed role assignments (for
  example implementation, testing, review) distinct from observed activity;
  discovered read-only specialists are marked `[read-only]`.
- The primary agent remains responsible for integration and verification, is
  told to skip delegation for simple tasks it can finish directly, to keep
  distinct subagents on non-overlapping files/scopes, and not to delegate
  pre-existing uncommitted changes.
- If no specialist matches, discovery fails, or a listed specialist is
  unavailable/fails to start, guidance says to continue gracefully with the
  primary agent and report the fallback without inventing agents or roles.
- `concurrency` (0..16; 0 uses OpenCode's default) is presented to the
  executor as the maximum number of concurrent delegated subagents and stored
  in run metadata and the approval fingerprint.
- Required delegated subagents are observed from OpenCode `task`/subagent tool
  states as soon as they are running. A completed step waits for its active
  delegated work to finish or fail explicitly before evidence/commit
  collection, so delegated edits cannot leak into an unrelated step commit.
  A failed delegated child leaves only its affected stage uncommitted with a
  visible skip reason and preserves its work for review; later verified stages
  can still commit. A child that never reports a terminal outcome by run end
  is marked failed explicitly before finalization. When any delegated child
  failed, trailing-run commit is skipped so unfinished work is not presented
  as verified.

When `delegation` is `false`, the prompt instructs the primary agent to work
directly and not spawn subagents; no specialist role assignments are proposed.
The setting is part of the approval fingerprint and persisted on the run.

### Follow-up queue and hands-free batches

`/queue` opens a durable, per-workspace FIFO queue of follow-up requests stored
atomically under `queues/` in PromptHelm data. It is independent of the active
run and survives restarts:

- Add a request with `a` while a run is active or idle; it is queued without
  interrupting current work. Edit (`e`), reorder (`[`/`]`), pause/resume an item
  (`p`), retry a failed/skipped item (`t`, bounded attempts), remove an
  unstarted pending item (`d`, including while another run is active), or
  cancel an item/batch (`c`/`C`). `x` clears a scope; `space` pauses/resumes the
  queue; `s` stops after the current item; `r` reloads from disk.
- Consent is explicit: `enter` opens a preview of the exact finite pending
  batch and the execution scope (workspace, planner/executor model, agent
  policy, permissions, Git policy, delegation, concurrency, selected context). Pressing
  `enter` there authorizes and arms that exact batch. Submitting a non-empty
  follow-up from `/steer` while a run is active also queues and authorizes the
  updated pending batch without interrupting that run; manual-mode approval of
  each refined brief remains explicit. Later additions, edits, reorders, or
  scope/settings changes invalidate authorization and require re-authorization
  rather than silently expanding the batch.
- The run screen and both follow-up views show queued status when work is
  waiting, starting/running, paused, or needs attention, including count FIFO
  order, request snippets, and authorization state. Review, edit, reorder,
  remove, or cancel pending items in `/queue` without disturbing the active run
  or other queued tasks.
- After each successful run finalizes (including stream drain and Git
  evidence), the next authorized item is claimed durably before side effects.
  In hands-free mode it refines and executes sequentially. In manual mode each
  refined brief pauses for approval, and each success proceeds only after that
  approval. Failures, permission denials, cancellation, stale claims, branch
  changes, duplicate finalizations, pauses, and restarts never launch extra
  work: the queue pauses for review and records a notice/summary. Interrupted
  running items are reconciled to paused/needs-review on startup and never
  rerun automatically.
- `K` toggles a manual keep-awake override from the queue or consent screen
  (see Privacy); with `keep_awake=true`, active workloads acquire and release
  the assertion automatically. The assertion prevents idle sleep only while the
  terminal stays open; closed lid additionally requires macOS closed-display
  mode. Queue progress is persisted so you can also reopen it after an
  interruption.

### Git commit policies

Git verification observes commits since the pre-run base and working-tree
changes against the pre-run snapshot. Pre-existing user changes (dirty before
the run) are always preserved and never swept into an automatic commit; they
remain visible as changed-path evidence for review.

- `off` (default): no automatic commits. Changed paths are observed and shown
  as uncommitted evidence.
- `end`: after a run completes, PromptHelm commits Git-observed paths that
  changed during the run and were not pre-existing (or left uncommitted by an
  executor commit). Executor-created commits are reconciled/deduped, not
  duplicated. The legacy `auto_commit=true` boolean upgrades to `end`.
- `step`: the planner is instructed to create one explicit ordered step per
  independently actionable subtask, with a concrete work label and
  verification/completion boundary, and the execution prompt asks the executor
  to emit standalone `[[PROMPTHELM_STEP_START:<n>]]` /
  `[[PROMPTHELM_STEP_COMPLETE:<n>]]` marker lines using the brief's 1-based
  step numbers (OpenCode `step_start` / `step_finish` events remain model
  turns, not planned steps). The executor emits COMPLETE only after that
  step's verification passes and lets PromptHelm own commits. At each
  explicitly correlated verified step boundary, PromptHelm commits the
  Git-observed paths that changed since the previous boundary before later
  step events are ingested (again excluding pre-existing dirty paths); repeated
  edits to the same file across subtasks each produce a new boundary commit
  when content changed. Steps with no new changes complete without empty
  commits. Failed verification (a reported failing test in the step window or
  a failed completion status) marks the boundary unverified, skips its commit
  with a visible reason, and leaves the changes dirty so a later verified step
  or finalization can still preserve them. Pending boundary evidence is
  finalized before trailing work, and finalization only commits genuinely
  outstanding changed paths as trailing work, preserving earlier incremental
  commits. Each commit records its trigger (`auto-step` or `auto-end`), step
  index, and subject; step evidence is stored with the step boundary.
  Duplicate, out-of-order, and malformed boundaries stay idempotent and
  explicit. Executor commits made during the step are reconciled alongside the
  step commit and never duplicated. Step evidence/commits and finalization wait
  until required delegated subagents are terminal; a failed or unfinished
  delegated child leaves the affected stage (and trailing work) uncommitted
  with the failure and skipped paths surfaced for review.

Commit messages are unbranded (no injected product prefix), bounded, and
derived from the planned step label and brief title/objective/task
(`step N: label — subject`, or `subject` for trailing commits). The actual
work label is always included; generic labels fall back to the brief subject,
and existing conventional-commit prefixes in a label or subject are preserved.
History is never rewritten: only explicit path staging/commit is used.

Set the policy globally or per trusted repository (`--project` writes require
`prompthelm settings trust --dir DIR` first):

```sh
prompthelm settings set git_policy step
prompthelm settings trust --dir .
prompthelm settings set git_policy end --project --dir .
prompthelm settings set hands_free true --project --dir .
```

`auto_commit` remains supported in config files and the CLI for compatibility
and stays synchronized with `git_policy` (`off` means false; `end`/`step` mean
true). The TUI settings screen shows the canonical `git_policy` options (`off`,
`end`, `step`) in an option chooser instead of repeating the legacy boolean.

## Live run and agent inspector

The run view shows observed activity only; it never invents progress or hidden
reasoning. The stable header shows the run ID, status, phase, elapsed time,
last update, distinct agent counts (`live`, `waiting`, `done`, `failed`,
`inactive`), approval waits, source, workspace, model, permissions,
Git policy, observed token total (or `unknown`), and current
blockers. Evidence lines separate streamed model-turn usage from scoped session
totals, list reported tests and Git-verified commits/changes, surface failures
and skipped Git evidence, and summarize Completed versus Remaining observations.
Repeated consecutive events collapse into one row with a `×N` count; the full
sanitized detail remains available in the separate `/logs` view.
OpenCode `step_start`/`step_finish` events are model turns, not planned step
completions; only explicitly correlated planned step boundaries (for example
the `[[PROMPTHELM_STEP_START:<n>]]` / `[[PROMPTHELM_STEP_COMPLETE:<n>]]`
markers requested by the brief) can trigger per-step Git commits, and
ambiguous/pre-existing changes are skipped with a visible reason.

The frames in this section are illustrative, abridged offline-demo views
(synthetic data), abbreviated to about 80 columns where the terminal is wider,
with the workspace path shortened to `~/projects/calculator`. They are not
byte-for-byte captures; run `prompthelm demo --interactive` to see live frames.
The live run view also renders a clickable monitor tab strip (Activity/Logs,
Details, Tests, Changes, Commits) omitted from these shortened frames.

At 80x24 the Agents tree, detail/evidence summary, and timeline are stacked:

```text
◆ PROMPTHELM │ run activity                                         offline demo
────────────────────────────────────────────────────────────────────────────────
✓ Run r-20261225-000310-c94076 DONE · phase completed · elapsed 0.9s
updated 01:03:12
live 0 · waiting 0 · done 3 · failed 1 · inactive 1 · approval waits 1
offline demo (synthetic events)
workspace ~/projects/calculator · model demo/synthetic …
▸ All agents · observed tree (newest activity last)
▸ Active agents · none live or waiting
Background jobs (separate from active agents) · └─   ○ INACTIVE lint: go vet [bg
Approval waits (separate from agents) · ✓ REPLIED reviewer · bash: go test ./...
Inactive agents
  ✓ DONE executor [executor:executor] (executor) · elapsed 0.9s · last: complet…
└─   ✕ FAILED test-runner [child:demo-test-1] (subagent) · blocked: TestDivideB…
└─   ✓ DONE reviewer [child:demo-review-1] (subagent) · elapsed 0.3s · last: co…
└─   ✓ DONE verifier [child:demo-verify-1] (subagent) · elapsed 0.1s · last: co…
Evidence · Active agents: 0 · background: 1 · inactive: 4
Usage: in 2400 · out 700 · total 3900 · $0.0123 · source demo (synthetic)
✕ go test ./... — reported fail
✓ go test ./... — reported pass
TIMELINE · ↓ 1 summary — pgdown · all agents · filter=all · 35 event(s)
◆ ACTIVE     +0.1s demo: execute the approved brief
◆ ✓ Run completed
tab focus · esc · ↑↓ select/scroll · enter drill · f filter · / search …
```

Terminals 100 columns and wider (for example 120x40) use split panes: Agents and
evidence on the left, focused agent detail and scoped timeline on the right.

```text
◆ PROMPTHELM │ run activity                                                                                 offline demo
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
✓ Run r-20261225-000310-c94076 DONE · phase completed · elapsed 0.9s · updated 01:03:12
live 0 · waiting 0 · done 3 · failed 1 · inactive 1 · approval waits 1 · offline demo (synthetic events)
workspace ~/projects/calculator · model demo/synthetic · permissions standard · git policy off
▸ AGENTS · observed                                  │ ALL AGENTS · parent + child activity
▸ All agents · observed tree (newest activity last)  │ Observed active: 0 · root: executor
▸ Active agents · none live or waiting               │ TIMELINE · all agents · filter=all · 35 event(s)
Background jobs (separate from active agents) · └─   │ ◆ ACTIVE     +0.1s demo: execute the approved brief
Approval waits (separate from agents) · ✓ REPLIED re │ ◆ ACTIVE     +0.1s step 1 started (demo)
Inactive agents                                      │ ○ TEXT       +0.1s Demo: reading calc.go and delegating tests plu
  ✓ DONE executor [executor:executor] (executor) · … │ ✓ TOOL       +0.2s read · calc.go → package calc (demo)
└─   ✕ FAILED test-runner [child:demo-test-1] (suba… │ ✓ TOOL       +0.2s task · delegate to test-runner: write and run
└─   ✓ DONE reviewer [child:demo-review-1] (subagen… │ ◆ ACTIVE     +0.2s test-runner Write and run edge-case tests for
└─   ✓ DONE verifier [child:demo-verify-1] (subagen… │ ✓ TOOL       +0.2s task · delegate to reviewer: review division-b
                                                     │ ◆ ACTIVE     +0.2s reviewer Review division-by-zero handling and
Evidence · Active agents: 0 · background: 1 · inacti │ ◆ ACTIVE     +0.2s lint: go vet background job waiting: go vet ./
Usage: in 2400 · out 700 · total 3900 · $0.0123 · so │ ▲ WAIT       +0.2s lint: go vet waiting for lint: go vet (demo)
✕ go test ./... — reported fail                      │ ▲ PERM       +0.3s reviewer bash: go test ./... (synthetic approv
✓ go test ./... — reported pass                      │ ○ TEXT       +0.3s test-runner Demo: writing TestDivideByZero and
○ FILE calc.go (reported, not Git-verified)          │ ○ INFO       +0.3s test-runner bash · go test ./... (demo attempt
                                                     │ ✓ PERM       +0.5s reviewer approved by demo simulator
                                                     │ ✕ ERROR      +0.5s test-runner bash · go test ./... → FAIL: TestD
                                                     │ ✕ TEST FAIL  +0.5s test-runner go test ./... — reported fail (syn
                                                     │ ✕ FAILED     +0.5s test-runner TestDivideByZero failed on first r
                                                     │ ○ TEXT       +0.6s Demo: first test run failed for divisor 0; add
                                                     │ ✓ TOOL       +0.6s edit · calc.go → added divide-by-zero guard (d
                                                     │ ○ FILE       +0.6s reported file change: calc.go (demo, not Git-v
                                                     │ ▲ RETRY      +0.6s retry after fixing divide-by-zero (demo)
                                                     │ ✓ TOOL       +0.6s task · delegate to verifier: rerun tests after
                                                     │ ◆ ACTIVE     +0.6s verifier Re-run calculator tests and lint afte
                                                     │ ✓ TOOL       +0.6s reviewer review · calc.go → division guard mat
                                                     │ ✓ DONE       +0.6s reviewer Review approved: error contract is ex
                                                     │ ✓ TOOL       +0.7s verifier bash · go test ./... → PASS (demo rec
                                                     │ ✓ TEST PASS  +0.7s verifier go test ./... — reported pass (synthe
                                                     │ ✓ DONE       +0.7s verifier Re-ran tests after guard
                                                     │ ✓ TOOL       +0.7s lint: go vet bash · go vet ./... → PASS (demo)
                                                     │ ○ INACTIVE   +0.7s lint: go vet background job finished (demo)
◆ ✓ Run completed
tab focus · esc · ↑↓ select/scroll · enter drill · f filter · / search · x failure · d diff · r runs
```

What you can inspect:

- **Agents tree:** parent/child delegation with stable IDs, role, current task,
  last meaningful action, elapsed time, blockers, and status. Nested parent
  rows and selected-agent detail distinguish live descendants from spawned
  descendants. Missing parents, duplicate/out-of-order/late events, cycles,
  and unknown values are tolerated and shown as unknown or promoted rows instead
  of disappearing.
- **Dashboard summary:** the run header packs the run ID/status/phase/elapsed
  and agent counts into bounded rows, then shows plain-language `Now:`, `Next:`,
  and `blockers:` derived only from active/waiting/failed agents, open approval
  waits, planned pending steps, and observed errors. On terminals taller than 20
  rows it also groups concurrent operations (`● N running`, `✕ N failed`,
  `◐ N waiting`, `✓ done`) with glyphs plus words so status never relies on
  color alone; at 64x20 the header counts and agent tree still distinguish
  concurrent work. Long Unicode IDs/workspaces and wide rune paths are clipped
  by display width so labels stay visible at 64x20; all inspected sizes match
  color and mono themes.
- **Home activity overview:** Home reports idle, active run, last completed or
  failed run (with attention cues), multi-run history, and live follow-up queue
  state. For an active run it mirrors the grouped operations overview and
  switches the primary action from `Plan` to `Live run`.
- **Monitor tabs:** `1`-`5` (or clicking the tab strip) switch between
  Activity/Logs, Details, Tests, Changes, and Commits. `[` / `]` select a plan
  step. On non-activity tabs, `↑` / `↓`, `pgup` / `pgdown` / `space`, `home` /
  `end` scroll the tab, and `x` returns to Activity while jumping to a failure.
- **Filter chooser:** `f` (or the Filter action) opens a five-row chooser for
  All/Tools/Errors/Text/Tests with the current choice marked. Use arrows or
  `1`-`5` to move the highlight, then `enter`, or click a row. `esc` cancels
  without changing the filter; choosing All resets it. Applying a filter
  preserves the selected agent, focus pane, and scroll position. Resizing
  closes the chooser and rebuilds click zones so stale rows cannot be hit.
- **Separate sections:** active agents, background jobs, approval waits, and
  inactive/finished agents are shown separately (so a waiting approval or
  background job is not confused with a failed agent).
- **Drill-down:** press `enter` on an agent to see its scoped detail, parent
  path, task, last action, blocker, tool/retry/attempt metrics, session ID, and
  filtered events.

```text
◆ PROMPTHELM │ agents                                               offline demo
────────────────────────────────────────────────────────────────────────────────
Observed agents · drill-down
  INACTIVE lint: go vet · background (0.4s) · last activity 01:03:12
  DONE executor · executor (0.9s) · last activity 01:03:12
▸ FAILED test-runner · subagent (0.2s) · last activity 01:03:11
  DONE reviewer · subagent (0.3s) · last activity 01:03:11

test-runner (subagent)
ID child:demo-test-1  ✕ FAILED
Task Write and run edge-case tests for safe division
Path executor [executor:executor] → test-runner [child:demo-test-1]
Elapsed 0.2s · last activity 01:03:11
Last action failed: TestDivideByZero failed on first run (demo)
▲ Blocked TestDivideByZero failed on first run (demo)
Tools 1 (last bash) · retries 0 · attempts 0
✕ TestDivideByZero failed on first run (demo)
Events · filter=all · 6
◆ ACTIVE     +0.2s Write and run edge-case tests for safe division
○ TEXT       +0.3s Demo: writing TestDivideByZero and running the package …
○ INFO       +0.3s bash · go test ./... (demo attempt 1)
✕ ERROR      +0.5s bash · go test ./... → FAIL: TestDivideByZero (demo)
◆ ✓ Run completed
↑↓ agent · esc back · f filter · / search · x failure · pgup/pgdn scroll
```

Evidence labels:

- **Reported** — test results reported by the OpenCode/demo executor. They are
  not re-run by PromptHelm unless the executor reports them.
- **Git-verified** — changed files and commits observed with Git against the
  pre-run snapshot (for real runs; demo changes are synthetic).
- **Usage/cost** — shown only when the provider supplies it; otherwise
  `unknown`.
- **No synthetic reasoning/progress** — PromptHelm does not invent completion
  or hidden reasoning. Provider text is sanitized and truncated to fit the
  frame.
- **Usage vs session evidence** — streamed OpenCode `step_finish` usage is
  shown as `Usage:`; `/sessions` (workspace-verified OpenCode session
  discovery) can attach provider-supplied session totals shown as
  `Session (scoped): ... · separate from streamed usage`. The two are never
  summed together, so tokens are not double counted; missing provider fields
  stay `unknown` instead of rendering as zero.
- **Agent folding and mouse** — `←` / `→` (or `h` / `l`) fold/expand agent
  subtrees; clicking selects, double-clicking opens/chooses, clicking a star in
  the model picker toggles a favorite, and the wheel scrolls lists and run
  panes. Mouse reporting is enabled in the TUI.
- **Steering and follow-ups** — `u` in the run view or summary (or `/steer`)
  opens steering for the viewed run. The default view is concise and
  plain-language (outcome, unresolved/failed/blocked items, next actions, and
  the approval requirement); `ctrl+d` toggles the detailed technical view
  (verified completed/remaining work, changes, tests, commits, tokens,
  continuation plan, prompt delta, and the exact approved prompt) without
  losing the draft or target. With an active run, `enter` validates a non-empty
  follow-up, persists and authorizes it in the durable FIFO queue without
  cancelling, pausing, restarting, or altering the active run. Repeated
  submissions queue in order. Only after the predecessor's process exit,
  stream drain, evidence collection, and Git finalization does the queue claim
  and refine the next item against the latest finalized predecessor context;
  duplicates never dispatch twice. After a completed run, `enter` refines the
  follow-up with the planner. The follow-up/change of direction is appended to
  the approved brief, the prompt delta is shown, and stale approval is reset (a
  new approval hash binds the follow-up, continuation mode, and reason).
  A continuation is a new run linked with `resume_of`; the original run is
  preserved and never replayed silently. It resumes the recorded OpenCode
  session only when the source run is terminal and the workspace and model
  still match; otherwise it starts an explicitly labelled fresh continuation
  with the visible reason. Follow-ups and persisted outcome fields are
  sanitized; opt-in transcripts remain redacted.
- **End-of-run summary** — `s` in the run view or `/summary` opens the persisted
  summary: headline/outcome status, Completed (observed), Remaining / unresolved,
  Next actions, Git evidence (verified commits and uncommitted paths, or none
  observed), Evidence notes, and actions (`enter` view run, `u` steer, `d` diff,
  `r` runs, `n` new task, `c` copy). Every finished summary persists a concise
  outcome, token/cost usage, and next actions for completed, failed, cancelled,
  and interrupted runs. The summary is also saved in the run journal and shown
  by `prompthelm runs show ID`.

While a run is active, `esc` detaches to Home without stopping it (Home shows
an active-run notice; `/run` returns to the active run), while `/runs` opens the
saved-runs browser. `ctrl+c` cancels the active run even while another
PromptHelm screen is open over it, and cancels planning or questions on their
own screens; on the Brief screen use `esc`.

## Shortcuts

The default palette key is `ctrl+k` and the default help key is `?` (both are
remappable in settings). `?` opens help directly when the Home composer is empty
or still holds the untouched demo prefill; otherwise it types into the composer.

### Global and Home composer

| Key | Action |
|---|---|
| `enter` | Submit task / run slash command / send answer |
| `ctrl+j`, `alt+enter`, `shift+enter` | Insert a newline in the composer (paste may contain newlines) |
| `ctrl+k` | Open the searchable command palette |
| `ctrl+o` | Open the context picker |
| `ctrl+u` | Clear the Home composer or active text filter/editor |
| `ctrl+w` | Delete the previous word in the composer or run search |
| `?` | Help (when Home composer is empty or demo prefill is untouched) |
| `/` | At the Home composer: start a slash command; outside text screens: open palette (run activity and agent drill-down use `/` for event search) |
| `esc` | Home: preserve a non-empty draft and dismiss an error; elsewhere: cancel/back and restore the task where applicable |
| `ctrl+c` | Cancel active planning/questions or an active run (stops the process group); quit when nothing is running (on Brief use `esc`) |
| `home`, `end` | Jump to start/end in lists and scrollable views |
| `pgup`, `pgdown`, `space` | Page up/down in scrollable views |

### Onboarding and `/connect`

| Key | Onboarding | `/connect` |
|---|---|---|
| `↑`, `↓`, `j`, `k` | Select planner | Select planner |
| `home`, `end` | First/last planner | First/last planner |
| `enter` | Use selected planner and continue | Use selected planner and continue |
| `m` | Choose destination model | — |
| `s` | Open settings | — |
| `h` | Toggle hands-free setup for this session | — |
| `l` | Run the official interactive login for the selected planner | Same |
| `r` | Probe / re-probe planners and OpenCode | Same |
| `t` | Review repository trust (when untrusted repo settings exist) | Same |
| `?` | Help | Help |
| `esc` | — | Back to Home |
| `q` | Quit | Quit |

### Planning, questions, brief, and approval

| Screen | Keys |
|---|---|
| Clarifying questions | `enter` send answer · `ctrl+j` / `alt+enter` / `shift+enter` newline · `esc` cancel (restores task; follow-up preserves draft/source) · `ctrl+c` cancel |
| Planning in progress | `esc` or `ctrl+c` cancel planning and restore task to composer (follow-up preserves steer draft/source) · observed lifecycle shows planner profile, stages, tool/retry counts, bounded warnings/stderr, silent-wait hint, and ignores duplicate/late events |
| Brief review | `↑↓` / `j` / `k`, `home` / `end`, `pgup` / `pgdown` select field · `e` or `enter` edit · `u` undo · `a` approve · `h` toggle hands-free · `r` revise · `d` diff · `c` copy exact prompt · `s` save · `v` exact prompt · `p` planner payload · `esc` cancel (follow-up returns to steer preserving draft/source) |
| Brief field editor | `enter` save · `ctrl+j` / `alt+enter` / `shift+enter` newline · `esc` cancel |
| Revise brief | `enter` request revision · `ctrl+j` / `alt+enter` / `shift+enter` newline · `esc` back |
| Approval | `enter` or `a` approve & run · `v` exact prompt · `u` undo · `h` toggle hands-free (reconfirm with `enter`) · `t` trust repository · `↑↓` / `j` / `k`, `pgup` / `pgdown`, `space` scroll · `m` model · `g` agent · `w` working directory · `b` or `esc` brief · `p` planner payload |
| Working directory editor | `enter` confirm · `esc` cancel |
| Diff or payload preview | `↑↓` / `j` / `k` scroll · `pgup` / `pgdown` / `space` page · `g` top · `G` bottom · `esc` / `q` / `enter` back |
| Exact prompt | `↑↓` / `j` / `k`, `pgup` / `pgdown` / `space`, `home` / `g`, `end` / `G` scroll · `c` copy exact bytes · `esc` / `q` back · `enter` or `a` approve & run when opened from approval |

### Context picker, model picker, and agent picker

| Screen | Keys |
|---|---|
| Context picker | Type to filter · `↑↓`, `pgup` / `pgdown`, `home` / `end` move · `space` toggle file · `ctrl+a` select filtered files within limits · `ctrl+x` clear all · `ctrl+p` preview highlighted file · `backspace` / `ctrl+h` delete filter char · `ctrl+u` clear filter · `enter` confirm · `esc` cancel |
| Model picker | Type to filter · `↑↓` or `ctrl+p` / `ctrl+n`, `home` / `end`, `pgup` / `pgdown` move · `enter` choose · `ctrl+r` refresh discovery · `ctrl+f` toggle favorite · `ctrl+t` favorites only · `ctrl+u` clear filter (or `backspace` / `ctrl+h` delete char) · `esc` back |
| Agent picker | Type to filter · `↑↓` or `ctrl+p` / `ctrl+n`, `home` / `end`, `pgup` / `pgdown` move · `enter` choose · `ctrl+r` refresh discovery · `ctrl+u` clear filter (or `backspace` / `ctrl+h` delete char) · `esc` back |

### Run activity and agent drill-down

| Screen | Keys |
|---|---|
| Run activity | `1`-`5` or click tab strip switch monitor tabs (Activity/Logs, Details, Tests, Changes, Commits) · `[` / `]` select plan step · `tab` / `shift+tab` / `a` switch focus (Agents ↔ timeline) · `↑↓` / `j` / `k` select agent or scroll · `pgup` / `pgdown` / `space` page · `home` / `end` top/end of the focused pane · on other tabs scroll with `↑↓` / `pgup` / `pgdown` / `space` / `home` / `end` and click the tab strip to switch tabs · `enter` open agent drill-down · `←` / `→` or `h` / `l` fold/expand agent subtree · `f` open filter chooser (arrows/`1`-`5` move highlight · `enter` apply · `esc` cancel · choose All to reset) · `/` search observed events · `x` jump to failure · `s` summary · `u` steer · `d` Git diff · `r` saved runs · `p` planner payload preview · `esc` detach/back · `ctrl+c` cancel active run |
| Summary | `↑↓` / `j` / `k`, `pgup` / `pgdown` / `space` scroll · `g` top · `end` / `G` bottom (pinned across resize) · `enter` or `v` view run · `u` steer/follow-up · `d` Git diff · `r` saved runs · `n` or `home` new task · `c` copy summary · `esc` / `q` back |
| Steer | Type follow-up (multi-line `ctrl+j` / `alt+enter` / `shift+enter`) · `enter` queue & authorize a non-empty follow-up for a live run without interrupting it, or prepare the continuation approval for a completed run · `ctrl+d` toggle concise/detailed view (draft/target preserved) · `ctrl+p` inspect full approved prompt (read-only: typing never edits the draft; `↑↓` / `j` / `k` / `space` / `pgup` / `pgdown` / `home` / `end` scroll) · `↑↓` / `pgup` / `pgdown` / `home` / `end` / wheel scroll compose view · `esc` back (draft preserved for the same run) |
| Sessions (`/sessions`) | `↑↓` / `j` / `k`, `home` / `end` select · `enter` attach session evidence to the current run · `r` / `ctrl+r` refresh discovery · `esc` / `q` back |
| Run logs (`/logs`) | `↑↓` / `j` / `k`, `pgup` / `pgdown` / `space`, `home` / `end` scroll · `esc` / `q` / `enter` back |
| Agent drill-down | `↑↓` / `j` / `k`, `home` / `end` select agent · `f` open filter chooser (arrows/`1`-`5` move highlight · `enter` apply · `esc` cancel · choose All to reset; preserves selected agent) · `/` search agent events · `x` jump to failure · `pgup` / `pgdown` / `space` scroll · `esc` or `q` back to run |
| Queue (`/queue`) | `a` add request · `enter` review/authorize batch consent · `e` edit · `[` / `]` reorder · `p` pause/resume item · `t` retry · `d` remove · `c` cancel item · `C` cancel batch · `x` clear scope · `space` pause/resume queue · `s` stop after current · `K` keep-awake · `r` reload · `↑↓` / `home` / `end` / `pgup` / `pgdown` select · mouse rows/actions · `esc` back |
| Queue consent | `enter` authorize and arm exact finite batch · `K` keep-awake · `↑↓` / `j` / `k`, `pgup` / `pgdown`, `home` / `end` scroll · `esc` back |
| Queue clear scope | `↑↓` / `j` / `k` select · `enter` clear scope · `esc` cancel |
| Run search | Type query · `enter` apply · `ctrl+u` clear · `ctrl+w` delete previous word · `esc` cancel |
| Saved runs browser | `↑↓` / `j` / `k`, `home` / `end`, `pgup` / `pgdown` move · `enter` view run · `r` prepare resume/retry · `d` Git diff · `R` refresh · `esc` back |
| Help | `↑↓` / `j` / `k`, `pgup` / `pgdown` / `space`, `home` / `end` scroll · `esc` / `enter` / `q` / `?` close |

### Command palette, settings, and trust

| Screen | Keys |
|---|---|
| Command palette | Type to filter · `↑↓` or `ctrl+p` / `ctrl+n`, `home` / `end`, `pgup` / `pgdown` move · `enter` run · `ctrl+u` clear filter · `esc` close |
| Settings | `↑↓` / `j` / `k`, `home` / `end`, `pgup` / `pgdown` move · `enter` or `space` open the option chooser on choice/boolean rows or edit text/numeric values · `p` toggle Global/Repository scope · `u` clear a repository override (Repository scope) · `t` trust repository · `esc` or `q` back |
| Setting option chooser | `↑↓` / `j` / `k` / `h` / `l`, `1`-`9`, `home` / `end`, `pgup` / `pgdown` move · `enter` apply · `esc` cancel without changing · click a row or wheel scroll; current and default values are labelled |
| Setting editor | `enter` save · `esc` cancel · validation errors stay visible with recovery guidance |
| Trust repository | `y` / `Y` / `enter` trust · `n` / `N` / `u` untrust · `esc` cancel |

## Slash commands

Type these at the Home composer (or find them in the `ctrl+k` palette).
`/help` lists them in the TUI as well.

| Command | What it does |
|---|---|
| `/help` | Show commands, keys, status symbols, and evidence notes |
| `/home` | Return to the task composer |
| `/run` | Return to the active or current run view |
| `/connect` | Planner status, login, and OpenCode check |
| `/context` | Choose project files to copy into the planner directory |
| `/preview` | Show the exact planner payload |
| `/brief` | Open the editable brief |
| `/revise` | Ask the planner to revise the brief |
| `/approve` | Review the exact prompt, model, and working directory |
| `/model` | Discover and choose the destination OpenCode model |
| `/agents` | Pick the executor agent, or open agent drill-down from a run |
| `/runs` | Browse saved runs and resume safely (`/resume` alias opens this list) |
| `/diff` | Show the observed Git working-tree diff |
| `/settings` | Edit settings with visible choices, ranges, formats, and current/default markers (global or repository scope) |
| `/hands-free` | Toggle hands-free setup mode for this session (shows global/repository/session scope) |
| `/summary` | Open the persisted end-of-run summary, evidence, and action menu |
| `/sessions` | Discover workspace-verified OpenCode sessions and attach session usage evidence |
| `/logs` | Show the detailed sanitized run log separately from the overview |
| `/steer` | Queue a live follow-up or inspect the approved prompt and continue a run (`/followup` / `/follow-up` alias) |
| `/queue` | Durable FIFO follow-up queue, hands-free batch consent, and keep-awake toggle |
| `/trust` | Trust or untrust this repository's settings |
| `/stop` | Cancel the active planning or execution |
| `/copy` | Copy the exact execution prompt to the clipboard |
| `/save` | Save the current brief into PromptHelm data |
| `/clear` | Clear the current planning state |
| `/demo` | Start the offline guided demo |
| `/palette` | Open the searchable command palette |
| `/quit` | Quit PromptHelm |

## Settings and repository overrides

Open `/settings` in the TUI, or use the CLI:

```sh
prompthelm settings path
prompthelm settings list
prompthelm settings list --json
prompthelm settings options
prompthelm settings options permissions
prompthelm settings options retention_max_runs --json
prompthelm settings get permissions
prompthelm settings set permissions auto
prompthelm settings set executor_model "provider-b/team/model-b#high"
prompthelm settings get executor_model
prompthelm settings set git_policy step
prompthelm settings get git_policy
prompthelm settings set hands_free true
prompthelm settings set delegation false
prompthelm settings get delegation
prompthelm settings trust --dir .
prompthelm settings set executor_agent "build" --project --dir .
prompthelm settings set git_policy end --project --dir .
prompthelm settings get executor_agent --project --dir .
prompthelm settings get git_policy --project --dir .
prompthelm settings set delegation false --project --dir .
prompthelm settings get delegation --project --dir .
prompthelm settings untrust --dir .
```

Finite-choice settings show their available values before submission. In the
TUI, `enter`/`space` on a choice or boolean row opens a chooser that labels the
current value and the shipped default (and, in Repository scope, whether the
row inherits the global value or is an override); text, numeric, model, and
agent rows show format/range guidance, and validation errors stay visible with
recovery instructions. Rows are marked `default`/`custom` in Global scope and
`inherit`/`override` in Repository scope. Model and agent pickers label the
current and default values and cover loading, empty, refresh-failure, and
discovery-failure states.

`prompthelm settings options [KEY] [--json]` prints the authoritative choices,
ranges, formats, defaults, and guidance shared with validation and the TUI.
`settings set` errors include the expected values and point to
`prompthelm settings options KEY`; the existing `settings list --json` output
shape is unchanged.

Global settings are stored in `~/.config/prompthelm/config.json` (or
`$PROMPTHELM_CONFIG_DIR/config.json`). Configuration flags and environment:

- `PROMPTHELM_CONFIG_DIR` / `PROMPTHELM_DATA_DIR` override the config and data
  directories respectively.
- `XDG_CONFIG_HOME` / `XDG_DATA_HOME` are used when the `PROMPTHELM_*`
  variables are unset.
- `--dir DIR` chooses the workspace for a command or UI launch.
- `--screen settings|connect|runs|help` opens the TUI directly on that screen.
- `--no-color` disables TUI colors; theme `mono` is the persistent equivalent.
- `PROMPTHELM_DARK_BACKGROUND=1` (dark) or `0` (light) pins adaptive color
  selection when terminal background detection is ambiguous.

Global settings and defaults:

| Key | Default | Purpose |
|---|---|---|
| `planner` | `""` (auto → demo) | Planner adapter (`codex`, `claude`, `demo`, or empty); first launch shows the planner picker |
| `planner_model` | `""` | Optional model passed to the planner CLI; empty uses its default |
| `executor_model` | `""` | OpenCode destination model (`provider/model`, multi-slash and `#variant` preserved) |
| `executor_agent` | `auto` | `auto` selects an OpenCode primary from freshly discovered capabilities; a manual name is preserved exactly; explicit `""` means the manual OpenCode default primary (no `--agent`); legacy omitted fields load as `auto` |
| `permissions` | `standard` | `standard` omits `--auto`; `auto` passes `--auto` when advertised |
| `workspace` | `""` (launch cwd) | Default workspace directory |
| `git_policy` | `off` | `off` observe only · `end` commit changed paths after a completed run · `step` commit at completed step boundaries plus trailing work |
| `auto_commit` | `false` | Legacy compatibility boolean kept synchronized with `git_policy` (`false` when policy is `off`); CLI/config only, hidden in the TUI |
| `hands_free` | `false` | Opt-in setup mode: auto-plan, log assumptions for clarifications, auto-approve, run |
| `keep_awake` | `false` | Opt-in macOS idle-sleep prevention while workloads run (`caffeinate -i`); display may sleep and screen lock still works; closed lid needs macOS closed-display mode; toggles at runtime |
| `delegation` | `true` | Capability-based delegation to matching specialist subagents; `false` keeps execution primary-only with no subagents |
| `concurrency` | `0` (range 0..16) | Maximum concurrent delegated subagents (0 uses the OpenCode default); passed as delegation guidance and stored in run metadata and the approval fingerprint |
| `log_level` | `info` | Reserved compatibility field (`debug`, `info`, `warn`, `error`); local output is not filtered by level yet |
| `theme` | `harbor` | `harbor`, `contrast`, or `mono` (no color) |
| `compact` | `false` | Reserved compatibility flag; dense layout is chosen from terminal size |
| `transcripts` | `false` | Opt-in redacted local transcript persistence |
| `telemetry` | `false` (reserved) | No telemetry is sent; compatibility field only |
| `key_palette` | `ctrl+k` | Palette binding (for example `ctrl+k` or `alt+p`) |
| `key_help` | `?` | Help binding; must differ from `key_palette` |
| `retention_max_runs` | `50` | Keep the newest N run journals (1..10000) |
| `retention_max_events` | `2000` | Events stored per run journal (50..200000) |
| `retention_max_disk_mb` | `8` | Run-journal disk budget in MB (1..1024) |
| `favorites` | empty | Comma-separated favorite model IDs shown with `★` |

Repository overrides live in `.prompthelm/config.json` and **only apply after
you trust the repository**:

- In the TUI, open `/settings`, press `p` for Repository scope, press `t` to
  trust first if the repository is untrusted, then edit a value. Press `u` on a
  repository-scoped row to clear that override and inherit the global value.
- From the CLI, run `prompthelm settings trust --dir DIR` (it previews the
  requested overrides) and then
  `prompthelm settings set KEY VALUE --project --dir DIR`.
- Overridable keys: `planner`, `executor_model`, `executor_agent`,
  `permissions`, `git_policy`, `hands_free`, `delegation` (shown in the TUI),
  plus legacy `auto_commit` and `concurrency` for CLI/config compatibility.
- The TUI `/settings` screen shows canonical rows and hides legacy/reserved
  compatibility fields (`auto_commit`, `concurrency`, `log_level`, `compact`,
  `telemetry`), which remain available through config files and
  `prompthelm settings` (including `prompthelm settings options`).
- Untrusted repository settings are never applied; `prompthelm settings trust`
  also re-reads and validates the file before recording trust. `untrust` removes
  trust, and deleting `.prompthelm/config.json` removes the overrides.

## Stop, resume, and recovery

- **Stop planning:** `esc` cancels planning, questions, or brief and restores
  your task to the composer (follow-up review returns to steer preserving the
  draft/source). `ctrl+c` cancels active planning or questions; on the Brief
  screen use `esc`, because `ctrl+c` quits when no run is active. `/stop`
  cancels active planning or execution.
- **Stop an active run:** `ctrl+c` cancels the active run and signals its
  process group. The run ends as cancelled and keeps its observed timeline and
  session ID when one was recorded.
- **Detach without stopping:** `esc` in the run view returns to Home while the
  run continues in the background. Home shows the active run and `/run` returns
  to it. `/runs` can also view it.
- **Resume from saved runs:** open `/runs` (or run `prompthelm runs list`),
  select a run, and press `r`. PromptHelm prepares a resume approval:
  - If the run recorded an OpenCode session ID, approval uses a continuation
    prompt and resumes that session with `--session ID`; completed mutations are
    not replayed.
  - If no session ID was recorded (for example a cancelled or planner-only
    run), the prompt is a fresh continuation/retry and the UI says so.
  - Review the prompt and press `enter` to approve. The new run is linked as a
    resume/retry of the earlier one.
- **Steer or change direction:** from a run press `u` (or `/steer`), or open the
  summary and press `u`. The default view is concise; `ctrl+d` toggles the
  detailed technical view, and `ctrl+p` inspects the full approved prompt. Type
  a follow-up. With a live run, a non-empty `enter` queues and authorizes it
  without stopping the run; it starts only after the active run finalizes, in
  FIFO order, and each follow-up receives the latest finalized predecessor
  context. Empty submissions are rejected and leave the draft untouched.
  Cancellation pauses retained queued work for review. After a completed run,
  `enter` refines the follow-up into the editable brief; review the delta and
  the new approval (the prior approval is always reset). The continuation
  resumes the recorded session only when the run status is terminal and
  workspace/model still match; otherwise the UI and exact prompt explain the
  fresh fallback. The old run is never mutated or replayed silently.
- **Stale running journals:** if a saved run still says running but no live
  process is attached (for example after the terminal was killed), the runs
  browser shows a hint after two minutes; treat it as interrupted and press `r`
  to resume/retry.
- **Recovery hints:**
  - Missing planner or OpenCode: run `prompthelm doctor` or
    `prompthelm connect`; install the CLI and ensure it is on `PATH`, then
    press `r` in `/connect` (or `ctrl+r` in model/agent pickers).
  - Planner not authenticated: run the official login (`codex login`,
    `claude auth login`) or press `l` in `/connect`; verify with
    `prompthelm connect <planner>`.
  - Empty model picker: configure a provider with `opencode auth login`, check
    `opencode models` / `opencode debug agents`, then press `ctrl+r` in the
    picker.
  - Permission auto-rejected during execution: switch `permissions` to `auto`
    in `/settings` or with `prompthelm settings set permissions auto`, then
    re-approve. Re-approval is required because settings changed.
  - Invalid settings: `prompthelm doctor` exits non-zero and prints the
    validation error; run `prompthelm settings options KEY` to see accepted
    choices, ranges, formats, and defaults, then fix the value with
    `prompthelm settings set ...` or edit the file reported by
    `prompthelm settings path`.
  - Errors in the TUI stay visible until the next status/action or until
    dismissed with `esc` when the composer is empty.
  - Copy to clipboard failed: install `pbcopy` (macOS), `wl-copy`, `xclip`, or
    `xsel`; the brief remains available and can be saved with `s`.

Inspect saved runs without the TUI:

```sh
prompthelm runs list
prompthelm runs list --json
prompthelm runs show RUN_ID
prompthelm runs show RUN_ID --json
```

`runs show` prints the persisted Git policy, setup mode, observed steps with
their commits and changed-path counts, continuation provenance (`resume_of`,
mode/reason, follow-up), and summary lines (headline, outcome, usage, completed,
remaining, next actions, commits, uncommitted paths) in addition to the brief,
event count, and usage. `--json` includes the full schema (`steps`, `summary`,
`approval_hash`, `git_policy`, `hands_free`, `delegation`, `session_usage`, etc.).

## Noninteractive CLI reference

```sh
prompthelm version
prompthelm help
prompthelm doctor [--json] [--dir DIR]
prompthelm demo [--interactive] [--dir DIR]
prompthelm settings path
prompthelm settings list [--json] [--dir DIR]
prompthelm settings options [KEY] [--json]
prompthelm settings get KEY [--project] [--dir DIR]
prompthelm settings set KEY VALUE [--project] [--dir DIR]
prompthelm settings trust|untrust [--dir DIR]
prompthelm runs list [--json]
prompthelm runs show ID [--json]
prompthelm models [--json] [filter]
prompthelm agents [--json]
prompthelm connect [codex|claude|demo] [--login]
prompthelm ui [--dir DIR] [--demo] [--no-color] [--screen settings|connect|runs|help]
```

`prompthelm` with no command launches the TUI. A leading flag such as
`prompthelm --demo` or `prompthelm --dir ../project` also launches the TUI.
`prompthelm demo --interactive` launches the TUI in demo mode, and
`prompthelm ui --screen settings|connect|runs|help` opens that TUI screen.
`--project` reads or writes `.prompthelm/config.json`; writes require the
repository to be trusted first.

## Troubleshooting

### `prompthelm: command not found`

`go install ./cmd/prompthelm` installs outside the repository into the Go
binary directory, which may not be on your `PATH`:

```sh
go env GOBIN    # if non-empty, the binary is here
go env GOPATH   # otherwise it is in $GOPATH/bin
export PATH="$(go env GOPATH)/bin:$PATH"
hash -r
which prompthelm
prompthelm version
```

Add the `export PATH=...` line to your shell profile (for example `~/.zshrc`
for zsh, or `~/.bashrc` / `~/.profile` for bash) so new terminals find it. If
`GOBIN` is set, use `export PATH="$(go env GOBIN):$PATH"` instead. As a quick
fallback without changing `PATH`:

```sh
"$(go env GOPATH)/bin/prompthelm" version
# or, for the local build:
./bin/prompthelm version
```

### First launch, terminal rendering, and colors

- **Windows/terminal size:** the layout is designed for 80x24 and wider and is
  tested at 64x20, 80x24, 120x40, and 250x32, including live resize across
  brief, approval, run, summary, and help screens. Resize the terminal if
  content is clipped; lists and scrollable views support `pgup` / `pgdown` /
  `home` / `end`.
- **No color / accessibility:** run `prompthelm --no-color` or set
  `prompthelm settings set theme mono`. Every status glyph
  (`✓ ◆ ● ◐ ▲ ✕ ○ ★`) is paired with a text label.
- **Adaptive colors look wrong on a light/dark terminal:** set
  `PROMPTHELM_DARK_BACKGROUND=1` for a dark background or `0` for a light one,
  or use `theme mono`.
- **Old terminal title/background query:** PromptHelm pins Bubble Tea's
  background detection without sending a blocking OSC 11 query, so startup
  works in plain PTYs and CI. If your terminal is unusual, the environment
  override above avoids detection entirely.
- **Unicode/emoji or wide characters:** frame widths use display-cell width
  measurement; if a line looks too wide, resize or use the `mono` theme and
  report the text.

### Planners and OpenCode are not detected

```sh
prompthelm doctor
prompthelm connect codex
prompthelm connect claude
prompthelm connect demo
prompthelm models
prompthelm agents
```

Check that the CLI is on the same `PATH` as PromptHelm (`which codex`,
`which claude`, `which opencode`). In `/connect`, press `r` to re-probe. Missing
CLIs do not prevent the offline demo or `prompthelm doctor --json` from
working; install the missing CLI and follow its setup hint.

### Execution issues

- **"Choose a destination model first":** open `/model` or run
  `prompthelm models` and select a model before approving a real run.
- **Run ends `incomplete`:** OpenCode exited 0 without a completion event. Check
  the timeline/error text, verify the model/provider, and retry from `/runs`
  with `r`.
- **Permission requests are auto-rejected (`standard`):** expect a visible event
  and hint; switch `permissions` to `auto` and re-approve.
- **Repository overrides ignored:** trust the repository with `t` in `/trust`
  or `/settings` or run `prompthelm settings trust --dir .`.
- **Context file rejected:** selected context must stay inside the workspace
  (no symlink escape), be a regular file, at most 24 files and 128 KiB total,
  and each file at most 128 KiB.
- **Auto-commit did not include a pre-existing dirty file:** by design only
  changed paths from the completed run are committed; pre-existing changes are
  preserved for your review. Check `git_policy` is `end` or `step` (the
  canonical TUI setting; legacy `auto_commit` stays synchronized).
- **Want no approval wait for a small task:** press `h` on onboarding/brief/
  approval or run `/hands-free` (or set `hands_free=true`) before planning.
  Assumptions are logged; the approval hash and `HandsFree` flag are still
  recorded on the run. Auto-start requires a trusted workspace and an available
  destination model (or the demo); otherwise approval pauses with a reason.

### Verify your installation

```sh
gofmt -l internal cmd
go vet ./...
go test ./... -count=1
go test -race ./... -count=1
go test ./cmd/prompthelm -run TestPTY -count=1 -v
scripts/release-check.sh
```

The PTY tests cover startup at 64x20, 80x24, 120x40, and 250x32 plus live
resize, help, guided demo/follow-up, keyboard/mouse parity, no-color, failure,
cancellation, and terminal restore flows. Provider contract tests use fake
`codex`, `claude`, and `opencode` scripts with isolated temporary Git
workspaces; live provider accounts and paid model calls are not required and
are not exercised by the automated suite.

The end-to-end verification suite (`go test ./internal/tui -run TestVerification
-count=1`) exercises both planner adapters (Codex and Claude) through fake CLI
scripts with manual and hands-free flows, byte-for-byte prompt delivery to
fake OpenCode, rapid repeated `enter` duplicate prevention, planner prose
conflicting with the effective Git policy, multiple model turns inside one
explicit planned step (plus model turns with no planned steps), denied
permissions and missing provider data, recovery from a missing OpenCode CLI,
live interruption through steering, and original-run preservation. Interface,
theme, mouse, resize-matrix, Unicode, no-color, and PTY tests cover 64x20,
80x24, 120x40, and 250x32 layouts, keyboard/mouse action parity, and safe Git
preservation of pre-existing user changes.

| Flow | Verified automatically | Live provider status |
|---|---|---|
| Offline demo planner + executor | Yes (`prompthelm demo`, interactive/PTY tests) | No CLI, account, or network needed |
| Codex / Claude planning | Yes, with fake CLI scripts | Not exercised; verify your own account |
| OpenCode execution, resume, sessions, models/agents | Yes, with fake CLI scripts | Not exercised; verify your own OpenCode/provider |

## Uninstall

Locate paths, then remove only what you want to discard:

```sh
prompthelm settings path        # shows config and data paths
rm -f "$(go env GOPATH)/bin/prompthelm"
# If GOBIN is set: rm -f "$(go env GOBIN)/prompthelm"
# If you built locally: rm -f ./bin/prompthelm
rm -rf ~/.config/prompthelm ~/.local/share/prompthelm
rm -rf /path/to/your/repo/.prompthelm
```

Removing `~/.config/prompthelm` discards global settings, key bindings, trusted
repository list, and favorites. Removing `~/.local/share/prompthelm` discards
saved runs, briefs, journals, queues, the Home draft, temporary staging, and
optional transcripts. If you used `PROMPTHELM_CONFIG_DIR`,
`PROMPTHELM_DATA_DIR`, `XDG_CONFIG_HOME`, or `XDG_DATA_HOME`, remove the
corresponding PromptHelm subdirectory instead. `.prompthelm/` is optional
per-repository overrides; leave it if you want to keep them. PromptHelm does
not uninstall Codex CLI, Claude Code, OpenCode, or their auth/config; remove
those separately if desired.

## Documentation

- [Architecture](docs/architecture.md)
- [Adapter contracts](docs/adapters.md)
- [CLI contract research](docs/research/cli-contracts.md)
- [Release checklist](docs/release-checklist.md)
- [Contributing](CONTRIBUTING.md)
- [Security policy](SECURITY.md)
- [Changelog](CHANGELOG.md)

## License

PromptHelm is licensed under the [Apache License, Version 2.0](LICENSE).
Copyright 2026 tengocj. See [NOTICE](NOTICE) for attribution details,
including the vendored MIT-licensed copy of Bubble Tea in
`third_party/bubbletea`.
