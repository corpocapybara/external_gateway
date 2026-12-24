# slack-provision

Provision (or rotate) a **Slack browser/desktop session token** into external_gateway
for any gateway workspace and any signed-in Slack team — no Slack app/bot registration.
Reuses your logged-in Slack desktop session.

## What it does

1. **Discovers** every Slack workspace signed into the desktop app and its `xoxc` token
   (from `%APPDATA%\Slack\Local Storage\leveldb`, via the `slack-extract` Go helper).
2. **Extracts** the shared `xoxd` `d` cookie from `%APPDATA%\Slack\Network\Cookies`
   (AES-256-GCM, decrypted with the DPAPI-protected key in `Local State`).
3. **Stores** both as `secret://<ws>/<prefix>-xoxc` and `secret://<ws>/<prefix>-xoxd`
   in the SYSTEM Credential Manager, via the gateway admin API.
4. Optionally **deploys** (`-Deploy`) the current `egw.exe` + configs, and **verifies**
   (`-Verify`) with `slack.auth_test` + `slack.channels` through the gateway.

The secrets are never put on a command line. The `xoxd` cookie stays in memory. The `xoxc` tokens of every
signed-in team pass through a temp file, `%TEMP%\slackprov_<id>\teams.json` (next to a copy of Slack's LevelDB),
which the script deletes only at the end of a completed provisioning run: `-ListTeams`, `-Diagnose` and a failed
run leave the folder behind, so delete `%TEMP%\slackprov_*` afterwards. `-ListTeams` prints the first 16
characters of each token.

## Prerequisites

- **Go** (builds `slack-extract.exe` on first run) and **Python 3** (reads the Cookies SQLite).
- **Slack fully quit** while extracting the cookie (its DB is exclusively locked while running).
- **Admin token** to store the secrets: run elevated (`egw-admin` reads the machine token file) or set
  `EGW_ADMIN_TOKEN` first. `-Deploy` always needs an elevated shell (writes `C:\Program Files\...` + restarts
  services).
- The target workspace's config must declare a `slack` site using `slack-session` auth
  (run `-ShowConfig` to print the YAML block).

## Usage

```powershell
# List signed-in Slack workspaces (first 16 characters of each token; -Workspace is declared mandatory)
.\Provision-Slack.ps1 -Workspace acme -ListTeams

# Print the config block to add for a workspace
.\Provision-Slack.ps1 -Workspace acme -ShowConfig

# First-time provisioning: wire Slack into the gateway, deploy, verify (ELEVATED, Slack quit)
.\Provision-Slack.ps1 -Workspace acme -Port <port> -SlackDomain your-slack-subdomain -Deploy -Verify

# Rotate an existing pair when the session expires (Slack quit; no deploy needed)
.\Provision-Slack.ps1 -Workspace globex -Port <port> -SlackDomain your-slack-subdomain

# Switch the connected workspace / refresh just the token (Slack can stay running)
.\Provision-Slack.ps1 -Workspace acme -Port <port> -SlackDomain your-slack-subdomain -TokenOnly -Verify
```

## Parameters

| Param | Purpose |
|-------|---------|
| `-Workspace` | Gateway workspace name (e.g. `globex`, `acme`) — which gateway hosts the secrets |
| `-Port` | Gateway admin API port (default `8443`) |
| `-SlackDomain` | Slack team subdomain (e.g. `your-slack-subdomain`); see `-ListTeams` |
| `-Prefix` | secret-name prefix (default `slack` → `slack-xoxc`, `slack-xoxd`) |
| `-Deploy` | rebuild `egw.exe` + run `deploy\update.ps1` + wait for health (needs elevation) |
| `-Verify` | call `slack.auth_test` + `slack.channels` (token auto-read from `agent-keys.txt`, or `-AgentToken`); the workspace's ops file must define `slack.auth_test`, which `config.example/operations.yaml` does not |
| `-TokenOnly` | swap only the per-workspace `xoxc` token, keeping the shared `xoxd` cookie — no Slack quit |
| `-Diagnose` | don't store — re-extract and call Slack `auth.test` directly; needs Slack quit |
| `-ListTeams` / `-ShowConfig` | inspection helpers; exit without mutating anything |
| `-Rebuild` | force rebuild of `slack-extract.exe` |

## Operational notes

- **Rotation:** `xoxc`/`d` expire; re-run (Slack quit) to refresh. This is the recurring
  cost of the no-app approach.
- **Scope:** when the workspace policy sets `slack_channels`, ops with a `channel` param and
  `slack.file_content` are limited to the listed channel ids; unset, the only scoping is that the session
  sees the channels you're in.
- **ToS:** driving Slack's client auth for automation is discouraged by Slack's ToS;
  keep usage low-rate and prefer read-only.
