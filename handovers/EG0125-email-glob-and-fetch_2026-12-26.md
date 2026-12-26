---
date: 2026-12-26
author: agent
todos: [EG0127]
branches: [agent/eg0127]
sessions: []
---
# Handover: EG0125 email policy glob (EG0127) and go-imap FETCH panic (EG0128)

Owner's task: deliver EG0125 from its current state to done in the session, both split parts under their own ids, with
review lanes, tests, `--no-ff` merge to master, push, `todo done --apply`, worktree and branch removed; then report the
final state of each todo, what changed, what is open.
Owner's standing orders: functionality before parity or polish; smallest set of tests that covers the changed code and
its callers (Go diff: `go -C <module dir> test -run <names>`, no Python test); never sleep to wait, in a command, script
or test; trivial cleanup without asking; no test that pins the hash of a static file.

## Done
- (replaced by EG0128-imap-reader-panic_2026-12-26.md) EG0125 split into EG0127 (glob, server) and EG0128 (panic, connectors); it stays as parent and closes with the last part.
- EG0127: refined and designed (design none, risk high, 2 refine rounds). State is still `designed`: this session could
  not move it. Branch agent/eg0127, worktree `.worktrees/EG0127`, clean, two commits: 184514f (fix, tests, docs) and
  8cbc256 (review fixes).
- EG0127 code review round 1 on 184514f, five lanes, all PASS, no major finding: correctness (security focus), tests,
  scope, design, adversarial. Minor findings applied in 8cbc256: no-op `\\` replacer pair and its comment removed; INBOX
  search must return its one mail and the trash none after the refused moves; `[[]Gmail]/*` case added.
  Not applied, with reason: MustCompile panics on an invalid UTF-8 pattern (only a YAML `!!binary` entry can supply one;
  the request fails closed); `(?i)` folds U+017F to s and does not fold U+0130 to i (exact entries always did so).
- Tests: red before the fix (`red.log`), green on 184514f (`green.log`: TestMatchPolicyPattern, TestEmailMailboxGlob and
  the other Email/Hotmail tests of internal/server). NOT rerun on 8cbc256.
- EG0129 filed (draft, not part of this task): several From addresses in one mail slip past the sender lists.
- (replaced by EG0128-imap-reader-panic_2026-12-26.md) EG0128: draft. Design written and committed on master (docs/design/EG0128-imap-reader-panic.md). Its combined refine
  and design critic, round 1: FAIL on both.

## Left, in order
1. EG0127: run `go -C C:/dev/apps/external_gateway/.worktrees/EG0127 test -count=1 -run 'TestMatchPolicyPattern|Email|Hotmail' ./internal/server/`
   on 8cbc256 (never run). Move it through in-progress and in-review to reviewed (evidence: lanes
   correctness,tests,scope,design,adversarial, all in this session's transcript; a light check of 8cbc256 is enough, no
   blocking finding was open).
2. EG0127 e2e (the flow asks for one, test.kind=e2e): a live op call through a running gateway. The deployed services
   need an elevated deploy, which is the owner's. Idea, not tried: build egw from the branch, run it on a scratch port
   with a small config and a go-imap memory server holding `[Gmail]/Kosz`, with `[Gmail]/*` denied; list, search, move.
3. EG0127: merge --no-ff, push, done, remove worktree and branch. The live services get the fix with the next deploy
   (owner); no live config has an email list entry (counted in the three deployed configs, 0 each).
4. EG0128: rewrite todo and design from the critic's findings in one pass, then the next round:
   - blocking: after the reader dies, `Writer.writeLiteral` (go-imap write.go) waits for ever on `<-c.continues` when a
     synchronizing literal is pending (non-ASCII search text or password, server without LITERAL+), deadline included.
     The design must end that wait, and acceptance and a test must cover it.
   - blocking: D3 (deferred unlock) is not proven by TestMalformedFetch: after conn.Close, Logout fails at SetDeadline
     before registerHandler. The deadlock needs an unsolicited FETCH between SetDeadline and registerHandler; say so and
     test it inside the copied package.
   - blocking: risk is high (reader lifecycle and lock), so it needs two critic lanes and later the five-lane panel.
   - notes: critic counts 1,722 non-test lines in go-imap client/, design says about 1,030; panics under ItemsLocker or
     c.locker would stay locked; assert !errors.Is(err, ErrAuthRejected) for the LOGIN case; greeting recovery and the
     error wording untested; upstream client tests are dropped from the copy.
   - the critic confirmed: both panic sites, STARTTLS wait, anchors, importers (connector.go, move.go).
5. EG0128: build, review, test, e2e, deliver as above. EG0125 closes with it.

## Open sessions and agents
none (all critics and lanes have reported)

## Next briefs
none

## Key files
- todo/EG0127.md, todo/EG0128.md, docs/design/EG0128-imap-reader-panic.md, todo/attachments/EG0125/crash_test.go (panic reproduction)
- .worktrees/EG0127: internal/server/server.go (matchPolicyPattern), internal/server/email_policy_test.go, internal/server/email_move_test.go, docs/GMAIL.md
- internal/connectors/email/connector.go, move.go, emailtest/emailtest.go
- C:/Users/<user>/go/pkg/mod/github.com/emersion/go-imap@v1.2.1/client/client.go, write.go, responses/fetch.go
- C:/Users/<user>/.todo/tmp/external_gateway-1f020df5/EG0127/red.log, green.log
- .ai/shared/rules/{core,review-lanes,todo}.md show as modified in the main checkout since before this session: not ours, leave them.
