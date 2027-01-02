# EG0141 design: Serve fenced-workspace session data (token and call figures) to the session reviews through egw

## Decisions in brief
- D1 egw reads the transcripts: the gateway service (LocalSystem) opens the fenced session folders; the env-guard fence binds Claude sessions, not egw. The reviews never open them (Decisions D1).
- D2 New connector `claude-sessions`, one method `USAGE`, configured per site environment by `transcripts_root`, `include` and `exclude` folder-name globs (D2).
- D3 One op `claude.session_usage` with `start` and `end` (RFC3339, end after start, at most 8 days apart); other values are a 403 validation refusal (D3).
- D4 The reply is one row per transcript: ids, project folder, first/last in-window time, per-model call and token sums, tool-use counts by name and a tool-error count. No prompt, tool input, result, title or path text leaves egw (D4, D7).
- D5 Counting follows the reviews' walk(): an assistant message counts once by message id, a tool use once by its id, across all scanned transcripts (a fork's copies count in the earliest-created transcript) (D5).
- D6 Lines of any length are read; an unparsable line is skipped (D6).
- D8 The op lives in the fenced workspace's gateway (owner 2027-01-02); a new role `session-review` holds only this op, granted to a new agent `agent-session-review` whose token the reviews use (D8).
- The review-side change (claude-shared session-review) is the other split part, not this todo (Not changed).

## Acceptance
Restated from the todo once the split lands (egw part).

## Anchors
- `internal/connectors/claudesessions` (new package): `Usage`, `Query`, `Row`.
- `internal/policy/connectors.go`: `knownConnectors`.
- `internal/server/dispatch.go`: `connectorDispatches`.
- `internal/config/config.go`: `Environment` (new fields `TranscriptsRoot`, `Include`, `Exclude`).
- `config.example/operations.yaml`: new op `claude.session_usage`.

## Decisions
### D1 Who reads
The env-guard fence (EV0135) refuses Claude tool calls that touch the fenced session folders outside fenced-workspace sessions. egw
is not a Claude session: the service runs as LocalSystem and can read the user's profile. It answers with figures
only (D4), so the reviews lose no numbers and see no fenced text.

### D2 Connector and configuration
Package `internal/connectors/claudesessions`, connector name `claude-sessions`, dispatched with `shape: true` (the
op's `allow_fields` shapes the reply). Site environment fields:
- `transcripts_root`: absolute path of the Claude projects folder (the owner's `~/.claude/projects`; LocalSystem has
  another home, so it is never derived).
- `include`: folder-name globs (`path.Match`, case-insensitive), e.g. `C--dev-<ws>*`.
- `exclude`: folder-name globs removed from `include`, e.g. `C--dev-<ws>-dev-tools*` (dev-tools sessions are not fenced,
  owner 2027-01-02).
Config load refuses a `claude-sessions` environment with a relative or empty root or an empty `include`.

### D3 Parameters
`start`, `end`: RFC3339 timestamps, required, compared in UTC; `end > start`, `end - start <= 192h` (a weekly window
plus a margin). Anything else: 403 `rule:"validation"` before a file is opened.

### D4 Reply
`{"start","end","rows":[...]}` with each row:
`session` (main transcript file stem), `agent` (subagent file stem, "" for the main transcript), `project` (folder
name), `first`, `last` (first and last in-window record timestamps that count), `models`: model -> `calls`, `input`,
`output`, `cache_read`, `cache_creation`, `cache_creation_5m`, `cache_creation_1h`; `tools`: tool name -> uses;
`tool_errors`. Rows with no counted call and no tool use are left out. Files read: `<folder>/*.jsonl` and
`<folder>/<stem>/subagents/*.jsonl` whose modification time is not before `start` (as inventory.py).

### D5 Counting and fork copies
A record counts when its `timestamp` is in `[start, end)`. An assistant record's `usage` counts once per
`message.id`; its `tool_use` items once per tool-use id; a `tool_result` with `is_error` counts once per tool-use id.
Ids are deduplicated across every scanned transcript; transcripts are scanned in order of creation time, then path,
so a fork's copied records stay with the transcript they were first written to (the reviews' `owners()` rule).

### D6 Robustness
`bufio.Reader` line reads with no length cap; a line that is not JSON or lacks the fields is skipped. A file that
vanishes between listing and reading is skipped. The op has a 60 s context timeout.

### D7 What never leaves egw
Message text, tool inputs, tool results, titles, prompts and file paths. Tool names and model ids are returned.

### D8 Workspace and grant
Owner 2027-01-02: the fenced workspace's gateway hosts the op (the data is that workspace's). A new role
`session-review` lists only `claude.session_usage`; a new agent `agent-session-review` (token in `agent-keys.txt`,
SHA in the workspace config) is granted that role alone. The site `claude-sessions` has one environment `local`
(default) with `transcripts_root`, `include` and `exclude`; the live values sit in the gitignored config, the example
config shows placeholders.

## Test plan
- `TestUsageCountsTokensAndTools`: per-model sums, tool counts, tool errors, window bounds.
- `TestUsageForkDedupe`: a fork copying records counts them once, in the earlier transcript.
- `TestUsageIncludeExclude`: fenced folders in, dev-tools and other folders out, subagent files included.
- `TestUsageLongAndBadLines`: a line over 1 MiB is read; a bad line is skipped.
- `TestUsageParams`: missing, unparsable, reversed or too-long windows are refused.
- `TestConnectorDispatchMatchesPolicy` (existing): the new connector has a dispatch entry.
- e2e: a live `claude.session_usage` call through the deployed gateway returns rows for the last day.

## Not changed
- The session-review scripts (claude-shared): they switch to this op in the other split part.
- The env-guard fence (EV0135).
