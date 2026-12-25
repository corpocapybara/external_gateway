---
date: 2026-12-25
author: agent
todos: [EG0126]
branches: [agent/eg0126]
sessions: []
---
# Handover: EG0126 /feedback runs todo.exe instead of python todo.py

## Done
- Branch agent/eg0126, worktree C:/dev/apps/external_gateway/.worktrees/EG0126, commits a19dd25 and d1bf7ef (not merged, not pushed). State in-review.
- feedback.todo_python removed (an old config's key is ignored); todo_tool is run directly for `new` and `commit`; a tool that does not run logs a warning, then the built-in writer files the todo; children get TODO_CLI_RESTARTED=1, because `go` is on the machine PATH and a stale todo.exe would otherwise rebuild itself as SYSTEM inside the 30 s limit. Docs, config.example and AGENTS.md updated.
- Probe on throwaway stores, service-like env without python: todo.exe and todo.py gave the same exit codes, `<ID> created: ` line and file.
- Refine critic round 1 PASS. Feedback tests pass on d1bf7ef; importers (cmd/egw, egw-admin, egw-desktop, internal/config, policy, tokencheck) passed on a19dd25, and only a test file changed since.
- Tests lane round 1 FAIL, 2 blocking: (1) folder as todo_tool untested: fixed in d1bf7ef, with its notes 3 and 4; note 5 (warning cause not asserted) left open. (2) the committed .ai/shared/rules/todo.md:9 still names todo.py: not fixed here, the uncommitted kit sync in the main checkout (not ours, leave it) already removes it.
- Rollout, new binary with old config: loads; todo.py cannot start as an exe, so the built-in writer files the todo with a warning. Old binary with new config: validation refuses it (todo_python missing). update.ps1 checks the configs against the new exe and copies exe and configs together.

## Left, in order
1. Run the correctness lane anew (round 1 never reported), then one verifier for round 2 (ledger above).
2. e2e, acceptance 5: held for the owner as Watchdog a-20261225-140002-f552, undecided. Do not run it another way before the owner decides. That call also holds two sed edits already in the branch; still needed from it: build egw.exe and run e2e.py. The held call itself writes e2e.py, so the file does not exist yet. It starts egw on 127.0.0.1:18997 against the throwaway store store-go in the todo's temp folder.
3. Acceptance 6 (frozen): its git grep is only clean once the kit sync of .ai/shared/rules/todo.md is committed. If it still is not at delivery, that is the owner's call.
4. Record evidence, move to tested, merge --no-ff, push, close the todo (repo todo rules).
5. After the merge: in the git-ignored config.thp.yaml, config.cc.yaml and config.cm.yaml of the main checkout set todo_tool to C:/dev/shared/todo/server-go/bin/todo.exe (backslashes, as the other paths there) and drop todo_python. Never print their secrets.
6. Ask the owner about the deploy: deploy/update.ps1 in an elevated shell; it restarts egw-thp, egw-cc and egw-cm. No edit in C:/Program Files/external_gateway and no restart without their OK. If it runs, check that the three services are up on the new config.
7. One SendMessage to local_7a45fbb5-fe9b-4f79-b9f6-78c13b6f3ae7: merge commit, deploy state, what is unverified (a real /feedback run under LocalSystem). TD0975 may proceed only once the installed services use the exe.

## Open sessions and agents
- Agent ab9f512adc3332e43 (Review EG0126 correctness, read-only) of the old session: stopped at a Bash permission prompt, no report. Output file: C:/Users/krzys/AppData/Local/Temp/claude/86fe8367bba3092f/505d153c-34dc-401b-93e4-809be25258a5/tasks/ab9f512adc3332e43.output
- The old session's background wait on Watchdog a-20261225-140002-f552 ends with that session; the held item stays in Watchdog.
- local_7a45fbb5-fe9b-4f79-b9f6-78c13b6f3ae7 owns TD1060 and waits for the final message. local_58f07667-cd08-407a-aa7c-62fd0dfd2490 started the old session.

## Next briefs
none

## Key files
- internal/server/feedback_todo.go, internal/server/feedback_todo_test.go, internal/server/feedback_test.go
- internal/config/config.go, internal/config/feedback_test.go
- C:/Users/krzys/.todo/tmp/external_gateway-1f020df5/EG0126/ (probe.py, server.log, importers.log, store-go)
