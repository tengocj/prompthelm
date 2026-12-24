# Changelog

All notable changes to PromptHelm are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions use
semantic versioning.

## [Unreleased]

### Added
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
