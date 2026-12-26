# EG0128 design: a malformed FETCH must not panic the gateway

## Decisions in brief

- D1: the email connector uses a copy of go-imap v1.2.1's `client` package, kept in
  `internal/connectors/third_party/go-imap/client`, with one patch; every other go-imap package stays the module's (D1).
- D2: the patch makes the reader treat any panic while it reads or handles one server response as a broken connection:
  it closes the connection and stops, so the waiting command returns "imap: connection closed" (D2).
- D3: the handler lock is released by `defer`, so later calls on that client (LOGOUT) cannot deadlock (D3).

## Acceptance

Restated from the todo: an untagged `* 5 FETCH` without a field list, sent as the answer to LOGIN or to the op's FETCH,
gives that op an error; the process survives and an op on a healthy server afterwards succeeds.

## Anchors

- `internal/connectors/email/connector.go`: `dialImapOnce`, `imapAuthRejected`, `Connector.ReadMessage`.
- `internal/connectors/email/move.go`: `runUID`, `fetchMessageID` (import path only).
- go-imap v1.2.1 `client/client.go`: `Client.readOnce`, `Client.reader`, `Client.handle`, `Client.handleUnilateral`,
  `Client.execute`; `client/cmd_any.go`: `Client.Logout`; `responses/fetch.go`: `Fetch.Handle`.

## Decisions

**D1 - a copy of one package.** The panic happens in a goroutine that go-imap starts, so a `recover` in our code cannot
catch it. v1.2.1 is the last v1 release, so there is no upgrade within v1. Options:

| Option | Covers | Cost |
|---|---|---|
| Copy of `client` with a patch (chosen) | every panic in the reader, `responses` and parser included | about 1,030 copied lines, no module change |
| `replace` with a fork of the whole module | the same | the whole module in the repo, or a fork to host |
| Own response handlers through `Client.Execute` | only while such a command runs, not LOGIN or between commands | small, leaves the hole |
| Filter on the `net.Conn` | only the lines it knows; sees ciphertext after STARTTLS; must track literals | small, fragile |
| go-imap v2 | unknown | still beta; rewrite of the connector and its test server |

The copy holds the package's non-test files and the MIT LICENSE. Patched places carry an `EG0128` comment, and the
package comment names the origin, version and patch.

**D2 - recover, not a length check.** Checking `len(fields)` in `Client.handleUnilateral` would leave the same index in
`responses.Fetch.Handle`, which is outside the copy, and any other unchecked access. `Client.readOnce` recovers instead,
closes the connection and returns "not connected" with an error naming the panic value (never the response, which can be
mail content). `Client.reader` then closes `loggedOut`, on which `Client.execute` returns its closed error. During the
greeting the same error comes back from `New`. The connection is not kept: after a panic the state of the handlers is
unknown. `imapAuthRejected` sees `LoggedOut()` closed, so a LOGIN that ends this way does not count as refused
credentials.

**D3 - the lock.** `Client.handle` holds `handlersLocker` while a handler runs and unlocks it by hand on each return. A
panic would leave it locked, and the deferred `Logout` would block for ever in `registerHandler`. It becomes a `defer`.

## Test plan

- Acceptance: `TestMalformedFetch` in `internal/connectors/email/malformed_test.go`, cases `login` and `fetch`: a scripted
  plain-text server on 127.0.0.1; `Connector.ReadMessage` returns an error within the test's deadline (this also proves D3,
  since `ReadMessage` ends in `Logout`), then a `ReadMessage` on the `emailtest` server succeeds.
- The existing tests of `internal/connectors/email` and the email tests of `internal/server` cover the unpatched rest of
  the copy.

## Not changed

Op definitions, error text of other failures, SMTP, and memory use on huge literals or deep nesting.
