# EG0101 design: uonet: expose which pupil a Vulcan message is for

## Decisions in brief

- Owner (chat, 2026-12-12): a parsed field, not docs only; `pupil` is the mailbox's name part verbatim, surname first as Vulcan writes it (D1, D2).
- Owner (chat, 2026-12-12): `uonet.message` also carries the pupils, as a `pupils` array from the `odbiorcy` entries that are the account's own mailboxes (D4).
- `pupil` = the third " - " part of `skrzynka`, trimmed; at least 4 parts and a non-blank third part, else no field; the role letter is not checked (D2).
- List items are edited by splicing `,"pupil":...` before the closing brace: other fields keep their value and key order, integers stay exact (D3).
- The detail fetches `api/Skrzynki` before `api/WiadomoscSzczegoly`; a failure there is the call's error and the message is not opened (D4).
- Anything not understood passes through unchanged; an existing `pupil`/`pupils` key is kept; a `null` response stays the "empty response" error (D5).
- `uonet.mailboxes` is unchanged; no student id is attached, because `uonet.students` masks the names of a child without a school diary (D1, D6).

## Acceptance

1. `uonet.messages` adds `pupil` (third " - " part of `skrzynka`, trimmed, verbatim; 5+ parts still the third) to each item with at least 4 parts; response stays `{"messages": [...]}`; other fields keep value (integers exact) and key order. `TestMessagesPupil` subtests.
2. Missing/null/non-string `skrzynka`, fewer than 4 parts or a blank third part: no `pupil`; an existing `pupil` is kept; non-object elements, `[]` and non-array responses unchanged, not an error; `null` stays the "empty response" error. `TestMessagesPupil` subtests.
3. `uonet.message` fetches `api/Skrzynki` first (its failure is the error, the message not opened) and adds `pupils` from `odbiorcy` entries equal to an own mailbox `nazwa`, in order; none, or `odbiorcy` missing or not an array: no `pupils`; other fields kept. `TestMessagesPupil/detail_*` through the fake, asserting request order.
4. `uonet.mailboxes` unchanged even with `skrzynka` items; existing uonet tests pass.
5. docs/UONET.md documents `skrzynka`, `pupil`, `pupils`, the listed-once caveat, masked student names, and e2e steps in "Checks".
6. e2e on the workspace gateway with the branch build: `pupil` on every list item whose `skrzynka` is an own mailbox, both children present; `pupils` on an already-read detail.

## Anchors

- `internal/connectors/uonet/session.go`: `Session.Do` (detail pre-fetch), `wrapMessages`, new funcs `pupilOf`, `addPupil`, `addPupils`; `endpoints` entries `mailboxes`, `message`.
- `internal/connectors/uonet/ops_test.go`: new `TestMessagesPupil`.
- `internal/connectors/uonet/fake_test.go`: `fake.dataHook`, `fake.serveMessagesData`.
- `docs/UONET.md`: sections "Operations" and "Checks".

## Decisions

**D1 Where.** `Do`: for `action == "messages"` the raw `api/Odebrane` body goes through `addPupil` before `wrapMessages`; for `action == "message"` see D4. `mailboxes` and the student module are untouched.

**D2 Parse.** `pupilOf(s string) (string, bool)`: `parts := strings.Split(s, " - ")`; `len(parts) < 4` → false; `p := strings.TrimSpace(parts[2])`; `p == ""` → false; else `p` (inner spaces kept). The spaced separator keeps hyphenated surnames whole; a school part with " - " only adds parts after the third. Live names have 4 parts and role `R`; the role is not checked, so another role letter still yields the name part.

**D3 Splice.** `addPupil(raw)`: unmarshal into `[]json.RawMessage` (failure, including `null`-free non-arrays, → raw unchanged). Per element: unmarshal into `map[string]json.RawMessage` (failure → unchanged); no `pupil` key, `skrzynka` unmarshals into a `string`, `pupilOf` ok → the element right-trimmed of whitespace has its final `}` replaced by `,"pupil":` + the marshalled string + `}`. Rejoined as `[` + elements joined by `,` + `]`. An element with `skrzynka` is never `{}`, so the comma is valid. Values and key order are kept; the outer `json.Marshal` in `wrapMessages` compacts and HTML-escapes as it already does today, so value equality (decoded with `UseNumber`) and key order are the guarantees, not byte identity.

**D4 Detail.** For `message`, `Do` first calls `s.call` with `endpoints["mailboxes"]`, unmarshals `[]struct{Nazwa string \`json:"nazwa"\`}` (an error from the call is returned as is, so an expired session relogs as for any call; a body that does not decode gives an empty set, not an error), then calls the detail. `addPupils(raw, own)`: the detail must decode as an object without a `pupils` key whose `odbiorcy` is an array; each string entry in `own` with `pupilOf` ok contributes its part, in order (duplicates kept as Vulcan lists them); a non-empty result is spliced as `,"pupils":[...]` before the closing brace. Otherwise raw unchanged. Fetching mailboxes first means a failure leaves the message unopened (no read side effect). Cost: one extra GET per detail; no cache (details are rare, and a cache would need invalidation).

**D5 Never fail.** Unknown shapes pass through; the existing `null` → "empty response" check and invalid-JSON errors keep running on the same bytes.

**D6 No student id.** Live data: one child's names are masked in `UczenDziennik.mvc/Get` (`X****`, IdDziennik 0), so mapping a mailbox to `IdUczen` by name would fail for that child.

## Test plan

- Acceptance 1, 2 → `TestMessagesPupil` unit subtests on `addPupil`: plain item, hyphenated surname, Polish letters, 5 parts, padded third part with inner double space, missing / null / number / array `skrzynka`, 3 parts, blank third part, existing `pupil` (null and ""), mixed array (object, string, number, null), `[]`, an object response; values compared decoded with `UseNumber` (id 9007199254740993 exact) and key order checked by token walk; plus `null` through `wrapMessages` still errors.
- Acceptance 3 → `TestMessagesPupil/detail_*` through the fake (`dataHook` serving Skrzynki and WiadomoscSzczegoly, request paths recorded): both own recipients → two pupils in order; one foreign recipient dropped; no own recipient → no `pupils`; Skrzynki 502 → error and no WiadomoscSzczegoly request; existing `pupils` kept.
- Acceptance 4 → `TestMessagesPupil/mailboxes_unchanged` through the fake, plus `go run ./cmd/tools/gotest2junit ./internal/connectors/uonet`.
- Acceptance 5 → `grep -n -E "pupils?" docs/UONET.md`, review lanes.
- Acceptance 6 → e2e after the owner's elevated deploy of the branch build: `uonet.mailboxes`, `uonet.messages`, `uonet.message` (already-read key) on the workspace port; counts recorded as test.kind=e2e.

## Not changed

- Op definitions and params (`operations*.yaml`, `config.example/operations.yaml`), `uonet.students`, the student module, login and relogin, size limits.
- No mailbox or pupil filter parameter.
