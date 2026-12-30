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
consent once in a browser and it keeps the tokens fresh from then on, as long as the Google
project is published; a project left in **Testing** needs a new sign-in every 7 days (see
[Publishing status](#publishing-status-testing-means-a-new-sign-in-every-7-days)).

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
  lists the live, unused consents (`workspace`, `site`, `env`, `consent_url`, `expires_at`). The
  desktop app (`ExternalGateway.exe`) asks it every 30 s, or every 5 s after a link was opened from
  the app (EG0100, EG0131). Sites sharing one access secret share one consent.

**Sign-in prompts in the desktop app:**
- **Sender.** Notifications come from "External Gateway". The app registers this name per data dir
  under `HKCU\Software\Classes\AppUserModelId`. If Windows refuses, they come from Windows PowerShell.
- **Notification.** One per workspace. It names the workspace and the Google site(s). It stays on
  screen until you dismiss or click it. A newer one of the same workspace replaces it. It is removed
  after you sign in through a link opened from the app, unless another link of the workspace is still
  open. If Windows refuses the registration of the click action, the notification has no button,
  closes by itself and says to open External Gateway.
- **Click.** The **Sign in to Google** button and the notification body do the same. Neither holds
  the Google link or a session key. The click uses the app's own link type,
  `externalgateway-<id>:signin?ws=<ws>`, and starts the app if it is not running. The app then asks
  the gateway for the links open at that moment:
  - one link: it opens in the browser;
  - several: the app opens and its banner lists them;
  - none: the app opens with "No Google sign-in is open for <ws>". A link lives 10 minutes, so run
    the program that needs Google again. If the app saw a link end, the message saying so stays
    instead;
  - no answer or another failure: the app shows the reason and the next step.
- **Banner.** It sits above the tabs on every tab, with one line per open link: its end time and a
  button. If a link ends and the app saw no sign-in, a message stays until a new link appears or you
  click **Dismiss**. While the gateway does not answer, a message replaces the lines.
- **Repeat limit (quiet hour).** After one notification for a workspace, the next needs a link that
  the app first sees 1 hour or more after the latest expiry of all links it saw there. This is
  kept in `state.json`. Opening a sign-in from the app (the notification or the banner) counts as
  shown, so no notification follows for it. The **Notifications** tray switch holds notifications
  back. A held-back one does not count as shown. The switch does not hide the banner.
- **Do not disturb** hides every Windows notification. To let External Gateway through, add it once
  to the priority notifications: Settings > System > Notifications > Set priority notifications >
  Add apps > External Gateway.

### Publishing status: Testing means a new sign-in every 7 days

A Google project whose OAuth consent screen has user type **External** and publishing status
**Testing** gets refresh tokens that expire 7 days after the sign-in (Google:
[Refresh token expiration](https://developers.google.com/identity/protocols/oauth2#expiration)).
The gateway then has no usable refresh token, so every week it asks for a new sign-in
(`rule:"oauth_consent"` and the desktop app's sign-in notification above). The same lapse hits a
refresh token from Option 1 below, which you then have to fetch and store again by hand.

To end it:

1. Check the status: Google Cloud console > **Google Auth Platform** > **Audience**
   (https://console.cloud.google.com/auth/audience), field **Publishing status** (older
   consoles: **APIs & Services** > **OAuth consent screen**).
2. If it says **Testing**, click **Publish app** and confirm. The status becomes **In production**.
3. Sign in once more. The token you hold was issued while the project was in Testing and still
   expires on its 7-day date; only a token from a sign-in after publishing lasts.
   - With `client_json_ref` (the recommended setup): publishing alone brings no new consent link.
     The gateway opens one only when the refresh token is missing or refused, so the link comes at
     the old token's lapse (within 7 days). To sign in at once, delete the refresh secret
     (`.\egw-admin.exe -action delete -workspace <ws> -name gdocs-refresh`); a consent link then
     comes at the next refresh, once the current access token (about 1 hour) expires or is refused.
   - With Option 1 (no `client_json_ref`): no consent link ever comes. Do not delete the secret;
     get a new refresh token by Option 1 and store it over `gdocs-refresh`.

Google shows an unverified-app warning at that sign-in, because the app asks for sensitive Docs,
Drive and Sheets scopes and is not verified. You can pass it for your own account (in the warning,
**Advanced**, then the link to continue to your app). An unverified app is capped at 100 new users
over the project's lifetime.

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
   - **Publishing status:** publish the app once setup works (**Publish app**); in **Testing** the
     refresh token expires after 7 days (see
     [Publishing status](#publishing-status-testing-means-a-new-sign-in-every-7-days))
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
| `secret://<ws>/gdocs-refresh` | Google OAuth 2.0 refresh token (long-lived once the project is published; 7 days in Testing) |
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
- **Weekly sign-in in Testing** — while the Google project's publishing status is **Testing**, the
  refresh token itself expires 7 days after the sign-in, so auto-refresh stops and a new sign-in is
  needed every week. Publish the app and sign in once more (see
  [Publishing status](#publishing-status-testing-means-a-new-sign-in-every-7-days)).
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
