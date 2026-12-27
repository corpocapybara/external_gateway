# EG0137 report to the owner (2026-12-27)

- Published: master and the two `claude/*` branches were rewritten and force-pushed. A fresh clone of the remote scans clean: 0 hits in 1597 commits.
- What the rewrite cannot remove: GitHub still serves the old commits to anyone who has an old commit id, until it collects them. Only GitHub Support can purge them on request; that request needs the owner's OK. Clones made by others keep the old history; GitHub shows 0 forks and 0 pull requests.
- Secrets to revoke: none. The scans and reviews found no complete token or password; the only trace was the first 8 characters of one agent token.
- Kept on purpose: the author name and address, the public school portal host and city, bare ticket and build numbers, generic parameter and database names, a few 8-character session id starts that lead nowhere.
- The old history lives on only in the backup outside the repo, and in the two old local branches and the reflog of the main checkout.
