---
date: 2026-12-27
author: agent
todos: [EG0137]
branches: [agent/eg0137]
sessions: []
---
# Handover: EG0137 push hook built, history rewrite still to do

## Done
- Survey of every ref. Remote: master plus two published branches claude/gallant-galileo-f86zxr and claude/keen-ride-t6v8po; no tags, no pull requests, 0 forks. Local only: two old branches (claude/cool-germain-9cb344, hotmail-date-search-peek) and agent/eg0137. No stash. No other session worked in this checkout at the survey.
- No real secret in history: token patterns match only a test fixture (the glpat-LEAK line of internal/server/credential_status_test.go); no agent key and no token hash of the private files occurs in it.
- Found: real workspace and company names in many todos and handovers (about 920 lines, some terms false positives), 44 local user paths, 29 app session ids, more session uuids, a work mail address in 2 files and as author of 7 commits, a machine-local identity on 3 commits, joined name forms the word-bounded terms miss.
- Cause: the todo tool builds its commits with git commit-tree, so the EG0047 commit hooks never see them.
- Hook built and committed on agent/eg0137 (1f39c28, worktree .worktrees/EG0137): kinds.go (user path, session id, token), * at a term edge, pre-push command, install writes .git/hooks/pre-push, README, .gitignore. The whole package's tests passed (two parallel halves); after that only a marker comment in leakcheck.go and the sample term in TestBlobText changed: UNVERIFIED, needs go test ./cmd/tools/leakcheck.
- The rewrite of EG0048 (2026-11-20) left a proven toolkit in C:/dev/_backup/egw-EG0048 (rules.py, prep.py, rewrite.py, check.py, state.py, map.txt, ALLOW.txt); design docs/design/EG0048-history-rewrite.md. git-filter-repo is installed.

## Left, in order
1. Rerun go test ./cmd/tools/leakcheck in the worktree. Append the terms of the private notes file, section 1, to .ai/leakcheck-terms.txt (back it up first; not done yet).
2. Build leakcheck from the branch and run its history scan with the old ALLOW.txt over all refs: read the hits per kind, fix false positives of the kinds (uuid lines, slack examples, private key headers in tests), add the e-mail-field lines to a new ALLOW file, copy that file to .ai/leakcheck-allow.txt.
3. Review of the hook (security-relevant: correctness, tests, design, scope and an adversarial pass; all in parallel, one brief), fix, merge to master LOCALLY. Do not push: the pushed history still leaks, and the push comes with the rewrite.
4. Backup in a new folder C:/dev/_backup/egw-EG0137: git clone --mirror of the main checkout and one of the remote (its two extra branches), a bundle, git bundle verify, fsck.
5. Rewrite in a fresh clone of the mirror that also holds the two published branches: copy the toolkit, extend rules.py (* edges, regex kinds, map of the private notes section 2) and rewrite.py (mailmap of section 3; the author name and main address stay, owner decision of 2026-11-20). Handle the todo files changed since. check.py needs the same rules and must accept the identity change.
6. Check: new leakcheck history scan 0 hits on all refs, check.py counts 0, tip diff only in replaced text, go build and the tests of changed packages (run independent packages in parallel).
7. Independent review of map, scan and diff, with a semantic look at the todos and handovers added since 2026-11-20 for names no pattern finds. Then push all three branches with --force-with-lease per ref, through the new hook; scan a fresh clone of the remote.
8. Move the main checkout with git reset --keep only when master is still the old commit and nobody works there; the three modified .ai/shared files must keep their hashes. Install the hook there (go run ./cmd/tools/leakcheck install). Local old branches and the worktree still hold old history: rewrite or remove them only when their work is on master, else ask.
9. Close EG0137 and report to the owner: what a rewrite cannot remove (old commits by id on GitHub until its garbage collection, a Support request purges them and needs the owner's OK; clones), no secret to revoke, the kept public portal host. File a todo in the ToDo tool's store: its commits skip the repo's commit hooks, and its notes write absolute home paths and session ids.

## Open sessions and agents
none

## Next briefs
none

## Key files
- .scratch/leak/PRIVATE-NOTES.md in the main checkout (gitignored: real names, the map, identities, allow lines); scan scripts and outputs beside it
- cmd/tools/leakcheck/ on agent/eg0137, docs/design/EG0048-history-rewrite.md, C:/dev/_backup/egw-EG0048
- handovers/private-details-history-rewrite_2026-12-27.md (the first note)
