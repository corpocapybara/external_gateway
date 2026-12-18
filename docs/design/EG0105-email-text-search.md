# EG0105 design: gmail/hotmail.search server-side text search

## Decisions in brief

- D1: the new optional param is `text`; it maps to the IMAP SEARCH key `TEXT` (header + body), not `BODY` (Decisions D1).
- D2: one IMAP SEARCH carries `TEXT` ANDed with `SINCE`/`BEFORE`; the newest 200 matches are fetched, as for a
  date search today; `criteria` keeps filtering subject/From/Sender client-side on those rows (D2).
- D3: the connector entry point becomes `SearchWith(cfg, mailbox, SearchQuery)`; `Search` stays as the newest-50
  wrapper; `SearchDates` is removed and its two callers move over (D3).
- D4: `ValidateSearchText` refuses empty/blank, > 200 bytes, invalid UTF-8 and any control character; it runs
  before dialing. `"` and `\` are allowed: go-imap writes them as IMAP quoted-specials; non-ASCII goes as a
  literal under `CHARSET UTF-8` (D4).
- D5: a NO/BAD to SEARCH stays an op error `searching <mailbox>: ...`; never an empty list (D5).
- D6: read-only is unchanged: EXAMINE, and SEARCH/FETCH of UID, ENVELOPE, FLAGS, INTERNALDATE only (D6).
- D7: Gmail gets plain IMAP `TEXT` (Gmail maps it onto its own word search); `X-GM-RAW` is used only if the live
  check shows `TEXT "43,99"` missing uid 56026/56027, and that switch is recorded here before review (D7).
- D8: the ops yaml declares `text: {type: string, maxlen: 200}` (plus the missing `since`/`before` in
  config.example); the connector check is the guarantee; the server refuses a non-string `text` (D8).
- D9: emailtest gains `FailSearch` and a recorded command log (go-imap server `Debug`), used to prove quoting and
  EXAMINE from the wire (D9).

## Acceptance

Restated from the todo (`todo show EG0105`): `text` on both search ops runs a server-side IMAP TEXT search ANDed
with since/before, newest 200 matches, `criteria` unchanged; the value is one safely quoted search string (quotes,
backslashes escaped; non-ASCII as UTF-8 literal; control chars, blank and > 200 bytes refused before connecting);
a server refusal is an error; read-only; server wiring passes it through; live e2e on egw-<ws> for Gmail Trash
(`43,99` → uid 56026, 56027; no-such text → 0) and Hotmail; docs describe it.

## Anchors

- `internal/connectors/email/connector.go`: `Connector.Search`, `Connector.SearchDates` (becomes `SearchWith`),
  `searchEntry`, `maxSearchResults`; new `SearchQuery`, `ValidateSearchText`, `maxSearchTextBytes`.
- `internal/connectors/email/emailtest/emailtest.go`: `IMAPOptions` (new `FailSearch`), `fetchMailbox`
  (new `SearchMessages` override).
- `internal/server/server.go`: `Server.executeEmailConnector`, its `case "search"`.
- `internal/server/email_auth_test.go`: `hotmailHarness`, `credHarness` (reused by the new server test).
- `config.example/operations.globex.yaml`: `hotmail.search`; `config.example/operations.yaml`: email search op.
- `docs/GMAIL.md` "Known issues"; `docs/HOTMAIL.md` op table.
- go-imap v1.2.1: `SearchCriteria.Text`, `Writer.writeQuotedOrLiteral`, `Client.search` (CHARSET UTF-8 first).

## Decisions

**D1 — `text` maps to IMAP `TEXT`.** RFC 3501 `TEXT` matches header or body, `BODY` only the body. The need is
"find the mail that mentions this amount"; a receipt may carry it in the subject too, so `TEXT` loses nothing a
caller wants and the name `text` says what it does. RFC 3501 defines it as a case-insensitive substring match;
Gmail and Outlook apply their own search engines (word/token match), which the docs state as observed live.

**D2 — one SEARCH, newest 200.** `SearchCriteria{Since, Before, Text: []string{text}}` is sent as one command, so
the server ANDs the keys. Any of `text`/`since`/`before` set takes the search path; the sequence numbers are
sorted and the newest `maxSearchResults` (200) fetched. `criteria` filters the fetched rows as today. With
none set the newest-50 path is unchanged (`SearchQuery.serverSide`: `Text != ""` joins the old
`since`/`before` test).

**D3 — `SearchWith(cfg, mailbox, SearchQuery)`.** `SearchQuery{Criteria, Text string; Since, Before time.Time}`
replaces the growing positional list; callers: `server.go` `case "search"` and `TestSearchDatesRange` (grep
`SearchDates`). `Search(cfg, mailbox, criteria)` stays for the newest-50 callers in tests.

**D4 — validation.** go-imap writes an ASCII string with `strconv.Quote`: for printable ASCII that escapes only `"`
and `\`, which are exactly IMAP's quoted-specials, so the value stays one string. Control characters would come out
as Go escapes (`\n`, `\t`, `\x01`) that are not valid IMAP, and CR/LF could end the command: all refused
(`unicode.IsControl`, which covers C0, DEL and C1). Non-ASCII goes as a `{n}` literal, which can hold anything;
go-imap sends `CHARSET UTF-8` (falling back to US-ASCII only on BADCHARSET). Invalid UTF-8 is refused. Blank
(after `strings.TrimSpace`) is refused, since `TEXT ""` matches every mail. 200 bytes is ample for an amount, an
order number or a phrase. The check runs first in `SearchWith`, before `dialImap`, for a non-empty `Text`.
The value is never trimmed: `TrimSpace` only decides blankness, and leading or trailing spaces go to the server.

**D5 — refusals are errors.** `imapClient.Search` returns the server's NO/BAD as an error; `SearchWith` wraps it as
`searching <mailbox>: <err>` and the server returns it as an op error (as for date searches today). A server that
silently ignores body search cannot be detected; the live checks prove both real servers do search bodies.

**D6 — read-only.** `Select(mailbox, true)` (EXAMINE) is kept; SEARCH sets no flag; the FETCH items stay UID,
ENVELOPE, FLAGS, INTERNALDATE (no body section), so `\Seen` cannot be set.

**D7 — Gmail without X-GM-RAW unless needed.** Gmail documents IMAP `TEXT`/`BODY` as served by its own search
index. Plain `TEXT` keeps one code path for both servers and no Gmail query syntax to escape. The live check
decides: if `TEXT "43,99"` misses uid 56026/56027, the gmail site switches to `X-GM-RAW "\"<text>\""` (a Gmail
exact-phrase query) via a raw criteria field, gated on the `X-GM-EXT-1` capability, and this section is updated.
**Live result 2026-12-18 (decided: plain TEXT, no X-GM-RAW).** On the gateway at the branch build, Gmail Trash
2026-11-27..12-01 `text="43,99"` returned uid 55994, 56026, 56027; `text="43.99"` and a no-such text returned 0;
`text="zamówienie"` (UTF-8 literal) returned the order and newsletter mails. Outlook INBOX 2026-12-10..18
`text="Nominuj"` and `text="nominuj"` (a word only in a quoted-printable body) both returned uid 72599; a no-such
text returned 0. A CR in `text` came back as the op error `text must not contain control character U+000D`.

**D8 — yaml and server.** `text: {type: string, maxlen: 200}` on `hotmail.search`
(`config.example/operations.globex.yaml`), `email.search` (`config.example/operations.yaml`), and `gmail.search` /
`hotmail.search` in the gitignored `operations.<ws>.yaml` and its deployed copy (the registry enforces `maxlen` in
bytes, `internal/policy/registry.go`), so an agent sees the param in `/capabilities`. The two example ops also
declare the `since`/`before` the code has read since EG0099-era date search (pattern `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`),
a stale-example fix. The connector check stays the guarantee for every caller. In `case "search"` a present
`text` must be a string (`text must be a string`) and pass `ValidateSearchText`, so `text=""` is refused rather
than read as absent; an absent `text` keeps today's behaviour. The registry already refuses undeclared params
(`unknown parameter`) and checks declared types and `maxlen`, so the server check is a backstop for direct
callers; `parseEmailDate`'s own `, _` on since/before is out of scope. `email.search` in
`config.example/operations.globex.yaml` gets the same `text`/`since`/`before` lines, so every example email
search op matches the code.

**D9 — test server.** `emailtest.IMAPOptions.FailSearch` makes the `fetchMailbox` wrapper's `SearchMessages`
return an error (go-imap answers it NO). `StartIMAP` sets `server.Debug` to a locked buffer and `IMAPServer.Traffic()`
returns it, so tests assert the raw `EXAMINE`, the absence of `SELECT`/`STORE`, and the quoted `TEXT "a\"b\\c"`.

## Test plan

- `TestSearchText` (`internal/connectors/email`, memory backend; words only in bodies, since the memory backend
  matches headers case-sensitively): body-only word found, also in another letter case; no-such word → 0 rows, no
  error; date range excludes a matching mail outside it; `criteria` narrows text hits; body `a"b\c` found and the
  traffic holds `TEXT "a\"b\\c"`; body `złotych` found; traffic holds `EXAMINE`, no `SELECT`, `STORE` or `BODY[`;
  empty mailbox → 0 rows.
- `TestSearchTextNewest200`: 210 matching mails, no dates → the newest 200.
- `TestSearchTextValidation`: table — "", "   ", "a\rb", "a\nb", "a\tb", "a\x00b", "a\x7fb", "a\u0085b", invalid
  UTF-8, 201 ASCII bytes, a multibyte value over 200 bytes refused; 200 bytes accepted; `AuthAttempts()` stays 0.
- `TestSearchTextServerRefuses`: `IMAPOptions{FailSearch: true}` → error starting `searching INBOX: `.
- `TestSearchDatesRange`: moved to `SearchWith`, unchanged expectations (no-text behaviour unchanged).
- `TestEmailSearchText` (`internal/server`): `executeEmailConnector` with `hotmail.search` + `text` returns the hit;
  a control-character text and a non-string text (number, list) return an error; `hotmailHarness` allows
  `hotmail.search`.
- e2e (manual, recorded test.kind=e2e): the live calls of the acceptance on egw-<ws> running the branch build.

## Not changed

`criteria` semantics; the newest-50 listing without text or dates; `read`, `send`, `list_mailboxes`; email
policy filters (mailbox deny, sender filters run on the rows as before); `internal/policy` code.
