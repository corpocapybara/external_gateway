# EG0142 design: egw op serving per-session token and tool-call figures of acme Claude Code sessions

("acme" stands for the fenced workspace, as everywhere in tracked files; the live names are in `.ai/LOCAL.md`.)

## Decisions in brief
- D1 The gateway service (LocalSystem) reads the transcripts; the env-guard fence binds Claude sessions, not egw. The reviews (CS0282) call the op and never open the acme folders (D1).
- D2 New connector `claude-sessions` (package `internal/connectors/claudesessions`), method `USAGE`, dispatched with `shape: true`; a site environment carries `transcripts_root`, `include`, `exclude` (D2).
- D3 Op `claude.session_usage`, params `start`, `end` with a new param field `format: rfc3339`: missing or unparsable values (impossible dates too) are refused in `ValidateParams`, so 403 rule `validation`; a reversed window or one over 192h is a `policy.ConstraintDenied` from the connector, so 403 rule `constraint`; exactly 192h is served (D3).
- D4 Reply `{start, end, rows}`, one row per transcript: `session`, `agent`, `project`, `first`, `last`, `models` (model -> calls and six token sums), `tools` (name -> uses), `tool_errors`, `compactions`. Nothing else leaves egw: no text, input, result, title or path (D4, D7).
- D5 Counting as the reviews' `walk()`: records inside `[start, end)`; usage once per message id (first record wins; 654 repeats in real transcripts were all identical), tool use and tool error once per tool-use id, across all scanned transcripts in creation-time-then-path order, so a fork's copies stay with the first transcript (D5).
- D6 Lines of any length are read; bad lines and vanished files are skipped (D6).
- D8 Owner 2027-01-02: the acme workspace's gateway hosts the op; new role `session-review` with only this op, new agent `agent-session-review` (D8).
- D9 Config load refuses an environment that sets any of the three fields without an absolute `transcripts_root` and a non-empty `include` (D9).

## Acceptance
1. `claude.session_usage` returns for `[start, end)` one row per transcript (main and subagent files) in the configured folders, with the D4 fields; usage counts once per message id, a tool use once per tool-use id, only in-window records count; no text, tool input, tool result, title or path appears: `TestUsageCountsTokensAndTools`.
2. A fork's copied message or tool use counts once, in the transcript created first (creation time, then path): `TestUsageForkDedupe`.
3. Folders matching an include glob and no exclude glob, case-insensitive, with their subagent files: `TestUsageIncludeExclude`.
4. Through the handler: shaped rows for a granted call; missing or unparsable start/end 403 `validation`; reversed or over 192h 403 `constraint`; exactly 192h served: `TestSessionUsageOp`.
5. Config load refuses an environment with an empty or relative `transcripts_root` or an empty `include`: `TestClaudeSessionsConfig`.
6. e2e: the acme gateway serves the op with the live include/exclude; the new agent's `/capabilities` lists only this op and another op is 403 `grant`; a 24 h call returns rows with nonzero tokens from included folders only; one row matches an independent count from its transcript.

## Anchors
- `internal/connectors/claudesessions` (new): `Query`, `Usage`, `Row`, `ModelUsage`.
- `internal/policy/connectors.go`: `knownConnectors`.
- `internal/policy/registry.go`: `ParamDef` (new `Format`), `OperationRegistry.ValidateParams`.
- `internal/policy/errors.go`: `ConstraintDenied`.
- `internal/server/dispatch.go`: `connectorDispatches`.
- `internal/server/server.go`: the `ConstraintDenied` to `deny("constraint", ...)` mapping after `dispatchConnector`.
- `internal/config/config.go`: `Environment` (new `TranscriptsRoot`, `Include`, `Exclude`), `Config.Validate`.
- `config.example/operations.yaml`, `config.example/config.yaml`: the op, role and site as examples.
- `docs/SESSION_USAGE.md` (new) and `.ai/INDEX.md`, `.ai/CONNECTORS.md`, `.ai/OPERATIONS.md`: docs rows.

## Decisions
### D1 Who reads
The env-guard fence (EV0135) refuses Claude tool calls touching the acme session folders outside acme sessions. egw
is not a Claude session: the service runs as LocalSystem and can read the owner's profile. It answers with figures
only (D4), so the reviews keep their numbers and see no acme text.

### D2 Connector and configuration
Package `internal/connectors/claudesessions`: pure Go, no Windows calls, testable on any OS. Entry point
`Usage(ctx, Query) (Reply, error)` with `Query{Root, Include, Exclude, Start, End}`. The server glue (new
`internal/server/claude_sessions.go`, `executeClaudeSessions`) picks the op's site environment (the site's only or
default env), parses the params and calls `Usage`; the dispatch entry is `{shape: true}` without `pickEnv`.
Environment fields: `transcripts_root` (absolute path of the owner's `~/.claude/projects`; LocalSystem's home differs,
so it is never derived), `include` and `exclude` (lists of `path.Match` globs on the folder name, compared
lower-cased).

### D3 Parameters and refusals
`ParamDef` gains `Format string \`yaml:"format"\``; the one value is `rfc3339`, checked in `ValidateParams` after the
pattern with `time.Parse(time.RFC3339, s)`, so `2027-02-30T00:00:00Z` is refused as `validation`. Loading an ops file
with another format value is refused (registry load check beside the pattern compile). The connector then refuses
`end <= start` and `end - start > 192h` with `*policy.ConstraintDenied` (rule `constraint`) before listing a folder.

### D4 Reply
`{"start","end","rows":[...]}`, rows sorted by `first`, then `session`, `agent`. Row: `session` (main transcript file
stem; for a subagent its parent's stem), `agent` (subagent file stem, "" for the main transcript), `project` (folder
name), `first`, `last` (first and last counted record timestamps), `models`: model -> `calls`, `input`, `output`,
`cache_read`, `cache_creation`, `cache_creation_5m`, `cache_creation_1h`; `tools`: name -> uses; `tool_errors`;
`compactions` (`system` records with subtype `compact_boundary`). A row with no call, no tool use and no compaction is
left out. Files read: `<folder>/*.jsonl` and `<folder>/<stem>/subagents/*.jsonl` with modification time not before
`start` (as inventory.py). `allow_fields` lists `start`, `end`, `rows`.

### D5 Counting
A record counts when its `timestamp` is in `[start, end)` (string-compared after parsing to UTC). An assistant record
with `message.id` and `usage` adds one call and its tokens the first time that id is seen; each `tool_use` item adds one
use the first time its id is seen; a `tool_result` with `is_error` adds one error the first time its `tool_use_id` is
seen. The seen-sets span every scanned transcript; transcripts are scanned in order of file creation time
(`os.Stat` birth time on Windows via `syscall.Win32FileAttributeData`, modification time elsewhere), then path, so a
fork's copied records count in the transcript they were first written to.

### D6 Robustness
`bufio.Reader.ReadBytes('\n')`, no length cap; a line that is not JSON or lacks the fields is skipped; a file that
vanishes between listing and reading is skipped. The glue passes a 60 s context; `Usage` checks it between files.

### D7 What never leaves egw
Message text, tool inputs, tool results, titles, prompts and file paths. Model ids, tool names and folder names are
returned. The row structs have no field that could carry text, so a new transcript field cannot leak by accident.

### D8 Workspace and grant
Owner 2027-01-02: the acme workspace's gateway hosts the op. New role `session-review` lists only
`claude.session_usage`; new agent `agent-session-review` (token in `agent-keys.txt`, SHA in the live config) is granted
that role alone. Site `claude-sessions`, one environment `local` (default), live values in the gitignored config:
include `C--dev-acme*`, exclude `C--dev-acme-dev-tools*`. Deployed with `deploy/update.ps1 -Hunks` (claimed hunks only).

### D9 Config validation
In `Config.Validate`, per site environment: when any of `transcripts_root`, `include`, `exclude` is set,
`transcripts_root` must be absolute (`filepath.IsAbs`) and `include` non-empty, each glob must compile
(`path.Match` with an empty name returns `ErrBadPattern`). The glue also refuses at call time an env with no root.

## Test plan
- `TestUsageCountsTokensAndTools` (claudesessions): repeated message id counted once; records before `start`, at `start`, at `end` and after; per-model sums incl. 5m/1h split; tool counts, tool error, compaction; sentinel strings in text, tool input, tool result and a title record absent from the marshalled reply.
- `TestUsageForkDedupe` (claudesessions): two transcripts share records; the one created first has the later name (creation times set with `os.Chtimes` on non-Windows and birth-order creation on Windows); copies count once, in it.
- `TestUsageIncludeExclude` (claudesessions): folders `C--dev-acme`, `C--dev-acme-api`, `C--dev-acme-dev-tools`, `C--dev-other`, mixed case; a subagent file under an included folder.
- `TestSessionUsageOp` (server): granted call returns shaped rows from a temp root; missing start, `not-a-date`, `2027-02-30T00:00:00Z` give 403 `validation`; reversed and 192h+1s give 403 `constraint`; exactly 192h gives 200.
- `TestClaudeSessionsConfig` (config): empty root, relative root, empty include, bad glob refused; a valid env accepted.
- Existing `TestConnectorDispatchMatchesPolicy` and the policy param tests (`go test ./internal/policy/ -run Param`) keep passing.
- e2e: the live steps of acceptance 6, with the independent count done by a Python one-shot over the chosen row's transcript, recorded as `test.kind=e2e` with runner and steps.

## Not changed
- The session-review scripts (claude-shared): CS0282 switches them to this op.
- The env-guard fence (EV0135).
- Existing connectors and ops.
