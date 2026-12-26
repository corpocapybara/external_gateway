---
date: 2026-12-27
author: agent
todos: [EG0130]
branches: [agent/eg0130]
sessions: []
---
# Handover: EG0130 limits for one IMAP response, fixes of review round 1

T below is C:/Users/<user>/.todo/tmp/external_gateway-1f020df5/EG0130 (use it as TEMP, TMP and TMPDIR).

## Done
- Design and refinement passed in critic round 4. State in-review. Branch agent/eg0130, worktree .worktrees/EG0130: d07b713 is the
  first version of the code (reviewed by five lanes), on top of it only the design text for the fixes.
- Owner OK of 2026-12-27 (question answered in chat, "Limit nesting"): the acceptance now says NESTS more than 100,000 lists
  deep, not OPENS; saved in the todo with `todo set` (pending edit, not committed yet).
- The fixes are written but NOT on the branch: T/fix/limit.go, client.go, eg0130_test.go (copies of the files in
  internal/connectors/third_party/go-imap/client/; T/fix/overlay.json runs them). TestResponseLimits, TestLimitBoundaries and
  TestWithinLimits pass with them; no race run, no email or server test yet.
- Live check of d07b713: three attacks (login, fetch, quoted item name) end the master build, the branch build survives with a
  healthy read after each (T/live130/master.txt, new.txt). It has to be repeated on the final code.

Ledger of review round 1 (lanes correctness, scope, design, tests, adversarial):
- C1 blocking: `BODY[{4294967295}]` as an item name allocates 4 GiB in imap.ParseBodySectionName. In T/fix: a name with `{` is
  refused (errName), cases quoted and not.
- D1 major (also scope and adversarial, probe): 33,334 From addresses reach the list count. In T/fix: depth is counted.
- T1 major: the three literal cases of overLimit have no line end, so the parser stops before it allocates and the "allocates
  nothing" check cannot fail. NOT fixed: end them with \r\n and show that the check fails with the literal limit removed.
- T2 minor: early return on l.err in ReadRune is redundant in the tests; the design claims one atom case (second field) fails
  without the sticky error, which nobody has shown. Show it with a mutant or correct the claim.
- T3 minor: no case fails when `name != "FETCH"` is dropped in checkNames: add a non-FETCH response with long strings.
- T4 minor (also correctness): no STARTTLS test through the second reader. T/adversarial/probe_test.go advRun shows a short one;
  the adversarial lane saw the limits hold after STARTTLS.
- T5 minor: no case for a literal length that is no number or over 32 bits. T6 minor: no op-level test of a greeting over a limit.
- Notes handled in T/fix: one owner for the parser (newLimitReader), messages built from the constants, io.ReadFull, EG0130 mark.
- Rejected: SEARCH answers over 16 MiB (design D2, about 2,000,000 mails); `within` 30 s (race build needs it; name it in the
  commit message); todo title narrower than the change; atoms of 0xFF bytes cost about 30 s of one core per 16 MiB, under the
  deadline; l.size reset mutant (equivalent). joinAddresses in email/connector.go is quadratic: outside this todo, for the report.

## Left, in order
1. Copy the three T/fix files into the worktree, fix T1 to T6, gofmt (the checkout is CRLF, git normalises), vet.
2. Tests in parallel parts: client package, the same with -race split by test, email package,
   `-run 'Email|Hotmail|Diag|Sender|Policy' ./internal/server/`. Mutants through an overlay: the depth step for ')', the `{` check,
   the literal limit, the sticky error, the FETCH name check. An unfixed run waits 30 s per case; run the cases in parallel.
3. Live check again on the final code: T/live130/mk.py <worktree> T/live130/new new, build egw-new.exe with the overlay, run
   T/live130/live.exe with LIVE_WS=live0130n and EGW_EXE set, -test.run TestLive130 -test.v. Add an attack with the literal in an
   item name. The overlay for the test binary builds only from the main checkout.
4. Commit, then one review-verifier, description "Code review verifier EG0130 round 2", with this ledger and the diff.
5. `todo move EG0130 reviewed` (lanes correctness,scope,design,tests,adversarial), test evidence test.kind=e2e, announce,
   `todo deliver EG0130 --wait` (the shell must not stand in the worktree), affected tests on master.
6. Report to the owner on EG0129 and EG0130: what changed, what was checked, what is open.

For the report: both need an elevated deploy (deploy/update.ps1), the owner's. EG0129 was delivered as 79619a4 (sender policy per
From address; live check 14 of 14, 6 of 14 failed on master before it). Open notes of EG0129, older than it and unverified on a
real server: a mail with two From header lines (the policy sees only the server's ENVELOPE), a host with a trailing dot missing a
deny pattern; style only: denyMessageByFrom takes (allowed, denied), denySenders the reverse. The owner may archive
local_<session> and local_<session>.

## Open sessions and agents
None. All five lanes have reported. The tests lane may have left its mutation script T/tests/mut/mut.py running.

## Next briefs
Verifier round 2: read-only; the ledger above, the diff of master..agent/eg0130, T/brief.md for paths and rules, the test logs; check
that each fix landed and adds no blocking defect; about 40 tool calls, at most 500 words, ends with "checked: ...".

## Key files
- docs/design/EG0130-imap-response-limits.md (the branch has the current text), todo/EG0130.md
- internal/connectors/third_party/go-imap/client/limit.go, client.go, eg0130_test.go; internal/connectors/email/malformed_test.go
- T/fix, T/live130, T/adversarial/probe_test.go, T/correctness/probe_test.go, T/tests/mut
