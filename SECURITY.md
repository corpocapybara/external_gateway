# Security Policy

## Security Model

external_gateway is a credential proxy: agents authenticate with a Bearer token,
the gateway resolves the actual upstream credentials from the **Windows Credential
Manager** at runtime, and the agent never sees them.

- **Upstream credentials stay out of config files.** With the default `wincred`
  store they live only in `LocalSystem`'s Credential Manager, namespace
  `egw/<workspace>/<name>`. Credentials that are on disk: `agent-keys.txt` (raw
  agent and admin tokens, gitignored), the machine admin token file, and, with
  the optional `pass` or `keepass` stores, gpg files or a KDBX file whose master
  password is the config key `secret_store.kdbx_secret` in clear text.
- **Agent tokens are hashed.** Config stores `token_sha256` (SHA256 of the bearer
  token). The raw token value is generated once, stored in `agent-keys.txt`
  (gitignored), and cannot be recovered from the config.
- **The admin API is always authenticated (fail-closed).** Every `/admin/*` call
  needs a Bearer token: one whose SHA256 equals `admin_token_sha256`, or the
  machine token the gateway writes to `%ProgramFiles%\external_gateway\admin-token`
  (readable by SYSTEM and Administrators only). With neither, every call is 401.
  Only `GET /admin/` (the endpoint list) needs no token.
- **Cross-tenant isolation.** Every secret resolution enforces that the secret's
  workspace prefix matches the request's workspace. A `secret://globex/...` ref
  cannot be resolved during an `acme` workspace request.
- **Taint tracking.** Resolved secrets are registered in a taint registry, with
  their trimmed, JSON-escaped and URL-encoded forms (secrets of 4 bytes or fewer
  are not tracked). Operation replies, the service log's response preview and
  the string values of audit-logged parameters have them replaced with `***`.
  The audit log's `detail` and `error` fields are not passed through this
  replacement. The audit log also masks parameters whose key looks like a
  credential (`token`, `secret`, `password`, `authorization`, ...) at any depth.
- **PostgreSQL reads are read-only.** Queries run in a `READ ONLY` transaction and are
  parsed to an AST; with `pg_allowed_tables` set, every table reference and a
  deny-list of SQL-executing / server-touching functions are checked (fail closed).
  The deny-list does not cover user-defined or `SECURITY DEFINER` functions:
  restrict those with database grants. The one write path is the `postgres.exec`
  op: a single `DELETE` or `UPDATE` with `WHERE`, only on the environments its
  `env_scope` lists, on `pg_allowed_tables` only, capped by `max_rows` (at most
  1000) and audited with the affected row count and whether it committed.

## Personal data

The gateway forwards whatever the upstream services hold, so requests and replies
routinely carry personal data: mail, chat messages, issue comments, user names
and addresses, database rows, and for the `uonet` connector a school e-diary
(children's grades, attendance and messages). What the gateway itself keeps:

| Where | What it holds | Kept for |
|-------|---------------|----------|
| Audit log (`audit.dir`, `audit_<date>.log`) | Every call's parameters as the agent sent them (mail recipients, subjects and bodies, message text, search text, SQL); only credential-named keys and known secret values are masked. A deny's `detail` and a `postgres.exec` `error` as produced | `audit.retention_days`, default 90; 0 keeps everything |
| Service log (`%ProgramData%\external_gateway\logs\<svc-name>.log`, or `log.file`) | Upstream URLs with their query strings, the first 200 bytes of each http-rest reply taken before `response.allow_fields` is applied, the `user` of basic-auth environments | Rotated files: `audit.retention_days` |
| `feedback.log` (the gateway's working directory; System32 for a service) | The text agents send to `/feedback`, as sent, with the agent id | Never pruned |
| `feedback.todo_repo` (if set) | `/feedback` todos (up to 400 characters) as committed files | The repository's history |
| `worklog-activities.<ws>.json` (next to the deployed config) | Issue keys and summaries of the worklog activity map | Until removed |

There is no filter for personal data in either log or in replies. The controls
that limit it are `response.allow_fields` (the agent's reply only; upstream error
bodies and non-JSON replies pass unfiltered), the workspace policy lists (mail
senders, recipients and mailboxes, Slack channels, Jira projects, tables), and
`audit.retention_days`. Whoever can read `audit.dir` and the service log can
read this data, so restrict both directories to Administrators and SYSTEM;
`deploy/provision.ps1` adds rights on the audit directory and does not remove
the ones it inherits from `%ProgramData%`.

## Accepted risks

- **Re-deploy trusts the checkout** (owner decision, 2026-11-03). egw-desktop's
  elevated Re-deploy runs `deploy\update.ps1` from the checkout with `-File` and
  copies `egw.exe` and the `config.*.yaml` / `operations.*.yaml` files into
  Program Files, where `egw.exe` runs as `LocalSystem`. Anything that can write
  the checkout therefore gets SYSTEM at the next deploy. Embedding the script in
  egw-desktop was tried and reverted: it closed only the script path while the
  binary and configs stayed open, and it added a rebuild after every script
  edit. Don't propose that fix alone; a real fix builds or signs `egw.exe` in
  an admin-only location, and that is the owner's call.

## What is committed

This repository ships **templates and placeholders only**. No real credentials,
hostnames, or customer identifiers are committed. See `.gitignore` for the full
list of ignored patterns (config files, operation catalogs, token files, secrets).
The same goes for personal data: no audit or log excerpts, real names, mail
addresses or account ids in tracked files, todos or commit messages; examples use
`example.com`-style placeholders.

## Reporting a Vulnerability

If you find a security issue, please report it privately by opening a GitHub
Security Advisory or contacting the repository maintainer directly. Do not file
a public issue.

## Supported Versions

Only the latest commit on `master` is supported. There are no release tags or
versioned releases.
