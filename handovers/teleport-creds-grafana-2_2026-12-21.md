---
date: 2026-12-21
author: agent
todos: [EG0109, EG0110, EG0001]
branches: [agent/eg0108]
sessions: []
---
# Handover: teleport-creds-grafana-2 (2026-12-21)
Continues handovers/teleport-creds-grafana_2026-12-21.md. EG0001 was split (owner-approved route and ops) into EG0109
(tunnel + grafana.es, M) and EG0110 (grafana.query, S); EG0001 is their parent and closes with the last part.

## Done
- (removed) EG0108 refined (2 rounds), designed (2 rounds, owner signed off the OTP-only window), in-progress on branch
  `agent/eg0108`, worktree `.claude/worktrees/eg0108`. Design: docs/design/EG0108-teleport-stored-credentials.md.
  Commits: fba7164 (helper: stdin password, OTP-only page, 3-attempt cap, redact; new stdin_windows.go/stdin_other.go
  for the console-stdin refusal), 3fb26e0 (connector: Runner.Helper(ctx,args,stdin), pipe + handle list),
  1f0a80a (server: per-cluster secret resolve), f20fc86 (docs).
  Verified by the worker: `go test -count=1` of internal/teleportlogin, internal/connectors/teleport, and
  `-run Teleport ./internal/server/` ok; go vet of those ok; `GOOS=linux go build ./internal/connectors/teleport` ok.
  Worker deviations: console-stdin check in the new stdin_*.go files; successDelay before exit 1; a 4th attempt
  answers "Too many failed attempts."
- EG0109 and EG0110 designed (2 rounds each, owner approved 2026-12-21: supervised tunnel; both ops; raw InfluxQL
  SELECT/SHOW only for grafana.query). Designs: docs/design/EG0109-grafana-teleport-tunnel.md, EG0110-grafana-query.md.
- Master pushed (f2047c4).

## Left, in order
1. EG0108: from the worktree root run `go build ./...`, `GOOS=linux go build ./...`, and
   `go run ./cmd/tools/gotest2junit -race -count=1 ./internal/connectors/teleport/ ./internal/teleportlogin/ ./internal/server/`
   (UNVERIFIED so far); read the diff `git diff master...agent/eg0108`.
2. EG0108 code review: high-risk panel (review-correctness, review-design, review-scope, review-tests,
   review-adversarial on Sonnet; shared brief: todo id, risk high, `git diff master...agent/eg0108`, the design's
   `## Decisions in brief`; never run tsh; cap ~20 calls / 300 words) then review-verifier. Fix, re-verify.
3. EG0108 deploy: elevated deploy following `.scratch/EG0107/deploy.ps1` (owner approves UAC; keep
   `egw.exe.eg0107.bak`); the live `config.<ws>.yaml` teleport envs need `user:` and
   `secret_ref: secret://<ws>/teleport-<env>` (gitignored config, in the main checkout); the owner sets the two
   secrets with egw-admin (never echo them); the owner signs in to dev and prod typing only the OTP;
   `teleport.status` valid:true for both -> record test.kind=e2e; merge --no-ff to master, push, `todo done EG0108 --apply`,
   remove the worktree.
4. EG0109 then EG0110: build each on its own branch/worktree off master after EG0108 is merged (both touch the
   teleport package and executeHttpConnector), review (EG0109 high-risk panel; EG0110 S: correctness+tests lane),
   deploy, live e2e (EG0109: grafana.es prod log hits, netstat 127.0.0.1-only, tsh gone 2 min after; EG0110:
   a metrics frame and the owner confirms the Influx datasource credentials are read-only; find the uid via a
   read-only /api/datasources through the tunnel), merge, push, `todo done`. Then `todo done EG0001`.
   Update `.ai/LOCAL.md` "Grafana and Kibana behind Teleport app access" (route exists). Tell the owner EG0002
   (Kibana, `prod-kibana`) can reuse `teleport_app`; do not widen unasked.

## Open sessions and agents
none (all critics, verifiers and the EG0108 worker finished).

## Next briefs
Review lanes: one shared brief per lane as in "Left" 2; rules file for briefs:
C:/dev/apps/external_gateway/.ai/shared/rules/todo.md (worktrees have no .ai/shared/).

## Key files
- EG0108: internal/teleportlogin/{helper.go,stdin_*.go}, internal/connectors/teleport/{teleport.go,runner_windows.go},
  internal/server/teleport.go and their tests; docs/TELEPORT.md
- EG0109/EG0110: the two designs above; internal/server/server.go (executeHttpConnector, reload block),
  cmd/egw/main.go (program.Stop), internal/policy/registry.go, internal/config/config.go
- .scratch/EG0107/{deploy.ps1,e2e.ps1}, .scratch/grafana-probe/
