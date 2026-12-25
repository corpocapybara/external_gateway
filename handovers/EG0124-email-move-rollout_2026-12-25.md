---
date: 2026-12-25
author: agent
todos: [EG0124]
branches: [agent/eg0124]
sessions: []
---
# Handover: EG0124 gmail.move and hotmail.move, code done, reviews and live rollout left

## Done
- Branch `agent/eg0124` (worktree `.worktrees/EG0124`), head c8a2e70: connector, server `case "move"`, test-server
  switches, example ops and config, docs, tests. Green on the last code: `go test ./internal/connectors/email/...` and
  `./internal/server -run 'TestEmail|TestExample'`. Green before the last small edit to move.go and two test files:
  `./internal/policy`, `./internal/config`, `./cmd/egw-desktop`.
- Design on master, updated after each critic. The todo is still `draft`; its acceptance is unchanged since the last handover.
- Critics: refine scope r1 FAIL, r2 verifier PASS. Design scope r1 FAIL, r2 verifier PASS. Refine tests r1 FAIL,
  2 blocking: (1) no proof of a real move: the suggested self-sent mail was rejected because the task's brief forbids
  moving or sending real mail; instead a mail without Message-ID got its own error, so the live mismatch error proves
  capability, read-write SELECT and header parsing, and `list_mailboxes` proves the trash names; (2) no check for "no
  other role": added to the Test plan.
- Refine tests r2 verifier PASS (two notes: take the live uid from a search made just before, search lists only the
  newest 50; a retry after a failed UID EXPUNGE can copy the \Deleted flag along).
- Design tests r1 FAIL, 2 blocking, both already in the committed design text 8e066b4 (grants check; the Live line
  demands the mismatch error), not yet verified. Its notes, open: D7 should say "may still be in the source" when the
  connection drops; no test drops the connection or repeats a move; the 30 s write limit makes lost replies realistic;
  D3's race can answer "moved" though another client moved the mail elsewhere; no test loads the example `gmail` site;
  the fake sends no untagged EXPUNGE; a multi-address From is matched as one string, as in `read`.
- Other open notes: the dry run does not run the executor's loose-definition refusal (the move itself
  is refused); a missing or multiple From behaves as in `read` (same function).

## Left, in order
1. `todo move` to refined (refine passed: rounds 2, lanes scope,tests; note parts `risk: high (new public op that changes
   mail; server bucket)`, `gui: no`, `design: needed (public API)`). Settle the design tests notes above in one rewrite,
   then one `Design verifier EG0124 tests` round 2; on PASS move to designed.
2. High-risk code review of `git diff master...agent/eg0124`: correctness, scope, design, tests, adversarial (agents
   `review-*`, todo id in the description), then review-verifier. Rebase onto master, affected tests, then merge.
3. Live files, not touched yet and no backup made yet. Checked today: `config.cc.yaml` and `operations.cc.yaml` equal
   the deployed copies in `C:/Program Files/external_gateway/cc/`. Back both up as `*.eg0124.bak` (check they are git-ignored),
   put `gmail.move` after `gmail.send` and `hotmail.move` after `hotmail.send` in the ops file (copy the blocks from
   `config.example/operations.globex.yaml`), and grant both after the send ops in role `cc-bot` only. No email policy
   list is set in cc, so nothing there blocks a move.
4. Deploy: the shell's elevation was not checked. A script limited to `egw.exe` and the cc files is preferred over
   `deploy/update.ps1`, which also copies thp files that may hold undeployed hunks (`.ai/LOCAL.md` deploy log, and
   just above it a way to raise one UAC prompt). `.worktrees/deploy-eg0095.ps1` is an example. All three services share
   `egw.exe`: first run the new exe's `--check-config` against the deployed cm and thp files and the new cc files.
   Without elevation give the owner the exact command.
5. Live: `list_mailboxes` shows `[Gmail]/Kosz` and `Deleted`; one wrong-`message_id` call per site answers the mismatch
   error; search still lists the uid. Then `todo done` or `todo deliver`, deploy-log entry in `.ai/LOCAL.md`.
6. Final contract, commit and open points into the contract note, also: the real MOVE is first exercised by the caller,
   and repeating after a halfway failure can leave a second copy in the trash.

## Open sessions and agents
- No agent is running.
- Watchdog call held for this session, undecided, read-only and no longer needed: a-20261225-095140-ec87 (cc config,
  contract note, listing of the deploy folder). The design critic says it withdrew its own, a-20261225-095154-ba4c.
  Remove with `C:/dev/shared/watchdog/dist/Watchdog.exe approvals remove <id>`. The previous handover's
  a-20261225-092654-b7fa was not dealt with either.
- The first EG0124 session local_8b4b2947-5cb3-4cde-8bed-7d713265ed40 could not be archived: the app keeps it (pinned
  or in use). The user can archive it from the sidebar.
- The caller's work now shows as finanse sessions local_215814eb-215a-4b6a-82d8-25dafc60afc1 and
  local_de85cfce-9c54-458f-ba64-60aefce66674 (FI0064). Not ours: never archive them. The contract note stays where it is:
  `C:/Users/krzys/AppData/Local/Claude-Data/claude_pzs8sxrjxfjjc/side-session-notes/local_d6ca2669-1fd3-4f29-b77f-a5643022de97/EG0124-move-contract.md`.

## Next briefs
- Critics and lanes: Read, Grep and Glob only where possible; Bash with a `cd` outside the repo was held for approval.

## Key files
- `docs/design/EG0124-email-move.md`; in the worktree `internal/connectors/email/move.go`, `move_test.go`,
  `emailtest/emailtest.go`, `internal/server/server.go` (`case "move"`), `internal/server/email_move_test.go`.
- leakcheck refuses commits naming the live workspace; `.ai/shared/rules/*.md` edits in the main checkout are not ours.
