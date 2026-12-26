# EG0128 design: a malformed FETCH must not panic the gateway

## Decisions in brief

- D1: the email connector uses a copy of go-imap v1.2.1's `client` package, kept in
  `internal/connectors/third_party/go-imap/client`, with a small patch; every other go-imap package stays the module's (D1).
- D2: the reader treats any panic while it reads or handles one server response as a broken connection: it closes the
  connection and stops, so the waiting command returns an error (D2).
- D3: a panic leaves no client lock held, so later calls on that client (LOGOUT) cannot deadlock (D3).
- D4: a command waiting to send a literal ends when the reader has ended, for whatever reason (D4).
- D5: the CAPABILITY that go-imap sends while connecting keeps the dial timeout; today a server that greets and then
  falls silent blocks the op for ever (D5, a small defect found on the way in the same code).
- D6: a server that floods continuations can neither block the reader for ever nor pile up goroutines (D6, found by
  the code review).
- D7: the op's error names why the reader ended, since the client's log is stderr, which the service does not have (D7).

## Acceptance

Restated from the todo:

1. An untagged `* 5 FETCH` without a field list gives the op an error within 10 s and the process survives, whether it
   answers LOGIN, the op's FETCH, or a literal that waits for its continuation. The LOGIN case does not count as
   refused credentials. An op on a healthy server afterwards succeeds. A command that waits to send a literal also ends
   when the connection times out or closes.
2. After a panic in a response handler the connection is closed and no lock of the client is held.
3. Connecting to a server that greets without its capabilities and then falls silent fails at the dial timeout.

## Anchors

- `internal/connectors/email/connector.go`: `dialImapOnce`, `imapAuthRejected`, `Connector.ReadMessage`,
  `Connector.SearchWith`, `commandTimeout`, `dialTimeout`.
- `internal/connectors/email/move.go`: `runUID`, `fetchMessageID` (import path only).
- go-imap v1.2.1 `client/client.go`: `New`, `DialWithDialer`, `DialWithDialerTLS`, `Client.readOnce`, `Client.reader`,
  `Client.handle`, `Client.handleUnilateral`, `Client.execute`; `client/cmd_any.go`: `Client.Logout`, `Client.Support`;
  `responses/fetch.go`: `Fetch.Handle`; `write.go`: `Writer.writeLiteral`.

## Decisions

**D1 - a copy of one package.** The panic happens in a goroutine that go-imap starts, so a `recover` in our code cannot
catch it. v1.2.1 is the last v1 release, so there is no upgrade within v1. Options:

| Option | Covers | Cost |
|---|---|---|
| Copy of `client` with a patch (chosen) | every panic in the reader, `responses` and parser included | 1,722 copied lines, no module change |
| `replace` with a fork of the whole module | the same | the whole module in the repo, or a fork to host |
| Own response handlers through `Client.Execute` | only while such a command runs, not LOGIN or between commands | small, leaves the hole |
| Filter on the `net.Conn` | only the lines it knows; sees ciphertext after STARTTLS; must track literals | small, fragile |
| go-imap v2 | unknown | still beta; rewrite of the connector and its test server |

The copy holds the package's six non-test files and the MIT LICENSE. Upstream's tests are not copied: the unpatched code
is unchanged, and the connector's tests run through it. Patched places carry an `EG0128` comment, and the package comment
names the origin, version and patch. The first commit is the unmodified copy, the second the patch, so the patch can be
read as a diff.

**D2 - recover, not a length check.** Checking `len(fields)` in `Client.handleUnilateral` would leave the same index in
`responses.Fetch.Handle`, which is outside the copy, and any other unchecked access (`* EXISTS` with no number is one).
`Client.readOnce` recovers instead, closes the connection and returns "not connected" with an error naming the panic
value (never the response, which can be mail content). `Client.reader` then closes `loggedOut`, on which `Client.execute`
returns its closed error with that reason (D7). The recovery takes no lock. The connection is not kept: after a panic the state of the handlers
is unknown. `imapAuthRejected` sees `LoggedOut()` closed, so a LOGIN that ends this way does not count as refused
credentials and starts no token refresh.

**D3 - the locks.** Two places hold a lock while they can panic:

- `Client.handle` holds `handlersLocker` while a handler runs and unlocks by hand on each return. It becomes a `defer`.
  An op rarely shows the deadlock: after the connection is closed, `Logout` fails at `SetDeadline`, before
  `registerHandler`. It needs the panic between those two calls, so it is tested inside the package.
- EXISTS and RECENT in `Client.handleUnilateral` write to `c.mailbox` under `locker`, then under its `ItemsLocker`. The
  nil check comes before the lock, and `Select` can clear `c.mailbox` in between, so the write can panic with `locker`
  held and block `State()` in every later call. Both cases go through one helper that takes the locks with `defer` and
  checks for nil under the lock. It takes `ItemsLocker` while it holds `locker`; nothing takes them in the other order
  (`ItemsLocker` is otherwise taken only in `responses.Select.Handle`, which takes no lock of the client).

**D4 - a pending literal.** Non-ASCII search text or a non-ASCII password travels as a literal. Without LITERAL+ or
LITERAL- on the server, `Writer.writeLiteral` waits for the server's continuation on a channel only, so it waits for ever
once the reader has ended, the command timeout included (the timeout ends the reader, not the writer; shown by a probe:
timeout 1 s, still blocked after 4 s). `write.go` is outside the copy. `Client.execute` therefore runs a watcher while it
writes the command: once `loggedOut` closes, the watcher offers `false` on `continues`, which makes the pending write
return "cannot send literal"; it ends when the write returns. One `false` is enough, since the first failed literal ends
the command. The channel is not closed, because `handleContinuationReqs` may still send on it.

**D5 - the first CAPABILITY.** `New` asks for the capabilities when the greeting has none. `Client.Timeout` is still 0
there, so `execute` clears the deadline that `DialWithDialer` set (probe: dialer timeout 1 s, still blocked after 4
s). `New` becomes a wrapper of an internal function that takes the timeout. Both dial functions pass the dialer's
timeout for it, and it covers the second CAPABILITY too, which `New` sends when the first answer lists none. The
deadline starts anew with each step (greeting, first, second CAPABILITY), so a slow server can hold the dial for up to
three timeouts after the TCP connect. `New` discards the errors of `Support`, since a server may refuse CAPABILITY and
still work, so the function looks at `loggedOut` instead: when the reader has ended it closes the connection and
returns the closed error. Otherwise `Timeout` is 0 again and the deadline is cleared, so the dial timeout does not
outlive the dial.

**D6 - continuations.** Two ways a flood of `+` lines hurt:

- The AUTHENTICATE handler puts a reply for each challenge on a channel of 10 that `Client.execute` empties. When a reply
  or the command cannot be written, `execute` returned and nobody emptied it, so the reader blocked on it with
  `handlersLocker` held, no timeout ended it, and the `Logout` after a failed login waited for ever. `execute` now closes
  the connection there and empties the channel until the reader has ended.
- `handleContinuationReqs` starts a goroutine for each `+` that waits until a literal takes it: 200,000 lines (600 KB)
  held 1.5 GB of stacks. At most 16 are kept, the rest is dropped (a server sends one per literal), and they end with the
  reader.

**D7 - the reason.** `Client.reader` keeps the error it ended with, and the closed error wraps `errClosed` with its text;
`Client.Logout` therefore tests with `errors.Is`. A literal's write that fails because the reader ended returns the same
error. The reason is a panic's runtime error or a network error, never the response.

## Test plan

- Acceptance 1: `TestMalformedFetch` in `internal/connectors/email/malformed_test.go`, cases `login`, `fetch` and
  `literal` (a search for non-ASCII text on a server without LITERAL+). A scripted plain-text server on 127.0.0.1 keeps
  its connection open after the bad line. Each op returns an error that names the panic within 10 s, far below `commandTimeout` (60 s);
  `login` is not `ErrAuthRejected`; then a `ReadMessage` on the `emailtest` server succeeds.
- Acceptance 1, the reader ending without a panic: `TestLiteralWaitEnds` in the copied package, a LOGIN whose password
  literal gets no continuation, from a silent server (command timeout 100 ms) and from one that closes.
- Acceptance 2: `TestPanicReleasesLocks` in the copied package: a FETCH without fields while no command runs, an EXISTS
  without a number, and EXISTS and RECENT for a selected mailbox whose `Items` map is nil. The server reads EOF, the log
  names the panic and holds nothing of the response, and after `LoggedOut()` closes, `handlersLocker`, `locker` and
  `ItemsLocker` can be taken (`TryLock`, no wait). `TestUpdateMailboxCleared` calls the helper with no mailbox.
- Acceptance 3: `TestDialSilentServer` in the copied package, plain and TLS, dialer timeout 1 s; the server must have
  received CAPABILITY. A third case answers the first CAPABILITY with a bare OK and is silent on the second.
  `TestDialTimeoutEnds`: after a dial to a server that refuses CAPABILITY, `Timeout` and the deadline are clear.
- D6: `TestAuthenticateFlood` (100 challenges, no reply read: AUTHENTICATE and LOGOUT return) and `TestGoroutinesBounded`
  (1,000 continuations and 100 commands), both in the copied package.
- D1: `TestNoUnpatchedClient` fails when code under `internal` or `cmd` imports the module's own `client`.
- The existing tests of `internal/connectors/email` and the email tests of `internal/server` cover the unpatched rest of
  the copy.
- Live: a scratch gateway against the scripted server; on the unfixed code its process ends at the first case.

## Not changed

Op definitions, error text of failures other than an ended connection, SMTP, and memory or stack use on huge literals
or deep nesting (`read.go`, outside the copy; its own todo).
