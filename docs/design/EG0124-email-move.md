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
- D5: the destination list lives in the op definition (`enum` with the site's trash); the server refuses a move op whose
  `destination` is no such list (also one with `from:`) and checks the value again after defaults (D5).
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
server may normalise ENVELOPE. Of repeated Message-ID headers the first counts. On both sides each run of white space, folding
included, becomes one space (none at the ends), then they must be byte-equal. The error
names the uid and mailbox, never the stored id, also when the header is
malformed; a mail without the header (or a NIL section) has its own error, so a mismatch proves that
the header was read. The id also protects against a uid that means another message after a
UIDVALIDITY change. Accepted race: if another client removes the mail between this check and the move, servers answer
OK for the uid that is gone, so the call answers "moved" though the mail is where that client put it, not in the trash.

**D4 - policy.** Mailboxes via `denyResource`; From via `denyMessageByFrom`, passed to the connector as a callback
that runs after D3 and before any change. A missing From or one with several addresses is matched exactly as in `read`: each
address on its own, one refused address refusing the mail (since EG0129; before, the formatted list as one string). A
workspace whose `email_allowed_mailboxes` lacks the trash refuses every move.

**D5 - trash only.** `destination: {type: enum, values: [<trash>], required: true}`, so `ValidateParams` answers 403
`rule:"validation"`. Trash names are localised (`[Gmail]/Kosz`, `Deleted`), so code cannot know them. The executor
refuses an op whose `destination` is no enum with values, or has `from:` (which `ValidateParams` prefers over `values`),
and compares the value with the list itself, because `ApplyDefaults` runs after validation. The shipped example gains a
`gmail` site (`config.example/config.globex.yaml`) next to `hotmail`, so both ops have one to run on.

**D6 - reply.** `{"status":"moved","uid":N,"destination":"..."}` plus the handler's envelope fields. Errors keep the
email connector's shape (`"status":"error"`, `"error"`), as for `read`; validation, grant and disabled stay 403.
If the reply is lost (the HTTP server's 30 s write limit, a dropped connection), a repeat after a move that went through is safe: the uid
is gone from the source and the call answers "not found". The write limit is realistic (an IMAP command may take
60 s), and a dropped connection also shows as an error of the MOVE itself; the limit is not raised, the repeat covers it. Repeating after a halfway failure (D7) can leave a second
copy in the trash, never lose the mail.

**D7 - halfway failures (fallback only).** STORE or UID EXPUNGE failing after COPY returns an error saying that the
copy is in the destination and the original "may still be" in the source: after a NO it is there, after a dropped
connection it may be gone. A failed UID EXPUNGE also leaves it flagged \Deleted, which the error says; a repeat can
copy that flag along. Removing the copy would need another delete, so it stays.

**D8 - test server.** `IMAPOptions.NoMove` hides MOVE from CAPABILITY, `UIDPlus` announces UIDPLUS and serves UID
EXPUNGE, `ReadOnly` answers SELECT with READ-ONLY, `FailStore` and `FailUIDExpunge` answer NO,
`DropReply` carries out UID MOVE or UID EXPUNGE and closes the connection without a reply. Both commands send the
untagged EXPUNGE a real server sends. Assertions read the memory mailboxes and `Traffic()`.

## Test plan

- Move, both paths; neighbours incl. one flagged \Deleted stay; no plain EXPUNGE or CLOSE on the wire:
  `TestMoveMessage` (cases `MOVE`, `COPY+UID EXPUNGE`).
- Neither extension: error, no change: `TestMoveMessageNeedsMoveOrUIDPlus`.
- READ-ONLY answer to SELECT: error, no change: `TestMoveMessageReadOnly`.
- `message_id` mismatch, missing uid, mail without the header, empty id, sender callback refusal, same mailbox, uid 0,
  the second of two ids: `TestMoveMessageRefusals`; folded header and first of two ids accepted: `TestMoveMessageFoldedID`;
  NIL, inside-folded and malformed header: `TestHeaderMessageID`.
- Missing destination, STORE and UID EXPUNGE failure: `TestMoveMessageServerErrors`.
- Connection dropped after the server moved the mail, both paths, then the call repeated: error, then "not found", one
  copy in the trash: `TestMoveMessageLostReply`.
- Server: reply shape, param checks, mailbox (source, destination) and sender policy, loose definition (free string, `from:`,
  default outside the list) refused:
  `TestEmailMoveOp`, `TestEmailMovePolicy`, `TestEmailMoveNeedsDestinationList`.
- An op definition without uid limits: `TestEmailMoveUIDWithoutLimits`. Shipped ops moved through the handler:
  `TestExampleMoveOpsRun`.
- Example ops: the site is configured and granted, only the trash passes, every param required, other destination
  refused: `TestExampleMoveOps`.
- Live: one call per site with a wrong `message_id` answers the mismatch error; the uid is still listed by
  search; it is taken from a search made just before (search lists only the newest 50). That error comes after the capability, read-write SELECT and header checks, so it proves those on the real
  server; `list_mailboxes` proves the trash name. A real move is not made (the task's brief forbids moving real
  mail), so the MOVE itself is proven on the test server only.
- Grants: a grep of the live config, line numbers read against the role headers, shows both ops under the one role the todo names and under no other role.

## Not changed

`search`, `read`, `list_mailboxes`, `send`; the policy keys; OAuth refresh. No restore, copy, flag or bulk operation.
