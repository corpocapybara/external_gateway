# Priority list

Every open todo, in the order to take it: priority, then `order`, then id. The ToDo tool rewrites this file
in every todo commit; do not edit it while the tool is available. Without the tool, update it by hand in the
same commit as the todo change (todo rules, section "Without the tool").

## P0

none

## P1

- EG0134 · draft · ops-config · S — docs/GDOCS.md: a Google project in Testing needs a new sign-in every 7 days; say how to end it

## P2

- EG0104 · draft · unset · S — Apply ToDo tool changes to this repo's docs
- EG0123 · draft · deploy · S — The deploy of operations.acme.yaml refuses hunks that do not belong to the deployed todo
- EG0131 · designed · cli-tools · M — Google sign-in prompt: a notification of External Gateway that stays, with a Sign in to Google button, and a banner above the tabs
- EG0133 · draft · server · S — Expired Google sign-in link shows a page that says so instead of a connection error
- EG0135 · draft · server · M — Workspace page always shows the Google access state, with a button that starts a sign-in · blocked by EG0131
- EG0136 · draft · server · M — API with which an external app opens the Google sign-in in the owner's browser at once · blocked by EG0135

## P3

- EG0132 · draft · cli-tools · S — Remind once when a Google sign-in is still needed after its notification was dismissed · blocked by EG0131
- EG0138 · draft · cli-tools · S — EG0131 desktop check gaps: 60 s toast, 420 px and scrolled banner, message-state captures, Do not disturb priority list

## Externally blocked

- EG0011 · in-progress · ops-config · M — `jenkins.build_with_params` passes only `PUBLISH`, so a parameterized test job can't be started with chosen image tags · externally blocked: acme automated-tests Draft MR !3508 (branch task/regression-default-tags, b6717327): Set versions falls back to the latest tag for empty tag params; parked by the owner 2026-11-16, not on develop. Re-check item 2 once merged
- EG0002 · draft · ops-config · M — `kibana.search` has no stg/dev `base_url`, and acme's docs call `kibana.*` dead · externally blocked: Kibana prod/dev behind Teleport app access, no route (owner 2026-11-12); same block as EG0001
- EG0009 · draft · connectors · M — No Acme admin-panel connector; agents capture the admin session token from the page · externally blocked: Admin-panel API behind Teleport app access, no route or service credential (owner 2026-11-12)
