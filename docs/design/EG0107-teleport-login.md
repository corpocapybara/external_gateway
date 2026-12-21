# EG0107 design: Teleport login ops (tsh status and SSO login)

## Decisions in brief
- D1: new connector `teleport` (`internal/connectors/teleport`, executor `executeTeleport` in `internal/server/teleport.go`); dispatch `pickEnv: false, shape: true`; `op.Method` picks the action, `STATUS` or `LOGIN`; any other method fails ops loading (§D1).
- D2: one environment per cluster, proxy `host` + `port` (default 443); new required env field `tsh_path` (absolute); no PATH search (§D2).
- D3: tsh runs as the console user (`WTSQueryUserToken`, that user's environment), never as LocalSystem; no console user is an error (§D3).
- D4: `tsh status --format=json`, stdout parsed even on exit 1 (expired active profile); match by `profile_url` host and port; per cluster `env`, `proxy`, `logged_in`, `valid`, `user`, `valid_until` (§D4).
- D5 (revised 2026-12-21, §D11): both clusters are local password + OTP (no SSO), so egw starts its own `egw.exe teleport-login` helper as the console user (`CreateProcessAsUser`, `winsta0\default`, kill-on-close job); the helper shows a login modal (Edge `--app` window on a one-time loopback URL) and runs `tsh login --proxy=<host:port> [--user=…]` under a pseudo console, typing the password and OTP into tsh's prompts; wait for the helper's exit or `timeout_seconds` (default 180, 30..600), kill on timeout, re-read status. The superseded SSO/URL text in §D5 stays for history.
- D6: `env` given: that cluster only, logged in even when valid; `env` omitted: every cluster whose login is not valid, one after another (§D6).
- D7: one login per gateway process at a time; a second gets an error at once (§D7).
- D8: reply `{"clusters":[...]}` for status; `{"logins":[{"env","result":"ok|timed_out|failed","browser_opened","detail"}],"clusters":[...]}` for login, revised: `logins[]` is `{"env","result":"ok|cancelled|timed_out|failed","detail"}` (no `browser_opened`, no URL), `detail` a fixed text per helper exit code, plus `status_error` when the final status read failed; the password and OTP never leave the helper (§D8, §D11).
- D9: `executeOp` extends the write deadline for `teleport` (`(timeout_seconds + 10 s)` x clusters + 2 x 20 s status + 30 s; code review 2026-12-21) as for `jira-move` (§D9).
- D10: tests stub the process runner (`teleport.Runner`); the Windows token, job, pseudo-console and Edge code is exercised by the live e2e only; the helper's HTTP handlers and prompt answering are unit-tested with a fake tsh driver (§D10, §D11).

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

**D2 Config.** One environment per cluster: `host: <proxy-host>`, `port: 443` (0 → 443). The tsh binary is the environment's `tsh_path`, required and absolute: the executor refuses an empty or relative one, or one naming no file (`os.Stat`), before any runner call. No PATH or environment-variable search: the service's PATH is not the user's, and the workspace config (not committed) is where a machine path belongs.

**D3 Identity.** egw runs as LocalSystem, but the login must land in the owner's profile (`%USERPROFILE%\.tsh`), the one their shell and other tools read, and the SSO page must open on their desktop. So tsh runs with the console session's user token (`WTSQueryUserToken`, needs SeTcbPrivilege, which LocalSystem has) and that user's environment (`Token.Environ(false)`), `CREATE_NO_WINDOW`. Rejected: running as LocalSystem with `TELEPORT_HOME` pointing at a user folder (a hard-coded user path, files owned by SYSTEM, and the browser cannot reach the user's desktop). No active console session (`0xFFFFFFFF`) or no token: error `no interactive desktop session`.

**D4 Status.** `tsh status --format=json`, 20 s limit, stdout capped at 1 MiB (more is an error). tsh prints the JSON on stdout and exits 1 when the active profile has expired, so the exit code is ignored when stdout parses; an unparsable stdout is an error with 300 chars of stderr. Profiles = `active` plus `profiles`. Match: `profile_url` host and port (port 443 when absent) equal the env's. Result per configured env, sorted by env name: `env`, `proxy` (`host:port`), `logged_in` (a profile matched), `valid` (`valid_until` parses as RFC 3339 and is after now), `user`, `valid_until` (as tsh gave it), `login_command` (`tsh login --proxy=<host:port>`). tsh reporting no profiles at all (exit 1, "Not logged in") gives every cluster `logged_in: false`.

**D5 Login.** `tsh login --proxy=<host:port> --browser=none`, plus `--user=<username>` taken from the cluster's profile, else from any other profile (SSO user names are shared across clusters; without it tsh defaults to the Windows user name). `--browser=none` because tsh started with a token from a service has no desktop of its own (`SysProcAttr` has no `lpDesktop`), so its own browser launch would land on the service's invisible desktop. stdout and stderr are read line by line (two reader goroutines, lines cut at 64 KiB, the output tail and the first-URL flag under one mutex, so only the first URL is opened, once; only the last 40 lines are kept, so memory stays under 40 x 64 KiB however much tsh prints, and nothing else of the output is stored); the first `http://` or `https://` token without quotes is the login URL. It is opened by `CreateProcessAsUser` (`rundll32.exe url.dll,FileProtocolHandler <url>`, `lpDesktop = winsta0\default`, the user's environment block) so the page appears on the owner's desktop; a launch failure is recorded (`browser_opened: false`) and the wait goes on. tsh exiting 0 is `ok` (with or without a URL seen); non-zero is `failed` with the output tail; the deadline passing kills tsh (`timed_out`). After every selected cluster, D4 runs once more.

**D6 Selection.** `env` must name one of the site's environments (else a 403-style error before tsh runs). Without `env`, the clusters whose D4 status is not `valid`; when all are valid the reply has `logins: []` and the status. Clusters run sequentially: each SSO needs the owner's attention.

**D7 Concurrency.** A `sync.Mutex` `TryLock` in `teleport.Service`, released by `defer` on every return; a busy lock returns `a teleport login is already running` without starting tsh. Status needs no lock.

**D8 Reply.** See brief. No tsh output beyond `detail` (300 chars, from the tail) reaches the agent; the URL only when the browser launch failed, so the owner can open it by hand.

**D9 Deadline.** `executeOp` sets the write deadline from `teleportWriteLimit(ws, op, params)` (0 for status: no change) to `timeout_seconds * clusters + 30 s` for `teleport` (clusters = the site's environment count, an upper bound); `timeout_seconds` is clamped to 30..600 by the executor as well as by the op's param limits.

**D10 Seams.** `teleport.Runner` interface: `Run(ctx, exe string, args []string) (stdout, stderr []byte, exitCode int, err error)` for status, `Start(ctx, exe, args, onLine func(string)) (wait func() (int, error), err)` for login, `OpenURL(url string) error`. Production: `teleport.DesktopRunner()` (Windows: user token; other OS: every call errors `teleport connector needs Windows`). `Server.teleportRunner` is set to it in `New`; tests replace it.

**D11 Login modal** (owner 2026-12-21: "Build the modal", after the live e2e showed `cannot perform password login without a terminal`; a probe showed tsh prompts `Enter password for Teleport user <u>:` under a ConPTY when the child's std handles are not inherited, `STARTF_USESTDHANDLES`). The service launches `<egw.exe> teleport-login --env E --proxy H:P --tsh PATH [--user U] --timeout N` as the console user, hidden, in a kill-on-close job; arguments go through `windows.ComposeCommandLine`, no shell. The helper listens on `127.0.0.1:0` under a random 128-bit path prefix (other paths 404), starts Edge (`msedge.exe --app=<url> --user-data-dir=<temp> --no-first-run`, its own process in the helper's kill-on-close job, so closing the window is a cancel; default browser via `rundll32` when Edge is missing) and serves one page: env and proxy in the title, user (prefilled, editable, safe characters only), password, OTP, Sign in, Cancel. Sign in runs tsh under a pseudo console, answers the first prompt containing `password` with the password and the first containing `otp` with the code, each followed by `\r`, 60 s limit per attempt; an exit 0 shows success and ends the helper (exit 0); otherwise the page shows the last lines of tsh's screen (ANSI stripped, 300 chars) and the owner may retry. Cancel or a closed window exits 2, the helper's own timeout exits 3, a start failure (no listener, no browser) exits 4. Exit code mapping in the service: 0 ok, 2 cancelled, 3 or the service deadline timed_out, else failed. Password and OTP live only in the helper's memory for one attempt; nothing is logged.

## Test plan
All tests stub `teleport.Runner` and need no build tag; the run is `go run ./cmd/tools/gotest2junit -race -count=1 ./internal/connectors/teleport/ ./internal/policy/ ./internal/server/`.
- Acceptance 1 (status), `internal/connectors/teleport`:
  - `TestStatusValidAndExpired`: tsh exit 1 with the JSON on stdout (expired active profile) still parses; valid vs expired by `valid_until`; `user`, `valid_until`, `login_command` set.
  - `TestStatusProfileMatching`: `active` and `profiles` both read; `profile_url` without a port matches 443; another port does not match; no profile gives `logged_in:false`.
  - `TestStatusBadValidUntil`: unparsable `valid_until` gives `valid:false`.
  - `TestStatusNotLoggedIn`: empty stdout with "Not logged in" on stderr gives every cluster `logged_in:false`; other unparsable output is an error carrying at most 300 chars of stderr.
  - `TestStatusTimeout`: the runner sees a context with the 20 s deadline (stub records it).
  - `TestStatusOutputCap`: stdout over 1 MiB is an error.
  - server `TestTeleportStatusOp` (helper `teleportOp`, an `emailOp`-style call through the handler): shaped reply; unknown `env` refused with no runner call; empty or relative `tsh_path` refused with no runner call; a `tsh_path` naming no file refused with no runner call (`tsh not found at …`); a runner error `no interactive desktop session` surfaces in the reply.
- Acceptance 2 (login), `internal/connectors/teleport`:
  - `TestLoginOK`: URL from the tsh output opened once (printed twice, opened once), `--proxy`, `--browser=none` and `--user` from the profile passed, reply has `ok`, `browser_opened:true`, no `url`, and the fresh status.
  - `TestLoginTimeout`: the stub blocks until its context ends; with a short timeout the reply is `timed_out` and the stub saw the cancel (kill).
  - `TestLoginFailed`: browser opened, then non-zero exit gives `failed`, no `url`, `detail` the output tail, at most 300 chars, without the URL.
  - `TestLoginNoURL`: tsh exits 0 printing no URL gives `ok`, `browser_opened:false`; exits non-zero printing no URL gives `failed`.
  - `TestLoginBrowserFails`: `OpenURL` error gives `browser_opened:false` and the `url` in the reply.
  - `TestLoginSelection`: `env` omitted logs in only the invalid clusters, in env order; all valid gives `logins: []` and no tsh login call; `env` given logs in that cluster even when valid.
  - `TestLoginBusy` (`-race`): a login blocked in the stub holds the lock; a second login returns `ErrBusy` without a runner call; after the first returns (also after a timeout or a start error) a third login runs.
  - `TestLoginURL`: URL extraction (http, https, none, trailing punctuation, quotes refused).
  - `TestLineCap`: a line over 64 KiB is cut, not fatal, and the reader goes on.
  - server `TestTeleportLoginOp`: handler path, `timeout_seconds` missing → 180 s, 5 → 30 s, 9999 → 600 s (the stub records the deadline).
  - server `TestTeleportWriteLimit`: `teleportWriteLimit` = clamped timeout x environment count + 30 s; status ops get 0 (no extension). `executeOp` calling it is a one-line branch next to the `jira-move` one, checked by review; `httptest.ResponseRecorder` has no write deadline to observe.
- Acceptance 3: the above, plus `TestLoadKnownConnectors`, `TestConnectorDispatchMatchesPolicy`, `TestConnectorDispatchShapeFlags` updated, and `TestLoadTeleportMethods` (STATUS and LOGIN load; another method refused); `TestDesktopRunnerOther` (non-Windows build only: every call errors).
- Acceptance 4: live e2e, run on the branch build deployed to the workspace service before the merge: `POST /v1/workspaces/<ws>/op/teleport.status` against both real clusters, then `teleport.login` with the owner completing SSO and a second `teleport.status` showing `valid:true`; recorded as `test.kind=e2e` on EG0107. Windows-only code (`WTSQueryUserToken`, the environment block, `CreateProcessAsUser` on `winsta0\default`, the kill of a token-started process) is covered only by this e2e; no-console-session and timeout kill are not exercised live.

## Not changed
- No other connector, no secrets (tsh holds its own credentials in the user's profile), no tunnel logic. Touched besides the new files: `config.Environment` (`tsh_path`), `config.example/config.yaml` and `operations.yaml` (commented sample), `.ai/CONNECTORS.md` (dispatch table and a section), the user doc `docs/TELEPORT.md`.
