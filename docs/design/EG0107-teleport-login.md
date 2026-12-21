# EG0107 design: Teleport login ops (tsh status and SSO login)

## Decisions in brief
- D1: new connector `teleport` (`internal/connectors/teleport`, executor `executeTeleport` in `internal/server/teleport.go`); dispatch `pickEnv: false, shape: true`; `op.Method` picks the action, `STATUS` or `LOGIN`; any other method fails ops loading (§D1).
- D2: config: site with one environment per Teleport cluster; the proxy is `host` + `port` (port defaults to 443); new environment field `tsh_path`, required (absolute); no PATH or env-var search (§D2).
- D3: tsh runs as the interactive console user (`WTSGetActiveConsoleSessionId` + `WTSQueryUserToken`, that user's environment block), never as LocalSystem, so it reads and writes that user's own tsh profile; no console user is an error (§D3).
- D4: status = `tsh status --format=json`, stdout parsed even on a non-zero exit (tsh exits 1 with "Active profile expired" but prints the JSON); a profile matches a cluster when its `profile_url` host and port equal the env's; per cluster `env`, `proxy`, `logged_in`, `valid`, `user`, `valid_until` (§D4).
- D5: login = `tsh login --proxy=<host:port> --browser=none [--user=<user of a known profile>]`; the first URL in tsh's output is opened in the console user's browser (`rundll32 url.dll,FileProtocolHandler` started on `winsta0\default` with that user's token); the op waits for tsh to exit or `timeout_seconds` (default 180, 30..600) and kills it on timeout; then the status is read again (§D5).
- D6: `env` given: that cluster only, logged in even when valid; `env` omitted: every cluster whose login is not valid, one after another (§D6).
- D7: one login per gateway process at a time; a second gets an error at once (§D7).
- D8: reply `{"clusters":[...]}` for status; `{"logins":[{"env","result":"ok|timed_out|failed","browser_opened","detail"}],"clusters":[...]}` for login; `detail` is at most 300 chars of tsh output; the login URL appears only when the browser did not open (§D8).
- D9: `executeOp` extends the write deadline for `teleport` (`timeout_seconds` x clusters + 30 s) as for `jira-move` (§D9).
- D10: tests stub the process runner (`teleport.Runner`); the Windows token and browser code is exercised by the live e2e only (§D10).

## Acceptance
Restated from the todo (frozen at `designed`); the todo's acceptance list is authoritative:
1. `teleport.status` returns `valid`, `user` and `valid_until` per configured cluster; an expired profile reads `valid: false`.
2. `teleport.login` opens the SSO page in the desktop user's browser and returns the fresh status once the owner finishes, or a timeout.
3. Tests: `internal/connectors/teleport` and `internal/server` teleport tests with a stubbed tsh runner.
4. Deployed; status shown against the real clusters; login shown once the owner completes SSO.

## Anchors
- `internal/policy/connectors.go`: `knownConnectors`; `internal/policy/connector_load_test.go`: `TestLoadKnownConnectors`.
- `internal/policy/registry.go`: `loadFromFile` (per-connector load checks, e.g. `checkOutlookCalendar`).
- `internal/server/dispatch.go`: `connectorDispatches`; `dispatch_test.go` `TestConnectorDispatchMatchesPolicy`; `dispatch_shape_test.go` `TestConnectorDispatchShapeFlags`.
- `internal/server/server.go`: `executeOp` (the `jira-move` write-deadline extension), `executeLocalServiceConnector` and `queryService` (the stub-a-variable model).
- `internal/config/config.go`: `Environment`.
- `internal/server/local_service_test.go`, `internal/server/credential_status_test.go` `newCredHarness`, `internal/server/email_shape_test.go` `emailOp`: harness style.
- `internal/connectors/localservice/adapters_windows.go`, `adapters_other.go`: the build-tag split model.

## Decisions
**D1 Connector.** Two actions on one connector, picked by `op.Method` (`STATUS`, `LOGIN`), as `local-service` does. `loadFromFile` refuses a `teleport` op with another method (`unknown teleport method "X"`). `shape: true`: the executor returns plain JSON and `allow_fields` applies once in `connectorDispatch.exec`. `pickEnv: false`, because a request without `env` means every cluster, so `checkEnvSelection` must not demand one; the executor checks a given `env` against the site's environments itself.

**D2 Config.** One environment per cluster: `host: <proxy-host>`, `port: 443` (0 → 443). The tsh binary is the environment's `tsh_path`, required and absolute: the executor refuses an empty or relative one, and reports a missing file. No PATH or environment-variable search: the service's PATH is not the user's, and the workspace config (not committed) is where a machine path belongs.

**D3 Identity.** egw runs as LocalSystem, but the login must land in the owner's profile (`%USERPROFILE%\.tsh`), the one their shell and other tools read, and the SSO page must open on their desktop. So tsh runs with the console session's user token (`WTSQueryUserToken`, needs SeTcbPrivilege, which LocalSystem has) and that user's environment (`Token.Environ(false)`), `CREATE_NO_WINDOW`. Rejected: running as LocalSystem with `TELEPORT_HOME` pointing at a user folder (a hard-coded user path, files owned by SYSTEM, and the browser cannot reach the user's desktop). No active console session (`0xFFFFFFFF`) or no token: error `no interactive desktop session`.

**D4 Status.** `tsh status --format=json`, 20 s limit. tsh prints the JSON on stdout and exits 1 when the active profile has expired, so the exit code is ignored when stdout parses; an unparsable stdout is an error with 300 chars of stderr. Profiles = `active` plus `profiles`. Match: `profile_url` host and port (port 443 when absent) equal the env's. Result per configured env, sorted by env name: `env`, `proxy` (`host:port`), `logged_in` (a profile matched), `valid` (`valid_until` parses as RFC 3339 and is after now), `user`, `valid_until` (as tsh gave it), `login_command` (`tsh login --proxy=<host:port>`). tsh reporting no profiles at all (exit 1, "Not logged in") gives every cluster `logged_in: false`.

**D5 Login.** `tsh login --proxy=<host:port> --browser=none`, plus `--user=<username>` taken from the cluster's profile, else from any other profile (SSO user names are shared across clusters; without it tsh defaults to the Windows user name). stdout and stderr are read line by line; the first `http://` or `https://` token is the login URL. It is opened by `CreateProcessAsUser` (`rundll32.exe url.dll,FileProtocolHandler <url>`, `lpDesktop = winsta0\default`, the user's environment block) so the page appears on the owner's desktop; a launch failure is recorded (`browser_opened: false`) and the wait goes on. tsh exiting 0 is `ok`; non-zero is `failed` with the output tail; the deadline passing kills tsh (`timed_out`). After every selected cluster, D4 runs once more.

**D6 Selection.** `env` must name one of the site's environments (else a 403-style error before tsh runs). Without `env`, the clusters whose D4 status is not `valid`; when all are valid the reply has `logins: []` and the status. Clusters run sequentially: each SSO needs the owner's attention.

**D7 Concurrency.** A `sync.Mutex` `TryLock` in the server; a busy lock returns `a teleport login is already running` without starting tsh. Status needs no lock.

**D8 Reply.** See brief. No tsh output beyond `detail` (300 chars, from the tail) reaches the agent; the URL only when the browser launch failed, so the owner can open it by hand.

**D9 Deadline.** `executeOp` sets the write deadline to `timeout_seconds * clusters + 30 s` for `teleport` (clusters = the site's environment count, an upper bound); `timeout_seconds` is clamped to 30..600 by the executor as well as by the op's param limits.

**D10 Seams.** `teleport.Runner` interface: `Run(ctx, exe string, args []string) (stdout, stderr []byte, exitCode int, err error)` for status, `Start(ctx, exe, args, onLine func(string)) (wait func() (int, error), err)` for login, `OpenURL(url string) error`. Production: `teleport.DesktopRunner()` (Windows: user token; other OS: every call errors `teleport connector needs Windows`). `Server.teleportRunner` is set to it in `New`; tests replace it.

## Test plan
- Acceptance 1: `internal/connectors/teleport` `TestClusterStatus` (valid, expired, missing profile, active vs profiles, port match, unparsable output) and `internal/server` `TestTeleportStatus` (shaped reply through the handler, expired profile `valid:false`, unknown env refused).
- Acceptance 2: `TestTeleportLogin` (server, stubbed runner): browser opened with the URL tsh printed, `--user` passed, fresh status in the reply; timeout kills and reports `timed_out`; non-zero exit `failed`; browser failure returns the URL; env omitted logs in only invalid clusters; busy lock refused. `internal/connectors/teleport` `TestLoginURL` (URL extraction).
- Acceptance 3: the above, plus `TestLoadKnownConnectors`, `TestConnectorDispatchMatchesPolicy`, `TestConnectorDispatchShapeFlags` updated, and `TestLoadTeleportMethods` (unknown method refused).
- Acceptance 4: live e2e on the deployed build: `teleport.status` against both real clusters, then `teleport.login` with the owner completing SSO, recorded as `test.kind=e2e`.

## Not changed
- No other connector, no secrets (tsh holds its own credentials in the user's profile), no tunnel logic, `config.example` gets a commented site sample only.
