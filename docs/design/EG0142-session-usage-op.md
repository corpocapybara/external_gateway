# EG0142 design: egw op serving per-session token and tool-call figures of acme Claude Code sessions

("acme" stands for the fenced workspace, as everywhere in tracked files; the live names are in `.ai/LOCAL.md`.)

## Decisions in brief
- D1 The gateway service (LocalSystem) reads the transcripts; the env-guard fence binds Claude sessions, not egw. CS0282's reviews call the op and never open the acme folders (D1).
- D2 New connector `claude-sessions` (`internal/connectors/claudesessions`), method `USAGE`, dispatch `{pickEnv: true, shape: true}`. Its site is always named `claude` (op ids are `claude.*`, `Workspace.HasOperation`); the site's environments carry `transcripts_root`, `include`, `exclude` (D2).
- D3 Op `claude.session_usage`, params `start`, `end` with new `ParamDef.Format` `rfc3339`: missing or unparsable (impossible dates too) is 403 `validation`; a reversed window or one over 192h is 403 `constraint`, in dry run too; exactly 192h is served (D3).
- D4 Reply `{start, end, rows}`; a row: `session`, `agent`, `project`, `first`, `last`, `models` (model -> calls and six token sums), `tools` and `tool_errors` (name -> count), `compactions`. No text, input, result, title or path leaves egw (D4, D7).
- D5 Counting as the reviews' `walk()`: records in `[start, end)` compared as `time.Time`; usage once per message id (first record wins; 654 real repeats were identical), tool use and error once per tool-use id, compaction once per record uuid, across all scanned transcripts in birth-time-then-path order, so a fork's copies stay with the first transcript (D5).
- D6 Lines of any length; bad lines and files gone before open are skipped; an unreadable root, folder or file and an expired 60 s context are errors, never a partial reply; the write deadline is extended to 90 s (D6).
- D8 Owner 2027-01-02: the acme gateway hosts the op; role `session-review` with only this op; agent `agent-session-review` (D8).
- D9 `Config.Validate` refuses a `claude` site environment without an absolute root, with an empty include or a bad glob; ops load refuses a `claude-sessions` op whose site is not `claude`, an unknown method, or `format` on a non-string param (D9).

## Acceptance
1. One row per transcript (main and subagent files) in the configured folders with the D4 fields; usage once per message id, tool use once per tool-use id, in-window records only; no text, tool input, tool result, title or path: `TestUsageCountsTokensAndTools`.
2. A fork's copied message or tool use counts once, in the transcript created first (creation time, then path): `TestUsageForkDedupe`.
3. Folders matching an include glob and no exclude glob, case-insensitive, with their subagent files: `TestUsageIncludeExclude`.
4. Through the handler: shaped rows for a granted call; missing or unparsable start/end 403 `validation`; reversed or over 192h 403 `constraint`; exactly 192h served: `TestSessionUsageOp`.
5. Config load refuses a claude-sessions environment with an empty or relative `transcripts_root` or an empty `include`: `TestClaudeSessionsConfig`.
6. e2e: live include/exclude in the acme gateway; the new agent's `/capabilities` lists only this op, another op is 403 `grant`; a 24 h call returns rows with nonzero tokens from included folders only; one non-fork row matches an independent count from its transcript.

## Anchors
- `internal/connectors/claudesessions` (new): `Query`, `Usage`, `Reply`, `Row`, `ModelUsage`, `birthTime` (build-tagged `birth_windows.go` / `birth_other.go`), `openFile`.
- `internal/server/claude_sessions.go` (new): `executeClaudeSessions`, `checkClaudeWindow`, `claudeSessionsWriteLimit`.
- `internal/server/dispatch.go`: `connectorDispatches`; `internal/server/dispatch_test.go`: `TestConnectorDispatchMatchesPolicy` (pinned pickEnv list).
- `internal/server/server.go`: `executeOp` (write deadline branch, `ConstraintDenied` to `deny("constraint")`), the dry-run path beside `buildOpBody`.
- `internal/policy/connectors.go`: `knownConnectors`; `internal/policy/errors.go`: `ConstraintDenied`.
- `internal/policy/registry.go`: `ParamDef` (new `Format`), `OperationRegistry.ValidateParams`, the ops load checks (where teleport methods are checked).
- `internal/config/config.go`: `Environment` (new `TranscriptsRoot`, `Include`, `Exclude`), `Config.Validate`, `Workspace.HasOperation`.
- `config.example/`: the op, role and `claude` site as examples.
- `docs/SESSION_USAGE.md` (new); `.ai/INDEX.md`, `.ai/CONNECTORS.md`, `.ai/OPERATIONS.md`: rows.

## Decisions
### D1 Who reads
The env-guard fence (EV0135) refuses Claude tool calls touching the acme session folders outside acme sessions. egw
is not a Claude session: the service runs as LocalSystem and can read the owner's profile. It answers with figures
only (D4), so the reviews keep their numbers and see no acme text.

### D2 Connector, site and configuration
Package `internal/connectors/claudesessions`, entry `Usage(ctx, Query) (Reply, error)`,
`Query{Root, Include, Exclude, Start, End}`. OS-specific code is only `birthTime` (build-tagged files: Windows reads
`syscall.Win32FileAttributeData.CreationTime` from `os.Stat`, others use the modification time). The server glue
`executeClaudeSessions` takes the env chosen by `resolveEnv` (dispatch `pickEnv: true`, so a bad or ambiguous `env`
is 403 `validation` from `checkEnvSelection`; `TestConnectorDispatchMatchesPolicy`'s pinned list gains the name).
The site is named `claude`: `Workspace.HasOperation` takes the site from the op id prefix, so `claude.session_usage`
only loads under a site `claude`. Environment fields: `transcripts_root` (absolute path of the owner's
`~/.claude/projects`; LocalSystem's home differs, so never derived), `include`, `exclude` (`path.Match` globs on the
folder name, both sides lower-cased).

### D3 Parameters and refusals
`ParamDef.Format` (`yaml:"format"`), one value `rfc3339`, checked in `ValidateParams` after the pattern with
`time.Parse(time.RFC3339, s)` (offsets such as `+02:00` accepted), so `2027-02-30T00:00:00Z` is 403 `validation`.
`checkClaudeWindow(op, params)` refuses `end <= start` and `end - start > 192h` with `*policy.ConstraintDenied`; it
runs on the dry-run path beside `buildOpBody` and at the start of `executeClaudeSessions`, so both answer 403
`constraint` and dry run never says "allow" for such a window.

### D4 Reply
`{"start","end","rows":[...]}` (`rows` is `[]`, never null), rows sorted by `first`, `session`, `agent`. Row:
`session` (main transcript file stem; for a subagent its main transcript's stem), `agent` (the subagent file's path
under `<stem>/subagents/` without `.jsonl`, slash-separated, "" for a main transcript), `project` (folder name),
`first`, `last` (first and last counted record times, RFC3339 UTC), `models`: model -> `calls`, `input`, `output`,
`cache_read`, `cache_creation`, `cache_creation_5m`, `cache_creation_1h`; `tools`: name -> uses; `tool_errors`: name ->
errors (the name from the tool use, learnt in or out of the window; `?` when never seen; `walk()` gives `?` for an out-of-window use); `compactions`. A row with nothing
counted is left out; a row with only errors or compactions is kept. Files: `<folder>/*.jsonl` and every `*.jsonl`
under `<folder>/<stem>/subagents/` (workflow subfolders too), each kept when its own modification time is not before
`start`, whatever its main transcript's time. `allow_fields`: `start`, `end`, `rows`.

### D5 Counting
A record counts when its `timestamp` parses and lies in `[start, end)` as `time.Time`. An assistant record with
`message.id` and `usage` adds one call and its tokens the first time that id is seen; each `tool_use` item adds a use
the first time its id is seen; a `tool_result` with `is_error` adds an error the first time its `tool_use_id` is seen;
a `system` record with subtype `compact_boundary` adds a compaction the first time its `uuid` is seen. Seen-sets span
all scanned transcripts, scanned in `birthTime`, then path order, so a fork's copies count where they were first
written.

### D6 Robustness and errors
`bufio.Reader.ReadBytes('\n')`, no length cap; a line that is not JSON or lacks the fields is skipped. A missing
`<stem>/subagents/` folder (the usual case) and a file whose stat or open fails with not-exist (gone between
listing and reading) are skipped; any other error (unreadable root, folder or
file) fails the call with an error naming the folder name only, never a partial reply. The glue passes a 60 s context,
checked between files and every 1,000 lines; expiry is an error. `claudeSessionsWriteLimit` (90 s) extends the write
deadline in `executeOp`, as the outlook-calendar and jira-move branches do, beyond the server's 30 s WriteTimeout.

### D7 What never leaves egw
Message text, tool inputs, tool results, titles, prompts and file paths. Model ids, tool names and folder names are
returned. The row structs have no field that could carry text, so a new transcript field cannot leak by accident.

### D8 Workspace and grant
Owner 2027-01-02: the acme gateway hosts the op. Role `session-review` lists only `claude.session_usage`; agent
`agent-session-review` (token in `agent-keys.txt`, SHA in the live config) gets that role alone. Site `claude`, one
environment `local` (default); live include `C--dev-acme*`, exclude `C--dev-acme-dev-tools*`. Deployed with
`deploy/update.ps1 -Hunks` (claimed hunks only).

### D9 Load checks
`Config.Validate`: every environment of a site named `claude` needs an absolute `transcripts_root`, a non-empty
`include`, and globs that compile (`path.Match(glob, "")` returns no `ErrBadPattern`), also in `exclude`. Ops load: a
`claude-sessions` op must name site `claude` and method `USAGE`; `format` is refused on a non-string param and for any
value other than `rfc3339`. Together every claude-sessions environment is checked at load (acceptance 5).

## Test plan
- `TestUsageCountsTokensAndTools` (claudesessions): repeated message id counted once; records before, at and after both edges incl. fractional (`.500Z`) and offset (`+02:00`) times; per-model sums incl. 5m/1h split; tool uses, tool errors by name, a compaction; a row with only an in-window error kept; `rows` is `[]` when empty; sentinel strings in text, tool input, tool result and a title record absent from the marshalled reply; fixture mtimes set with `os.Chtimes`.
- `TestUsageForkDedupe` (claudesessions): `birthTime` overridden by the test so the later-named file is older; copied call, tool use, tool error and compaction count once, in it.
- `TestUsageIncludeExclude` (claudesessions): folders `C--dev-acme`, `C--dev-ACME-api`, `C--dev-acme-dev-tools`, `C--dev-Acme-Dev-Tools-x`, `C--dev-other`; subagent and `subagents/workflows/wf_1/` files under included folders present, under excluded ones absent; a subagent whose main transcript is older than `start` kept.
- `TestUsageFailures` (claudesessions): a 2 MiB line read, a bad line skipped, `openFile` overridden to return not-exist (skipped) and permission denied (error), a missing root (error), an unreadable subfolder (error, through the listing seam), a cancelled context (error).
- `TestSessionUsageOp` (server, temp YAML harness as `newCredHarness`): granted call returns exact shaped row values; missing and `not-a-date` start and end and `2027-02-30T00:00:00Z` give 403 `validation`; `end == start`, reversed and 192h+1s give 403 `constraint`, in dry run too; exactly 192h and an offset-form pair give 200.
- `TestClaudeSessionsConfig` (config): empty root, relative root, empty include, bad include glob, bad exclude glob refused; a valid env accepted. Ops load: wrong site, unknown method, `format` on an int param, unknown format refused.
- Existing: `TestConnectorDispatchMatchesPolicy`, `TestConnectorDispatchShapeFlags`, `go test ./internal/policy/ ./internal/config/` packages' current tests.
- e2e: acceptance 6's live steps; the independent count is a Python one-shot over one non-fork row's transcript; recorded `test.kind=e2e` with runner and steps.

## Not changed
- The session-review scripts (claude-shared): CS0282 switches them to this op.
- The env-guard fence (EV0135).
- Existing connectors and ops.
