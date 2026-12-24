# Documentation Index

Lazy-load by reading the file relevant to your task.

| File | What it covers |
|------|---------------|
| `../AGENTS.md` | Agent conventions — build, deploy, secrets, admin API, service lifecycle, architecture |
| `CONNECTORS.md` | Connector architecture — interface, implementations, adding a new connector |
| `DEVELOPMENT.md` | Dev setup — building, debugging, testing, project layout, running the desktop app for the run-app check |
| `OPERATIONS.md` | Operation definitions — YAML structure, params, constraints, response shaping |
| `PITFALLS.md` | Known bugs, Windows/tooling gotchas, hard-won fixes |
| `RULES.md` | Code style, workspace convention, naming rules, deploy conventions |
| `SECRETS.md` | Credential Manager — architecture, secret types, provisioning |
| `../docs/AUTHENTIK.md` | Authentik SSO integration — operations, token setup, API reference |
| `../docs/SLACK.md` | Slack session auth — token extraction, rotation, caveats |
| `../docs/TRELLO.md` | Trello auth — API key + token setup, operations, caveats |
| `../docs/GITHUB.md` | GitHub PAT — classic/fine-grained token setup |
| `../docs/GMAIL.md` | Gmail app password — enabling 2FA, generating app password |
| `../docs/HOTMAIL.md` | Hotmail/Outlook.com XOAUTH2 — Entra app, device-code tokens, config, known issues |
| `../docs/GDOCS.md` | Google Docs OAuth — token acquisition, operations, caveats |
| `../docs/ONEDRIVE.md` | OneDrive / Microsoft Graph OAuth — token acquisition, operations, caveats |
| `../docs/OUTLOOK_CALENDAR.md` | Outlook.com calendar (Graph) — device-code sign-in, config, three ops, idempotent create by key, delete scope |
| `../docs/CLOCKIFY.md` | Clockify time tracking — all operations with examples |
| `../docs/UONET.md` | UONET+ e-diary (edu.gdansk.pl) — site config, password secret, nine read ops, read-flag side effect, e2e |
| `../docs/TELEPORT.md` | Teleport tsh logins — status per cluster, login window (password + OTP) as the desktop user, config, reply shape |
| `../docs/WORKLOG.md` | Jira worklogs (Tempo) — period reports vs Polish working-hours norm, writes, activity map |
| `shared/rules/*.md`, `shared/pitfalls/*.md` | Shared rules and pitfalls (core, todo, review lanes; Windows shell, git), maintained outside this repo |
| `../SECURITY.md` | Security model, accepted risks, what personal data the gateway keeps and where |
| `LOCAL.md` | **(gitignored)** Workspace-specific deployment details, real URLs, tokens |
