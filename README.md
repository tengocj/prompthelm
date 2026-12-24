# PromptHelm

PromptHelm turns a conversation into a reviewed coding brief and runs it with
[OpenCode](https://opencode.ai). Plan read-only with the official Codex CLI or
Claude Code (or the built-in offline demo), edit the resulting brief, approve
the exact prompt, destination model, and working directory, then watch the run
as observed parent/child/background activity.

It is a single Go binary with a distinctive, restrained terminal UI that stays
legible at 80x24 and uses split panes on wider terminals. No telemetry is sent;
transcripts are opt-in.

## Install

Requires Go 1.24+ to build.

```sh
go install ./cmd/prompthelm
# or build locally
go build -o bin/prompthelm ./cmd/prompthelm
```

At runtime you need at least one planner and OpenCode for real execution:

| Component | Why | Offline demo |
|---|---|---|
| Codex CLI (`codex`) | Read-only planning adapter | not needed |
| Claude Code (`claude`) | Read-only planning adapter | not needed |
| OpenCode CLI (`opencode`) | Executes the approved brief | not needed (synthetic demo) |

Only **one** planner is required. Existing login/auth is reused as-is; PromptHelm
never asks for credentials. Interactive login is only launched when you
explicitly request it (`prompthelm connect <planner> --login` or `l` in the TUI).

```sh
prompthelm doctor            # probe planners, OpenCode, Git, settings
prompthelm doctor --json     # machine-readable report
prompthelm demo              # print the offline guided demo script
prompthelm --demo            # launch the guided demo in the TUI (no network/CLI)
```

## Quick start

```sh
prompthelm                   # in the repository you want to work on
prompthelm --dir ../project  # or choose a working directory
```

1. Describe the task at the prompt (multiline paste and `ctrl+j` newline work).
2. Answer the planner's clarifying questions if it asks any.
3. Review and edit the brief: title, objective, scope, constraints, ordered
   steps, acceptance criteria, tests, commit policy, assumptions. You can revise
   it with the planner, view a diff, copy it, save it, or cancel.
4. Press `a` to review approval: the exact prompt, destination model, agent,
   working directory, permissions, auto-commit, and selected context.
5. Press `enter` to run. Any change after opening approval (model, agent,
   working directory, settings, repository trust, planner, context) invalidates
   approval and asks you to reconfirm.
6. Watch the run: parent/child agents, background jobs, inactive agents, tool
   summaries, retries, failures, reported test results, Git-verified file
   changes and commits, optional provider-supplied usage/cost.

### Terminal keys

- `ctrl+k` — searchable command palette (also `/` outside a text editor)
- `ctrl+o` — context picker: choose files copied into the planner's isolated dir
- `tab` — switch activity panes; `↑↓` select/scroll; `enter` open agent drill-down
- `f` — cycle timeline event filter; `d` — observed Git diff; `r` — saved runs
- `ctrl+c` — cancel active planning/run (stops the process group) or quit
- `esc` — back/cancel without losing the task; `?` — help

Slash commands: `/help /connect /model /settings /agents /runs /diff /stop /resume`
plus `/context /preview /brief /revise /approve /trust /copy /save /clear /palette /demo /quit`.

### Noninteractive CLI

```sh
prompthelm version
prompthelm help
prompthelm doctor [--json] [--dir DIR]
prompthelm demo [--interactive] [--dir DIR]
prompthelm settings list|get|set|path|trust|untrust
prompthelm runs list|show ID [--json]
prompthelm models [--json] [filter]     # discovers OpenCode models at runtime
prompthelm agents [--json]              # discovers OpenCode agents at runtime
prompthelm connect [codex|claude|demo] [--login]
```

All settings are editable from the CLI, for example:

```sh
prompthelm settings set executor_model "openrouter/anthropic/claude-sonnet-4#high"
prompthelm settings set permissions auto
prompthelm settings set auto_commit true
prompthelm settings get permissions
```

Model IDs containing multiple slashes (`provider/team/model`) and an optional
`#variant` suffix are preserved verbatim.

## Settings and safety

- Global config: `~/.config/prompthelm/config.json` (mode `0600`, directory
  `0700`, written atomically). Override with `PROMPTHELM_CONFIG_DIR`,
  `PROMPTHELM_DATA_DIR`, `XDG_CONFIG_HOME`, or `XDG_DATA_HOME`.
- Repository overrides live in `.prompthelm/config.json` and **only apply after
  you trust the repository** (`/trust` in the TUI or `prompthelm settings trust`).
- Data (run journals, saved briefs, optional transcripts) lives in
  `~/.local/share/prompthelm`. Journals are bounded and old runs are pruned.
- OpenCode permissions default to `standard`, which does **not** pass `--auto`.
  Non-interactive permission asks are auto-rejected with a visible recovery
  hint to switch to `permissions=auto` in `/settings`. PromptHelm never silently
  enables unrestricted permissions.
- Auto-commit is **off by default**. When enabled (globally or per trusted repo),
  only Git-observed changed paths from a completed run are committed; pre-existing
  changes are preserved and history is never rewritten.
- Planning runs read-only/tool-restricted in a clean temporary directory that
  contains only the context files you selected.
- Provider text is sanitized for terminal escapes and common secret shapes are
  redacted. No telemetry is sent; transcripts are opt-in.

## Evidence model

- Test results coming from the executor are labelled **reported**.
- Commits and working-tree changes are observed with Git and labelled
  **Git-verified** (the offline demo is explicitly synthetic).
- Usage/cost are shown only when supplied by the provider; otherwise they read
  **unknown**.
- No synthetic progress, completion, or reasoning text is generated.

## Documentation

- [Architecture](docs/architecture.md)
- [Adapter contracts](docs/adapters.md)
- [CLI contract research](docs/research/cli-contracts.md)
- [Release checklist](docs/release-checklist.md)
- [Contributing](CONTRIBUTING.md)
- [Security policy](SECURITY.md)
- [Changelog](CHANGELOG.md)

## License

The repository owner has not selected a license yet; see
[docs/release-checklist.md](docs/release-checklist.md) for the pending owner
decision before public release.
