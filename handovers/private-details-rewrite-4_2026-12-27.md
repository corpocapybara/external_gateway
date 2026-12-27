---
date: 2026-12-27
author: agent
todos: [EG0137]
branches: []
sessions: []
---
# Handover: EG0137 kit fast and checked, map extended by reviews, last rebuild and push still to do

## Done
- Nothing pushed. The remote still shows the three old ids: master 7074c70, claude/gallant-galileo-f86zxr b24cbcf, claude/keen-ride-t6v8po 1370eb6.
- Kit (.scratch/leak/kit) made fast: substring pre-filter in rules.py, cached tree reads in check.py and prep.py. A whole run.sh takes 2 min 20 s (was over 10 min). A marker line that holds a real term is now rewritten (the one case was todo/EG0096.md line 13 in an old commit); every distinct marker and ALLOW line of history was listed and read (kept.py), none other holds a name. Self-tests of rules.py and check.py: 0 failures before the last map additions.
- Backup: mirror-local-2.git and .bundle (master 93aface, bundle verify okay) beside the first ones in C:/dev/_backup/egw-EG0137; kit-EG0137 and the private notes copied there (BEFORE the last map additions).
- Run rw3 in C:/Users/<user>/.todo/tmp/external_gateway-1f020df5/EG0137/rw3 (old.git = master 93aface plus both published claude branches; work = result): scan 0 hits in 1596 commits, all 8 check.py counts 0, build ok, 0 collisions. The three modified .ai/shared files are equal in old and new HEAD (checked on rw2). go test of internal/policy and cmd/tools/leakcheck passed on rw2.
- Semantic review by five readers of the prose since 2026-11-20 and of every other distinct word of history: the finds (document ids, a cloud project id, object ids, the e-diary login, a tunnel name, an index code, the client's service and table names) are all in map.txt and most in .ai/leakcheck-terms.txt. The service, table, flag and app names at the end of map.txt were added AFTER run rw3, so they are not applied yet.
- Judged and kept: bare ticket, merge request and build numbers, local folder names under C:/dev, the school portal host and city, placeholder pupils' names, the prod-alfa test value, agent names ending in -tcg, the Jenkins job path, custom field numbers.

## Left, in order
1. Method review: read the report of the agent named below. Its brief: independent substring search, session ids, tokens, ALLOW lines, tip diff, mockup.png. If it cannot be read, launch it again on the new result; no push without its PASS.
2. The todo tool commits this note to master, so rebuild old.git first: fetch the current master of the main checkout into rw3/old.git (git -C rw3/old.git fetch MAIN +master:master). Add a third mirror and bundle of the main checkout to the backup and copy the kit, map and private notes there again. rules.py --selftest, then sh .scratch/leak/kit/run.sh C:/Users/<user>/.todo/tmp/external_gateway-1f020df5/EG0137/rw3 in the background (TEMP, TMP, TMPDIR set to the EG0137 temp folder). Needed: scan 0, 8 counts 0, build ok; kept.py on work shows no line starting with !; check.py diff for master; the three .ai/shared blobs equal. Do no todo command between this rebuild and step 5: each one commits to master.
3. In rw3/work run the tests of the packages whose files differ from the old tip: internal/policy, internal/server, internal/connectors/uonet, cmd/tools/leakcheck, and any other that the tip diff shows (in parallel, literal cd into work). A short independent look at the diff between the rw2 and the new result covers the map lines added since.
4. git ls-remote must still show the three old ids. The clone has no terms file: copy .ai/leakcheck-terms.txt, and ALLOW.txt as .ai/leakcheck-allow.txt, into work/.ai (both gitignored), and add the hosts of the main checkout's config files or copy those files too (gitignored; remove the copies afterwards). Install the hook in work, then push the three branches with --force-with-lease=REF:OLD for each (the owner's request covers this force push). Clone the remote afresh and run leakcheck history -root MAIN -allow ALLOW.txt there: 0 hits.
5. Main checkout: only when nobody else works there and master is still the OLD tip that was rewritten: git fetch --prune, git reset --keep to the new master; the three modified .ai/shared files keep their hashes (sha256 begins b7539f9511b3, 40cc533c7585, f4b489789218). Copy ALLOW.txt to .ai/leakcheck-allow.txt, go run ./cmd/tools/leakcheck install, make a real push go through the hook (the next todo commit will do).
6. The old local branches claude/cool-germain-9cb344 and hotmail-date-search-peek have 0 commits that master lacks: tell the owner before removing them. Worktree and branch agent/eg0137 go with todo done (EG0137 is still in state draft: its fields and flow records must be filled first).
7. Close EG0137 and report to the owner: what a rewrite cannot remove (old commits stay reachable by id on GitHub until its garbage collection, and todos and handovers quote old ids; only a request to GitHub Support purges them, which needs the owner's OK; clones others made), no secret to revoke (only an 8-character start of one agent token was public), what was kept on purpose. File one todo in the ToDo tool's store: its commits skip the commit hooks and its notes write home paths and session ids.
8. Archive the session before this one, too: its first archive was refused because it still had live work; its id is in the prompt.

## Open sessions and agents
- agent ae7f502c7172c471b (method review of rw2, read-only, no changes): report not in yet; output file C:/Users/<user>/AppData/Local/Temp/claude/86fe8367bba3092f/<this session's id>/tasks/ae7f502c7172c471b.output

## Next briefs
none

## Key files
- .scratch/leak/PRIVATE-NOTES.md, .scratch/leak/kit (rules.py, rewrite.py, check.py, prep.py, run.sh, map.txt, ALLOW.txt, identities.txt; kept.py, show.py, tok.py for looking), all gitignored
- C:/dev/_backup/egw-EG0137 (backup), docs/design/EG0048-history-rewrite.md
- cmd/tools/leakcheck (prepush.go, README.md)
- handovers/private-details-rewrite-3_2026-12-27.md (the note before this one)
