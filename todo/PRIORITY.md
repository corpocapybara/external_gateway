# Priority list

Every open todo, in the order to take it: priority, then `order`, then id. The ToDo tool rewrites this file
in every todo commit; do not edit it while the tool is available. Without the tool, update it by hand in the
same commit as the todo change (todo rules, section "Without the tool").

## P0

none

## P1

none

## P2

- EG0104 · draft · unset · S — Apply ToDo tool changes to this repo's docs
- EG0115 · draft · server · S — grafana.query: read-only Flux queries on listed Flux datasources
- EG0116 · draft · ops-config · XS — grafana.es: allow the index pattern logs-*
- EG0117 · draft · deploy · S — Gateway deploys outside the EG0114 check: egw-desktop publish and a failed final start in update.ps1
- EG0118 · tested · cli-tools · S — egw-desktop publish checks config and ops with the installed egw.exe first, and a failed elevated action is reported · part of EG0117
- EG0119 · draft · deploy · S — deploy/update.ps1 exits non-zero when a gateway does not come up after the deploy · part of EG0117

## P3

- EG0111 · draft · server · S — Integers above 2^53 in op params lose precision (float64 decode): search_after cursors in msearch and ds_query bodies
- EG0112 · draft · connectors · S — Flaky test: uonet TestRefusalHintLinear fails its timing limit under -race in a full run
- EG0113 · draft · server · S — Dry run and load checks differ between msearch and ds_query (dry run allows a refused msearch index; ds_query does not pin Content-Type)

## Externally blocked

- EG0011 · in-progress · ops-config · M — `jenkins.build_with_params` passes only `PUBLISH`, so a parameterized test job can't be started with chosen image tags · externally blocked: acme automated-tests Draft MR !3508 (branch task/regression-default-tags, b6717327): Set versions falls back to the latest tag for empty tag params; parked by the owner 2026-11-16, not on develop. Re-check item 2 once merged
- EG0002 · draft · ops-config · M — `kibana.search` has no stg/dev `base_url`, and acme's docs call `kibana.*` dead · externally blocked: Kibana prod/dev behind Teleport app access, no route (owner 2026-11-12); same block as EG0001
- EG0009 · draft · connectors · M — No Acme admin-panel connector; agents capture the admin session token from the page · externally blocked: Admin-panel API behind Teleport app access, no route or service credential (owner 2026-11-12)
