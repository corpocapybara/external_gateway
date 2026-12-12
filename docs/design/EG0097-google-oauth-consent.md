# EG0097 design: Google OAuth: consent and token caching from client-secret JSON

## Decisions in brief

- Owner: split; this todo is token acquisition only, Sheets ops are EG0099, the desktop prompt is EG0100 (Not changed).
- Owner: "all done internally": the gateway acquires tokens at op time, no CLI (D4, D5).
- Owner: the op returns the consent URL to the agent (D6); scopes documents, drive.metadata.readonly, spreadsheets for the owner's gdocs site (D8).
- Owner policy: `installed` JSON only (D2); 127.0.0.1 random port (D5); one pending consent per workspace + access secret, memory only, 10 min (D5); state single use (D5); `invalid_grant` re-enters consent (D3).
- Config: `oauth.client_json_ref` + `oauth.scopes`; config client_id/token_url/client_secret_ref override the JSON (D1, D2).
- One resolver `oauthClientCreds` feeds refresh and consent; every ref read and every token write is same-workspace only (D2, D9).
- Refresh logs status and the OAuth `error` code only, never the body (D3).
- A missing or empty access token is refreshed before the upstream call; an empty used token keeps the "already refreshed" shortcut only when the stored token became non-empty meanwhile (D4).
- `invalid_grant`, or a missing refresh token, on a JSON site returns 403 `oauth_consent` on the same call; a pending consent skips the token endpoint (D3, D4, D6).
- Consent is a typed error `*oauthConsentError` mapped to a deny in `executeOp`, like `policy.ConstraintDenied`; audit and logs never carry the URL, state or challenge (D6).
- Callback checks state first, exchanges with PKCE under `oauthRefreshMu`, stores refresh then access token, forgets the cooldown key, closes its own entry by identity (D5).
- Expiry is lazy (swept on the next start or callback) with the store's own `now` (D5); `/admin/reload` drops every pending consent (D7).

## Acceptance

As in todo EG0097 (config, workspace isolation, refresh, missing access token, consent start, consent callback, scope of the flow, docs, e2e).

## Anchors

- `internal/config/config.go` `OAuthRefreshConfig`, `Config.Validate`
- `internal/server/server.go` `refreshOAuthToken`, `executeHttpConnector` (bearer branch, 401 auto-refresh block), `executeOp` (`policy.ConstraintDenied` mapping), `writeDeny`, `handleAdmin` case `"reload"`, `Server`, `New`
- `internal/server/oauth_cooldown.go` `oauthCooldown`, `cooldownKey`
- `internal/secrets/resolver.go` `ResolveWithWorkspaceCheck`
- `internal/server/oauth_refresh_test.go` `apiHarness`, `apiUpstream`; `internal/server/jira_link_precheck_test.go` `auditRecords`
- `docs/GDOCS.md`, `AGENTS.md` "Error responses", `config.example/config.yaml`

## Decisions

**D1 Config.** `OAuthRefreshConfig` gains `ClientJSONRef string \`yaml:"client_json_ref"\`` and `Scopes []string \`yaml:"scopes"\``. `Validate` refuses `client_json_ref` without `refresh_secret_ref`, or with no non-empty scope. Validate cannot read secrets, so JSON content is checked at use (D2).

**D2 Client credentials.** New `internal/server/oauth_client.go`: `type oauthClientCreds struct{ClientID, ClientSecret, TokenURL, AuthURL string}` and `func (s *Server) oauthClientCreds(env *config.Environment, workspace string) (oauthClientCreds, error)`. Without `client_json_ref` it returns today's values (config client_id, token_url, client_secret_ref resolved; a resolve failure leaves the secret empty as now). With it: resolve the ref with `secrets.ResolveWithWorkspaceCheck`, parse with a pure `parseClientJSON([]byte) (oauthClientCreds, error)` into `{installed:{client_id,client_secret,auth_uri,token_uri}}`; no `installed` object (web-only included) → "client JSON has no installed object (only Desktop-app clients are supported)"; missing client_id or client_secret → error naming the field; malformed → "client JSON is not valid JSON". Errors never quote the value. Non-empty config `client_id`, `token_url`, `client_secret_ref` (resolved) then override. Rejected: also accepting `web` (owner chose installed only; web clients need registered redirect URIs).

**D3 Refresh.** `refreshOAuthToken` takes client id, secret and token URL from D2; a D2 error fails the refresh (cooldown). The non-200 log keeps the status and the parsed `error` field only. New outcome `refreshConsent`, returned without starting the cooldown on a `client_json_ref` env when the token endpoint answers `error=invalid_grant`, or the refresh token does not resolve (missing or empty, not cross-workspace). Callers (the 401 block and D4) turn it into a consent start (D5) after `refreshOAuthToken` has returned (so `oauthRefreshMu` is released), and return `*oauthConsentError` (D6): the same call answers 403 with the URL. Rejected: answering the upstream 401 and starting consent only on the next call.

**D4 Missing access token.** In `executeHttpConnector`'s bearer branch, when `op.Connector == "http-rest"` and `env.OAuth != nil`: first, if `client_json_ref` is set and a consent is pending for the key, return its `*oauthConsentError` (no token endpoint, no upstream). Then, when the access secret fails to resolve for a reason other than a cross-workspace refusal, or is empty (resolver `checkEmpty` makes empty an error): if the refresh token resolves non-empty, call `refreshOAuthToken(env, workspace, "")`; `refreshRetry` → re-read and send; `refreshConsent` → consent; failed/cooling → error "oauth: no access token and refresh failed" (no upstream call). If the refresh token is missing and `client_json_ref` is set, start consent. Without `client_json_ref` and no refresh token, today's behaviour (no Authorization header). The shortcut (stored token differs from used) stays: with used = "" it fires only when the stored token became non-empty while waiting, i.e. another call refreshed; a still-empty stored token refreshes.

**D5 Consent store.** New `internal/server/oauth_consent.go`: `consentStore{mu sync.Mutex; now func() time.Time; listen func() (net.Listener, error); pending map[string]*pendingConsent}` on `Server.consents`, built in `New` with `time.Now` and `net.Listen("tcp", "127.0.0.1:0")`; nil-safe like `oauthCooldown`; tests replace `now` and `listen`. Key `cooldownKey(workspace, env)` (workspace + access secret ref): envs sharing an access secret share its tokens, so they share one consent. `start` never takes `oauthRefreshMu`. `start(key, creds, env, workspace)` under `mu`: sweep entries older than 10 min; a live entry returns its URL; else `listen` (failure → `*oauthConsentError` with a detail naming it and no URL), make state (32 random bytes, base64url) and PKCE verifier (32 random bytes, base64url; challenge = base64url(sha256)), build `AuthURL?client_id&redirect_uri=http://127.0.0.1:<port>/oauth/callback&response_type=code&scope=<scopes joined by space>&access_type=offline&prompt=consent&state&code_challenge&code_challenge_method=S256`, and serve an `http.Server{ReadHeaderTimeout: 10s}` that owns the listener; only `GET /oauth/callback` is handled (404 otherwise). The entry closes its server once (`sync.Once` → `srv.Close`), whoever closes it (sweep, reload, callback). The entry keeps the env refs and creds it was started with; an exchange already running when a reload lands still writes to those refs (accepted).
Callback order: sweep (an expired entry → 400 page); state compared with `subtle.ConstantTimeCompare`, missing or wrong → 400, entry kept (so a stray local request cannot cancel it); used flag makes a replay 400; then with a valid state: `error=` → cancel; else mark used and, under `s.oauthRefreshMu`, POST `grant_type=authorization_code, code, code_verifier, redirect_uri, client_id, client_secret` to TokenURL (30 s timeout). A non-200 or a body missing access_token or refresh_token stores nothing and cancels. Success: D9-checked writes of refresh_token to `refresh_secret_ref`, then access_token to `secret_ref` (a failed second write leaves a refresh token, which D4 turns into a refresh), `FlushCache`, `oauthCooldown.forget(key)` (new; per-key so other tokens keep their cooldown), page "Signed in to Google. You can close this tab." (no code or state echoed), then cancel. Cancel removes the map entry only if it is still this entry (pointer identity) and closes it after the response (`go` close). Rejected: a timer for expiry (does not follow the injected clock).

**D6 Deny shape.** `type oauthConsentError struct{URL, Detail string}`. `executeOp` maps it with `errors.As` next to `ConstraintDenied` through `deny`'s metrics call and a new `writeDenyFields(..., "oauth_consent", detail, map{"consent_url": URL})` (key omitted when URL is empty); `writeDeny` wraps `writeDenyFields` with no extras. `LogDeny` gets the detail only ("Google sign-in needed: ask the owner to open consent_url in a browser on the gateway machine within 10 minutes"). The consent-start log line carries workspace, site, env and port only.

**D7 Reload.** `handleAdmin` "reload" calls `s.consents.clear()` (closes every entry). A restart loses the in-memory store by construction.

**D8 Docs and example.** `docs/GDOCS.md` gets a "Sign-in from the client JSON (recommended)" section replacing the Playground as first option; `AGENTS.md` "Error responses" adds the `oauth_consent` line; `config.example/config.yaml` gets a gdocs site with `client_json_ref` and the three scopes; the local workspace config (untracked) is set for the e2e.

**D9 Same-workspace writes.** A helper `sameWorkspaceRef(ref, workspace) bool` guards every token write (refresh in D3, callback in D5): a `secret_ref` or `refresh_secret_ref` whose workspace differs from the request workspace is never written (refresh fails / callback answers an error page and stores nothing). Today's refresh writes without this check; it is closed here because D4 and D5 add new write paths.

## Test plan

Shared: tests build on `apiHarness`; a client-JSON variant writes the JSON (token_uri and auth_uri pointing at an httptest server) to the fake store with `client_json_ref` and scopes and no config client_id; "missing" secrets are made with `store.Delete`. Log tests set `h.s.logger = zerolog.New(&buf)` after the harness. Consent tests set `h.s.consents.now` (and, where needed, `listen`) themselves; they parse `redirect_uri`, `state` and `code_challenge` from the 403 body's `consent_url`, and send their own op request so they read `X-Request-ID` for `auditRecords`.

- Config → `internal/config` TestOAuthClientJSONValidate (accepted; missing refresh_secret_ref; empty scopes); `internal/server` TestOAuthClientJSONParse (installed ok, web-only, malformed, missing fields, each config override).
- Workspace isolation → TestOAuthClientJSONCrossWorkspace (foreign client_json_ref refused); TestOAuthCrossWorkspaceSecretNotWritten (foreign secret_ref: no refresh write, no callback write).
- Refresh → TestOAuthClientJSONRefresh (form fields from the JSON; malformed JSON fails with cooldown and no token call); TestOAuthRefreshLogNoSecrets (buffer lacks client_secret, refresh token and body; holds status and `error`); TestOAuthInvalidGrantStartsConsent (same call 403 with URL; no cooldown; refresh secret deleted with a stale access token also gives consent).
- Missing access token → TestOAuthMissingAccessTokenRefreshesFirst (missing; empty; stored-became-non-empty: the test holds `oauthRefreshMu`, starts the call, sets the secret, unlocks, and asserts no token call; upstream never sees an empty bearer).
- Consent start → TestOAuthConsentStart (URL fields; loopback host; audit row deny `oauth_consent`; no `audit_*.log` file contains the URL, state or challenge as raw text; bind failure via injected `listen` gives 403 with detail and no consent_url; a call while pending makes no token call); TestOAuthConsentReusePending (N goroutines under -race, counting `listen` called once, identical URLs); TestOAuthConsentExpiry (advance `now` 10 min: dial to the old port refused, new URL issued); TestOAuthConsentReloadDrops.
- Consent callback → TestOAuthConsentCallback (fake token endpoint asserts grant_type, code, code_verifier whose S256 is the challenge, redirect_uri, client_id, client_secret; both tokens stored; page has no code or state; listener closed, polled briefly; next op succeeds); TestOAuthConsentCallbackLock (test holds `oauthRefreshMu`, fires the callback, asserts no token call yet, unlocks, asserts one); TestOAuthConsentCallbackRejects (per case: wrong and missing state → 400, nothing stored, listener open, next op same URL; replay → 400; error=access_denied with valid state, exchange 400, no refresh_token → nothing stored, listener closed, next op new URL; non-callback path → 404).
- Scope → TestOAuthNoClientJSONNoConsent; then `go run ./cmd/tools/gotest2junit ./internal/server/... ./internal/config/...` and the race test with `-race` if CGO is available (else noted).
- Docs → `grep -c oauth_consent AGENTS.md docs/GDOCS.md`; TestExampleConfigLoads (new: `config.Load` of config.example/config.yaml passes Validate; gdocs site has client_json_ref and the three scopes).
- E2E → steps in the todo, test.kind=e2e.

## Not changed

- Email XOAUTH2 (`email_auth.go`) and outlook-calendar token paths; form-session, basic and api-key auth.
- egw-desktop (EG0100) and Sheets ops (EG0099).
- Sites without `oauth`: unchanged; sites with `oauth` but no `client_json_ref`: only D4's pre-call refresh and D9's write guard are new.
