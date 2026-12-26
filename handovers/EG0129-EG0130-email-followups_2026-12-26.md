---
date: 2026-12-26
author: agent
todos: [EG0129, EG0130]
branches: []
sessions: []
---
# Handover: EG0129, EG0130 the two email follow-ups the owner asked to deliver

Owner's words on 2026-12-26: "deployed", then "deliver followups": take EG0129 and EG0130 to done, merged and pushed.
Standing orders: no questions about trivial matters; smallest covering tests, no full suite; slow commands split and run
in parallel; probes finish in about a minute.

## Done
- EG0127, EG0128, EG0125 closed and pushed. Owner deployed bfddafa: egw-cc, egw-cm, egw-thp run it, healthz 200 on all.
- Both todos are `draft` with full acceptance; EG0130 has a pushed design (ad16e70). Both are risk high, gui: no;
  EG0129 design: not needed (one sane approach), EG0130 design: needed.
- Refine and design round 1, two lanes (scope, tests): FAIL on both; all findings answered in one rewrite. Dispositions:
  the ledger is in the round 2 agent's prompt (its output file below). Rejected: NIL local part or host dropped by go-imap
  (stated limit, recorded by a test); bare mailbox `a@ok.com` with an empty host; STARTTLS test (emailtest has none).
- Measured: nested lists 100,000 = 32 MiB stack, 2,000,000 = 512 MiB, 4,000,000 = crash; 16 MB of short atoms = 570 MiB;
  critic's probe: one atom of 128 KiB = 13 s.
- Drafts, NOT compiled or run: <temp>/draft/limit.go and eg0130_test.go. No branch or worktree exists yet.

<temp> = C:/Users/krzys/.todo/tmp/external_gateway-1f020df5/EG0130

## Left, in order
1. Read the round 2 report: the last lines of the agent's output file (below). No report there: run the verifier again
   with the same prompt. FAIL: fix, one more verifier round.
2. On PASS move both to refined (refine_review.result, rounds, lanes=scope,tests; note with risk: high (...); gui: no;
   design verdict), EG0129 with design=none to designed, EG0130 to designed with design_review.*. The critics were
   spawned in session a28494b2-05d2-41a1-ab05-a57197a9f36a, which claimed the todos.
3. A branch and worktree each (`todo assign ID --worktree agent/eg0129`, same for eg0130). Not a batch: risk high.
4. EG0130, in client.go of the copied client: fields `limit *limitReader` and `resps *imap.Reader` in Client; in newClient
   after the struct `c.limit = &limitReader{Reader: r}`, `c.resps = imap.NewReader(c.limit)`; in readOnce `c.limit.next()`
   and `imap.ReadResp(c.resps)` instead of `c.conn.Reader`; in its non-parse-error branch close c.conn when
   `c.limit.err != nil`; package comment and `.ai/CONNECTORS.md` name EG0130. Add TestMalformedFetch/nested: the server
   sends `* 5 ` and 100,001 `(` as the answer to FETCH, the error names the lists limit (the test asserts "panic" today).
5. EG0129: a type for the address list in internal/connectors/email whose String and MarshalJSON give today's text joined
   by "; " and which formats an empty local part as @host; used for from, to, cc in searchEntry and ReadMessage, returned
   by fetchMessageID and taken by MoveRequest.CheckFrom (move_test.go calls it too). In server.go filterMessagesByFrom and
   denyMessageByFrom deny when any address is denied by denyResource, an empty list counting as one "" address; both use
   `.(string)` today, which with the new type would yield "" and fail open. Tests as the acceptance names them; docs:
   docs/GMAIL.md policy table (any denied, every one allowed), D4 text in docs/design/EG0124-email-move.md.
6. Tests: the changed packages and importers (email, third_party client, also -race; `-run 'Email|Hotmail|Diag|Sender|Policy'
   ./internal/server/`), and show that the new tests fail without the fix.
7. Review each: the high-risk panel (correctness, scope, design, tests, adversarial, then review-verifier), todo id and lane
   in each description. Live check of each on a scratch gateway, test.kind=e2e (EG0130: 20,000,000 `(` as the answer to
   LOGIN and to FETCH, process alive, a healthy op after; EG0129: a mail with a denied second From in search, read, move).
   EG0128's e2e script went with its temp folder; how to run a scratch egw: `.ai/DEVELOPMENT.md`, and
   `.worktrees/e2e-eg0124.ps1` as a pattern.
8. Evidence, announce, `todo deliver ID --wait` for each, affected tests on master, report to the owner. Open for the owner
   then: another elevated deploy (deploy/update.ps1).
9. Still open in the sidebar: older sessions local_70ada365-56e0-4b41-ae63-34af78ab519b and
   local_d6d32d74-ab2e-4eb2-837e-5024f72f6a74 (archive was refused: pinned or in use); the owner may archive them.

## Open sessions and agents
- Round 2 verifier "Refine and design verifier EG0129 EG0130 round 2 scope tests", agent id a7417bd5f37de5c5c, read-only,
  still running when this was written. Output (JSONL, read only its end):
  C:/Users/krzys/AppData/Local/Temp/claude/86fe8367bba3092f/a28494b2-05d2-41a1-ab05-a57197a9f36a/tasks/a7417bd5f37de5c5c.output

## Next briefs
none

## Key files
- todo/EG0129.md, todo/EG0130.md, docs/design/EG0130-imap-response-limits.md
- internal/server/server.go (denyResource, filterMessagesByFrom, denyMessageByFrom), internal/server/email_move_test.go,
  email_policy_test.go; internal/connectors/email/{connector,move,malformed_test}.go
- internal/connectors/third_party/go-imap/client/{client.go,eg0128_test.go}
- .ai/shared/rules/{core,review-lanes,todo}.md show as modified since before these sessions: not ours, leave them.
