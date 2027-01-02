# Connector Architecture

## Interface

All connectors implement the `Connector` interface (`internal/connectors/connector.go`):

```go
type Connector interface {
    Name() string
    Execute(ctx context.Context, req *Request) (*Response, error)
}

type Request struct {
    Method      string
    Path        string
    Headers     map[string]string
    Body        []byte
    Credentials *Credentials
}

type Credentials struct {
    Username string
    Password string
    Token    string
    APIKey   string
}
```

## Connector dispatch

In `server.go`, the operation-execution path routes to the appropriate connector based on `op.Connector`, through the `connectorDispatches` map in `internal/server/dispatch.go` (EG0063; inside `http-rest`, `slack_file_content` and then `jira_attachment_content` ops take their own handler):

```
"http-rest"     → executeHttpConnector       → httprest.Connector
"form-session"  → executeHttpConnector       → formsession login + httprest.Connector
"postgres"      → executePostgresConnector    → postgres.Connector
"local-service" → executeLocalServiceConnector → localservice.Connector
"mcp"           → executeMcpConnector         (JSON-RPC 2.0 over Streamable HTTP)
"email"         → executeEmailConnector       → email.Connector (IMAP/SMTP)
"jira-worklog"  → executeJiraWorklog          (Tempo API worklogs + Polish working-hours norm)
"jira-move"     → executeJiraMove             (Jira Cloud bulk move: jira.convert_subtask, EG0080)
"uonet"         → executeUonetConnector       → uonet package (Vulcan UONET+ e-diary, read-only)
"outlook-calendar" → executeOutlookCalendar   (Microsoft Graph calendars: list, idempotent create, delete by key, EG0094)
"teleport"      → executeTeleport             (tsh status and the login window as the desktop user, EG0107)
"claude-sessions" → executeClaudeSessions    (token and tool-call figures of Claude Code transcripts, EG0142)
```

`"form-session"` also goes to `executeHttpConnector` (EG0042): it logs in with
`formsession.Connector.Login` and sends the session cookie in place of an auth header
(see "Form Session Connector" below). Loading an ops file refuses an op whose `connector`
is missing, empty or none of the above (`operation a.b: unknown connector "http_rest"`,
EG0041); the accepted names are `policy.KnownConnectors()` (`internal/policy/connectors.go`).
`TestConnectorDispatchMatchesPolicy` fails when that list and the dispatch map differ.

## HTTP REST Connector (`httprest`)

The most-used connector. Handles Jira, GitLab, Kibana, Bitbucket, Clockify.

Key behaviors:
- Copies headers from `req.Headers` to the HTTP request
- Handles Basic Auth (`Authorization: Basic base64(user:pass)`)
- Handles Bearer Auth (`Authorization: Bearer <token>`)
- Handles API Key auth (looks for `apikey` in header keys)
- Taints credentials after execution (prevents accidental log leaks)
- Returns `upstream_status` and `upstream_body` in the response

Auth types the server injects before calling this connector (`env.auth.type`): `basic`,
`bearer`, `api-key`, and `slack-session` (injects an `xoxc` Bearer token **and** an `xoxd`
`d` cookie from two secrets — `secret_ref` + `cookie_secret_ref`; see `docs/SLACK.md`).

**Important**: Credentials are typically passed via `Headers["Authorization"]` set by the server (not via `req.Credentials`). The server resolves secrets and injects the `Authorization` header before calling the connector.

Response bodies are capped at 20 MB (`httprest.DefaultMaxBodyBytes`, which also covers `form-session` data requests) unless the request
sets `MaxBodyBytes`; a larger body fails with "response exceeds N bytes". Redirects are not followed.

An env with `teleport_app: {site, env, app}` has no `base_url`: the server takes it from a `tsh proxy app` tunnel it
supervises (`teleport.AppTunnels`, EG0109; `docs/TELEPORT.md` "App tunnels").

### Response shaping (wired)

If an operation defines `response.allow_fields`, the server shapes the success body of every connector with `shapeResponse` (`internal/server/server.go`, using `ResponseShaper` from `internal/redact/hook.go`): the JSON body is unmarshalled, filtered to only the allowed fields (dot-notation and `[]` array paths), and re-marshalled. A top-level array is shaped element by element, dropping non-object items. Error bodies (upstream status >= 400 or a connector error) and non-JSON bodies pass through unchanged. http-rest, form-session and email shape inside the connector; postgres, local-service, jira-worklog, jira-move, mcp, uonet and outlook-calendar are shaped by `connectorDispatch.exec` (`shape` entries in `internal/server/dispatch.go`, EG0051). executeOp wraps only a JSON object; any other body, such as a shaped top-level array from mcp, reaches the agent as `upstream_body`.

### Cross-tenant isolation

All secret resolution calls in the HTTP connector path use `ResolveWithWorkspaceCheck()` which compares the secret reference's workspace prefix against the request's workspace name. A `secret://acme/gitlab` reference cannot be resolved during a Globex workspace request.

## PostgreSQL Connector (`postgres`)

Read-only SQL execution with safety guards:

- The query is parsed to a Postgres AST (`validateQueryAST`): every statement must be a `SELECT` (incl. `WITH`, or
  `EXPLAIN` of one); anything else (DDL/DML, `COPY`, `SET`, ...) is refused
- `SELECT ... FOR UPDATE/SHARE` — refused
- Wraps execution in `BEGIN TRANSACTION READ ONLY` with a 5s `statement_timeout`, caps results at 1000 rows
- Connects using `lib/pq` driver; `sslmode` comes from the environment's `sslmode:` field (`disable|allow|prefer|require|verify-ca|verify-full`), default `prefer` (TLS if the server offers it, else plaintext). Set `sslmode: disable` to force the old behaviour.
- `pg_allowed_tables` (workspace policy): the SELECT is walked generically (every node, scalar subqueries included) with CTE names scoped to their defining SELECT; any table outside the list is refused, as are SQL-executing / server-touching functions (`query_to_xml*`, `table_to_xml*`, `dblink*`, `pg_read_*`, `pg_ls_*`, `lo_*`, `pg_sleep*`, `set_config`, ...). `postgres.tables` lists only allowed tables and `postgres.schema` refuses others. See `internal/connectors/postgres/walk.go`.
- `pg_allow_all_tables: true` (workspace policy) lets the read ops (`postgres.query`, `.tables`, `.schema`) read every table, `information_schema` included, ignoring `pg_allowed_tables`; the walk, its function denials, the read-only transaction and the 5 s timeout stay, and `postgres.exec` keeps the explicit list. Enabled on one workspace 2026-12-15 at the owner's request (see `.ai/LOCAL.md`); remove the line to return to the list.
- Values interpolated into `information_schema` lookups (`postgres.tables`/`postgres.schema`) are escaped via `postgres.QuoteLiteral` — the read-only regex guard alone does **not** stop injection inside a single `SELECT`

### How to add a new PG environment

1. Add to `config.<ws>.yaml` under `sites.postgres.environments.<name>`:
   ```yaml
   new-env:
     host: hostname
     port: 5432
     databases:
       mydb:
         db: databasename
         schema: public
     secret_ref: secret://ws/pg-newenv
     requires_tunnel: tunnel-name  # optional
     sslmode: prefer               # optional; disable|allow|prefer|require|verify-ca|verify-full
   ```
2. Optionally add tables to `pg_allowed_tables` policy

## Local Service Connector (`localservice`)

Used for WireGuard tunnel checks and TCP connectivity tests.

- `wireguard.status` — runs `sc query WireGuardTunnel$<name>` to check if tunnel is running
- `wireguard.test` — TCP connect to `<host>:<port>` to verify connectivity through the tunnel
- GlobalProtect check — connected when the `PANGP Virtual Ethernet Adapter*` network adapter is up. Not the
  `PanGPS` service: it keeps running while the VPN is disconnected.

## MCP Connector (`mcp`)

Speaks JSON-RPC 2.0 over MCP Streamable HTTP to an upstream MCP server (e.g. Atlassian Rovo). Implemented inline in `server.go` (`executeMcpConnector`), reusing the `httprest` client for transport rather than a standalone connector package.

- Resolves the site's environment `base_url` and auth header (`resolveMcpAuthHeader`).
- Performs the `initialize` handshake, captures the `Mcp-Session-Id` response header, then reuses it on the follow-up call.
- Sends `Accept: application/json, text/event-stream`, so it handles both plain JSON and SSE responses.
- Operations: `mcp.tools` (`tools/list`) and `mcp.call` (`tools/call`).
- Restrict `mcp.call` to a tool allowlist by declaring its `tool` param as `type: enum` with `values:` (e.g. only
  the upstream's read-only tools). Param validation then refuses any other tool name with 403 `rule:"validation"`
  before the handshake starts, and the list fails closed when the server adds tools; `mcp.tools` still lists every
  tool (EG0075, `TestMcpCallToolAllowlist`).

## Email Connector (`email`)

IMAP read and move-to-trash + SMTP send, implemented in `internal/connectors/email/` and dispatched via `executeEmailConnector`. Defaults to IMAP `:993` (TLS) and SMTP `:587` (TLS). Works with Gmail app passwords. Sender/mailbox access is gated by the workspace `email_allowed_senders/mailboxes` and `email_denied_senders/mailboxes` policy lists. See `docs/GMAIL.md`.

- Send: CR/LF or other control characters in subject/from/to are refused; `to` must be one bare address
  (`net/mail`), checked against the policy as sent. Non-ASCII subjects are Q-encoded.
- Move (`move.go`, EG0124): one uid, only when its Message-ID header equals `message_id`; `UID MOVE`, else `UID COPY`,
  `\Deleted`, `UID EXPUNGE`, never go-imap's `UidMove` (its fallback is a plain `EXPUNGE`). The op must declare
  `destination` as an enum (the site's trash), or the server refuses to run it.
- Read: message bodies are capped at 10 MB (`body_truncated: true`). IMAP has a 10 s dial timeout and a 60 s
  per-command deadline; on a plaintext IMAP port STARTTLS is used when the server offers it.
- The IMAP client is a patched copy of go-imap v1.2.1's `client` package, `internal/connectors/third_party/go-imap/client`
  (EG0128: a malformed response ends the connection, not the gateway; EG0130: so does one over the limits in its
  `limit.go`, and the op's error names the limit). Import that one, never the module's `client`.

## Jira Worklog Connector (`jira-worklog`)

Time tracking on Tempo worklogs, in `internal/server/jira_worklog.go`; the working-day calendar is `internal/workcal`.
Several upstream calls per op, so it is not an `http-rest` op. The op's `path` names the action. Worklogs are read and
written through the Tempo REST API v4 on the workspace site `tempo` (bearer token), because Tempo writes them to Jira
under its app user. The op's site (Jira Cloud v3, default environment only) supplies the account, issue keys and the
scope check. Issue keys must be in `jira_projects`; update/delete refuse worklogs by another author. See
`docs/WORKLOG.md`.

## Form Session Connector (`formsession`)

Form-based login for session-cookie sites (CodiMD), wired through `executeHttpConnector` (EG0042, design `docs/design/EG0042-form-session-dispatch.md`). Data requests use the http-rest path (path template, query, body, headers, proxy_host, insecure_skip_verify, no redirects, 20 MB cap, `allow_fields` shaping); the package only logs in and caches sessions.

- **Config** (site environment): `base_url`, `user` (login email), `secret_ref` (login password); `auth` is ignored. Missing `user` or `secret_ref` is an error before any login. `proxy_host`/`proxy_port` and `insecure_skip_verify` apply to the login as well.
- **Login**: POST `<base>/login`, form `email` + `password`, no redirects. Success = a `connect.sid` cookie and neither 401/403/5xx nor a redirect to `/login` (a 302 to `/` with the cookie is the usual answer). The password is resolved with `secrets.ResolveWithWorkspaceCheck` on a cache miss only; the cookie is tainted.
- **Sessions** (`formsession.Sessions`, an alias of the generic `sessioncache.Cache[string]`, EG0077): one cookie per workspace + site + resolved env, one lock per key (concurrent first calls log in once), failed logins not cached, except a refused login (`formsession.ErrLoginRefused`: 401, 403, a redirect to the login page, any other non-5xx answer without a session cookie), which is not retried for 60 s per key (EG0043; the error gets a `login not retried for <N>s` suffix). `/admin/reload` and every `/admin/secrets` write or delete clear them.
- **Re-login**: a 401, or a 3xx whose `Location` path ends in `/login`, drops the stale cookie, logs in once more and retries once; a second signal or a failed re-login is an error. A 403 or a redirect elsewhere passes through.
- **Errors** (login, re-login, missing fields) return `status:"error"` and are audited as allow with no upstream status.
- CodiMD's exact login responses are unverified (tests use httptest only, `internal/server/form_session_test.go`).

## UONET+ Connector (`uonet`)

Read-only access to the Vulcan UONET+ e-diary (edu.gdansk.pl), EG0077 (design `docs/design/EG0077-uonet-connector.md`, user docs `docs/UONET.md`). Own executor `executeUonetConnector` (`internal/server/uonet.go`), dispatch `pickEnv: true, shape: true`; the package `internal/connectors/uonet` has no server imports.

- **Config** (one env per site): `base_url` (`https://uonetplus.<domain>/<symbol>`; `Login` refuses non-https, an IP or a first label other than `uonetplus`), `user`, `secret_ref` (login password). Allowed domain = the base host minus its first label; module hosts `uonetplus-uczen.<domain>` and `uonetplus-wiadomosciplus.<domain>`.
- **Action** = `op.Path`, looked up in a fixed endpoint table (nine read endpoints, `endpoints` in `session.go`); `method` in the YAML is display only. Param values enter only JSON bodies or `url.Values` after re-validation.
- **Login** (`Login`, `uonet.go`): a manual redirect follower (30 hops in all, https, domain or subdomain only, no IP, checked before each send) with a small form tokenizer (`forms.go`). The `Username`/`Password` POST goes only to a same-host form with a `Password` input on the login host; hidden `wa`/`wresult` forms are auto-posted; the login page coming back is `uonet.ErrLoginRefused`. Then `Start.mvc` gives the student instance, and both module `LoginEndpoint.aspx` hops run.
- **Sessions**: `uonet.NewSessions()` is a `sessioncache.Cache[*uonet.Session]` (one session per workspace, site, env; 60 s backoff after a refused login; cleared on `/admin/reload` and secret writes next to `formSessions`). `uonet.Run` re-logs in once on an expired session (3xx, 401, HTML answer, or a 409 from the messages module, EG0095) and retries once.
- **Children**: the five `idBiezacy*` cookies are dropped by the jar and added per request from the chosen child (`student` param, else the first child with a school diary).
- **Tests**: `internal/connectors/uonet` runs one httptest TLS server routed by Host under `*.edu.test` (`Options.Transport`); `internal/server/uonet_test.go` uses `Server.uonetOpts`.

## Outlook calendar connector (`outlook-calendar`)

Outlook.com calendars through Microsoft Graph, EG0094 (design `docs/design/EG0094-outlook-calendar.md`, user docs `docs/OUTLOOK_CALENDAR.md`). Executor `executeOutlookCalendar` (`internal/server/outlook_calendar.go`), dispatch `pickEnv: true, shape: true`; load check `checkOutlookCalendar` (`internal/policy/outlook_calendar.go`): action in `path`, a patterned required `key`, and `event_delete` declares only `env`, `calendar_id`, `calendar_name`, `key`.

- **graphClient**: bearer from `secret_ref`; a 401 calls `refreshOAuthToken`, re-resolves the secret and retries once (the http-rest refresh block is gated to http-rest); a second 401 starts the cooldown. Paging follows `@odata.nextLink` only under `base_url`, at most 10 pages.
- **Idempotency**: key lookup by egw's extended property (rechecked byte for byte), then POST, under `Server.calendarLocks` (per workspace+calendar+key; `calendarLockHook` is the test seam). Delete removes only events with that property and key; 404 counts as deleted.
- `executeOp` extends the write deadline for this connector (2 min), as for jira-move.
- **Tests**: `internal/server/outlook_calendar_test.go` (Graph stub + `newCredHarness`).

## Teleport connector (`teleport`)

The desktop user's `tsh` logins, EG0107 (design `docs/design/EG0107-teleport-login.md`, user docs `docs/TELEPORT.md`).
Executor `executeTeleport` (`internal/server/teleport.go`), dispatch `shape: true` (no `pickEnv`: no `env` means every
cluster); package `internal/connectors/teleport`. `method` `STATUS` or `LOGIN`, any other fails ops loading.

- **Config**: one environment per cluster, `host` + `port` (default 443) and `tsh_path` (absolute, must exist).
- **Identity**: tsh runs with the active console session's user token (`WTSQueryUserToken`, so only a LocalSystem
  gateway can run it; another user gets `no interactive desktop session`) and that user's environment, so it uses the
  user's own `~/.tsh`. Login starts `egw.exe teleport-login` (package `internal/teleportlogin`) the same way
  (`CreateProcessAsUser` on `winsta0\default`, kill-on-close job): it shows a loopback page on a random path in an
  Edge `--app` window (own kill-on-close job, as Edge relaunches itself) and runs `tsh login` under a ConPTY, typing
  the password and OTP; neither reaches the service.
- **Login**: one at a time per process (`ErrBusy`); waits for the helper (exit 0 ok, 2 `cancelled`, 3 or the deadline
  `timed_out`, else failed) or `timeout_seconds` (30..600, default 180), then re-reads the status (`status_error` when
  that fails); `executeOp` extends the write deadline (`teleportWriteLimit`).
- **Tests**: `internal/connectors/teleport` (stub `Runner`), `internal/server/teleport_test.go`, `internal/teleportlogin` (page, Answerer).
  The Windows runner, pty, job and Edge code are covered only by the live e2e.

## Claude sessions connector (`claude-sessions`)

Per-transcript token and tool-call figures of the owner's Claude Code transcripts, EG0142 (design
`docs/design/EG0142-session-usage-op.md`, user docs `docs/SESSION_USAGE.md`). Executor `executeClaudeSessions`
(`internal/server/claude_sessions.go`), dispatch `pickEnv: true, shape: true`; package
`internal/connectors/claudesessions`. The site is always named `claude` and the method `USAGE` (ops loading refuses
others); `Config.Validate` checks every `claude` environment (`transcripts_root` absolute, `include` non-empty, globs).

- **Reads** `<root>/<folder>/*.jsonl` and every `*.jsonl` under `<folder>/<stem>/subagents/` of the folders matching
  `include` and no `exclude` (case-insensitive), modified at or after `start`; returns figures only, never text or paths.
- **Counting** as session-review's `walk()`: usage once per message id, tool use and error once per tool-use id,
  compaction once per uuid, across all files in birth-time order (fork copies count once).
- **Limits**: window `start`..`end` at most 192h (403 `constraint`, dry run too); 60 s scan, write deadline 90 s; an
  unreadable root, folder or file fails the call.
- **Tests**: `internal/connectors/claudesessions`, `internal/server/claude_sessions_test.go`, config and policy load tests.

## Adding a new connector

1. Create `internal/connectors/<name>/connector.go`
2. Implement the `Connector` interface
3. If the connector needs secrets, use:
   ```go
   secret, err := secrets.GetResolver().Resolve(workspace, name)
   ```
4. Register taint after use:
   ```go
   secrets.GetTaintRegistry().Taint(secret)
   ```
5. Add the name to `knownConnectors` in `internal/policy/connectors.go` and an entry to
   `connectorDispatches` in `internal/server/dispatch.go` (`pickEnv: true` when it picks its
   environment with `resolveEnv`):
   ```go
   "my-connector": {pickEnv: true, run: (*Server).executeMyConnector},
   ```
   `TestConnectorDispatchMatchesPolicy` fails if one of the two is missed.
