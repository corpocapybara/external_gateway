---
date: 2026-12-26
author: agent
todos: [EG0128, EG0125]
branches: [agent/eg0128]
sessions: []
---
# Handover: EG0128 reviewed and tested, only the evidence and the delivery are left; then close EG0125

Owner's task: deliver EG0125 (EG0127 and EG0128) to done and report on all three: final state, what changed, what is open.
Standing orders: no questions about trivial matters; smallest covering tests, no full suite; never sleep to wait.

## Done
- EG0127: delivered (merge c9386adc25), closed.
- EG0128 is `designed` (refine and design round 3 PASS). Branch agent/eg0128, worktree .worktrees/EG0128 clean, head 02e1f5b.
- Code review round 1 on daf7c52, five lanes: scope and tests PASS; correctness, adversarial and design FAIL. Findings:
  a continuation flood during AUTHENTICATE deadlocked the op, each unsolicited `+` left a goroutine, the panic reason went
  only to stderr (lost under the service). All fixed in bb63b11, with tests. Round 2: review-verifier PASS on bb63b11, one
  test-only minor, applied in 02e1f5b.
- Tests on bb63b11: ./internal/connectors/email/, ./internal/connectors/third_party/... (also -race), and
  -run 'Email|Hotmail|Diag' ./internal/server/: all ok; 15 of 15 mutations caught. On 02e1f5b (test file only): the copied
  client package ok with -race -count=3, and the 3 mutations of the changed test caught.
- Live check on bb63b11: e2e 4 of 4 steps, "gateway process alive: True", RESULT PASS (<temp>/e2e-final.log).
- Design D6, D7 and EG0130 (parser nesting overflows the stack, literal size; draft, P2) are on master, not pushed yet.
- todo/attachments/EG0125/crash_test.go has the build tag egprobe on master, so ./... no longer runs it.

<temp> = C:/Users/krzys/.todo/tmp/external_gateway-1f020df5/EG0128

## Left, in order
1. `todo set EG0128 announce="A malformed or hostile IMAP response ends the email op with an error that names the reason; it
   no longer ends the gateway or blocks the op. Exception: extreme list nesting (EG0130)."`
2. `todo move EG0128 reviewed` with review.result=passed, review.head=<full sha of agent/eg0128>,
   review.lanes=correctness,tests,scope,design,adversarial and a note with the two rounds above. The lanes were spawned
   in session 23a314b2-786f-4f51-b4f7-f5bbed809531, which claimed the todo.
3. `todo move EG0128 tested` with test.result=passed, test.kind=e2e, test.head=<same sha>, test.runner=agent, test.steps
   (scratch egw.exe built from bb63b11, production code equal to 02e1f5b, one overlaid line: IMAP without TLS, scripted
   IMAP server; over HTTP: search with `* 5 FETCH` as the answer to LOGIN, to FETCH, in place of a literal's continuation,
   then search on a healthy server) and test.line (4 of 4 steps, process alive; the go test runs above ok).
4. `todo deliver EG0128 --wait`: merges, pushes, removes worktree and branch, closes. If its rebase meets no change in
   the email connector or its callers, no test is rerun.
5. Close EG0125: its only item is that EG0127 and EG0128 are done (`todo rules --section 'States'`, umbrella and
   work_repo=none; it is size S with sub-todos). Then check that master is pushed (git status -sb).
6. Report to the owner. Open for the owner: the elevated deploy (deploy/update.ps1), without which the live services
   have neither fix; EG0129 (several From addresses, draft); EG0130: a hostile IMAP server can still end the gateway
   with millions of nested lists. The older session local_d6d32d74-ab2e-4eb2-837e-5024f72f6a74 could not be archived (pinned or in
   use): the owner may archive it.

## Open sessions and agents
none

## Next briefs
none

## Key files
- todo/EG0128.md, todo/EG0125.md, docs/design/EG0128-imap-reader-panic.md
- .worktrees/EG0128: internal/connectors/third_party/go-imap/client/, internal/connectors/email/malformed_test.go
- .ai/shared/rules/{core,review-lanes,todo}.md show as modified in the main checkout since before these sessions: not ours,
  leave them.
