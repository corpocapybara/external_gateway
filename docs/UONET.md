# UONET+ e-diary (edu.gdansk.pl)

Read-only access to the Vulcan UONET+ parent e-diary: grades, attendance, timetable, exams, homework and messages for every child on the account. Connector `uonet` (`internal/connectors/uonet`), design `docs/design/EG0077-uonet-connector.md`.

## Site config

One site, one environment, in `config.<ws>.yaml` (`config.example/config.yaml` has the commented template):

```yaml
sites:
  uonet:
    environments:
      prod:
        base_url: https://uonetplus.edu.gdansk.pl/gdansk   # portal host + symbol
        user: <vulcan-login>
        secret_ref: secret://<ws>/uonet                    # login password
```

- `base_url` must be `https`, its host must have at least three labels and start with `uonetplus`. The first path segment is the symbol (`gdansk`).
- Allowed domain: the base host minus its first label (`edu.gdansk.pl`). The login follows redirects and forms only to that domain and its subdomains; an `http://` URL or an IP literal is refused before any request is sent. The student module is `uonetplus-uczen.<domain>`, the messages module `uonetplus-wiadomosciplus.<domain>`.
- Grant the agent role the ops below (`uonet.students`, `uonet.grades`, ...) and add `config.example/operations.yaml`'s `uonet.*` ops to the workspace ops file.

## Password secret

The password is stored as `egw/<ws>/uonet` in Windows Credential Manager. **Only the owner sets it**, through the desktop app or `POST /admin/secrets` (`{"workspace":"<ws>","name":"uonet","value":"..."}`); an agent never sets or reads it. A secret write and `/admin/reload` drop the cached session and any login backoff.

A login that comes back to the login page (wrong password) is refused and not retried for 60 s per workspace, site and env, so a wrong password is not hammered. The same backoff applies to any login failure after the password was sent (an error page, a 4xx/5xx, a module hop failure, the 2 minute overall login deadline); a failure before that (a transport error, a 5xx on the way to the login page) is not backed off. No 2FA is supported.

## Operations

All ops are `connector: uonet`, `site: uonet`, take `env` (required, as the email ops) and answer with `{"data": ...}` (student module) or `{"mailboxes"|"messages"|"message": ...}` (messages module). `student` is an `IdUczen` from `uonet.students`; omitted, the first child with a school diary is used. An unknown student id, or no child with a school diary, is an error naming the choices.

| Op | Params | Upstream |
|----|--------|----------|
| `uonet.students` | | children with ids, school year, periods (`Okresy`); shaped to those fields |
| `uonet.grades` | `student`, `period` (an `Okresy[].Id` of the child) | `Oceny.mvc/Get`; default period: the one holding today, in a gap the latest that started, before the first the first |
| `uonet.attendance` | `student`, `date` | `Frekwencja.mvc/Get` for the week |
| `uonet.timetable` | `student`, `date` | `PlanZajec.mvc/Get` for the week |
| `uonet.exams` | `student`, `date` | `Sprawdziany.mvc/Get` for the week and school year |
| `uonet.homework` | `student`, `date` | `Homework.mvc/Get` for the week and school year |
| `uonet.mailboxes` | | `api/Skrzynki` |
| `uonet.messages` | `last_id` (integer, default 0), `page_size` (1..100, default 50) | `api/Odebrane`, the inbox list |
| `uonet.message` | `api_global_key` (GUID from the list) | `api/WiadomoscSzczegoly`, full text |

Only `uonet.students` has `response.allow_fields`; the other ops return the upstream data as is, on purpose: the e-diary payloads vary. `page_size` is limited to 1..100 by policy validation (`min`/`max` in the op), and the connector checks it again.

`date` is `YYYY-MM-DD` on any weekday, default today in Europe/Warsaw; the week is sent as its Monday. The school year is the child's `DziennikRokSzkolny`. The action is the op's `path` (a fixed table in the connector); no path or host value from an agent reaches the upstream.

**Side effect:** reading an unread message with `uonet.message` may mark it read on Vulcan's side (owner accepted this, 2026-11-28). Use `uonet.messages` (list) when that matters.

## Errors

A student-module `success: false` answer, malformed JSON, HTML from the messages module, an upstream 4xx/5xx or a response over 8 MiB is an error (`"status":"error"` with the reason, the feedback message when the upstream gave one), never data. An expired session (a redirect, a 401, an HTML answer, or a 409 from the messages module, which the messages host answers to a long-idle session, EG0095) at least 60 s old is logged in again once and the call retried once. A session under 60 s old, or one this call just logged in, that is answered as expired is not logged in again: the call fails with `uonet session expired within 60 s of its login; no new login until it is 60 s old` and the session stays cached, so a site that answers every call that way costs one login a minute, not one per call (EG0078).

## Known limits

Accepted by the owner on 2026-11-30 (EG0078), not fixed:

- **Login host not pinned.** The credential POST goes to the first host that serves the login form, checked only as an `https` host in the allowed domain (the domain itself or a subdomain) that is not the portal or a module host. Any `*.<domain>` host the chain redirects to could receive it. Every hop is `https` with certificate checks, the form action must stay on the page's host, and the domain belongs to the school system. Pinning the host would need a new per-env config field.
- **Public-suffix base not refused.** `base_url` is not checked against a public-suffix list (`golang.org/x/net` is not a dependency), so a misconfigured `https://uonetplus.com.pl/x` would allow every `*.com.pl` host. `base_url` is owner-written config.
- **Reload clears the backoff.** `/admin/reload`, like a secret write or delete, clears the login backoff, as it does for form-session. A reload right after a refused login lets the password be sent again within 60 s. Reload needs the admin token, so the operator who reloads is choosing to retry.

## Checks

- Unit and integration tests: `go run ./cmd/tools/gotest2junit ./internal/connectors/uonet ./internal/connectors/sessioncache`, `go run ./cmd/tools/gotest2junit -run Uonet ./internal/server`. They run against an httptest TLS server standing in for every `*.edu.test` host; the real upstream is not called.
- e2e (live, one login, no retry on a refusal): the owner sets the password secret, the branch build is deployed with `deploy/update.ps1` from a checkout holding the workspace `config.*.yaml` and `operations.*.yaml`, then `uonet.students`, `uonet.grades`, `uonet.timetable`, `uonet.messages` and `uonet.message` are called on the workspace port with its agent token.
- The `X-V-*` headers and the `VParam` token of the web app are not sent (calls succeed without them); if Vulcan starts requiring them, that is a follow-up.
