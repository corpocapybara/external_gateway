---
date: 2026-12-25
author: agent
todos: [EG0124]
branches: [agent/eg0124]
sessions: []
---
# Handover: EG0124 gmail.move and hotmail.move, reviewed; merge, owner's elevated deploy and live check left

## Done
- Todo is `designed` (refine 2 rounds, design 2 rounds, both PASS). Design updated on master for every review note.
- Branch `agent/eg0124`, head a32253f6a63e9058f4b80aae6667076b78bf652f, rebased on master, worktree clean.
- Tests on that head: `go run ./cmd/tools/gotest2junit ./internal/connectors/email/... ./internal/connectors/uonet
  ./internal/policy ./internal/server ./cmd/egw/...` -> `918 tests, 0 failed, 1 skipped`; `./internal/config` ok.
- Code review, high-risk panel: round 1 correctness PASS, scope pass, design accept, adversarial PASS, tests "changes
  requested" (2 majors: no test for the server's uid guard, none for a missing source mailbox). All fixed in a32253f,
  with the minors: NIL header section panicked, a malformed header quoted mail content in the error, an id folded
  inside compared unequal. Round 2 review-verifier on a32253f: PASS, no blocking finding. Rejected: a load-time check
  of the destination list (design D5 has the executor refuse it).
- Live source files edited in the main checkout: `gmail.move` and `hotmail.move` in `operations.cc.yaml` after each
  `send`, both granted in `config.cc.yaml` under role `cc-bot` only (diff read: 62 and 2 added lines, nothing else).
  Before the edit both equalled the deployed copies. Backups `config.cc.yaml.eg0124.bak`, `operations.cc.yaml.eg0124.bak`;
  the second is untracked until the branch's `.gitignore` line is merged: do not commit it.
- `.worktrees/deploy-eg0124.ps1` written, NOT run and not syntax-checked: check-config of the new exe against cc, cm and
  thp files, backups `*.eg0124.bak` beside the deployed files, swap, restart, healthz, restore on failure. It expects
  `.worktrees/egw-eg0124.exe`, which is not built yet.
- Session shell is not elevated.

## Left, in order
1. `todo move EG0124 reviewed` (walks in-progress and in-review) with `branch=agent/eg0124`, `review.head` = the branch
   head, `review.lanes=correctness,scope,design,tests,adversarial` (read `todo rules --section 'Review lanes'` first; the
   review spawns are in session 541a1e99-7708-4aa0-957d-7bb7e5ba1800, which claimed the todo).
2. The flow test wants scripted and e2e; the live e2e needs the merged exe deployed. Merge --no-ff into master and push
   (standing approval for Opus), without closing the todo before the live check.
3. Build from master: `go build -o .worktrees/egw-eg0124.exe ./cmd/egw/`. Parse-check the deploy script, and run its three
   `--check-config` calls unelevated. If one is refused, fix before handing it over.
4. The deploy needs elevation. The task says: do not work around it, finish the rest and give the owner the exact command
   (the script, run from an elevated PowerShell). `.ai/LOCAL.md` also describes a `Start-Process -Verb RunAs` way that
   shows the owner a UAC prompt; the brief for this task prefers the command.
5. After the deploy, live check with the cc agent token (`agent-keys.txt` or env `EGW_CC_TOKEN`; never print it), port
   8445: `list_mailboxes` shows `[Gmail]/Kosz` and `Deleted`; per site a fresh search, one `.move` with a wrong
   `message_id` for a listed uid that has a Message-ID, answer "message_id does not match ..."; search again still lists
   the uid. Print only status, error and uid, no mail contents. Record as `test.kind=e2e`. Never a right `message_id`.
6. Deploy-log entry in `.ai/LOCAL.md`, `todo done EG0124 --apply`, drop worktree and branch.
7. Write the final contract, commit and open points into the contract note (path under Key files). Points for the caller:
   - test `status`, not the HTTP code; missing param, bad uid or other destination is 403 `rule:"validation"`;
   - white space and folding in `message_id` do not matter, anything else must match; a mail without a Message-ID
     header (or with a malformed one) can never be moved, so the caller must leave it in place;
   - after a lost reply repeat the call: "not found" means it was moved;
   - "was copied to" or a connection error at "copying uid" can leave a second copy in the trash when repeated;
   - "moved" can be wrong if another client removed the mail in the same moment;
   - the real MOVE on Gmail and Outlook is first exercised by the caller.
8. Two older defects found by the reviewers, not part of EG0124, to file as one todo or two (none filed yet):
   - `matchPolicyPattern` uses `filepath.Match`, where `[Gmail]` is a character class: `[Gmail]/*` matches no Gmail
     folder although `docs/GMAIL.md` says it does, so such a deny entry fails open (no list is set in cc today).
   - go-imap v1.2.1 `client/client.go:441` indexes `fields[1]` unchecked: an untagged `* 5 FETCH` from a hostile server
     panics the reader goroutine and the gateway. Reproduced in `.scratch/EG0124/crash_test.go` of the worktree.

## Open sessions and agents
- No agent is running; no linked side session. The Watchdog calls of this session were approved and used.
- The earlier sessions' Watchdog calls a-20261225-095140-ec87 and a-20261225-092654-b7fa were not looked at.
- finanse sessions local_215814eb-215a-4b6a-82d8-25dafc60afc1 and local_de85cfce-9c54-458f-ba64-60aefce66674 are the
  caller's: never archive them.

## Next briefs
- No further review lane is needed unless code changes. A Bash call that reads `config.cc.yaml`, the deployed folder or
  paths outside the repo may be held for the owner in Watchdog.

## Key files
- `docs/design/EG0124-email-move.md`; `.worktrees/deploy-eg0124.ps1`; in the worktree `internal/connectors/email/move.go`.
- Contract note: `C:/Users/krzys/AppData/Local/Claude-Data/claude_pzs8sxrjxfjjc/side-session-notes/local_d6ca2669-1fd3-4f29-b77f-a5643022de97/EG0124-move-contract.md`.
- The uncommitted `.ai/shared/rules/*.md` in the main checkout are not ours. leakcheck refuses commits naming the live
  workspace.
