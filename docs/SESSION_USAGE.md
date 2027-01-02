# Claude Code session figures (`claude.session_usage`)

The gateway service reads the owner's Claude Code transcripts of selected project folders and returns per-transcript
token and tool-call figures, never their text (EG0142). The session reviews use it for a workspace whose transcript
folders other Claude sessions may not open (the env-guard fence); the gateway runs as LocalSystem, outside that fence.

## Config

The site is always named `claude` (op ids are `claude.*`). One environment:

```yaml
sites:
  claude:
    default_env: local
    environments:
      local:
        transcripts_root: C:/Users/<user>/.claude/projects   # absolute; the service's own home differs
        include: ['C--dev-<ws>*']                             # folder-name globs (path.Match), case-insensitive
        exclude: ['C--dev-<ws>-dev-tools*']
```

Loading refuses a `claude` environment without an absolute `transcripts_root`, with an empty `include` or a bad glob.
Grant the op through a role holding only it (`session-review` in `config.example/roles.yaml`) to an agent of its own.

## Call

`POST /v1/workspaces/<ws>/op/claude.session_usage` with `{"start": "<RFC 3339>", "end": "<RFC 3339>"}`:

- missing or unparsable `start`/`end` (an impossible date too): 403 `validation`;
- `end` not after `start`, or more than 192h after it: 403 `constraint` (dry run too);
- an unreadable root, folder or transcript, or a scan over 60 s: an error reply, never a partial one.

## Reply

```json
{"start": "...", "end": "...", "rows": [
  {"session": "<main transcript stem>", "agent": "<subagent path under subagents/, or empty>",
   "project": "<folder name>", "first": "<RFC 3339>", "last": "<RFC 3339>",
   "models": {"<model>": {"calls": 0, "input": 0, "output": 0, "cache_read": 0, "cache_creation": 0,
                          "cache_creation_5m": 0, "cache_creation_1h": 0}},
   "tools": {"<tool>": 0}, "tool_errors": {"<tool>": 0}, "compactions": 0}]}
```

Files read: `<folder>/*.jsonl` and every `*.jsonl` under `<folder>/<stem>/subagents/` (workflow subfolders too),
modified at or after `start`. A record counts when its timestamp lies in `[start, end)`. Usage counts once per message
id (a message repeated over several records counts once), a tool use and a tool error once per tool-use id, a
compaction once per record uuid, across all files scanned oldest-created first, so a fork's copied records count in
the transcript they were first written to. Rows with nothing counted are left out; `rows` is `[]` when empty.

A tool name or model id that is not a plain name (letters, digits and `_.:@/-`, at most 128 characters; `<synthetic>` is kept) is reported
as `?`, so free text in a name never leaves egw. A matched folder link is followed; one that cannot be read fails the
call.

Not served: per-call figures (context size, gaps, wake cause), prompt counts, permission prompts, any text.
