# Secrets & Credential Manager Guide

## Architecture

Secrets are stored in Windows Credential Manager under `egw/<workspace>/<name>` as generic credentials for the `LocalSystem` account. The gateway (running as `LocalSystem`) resolves them at runtime — agents never see credentials.

Credential Manager is the default store (`secret_store.backend: wincred`, or unset). Two other backends exist (`cmd/egw/main.go` `setup`, `internal/secrets/`):
- `pass`: gpg files `<pass_dir>/egw/<workspace>/<name>.gpg` (default dir `~/.password-store`), decrypted with `gpg --decrypt --batch`.
- `keepass`: entries titled `egw/<workspace>/<name>` in the database `kdbx_path`. Read-only: `/admin/secrets` writes and deletes fail. The database password is the config key `kdbx_secret`, in clear text in the config file.

```
Admin API (POST /admin/secrets)
    │
    ▼
Resolver.Set(workspace, name, value)
    │
    ▼
wincred.NewGenericCredential("egw/acme/gitlab").Write()
    │
    ▼
Windows Credential Manager (SYSTEM store)
```

At request time:
```
GET /v1/workspaces/acme/op/gitlab.projects
    │
    ▼
Site config: secret_ref: secret://acme/gitlab
    │
    ▼
Resolver.Resolve("acme", "gitlab")
    │
    ▼ (checks 30s TTL cache first)
wincred.GetGenericCredential("egw/acme/gitlab")
    │
    ▼
Bearer token injected into upstream request
```

## Setting secrets

### Via ExternalGateway.exe (recommended)

Tray app + UI over the admin API (`cmd/egw-desktop`): per-workspace tabs, stored/last-written state, live validity check
(`internal/tokencheck`, served by `GET /admin/secrets/status?workspace=<ws>[&check=0]`), guided replace with a
pre-save test. Also edits services, capabilities and agent tokens. See README → "Via ExternalGateway.exe".

### Via egw-admin.exe

```powershell
.\egw-admin.exe -workspace acme -name gitlab -value "glpat-xxx"
```

Flags:
- `-workspace` — workspace name (acme or globex)
- `-name` — secret name (gitlab, jira, kibana-prod, etc.)
- `-value` — the secret value (or pipe via stdin)
- `-action` — `set` (default) or `delete`

Workspace and name must match `^[A-Za-z0-9_-]+$`; the admin API refuses anything else (and bodies over 1 MiB).
- `-admin` — admin API address (default: `http://127.0.0.1:8443/admin`)
- `-token` — admin bearer token; default `EGW_ADMIN_TOKEN`, else the Administrators-only machine token file (see below)

**Note**: The default admin address is port 8443 (the egw-admin default). For any other workspace, use `-admin http://127.0.0.1:<port>/admin`.

### Via direct API call

```powershell
$body = @{workspace = "acme"; name = "kibana-prod"; value = "password"} | ConvertTo-Json -Compress
Invoke-RestMethod -Uri "http://127.0.0.1:<port>/admin/secrets" -Method Post -Body $body -ContentType "application/json" `
  -Headers @{Authorization = "Bearer $adminToken"}
```

### Admin API authentication

Every admin API call must include an `Authorization: Bearer <token>` header. The token is accepted when its SHA256 matches the config's `admin_token_sha256`, or when it equals the machine token (below). Create an admin token:

```powershell
# Generate a token and its SHA
$adminToken = [Convert]::ToBase64String([Security.Cryptography.RandomNumberGenerator]::GetBytes(32))
$sha = [Security.Cryptography.SHA256]::Create()
$hash = [BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($adminToken))).Replace("-", "").ToLower()
Write-Host "Token: $adminToken`nSHA256: $hash"

# Then set admin_token_sha256: <hash> in config.<ws>.yaml, deploy, restart
# Use the token for admin calls:
Invoke-RestMethod -Uri "http://127.0.0.1:<port>/admin/secrets" -Method Post `
  -Body $body -ContentType "application/json" `
  -Headers @{"Authorization" = "Bearer $adminToken"}
```

With `egw-admin.exe`, pass the same token via `-token` (it sets the `Authorization: Bearer` header for you):

```powershell
.\egw-admin.exe -workspace acme -name gitlab -value "glpat-xxx" -admin http://127.0.0.1:<port>/admin -token $adminToken
```

### Machine admin token (no setup)

On start the gateway ensures `%ProgramFiles%\external_gateway\admin-token` (`internal/admintoken`; fixed path, no
environment override): a random 64-hex token in a file created with a protected DACL (SYSTEM + Administrators only)
set atomically, written via temp file + rename. The file is trusted only when it and its directory are owned by
SYSTEM, Administrators or TrustedInstaller, it is not a reparse point and its content is well-formed; otherwise
`Read` ignores it and `Ensure` replaces it (or refuses when the directory is untrusted). Never move it to
`%ProgramData%`: normal users can create entries there and plant a token. The admin API accepts it next to
`admin_token_sha256`. `egw-admin` without `-token` uses `EGW_ADMIN_TOKEN`, else this file, so from an elevated shell
it just works; a non-elevated shell gets "cannot read admin token file", and a missing file "no admin token".

With neither `admin_token_sha256` nor the token file, every admin call fails with `401 unauthorized` (fail-closed since
commit `cf41f75`, `authenticateAdmin` in `internal/server/server.go`).

## Deleting secrets

`egw-admin -action delete` sends `DELETE /admin/secrets?workspace=<ws>&name=<name>` (query params, no body),
which removes `egw/<ws>/<name>` from the SYSTEM account's Credential Manager.

```powershell
.\egw-admin.exe -workspace acme -name gitlab -action delete -admin http://127.0.0.1:<port>/admin -token $adminToken
```

## Secret naming convention

```
secret://<workspace>/<name>
```

Where `<name>` matches the config's `secret_ref` suffix:
- `secret://acme/gitlab` → gitlab.com PAT with `read_api`, `read_repository`, `read_registry`
- `secret://acme/jira-prod` → Jira Cloud API token
- `secret://acme/kibana-prod` → Kibana/ES password for user `your-jira-username`
- `secret://acme/pg-dev` → PostgreSQL password for dev environment
- `secret://globex/jira` → Globex Jira API token
- `secret://globex/clockify` → Clockify API key
- `secret://acme/slack-xoxc` → Slack browser session token (`xoxc-…`), per-workspace
- `secret://acme/slack-xoxd` → Slack `d` session cookie (`xoxd-…`), shared across workspaces

Slack secrets are a **pair** (token + cookie) and expire; provision/rotate them with
`tools/slack-provision/Provision-Slack.ps1` rather than by hand. See `docs/SLACK.md`.

## Cache & taint

- **30-second TTL cache**: resolved secrets are cached in memory for 30 seconds
- **Taint registry** (`internal/secrets/resolver.go`): every resolved secret of 5 bytes or more is registered with its trimmed, URL-escaped and JSON-escaped forms. Each occurrence is replaced with `***` in every op reply (`writeRedactedJSON`), in the service log's `body_preview` and in audit `params` strings. It matches exact secret values only: it is not a filter for personal data, and nothing in the gateway is (`redact.Hook`'s pattern list has no caller; only `ResponseShaper` in that package is used).

## Troubleshooting

### Secret resolves but upstream returns auth errors

The secret might be wrong. Delete and re-set. Check the gateway's audit logs for `upstream_status` values (401 = unauthorized, 403 = forbidden).

### "failed to resolve secret" in logs

The credential wasn't found in Credential Manager. Verify:
1. The secret name matches (case-sensitive)
2. The admin API was called on the correct gateway port
3. The gateway service is running

### Checking what's stored

Windows Credential Manager doesn't expose secrets easily. You can verify secret presence indirectly:
```powershell
# Lists every secret the workspace's config references and whether it is set (admin token needed;
# check=0 skips the live validity check)
Invoke-RestMethod -Uri "http://127.0.0.1:<port>/admin/secrets/status?workspace=acme&check=0" `
  -Headers @{Authorization = "Bearer $adminToken"}
```
