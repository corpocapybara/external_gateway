---
date: 2026-12-27
author: agent
todos: [EG0137]
branches: []
sessions: []
---
# Handover: EG0137 hook merged locally, trial rewrite clean, final rewrite and push still to do

## Done
- Hook reviewed by five lanes (correctness, tests, design, scope, adversarial), findings fixed, round 2 by a verifier: no blocking defect, its two notes fixed too (e4c60bb). Tests of cmd/tools/leakcheck pass in two parallel halves; TestCredential* of internal/server passed. Merged to LOCAL master as 6433e4e with --no-ff. NOT pushed and NOT installed in the main checkout: the old leaks at the tip would refuse every todo push. The todo tool does not push by itself while master holds this merge (it refuses non-todo commits).
- The terms of the private notes, section 1, are in .ai/leakcheck-terms.txt (old copy in .scratch/leak/bak).
- Backup C:/dev/_backup/egw-EG0137: mirror-local.git and mirror-remote.git, a bundle of each, bundle verify okay, fsck printed no error. Taken after the merge, so mirror-local has master 6433e4e; mirror-remote has master 7074c70 and the two claude/* branches (b24cbcf, 1370eb6). The rules.py, rewrite.py, check.py, prep.py, map.txt and ALLOW.txt there are the OLD EG0048 ones.
- New kit in .scratch/leak/kit of the main checkout (gitignored): rules.py (terms with *, session ids by shape and by sessions.txt), rewrite.py (identities.txt), check.py (new count: headers), sessions.py, map.txt, ALLOW.txt, identities.txt, run.sh. The self-tests of rules.py and check.py passed.
- Trial rewrite in C:/Users/<user>/.todo/tmp/external_gateway-1f020df5/EG0137/rw (old.git: master 6433e4e, both published claude/* branches, both old local branches; work: the result): leakcheck history 0 hits in 1595 commits, go build ok, 0 path collisions. check.py had NOT finished: its counts are UNVERIFIED (rw/check.txt was empty).

## Left, in order
1. rules.py apply_text lost its early exit for unchanged blobs, so the rewrite took 170 s and check.py over 5 min. Put one back: return data when neither the term pattern nor UUID nor LINK is found in the lowered text. Optionally let check.py read trees through its cat-file process instead of one git ls-tree each.
2. prep.py markers reports one line with a real term and the allow marker: line 13 of todo/EG0096.md in an old commit (the file is not at the tip). The scan and the rewrite both skip marker lines, so read it, and list every distinct marker and ALLOW line of all history, and rewrite any that holds a real name.
3. Copy the kit and the private notes into C:/dev/_backup/egw-EG0137. If master moved past the backup, add a new mirror and bundle beside the first.
4. Rebuild old.git from the current master and the two published branches (as in rw), run run.sh again in the background (its steps run in parallel). Needed: scan 0 hits, every check.py count 0, build ok; check.py diff OLD NEW for master; the three modified .ai/shared files must be equal in OLD and NEW. Go files may differ only where a rule replaced text; run the tests of the changed packages.
5. Independent review of map, scan, check and diff, with a semantic read of the todos and handovers added since 2026-11-20 for what no pattern finds: people, customers, spreadsheet and document ids, host names, build and merge request numbers, pupils. Extend the map and repeat step 4 when it finds something.
6. git ls-remote must still show the three old ids. Push all three branches from work with --force-with-lease=REF:OLD for each, through the new hook (install it in work, or run its pre-push check by hand first: the clone has no terms file of its own). Then clone the remote afresh and scan it.
7. Main checkout: only when nobody works there and master is still OLD: git fetch --prune, git reset --keep to the new master; the three .ai/shared files keep their hashes (sha256 begins b7539f9511b3, 40cc533c7585, f4b489789218). Copy ALLOW.txt to .ai/leakcheck-allow.txt, run go run ./cmd/tools/leakcheck install, make a real push go through it.
8. The two old local branches claude/cool-germain-9cb344 and hotmail-date-search-peek have 0 commits that master lacks; agent/eg0137 is merged. Tell the owner before removing the two old ones: they and the reflog keep the old history on this computer only. Remove the worktree and agent/eg0137 with todo done.
9. Close EG0137 and report to the owner: what a rewrite cannot remove (old commits by id on GitHub until its garbage collection; a request to GitHub Support purges them and needs the owner's OK; clones others made), no secret to revoke, the kept public portal host. File a todo in the ToDo tool's store: its commits skip the commit hooks and its notes write home paths and session ids.

## Open sessions and agents
none (all six review agents reported; the background run of the trial's check.py writes to rw/check.txt, not needed)

## Next briefs
none

## Key files
- .scratch/leak/PRIVATE-NOTES.md (real names, map, identities) and .scratch/leak/kit in the main checkout, both gitignored
- C:/dev/_backup/egw-EG0137 (backup), C:/dev/_backup/egw-EG0048 (the earlier rewrite), docs/design/EG0048-history-rewrite.md
- cmd/tools/leakcheck (prepush.go, kinds.go, README.md)
- handovers/private-details-rewrite-2_2026-12-27.md (the note before this one)
