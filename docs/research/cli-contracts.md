# CLI Contracts for Read-Only Planning (PromptHelm)

Probed on 2026-12-24. All examples are synthetic; no personal provider IDs, usernames, home paths, or emails are intended.

Legend: **[V]** verified locally via version/help/status commands; **[B]** verified by inspecting the installed binary's bundled schema/emitter strings; **[D]** documented/expected contract, not live-verified; **[L]** requires a live paid model call to confirm.

## 1. Installed Versions and Auth Status

| CLI | Version command | Exact output shape | Notes |
|---|---|---|---|
| Codex | `codex --version` (also `-V`) | `codex-cli 0.177.3` | [V] |
| Claude Code | `claude --version` (also `-v`) | `2.1.334 (Claude Code)` | [V] |
| OpenCode | `opencode --version` (also `-v`) | `opencode v2.6.7` | [V] |

Status commands (safe, no credential files read):

- `codex login status` -> `Logged in using ChatGPT` (exit 0) [V]. Logged-out/API-key wording is not probed; parse exact known strings or fall back to `codex login`.
- `claude auth status` -> JSON (default) or `--text`. Raw output includes personal email/org/local paths. Sanitized shape [V]:
  `{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty","apiKeySource":"/login managed key","loginExpiresAt":null,"analyticsDisabled":false,"projectsDirectory":"/home/demo/.claude/projects","configDirectory":"/home/demo/.claude","consoleProfileSignInOffered":true,"email":"dev@example.com","orgId":"<uuid>","orgName":"Example Org"}`
  Parse only `loggedIn` and `authMethod`; never log the raw object. `--text` also prints email/org.

Login flows (not exercised; do not run during read-only probes):

- Codex: `codex login` is the interactive login flow. Flags: `--device-auth` (device-code flow), `--with-api-key` and `--with-access-token` (read token from stdin). Subcommand: `codex login status`. [V]
- Claude: `claude auth login`; flags include `--claudeai` (default subscription), `--console` (API billing), `--email <email>`, `--sso`. Status: `claude auth status [--json|--text]`. [V]

## 2. Codex CLI (0.177.3)

Relevant `codex exec` flags [V]:

- `--json` (JSONL events on stdout), `-s, --sandbox <read-only|workspace-write|danger-full-access>`, `-C, --cd <dir>`, `-m, --model <model>`, `--ephemeral`, `--skip-git-repo-check`, `--color <always|never|auto>`, `--ignore-user-config`, `--output-schema <FILE>`, `-o, --output-last-message <FILE>`.
- Prompt: positional `[PROMPT]`; if omitted or a trailing `-` is used, prompt is read from stdin. If stdin is piped and a positional prompt is also given, stdin is appended as a `<stdin>` block. [V]
- `codex exec --help` does not list `-a/--ask-for-approval`; sandbox mode is the primary read-only control. `-C` changes the working root.

Recommended argv for read-only planning:

```sh
codex exec --json --sandbox read-only -C "$DIR" --ephemeral --skip-git-repo-check \
  --color never -m "$MODEL" - < "$PROMPT_FILE"
```

JSONL event contract (`--json`):

- **[B]** Binary event enum confirms variants: `thread.started`, `turn.started`, `turn.completed`, `turn.failed`, `item.started`, `item.updated`, `item.completed`, `error`. Binary field names confirm `thread_id`, `items`, `usage`, `input_tokens`, `cached_input_tokens`, `cache_write_input_tokens`, `output_tokens`, `reasoning_output_tokens`, `agent_message`, and item types such as `reasoning`, `command_execution`, `file_change`, `mcp_tool_call`, `web_search`, `todo_list`.
- **[D]** Expected line shapes (exact nesting/optionality not live-verified):
  - `{"type":"thread.started","thread_id":"<id>"}`
  - `{"type":"item.completed","item":{"id":"<id>","type":"agent_message","text":"<final text>"}}` (may also emit non-`agent_message` item types; ignore unknown item types).
  - `{"type":"turn.completed","usage":{"input_tokens":N,"cached_input_tokens":N,"output_tokens":N}}`; cache-write/reasoning fields may be present or omitted depending on provider/version; treat the confirmed field names as optional except input/output.
  - `{"type":"turn.failed","error":{"message":"<error>"}}`
  - `{"type":"error","message":"<error>"}`
- Treat stdout as NDJSON: one JSON object per line, ignore unknown `type` values, and treat non-zero exit or `turn.failed`/`error` as failure. [L] for live ordering and exact error shapes.

## 3. Claude Code (2.1.334)

Auth: see section 1. Print-mode flags relevant to read-only planning [V]:

- `-p, --print` (non-interactive), `--output-format <text|json|stream-json>`, `--verbose` (required with `--print` + `stream-json`; exact binary error string: `Error: When using --print, --output-format=stream-json requires --verbose`), `--input-format <text|stream-json>` (default `text`), `--model <model>`.
- Read-only controls: `--permission-mode <acceptEdits|auto|bypassPermissions|manual|dontAsk|plan>`, `--tools <tools...>` (`""` none, `"default"`, or names such as `Read,Glob,Grep`), `--allowedTools, --allowed-tools <tools...>` (comma/space-separated), `--disallowedTools`, `--restricted` (removes code-running built-ins; ignores user/project/local settings). Newer `--permission-prompts <host|none>` controls who answers print-mode prompts; `none` auto-denies anything that would prompt.
- Isolation/options: `--no-session-persistence` (print only), `--include-partial-messages` (print + stream-json only), `--add-dir`, `--append-system-prompt`, `--max-budget-usd`, `--max-turns`, `--json-schema`.

Recommended argv for read-only planning:

```sh
claude -p --output-format stream-json --verbose \
  --permission-mode plan --tools "Read,Glob,Grep" --allowedTools "Read,Glob,Grep" \
  --permission-prompts none --no-session-persistence --model "$MODEL" < "$PROMPT_FILE"
```

Prompt can be positional (after flags) or read from stdin when no positional prompt is given; stdin-prompt behavior in print mode is **[D]** here and should be confirmed by the live probe.

PromptHelm's adapter requires `--tools` (failing with guidance if absent), passes the prompt on stdin, and adds `--permission-mode plan`, `--restricted`, `--permission-prompts none`, `--no-session-persistence`, and `--model` only when advertised; it uses `--output-format stream-json --verbose` (otherwise `json`, or plain text) based on advertised flags and does not pass `--allowedTools`.

`stream-json` contract (NDJSON):

- **System init** [B fields; D ordering]: `{"type":"system","subtype":"init","session_id":"<id>","claude_code_version":"...","cwd":"...","tools":[...],"model":"...","permissionMode":"plan","mcp_servers":[...],...}`. Use `session_id` for correlation/resume.
- **Assistant** [B top-level; D content blocks]: `{"type":"assistant","session_id":"<id>","uuid":"...","parent_tool_use_id":null,"message":{"role":"assistant","model":"...","content":[{"type":"text","text":"..."},{"type":"tool_use","id":"...","name":"Read","input":{...}}],"stop_reason":"...","usage":{...}}}`.
- **User / tool result** [B/D]: `{"type":"user","session_id":"<id>","parent_tool_use_id":null,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"...","content":"...","is_error":false}]},"tool_use_result":{...}}`; `tool_use_result` is optional structured per-tool output.
- **Result** [B schema fields]: `{"type":"result","subtype":"success","is_error":false,"result":"<final text>","duration_ms":N,"duration_api_ms":N,"num_turns":N,"total_cost_usd":N,"usage":{...},"modelUsage":{...},"permission_denials":[...],"session_id":"<id>",...}`. Error subtypes are `error_during_execution`, `error_max_turns`, `error_max_budget_usd`, `error_max_structured_output_retries` (schema also includes `errors` array on error variants); success schema includes `result` (`o()`/string in examples; may be empty).
- With `--include-partial-messages`, additional partial chunk events are emitted; without it, `assistant` messages carry complete blocks. [V/D]

Caveats: raw `assistant`/`user` event schemas are Anthropic SDK message objects; only trust text blocks from `role=assistant`, not `tool_result` text. `--allowedTools` bare tool names can auto-approve the whole tool; combine with `--tools` allowlist. `--permission-mode plan` alone is not an OS sandbox; the `--tools` allowlist is the hard tool restriction. `--no-session-persistence` is print-only.

## 4. OpenCode (v2.6.7)

Relevant `opencode run` flags [V]:

- `--model, -m <provider/model#variant>`, `--agent <name>`, `--format <default|json>`, `--session, -s <id>` (continue, or create if missing), `--continue, -c`, `--fork`, `--auto`, `--thinking`, `--standalone` (global flag: private server, not background service), `--server <url>`, `--file`, `--title`, `--archived`, `--worktree`.
- `--auto` help text: `Auto-approve permissions that are not explicitly denied` [V].

Model discovery and parsing:

- `opencode models` prints one `provider/model` per line, plain text, exit 0; 96 lines on this host at probe time. Provider is the first `/` segment; everything after the first `/` is the model ID. Entries can contain multiple slashes: e.g. `acme/team/model-x` -> provider `acme`, model `team/model-x`.
- `#variant` is documented by `opencode run --help` as `provider/model#variant`. Current `opencode models` output contained no `#` entries; do not infer variant availability from its absence. Parse by stripping an optional trailing `#variant` before provider/model split; do not split the model ID on all `/`. [V/B]

Agent discovery:

- `opencode debug agents` prints a JSON array of objects with `{id,name,description,mode,hidden,permissions}` (plus `request`); permissions are arrays of `{action,resource,effect}` with effect `allow|ask|deny`. [V]
- Built-ins observed: `build` (primary), `plan` (primary; description: read-only agent for exploring/planning), `explore` (subagent; read-only search agent), `general` (subagent), and hidden primary agents `compaction`, `summary`, `title`. `plan` denies `edit` except a plan directory and allows `shell`; `explore` allows `shell`, `read`, `grep`, `glob`, web tools. Neither is an OS-level sandbox. [V/B]
- Pitfall: `opencode agent list` is not a v2.6.7 subcommand. Observed: `ERROR Unexpected positional argument: "list"` plus top-level help, with help on both stdout and stderr and **exit 1** (some earlier notes claim exit 0; do not rely on exit code or stdout). Use `opencode debug agents` and require JSON. [V]

Non-interactive permission behavior [B]: run-mode permission requests are answered programmatically. Binary logic rejects with message `permission requested: <action> (<resources>); auto-rejecting` and replies `reject` unless `--auto` applies. With `--auto`, it replies `once` when the request is not explicitly denied/required (`metadata?.required !== true`); otherwise it still replies `reject`. Quote exact observed string: `permission requested: ${action} (${resources}); auto-rejecting`. Requires live confirmation of actual messages/order.

`opencode run --format json` event contract (each stdout line is `JSON.stringify({type,timestamp,sessionID,...extra})`; timestamp is numeric epoch ms where emitted; `sessionID` may be `""` on generic errors) [B]:

- `step_start`: `{type:"step_start",timestamp,sessionID,part:{id,sessionID,messageID,type:"step-start",snapshot}}`
- `step_finish`: `{type:"step_finish",timestamp,sessionID,part:{id,sessionID,messageID,type:"step-finish",reason,snapshot,cost,tokens:{total,input,output,reasoning,cache:{read,write}}}}`
- `text`: `{type:"text",timestamp,sessionID,part:{id,sessionID,messageID,type:"text",text,time:{start,end}}}` — `text` is a **delta**, accumulate by message/part. `reasoning` has the same shape with `type:"reasoning"` (plus optional `metadata`) and is emitted only with `--thinking`.
- `tool_use`: `{type:"tool_use",timestamp,sessionID,part:{partID,sessionID,messageID,type:"tool",id,tool,state:{status:"completed",input,output,title,metadata,time:{start,end}}}}` or error state `{status:"error",input,error:"<message>",metadata,time:{start,end}}`. Emitted at completion/error, not at tool start.
- `retry`: `{type:"retry",timestamp,sessionID,messageID,attempt,nextRetryAt,error}`; `nextRetryAt` is passed through from event data as epoch-ms-like value in the run emitter, not normalized to ISO here (an ACP adapter converts to ISO separately) [B].
- `background_wait`: `{type:"background_wait",timestamp,sessionID,jobs:[{id,kind,title}]}`
- `error`: `{type:"error",timestamp,sessionID,error:{type,message}}`; generic failure path uses `type:"unknown"` and sets exit code 1. [B]

Caveats: `text`/`reasoning` are deltas, `tool_use` is terminal-only, reasoning is suppressed without `--thinking`, and nested child-session output may not be separately streamed on stdout — treat child events as **[L]** to verify. `tool_use` output may be normalized/truncated by the CLI renderer.

## 5. Version-Drift Matrix and Fail-Closed Rules

Probe sequence per binary: run `--version`, then the relevant `--help` (`codex exec --help`, `claude --help`, `opencode run --help`, `opencode debug agents`). Parse exact flag tokens/subcommands; cache per resolved binary/version. Never infer support from version numbers alone.

| Component | Must Have to Run Read-Only | Optional Flags / Missing Fallback | Fail Closed When |
|---|---|---|---|
| Codex | `exec`, `--json`, `--sandbox read-only` (or `-s read-only`), prompt via stdin/`-`, `-C` or process cwd | `--ephemeral`, `--skip-git-repo-check`, `--color never`, `-m`, `--ignore-user-config`, `--output-schema`: omit if absent; if `--color never` absent strip ANSI; if `--skip-git-repo-check` absent require a Git repo; if `-C` absent set child cwd | `--sandbox`/read-only value absent, `--json` absent for JSONL parsing, prompt cannot be delivered non-interactively |
| Claude | `-p/--print`, `--output-format stream-json`, `--tools` with read-only allowlist (`Read,Glob,Grep`), `--permission-mode plan`, `--verbose` when listed | `--allowedTools`, `--permission-prompts none`, `--no-session-persistence`, `--model`, `--include-partial-messages`: omit if absent; if `--tools` exists but plan mode absent, keep tool allowlist; if `--allowedTools` absent rely on `--tools` + plan | `--print` or `stream-json` absent, `--tools` absent (would run unrestricted), or plan/mode flag absent while tools include code-running tools (unrestricted risk) |
| OpenCode | `run`, `--format json`, `--agent` naming a verified non-writing agent (`plan`/`explore`, ideally custom agent denying `shell`/`edit`), prompt argument or stdin | `--standalone`, `--auto`, `--thinking`, `--fork`, `--session`, `--continue`, `--model`: omit if absent; `--auto` absent is more restrictive (asks auto-reject); `--thinking` absent just omits reasoning; `--standalone` absent uses background service | `--format json` absent (no contract), no agent restriction (default `build` can edit/write), `debug agents` unavailable/non-JSON so agent permissions cannot be verified, or strict "no shell execution" required but agent permissions cannot deny `shell` |

General rule: if the CLI cannot prove read-only restriction or tool restriction, fail closed instead of invoking it with defaults. For OpenCode specifically, there is no CLI sandbox/read-only flag; `plan` still allows shell, so strict no-write semantics require a custom agent permission set or fail closed.

## 6. Live Integration Status and Safe Probe Checklist

Not exercised with real model calls (all local checks above only): Codex `exec` live stream, Claude `-p` live stream, OpenCode `run --format json` live stream, actual permission prompt replies, nested child-session streaming, interactive login flows, and error/exit-code paths. Mark these **[L]** until the owner runs the probes.

Owner checklist (use a scratch Git repo; record `git status --porcelain` before/after; avoid printing raw auth status):

1. Verify versions and official status only: `codex --version`, `claude --version`, `opencode --version`; `codex login status`; `claude auth status` (parse `loggedIn`/`authMethod` only).
2. Feature-probe help: `codex exec --help`, `claude --help`, `opencode run --help`, `opencode debug agents`; confirm required flags and agent IDs before building argv.
3. Codex minimal live probe with a cheap model: `codex exec --json --sandbox read-only --ephemeral --skip-git-repo-check --color never -m <model> -` with a trivial prompt on stdin; validate `thread.started`/`agent_message`/`turn.completed.usage`, exit code, and zero writes.
4. Claude minimal live probe: `claude -p --output-format stream-json --verbose --permission-mode plan --tools "Read,Glob,Grep" --permission-prompts none --no-session-persistence --model <model>` with stdin or positional prompt; validate init `session_id`, assistant text/tool_use, result `is_error`/`usage`/`total_cost_usd`/`duration_ms`, and zero writes.
5. OpenCode minimal live probe: `opencode run --format json --agent plan --model <provider/model#variant> --standalone` with a trivial prompt; validate `step_start`/`step_finish`/`text` accumulation/tool_use/error, exit code, and zero writes. Then test `--thinking`, `--auto` on an ask-permission read, a rejected permission path without `--auto`, and whether subagent/child sessions emit stdout events.
