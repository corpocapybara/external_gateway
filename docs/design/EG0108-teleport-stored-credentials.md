# EG0108 design: Teleport login with a stored user and password, the window asks only for the OTP

**Withdrawn 2026-12-21 (owner: "no storing pwd").** Not built: the code review's adversarial lane showed that a
program running as the desktop user could read the stored password from the login helper's memory, or submit wrong
OTPs with it through the window's local URL (account lock). The todo was removed and its branch dropped unmerged;
the login window keeps asking for user, password and OTP (EG0107 D11 stands). Kept for the record.

## Decisions in brief
- D1 (owner 2026-12-21): each teleport environment takes `user` and `secret_ref` like the other sites; this reverses EG0107 D11's "the password never reaches the service" (§D1).
- D2: `teleport.login` resolves the secret per cluster it is about to log in, right before that cluster's helper, with the workspace check; no user, no secret_ref, a missing, empty, over-1024-byte or CR/LF-containing secret: that cluster is `failed` with a detail naming the ref, no helper starts. `teleport.status` needs neither (§D2).
- D3: the user comes from the config only; `userFor` and `loginOne`'s `user` parameter go (§D3).
- D4: `Runner.Helper` gains `stdin []byte`; on Windows the helper's stdin is the read end of an anonymous pipe, the only handle it inherits (`CreateProcessAsUser` with `bInheritHandles=true` and a `PROC_THREAD_ATTRIBUTE_HANDLE_LIST`); the gateway writes the password, closes the write end, then resumes the helper. Never in the command line (§D4).
- D5: the helper requires `--user` and `--password-stdin`; it refuses a console stdin, reads to EOF (at most 1024 bytes) before the listener opens; empty, CR/LF or over-size exits 4 (§D5).
- D6: the page shows env and proxy and one OTP field (no user, no password field); the request body is `{"otp"}` (§D6).
- D7: at most 3 failed tsh attempts per helper run (rejected bodies and busy replies do not count), then exit 1 (`failed`, detail: check the stored password or the OTP) (§D7).
- D8: the password never appears in the reply, a log line, the audit, an error or the page: text shown on the page passes a new `redact` (password → `***`) before `tail`; the resolver taints the value as for every secret (§D8).

## Acceptance
Restated from the todo (frozen at `designed`); the todo's acceptance list is authoritative:
1. Config and secret: `user` + `secret_ref` per environment; login resolves with the workspace check per cluster; missing pieces fail that cluster naming the ref, no helper, the other clusters still run; status needs neither.
2. Password over a pipe: stdin pipe (the only inherited handle), no newline, then closed; never in args; `--user`, `--password-stdin`; exit 4 on bad input; never in reply, log, audit or page.
3. OTP-only window: one OTP field; Sign in types the stored password and the OTP; 3 failed attempts end the helper with exit 1.
4. Live: deployed; the owner signs in to dev and prod typing only the OTP; status `valid: true`.

## Anchors
- `internal/config/config.go`: `Environment` (`User`, `SecretRef`, `TshPath`).
- `internal/server/teleport.go`: `teleportClusters`, `executeTeleport`.
- `internal/server/jira_attachment.go`: `jiraAuthHeader` (the resolve pattern); `internal/server/server.go`: `parseSecretRef`.
- `internal/secrets/resolver.go`: `ResolveWithWorkspaceCheck`, `SetStore`, `ErrCrossTenant`.
- `internal/connectors/teleport/teleport.go`: `Runner`, `Cluster`, `Service.Login`, `loginOne`, `userFor`, `safeArg`.
- `internal/connectors/teleport/runner_windows.go`: `desktopRunner.Helper`; `runner_other.go`: its `Helper`.
- `internal/connectors/teleport/teleport_test.go`: `fakeRunner` (its `Helper`) and every `Service.Login` call.
- `internal/server/teleport_test.go`: `teleportStub` (its `Helper`), `teleportHarness`, `TestTeleportLoginOp`.
- `internal/teleportlogin/helper.go`: `parse`, `Main`, `run`, `helper.login`, `tail`, `pageHTML`; `helper_test.go`: every test posting `user`/`password`.
- `internal/teleportlogin/pty_windows.go`: `ptyRun` (tsh started with `bInheritHandles=false`, so the pipe does not reach tsh).
- `internal/server/admin_status.go`: secrets status lists every env `secret_ref` already (egw-desktop shows a missing one).
- Docs: `docs/TELEPORT.md`, `config.example/config.yaml` (teleport site), `.ai/CONNECTORS.md` (teleport section), `docs/design/EG0107-teleport-login.md` (D11).

## Decisions
**D1 Config.** `user: <teleport user>` and `secret_ref: secret://<ws>/teleport-<env>` per environment, set with `egw-admin -workspace <ws> -name teleport-<env> -value …`. Two environments may name one secret. No new config field. `teleport.Cluster` gains `User` and `SecretRef`, filled by `teleportClusters`.

**D2 Resolution.** `Service.Login(ctx, clusters, env, timeout, password func(Cluster) (string, error))`; `loginOne(ctx, c, timeout, password)` calls it first, under the existing one-login lock. The server's function, in order: empty `User` or `SecretRef` → `teleport env <e>: user and secret_ref are required`; `secrets.ResolveWithWorkspaceCheck(refWs, name, ws.Name)` error (missing, unreadable, another workspace) → `password secret <ref> is not set or not readable (set it with egw-admin)`; value after `strings.TrimSpace` empty → `password secret <ref> is empty`; over 1024 bytes or containing `\r` or `\n` → `password secret <ref> has a line break or is over 1024 bytes`. The error is the cluster's `failed` detail; the other selected clusters still run. `teleport.status` never calls it: `teleportClusters` only copies the two fields. Resolving per cluster keeps an env-omitted login (invalid clusters only) from failing on a secret it would not use. Rejected: refusing the whole op on any missing secret. The value is trimmed like every other secret (`jiraAuthHeader`), so a password with edge whitespace cannot be stored; `docs/TELEPORT.md` says so.

**D3 User.** `--user` is `Cluster.User`; `loginOne` refuses one not matching `safeArg` (`failed: user has characters tsh cannot take`) and the helper's own `SafeValue` check on `--user` stays. `userFor` and `loginOne`'s `user` parameter go; the pre-login status read stays (selection, EG0107 D6).

**D4 Pipe.** `Runner.Helper(ctx, args, stdin []byte)`; `runner_other.go` keeps erroring; the test fakes record args and stdin per call. Windows `desktopRunner.Helper`:
1. `CreatePipe(&r, &w, &SecurityAttributes{InheritHandle: 1}, 0)`, then `SetHandleInformation(w, HANDLE_FLAG_INHERIT, 0)`.
2. `NewProcThreadAttributeList(1)`, `Update(PROC_THREAD_ATTRIBUTE_HANDLE_LIST, &r, size)`; `StartupInfoEx{StartupInfo: {Desktop: winsta0\default, Flags: STARTF_USESTDHANDLES, StdInput: r}, ProcThreadAttributeList: list}`, `Cb = sizeof(StartupInfoEx)`.
3. `CreateProcessAsUser(tok, exe, cmdLine, nil, nil, true, CREATE_UNICODE_ENVIRONMENT|CREATE_NO_WINDOW|CREATE_SUSPENDED|EXTENDED_STARTUPINFO_PRESENT, block, dir, &si.StartupInfo, &pi)`.
4. Close `r` in the parent right after the call (success or not); assign the job; `WriteFile(w, stdin)` (≤ 1024 bytes, below the pipe buffer, so it never blocks); close `w`; `ResumeThread`.
Every error path closes `r`, `w`, the attribute list, the job and the process handles (one deferred cleanup that the success path disarms for the job and process). Go's own `os/exec` also uses a handle list, so a concurrent `exec` in the service does not pick up `r` while it is inheritable. Rejected: a command-line flag (readable by every same-user process), an environment variable (the same, via the PEB), the loopback page (the password would cross HTTP).

**D5 Helper input.** `parse` requires `--user` and `--password-stdin` (both missing → error, exit 4). `Main` refuses a console stdin (`GetFileType` is `FILE_TYPE_CHAR`, so a hand run does not block) and reads `io.LimitReader(os.Stdin, 1025)` to EOF before `run` opens the listener; empty, containing `\r` or `\n`, or over 1024 bytes → `ExitStart` (4). `Options` gains `Password` (not printed by `String`), so tests build a helper with it directly.

**D6 Page.** Title `Teleport login · <env>`, subline `<proxy>`, one `otp` input, Cancel and Sign in, footer "Your stored password and this code go only to tsh on this computer." The handler decodes `{"otp"}`; empty or CR/LF → "Enter the OTP code."; tsh runs `login --proxy=<p> --user=<Options.User>` with `Answerer(Options.Password, otp)`.

**D7 Attempts.** A counter, under the attempt lock, counts tsh runs that did not end in success: a non-zero exit, an error or the 60 s attempt timeout. Rejected bodies and the busy reply do not count. The third such failure answers the page with the tsh text plus "Three attempts failed; check the stored password (egw-admin) or the OTP." and finishes the helper with exit 1; a success on attempt 3 is exit 0. `loginOne` maps exit 1 to `failed` with that detail; exit 4 keeps its start-failure detail. The cap is per helper run: every `teleport.login` op starts a new helper with 3 more attempts; `docs/TELEPORT.md` says to fix the stored password before retrying the op.

**D8 Secrecy.** Errors name only the ref. `Options.String` prints no password. The gateway passes the bytes only to the pipe; nothing else stores them; `ResolveWithWorkspaceCheck` taints the value as for every secret, so an accidental echo in a reply is redacted. In the helper a new `redact(s)` (next to `tail`) replaces every occurrence of the password with `***`; every text sent to the page (screen and error paths) is `tail(redact(…))`. A very short password also masks matching ordinary text; accepted (the page shows tsh's text, nothing depends on it). Non-ASCII passwords are typed as UTF-8 through the pseudo console unchanged.

## Test plan
`go run ./cmd/tools/gotest2junit -race -count=1 ./internal/connectors/teleport/ ./internal/teleportlogin/ ./internal/server/`
Fakes: `fakeRunner.Helper` and `teleportStub.Helper` record `(args, stdin)` per call; `teleportHarness` takes per-env `user`/`secret_ref` and installs a store via `secrets.SetStore` with cleanup; existing `Service.Login` calls pass a password func.
1. Acceptance 1: `internal/server` `TestTeleportLoginSecret` (secret set → one helper call with `--user <config user>`, `--password-stdin`, stdin = the value; missing, empty, `secret://other/...` (cross-workspace), no `user`, no `secret_ref`, a value with an embedded newline, 1025 bytes → `failed` naming the ref, no helper call; status op with no `secret_ref` answers); `TestTeleportLoginSecretPerCluster` (env omitted, two invalid clusters, one secret missing: that one failed, the other's helper starts); `TestTeleportLoginOp` updated.
2. Acceptance 2: `internal/connectors/teleport` `TestLoginPasswordOnStdin` (args lack the password, stdin equals it with no newline); `internal/server` `TestTeleportLoginNoSecretLeak` (sentinel password; reply, captured `zerolog` output and the audit record lack it, as in `outlook_calendar_test.go`); `internal/teleportlogin` `TestReadPasswordStdin` (EOF read; empty, CR/LF and 1025 bytes → 4, and the listener never opens), `TestScreenRedactsPassword` (password `pw`, screen `bad pw for pwuser` → exact `bad *** for ***user`; error path too), `TestParse` updated (`--user`, `--password-stdin` required). E2e only: the Windows pipe and handle list, the suspended-write-close-resume order, console-stdin refusal.
3. Acceptance 3: `TestPageOTPOnly` (rendered page has `id="otp"` and no `id="password"`/`id="user"` input); `TestLoginTypesPasswordThenOTP` and `TestLoginFailureShowsScreenAndAllowsRetry` updated (body `{"otp"}`, stored password typed; one case with a non-ASCII password reaches the fake pty byte for byte); `TestThreeFailedAttemptsExit` (three failures → exit 1; two failures then success → exit 0; rejected bodies and a busy reply in between do not count); `TestLoginRejects` rewritten for `{"otp"}` bodies; `internal/connectors/teleport` `TestLoginExitCodes` updated (exit 1 detail, exit 4 unchanged).
4. Acceptance 4: live e2e on the branch build deployed to the service: `teleport.login` for dev and prod with the owner typing only the OTP, then `teleport.status` `valid: true` for both; recorded `test.kind=e2e`.

## Not changed
No new config field, connector or op; `teleport.status`; the Edge window, job object and ConPTY code; EG0107's exit codes 0/2/3/4 (1 now has a defined detail). Docs: `docs/TELEPORT.md` (the "stores no secret" line, the window description, the egw-admin step, trim and retry notes), `config.example/config.yaml` (`user`, `secret_ref` on the teleport envs), `.ai/CONNECTORS.md` (teleport section: password from `secret_ref` over a stdin pipe), `docs/design/EG0107-teleport-login.md` (D11: a note "superseded for the password by EG0108").
