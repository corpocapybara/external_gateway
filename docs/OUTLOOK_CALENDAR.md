# Outlook.com calendar (Microsoft Graph)

Personal Microsoft account calendars (`@hotmail.com`, `@outlook.com`, `@live.com`) through the gateway's
`outlook-calendar` connector (EG0094, design `docs/design/EG0094-outlook-calendar.md`). Agents call
`outlook.calendars`, `outlook.event_create` and `outlook.event_delete`; the gateway holds the OAuth tokens in the
SYSTEM Credential Manager and refreshes the access token itself.

## App registration

Reuse the personal-account, public-client app registration made for Hotmail (`docs/HOTMAIL.md`, "Register the
app": supported account types **Personal Microsoft accounts only**, **Allow public client flows: Yes**, no client
secret). Nothing is added under API permissions: the Graph scope `Calendars.ReadWrite` is requested by the
sign-in below and consented on that screen.

## Get the tokens (device code)

Run on the gateway machine with the gateway running. You sign in in a browser; the script stores the access token
and the refresh token through `/admin/secrets` without printing them.

```powershell
$clientId  = "<application-client-id>"
$workspace = "<ws>"                                        # the workspace whose config has the outlook site
$admin     = "http://127.0.0.1:<port>/admin/secrets"       # your workspace's port
$adminTok  = "<admin token>"
$authority = "https://login.microsoftonline.com/consumers/oauth2/v2.0"
$scope     = "https://graph.microsoft.com/Calendars.ReadWrite offline_access"

$headers = @{ Authorization = "Bearer $adminTok" }
Invoke-RestMethod -Uri "$admin/status?workspace=$workspace&check=0" -Headers $headers | Out-Null

$dc = Invoke-RestMethod -Method Post -Uri "$authority/devicecode" -Body @{ client_id = $clientId; scope = $scope }
Write-Host "Open $($dc.verification_uri) and enter code $($dc.user_code)"
Start-Process $dc.verification_uri

$body = @{ client_id = $clientId; grant_type = "urn:ietf:params:oauth:grant-type:device_code"; device_code = $dc.device_code }
$deadline = (Get-Date).AddSeconds($dc.expires_in)
$tok = $null
while (-not $tok -and (Get-Date) -lt $deadline) {
  Start-Sleep -Seconds $dc.interval
  try { $tok = Invoke-RestMethod -Method Post -Uri "$authority/token" -Body $body }
  catch {
    $err = ($_.ErrorDetails.Message | ConvertFrom-Json).error
    if ($err -notin "authorization_pending", "slow_down") { throw "token request failed: $err" }
  }
}
if (-not $tok) { throw "device code expired before sign-in" }

foreach ($pair in @(@("outlook-calendar", $tok.access_token), @("outlook-calendar-refresh", $tok.refresh_token))) {
  $json = @{ workspace = $workspace; name = $pair[0]; value = $pair[1] } | ConvertTo-Json -Compress
  Invoke-RestMethod -Method Post -Uri $admin -Body $json -ContentType "application/json" -Headers $headers | Out-Null
  Write-Host "stored $($pair[0])"
}
Remove-Variable tok, body, dc
```

## Config

The site name is the op prefix (`outlook`), as for every site:

```yaml
      outlook:
        environments:
          prod:
            base_url: https://graph.microsoft.com/v1.0
            auth:
              type: bearer
            secret_ref: secret://<ws>/outlook-calendar
            oauth:
              token_url: https://login.microsoftonline.com/consumers/oauth2/v2.0/token
              client_id: <application-client-id>
              refresh_secret_ref: secret://<ws>/outlook-calendar-refresh
```

| Secret ref | Value |
|------------|-------|
| `secret://<ws>/outlook-calendar` | Access token (stored by the script, rewritten by the gateway on each refresh) |
| `secret://<ws>/outlook-calendar-refresh` | Refresh token (stored by the script, replaced by the rotated one on each refresh) |

On a Graph 401 the gateway refreshes the access token once (shared with http-rest: serialised, refresh cooldown,
rotated refresh token stored) and retries that request once; a second 401 starts the cooldown. The three ops are in
`config.example/operations.yaml`; grant them to a role like any op.

## Operations

The action is the op's `path` (`calendars`, `event_create`, `event_delete`); loading refuses any other.

| Op | Params | Reply |
|----|--------|-------|
| `outlook.calendars` | none | `{"calendars":[{"id","name","isDefaultCalendar","canEdit"}]}` |
| `outlook.event_create` | `calendar_id` or `calendar_name` (exactly one), `key`, `subject`, timed `start` + `end` or all-day `date` (+ `end_date`), `time_zone`, `location`, `body` | `{"created":true\|false,"event":{"id","subject","start","end","isAllDay","webLink"}}` |
| `outlook.event_delete` | `calendar_id` or `calendar_name`, `key` | `{"deleted":true\|false,"count":n}` |

Param rules (in the ops file; the connector rechecks `key`, `calendar_id`, `time_zone`, the time forms and a
non-empty `subject`, while the length limits come from the ops file's `maxlen` and count UTF-8 bytes):
- `key`: `^[A-Za-z0-9._:-]{1,128}$`, required. A stable id from the caller, e.g. the message id the event came from.
- `calendar_id`: `^[A-Za-z0-9_=+-]{1,512}$`; `calendar_name`: exact, case-sensitive, must match exactly one calendar.
- `subject` (required) and `location`: up to 255 characters; `body`: up to 8000, sent as plain text.
- Timed: `start`, `end` as `YYYY-MM-DDTHH:MM[:SS]` wall time in `time_zone`; `end` after `start`.
- All-day: `date` (and optional `end_date`, inclusive) as `YYYY-MM-DD`; sent as midnight to the day after the last day.
- `time_zone`: an IANA name (`Europe/Warsaw`, the default; Windows names with spaces are refused).
- Timed and all-day params together, or neither, are refused before any Graph call.

### Idempotency and delete scope

egw stores `key` on the event in its own single-value extended property
(`String {f844ddb7-fb76-48ce-a530-a450b2ce4221} Name egwKey`). `event_create` first looks the key up in that
calendar: a hit returns `created:false` with the existing event and creates nothing, its `start`/`end` in the call's
`time_zone` (egw sends `Prefer: outlook.timezone`; without it Graph answers in UTC). Lookup and create run under an
in-process lock per workspace, calendar and key, so two concurrent calls with one key create one event. The key is
unique per calendar, compared byte for byte. If the create errors after Graph may have stored the event (5xx, a
dropped connection, an unreadable reply), the error says so: call again with the same key.

`event_delete` deletes only events carrying egw's property with that key in that calendar (all of them, normally
one); it has no event-id param, so it cannot delete events egw did not create. An event already gone counts as
deleted; an unknown key replies `deleted:false, count:0`.

## Example

```powershell
$h = @{ Authorization = "Bearer <agent-token>" }
$base = "http://127.0.0.1:<port>/v1/workspaces/<ws>/op"
Invoke-RestMethod -Uri "$base/outlook.calendars" -Method Post -Body '{}' -ContentType "application/json" -Headers $h
$b = @{ calendar_name = "School"; key = "msg-123"; subject = "Parents' evening"; start = "2027-01-10T17:00"; end = "2027-01-10T18:00" } | ConvertTo-Json -Compress
Invoke-RestMethod -Uri "$base/outlook.event_create" -Method Post -Body $b -ContentType "application/json" -Headers $h
```

## Caveats

- Writes go to the owner's real calendar; audit records keep the params (`key`, calendar, `subject`, `body`) as
  for `hotmail.send`.
- The lock is per egw process; two gateways writing one calendar are not serialised.
- A create can take several Graph calls (calendar list, lookup pages, POST); the response deadline is 2 minutes.
- Graph throttling (429) is returned as an error, not retried.
