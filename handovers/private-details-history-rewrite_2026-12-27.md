---
date: 2026-12-27
author: agent
todos: [EG0131]
branches: []
sessions: []
---
# Handover: EG0131 follow-up: rewrite the published history without private details, and a pre-push hook

## Done
- EG0131 is `designed` and pushed (5a74193); nothing of it is left. It is named here only as the origin of this work.
- Finding, told to the owner after that push: the GitHub repository is PUBLIC (checked with `gh repo view`). The push added todo and handover files with local paths that hold the Windows user name, and ids of app sessions. A real workspace name (gateway name and log file name) was already public in todo/EG0131.md and todo/EG0134.md, against the rule in AGENTS.md. A scan of the 18 pushed commits for common token patterns found no secret; older history was not scanned.
- Owner's request (2026-12-27), in their words: "rewrite history, add pre-push git hooks to prevent such failures". That covers the rewrite and the force push it needs on this repository.
- Nothing of the request is started: no survey, no backup, no hook, no rewrite.

## Left, in order
1. Create a todo for this work (cli-tools, P1), without any private value in it: todos are public too. `todo work clear EG0131`: this work does not continue that todo.
2. Survey, read-only: all refs of the remote (`git ls-remote`: branches, tags, refs/pull), local branches, worktrees, stashes, forks and pull requests, `core.hooksPath` and existing hooks, whether git-filter-repo is there. Take the real names from the gitignored .ai/LOCAL.md and config.*.yaml. Scan contents AND commit messages of the whole history on all refs: real workspace names, hosts and URLs, local user paths, session ids, e-mail addresses, tokens. Report counts per kind and file, not the values. A secret in there has to be revoked by the owner: say so at once, a rewrite does not undo it.
3. Backup outside the repo before any rewrite: `git clone --mirror` plus a bundle, checked with `git bundle verify`.
4. Pre-push hook first, so that it guards the rewritten push: in Go (house rule), tracked in the repo, with a one-line install; it scans the content and messages of all commits being pushed, reads the private names from a gitignored file and refuses when that file is missing, names commit and file but not the value. Tests: a refused push per kind, new branch, clean push, deletion. Look first whether a shared guard already does this (C:/dev/shared/claude-shared, C:/dev/_tools) and whether other public repos need it too.
5. Rewrite in a fresh clone, never in the shared checkout: replace the values with the placeholders of AGENTS.md (acme, globex). Check: the scan finds nothing on any ref, and the tree at the tip differs from the old one only in the replaced text; build and the affected tests pass.
6. Other sessions share C:/dev/apps/external_gateway and its worktrees: before the force push list who works there, and plan how the checkout and the worktrees move to the new history without losing the three modified .ai/shared files or anyone's uncommitted work. Do not stash, reset or switch while another session works.
7. Independent review of hook, rewrite map and scan result; then force push with `--force-with-lease`, all rewritten refs. Scan a fresh clone of the remote.
8. Tell the owner what a rewrite cannot remove: old commits stay reachable by id on GitHub until its garbage collection (GitHub Support can purge them), and in forks, clones and refs/pull.
9. The todo and handover tools wrote these files: look for the source of the leak (absolute temp paths and session ids in notes) and fix it there when it is small.

## Open sessions and agents
none

## Next briefs
none

## Key files
- AGENTS.md "Quick reference" (placeholder rule), .ai/LOCAL.md (gitignored: real names), .gitignore
- todo/EG0131.md, todo/EG0134.md, handovers/, docs/design/EG0131-*
