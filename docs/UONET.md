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
| `uonet.messages` | `last_id` (integer, default 0), `page_size` (1..100, default 50) | `api/Odebrane`, the inbox list; each item gets `pupil` (below) |
| `uonet.message` | `api_global_key` (GUID from the list) | `api/Skrzynki`, then `api/WiadomoscSzczegoly`, full text; gets `pupils` (below) |

Only `uonet.students` has `response.allow_fields`; the other ops return the upstream data as is, on purpose: the e-diary payloads vary (only `pupil` and `pupils` are added to messages, below). `page_size` is limited to 1..100 by policy validation (`min`/`max` in the op), and the connector checks it again.

`date` is `YYYY-MM-DD` on any weekday, default today in Europe/Warsaw; the week is sent as its Monday. The school year is the child's `DziennikRokSzkolny`. The action is the op's `path` (a fixed table in the connector); no path or host value from an agent reaches the upstream.

**Which pupil a message is for (EG0101, design `docs/design/EG0101-uonet-message-pupil.md`).** A parent account has one mailbox per child; `uonet.mailboxes` lists them, each `nazwa` formatted `<parent first last> - R - <pupil surname> <pupil first name> - (<school>)`. Every `uonet.messages` item carries `skrzynka`, the `nazwa` of the mailbox it arrived in, and the gateway adds `pupil`: the third ` - ` part of `skrzynka`, trimmed, verbatim as Vulcan writes it (surname first, e.g. `Kowalska Anna`; a school part holding ` - ` does not shift it). No `pupil` when `skrzynka` is missing, not a string, has fewer than 4 parts or a blank third part, or when the item already has a `pupil` key; other fields are passed through with their values and order. A message sent to several children is listed once, under one mailbox only, so `pupil` then names one of them. `uonet.message` first reads `api/Skrzynki` (a failure there is the call's error, and the message is not opened), then the detail, and adds `pupils`: the pupil parts of the detail's `odbiorcy` entries that are one of the account's own mailboxes, in `odbiorcy` order (other recipients, non-string entries and names without a pupil part are skipped); no such entry, or no `odbiorcy` array, means no `pupils`. Match a pupil to a child by mailbox, not by `uonet.students`: that op masks the names of a child without a school diary (`X****`, `IdDziennik` 0).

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
- e2e for `pupil`/`pupils` (EG0101): call `uonet.mailboxes`, then `uonet.messages` (page with `last_id` until both children's mailboxes are seen) and check that every item whose `skrzynka` is a mailbox `nazwa` has `pupil` equal to its third ` - ` part; then call `uonet.message` only with an `apiGlobalKey` of a list item with `przeczytana: true` (no read side effect) and check `pupils`. If no list item shows `przeczytana`, stop and ask the owner instead of opening an unread message.
- The `X-V-*` headers and the `VParam` token of the web app are not sent (calls succeed without them); if Vulcan starts requiring them, that is a follow-up.
