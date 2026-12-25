# Security Policy

PromptHelm runs local CLIs and can execute coding agents against a repository.
This policy describes what it protects, how to report issues, and the trust
boundaries you should know about.

## Reporting a vulnerability

Please report suspected vulnerabilities privately to the repository maintainers
(for example via GitHub private vulnerability reporting or the security contact
listed on the repository) rather than opening a public issue with exploit
details. Include:

- PromptHelm version, OS, and terminal
- Planner/executor CLI versions if relevant
- Reproduction steps and observed impact
- Whether secrets, credentials, or repository history could be exposed

You should receive an acknowledgement within a few business days once a
maintainer is available. Please allow time for a fix before public disclosure.

## Security model and boundaries

- **Existing auth is reused.** PromptHelm reads planner capability/auth status
  only through each CLI's documented status commands, and never inspects raw
  credential files. Interactive login is launched only on explicit request and
  remains under the official CLI's control.
- **Read-only planning.** Planner runs use the CLI's read-only/tool-restricted
  mode in a clean temporary directory populated only with context files you
  selected. The exact payload is viewable before/while planning.
- **Explicit execution approval.** Execution requires approval of the exact
  prompt, destination model, agent, working directory, permissions, Git commit
  policy, setup mode, selected context paths and contents, trust state, and
  resume target/session, and (for follow-ups) the refined brief, follow-up,
  continuation mode, and fallback reason; any material change forces
  reconfirmation. Approval
  displays a binding hash of all material inputs, and the exact approved hash is
  persisted on the run. A steer continuation always starts from a new approval hash;
  stale approval is never reused. Original runs are preserved and never
  mutated or replayed silently. Follow-up text, continuation reasons, and
  persisted outcome/summary fields are sanitized in journals, and opt-in
  transcripts remain redacted. Hands-free setup remains opt-in: it auto-answers
  clarifications with explicitly logged assumptions and still records the
  approval hash. Prompts are passed as one argument (no shell interpolation).
- **Permissions are never silently widened.** `standard` omits OpenCode's
  `--auto`; noninteractive permission asks are auto-rejected and surfaced with
  a recovery hint. `permissions=auto` is only passed when configured/approved.
- **Repository settings require trust.** `.prompthelm/config.json` is ignored
  until you trust that repository. Overrides can change model, agent, planner,
  permissions, concurrency, Git commit policy, and hands-free setup mode.
- **Selective Git mutations.** Git commit policy is `off` by default. `end`
  commits Git-observed changed paths after a completed run; `step` commits only
  at explicitly correlated, verified step boundaries (isolating newly changed
  non-pre-existing paths and showing a skip reason for implicit/ambiguous
  evidence) plus trailing changes at finalization. Pre-existing user changes
  are preserved, commit messages are bounded/sanitized, executor commits are
  reconciled and deduped, failed auto-commits restore the index, and history is
  never rewritten.
- **Sessions stay workspace-verified.** Session discovery/fetch requires a
  non-empty directory matching the run workspace through the official OpenCode
  session interface (or an owned loopback server for the explicit query), is
  read-only, does not read credential files, rejects non-loopback HTTP URLs and
  redirects, and attaches provider-reported totals separately from streamed
  usage. For an owned server, Basic auth uses only the password it prints or
  `OPENCODE_PASSWORD` / `OPENCODE_SERVER_PASSWORD` from the environment. Missing
  provider fields remain `unknown` instead of zero.
- **Resume does not replay mutations.** Resuming continues the recorded session
  without redoing completed work; sessions without an ID are labelled as a
  fresh continuation.
- **Untrusted output is data.** Provider text is stripped of terminal control
  sequences before display, and common secret shapes (tokens, keys, URL
  credentials, private-key blocks) are redacted in stored/displayed text.
- **Local-only telemetry.** PromptHelm sends no telemetry. Transcripts are
  opt-in and redacted. Run journals are bounded and pruned by retention settings.
- **Restrictive local config.** Configuration is written atomically with mode
  `0600` in a `0700` directory (respecting umask effects on parent directories).

## Data locations

- Config: `~/.config/prompthelm/config.json` (override `PROMPTHELM_CONFIG_DIR`
  or `XDG_CONFIG_HOME`)
- Data: `~/.local/share/prompthelm` (override `PROMPTHELM_DATA_DIR` or
  `XDG_DATA_HOME`) contains:
  - `runs/<run-id>.json` — bounded run journals
  - `transcripts/<run-id>.json` — opt-in redacted transcripts
  - `briefs/<run-id>.md` — saved briefs (and `<run-id>-follow-up.md` for saved
    follow-ups)
  - `queues/<workspace-hash>.json` plus a short-lived `.lock` — durable
    per-workspace follow-up queues
  - `draft.txt` — persisted Home composer draft
  - `tmp/prompthelm-plan-*` — transient planner context staging directories
    (falling back to the system temp directory when no data dir is available)
- Optional per-repository file: `.prompthelm/config.json`

## Known limitations

- Repositories are trusted per absolute resolved path; moving a repository may
  require trusting it again.
- Planner/executor CLIs evolve independently; PromptHelm probes capabilities and
  fails closed when required flags are unsupported, but manual verification with
  newly released CLI versions is recommended.
- Secret redaction covers common token shapes and named assignments; it cannot
  detect every possible secret format, so review saved briefs/transcripts before
  sharing them.
- OpenCode noninteractive runs cannot answer permission prompts in `standard`
  mode; configure `permissions=auto` only when you accept tool execution without
  prompts.
- Hands-free setup logs conservative assumptions for clarifying questions; review
  the brief/assumptions before relying on the run, or use step/end Git policy
  for review checkpoints.
- Follow-up continuations reuse a recorded session only when the source run is
  terminal and the workspace and destination model still match; otherwise a
  fresh continuation is labelled with the visible reason and verified work is
  carried into the new brief rather than replaying the original run.
