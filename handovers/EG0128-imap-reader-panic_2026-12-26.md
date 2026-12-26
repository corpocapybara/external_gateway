---
date: 2026-12-26
author: agent
todos: [EG0128, EG0125]
branches: [agent/eg0128]
sessions: []
---
# Handover: EG0128 go-imap reader panic, last open part of EG0125

Owner's task: deliver EG0125 (EG0127 and EG0128) to done: review lanes, tests, --no-ff merge to master, push, todo closed,
worktree and branch removed; then report each todo's final state, what changed, what is open.
Owner's standing orders: no questions about trivial matters; functionality before parity or polish; the smallest set of
tests that covers the changed code and its callers, no full suite; never sleep to wait; run independent slow steps in
parallel in one call, scripts finish in about a minute, without dropping any check.

## Done
- EG0127: delivered. Merge c9386adc25 on master, pushed, closed, branch and worktree removed. Five lanes and the
  verifier passed, 15 named tests, live check 10 of 10 on a scratch gateway. The live services get it with the owner's
  next deploy.
- EG0128: todo body, acceptance and design rewritten (design on master, e938db0). State is still draft.
- EG0128 premise: one bad line as the answer to LOGIN ended a scratch egw.exe on 7ad9ee5 (index out of range); both
  hangs shown by probe/probe_test.go in the todo's temp folder.
- EG0128 code, branch agent/eg0128, worktree .worktrees/EG0128, clean: c093e76 (unmodified copy of go-imap v1.2.1 client),
  758129f (patch, connector imports, tests). On 758129f's content: go vet ok; the copied package's tests ok, also with
  -race, as are the email connector's new and nearby tests. The whole email package and the server's
  'Email|Hotmail|Diag' tests passed before the last change (New's deadline reset and closed error): rerun them once.
- Refine and design round 2, tests lane: FAIL with 5 blocking findings, all answered in code, tests, design and
  acceptance (ledger: critic-tests-round2.md in the temp folder). Not yet verified by a critic.

## Left, in order
1. Read the scope critic's report (see Open sessions and agents). Apply its findings in one rewrite.
2. Run the mutation check, never run so far: python -X utf8 <temp>/mut.py <temp>/mut . Each of its 8 mutations must exit 1.
   nil-check and no-watcher matter most.
3. Round 3: one verifier, named "Refine and design verifier EG0128", with both ledgers and the design diff. On PASS move to
   refined and designed (lanes scope,tests; risk: high (concurrency); gui: no; design: needed).
4. Code review, high-risk panel on the branch head: correctness (security focus), tests, scope, design, adversarial in
   parallel, then review-verifier. Lanes review the patch commit; c093e76 is an unmodified copy.
5. Tests on the final head: ./internal/connectors/email/, ./internal/connectors/third_party/..., and
   -run 'Email|Hotmail|Diag' ./internal/server/, as parallel runs.
6. Live check (test.kind=e2e): python -X utf8 <temp>/e2e/e2e.py C:/dev/apps/external_gateway/.worktrees/EG0128 panic .
   It builds a scratch gateway with one overlaid line (IMAP without TLS), sets and removes its own three secrets
   (egw/e2edeny, e2eallow, e2eopen, name mail), and must print RESULT PASS and "gateway process alive: True".
7. docs: .ai/CONNECTORS.md could name the copied package in one line (not done; check first).
8. announce, move to tested, todo deliver EG0128 --wait, then close EG0125 (its only item: EG0127 and EG0128 are done).
9. Report. Open for the owner: the elevated deploy (deploy/update.ps1); EG0129 (several From addresses, draft).

<temp> = C:/Users/krzys/.todo/tmp/external_gateway-1f020df5/EG0128

## Open sessions and agents
- Agent a268d0180c1cae6d5 "Refine and design critic EG0128 scope" (read only) had not reported when this was written. It was
  told to write its report to C:/Users/krzys/.todo/tmp/external_gateway-1f020df5/EG0128/critic-scope-round2.md . Its output
  file: C:/Users/krzys/AppData/Local/Temp/claude/86fe8367bba3092f/47abe4c1-35f9-42be-9511-b2c808c4be4a/tasks/a268d0180c1cae6d5.output
  (a full transcript: read only its end). If neither holds a report, run that critic again.

## Next briefs
none

## Key files
- todo/EG0128.md, todo/EG0125.md, docs/design/EG0128-imap-reader-panic.md
- .worktrees/EG0128: internal/connectors/third_party/go-imap/client/client.go, eg0128_test.go;
  internal/connectors/email/connector.go, move.go, malformed_test.go
- .ai/shared/rules/{core,review-lanes,todo}.md show as modified in the main checkout since before these sessions: not ours,
  leave them.
