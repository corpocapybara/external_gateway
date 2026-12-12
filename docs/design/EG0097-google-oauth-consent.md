# EG0097 design: Google OAuth: consent and token caching from client-secret JSON

## Decisions in brief

- Owner: split; this todo is token acquisition only, Sheets ops are EG0099, the desktop prompt is EG0100 (Not changed).
- Owner: "all done internally": the gateway acquires tokens at op time, no CLI (D4, D5).
- Owner: the op returns the consent URL to the agent (D6); scopes documents, drive.metadata.readonly, spreadsheets for the owner's gdocs site (D8).
- Owner policy: `installed` JSON only (D2); 127.0.0.1 random port (D5); one pending consent per workspace + site env, memory only, 10 min (D5); state single use (D5); `invalid_grant` re-enters consent (D3).
- Config: `oauth.client_json_ref` + `oauth.scopes`; config client_id/token_url/client_secret_ref override the JSON (D1, D2).
- One resolver `oauthClientCreds` feeds both refresh and consent; refs go through `ResolveWithWorkspaceCheck` (D2).
- Refresh logs status and the OAuth `error` code only, never the body (D3).
- A missing or empty access token is refreshed before the upstream call; an empty used token keeps the "already refreshed" shortcut only when the stored token became non-empty meanwhile (D4).
- `invalid_grant` on a JSON site returns 403 `oauth_consent` on the same call (D3, D6).
- Consent is a typed error `*oauthConsentError` mapped to a deny in `executeOp`, like `policy.ConstraintDenied`; audit and logs never carry the URL, state or challenge (D6).
- Callback exchanges with PKCE under `oauthRefreshMu`, stores both tokens, forgets the cooldown key, closes the listener (D5).
- Expiry is lazy (swept on the next start or callback) with the store's own `now` (D5); `/admin/reload` drops every pending consent (D7).

## Acceptance

As in todo EG0097 (config, workspace isolation, refresh, missing access token, consent start, consent callback, scope of the flow, docs, e2e).

## Anchors

- `internal/config/config.go` `OAuthRefreshConfig`, `Config.Validate`
- `internal/server/server.go` `refreshOAuthToken`, `executeHttpConnector` (bearer branch, 401 auto-refresh block), `executeOp` (`policy.ConstraintDenied` mapping), `writeDeny`, `handleAdmin` case `"reload"`, `Server`, `New`
- `internal/server/oauth_cooldown.go` `oauthCooldown`, `cooldownKey`
- `internal/server/oauth_refresh_test.go` `apiHarness`, `apiUpstream`
- `docs/GDOCS.md`, `AGENTS.md` "Error responses", `config.example/config.yaml`

## Decisions

**D1 Config.** `OAuthRefreshConfig` gains `ClientJSONRef string \`yaml:"client_json_ref"\`` and `Scopes []string \`yaml:"scopes"\``. `Validate` refuses `client_json_ref` without `refresh_secret_ref`, or with no non-empty scope. Validate cannot read secrets, so JSON content is checked at use (D2).

**D2 Client credentials.** New `internal/server/oauth_client.go`: `type oauthClientCreds struct{ClientID, ClientSecret, TokenURL, AuthURL string}` and `func (s *Server) oauthClientCreds(env *config.Environment, workspace string) (oauthClientCreds, error)`. Without `client_json_ref` it returns today's values (config client_id, token_url, client_secret_ref resolved, a resolve failure leaving the secret empty as now). With it: resolve the ref with `secrets.ResolveWithWorkspaceCheck`, `json.Unmarshal` into `{installed:{client_id,client_secret,auth_uri,token_uri}}`; no `installed` object (web-only included) → error "client JSON has no installed object (only Desktop-app clients are supported)"; missing client_id or client_secret → error naming the field; malformed → error "client JSON is not valid JSON". Errors never quote the value. Then non-empty config `client_id`, `token_url`, `client_secret_ref` (resolved) override. Rejected: also accepting `web` (owner chose installed only; web clients need registered redirect URIs).

**D3 Refresh.** `refreshOAuthToken` takes its client id, secret and token URL from D2; a D2 error fails the refresh (cooldown). The non-200 log keeps the status and the parsed `error` field only. New outcome `refreshConsent`: a 400/401 answer with `error=invalid_grant` on a `client_json_ref` env returns it without starting the cooldown. Callers: the 401 block and D4 turn `refreshConsent` into a consent start (D5) and return `*oauthConsentError` (D6), so the same call answers 403 with the URL. Rejected: answering the upstream 401 and starting consent only on the next call (one wasted round for the agent).

**D4 Missing access token.** In `executeHttpConnector`'s bearer branch, when `op.Connector == "http-rest"`, `env.OAuth != nil` and the access secret fails to resolve or is empty (resolver `checkEmpty` makes empty an error): if the refresh token resolves non-empty, call `refreshOAuthToken(env, workspace, "")`; on `refreshRetry` re-read the secret and send it; on `refreshConsent` start consent; on failed/cooling return the error "oauth: no access token and refresh failed" (no upstream call). If the refresh token is missing and `client_json_ref` is set, start consent. Without `client_json_ref` and no refresh token, today's behaviour (no Authorization header). The existing shortcut (stored token differs from used) stays: with used = "" it fires only when the stored token became non-empty while waiting, i.e. another call refreshed, which is the right result; a still-empty stored token goes on to refresh.

**D5 Consent store.** New `internal/server/oauth_consent.go`: `consentStore{mu sync.Mutex; now func() time.Time; pending map[string]*pendingConsent; listen func() (net.Listener, error)}` on `Server.consents`, built in `New` with `time.Now` and `net.Listen("tcp", "127.0.0.1:0")`; nil-safe like `oauthCooldown`. Key `cooldownKey(workspace, env)`. `start(key, creds, env, workspace)`: sweep entries older than 10 min (close listener, delete); a live entry returns its URL; else bind (failure → `*oauthConsentError` with detail naming it and no URL), make state (32 random bytes, base64url) and PKCE verifier (32 random bytes, base64url; challenge = base64url(sha256)), build `AuthURL?client_id&redirect_uri=http://127.0.0.1:<port>/oauth/callback&response_type=code&scope=<scopes joined by space>&access_type=offline&prompt=consent&state&code_challenge&code_challenge_method=S256`, serve an `http.Server` on the listener with one handler. All under `mu`, so concurrent calls share one entry. Callback: sweep (expired → 400 page, closed); `error=` → cancel; state compared with `subtle.ConstantTimeCompare`, missing or wrong → 400, entry kept; used flag makes a replay 400. A valid state marks used, then under `s.oauthRefreshMu` POSTs `grant_type=authorization_code, code, code_verifier, redirect_uri, client_id, client_secret` to TokenURL (30 s timeout); a non-200 or a body missing access_token or refresh_token stores nothing and cancels; success sets `secret_ref` and `refresh_secret_ref` via the resolver, `FlushCache`, `oauthCooldown.forget(key)` (new method), answers "Signed in to Google. You can close this tab." and cancels the entry (listener closed after the response via `go srv.Shutdown`). Rejected: a timer for expiry (does not follow the injected clock).

**D6 Deny shape.** `type oauthConsentError struct{URL, Detail string}`. `executeOp` maps it with `errors.As` next to `ConstraintDenied`: `s.metrics.Denied` and `writeDenyFields(..., "oauth_consent", detail, map{"consent_url": URL})` (omitted when URL is empty). `writeDeny` becomes a wrapper of `writeDenyFields` with no extras. `LogDeny` gets the detail only ("Google sign-in needed: ask the owner to open consent_url in a browser on the gateway machine within 10 minutes"). The consent-start log line carries workspace, site, env and port only.

**D7 Reload.** `handleAdmin` "reload" calls `s.consents.clear()` (closes every listener). A restart loses the in-memory store by construction.

**D8 Docs and example.** `docs/GDOCS.md` gets a "Sign-in from the client JSON (recommended)" section replacing the Playground as first option; `AGENTS.md` "Error responses" adds the `oauth_consent` line; `config.example/config.yaml` gets a gdocs site with `client_json_ref` and the three scopes; the local workspace config (untracked) is set for the e2e.

## Test plan

- Config → `internal/config` TestOAuthClientJSONValidate; `internal/server` TestOAuthClientJSONParse.
- Workspace isolation → TestOAuthClientJSONCrossWorkspace.
- Refresh → TestOAuthClientJSONRefresh, TestOAuthRefreshLogNoSecrets, TestOAuthInvalidGrantStartsConsent (same call returns 403 with URL; no cooldown).
- Missing access token → TestOAuthMissingAccessTokenRefreshesFirst (missing; empty; stored-became-non-empty case makes no token-endpoint call; upstream never sees an empty bearer).
- Consent start → TestOAuthConsentStart, TestOAuthConsentReusePending (-race), TestOAuthConsentExpiry, TestOAuthConsentReloadDrops.
- Consent callback → TestOAuthConsentCallback, TestOAuthConsentCallbackRejects.
- Scope → TestOAuthNoClientJSONNoConsent; then `go run ./cmd/tools/gotest2junit ./internal/server/... ./internal/config/...`.
- Docs → `grep -c oauth_consent AGENTS.md docs/GDOCS.md`; TestExampleConfigLoads (new if none loads config.example/config.yaml).
- E2E → steps in the todo, test.kind=e2e.

## Not changed

- Email XOAUTH2 (`email_auth.go`) and outlook-calendar token paths; form-session, basic and api-key auth.
- egw-desktop (EG0100) and Sheets ops (EG0099).
- Sites without `oauth`: unchanged; sites with `oauth` but no `client_json_ref`: only D4's pre-call refresh is new.
