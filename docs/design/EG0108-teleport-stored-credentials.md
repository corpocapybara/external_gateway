# EG0108 design: Teleport login with a stored user and password, the window asks only for the OTP

## Decisions in brief
- D1 (owner 2026-12-21): each teleport environment takes `user` and `secret_ref` like the other sites; this reverses EG0107 D11's "the password never reaches the service" (§D1).
- D2: `teleport.login` resolves the secret per cluster it is about to log in, right before that cluster's helper, with the workspace check; no user, no secret_ref, a missing or empty secret: that cluster is `failed` with a detail naming the ref, no helper starts. `teleport.status` needs neither (§D2).
- D3: the user comes from the config only; the profile-user fallback (`userFor`) goes (§D3).
- D4: `Runner.Helper` gains a `stdin []byte`; on Windows the helper's stdin is the read end of an anonymous pipe, the only handle it inherits (`PROC_THREAD_ATTRIBUTE_HANDLE_LIST`); the gateway writes the password, then closes the write end. Never in the command line (§D4).
- D5: the helper takes `--password-stdin` (required) and `--user` (required); it reads stdin to EOF, at most 1024 bytes; empty, CR/LF or over-size exits 4 (§D5).
- D6: the page shows env and proxy and one OTP field (no user, no password field); the request body is `{"otp"}` (§D6).
- D7: at most 3 failed sign-in attempts per helper run, then exit 1 (`failed`, detail: check the stored password or the OTP), so a wrong stored password cannot run into Teleport's account lock by retries (§D7).
- D8: the password never appears in the reply, a log line, the audit, an error or the page: tsh screen text shown on the page has it replaced by `***`; the resolved value is tainted by the resolver as for every secret (§D8).

## Acceptance
Restated from the todo (frozen at `designed`); the todo's acceptance list is authoritative:
1. Config and secret: `user` + `secret_ref` per environment; login resolves with the workspace check; missing pieces fail that cluster naming the ref, no helper; status needs neither.
2. Password over a pipe: stdin pipe, never in args; `--password-stdin`; never in reply, log or audit.
3. OTP-only window: one OTP field; Sign in types the stored password and the OTP.
4. Live: deployed; the owner signs in to dev and prod typing only the OTP; status `valid: true`.

## Anchors
- `internal/config/config.go`: `Environment` (`User`, `SecretRef`, `TshPath`).
- `internal/server/teleport.go`: `teleportClusters`, `executeTeleport`.
- `internal/server/jira_attachment.go`: `jiraAuthHeader` (the resolve pattern), `parseSecretRef`.
- `internal/secrets/resolver.go`: `ResolveWithWorkspaceCheck`, `SetStore`.
- `internal/connectors/teleport/teleport.go`: `Runner`, `Cluster`, `Service.Login`, `loginOne`, `userFor`.
- `internal/connectors/teleport/runner_windows.go`: `desktopRunner.Helper`; `runner_other.go`.
- `internal/teleportlogin/helper.go`: `parse`, `Main`, `run`, `helper.login`, `pageHTML`; `pty_windows.go` (tsh started with `bInheritHandles=false`, so the pipe does not reach tsh).
- `internal/server/admin_status.go`: secrets status lists every env `secret_ref` already (egw-desktop shows a missing one).

## Decisions
**D1 Config.** `user: <teleport user>` and `secret_ref: secret://<ws>/teleport-<env>` per environment, set with `egw-admin -workspace <ws> -name teleport-<env> -value …`. No new config field. `teleport.Cluster` gains `User` and `SecretRef`, filled by `teleportClusters`.

**D2 Resolution.** `Service.Login(ctx, clusters, env, timeout, password func(Cluster) (string, error))`; `loginOne` calls it first. The server's function: empty `User` or `SecretRef` → `teleport env <e>: user and secret_ref are required`; `secrets.ResolveWithWorkspaceCheck(refWs, name, ws.Name)` error → `password secret <ref> is not set or not readable (set it with egw-admin)`; value after `strings.TrimSpace` empty → `password secret <ref> is empty`. The value is trimmed like every other secret (`jiraAuthHeader`), so a password with deliberate edge whitespace cannot be stored; `docs/TELEPORT.md` says so. The error is the cluster's `failed` detail; other clusters still run. Resolving per cluster (not upfront) keeps an env-omitted login of only the invalid clusters from failing on a secret it would not use. Rejected: refusing the whole op on any missing secret.

**D3 User.** `--user` is the config `user` (checked against `safeArg`, else `failed: user has characters tsh cannot take`). `userFor` and the profile lookup go; the pre-login status read stays (selection, D6 of EG0107).

**D4 Pipe.** `Runner.Helper(ctx, args, stdin []byte)`. Windows: `CreatePipe` with an inheritable read end; `SetHandleInformation` clears inherit on the write end; `StartupInfoEx` with `PROC_THREAD_ATTRIBUTE_HANDLE_LIST = {read}`, `STARTF_USESTDHANDLES`, `StdInput = read`, `StdOutput`/`StdErr` 0, `bInheritHandles = true`, `EXTENDED_STARTUPINFO_PRESENT` added to the existing `CREATE_UNICODE_ENVIRONMENT | CREATE_NO_WINDOW | CREATE_SUSPENDED`, `lpDesktop` still `winsta0\default`. After the start the parent closes the read end, writes `stdin` (≤ 1024 bytes, below the pipe buffer, so it never blocks), closes the write end, then resumes the thread. Go's own `os/exec` also uses a handle list, so a concurrent `exec` in the service does not pick up the read end. Rejected: a command-line flag (readable by every same-user process), an environment variable (the same, via the PEB), the loopback page (the password would cross HTTP).

**D5 Helper input.** `parse` requires `--user` and `--password-stdin`; `Main` reads `io.LimitReader(os.Stdin, 1025)` to EOF before the listener opens. Empty, containing `\r` or `\n`, or over 1024 bytes → `ExitStart` (4). The password lives in `helper` memory for the run.

**D6 Page.** Title `Teleport login · <env>`, subline `<proxy>`, one `otp` input, Cancel and Sign in, footer "Your stored password and this code go only to tsh on this computer." The handler decodes `{"otp"}`; empty or CR/LF → "Enter the OTP code."; tsh runs `login --proxy=<p> --user=<config user>` and `Answerer(storedPassword, otp)` as before.

**D7 Attempts.** The third failed attempt answers the page with the tsh text plus "Three attempts failed; check the stored password (egw-admin) or the OTP." and ends the helper with exit 1; `loginOne` maps exit 1 to `failed` with that detail. A tsh-timeout attempt counts. Exit 1 stays distinct from 4 (start failure) in `loginOne`. The cap is per helper run: every `teleport.login` op starts a new helper with 3 more attempts; `docs/TELEPORT.md` says to fix the stored password before retrying the op.

**D8 Secrecy.** Errors name only the ref. `Options.String` is unchanged (no password). The gateway passes the bytes only to the pipe; nothing else stores them. In the helper, every screen text or error sent to the page goes through `redact`, which replaces each occurrence of the password with `***` before `tail` (tsh does not echo it, but a misread prompt could). Non-ASCII passwords are typed as UTF-8 through the pseudo console unchanged.

## Test plan
`go run ./cmd/tools/gotest2junit -race -count=1 ./internal/connectors/teleport/ ./internal/teleportlogin/ ./internal/server/`
1. Acceptance 1: `internal/server` `TestTeleportLoginSecret` (stub store via `secrets.SetStore`: set → helper started with `--user <config user>` and `--password-stdin`, stdin = the value; missing, empty, no `user`, no `secret_ref` → `failed` naming the ref, no helper call; status op with no secret_ref still answers); `TestTeleportLoginSecretPerCluster` (env omitted, two invalid clusters, one secret missing: that one failed, the other's helper starts); `TestTeleportLoginNoSecretLeak` (sentinel password; reply, captured `zerolog` output and the audit record lack it, as in `outlook_calendar_test.go`).
2. Acceptance 2: `internal/connectors/teleport` `TestLoginPasswordOnStdin` (stub runner: args lack the password, stdin equals it, reply JSON lacks it); `internal/teleportlogin` `TestReadPasswordStdin` (EOF read; empty, CR/LF and 1025 bytes → 4), `TestScreenRedactsPassword` (a screen echoing the password shows `***`) and `TestParse` updated (`--user`, `--password-stdin` required). The Windows pipe and handle list: live e2e only.
3. Acceptance 3: `TestPageOTPOnly` (rendered page has `id="otp"` and no `id="password"`/`id="user"` input); `TestLoginTypesPasswordThenOTP` and `TestLoginFailureShowsScreenAndAllowsRetry` updated (body `{"otp"}`, stored password typed; one case with a non-ASCII password reaches the fake pty byte for byte); `TestThreeFailedAttemptsExit` (exit 1 after the third failure); `internal/connectors/teleport` `TestLoginExitCodes` updated (exit 1 detail); other helper tests adapted.
4. Acceptance 4: live e2e on the branch build deployed to the service: `teleport.login` for dev and prod with the owner typing only the OTP, then `teleport.status` `valid: true` for both; recorded `test.kind=e2e`.

## Not changed
No new config field, connector or op; `teleport.status`; the Edge window, job object and ConPTY code; EG0107's exit codes 0/2/3/4. Docs touched: `docs/TELEPORT.md`, `config.example/`, `.ai/CONNECTORS.md` teleport section, the EG0107 design (D11 note pointing here).
