# EG0130 design: one IMAP response cannot end the gateway

## Decisions in brief

- D1: a small counting reader sits between the connection and go-imap's own parser; the parser is not copied (D1).
- D2: one response may nest lists at most 100,000 deep, hold 16 MiB outside literals, announce 256 MiB of literals, and no
  atom in it, nor the item names of a FETCH together, may pass 8 KiB (D2, D3).
- D3: only lists in each other count, and only where the parser opens one: neither a `(` in a subject nor a mail with
  many addresses can reach the limit (D3). An item name with a literal in it is refused (D3).
- D4: a response over a limit ends the connection, and the op's error names the limit; the client never reads on inside
  such a response (D4).
- D5: not limited: the number of responses in one op. The 60 s command deadline bounds their time, not their memory (D5).

## Acceptance

1. A response that nests lists more than 100,000 deep ends the op with an error that names the limit, and the process survives.
2. Past 256 MiB of announced literals (refused before the memory is allocated), 16 MiB outside literals, 8 KiB in one
   atom, also without a line end, or 8 KiB of FETCH item names, quoted ones included, the connection is closed and the error names the limit.
3. Ordinary mail is unaffected: 300,000 lists side by side, 400,000 addresses in one ENVELOPE, a quoted subject and a body with more than 100,000 `(`, a literal over
   16 MiB and a SEARCH answer with 1,000,000 numbers are read, and every limit starts anew with each response.

## Anchors

- `internal/connectors/third_party/go-imap/client/client.go`: `Client.readOnce`, `newClient`, `Client.closedErr`.
- New: `internal/connectors/third_party/go-imap/client/limit.go`, `internal/connectors/third_party/go-imap/client/eg0130_test.go`.
- `internal/connectors/email/malformed_test.go`: `malformedServer`, `TestMalformedFetch`.
- go-imap v1.2.1 (module, unchanged): `imap.ReadResp`, `imap.NewReader`, `Reader.ReadFields`, `Reader.ReadList`,
  `Reader.ReadAtom`, `Reader.ReadLiteral`, `Reader.ReadInfo`, `imap.ParseBodySectionName`.
- `.ai/CONNECTORS.md`, "Email Connector".

## Decisions

**D1 - a counting reader under the parser.** `imap.NewReader` takes any value with `Read`, `ReadRune`, `UnreadRune` and
`ReadString`. `limitReader` wraps the connection's own `*imap.Reader`, which has all four and stays valid through
STARTTLS (`Conn.Upgrade` resets its buffer in place), and the client parses through `imap.NewReader(limitReader)`. Only
the reader goroutine uses it. The parser reads a literal's length through `ReadString('}')` and its bytes through `Read`,
which is not counted. `limitReader.ReadString` reads byte by byte itself: the wrapped one would buffer without end until
the delimiter comes, and reading runes would change bytes that are not UTF-8. Rejected: a copy of the parser (about 450
lines of third-party code to own for a few counters), and a filter on the socket, which would have to tell literals and
quoted strings apart itself.

**D2 - the numbers.** Measured on 2026-12-26 with go-imap's parser on this machine: 100,000 nested lists take 32 MiB of
stack, 2,000,000 take 512 MiB, 4,000,000 end the process (Go's limit is 1 GB). Memory outside literals grows without a
bound too, and running out of it cannot be recovered either: 8,000,000 atoms (16 MB) take about 570 MiB. `ReadAtom`
copies the atom for each character, so its time grows with the square: 128 KiB take 13 s and a single endless atom keeps
a core busy long after the deadline. With 8 KiB an atom takes milliseconds, so the reader ends at the deadline. Real use
is far below: an ENVELOPE nests three lists, a SEARCH answer 8 bytes per number (16 MiB is about
2,000,000 mails), mail providers accept at most about 150 MB per mail, and atoms are numbers, flags and `BODY[...]` names.

**D3 - depth, and only real lists.** go-imap recurses only from `ReadFields`, which looks at a field's first
character, puts it back, and reads it again. So a `(` read right after a put-back opens a list, and any other `(` is text
of a quoted string or an atom. In the same way a `"` read again starts a quoted string, also when the parser looks at it twice (`* "x"`: first as an
atom, then as a field); every other run of characters
between two put-backs is an atom with its separators, and falls under the 8 KiB. An `UnreadRune` that fails sets no
put-back. Text the parser takes through `ReadString` (a status or `+` info, a literal's length) counts only toward the
16 MiB. A sender can therefore not block a mailbox with a subject full of `(`. A `(` looked at twice counts once.
The `)` that ends a list is likewise put back and read again, once in effect, and lowers the depth. At first all lists of a
response were counted; the code review showed that a mail with 33,334 From addresses, which a server repeats as Sender and
Reply-To, reached that limit, so a sender could block a mailbox (owner's decision of 2026-12-27: count the depth). Lists
side by side cost memory only, which the 16 MiB bound: 8,000,000 `()` take 350 to 520 MiB, no more than atoms do. This
rests on the parser of v1.2.1, the last v1 release; the tests of acceptance 1 and 3 fail when it changes.

`imap.Message.Parse` hands each FETCH item name it does not know to `imap.ParseBodySectionName`, which parses it with a
recursive reader of its own that the counting reader never sees. The name may be a quoted string, which has no limit but
the 16 MiB, so `* 1 FETCH ("BODY[((((...]" x)` overflows the stack too (8,000,000 `(` end the process). `readOnce` therefore adds up the item
names of a FETCH response, found with `imap.ParseNamedResp` as the handlers do (it also takes `* fetch 1 (...)`), after
`imap.ReadResp` and before any handler, and past 8 KiB the response is over a limit like
any other (D4). The sum, not each name: the reader's deadline does not end the handlers, and the time per name grows with
the square of its length: one name of 8 KiB takes 20 ms, 100 of them 2.4 s. The gateway's own requests name at most
five items. That parser also allocates the size of a literal in the name, 4 GiB for `BODY[{4294967295}]`, so a name with a `{`
is refused whatever its length; no real item name has one.

**D4 - a limit ends the connection.** The limit error is no go-imap parse error, after which the client would read on in
the middle of the response and take mail content for responses. `MaxLiteralSize` gives such a parse error, so it is not
used. Once a limit is hit every further read of that response fails too, because `imap.ReadResp` drops some errors and
reads on. `readOnce` closes the connection; the error reaches the op through `closedErr` (EG0128 D7) and holds no part
of the response.

**D5 - many responses.** A server that sends many responses within the limits is stopped by the command's deadline only,
as today; what the op collects from them in that time is not bounded. A total per connection would let a sender block a
mailbox with a few huge headers.

## Test plan

In the copied client package. The server keeps the connection open and sends no more than one unit over the limit.

- 1: `TestResponseLimits` (nested, nested in a status, nested after closed lists, greeting nested) over `net.Pipe`, 100,001 lists, so the unfixed
  code fails without a stack overflow; for the op `TestMalformedFetch/nested` (internal/connectors/email), with
  its own response and an assertion on the lists limit instead of the panic, and `TestMalformedFetch/greeting nested`.
  `TestLimitsAfterStartTLS`: the limit holds on the upgraded connection.
- 2: `TestResponseLimits` (literal, literal+, literals together, text, text without a line end, unended literal length, atom,
  list in an atom, quoted item name, item names together, also as `* fetch 1 (...)`, a literal in an item name, quoted or not): the connection is closed. The item name cases assert the error:
  100,001 `(` do not crash the unfixed code. One atom case is the field right after the tag, whose error `imap.ReadResp` drops, so it
  fails without the sticky error. In every case the connection is closed and the error names the limit. `TestLimitBoundaries` parses one response, item names
  included, through the function `readOnce` uses,
  exactly at each limit and one over it, and checks with `runtime.MemStats` that a
  refused literal allocates nothing of its size.
- 3: `TestWithinLimits`: each of the named responses twice, the SEARCH through `Client.Search`; and, so that every limit is
  shown to start anew, on one connection two responses exactly at each limit, 17 MiB literals past 256 MiB in total, and lists closed in every way before 100,000 nested ones.
- Live: the scratch gateway of EG0128's check with a server that answers LOGIN and FETCH with 20,000,000 `(`.

## Not changed

go-imap's module, the email ops' parameters and results, the 10 MB cap on a returned body, SMTP.
