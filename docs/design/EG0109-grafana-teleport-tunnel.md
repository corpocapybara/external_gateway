# EG0109 design: Grafana through Teleport: egw-supervised tsh proxy app tunnel and the grafana.es op

## Decisions in brief
- D1 (owner 2026-12-21, "Supervised tunnel"): an http-rest env with `teleport_app: {site, env, app}` and no `base_url` gets its base URL from a tunnel egw runs; config load refuses a `base_url` next to it and a site/env that is not a teleport env with `tsh_path` (§D1).
- D2: new `teleport.Runner.Start(ctx, exe, args) (Proc, error)`, `Proc` = `Done()`, `Kill()`, `Pid()`: tsh as the desktop user, hidden, no inherited handles, in its own kill-on-close job (§D2).
- D3: supervisor `teleport.AppTunnels` (a `Server` field), one tunnel per (proxy, app); `Acquire` returns the base URL and a release func; first use: login valid check, `tsh apps login`, free loopback port, `tsh proxy app --port`, ready when tsh lives, owns the port's listener and `/api/health` is 200; early exit retried on a new port up to 3 times; 15 s readiness limit (§D3).
- D4: lifecycle: single-flight start; stop 2 min after the last release; a tunnel older than 30 min takes no new requests and stops once idle; exit removes it; `Close` on service stop and config reload (§D4).
- D5: `executeHttpConnector` acquires before the request; a 302 to the Teleport launcher stops the tunnel and answers "call teleport.login"; replies never carry the port or tsh output (§D5).
- D6: `grafana.es` uses a new op block `msearch: {index_pattern}`: params `index` + `query` build NDJSON with `json.Marshal` per line, `Content-Type` from the op's `headers`; `index`/`query` stay off the query string (§D6).
- D7: no Grafana token: the env has no `secret_ref`; Teleport's JWT identifies the owner (§D7).
- D8: prod only by config; response size is http-rest's existing limit (§D8).

## Acceptance
Restated from the todo (frozen at `designed`); the todo's acceptance list is authoritative:
1. Supervised tunnel: `teleport_app` env, `Runner.Start`, readiness (health, alive, listener owner), single-flight, retry, idle 2 min, max 30 min, stop on service stop and reload, `teleport.login` hint on invalid login / apps-login failure / 302, no port or tsh output in replies, config refusals.
2. grafana.es: anchored index pattern, NDJSON by marshal, x-ndjson, fixed path, normal limits; prod only.
3. Live: deployed; prod log hits; tsh on 127.0.0.1 only; tunnel gone 2 min after the last call.

## Anchors
- `internal/config/config.go`: `Environment`, `Validate`.
- `internal/connectors/teleport/teleport.go`: `Runner`, `Cluster`, `Service.Status`, `StatusTimeout`; `runner_windows.go`: `desktopRunner.Run`, `desktopRunner.Helper`, `consoleToken`; `runner_other.go`.
- `internal/server/teleport.go`: `teleportClusters`; `internal/server/server.go`: `Server` (field `teleport`), `executeHttpConnector`, `buildBody`; the reload path (`/admin/reload` handler) and service stop in `cmd/egw/main.go`.
- `internal/connectors/httprest/connector.go`: `noRedirect`, the `LimitReader` response cap.
- `internal/policy/registry.go`: `Operation` (`BodyTemplate`, `Headers`), `loadFromFile` load checks.
- Tests style: `internal/connectors/teleport/teleport_test.go` `fakeRunner`; `internal/server/teleport_test.go` `teleportHarness`.

## Decisions
**D1 Config.** `Environment.TeleportApp *TeleportApp` (`yaml:"teleport_app"`), `TeleportApp{Site, Env, App string}`. `Validate` refuses: `teleport_app` with a non-empty `base_url` or `proxy_host`; `Site`/`Env` naming no environment in the same workspace; that environment without `host` or `tsh_path`; `App` empty or outside `^[A-Za-z0-9._-]+$`. An op of a connector other than `http-rest` on a site whose env has `teleport_app` is refused at ops load (the check sits with the existing per-connector checks that see both config and ops; if none sees the config, in `Server` setup next to the dispatch check). Sample in `config.example/config.yaml`: a `grafana` site, env `prod` only.

**D2 Start.** `Start(ctx, exe, args) (Proc, error)`. Windows: the console token and environment as in `Run`; `CreateProcessAsUser`, `CREATE_NO_WINDOW|CREATE_SUSPENDED|CREATE_UNICODE_ENVIRONMENT`, `bInheritHandles=false` (tsh's stdout/stderr are not read: nothing of its output is kept), own job with `KILL_ON_JOB_CLOSE`, assign, resume. `Done()` closes when the process exits (a `WaitForSingleObject` goroutine); `Kill()` terminates the job and closes it (idempotent). ctx bounds only the start. `runner_other.go`: error. Tests stub it.

**D3 Acquire.** `AppTunnels{Runner, Status func(ctx, Cluster) (ClusterStatus, error), Probe func(ctx, port, pid int) error, PickPort func() (int, error), Clock}`; `Acquire(ctx, c Cluster, app string) (base string, release func(), err error)`. A running, not-retiring tunnel: in-flight +1, return. Else, single-flight per key (one starter; the others wait on its result channel or ctx):
1. `Status` for `c`: not valid → `ErrLoginNeeded` ("teleport login for <env> is not valid; call teleport.login with env <env>").
2. `Run(tsh, --proxy=<H:P> apps login <app>)` with `StatusTimeout`; failure → `ErrLoginNeeded`-wrapped error with no tsh output.
3. Up to 3 tries: `PickPort` (listen `127.0.0.1:0`, read, close), `Start(tsh, --proxy=<H:P> proxy app <app> --port <N>)`, then poll `Probe` every 250 ms up to 15 s; `Done()` firing during the wait → next try; the limit → `Kill`, error `tunnel to <app> did not become ready`.
`Probe` (production): the listener owner of `127.0.0.1:<port>` (Windows `GetExtendedTcpTable`, `TCP_TABLE_OWNER_PID_LISTENER`) equals `pid` and no listener on another address holds that port, then `GET http://127.0.0.1:<port>/api/health` (5 s) is 200. Errors carry no port to the agent (D5).

**D4 Lifecycle.** Under one mutex per `AppTunnels`: `inflight`, `idle *Timer`, `born`. `release` (once per acquire) decrements; at 0 it arms `Clock.AfterFunc(2m, stop)`; an acquire disarms it. Age over 30 min: the tunnel is `retiring`: a new acquire starts a fresh one (new key entry) and the old stops when its in-flight reaches 0. `Done()` firing: the entry is removed, its timer stopped; in-flight requests fail with the transport error, mapped in D5. `Close()` kills every tunnel and makes later acquires fail with "gateway shutting down"; reload replaces `AppTunnels` after calling `Close` on the old one (tunnels restart on demand).

**D5 http-rest.** In `executeHttpConnector`, after `resolveEnv`: env with `TeleportApp` → cluster from the named teleport env (shared helper with `teleportClusters`), `base, release, err := s.appTunnels.Acquire(...)`, `defer release()`, `baseURL = base`. A transport error on a tunnel env → "tunnel to <app> closed; retry the op" (tunnel stopped). A 302 whose `Location` host is the teleport proxy host or whose path starts `/web/launch` → stop the tunnel, error "Teleport app session for <app> is not valid; call teleport.login with env <env>". Neither error names the port; tsh output is never read. The upstream URL in the local info log keeps the port (local only).

**D6 msearch.** `Operation.Msearch *MsearchSpec{IndexPattern string}` (`yaml:"msearch"`). Load: only `http-rest` `POST`, needs params `index` (string, required) and `query` (object, required), no `body_template`/`multipart`; pattern of `[A-Za-z0-9._*-]` only. Request: `index` must match the pattern compiled as `^` + (`*` → `[A-Za-z0-9._-]*`, rest quoted) + `$`; any other character (comma, space, CR, LF) refused before the request. Body: `json.Marshal({"index": index})` + `\n` + `json.Marshal(query)` + `\n`. `index` and `query` are skipped when building the query string. The op sets `headers: {Content-Type: application/x-ndjson}` (existing `Operation.Headers` override). Path fixed: `/api/datasources/proxy/uid/elasticsearch-api/_msearch`.

**D7 Auth.** No `secret_ref`, `auth.type` empty: http-rest sends no Authorization header; Teleport adds its JWT; Grafana sees the owner (probe 2026-12-21). Rejected: a Grafana service-account token (not needed; the owner's grants already apply).

**D8 Scope.** The grafana site configures only `prod` (`prod-grafana`). Response cap: http-rest's existing limit and error. EG0110 adds `grafana.query` on the same tunnel; EG0002 (Kibana) could reuse `teleport_app` later.

## Test plan
`go run ./cmd/tools/gotest2junit -race -count=1 ./internal/connectors/teleport/ ./internal/config/ ./internal/policy/ ./internal/server/`
Fakes: `fakeRunner` gains `Start` returning controllable procs (exit, killed flag, pid); a fake clock with manual `AfterFunc`; a stub `Probe` and `PickPort`.
1. Acceptance 1 (`internal/connectors/teleport`): `TestAppTunnelStartReuseIdleStop` (one start for two ops; stop after the idle timer fires; next op starts again), `TestAppTunnelSingleFlight` (N concurrent acquires → one apps login, one start), `TestAppTunnelInFlightDefersIdle`, `TestAppTunnelMaxLifetime` (retiring tunnel: new acquire starts another, old stops when released), `TestAppTunnelRetryOnEarlyExit` (exit during readiness → new port; 3 exits → error), `TestAppTunnelExitMidRequest` (proc exits while acquired → entry gone, next acquire restarts), `TestAppTunnelNeedsValidLogin` (no Run, no Start), `TestAppTunnelAppsLoginFails` (no Start; error text has no tsh output), `TestAppTunnelPortWaitTimeout` (killed, error), `TestAppTunnelCloseKillsAll`; `internal/server` `TestGrafanaTunnelExpiredSession` (stub upstream 302 to `/web/launch` → hint, tunnel stopped, no port in reply), `TestGrafanaTunnelReloadStops` (reload closes the old supervisor); `internal/config` `TestTeleportAppValidate` (base_url set, unknown site/env, env without tsh_path, bad app name). E2e only: Windows `Start`, the owner-PID probe, tsh's bind address, the real 2 min kill.
2. Acceptance 2 (`internal/server`): `TestGrafanaESBuildsMsearch` (stub upstream: exact NDJSON, `application/x-ndjson`, no `index`/`query` in the URL; `logs-x` outside `logs-acme.*`, `logs-acme.a,b`, `logs-acme.a\n`, `xlogs-acme.a` refused with no request), `TestGrafanaResponseLimit`; `internal/policy` `TestLoadMsearch` (refused on GET, without the params, with a body_template, with a bad pattern).
3. Acceptance 3: live e2e on the branch build deployed to the service: `grafana.es` against prod logs, `netstat -ano` shows tsh on 127.0.0.1 only, `Get-Process tsh` gone 2 min after the last call; recorded `test.kind=e2e`.

## Not changed
`teleport.status`/`teleport.login`; `requires_tunnel` (a separate VPN-up check); other connectors. Docs: `docs/TELEPORT.md` (app tunnel section), `.ai/CONNECTORS.md` (http-rest `teleport_app`), `.ai/OPERATIONS.md` (`msearch`), `config.example/config.yaml` and the operations sample (`grafana.es`), `.ai/LOCAL.md` "Grafana and Kibana behind Teleport app access" (route now exists; gitignored, updated in the main checkout).
