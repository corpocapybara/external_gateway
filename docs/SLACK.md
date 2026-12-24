# Slack Integration Guide

Slack access through the gateway using a **browser/desktop session token** — no Slack
app or bot registration. Agents call allow-listed `slack.*` operations; the gateway
injects the session credentials from the SYSTEM Credential Manager, so agents never see
them (same model as Jira/GitLab/Postgres).

## Why session token (not a bot/OAuth app)

The requirement was "reuse the Slack I'm already logged into, no workspace-admin approval,
no app registration." That rules out bot tokens (`xoxb`) and user-OAuth tokens (`xoxp`,
which need an installed app). The only remaining mechanism is the browser/desktop client
session: the `xoxc-…` token plus the `xoxd-…` `d` cookie.

Trade-offs (know these):
- **Rotation:** `xoxc`/`d` expire (the `d` cookie is long-lived; `xoxc` rotates on
  logout/session refresh). When calls start returning `invalid_auth`, re-run the
  provisioning tool to refresh both secrets. This is the recurring cost of the no-app path.
- **ToS:** driving Slack's client auth for automation is discouraged by Slack's ToS.
  Keep it low-rate and prefer read.
- The materially more robust upgrade, if the constraint ever relaxes, is a user-token
  Slack app (`xoxp`): stable token, documented API, saner rate limits, no cookie.

## What was added

| Area | Change |
|------|--------|
| Auth injection | New `slack-session` auth type in `internal/server/server.go` (executeHttpConnector) that injects **two** secrets: `Authorization: Bearer <xoxc>` + `Cookie: d=<xoxd>` |
| Config schema | `cookie_secret_ref` field on `Environment` in `internal/config/config.go` (second secret for cookie-based auth) |
| Live config | `slack` site under `workspaces.acme.sites` in `config.acme.yaml`; `slack.*` ops granted to the `dev-bot` role |
| Operations | `slack.auth_test`, `slack.channels`, `slack.messages`, `slack.send` in `operations.acme.yaml` |
| Tooling | `tools/slack-provision/` — reusable provisioning/rotation tool (see below) |

No new connector was needed — `slack-session` reuses the existing `http-rest` connector,
which sends whatever headers the server hands it.

## Auth mechanics (`slack-session`)

`addSlackSessionAuth` in `internal/server/slack_file.go`, called from the auth-injection block of
`executeHttpConnector` and by `slack.file_content`. It resolves both secrets with the cross-tenant check, sets
`Authorization: Bearer <xoxc>` and `Cookie: d=<xoxd>` (each trimmed), and logs a failed resolution by its secret
ref, never by value.

Notes:
- Both resolutions pass `workspace` (the request workspace) to
  `ResolveWithWorkspaceCheck`, so cross-tenant isolation still holds and the secrets
  actually resolve. (The `basic`/`bearer`/`api-key` branches do the same.)
- Both secrets are tainted by the resolver, so the redaction hook would scrub them from
  any response body.

## Config

`config.acme.yaml` → `workspaces.acme.sites.slack`:

```yaml
      slack:
        environments:
          prod:
            base_url: https://slack.com/api
            auth:
              type: slack-session
            secret_ref: secret://acme/slack-xoxc
            cookie_secret_ref: secret://acme/slack-xoxd
```

- Single environment `prod`; ops omit `env`, so the server's single-env fallback selects it.
- `base_url: https://slack.com/api` works for the standard Web API with an `xoxc` token.
  If a workspace ever rejects it (`invalid_auth`/`team_not_found`), switch to the team
  subdomain, e.g. `https://your-slack-subdomain.slack.com/api`.

## Secrets

| secret_ref | value |
|------------|-------|
| `secret://acme/slack-xoxc` | the workspace `xoxc-…` client token |
| `secret://acme/slack-xoxd` | the `d` cookie value (`xoxd-…`) — shared across all your Slack workspaces |

Stored via `egw-admin` (fed by **stdin**, never `-value`, so the secret never hits argv):

```powershell
$xoxc | .\egw-admin.exe -workspace acme -name slack-xoxc -admin http://127.0.0.1:<port>/admin
$xoxd | .\egw-admin.exe -workspace acme -name slack-xoxd -admin http://127.0.0.1:<port>/admin
```

## Operations (Acme `dev-bot` role)

| Op | Method | Slack endpoint | Notes |
|----|--------|----------------|-------|
| `slack.auth_test` | POST | `/auth.test` | health/identity check; returns team + user |
| `slack.channels`  | GET  | `/conversations.list` | params: `types` (default `public_channel,private_channel`), `limit`, `cursor` |
| `slack.messages`  | GET  | `/conversations.history` | params: `channel` (required), `limit`, `cursor`, `oldest`, `latest` |
| `slack.file`      | GET  | `/files.info` | params: `file` (required, `^F[A-Z0-9]+$`); metadata + a short `preview` only |
| `slack.file_content` | GET | `/files.info` + `url_private` | params: `file` (same pattern); returns a text file as text, an image or PDF as base64 (`slack_file_max_bytes`, default 1 MB), see below |
| `slack.send`      | POST | `/chat.postMessage` | params: `channel`, `text` (≤4000), `thread_ts` (optional, `^[0-9]+\.[0-9]+$`: the parent's ts, to reply in its thread; acme only so far) |
| `slack.presence`  | GET  | `/users.getPresence` | params: `user` (required, `^[UW][A-Z0-9]+$`); returns `presence` = `active`/`away` |
| `slack.usergroups` | GET | `/usergroups.list` | param: `include_users` (optional bool); returns `usergroups[].id/handle/name/users` |

Each shapes its response via `allow_fields` (e.g. `messages[].ts/user/text`).

This table describes a live acme catalog. `config.example/operations.yaml` ships `slack.channels` (param `limit`
only), `slack.messages` (`channel`, `limit`), `slack.file`, `slack.file_content`, `slack.presence`,
`slack.usergroups` and `slack.send`; it has no `slack.auth_test` and no `slack.users`, no cursor or time-range
params, and returns no `response_metadata.next_cursor`. Add those blocks to your own `operations.<ws>.yaml` if you
need them: `Provision-Slack.ps1 -Verify` calls `slack.auth_test` and gets a 404 without it.

The example `slack.messages` (`config.example/operations.yaml`; the example has no `slack.replies`) also surfaces
**file/image attachment metadata** (`messages[].files[].{id,name,title,mimetype,filetype,size,permalink}`, no
`url_private`: read a file through `slack.file_content` by id) and the text of **legacy attachments** such as link
unfurls and bot cards (`messages[].attachments[].{fallback,title,title_link,text,pretext,from_url,service_name,author_name}`;
EG0086). A live workspace's `slack.messages`/`slack.replies` may list more, e.g. `files[].url_private`.
This is metadata only; to read a text file, snippet, image or PDF, pass its `id` to `slack.file_content`.

`slack.file` (`GET /files.info?file=F…`) returns
`file.{id,name,title,mimetype,filetype,mode,size,permalink,preview,lines,lines_more}`.
`files.info` never returns the full text of a snippet (verified live: only a 5-line
`preview`), hence `slack.file_content`.

`slack.file_content` (op flag `slack_file_content: true`, handled in
`internal/server/slack_file.go`) takes only a file id matching `^F[A-Z0-9]+$`, never a URL.
It calls `files.info`, then downloads `url_private` with the site's session credentials
(xoxc Bearer + xoxd cookie) and returns
`{ok, file:{id,name,title,mimetype,filetype,size}, encoding, content}` (EG0085).
Served classes, by the files.info mimetype (lowercased, parameters dropped): images
(`image/png`, `image/jpeg`, `image/gif`, `image/webp`) and PDF (`application/pdf`) come back
with `encoding: base64` and the bytes base64-encoded in `content`; text (`text/*` except
`text/html`, plus `application/json`, `application/xml`, `application/yaml`) with
`encoding: text` and `content` a UTF-8 string (invalid bytes become U+FFFD).
Guards: any other mimetype (zip, SVG, HTML, empty...) is refused with 403 `rule: constraint`
before any download; the `url_private` must be `https://files.slack.com/files-pri/<team>-<fileId>/<name>`
for the requested id (other host, credentials, query or path = refused); the download's
Content-Type, when present, must be in the same class as the mimetype; the file may be at most
the op's cap, `slack_file_max_bytes` (a YAML integer from 1 to 10485760, default 1 MB; only on
a `slack_file_content` op, anything else fails loading): a larger listed size is a 403
`rule: constraint` before download, a larger body fails while reading. The `files.info` JSON
itself is limited to 1 MB whatever the cap. Redirects are not followed; a non-200 download fails.
When the workspace sets `slack_channels`, the file must be shared in one of them
(`files.info` channels, groups, ims or shares), else the call is refused before download.
Save a base64 reply to a file as in `.ai/OPERATIONS.md` "Jira attachment content" (PowerShell 7,
never print the reply). Add `slack.file` and `slack.file_content` to the role that holds the other `slack.*`
ops (op blocks: `config.example/operations.yaml`).

**`slack.send` design:** the shipped op posts JSON from a `body_template`; string values are JSON-escaped when
substituted, so quotes and newlines in `text` are safe. A Slack POST op without a `body_template` is sent as an
`application/x-www-form-urlencoded` body instead, because Slack ignores query-string arguments on a JSON POST.

### Presence and user groups (acme, added 2026-10-30)

`slack.presence` and `slack.usergroups` are read-only ops added for the acme `mr-worker` review-request flow
(tag only reviewers whose presence is `active`; resolve `@testers` / `@backend-devs-<team>` by `handle`).
Both are in `operations.<ws>.yaml` and `config.example/operations.yaml`, no Go change. In `config.<ws>.yaml` they are
granted to `dev-bot` (next to `slack.users`) and to `mr-worker`, which also gets `slack.send` + `slack.users`.
Scopes: the `xoxc` session token acts as the logged-in user's web client, not an OAuth app, so there is no
`users:read`/`usergroups:read` list to grant or re-provision; a `missing_scope` error would only appear
on the first live call. Slack rate-limits `users.getPresence` per user, so cache it for the one review page.

## Provisioning / rotation tool

`tools/slack-provision/` — parameterized for any workspace + team. See its `README.md`.
It is a **separate Go module** (`slack-extract`) so its `goleveldb` dependency never
enters the gateway binary's dependency graph.

```powershell
# discover signed-in workspaces (prints the first 16 characters of each token; -Workspace is a
# mandatory parameter of the script, so pass one)
.\Provision-Slack.ps1 -Workspace acme -ListTeams

# first-time (ELEVATED, Slack quit): wire Slack into gateway, deploy, verify
.\Provision-Slack.ps1 -Workspace acme -Port <port> -SlackDomain your-slack-subdomain -Deploy -Verify

# rotate when the session expires (Slack quit; no deploy)
.\Provision-Slack.ps1 -Workspace acme -Port <port> -SlackDomain your-slack-subdomain

# switch the connected workspace / refresh just the token — cookie is shared, so
# no cookie re-extraction and no Slack quit. Storing the secret still needs the admin token:
# run elevated (egw-admin reads the machine token file) or set EGW_ADMIN_TOKEN first
.\Provision-Slack.ps1 -Workspace acme -Port <port> -SlackDomain your-slack-subdomain -TokenOnly -Verify
```

### What the tool does under the hood
1. `slack-extract.exe` (goleveldb) reads a copy of `%APPDATA%\Slack\Local Storage\leveldb` and
   writes each signed-in team's `{domain,name,url,token}` to `%TEMP%\slackprov_<id>\teams.json`. That folder
   (the LevelDB copy and the full `xoxc` tokens) is removed only at the end of a completed provisioning run:
   `-ListTeams`, `-Diagnose` and a failed run leave it behind, so delete `%TEMP%\slackprov_*` afterwards.
2. `read_cookie.py` reads the encrypted `d` cookie from `%APPDATA%\Slack\Network\Cookies`
   (SQLite).
3. PowerShell DPAPI-unwraps the AES key from `%APPDATA%\Slack\Local State`
   (`os_crypt.encrypted_key`, minus the 5-byte `DPAPI` prefix) and AES-256-GCM-decrypts
   the cookie (`v10`/`v11`: 3-byte tag + 12-byte nonce + ciphertext + 16-byte GCM tag;
   strips a 32-byte domain-hash prefix if present).
4. Stores both secrets via `egw-admin` (stdin), which needs the admin token (elevated shell or
   `EGW_ADMIN_TOKEN`). The script's fallback to a direct `POST /admin/secrets` when `egw-admin.exe` is missing
   sends no token and is answered 401.
5. `-Deploy` rebuilds `egw.exe` + runs `deploy\update.ps1`; `-Verify` calls
   `slack.auth_test` + `slack.channels`.

## Extraction internals (why it's non-trivial)

Durable gotchas discovered while building this, in case the store layout changes:

- **Tokens are snappy-compressed** inside the LevelDB SSTables. A raw byte scan only
  recovers `xoxc-` fragments (~17 chars); you need a snappy-aware LevelDB reader
  (goleveldb) to get the full ~110-char tokens. They live in the `localConfig` value in
  Local Storage.
- **The Cookies DB is exclusively locked** while Slack runs — no file API can open/copy
  it. Slack must be fully quit (tray → Quit) to read the cookie. (The LevelDB files, by
  contrast, are share-readable while Slack runs — copy them, excluding `LOCK`.)
- **The `d` cookie is shared** across all workspaces signed into the session; the `xoxc`
  token is per-workspace.

## Verification

```powershell
$h = @{ Authorization = "Bearer <Acme token>" }
Invoke-RestMethod -Uri http://127.0.0.1:<port>/v1/workspaces/acme/op/slack.auth_test `
  -Method Post -Headers $h -ContentType application/json -Body '{}'
# expect: {"ok":true,"team":"Globex …","user":"…", ...}
```

If `{"ok":false,"error":"invalid_auth"}`: the token/cookie expired (re-run the tool) OR
this workspace needs the team subdomain — set `base_url: https://<domain>.slack.com/api`
and redeploy.

## Current deployment state

Both gateway workspaces have a `slack` site wired (site config + `slack.*` ops + `dev-bot`
grants):

- **Globex** (`:<port>`) → Globex Slack (`your-slack-subdomain`)
- **Acme** (`:<port>`) → Acme Slack (`your-slack-subdomain`)

The gateway workspace is only an isolation boundary — it need not match the Slack team
name; the team is whichever token is provisioned into `secret://<ws>/slack-xoxc`. Each
workspace needs its **own** `slack-xoxc` + `slack-xoxd` secrets (the underlying `d` cookie
value is shared across Slack workspaces, but it is stored per gateway workspace). Provision
per workspace via `Provision-Slack.ps1`.

## Caveats / known limitations

- **Channel allow-list.** When the workspace policy sets `slack_channels`, an op with a `channel` param must
  name a listed channel id (exact match; refused with rule `scope` otherwise, `checkParamScopes`), and
  `slack.file_content` serves only files shared in a listed channel. Ops without a `channel` param
  (`slack.channels`, `slack.presence`, `slack.usergroups`, `slack.file`) are not scoped, and an unset list
  restricts nothing: then the only scoping is that the session sees exactly the channels the user is in.
- **Rotation is manual** — see above.
- **`slack.send` is enabled.** Drop it from `operations.acme.yaml` + the `dev-bot` role for
  read-only.
