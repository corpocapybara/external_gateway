---
date: 2026-12-21
author: agent
todos: [EG0108, EG0001]
branches: []
sessions: []
---
# Handover: teleport-creds-grafana (2026-12-21)
Owner request after EG0107 was delivered (2026-12-21): "it should now unlock grafana; also pwds and users should be
stored like other credentials and only OTP displayed". Owner chose: Grafana = gateway Grafana ops (EG0001), and
allowed read-only tsh probes as them (`tsh apps ls`, `tsh apps login`, one health request).

## Done
- EG0107 delivered (master 5613aab, origin df66fb9): teleport.status / teleport.login with the login window
  (`egw teleport-login` helper, Edge app window in a kill-on-close job, tsh under ConPTY). Deployed b154d9f; both
  clusters valid until 2026-12-22 ~04:45. Design: docs/design/EG0107-teleport-login.md (D11).
- EG0108 filed (draft, P1, M): stored `user` + `secret_ref` per teleport env, window asks only the OTP, password to
  the helper over a stdin pipe (never a command line). This reverses D11's "password never reaches the service" by
  owner decision.
- EG0001 unblocked (P1), body has the probe results: direct mTLS with the app cert gets a 302 to the Teleport web
  launcher (L7 load balancer ends TLS); `tsh proxy app prod-grafana -p <port>` as the owner works (Grafana 9.5.21,
  `/api/user` = owner via Teleport JWT, datasource `elasticsearch-api`). No Grafana service token needed.
  Probe program: .scratch/grafana-probe (main.go, alpn.go). Tunnel I started was stopped.

## Left, in order
1. EG0108: refine -> design (short; the uonet `user` + `secret_ref` pattern, `internal/config/config.go:126`) -> build
   on its own branch/worktree -> high-risk review panel + verifier -> deploy (elevated `.scratch/EG0107/deploy.ps1`
   pattern; keep `egw.exe.eg0107.bak`; owner approves UAC) -> owner sets the secrets with egw-admin (never echo them)
   -> owner signs in to dev and prod typing only the OTP -> merge --no-ff, push, `todo done EG0108 --apply`.
2. EG0001: refine + design (egw supervises `tsh apps login` + `tsh proxy app <app>` as the desktop user through the
   EG0107 runner, loopback port; ops `grafana.es` via `/api/datasources/proxy/uid/elasticsearch-api/_msearch` and a
   read-only `/api/ds/query`; which apps per env: prod `prod-grafana`, dev not yet listed), owner OK on the design,
   then build/review/deploy/e2e/deliver like EG0108. EG0002 (Kibana) has the same block: `prod-kibana` is listed too;
   mention it to the owner, do not widen EG0001 unasked.

## Open sessions and agents
none (all EG0107 review agents finished; the tsh tunnel was stopped).

## Next briefs
Review lanes as in EG0107: one shared brief per lane (todo id, risk high, `git diff master...<branch>`, design
`## Decisions in brief`), Sonnet lanes + review-adversarial + review-verifier, cap ~20 calls / 300 words, never run tsh.

## Key files
- internal/teleportlogin/{helper.go,pty_windows.go}, internal/connectors/teleport/{teleport.go,runner_windows.go},
  internal/server/teleport.go, internal/config/config.go, docs/TELEPORT.md
- todo/EG0108.md, todo/EG0001.md, .ai/LOCAL.md "Grafana and Kibana behind Teleport app access" (update it: route now exists)
- .scratch/EG0107/{deploy.ps1,e2e.ps1}, .scratch/grafana-probe/
