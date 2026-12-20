# Google Docs Integration

Google Docs access through the gateway using a **bearer OAuth 2.0 access token** (not a
service account). Agents call allow-listed `gdocs.*` operations; the gateway injects the
token from the SYSTEM Credential Manager.

## Auth model

The `gdocs` site uses `bearer` auth against `https://docs.googleapis.com`. The gateway
sends `Authorization: Bearer <token>` on every request.

The same token must also scope the **Google Drive API** (`https://www.googleapis.com/drive/v3`)
because document listing/search goes through Drive's files endpoint.

Required OAuth scopes:
- `https://www.googleapis.com/auth/documents.readonly` or `documents` (read/write)
- `https://www.googleapis.com/auth/drive.metadata.readonly` or `drive.metadata` (search/list)

## Getting a token

### Recommended: sign-in from the client JSON (gateway-managed, EG0097)

The gateway does the whole OAuth flow itself from your Google client-secret JSON; you
consent once in a browser and it keeps the tokens fresh from then on.

1. In Google Cloud Console create an **OAuth client ID** of type **Desktop app** (only
   `installed` clients are supported; a `web` client JSON is refused) and download its JSON.
2. Store the JSON as one secret:

   ```powershell
   .\egw-admin.exe -workspace <ws> -name gclientsecret -value (Get-Content -Raw client_secret.json)
   ```

3. Configure the site (no `client_id` or `token_url` needed; config values, when set, override the JSON):

   ```yaml
         gdocs:
           environments:
             prod:
               base_url: https://docs.googleapis.com
               auth:
                 type: bearer
               secret_ref: secret://<ws>/gdocs
               oauth:
                 client_json_ref: secret://<ws>/gclientsecret
                 refresh_secret_ref: secret://<ws>/gdocs-refresh
                 scopes:
                   - https://www.googleapis.com/auth/documents
                   - https://www.googleapis.com/auth/drive.metadata.readonly
                   - https://www.googleapis.com/auth/spreadsheets
         # Drive API for gdocs.list / gdocs.search: same tokens, other host.
         gdrive:
           environments:
             prod:
               base_url: https://www.googleapis.com
               auth:
                 type: bearer
               secret_ref: secret://<ws>/gdocs
               oauth:   # copy of the gdocs oauth block above
                 client_json_ref: secret://<ws>/gclientsecret
                 refresh_secret_ref: secret://<ws>/gdocs-refresh
                 scopes:
                   - https://www.googleapis.com/auth/documents
                   - https://www.googleapis.com/auth/drive.metadata.readonly
                   - https://www.googleapis.com/auth/spreadsheets
         # Sheets API for gsheets.get/read/update/append (EG0099): same tokens, sheets host.
         gsheets:
           environments:
             prod:
               base_url: https://sheets.googleapis.com
               auth:
                 type: bearer
               secret_ref: secret://<ws>/gdocs
               oauth:   # copy of the gdocs oauth block above
                 client_json_ref: secret://<ws>/gclientsecret
                 refresh_secret_ref: secret://<ws>/gdocs-refresh
                 scopes:
                   - https://www.googleapis.com/auth/documents
                   - https://www.googleapis.com/auth/drive.metadata.readonly
                   - https://www.googleapis.com/auth/spreadsheets
   ```

   `client_json_ref` needs `refresh_secret_ref` and at least one scope (refused at load otherwise).

**What happens at op time:**
- No access token but a refresh token: the gateway refreshes first and runs the op.
- No refresh token (or Google answers `invalid_grant`, e.g. access revoked): the op answers
  `403 {"error":"denied","rule":"oauth_consent","detail":...,"consent_url":"https://accounts.google.com/..."}`.
  The agent hands `consent_url` to the owner, who opens it **in a browser on the gateway
  machine** and approves. Google redirects to a loopback listener the gateway opened on
  `http://127.0.0.1:<random port>/oauth/callback`; the gateway swaps the code (PKCE) and
  stores the access and refresh tokens. The next op call just works.
- The link lives 10 minutes and works once; repeated calls meanwhile return the same link.
  A gateway restart or `/admin/reload` drops it (the next call makes a new one).
- The consent URL is never written to the audit log or the gateway log.
- The owner also sees it without the agent: `GET /admin/oauth/consents?workspace=<ws>` (admin token)
  lists the live, unused consents (`workspace`, `site`, `env`, `consent_url`, `expires_at`), and the
  desktop app (`ExternalGateway.exe`) polls it every 30 s and shows each as a To-do item "Sign in to
  Google: <site>/<env>" with a Windows notification; its **Sign in to Google** button opens the link
  in the default browser (EG0100). Sites sharing one access secret share one consent and one item.
- The desktop app also shows the item when no agent call is waiting: the same endpoint lists
  `signin_needed` (client-JSON envs with no refresh token stored, or whose refresh token Google
  refused with `invalid_grant`, and no link pending), and the button then asks the gateway for a
  fresh link (`POST /admin/oauth/consents {"workspace","site","env"}`) and opens it. An expired or
  used link is replaced the same way. Missing Google token secrets are not listed as "Secret ... is
  not set" items, since signing in stores them. A running gateway without the endpoint shows a
  "Running gateway cannot show Google sign-ins" item (deploy the new `egw.exe`).

### Option 1: Manual OAuth flow with refresh token

Use the Google OAuth 2.0 Playground with your own client credentials to get both an
access token and a refresh token.

#### 1a. Create OAuth credentials in Google Cloud Console

1. Open https://console.cloud.google.com/apis/credentials
2. Select or create a project
3. Click **Create Credentials** → **OAuth client ID**
4. If not yet configured, go to **OAuth consent screen** and set it up:
   - **User Type:** External
   - **App name:** anything (e.g. "external-gateway")
   - **Scopes:** add `../auth/documents` and `../auth/drive.metadata.readonly`
   - **Test users:** add your Google account
5. Back in **Credentials**, create an **OAuth client ID**:
   - **Application type:** Desktop app
   - Note the **Client ID** and **Client secret** shown in the dialog

#### 1b. Exchange for tokens via OAuth Playground

1. Open https://developers.google.com/oauthplayground
2. Click the gear icon → check **Use your own OAuth credentials**
3. Enter your **Client ID** and **Client secret** from step 1a
4. Under **Select & authorize APIs**, search for:
   - `https://www.googleapis.com/auth/documents` — Docs read/write
   - `https://www.googleapis.com/auth/drive.metadata.readonly` — list/search
5. Click **Authorize APIs**, log in, grant consent
6. Click **Exchange authorization code for tokens**
7. Copy the **Access token**, **Refresh token**

Then store all three:

```powershell
.\egw-admin.exe -workspace <ws> -name gdocs -value "<access-token>"
.\egw-admin.exe -workspace <ws> -name gdocs-refresh -value "<refresh-token>"
.\egw-admin.exe -workspace <ws> -name gdocs-client-secret -value "<client-secret>"
```

### Option 2: gcloud CLI (access token only, no auto-refresh)

```powershell
gcloud auth print-access-token
```

### Option 3: OAuth Playground (quick, no own credentials)

Same as Option 1 but skip step 2 (uses Google's test client). Tokens expire in ~1 hour
and cannot be refreshed without your own client credentials.

## Auto-refresh

The gateway can automatically refresh expired access tokens when you provide OAuth
configuration. On a 401 response from Google, the gateway uses the refresh token to
obtain a new access token, stores it in Credential Manager, and retries the request
once — all transparently to the agent.

A missing or empty access-token secret is refreshed before the call (EG0097). When that
refresh fails (or is in cooldown) the op fails with `oauth: no access token and refresh
failed` instead of calling Google without a bearer.

### Config

```yaml
      gdocs:
        environments:
          prod:
            base_url: https://docs.googleapis.com
            auth:
              type: bearer
            secret_ref: secret://<ws>/gdocs
            oauth:
              token_url: https://oauth2.googleapis.com/token
              client_id: "your-client-id.apps.googleusercontent.com"
              client_secret_ref: secret://<ws>/gdocs-client-secret
              refresh_secret_ref: secret://<ws>/gdocs-refresh
```

### Secrets

| Secret ref | Value |
|------------|-------|
| `secret://<ws>/gdocs` | Google OAuth 2.0 access token (initially, then managed by gateway) |
| `secret://<ws>/gdocs-refresh` | Google OAuth 2.0 refresh token (long-lived) |
| `secret://<ws>/gdocs-client-secret` | Google Cloud OAuth client secret |

```powershell
.\egw-admin.exe -workspace <ws> -name gdocs -value "<initial-access-token>"
.\egw-admin.exe -workspace <ws> -name gdocs-refresh -value "<refresh-token>"
.\egw-admin.exe -workspace <ws> -name gdocs-client-secret -value "<client-secret>"
```

> The gateway automatically overwrites `secret://<ws>/gdocs` with a fresh access token
> on each refresh. The refresh token and client secret are read-only after setup.

## Operations

| Op | Site | Method | Path | Description |
|----|------|--------|------|-------------|
| `gdocs.list` | `gdrive` | GET | `/drive/v3/files` | Recent documents, newest first (`pageSize` 20 default, max 50; `pageToken`) |
| `gdocs.read` | `gdocs` | GET | `/v1/documents/{documentId}` | Full document content + structure |
| `gdocs.search` | `gdrive` | GET | `/drive/v3/files` | Files matching a Drive `q` query (default: all documents; max 100) |
| `gdocs.create` | `gdocs` | POST | `/v1/documents` | Create a blank document with given title |

## Sheets operations (EG0099)

Enable the Google Sheets API in the Cloud project. The `spreadsheets` scope is part of the shared oauth block, so an existing consent covers it (a token granted before that scope was added needs a new consent).

| Op | Site | Method | Path | Description |
|----|------|--------|------|-------------|
| `gsheets.list` | `gdrive` | GET | `/drive/v3/files` | Recent spreadsheets, newest first (`pageSize` 20 default, max 50; `pageToken`) |
| `gsheets.get` | `gsheets` | GET | `/v4/spreadsheets/{spreadsheetId}` | Title and tabs (sheetId, title, index, grid size) |
| `gsheets.read` | `gsheets` | GET | `/v4/spreadsheets/{spreadsheetId}/values/{range}` | Values of an A1 `range` (`majorDimension`, `valueRenderOption`) |
| `gsheets.update` | `gsheets` | PUT | `/v4/spreadsheets/{spreadsheetId}/values/{range}` | Overwrite `range` with `values` (array of rows, max 500; `valueInputOption` RAW default; USER_ENTERED parses formulas such as `=IMPORTDATA(url)`, so opt in only when needed) |
| `gsheets.append` | `gsheets` | POST | `/v4/spreadsheets/{spreadsheetId}/values/{range}:append` | Append `values` rows after the table found in `range` (INSERT_ROWS) |

There is no clear/delete and no batch op: an agent can overwrite or add cells, not remove them.

```powershell
Invoke-RestMethod -Uri "$base/gsheets.read" -Method Post -ContentType "application/json" `
  -Body '{"spreadsheetId":"1abc...","range":"Sheet1!A1:C5"}' -Headers @{"Authorization" = "Bearer $token"}
Invoke-RestMethod -Uri "$base/gsheets.append" -Method Post -ContentType "application/json" `
  -Body '{"spreadsheetId":"1abc...","range":"Sheet1!A1","values":[["a",1,"text"]]}' -Headers @{"Authorization" = "Bearer $token"}
```

## Usage examples

```powershell
$token = "<agent-token>"
$base = "http://127.0.0.1:<port>/v1/workspaces/<ws>/op"

# List recent documents
Invoke-RestMethod -Uri "$base/gdocs.list" -Method Post `
  -Body '{"pageSize":5}' -ContentType "application/json" `
  -Headers @{"Authorization" = "Bearer $token"}

# Read a document
Invoke-RestMethod -Uri "$base/gdocs.read" -Method Post `
  -Body '{"documentId":"1abc123..."}' -ContentType "application/json" `
  -Headers @{"Authorization" = "Bearer $token"}

# Search by name
Invoke-RestMethod -Uri "$base/gdocs.search" -Method Post `
  -Body '{"q":"name contains ''quarterly'' and mimeType=''application/vnd.google-apps.document''","pageSize":10}' `
  -ContentType "application/json" -Headers @{"Authorization" = "Bearer $token"}

# Create a new document
Invoke-RestMethod -Uri "$base/gdocs.create" -Method Post `
  -Body '{"title":"My New Doc"}' -ContentType "application/json" `
  -Headers @{"Authorization" = "Bearer $token"}
```

## Caveats

- **Token expires** — standard Google OAuth tokens last 1 hour. Configure `oauth` on the site environment for automatic refresh (see [Auto-refresh](#auto-refresh)); without it you must re-provision before expiry.
- **Drive vs Docs API** — the Docs API has no list or search; `gdocs.list` and `gdocs.search`
  call Drive `files.list`, which lives on `www.googleapis.com`, so they run on the separate
  `gdrive` site (same `secret_ref` and `oauth` block as `gdocs`, so one token pair and one
  consent serve both). On `docs.googleapis.com` those paths get an HTML 400 page (EG0102).
- **No update support** — `gdocs.update` is not implemented. The Docs API batchUpdate
  requires structured `requests` JSON (insert, delete, replaceAllText), which is complex
  to parameterize through the generic operation template. Add it if your agent can
  construct the request body.
- **Rate limits** — Google APIs have per-project quotas (~60 req/user/s for Docs,
  ~1000 req/100s for Drive). The gateway adds no throttling.
