---
name: terminal-ux-review
description: Review PromptHelm's Bubble Tea terminal UI for legibility, key handling, terminal restore, and evidence honesty. Use when changing files under internal/tui, cmd/prompthelm, or running PTY/UX checks.
---

# Terminal UX review (PromptHelm)

Use this workflow after any change to `internal/tui`, `cmd/prompthelm`, or the
composer/theme. Review as a skeptical operator on a real terminal, not just as a
Go compiler.

## What to inspect

1. **Frame geometry** at 80x24, 100x24, 64x20, and 120x40+:
   - every rendered line fits the terminal width after ANSI removal;
   - total height never exceeds the terminal;
   - narrow activity view remains readable and wide view uses split panes;
   - Unicode/CJK/emoji prompts do not panic or overflow.
2. **Core flow** from a fresh config:
   - onboarding → planner choice → task → planner questions → brief →
     edit/revise → approve → run → saved run;
   - approval screen shows exact prompt, destination model, agent, working
     directory, permissions, auto-commit, and planner/context;
   - any change after approval (model, agent, working dir, settings, trust,
     context, planner) marks approval dirty and requires reconfirmation.
3. **Keys and commands**:
   - `/help /connect /model /settings /agents /runs /diff /stop /resume`
     plus `/context /preview /brief /revise /approve /trust /copy /save /clear
     /palette /demo /quit`;
   - `ctrl+k` opens the searchable palette from the home composer; `/` opens
     palette outside text editors;
   - `ctrl+c` cancels active planning/run (process group cleanup) and quits
     outside a run; `esc` backs out without losing the task.
4. **Evidence honesty**:
   - status glyphs are paired with text labels (✓ ◆ ▲ ✕ ○ ★);
   - observed agents, parent/child roles, background jobs, inactive agents,
     tool counts, retries, errors, elapsed time, and last activity are visibly
     distinct;
   - test results are labelled reported; commits and changed files are
     Git-verified; usage/cost say unknown when absent; no synthetic reasoning.
5. **Terminal lifecycle**:
   - leaving the TUI restores the alt screen and cursor (`\x1b[?1049l`,
     `\x1b[?25h`);
   - PTY tests at multiple sizes pass without hanging;
   - control sequences in provider text are sanitized and never injected raw;
   - secret-shaped values are redacted before display/persistence.

## Commands to run

```sh
gofmt -l internal cmd
go vet ./...
go test ./internal/tui ./cmd/prompthelm -count=1
go test -race ./internal/tui ./cmd/prompthelm -count=1
```

For a manual smoke, run `go run ./cmd/prompthelm --demo --dir <tmp-workspace>`
in a real terminal and also run the PTY tests (`TestPTYGuidedDemoFlowMultipleSizes`
and `TestPTYQuitFromHomeRestoresTerminal`).

## Review output

Report concrete defects with file/line, reproduction keys, terminal size, and
evidence (captured bounded plain view or test name). Do not edit production
files during a review; return findings to the implementer.
