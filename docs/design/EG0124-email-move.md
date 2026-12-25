# EG0124 design: gmail.move and hotmail.move

## Decisions in brief

- D1: `Connector.MoveMessage(cfg, MoveRequest)` moves exactly one uid: SELECT, check, then UID MOVE, else
  UID COPY + UID STORE \Deleted + UID EXPUNGE. No MOVE and no UIDPLUS: error before anything changes (D1).
- D2: go-imap's `UidMove` is not used: its fallback ends in a plain EXPUNGE, which removes every mail already flagged
  \Deleted (D2).
- D3: `message_id` is compared with the Message-ID header of the message at that uid, after unfolding and trimming
  both; missing uid, no header, empty or different value: error, nothing changed (D3).
- D4: mailbox policy is checked for source and destination before connecting, sender policy on the fetched From
  before the move, all with the functions `read` uses (D4).
- D5: the destination list lives in the op definition (`enum` with the site's trash); the server refuses to run a move
  op whose `destination` is not such a list, so a loose definition fails closed (D5).
- D6: a refusal is the gateway's usual email op error: HTTP 200 with `"status":"error"`; success has
  `"status":"moved"`. Callers test `status`, not the HTTP code (D6).
- D7: a fallback that fails halfway names what is left; nothing is rolled back (D7).
- D8: the test server gets switchable MOVE and UIDPLUS (D8).

## Acceptance

Restated from the todo: one message moved by uid (MOVE, or COPY + STORE + UID EXPUNGE, never a plain EXPUNGE),
others stay, also those flagged deleted; neither extension: error, nothing changed; `message_id` guard; only the
site's trash as destination, refused by the registry; email mailbox and sender policy apply; live grant and one
refused call per site.

## Anchors

- `internal/connectors/email/connector.go`: `Connector.ReadMessage`, `dialImap`, `formatAddresses`; new file
  `internal/connectors/email/move.go`: `MoveRequest`, `Connector.MoveMessage`.
- `internal/connectors/email/emailtest/emailtest.go`: `IMAPOptions`, `fetchMailbox`, `StartIMAP`.
- `internal/server/server.go`: `Server.executeEmailConnector`, `denyResource`, `denyMessageByFrom`.
- `internal/server/email_auth.go`: `Server.withEmail` (unchanged; retries only a refused login).
- `internal/server/example_hotmail_test.go`: `TestExampleHotmailConfig` (stays green).
- `config.example/operations.globex.yaml`: `hotmail.send`; `config.example/config.globex.yaml`: site `hotmail`.
- go-imap v1.2.1: `Client.UidMove`, `Client.moveFallback`, `Client.Support`, `commands.Uid`, `commands.Move`.

## Decisions

**D1 - one uid, fixed order.** After login: `Support("MOVE")`, else `Support("UIDPLUS")`, else an error. SELECT the
source read-write (an answer of READ-ONLY is an error), UID FETCH of ENVELOPE and
`BODY.PEEK[HEADER.FIELDS (MESSAGE-ID)]` for the uid (no `\Seen`), D3, D4's sender check, then the move. The seqset
holds one non-zero uid. LOGOUT ends the session; CLOSE is never sent, because it expunges. The destination is never
created: a missing one is the server's NO. Source equal to destination is refused before connecting.

**D2 - no library fallback.** `Client.UidMove` silently falls back to `Client.moveFallback`, which ends in EXPUNGE.
MOVE is sent as `commands.Uid{commands.Move}` only after `Support("MOVE")`; UID EXPUNGE is a small local commander,
since go-imap v1 has none.

**D3 - comparing the id.** The header, not the envelope: callers read the id from the raw mail `read` returns, and a
server may normalise ENVELOPE. Both sides lose CR/LF and surrounding white space, then must be byte-equal. The error
names the uid and mailbox, never the stored id. The id also protects against a uid that means another message after a
UIDVALIDITY change.

**D4 - policy.** Mailboxes via `denyResource`; From via `denyMessageByFrom`, passed to the connector as a callback
that runs after D3 and before any change.

**D5 - trash only.** `destination: {type: enum, values: [<trash>], required: true}`, so `ValidateParams` answers 403
`rule:"validation"`. Trash names are localised (`[Gmail]/Kosz`, `Deleted`), so code cannot know them. The executor
refuses an op whose `destination` is no enum with values.

**D6 - reply.** `{"status":"moved","uid":N,"destination":"..."}` plus the handler's envelope fields. Errors keep the
email connector's shape (`"status":"error"`, `"error"`), as for `read`; validation, grant and disabled stay 403.
If the reply is lost (the HTTP server's 30 s write limit, a dropped connection), a repeat is safe: a uid that did move
is gone from the source and the call answers "not found".

**D7 - halfway failures (fallback only).** STORE or UID EXPUNGE failing after COPY returns an error saying that the
copy is in the destination and the original still in the source. Removing the copy would need another delete, so it stays.

**D8 - test server.** `IMAPOptions.NoMove` hides MOVE from CAPABILITY, `UIDPlus` announces UIDPLUS and serves UID
EXPUNGE, `FailStore` and `FailUIDExpunge` answer NO. Assertions read the memory mailboxes and `Traffic()`.

## Test plan

- Move, both paths; neighbours incl. one flagged \Deleted stay; no plain EXPUNGE or CLOSE on the wire:
  `TestMoveMessage` (cases `MOVE`, `COPY+UID EXPUNGE`).
- Neither extension: error, no change: `TestMoveMessageNeedsMoveOrUIDPlus`.
- `message_id` mismatch, missing uid, mail without the header, empty id, sender callback refusal, same mailbox, uid 0:
  `TestMoveMessageRefusals`; folded header accepted: `TestMoveMessageFoldedID`.
- Missing destination, STORE and UID EXPUNGE failure: `TestMoveMessageServerErrors`.
- Server: reply shape, param checks, mailbox (source, destination) and sender policy, loose definition refused:
  `TestEmailMoveOp`, `TestEmailMovePolicy`, `TestEmailMoveNeedsDestinationList`.
- Example ops: only the trash passes, every param required, other destination refused: `TestExampleMoveOps`.
- Live: one call per site with a wrong `message_id` answers `status:"error"`; the uid is still listed by search.

## Not changed

`search`, `read`, `list_mailboxes`, `send`; the policy keys; OAuth refresh. No restore, copy, flag or bulk operation.
