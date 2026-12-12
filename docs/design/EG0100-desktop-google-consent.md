# EG0100 design: egw-desktop: show pending Google OAuth consent

## Decisions in brief

- Owner (2026-12-12, at the EG0097 split): the consent URL stays in the op's 403, and egw-desktop also shows the pending sign-in (Not changed, D4).
- One todo, one branch: the admin endpoint exists only to feed the desktop prompt; gateway first, then desktop (D1, D3).
- `GET /admin/oauth/consents?workspace=<config key>`: admin token, then method, then workspace check (401, 405, 400); it lists live, unused consents of that workspace only, `[]` when none (D1).
- `pendingConsent` keeps the site and env names; the list takes `c.mu` and sweeps first; `expires_at` is created + `consentTTL` (D2).
- The desktop runs its own 30 s consent poll, independent of `CheckIntervalMin`, gated on a `client_json_ref` env, gateway up and a valid admin token; 404/405/errors hold nothing and add no item (D3).
- Consents live in `app.consents[ws]`, apart from `wsResult`; a change calls `changed()` and `notifyNew()` (D3).
- `consentTodos(ws, rows, now)` builds one `bad` item per unexpired row; `todos()` adds them first in the workspace block, so the severity sort keeps them before the workspace's other `bad` items (D4).
- Key `<ws>/oauth-consent/<site>/<env>/<expires_at>`, `Notify` true: the existing notifier toasts each new consent once (D4).
- Action kind `google-signin` carries ws, site, env, never the URL; `/api/oauth-consent/open` looks the URL up and opens it through `openURL` (default `openUnelevated`) (D5).
- GUI: a To-do row with the app's existing styles and a primary "Sign in to Google" button; no new tray entry; mockup `EG0100-mockup.html` (D6).
- The consent URL holds state and a PKCE challenge, not the verifier; it is shown only behind the admin token on loopback and to the owner (D1, D5).

## Acceptance

Restated from the todo (frozen at `designed`):
1. `GET /admin/oauth/consents?workspace=<key>` with a valid admin token returns 200 `{"consents":[...]}` with `workspace`, `site`, `env`, `consent_url`, `expires_at` per live, unused consent of that workspace; expired, used and other workspaces' consents absent; `[]` never `null`; `pendingConsent` stores site and env.
2. Order: 401 (no or wrong admin token), 405 (not GET), 400 (missing or malformed workspace).
3. `GET /admin/` lists the endpoint; AGENTS.md "Admin API" and docs/GDOCS.md describe it and the desktop prompt.
4. A 30 s desktop poll, independent of `CheckIntervalMin`, gated on a `client_json_ref` env, gateway up and valid admin token; 404/405/failures add nothing; a change calls `changed()` and `notifyNew()`; `parseConsents` and the gate are unit-tested.
5. `consentTodos(ws, rows, now)`: severity `bad`, title `Sign in to Google: <site>/<env>`, detail with the expiry, action `google-signin` with ws/site/env and no URL, listed before the workspace's other items; expired rows give none.
6. Key `<ws>/oauth-consent/<site>/<env>/<expires_at>`, `Notify` true.
7. `/api/oauth-consent/open {ws, site, env}` opens the held URL through `openURL` (default `openUnelevated`); unknown workspace, site or env: error, nothing opened.
8. Run-app check (`test.kind=e2e`, runner, steps).

## Anchors

- `internal/server/oauth_consent.go`: `pendingConsent`, `consentStore`, `consentStore.sweepLocked`, `Server.startConsent`, `consentTTL`.
- `internal/server/server.go`: `Server.handleAdmin` (its index string and `switch parts[0]`), `Server.authenticateAdmin`, `secretIDRe`.
- `internal/server/admin_hardening_test.go`: `adminServer`, `adminDo`, `NewAdminTestServer`.
- `cmd/egw-desktop/checker.go`: `todo`, `todoAction`, `app.todos`, `app.notifyNew`, `app.checkLoop`.
- `cmd/egw-desktop/gateway.go`: `app.gateway`, `app.info`, `app.effectiveConfig`, `workspaceKey`, `workspaceInfo`.
- `cmd/egw-desktop/main.go`: `app` struct, `main` (where `checkLoop` is started).
- `cmd/egw-desktop/server.go`: `app.serve` (the `api` route map), `decode`.
- `cmd/egw-desktop/win.go`: `openUnelevated`.
- `cmd/egw-desktop/ui.html`: `actionLabel`, `renderTodo`, `doTodo`.
- `internal/config/config.go`: `OAuthRefreshConfig.ClientJSONRef` (the `oauth.client_json_ref` field).
- `AGENTS.md` "Admin API"; `docs/GDOCS.md` consent section.

## Decisions

**D1. Admin endpoint.** New case `"oauth"` in `handleAdmin` for the path `oauth/consents` (any other `oauth/...` path falls through to the existing "unknown admin endpoint" 404). Order: `authenticateAdmin` false → 401 `unauthorized`; method not GET → 405; `workspace` empty or not `secretIDRe` → 400. Response `{"consents":[{"workspace","site","env","consent_url","expires_at"}]}`, `expires_at` = `created.Add(consentTTL).UTC().Format(time.RFC3339)`, sorted by site then env, `Cache-Control: no-store`. The list is made with `make([]…, 0)` so it encodes as `[]`. `workspace` is the config workspace key, the same string `startConsent` gets from the op URL. Listing the URL is not a new exposure: it carries `state` and the PKCE challenge, never the verifier, and the admin token already allows setting every secret. The index string gains `GET /admin/oauth/consents?workspace=`. Nothing is written to the audit log (admin endpoints are not audited today).

**D2. Store.** `pendingConsent` gains `site`, `env string`, set in `startConsent` from its `site`, `envName` args. New `func (c *consentStore) list(workspace string) []consentInfo` (nil-safe): lock `c.mu`, `sweepLocked()`, collect entries with `p.workspace == workspace && !p.used`. `used` is skipped because the state is single use: a link whose exchange is running cannot be used again. One entry exists per workspace + access secret ref (`cooldownKey`), and a second env sharing that ref gets the existing entry back, so such envs show one row labelled with the env that started it (accepted: the owner's Google sites gdocs, gdrive and gsheets share one access secret, so one consent signs all three in, and the row names the site whose call started it). No change to how consents start, expire, or are exchanged.

**D3. Desktop poll.** `const consentPollInterval = 30 * time.Second`; `func (a *app) consentLoop()` started next to `checkLoop` in `main` with the same 15 s start delay, then `pollConsents()` every interval, independent of `settings.CheckIntervalMin`. `pollConsents` runs over `workspaceNames()`: `info(ws)` gives `workspaceInfo` and config; `consentGate(cfg, key, in) bool` (pure) is true when some site env in `cfg.Workspaces[key]` has `OAuth != nil && OAuth.ClientJSONRef != ""`, `in.GatewayUp` and `in.AdminTokenOK`. Gate false → hold nil. Gate true → `a.gateway(ws, "GET", "/admin/oauth/consents?workspace="+key, nil)` and `parseConsents(status, body) []consentRow` (pure): 200 with valid JSON → rows; 404, 405, any other status, or bad JSON → nil (an older gateway answers 404 "unknown admin endpoint"; a failed call is also nil). No `wsResult.Problem` is set, so no extra item. Held lists live in `a.consents map[string][]consentRow` under `a.mu`; when a workspace's list differs from the held one (compare site, env, expires_at, url), store it, then call `a.changed()` and `a.notifyNew()` once per poll. The poll is skipped while another `pollConsents` is running (a bool under `a.mu`), so a slow gateway never stacks calls. `consentRow` has the five JSON fields, `expires_at` parsed as `time.Time`.

**D4. To-do items and notification.** `consentTodos(ws string, rows []consentRow, now time.Time) []todo` (pure): for each row with `ExpiresAt.After(now)`, a todo `{Key: ws+"/oauth-consent/"+site+"/"+env+"/"+expiresAt RFC 3339, WS: ws, Severity: "bad", Notify: true, Title: "Sign in to Google: "+site+"/"+env, Detail: "An agent's operation is waiting for your Google sign-in. Open the link in a browser on this machine before HH:MM (N min left); after that the agent's next call makes a new one.", Action: todoAction{Kind: "google-signin", WS: ws, Site: site, Env: env}}`, in row order. `todoAction` gains `Site`, `Env` (`omitempty`). `todos()` copies `a.consents` in its existing `a.mu` snapshot at the top (next to `a.results`) and adds each workspace's consent items as the first statement of its loop body, before the `r == nil` skip, so they show even before the first full check stored a result; the closing `sort.SliceStable` by severity rank then keeps them first among the workspace's `bad` items. The existing `notifyNew` dedups by key and rebuilds `a.notified` from the current list, so a new consent toasts once (only when Notifications is on), a renewed one (new `expires_at`) toasts again, and a vanished one is forgotten. The toast title reads `<ws>: Sign in to Google: <site>/<env>`. Expired rows drop out at the next `todos()` call even before the next poll (UI refreshes the overview every 5 s).

**D5. Opening the URL.** `openUnelevated` returns the `exec.Cmd.Start` error (its existing callers ignore it); `var openURL func(string) error = openUnelevated` (test seam), and a start failure is returned to the page. `func (a *app) openConsent(ws, site, env string) error`: under `a.mu`, find the held row with that site and env in `a.consents[ws]`; none → error `no pending Google sign-in for <ws> <site>/<env>` and nothing opened; found → `openURL(row.ConsentURL)` outside the lock. Route `/api/oauth-consent/open` (POST body `{ws, site, env}` through `decode`, behind the existing `X-Session` check) calls it and returns `ok()`. The page never sends a URL, so a forged request can only open a URL the gateway itself listed. `openUnelevated` asks Explorer to open it, so the browser does not inherit the app's elevation; the gateway's loopback callback is on the same machine.

**D6. GUI.** Mockup: [EG0100-mockup.html](EG0100-mockup.html). `ui.html`: `actionLabel['google-signin'] = 'Sign in to Google'`; `doTodo` case `google-signin`: `await api('/api/oauth-consent/open', {ws, site, env})`, toast "Opened Google sign-in in your browser" on success, error toast on failure (with `busy(btn)`). The row uses the existing `.todo` markup, `Problem` badge and primary button; no new CSS, no tray change (the tray icon count and colour already follow `worstSeverity`).

## Test plan

1. `TestAdminOAuthConsents` (`internal/server/oauth_consent_admin_test.go`): `adminServer`, then replace its `fakeStore` with a `credStore` (`secrets.SetStore`, `secrets.GetResolver().FlushCache()`) holding a client JSON (`clientJSON(url)`) per workspace, as `oauth_consent_test.go` does; set `s.consents = newConsentStore()` with a fixed `now` and a `listen` that returns a real `net.Listen("tcp", "127.0.0.1:0")` listener (closed in cleanup, with `s.consents.clear()`); build `*config.Environment` values by hand with in-workspace `SecretRef` / `OAuth.RefreshSecretRef` and `OAuth.ClientJSONRef`, distinct `SecretRef` per env so their `cooldownKey`s differ; seed through `startConsent` for workspace `w` (two envs) and `other`; mark one `used` (under `s.consents.mu`); start one entry at an earlier `now` so a later `now` puts it past `consentTTL`; assert 200 body entries (fields, RFC 3339 expiry = created + 10 min, sort order), absences, and `"consents":[]` for an empty workspace.
2. Same test, raw `httptest.NewRequest`: no token 401, wrong token 401, POST with token 405, missing and `a/b` workspace 400.
3. Same test: `GET /admin/` body contains `/admin/oauth/consents`; docs: `git grep -n "admin/oauth/consents" -- AGENTS.md docs/GDOCS.md` prints a line from each.
4. `TestConsentParse` and `TestConsentGate` (`cmd/egw-desktop/consent_test.go`, `//go:build windows`): `parseConsents` for 200, 404, 405, 500, bad JSON; `consentGate` with and without a `client_json_ref` env, gateway down, admin token invalid. Cadence: run-app check only.
5. `TestConsentTodos`: two rows plus an expired one; assert count, title, severity, action (kind, ws, site, env), detail names the expiry. Plus `TestConsentTodosFirstInWorkspace`: `todos()` with `a.results` holding a `bad` service item and `a.consents` one row, over a scratch build dir with one `config.w.yaml` (`&app{buildDir: tmp, installDir: tmp2, ...}`; `results["w"].Info` has `ServiceInstalled: true, ServiceState: "stopped"`), asserts the consent item comes first; and with no `results["w"]` at all the consent item still appears.
6. `TestConsentTodos` also checks the key format, `Notify` true, and that a later `expires_at` gives a different key.
7. `TestConsentOpen`: stub `openURL`; held triple opens its URL; unknown site, unknown env and unknown workspace each return an error and open nothing; a stub returning an error makes `openConsent` return it.
8. Run-app check, all scratch, no UAC and nothing of the owner's touched: a scratch folder `%TEMP%\egw0100` holds `build\config.egwtest.yaml` (workspace `egwtest`, a free scratch port in `server.port`, an `admin_token_sha256`, one agent with a grant for `gdocs.<a read op>`, site `gdocs` env `prod` with `oauth.client_json_ref: secret://egwtest/gclient`, `secret_ref: secret://egwtest/gdocs`, `refresh_secret_ref: secret://egwtest/gdocs-refresh`), `build\operations.egwtest.yaml` (that op copied from the gdocs ops), `build\agent-keys.txt` with the `[EGWTEST Admin]` token, and an empty `install` dir. A non-service egw uses the user's Credential Manager (`secrets.WinCredStore`, target `egw/egwtest/<name>`): store a fake `installed` client JSON as `egw/egwtest/gclient` (through the scratch gateway once it runs: `egw-admin.exe -workspace egwtest -name gclient -value <json> -admin http://127.0.0.1:<port>/admin -token <scratch admin token>`, never cmdkey, which stores UTF-16), no access or refresh token. Run `egw.exe -config <build>\config.egwtest.yaml -ops <build>\operations.egwtest.yaml -port <port>` built from the branch in the background, keeping its pid; call the op with the agent token and get 403 `oauth_consent`; start `ExternalGateway-test.exe --build-dir <build> --install-dir <install> --data-dir <scratch data> --tray` built from the branch; open its UI (`instance.json` port and session) in the built-in browser, see the row within about 30 s, click the button and check a browser opened the `accounts.google.com` URL with the `127.0.0.1` redirect (computer-use screenshot); the Google login is not completed. Afterwards stop both by pid, delete `egw/egwtest/*` credentials and the scratch folder. Recorded as `test.kind=e2e` with runner and steps.

## Not changed

- Consent start, expiry, exchange and reload behaviour (EG0097).
- The op's 403 `oauth_consent` response and its `consent_url`.
- `wsResult`, `fetchStatus` and the 30 min background check.
- Other OAuth providers (Microsoft device-code flows); the tray menu.
