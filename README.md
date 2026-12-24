# external_gateway

A hardened, compiled proxy that lets LLM agents call external services (Jira, GitLab, Kibana, PostgreSQL, Bitbucket, Confluence, Slack, Jenkins, Authentik, GitHub, Trello, Gmail)
**without ever seeing the credentials** and **only through explicitly allow-listed operations**.

## Quick Start

```powershell
# 1. Build
go build -o egw.exe      ./cmd/egw/
go build -o egw-admin.exe ./cmd/egw-admin/
go build -o egwctl.exe    ./cmd/egwctl/

# 2. Make a workspace from the example that loads as shipped (config.example/config.yaml needs
#    token hashes and role fixes first), then put real hashes in it: token_sha256 per agent and
#    admin_token_sha256 (see "Agent Tokens" and "Configuring admin auth")
Copy-Item config.example\config.globex.yaml     config.globex.yaml
Copy-Item config.example\operations.globex.yaml operations.globex.yaml

# 3. Run in foreground
.\egw.exe --config config.globex.yaml --ops operations.globex.yaml --port <port>

# 4. Test it
Invoke-RestMethod http://127.0.0.1:<port>/healthz

# 5. Set up secrets (gateway must be running; -admin names its port, -token the admin token)
.\egw-admin.exe -admin http://127.0.0.1:<port>/admin -token "<admin-token>" -workspace globex -name jira -value "your-jira-token"
```

A foreground run resolves secrets from the Credential Manager of the account that runs it; the installed
service uses `LocalSystem`'s.

## Prerequisites

- **Go 1.26+** (see `go.mod`) — on PATH: call `go` and `gofmt`, never the full go.exe path
- **Windows** — the gateway uses Windows Credential Manager and runs as a Windows service
- **Administrator** access for service installation and tunnel setup
- **WireGuard** or **GlobalProtect** for VPN-locked environments

## Build

```powershell
go build -o egw.exe      ./cmd/egw/
go build -o egw-admin.exe ./cmd/egw-admin/
go build -o egwctl.exe    ./cmd/egwctl/
go build -ldflags -H=windowsgui -o ExternalGateway.exe ./cmd/egw-desktop/
```

Produces four binaries in the project root. Start `egw.exe` with `-v` for debug-level logging.

## Configure

A workspace is a config file + an operations file, named by an opaque token `<x>`:
`config.<x>.yaml` and `operations.<x>.yaml`. `config.example/` ships two template pairs to copy from
(`acme` and `globex` are placeholder names throughout the docs):

| Template | Config | Operations |
|----------|--------|------------|
| Full catalog | `config.example/config.yaml` | `config.example/operations.yaml` |
| Globex | `config.example/config.globex.yaml` | `config.example/operations.globex.yaml` |

`<x>` is the single source of truth: deploy dir, `egw-<x>` service, Credential
Manager namespace `egw/<x>/…`, the `/v1/workspaces/<x>/…` API path, and the port
(8443 + alphabetical index, override per-config via `server.port`, conflicts
abort) all derive from it. Add a workspace by dropping in a `config.<x>.yaml` —
`deploy/*.ps1` discover the rest. See `.ai/RULES.md` (Workspace convention section).

> **Live workspaces** (`config.<ws>.yaml` / `operations.<ws>.yaml`) are gitignored. Each is
> deployed to `C:\Program Files\external_gateway\<ws>\`; the pair in this directory is the
> source of truth: copy them to Program Files and `Restart-Service egw-<ws>` to deploy.
> Which workspaces are live is recorded in the gitignored `.ai/LOCAL.md`.

### Key config fields

```yaml
server:
  port: 8443                 # optional; the gateway always listens on plain HTTP at 127.0.0.1:<port>

admin_token_sha256: ""       # SHA256 of an admin token. /admin/* always needs a Bearer token:
                              # this one, or the machine token file (below)

agents:                      # tokens that agents use to call the gateway
  - id: team-lead
    token_sha256: "abc123..."
    grants:
      - workspace: acme
        role: acme-lead

roles:
  acme-lead:
    operations:
      - jira.search
      - gitlab.mr
      - gitlab.branches
```

### Configuring admin auth (required for `/admin/*`)

Every `/admin/*` call needs `Authorization: Bearer <token>` (fail-closed); only `GET /admin/` (the endpoint list)
does not. Two tokens are accepted: one whose SHA256 is the config's `admin_token_sha256`, and the machine token the
gateway writes at start to `%ProgramFiles%\external_gateway\admin-token`, readable by SYSTEM and Administrators only
(`.ai/SECRETS.md` "Machine admin token"). With neither, every admin call returns `401`. `ExternalGateway.exe` can
set up `admin_token_sha256` for you (**Enable admin API**); to do it by hand:

```powershell
# Generate an admin token
$adminToken = [Convert]::ToBase64String([Security.Cryptography.RandomNumberGenerator]::GetBytes(32))
$sha = [Security.Cryptography.SHA256]::Create()
$hash = [BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($adminToken))).Replace("-", "").ToLower()
Write-Host "Token: $adminToken`nSHA256: $hash"
```

Set `admin_token_sha256: <hash>` in the config, deploy, restart. That token now works from a non-elevated shell too.

## Set secrets

Secrets are stored in the **SYSTEM account's** Windows Credential Manager. The gateway (running as `LocalSystem`) resolves them at runtime.

### Via ExternalGateway.exe (desktop app)

`ExternalGateway.exe` (source `cmd/egw-desktop`) is a tray app with a local UI. Double-click it in this folder; it
runs unelevated and asks for a UAC confirmation only for admin-only actions (publish to Program Files, deploy,
service start/stop). Running it again just reopens the window. Quit it from the tray menu.

- **To-do** tab: every problem across workspaces with a fix button - missing/rejected/expired secrets, tokens
  expiring within N days, service stopped or gateway down, admin API locked, unpublished config changes, an
  `egw.exe` build newer than the deployed one. Unreachable checks (VPN/tunnel down) are listed as info.
- **Background checks** every N minutes (default 30) with a Windows notification when a new problem appears; the
  tray icon turns amber/red. Tray menu: Open, Check now, Re-deploy (runs `deploy\update.ps1` after a UAC prompt, the
  same as the UI's deploy button, and shows the result as a notification), Start with Windows, Notifications, Quit.
- Per workspace tab:
  - **Secrets**: stored state, last written, live check (identity, expiry and scopes for GitLab/GitHub), and a
    guided **Change/Set** with creation links, format hints and a **Test** against the provider before saving.
  - **Capabilities**: every operation with the roles that grant it (tick to grant), remove, and **Add capability**
    from a catalog of the operation definitions in all `operations*.yaml` files, or a custom HTTP operation.
  - **Services**: sites and environments, **Disable/Enable** per site (soft delete: `disabled: true` on the site keeps
    its config, secrets and capabilities; the gateway refuses its operations with rule `disabled`, leaves them out of
    `/capabilities`, and status checks, to-dos and notifications skip it), and **Add service** from templates (GitLab, GitHub, Jira/Confluence
    Cloud, Jenkins, Bitbucket, Slack session, Clockify, Kibana, PostgreSQL, generic REST) with catalog capabilities
    and the site variables they need (`org`, `group`, `workspace`).
  - **Agents & tokens**: regenerate an agent token, create a new agent token, regenerate the admin token.
- Every config edit shows a diff first, touches only the changed lines (comments and blank lines kept), is
  validated with the gateway's own loaders and backed up to `%APPDATA%\ExternalGateway\backups` before writing
  to the source `config.<ws>.yaml` / `operations.<ws>.yaml`. **Publish & reload** then copies them to Program Files
  (UAC) and hot-reloads the gateway (`POST /admin/reload`), falling back to a service restart.
- New tokens are written to `agent-keys.txt` (hash in the config) and shown once.

Settings (interval, notifications, expiry warning, start with Windows) live in `%APPDATA%\ExternalGateway`.
The live status needs a gateway build with `GET /admin/secrets/status`.

### Via egw-admin.exe (gateway must be running)

```powershell
.\egw-admin.exe -workspace acme -name jira -value "<token>"
.\egw-admin.exe -workspace acme -name gitlab -value "<gitlab-pat>"
.\egw-admin.exe -workspace acme -name pg-dev -value "<password>"
```

Flags: `-workspace`, `-name`, `-value` (reads from stdin if empty), `-action` (set/delete), `-token` (admin token; default `EGW_ADMIN_TOKEN`, else the machine token file, which only an elevated shell can read), `-admin` (default: `http://127.0.0.1:8443/admin`; name the workspace's port)

### Via direct API

```powershell
$body = @{workspace = "acme"; name = "kibana-prod"; value = "password"} | ConvertTo-Json
Invoke-RestMethod -Uri "http://127.0.0.1:<port>/admin/secrets" -Method Post `
  -Body $body -ContentType "application/json" -Headers @{"Authorization" = "Bearer <admin-token>"}
```

The endpoint also accepts `PUT` and `DELETE` (`DELETE /admin/secrets?workspace=acme&name=jira`).

See `docs/` for per-service token/credential guides and `.ai/SECRETS.md` for architecture details.

## Run

### Foreground (development)

Each workspace needs its own `<port>`:

```powershell
.\egw.exe --config config.acme.yaml --ops operations.acme.yaml --port <port>
.\egw.exe --config config.globex.yaml --ops operations.globex.yaml --port <port>
```

### Windows Service (production)

**Install** (run as Administrator):

```powershell
.\egw.exe --install --config "C:\Program Files\external_gateway\acme\config.yaml" `
  --ops "C:\Program Files\external_gateway\acme\operations.yaml" --svc-name egw-acme

.\egw.exe --install --config "C:\Program Files\external_gateway\globex\config.yaml" `
  --ops "C:\Program Files\external_gateway\globex\operations.yaml" --svc-name egw-globex --port <port>
```

**Manage:**

```powershell
Start-Service egw-acme
Stop-Service egw-globex
Restart-Service egw-acme
Get-Service egw-*

.\egw.exe --remove --svc-name egw-acme   # uninstall
```

Services run as `LocalSystem`. The `ImagePath` carries `--config` and `--ops`, `--port` only when it was passed to
`--install`, and `--svc-name` when it is not the default. Without `--port` the port is the config's `server.port`,
else 8443. Default `--svc-name` is `external_gateway`.

### Deploy script

```powershell
# Rebuilds egw.exe, checks that it loads every workspace's config + ops (--check-config), then copies
# egw.exe to C:\Program Files\external_gateway\ and each pair to <ws>\config.yaml / operations.yaml
# and restarts every installed egw-<ws> service. Run as Administrator.
.\deploy\update.ps1
```

## Test it works

```powershell
Health check:
Invoke-RestMethod http://127.0.0.1:<port>/healthz

Who am I (needs auth):
Invoke-RestMethod http://127.0.0.1:<port>/whoami `
  -Headers @{"Authorization" = "Bearer <agent-token>"}

List capabilities:
Invoke-RestMethod "http://127.0.0.1:<port>/capabilities?workspace=acme" `
  -Headers @{"Authorization" = "Bearer <agent-token>"}

Execute an operation:
$body = @{env = "prod"; project_id = "acmeco/core"; mr_iid = 1} | ConvertTo-Json
$r = Invoke-RestMethod "http://127.0.0.1:<port>/v1/workspaces/acme/op/gitlab.mr" `
  -Method Post -Body $body -ContentType "application/json" `
  -Headers @{"Authorization" = "Bearer <token>"}
```

## Agent Tokens

Token values are stored in `agent-keys.txt` (gitignored, never committed). The config stores SHA256 hashes:

```yaml
agents:
  - id: team-lead
    token_sha256: "abc123..."  # SHA256 of the bearer token
```

Generate a random token yourself (the PowerShell snippet under "Configuring admin auth", or ExternalGateway.exe → **Agents & tokens**). `go run ./cmd/tools/gen-token -token <token>` only prints the SHA256 of a token you give it, to place in config.

## API Reference

Endpoints answer JSON, except `/help` (plain text) and non-operation errors (plain-text `http.Error`). Operations require `Authorization: Bearer <token>`.

### Public (no auth)

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/healthz` | GET | Service alive check |
| `/help` | GET | Static endpoint list only (names no workspace); with a token it adds the agent's granted workspaces |

### Agent (needs bearer token)

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/whoami` | GET | The agent's `agent_id` and `grants` (each a workspace with its operations) |
| `/help?workspace=<ws>` | GET | Plain-text services, envs, DB keys, tunnels and operations of a granted workspace (403 otherwise, also for unknown workspaces) |
| `/feedback` | POST | Submit feedback (appended as sent, with the agent id, to `feedback.log` in the gateway's working directory; never rotated or pruned). With `feedback.todo_repo` set, `"type":"todo"` is also filed there: as a `draft` todo (P2, size S, bucket `feedback.todo_bucket`, response `{"status":"added","todo":"<ID>"}`) once `todo/_config.yaml` is committed in that repo's HEAD, else appended as `- [ ] <text> (date, via /feedback by <agent>).` to the legacy to-do list file `feedback.todo_path` (default: that file in `todo_repo`) |
| `/capabilities?workspace=<ws>` | GET | Schemas, params and example calls of the operations the agent is granted in `<ws>` only, config checksum, feature status |
| `/v1/workspaces/<ws>/op/<op-id>` | POST, GET | Execute an operation |
| `?dry_run=true` | — | Validate params + grants, skip upstream call |

### Admin (always needs an admin token, except `/admin/`)

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/admin/` | GET | List available admin endpoints (no token) |
| `/admin/secrets` | POST, PUT, DELETE | Set/delete a secret in SYSTEM Credential Manager |
| `/admin/secrets/status?workspace=<ws>` | GET | Every secret the workspace references, with whether it is set (`&check=0` skips the live check) |
| `/admin/reload` | POST | Hot-reload config + ops from disk |
| `/admin/diag` | POST | Test site auth (IMAP/SMTP/HTTP) without exposing passwords |
| `/admin/oauth/consents?workspace=<ws>` | GET | Live, unused Google OAuth consents |
| `/admin/metrics` | GET | Per workspace+op counts and latency since start, process CPU/RSS/goroutines/threads |

### egwctl CLI

```powershell
.\egwctl.exe healthz      -server "http://127.0.0.1:<port>"
.\egwctl.exe whoami       -server "http://127.0.0.1:<port>" -token "<token>"
.\egwctl.exe capabilities -server "http://127.0.0.1:<port>" -token "<token>" -workspace acme
.\egwctl.exe exec         -server "http://127.0.0.1:<port>" -token "<token>" -workspace acme -op gitlab.mr -params '{"env":"prod","project_id":"acmeco/core","mr_iid":1}'
```

The command comes first, then the flags. Always pass `-server`: its default is `https://127.0.0.1:8443`, and the
gateway serves plain HTTP.

## File Structure

```
external_gateway/
├── cmd/
│   ├── egw/              # Gateway service binary
│   ├── egw-admin/        # Operator CLI for secrets management
│   ├── egw-desktop/      # ExternalGateway.exe: tray app + local UI
│   ├── egwctl/           # Agent CLI client
│   └── tools/            # gen-token, gotest2junit (test entrypoint), leakcheck (identifier scan),
│                         # debug tools (bb-debug, jira-debug, pg-debug, acme-check)
├── internal/
│   ├── server/           # HTTP routing, auth, op execution, admin API; also the mcp, jira-worklog,
│   │                     # jira-move and outlook-calendar executors
│   ├── config/           # YAML config loading + validation
│   ├── policy/           # Operation registry, param validation, constraints
│   ├── secrets/          # Secret stores (Credential Manager, pass, KeePass) + taint registry
│   ├── admintoken/       # Machine admin token file (Administrators and SYSTEM only)
│   ├── audit/            # Append-only JSONL audit logger + retention
│   ├── svclog/           # Size-rotated service log file
│   ├── metrics/          # /admin/metrics counters and latency histograms
│   ├── redact/           # ResponseShaper (allow_fields)
│   ├── tokencheck/       # Live credential checks (GitLab, GitHub, ...)
│   ├── teleportlogin/    # tsh login window helper
│   ├── workcal/          # Polish working-day calendar for worklog reports
│   └── connectors/
│       ├── httprest/     # Generic HTTP (Jira, GitLab, Kibana, etc.)
│       ├── postgres/     # SQL with safety guards: read-only queries, guarded postgres.exec
│       ├── localservice/ # Tunnel checks (WireGuard, GlobalProtect, TCP)
│       ├── email/        # IMAP read + SMTP send
│       ├── formsession/  # Form-based login + session cache for form-session ops (CodiMD)
│       ├── sessioncache/ # Shared in-memory session cache
│       ├── teleport/     # tsh status, login, app tunnels
│       ├── uonet/        # UONET+ e-diary, read-only
│       └── connector.go  # HTTP transport interface + request/response types
├── deploy/
│   ├── update.ps1        # Quick deploy (build + config check + copy + restart)
│   ├── deploylib.ps1     # Helpers of update.ps1
│   ├── provision.ps1     # One-click full provisioning
│   ├── setup.ps1         # Older single-service setup (service `external_gateway`)
│   ├── set-gitlab-token.ps1
│   └── workspaces.ps1    # Workspace discovery module
├── config.example/       # Template configs + operation catalogs
│   ├── config.globex.yaml
│   ├── config.yaml
│   ├── operations.globex.yaml
│   ├── operations.yaml
│   ├── roles.yaml        # Reference only: no code loads it (roles live in config.<x>.yaml)
│   └── tunnels.yaml      # Reference only: no code loads it (tunnels live in config.<x>.yaml)
├── docs/                 # Per-service guides; design/, review/, archive/ are point-in-time records
├── .ai/                  # Agent and developer guides (INDEX.md lists them)
├── agent-keys.txt        # Generated agent tokens (gitignored)
├── SECURITY.md           # Security policy
├── AGENTS.md             # Agent guide for the project (CLAUDE.md imports it)
└── tools/
    └── slack-provision/  # Slack session token provisioning tool
```

## Architecture

```
Agent ──Bearer token──> AuthN ──> Policy (grants) ──> Operation Registry
                                                           │
                     ┌─────────────────────────────────────┤
                     ▼                                     ▼
               Parameter validation              Connector dispatch
               Constraint checks                 (http-rest | form-session | postgres |
               Tunnel access check               local-service | mcp | email |
                                                 jira-worklog | jira-move | uonet |
                                                 outlook-calendar | teleport)
                     │                                     │
                     ▼                                     ▼
               Secret Resolution ──> Cross-tenant ──> Upstream Execution
                     │                check                   │
                     ▼                                        ▼
               Taint Registry                          Response Shaper
                                                              │
                                                              ▼
                                                        Audit log + Response
```

## Capabilities

| Capability | Status | Details |
|------------|--------|---------|
| Auth & isolation | ✓ | [Admin auth](.ai/SECRETS.md), [agent tokens](#agent-tokens), [cross-tenant](.ai/PITFALLS.md#cross-tenant-isolation-checks-against-workspace-name-not-site-name) |
| Config & hot-reload | ✓ | [SHA256 checksum](#api-reference), [POST /admin/reload](.ai/PITFALLS.md#config-hot-reload-replaces-in-memory-state-atomically) |
| Response shaping | ✓ | [`.ai/OPERATIONS.md`](.ai/OPERATIONS.md) — `allow_fields` with dot-notation + array projection |
| PostgreSQL | ✓ | Read ops: [AST-based validation](.ai/PITFALLS.md#postgresql-sql-guard-parses-to-an-ast) via pgparser, `READ ONLY` transaction, multi-statement + FOR UPDATE detection. One guarded write op, [`postgres.exec`](.ai/OPERATIONS.md#postgresexec) |
| Slack | ✓ | [Session token auth](docs/SLACK.md) — `xoxc` + `xoxd` cookie; [provision tool](docs/SLACK.md#provisioning--rotation-tool) |
| GitLab | ✓ | Bearer PAT; reads need `read_api`, the writes `gitlab.mr_update` / `gitlab.mr_create` / `gitlab.mr_note` / `gitlab.mr_note_update` need `api` (one secret serves both). The example catalogs ship only the read ops `gitlab.mr`, `gitlab.mr_comments` and `gitlab.mr_discussions`; the others are described in [`.ai/OPERATIONS.md`](.ai/OPERATIONS.md) |
| GitHub | ✓ | [Bearer PAT](docs/GITHUB.md), 13 read/write ops, repo scoping via `github_repos` |
| Trello | ✓ | [API key + token](docs/TRELLO.md), [list-scoping policy](docs/TRELLO.md#list-scoping-policy-trello_allowed_lists) |
| Email (IMAP/SMTP) | ✓ | [Gmail app password](docs/GMAIL.md), [whitelist/blacklist policy](docs/GMAIL.md#email-policy-whitelistblacklist) |
| OAuth auto-refresh | ✓ | [Google Docs](docs/GDOCS.md#auto-refresh) + [OneDrive](docs/ONEDRIVE.md#auto-refresh) — refresh on 401, retry once |
| Clockify | ✓ | [API key](docs/CLOCKIFY.md) time tracking — workspace, projects, entries, add, edit |
| Authentik | ✓ | [SSO integration](docs/AUTHENTIK.md) — users, groups, tokens, blueprints (ops not in the example catalogs) |
| Jenkins | ✓ | [CSRF crumb](.ai/PITFALLS.md#jenkins-csrf-crumb-required-for-post-operations) auto-fetched before POST ops |
| Admin diagnostics | ✓ | [POST /admin/diag](#api-reference) — IMAP/SMTP/HTTP auth test, no password exposure |
| MCP | ✓ | Streamable HTTP — `tools/list` + `tools/call` |
| Form-session | ✓ | Login with `user` + `secret_ref` password, session cookie per workspace/site/env, one re-login on 401 or redirect to `/login` ([CONNECTORS](.ai/CONNECTORS.md)) |
| Capabilities examples | ✓ | `/capabilities` returns PowerShell example call per operation |
| Hotmail/Outlook | ✓ | IMAP/SMTP with XOAUTH2 (basic auth is rejected), token auto-refresh — [How To Connect](docs/HOTMAIL.md) |
| Kibana SSO proxy | ✗ | A Kibana behind an SSO proxy does not accept Basic Auth |
| Slack channel allow-list | ✓ | `policy.slack_channels`: an op with a `channel` param is refused (rule `scope`) for a channel not listed, and `slack.file_content` serves only files shared in a listed one; unset = no restriction |

## .ai/ Documentation

Detailed guides live in `.ai/`:

| File | Covers |
|------|--------|
| `AGENTS.md` | Agent conventions — build, deploy, secrets, admin API, service lifecycle, architecture |
| `.ai/INDEX.md` | Doc index — quick reference to all docs |
| `.ai/DEVELOPMENT.md` | Build, deploy, testing, adding operations |
| `.ai/PITFALLS.md` | Known bugs, YAML pitfalls, design gotchas, session caveats |
| `.ai/RULES.md` | Code conventions, security rules, checklists |
| `.ai/SECRETS.md` | Credential Manager deep-dive + admin auth setup |
| `.ai/CONNECTORS.md` | Connector interface, HTTP/PG/Email/MCP/Local-service details |
| `.ai/OPERATIONS.md` | Operation YAML syntax, param types, constraints |
| `.ai/LOCAL.md` | **(gitignored)** Workspace-specific domain knowledge (real URLs/paths) |

Per-service token/auth guides in `docs/`:

| File | Covers |
|------|--------|
| `docs/SLACK.md` | Slack session token provisioning, rotation |
| `docs/CLOCKIFY.md` | Clockify time tracking — all operations with examples |
| `docs/TRELLO.md` | Trello API key + token setup, list-scoping policy |
| `docs/GITHUB.md` | GitHub PAT (classic + fine-grained) |
| `docs/GMAIL.md` | Gmail app password + email whitelist/blacklist policy |
| `docs/GDOCS.md` | Google Docs OAuth + auto-refresh |
| `docs/ONEDRIVE.md` | OneDrive/Microsoft Graph OAuth + auto-refresh |
| `docs/AUTHENTIK.md` | Authentik SSO integration — token setup, operations |
| `docs/HOTMAIL.md` | Hotmail/Outlook.com XOAUTH2 — Entra app, device-code tokens |
| `docs/OUTLOOK_CALENDAR.md` | Outlook.com calendar (Graph) — sign-in, config, three ops |
| `docs/UONET.md` | UONET+ e-diary — site config, read ops |
| `docs/TELEPORT.md` | Teleport tsh logins and app tunnels |
| `docs/WORKLOG.md` | Jira worklogs (Tempo) — reports, writes, activity map |
