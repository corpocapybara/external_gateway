# EG0130 design: one IMAP response cannot end the gateway

## Decisions in brief

- D1: a small counting reader sits between the connection and go-imap's own parser; the parser is not copied (D1).
- D2: one response may open at most 100,000 lists, hold 16 MiB outside literals and announce 256 MiB of literals (D2).
- D3: lists are counted, not their depth: every level needs its own `(`, so no trick with quotes or brackets gets past (D3).
- D4: a response over a limit ends the connection, and the op's error names the limit; the client never reads on inside
  such a response (D4).
- D5: not limited: the number of responses in one op. The 60 s command deadline is the bound there, as before (D5).

## Acceptance

1. A response with more than 100,000 `(` ends the op with an error that names the limit, and the process survives: as the
   greeting and as the answer to a FETCH.
2. A literal is refused before its memory is allocated when the literals of one response add up to more than 256 MiB, and
   more than 16 MiB outside literals is refused, also in a response without a line end. The connection is closed each time.
3. Ordinary mail is unaffected: a body with more than 100,000 `(` and a SEARCH answer with 1,000,000 numbers are read, and
   the limits start anew with each response.

## Anchors

- `internal/connectors/third_party/go-imap/client/client.go`: `Client.readOnce`, `newClient`, `Client.closedErr`.
- New: `internal/connectors/third_party/go-imap/client/limit.go`, `internal/connectors/third_party/go-imap/client/eg0130_test.go`.
- go-imap v1.2.1 (module, unchanged): `imap.ReadResp`, `imap.NewReader`, `Reader.ReadFields`, `Reader.ReadList`,
  `Reader.ReadLiteral`, `Reader.ReadInfo`.
- `.ai/CONNECTORS.md`, "Email Connector".

## Decisions

**D1 - a counting reader under the parser.** `imap.NewReader` takes any value with `Read`, `ReadRune`, `UnreadRune` and
`ReadString`. `limitReader` wraps the connection's own `*imap.Reader`, which has all four and stays valid through
STARTTLS (`Conn.Upgrade` resets its buffer in place), and the client parses through `imap.NewReader(limitReader)`. The
parser reads each `(` through `ReadRune`, the literal's length through `ReadString('}')` and the literal's bytes through
`Read`. Rejected: a copy of the parser (about 450 lines of third-party code to own for three counters), and a filter on
the socket, which would have to tell literals and quoted strings apart itself.

**D2 - the numbers.** Measured on 2026-12-26 with go-imap's parser on this machine: 100,000 nested lists take 32 MiB of
stack, 2,000,000 take 512 MiB, 4,000,000 end the process (Go's limit is 1 GB). A flat response of 16 MB takes about
570 MiB of memory. Real use is far below: an ENVELOPE needs two lists plus one per address, a SEARCH answer 8 bytes per
number, so 16 MiB is about 2,000,000 mails; mail providers accept at most about 150 MB per mail.

**D3 - lists, not depth.** Depth would need the parser's state (quoted strings, `BODY[...]` atoms); a wrong guess there is
a bypass, such as a quoted `)` that lowers the count. A total can only refuse too early, and only for a response with
100,000 lists. A `(` that the parser peeks at and puts back counts once.

**D4 - a limit ends the connection.** The limit error is no go-imap parse error, after which the client would read on in
the middle of the response and take mail content for responses. `MaxLiteralSize` gives such a parse error, so it is not
used. Once a limit is hit every further read of that response fails too, because `imap.ReadResp` drops some errors and
reads on. `readOnce` closes the connection; the error reaches the op through `closedErr` (EG0128 D7) and holds no part
of the response.

**D5 - many responses.** A server that sends small responses without end is stopped by the command's deadline, as today.

## Test plan

In the copied client package, over `net.Pipe`:

- 1: `TestResponseLimits/greeting nested`, `/nested`; for the op, `TestMalformedFetch/nested` (internal/connectors/email).
- 2: `TestResponseLimits/literal`, `/literals together`, `/text`, `/text without a line end`, `/unended literal length`,
  each with the connection closed and an error naming the limit.
- 3: `TestWithinLimits`: the body, the SEARCH answer, and two responses that only together pass a limit.
- Live: the scratch gateway of EG0128's check with a server that answers LOGIN and FETCH with 20,000,000 `(`.

## Not changed

go-imap's module, the email ops' parameters and results, the 10 MB cap on a returned body, SMTP.
