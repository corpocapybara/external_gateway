---
date: 2026-12-27
author: agent
todos: [EG0130]
branches: []
sessions: []
---
# Handover: EG0130 limits for one IMAP response

## Done
- EG0129 is delivered: merged (79619a4), pushed, closed, worktree and branch removed, affected tests pass on master. Live
  check: 14 of 14 on the branch, 6 of 14 failed on a build of master.
- EG0130: design docs/design/EG0130-imap-response-limits.md and the todo's acceptance are in line and committed. Critic
  rounds 1 and 2 ran; round 2's findings are in the design. State still draft, no branch.
- Shown by a probe on 2026-12-27: a quoted FETCH item name `"BODY[` + 8,000,000 `(` + `]"` ends the process with a stack
  overflow in imap.Message.Parse; without the `]` go-imap refuses it before parsing. 100 names of 8 KiB take 2.4 s.

## Left, in order
1. Verifier round 3 on the design and the acceptance, description "Refine and design verifier EG0130 round 3 scope tests".
2. On PASS: move to refined (refine_review.result, rounds=3, lanes=scope,tests; note: risk: high (availability, connectors);
   gui: no; design: needed), then designed (design_review.* likewise). The round 1 and 2 critics were spawned in sessions
   that claimed the todo (a28494b2-05d2-41a1-ab05-a57197a9f36a).
3. `todo assign EG0130 --to-end --worktree agent/eg0130`; the shell must not stand in the worktree at delivery.
4. Implement in the copied client: Client fields `limit *limitReader`, `resps *imap.Reader`; in newClient after the struct
   `c.limit = &limitReader{Reader: r}`, `c.resps = imap.NewReader(c.limit)`; in readOnce `c.limit.next()` and
   `imap.ReadResp(c.resps)`; after it the FETCH item-name sum (imap.ParseNamedResp, keys at even indexes) before any
   handler; close c.conn on a limit error. Package comment and .ai/CONNECTORS.md "Email Connector" name EG0130.
   The drafts limit.go and eg0130_test.go were never compiled and lack the item-name check and its tests.
   TestMalformedFetch/nested: `* 5 ` and 100,001 `(` as the answer to FETCH; the error names the lists limit.
5. Tests: client package (also -race), email package, `-run 'Email|Hotmail|Diag|Sender|Policy' ./internal/server/`. Show
   that the new tests fail without the fix.
6. Panel (correctness, scope, design, tests, adversarial, then review-verifier), todo id and lane in each description.
7. Live check, test.kind=e2e: a server that answers LOGIN and FETCH with 20,000,000 `(`; process alive, a healthy op after.
   Adapt live/live_test.go and live/mk.py from the temp folder: they build a scratch egw.exe with a build overlay that only
   trusts the fake server's certificate, start it on a free port, set and delete a scratch secret; run the same on a
   build of master to show it fails.
8. Evidence, announce, `todo deliver EG0130 --wait`, affected tests on master, report to the owner for EG0129 and EG0130.

For the final report: another elevated deploy (deploy/update.ps1) is needed for both. Open notes of EG0129, older than it
and unverified on a real server: a mail with two From header lines (the policy sees only the server's ENVELOPE), a host
with a trailing dot missing a deny pattern; style only: denyMessageByFrom takes (allowed, denied), denySenders the reverse.
The owner may archive local_70ada365-56e0-4b41-ae63-34af78ab519b and local_d6d32d74-ab2e-4eb2-837e-5024f72f6a74.

## Open sessions and agents
None.

## Next briefs
Verifier round 3: read-only; the design, todo/EG0130.md, client.go and go-imap v1.2.1's read.go and message.go; PASS or
FAIL with blocking findings and notes; about 30 tool calls, at most 350 words.

## Key files
- docs/design/EG0130-imap-response-limits.md, todo/EG0130.md
- internal/connectors/third_party/go-imap/client/client.go, internal/connectors/email/malformed_test.go
- C:/Users/krzys/.todo/tmp/external_gateway-1f020df5/EG0130: draft/, live/, probe2/ (use it as TEMP, TMP and TMPDIR)
