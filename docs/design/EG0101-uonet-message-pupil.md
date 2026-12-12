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

- `internal/connectors/uonet/session.go`: `Session.Do` (detail pre-fetch), `wrapMessages`, new funcs `pupilOf`, `spliceField`, `addPupil`, `ownMailboxes`, `addPupils`; `endpoints` entries `mailboxes`, `message`.
- `internal/connectors/uonet/pupil_test.go` (new file): `TestMessagesPupil`, `assertBoxesBeforeDetail`; `internal/connectors/uonet/ops_test.go`: `TestOpRequests` (order assertion).
- `internal/connectors/uonet/fake_test.go`: `fake.dataHook`, `fake.serveMessagesData`.
- `docs/UONET.md`: sections "Operations" and "Checks".

## Decisions

**D1 Where.** `wrapMessages(action, raw, own)` keeps its `null` → "empty response" check first; only after it, `action == "messages"` runs `addPupil(raw)` and `action == "message"` runs `addPupils(raw, own)` (D4) before the existing wrap. `mailboxes` and the student module are untouched.

**D2 Parse.** `pupilOf(s string) (string, bool)`: `parts := strings.Split(s, " - ")`; `len(parts) < 4` → false; `p := strings.TrimSpace(parts[2])`; `p == ""` → false; else `p` (inner spaces kept). The spaced separator keeps hyphenated surnames whole; a school part with " - " only adds parts after the third. Live names have 4 parts and role `R`; the role is not checked, so another role letter still yields the name part.

**D3 Splice.** `addPupil(raw)`: return raw unchanged unless it unmarshals into a non-nil `[]json.RawMessage` (a non-array fails; `null` never reaches here, D1, and a nil slice is still treated as unchanged). Per element: unmarshal into `map[string]json.RawMessage` (failure, e.g. a string, number or `null` element, → unchanged; a duplicate `skrzynka` key resolves as `encoding/json` does, the last wins); no `pupil` key (exact, case-sensitive key; `Pupil` does not count), `skrzynka` unmarshals into a `string`, `pupilOf` ok → the element right-trimmed of whitespace has its final `}` replaced by `,"pupil":` + the marshalled string + `}`. Rejoined as `[` + elements joined by `,` + `]`. An element with `skrzynka` is never `{}`, so the comma is valid. Values and key order are kept; the outer `json.Marshal` in `wrapMessages` compacts and HTML-escapes as it already does today, so value equality (decoded with `UseNumber`) and key order are the guarantees, not byte identity.

**D4 Detail.** For `message`, `Do` first calls `s.call` with `endpoints["mailboxes"]`, decodes it into `[]map[string]json.RawMessage` and builds the set `own` of every element's `nazwa` that unmarshals into a string (an error from the call is returned as is, so an expired session relogs as for any call; a body that does not decode, `null`, or elements without a string `nazwa` just add nothing to `own`, never an error), then calls the detail. `addPupils(raw, own)`: the detail must decode as an object without a `pupils` key whose `odbiorcy` is an array; walking `odbiorcy` in order, each entry that unmarshals into a string, is in `own` and has `pupilOf` ok contributes its part (duplicates kept as Vulcan lists them; non-string entries skipped); a non-empty result is spliced as `,"pupils":[...]` before the closing brace. Otherwise raw unchanged. Fetching mailboxes first means a failure leaves the message unopened (no read side effect). Cost: one extra GET per detail; no cache (details are rare, and a cache would need invalidation). Retry: `Run` calls `Do` again after a relogin, so Skrzynki is fetched again; an `ErrSessionExpired` from either call takes the same relogin or fresh-expiry path, and if Skrzynki succeeded and the detail answered expired, the detail was not served, so the retry is safe.

**D5 Never fail.** Unknown shapes pass through; the existing `null` → "empty response" check and invalid-JSON errors keep running on the same bytes.

**D6 No student id.** Live data: one child's names are masked in `UczenDziennik.mvc/Get` (`X****`, IdDziennik 0), so mapping a mailbox to `IdUczen` by name would fail for that child.

## Test plan

All new subtests live under `TestMessagesPupil`, so `-run TestMessagesPupil` runs them; values are compared decoded with `UseNumber` (id 9007199254740993 must stay exact) and key order by a `json.Decoder` token walk.

- Acceptance 1 → `list/*` unit subtests on `addPupil` (plain item, hyphenated surname, Polish letters, 5 parts, padded third part with an inner double space, fidelity and order) and `list/through_fake` (`dataHook` serving real Odebrane items; asserts the `{"messages":[...]}` wrapper and `pupil`).
- Acceptance 2 → `omit/*` unit subtests: missing / null / number / array `skrzynka`, 3 parts, blank third part, existing `pupil` (null and ""), mixed array (object, string, number, null), a `{}` element, a duplicate `skrzynka` key (last wins), an element with whitespace before `}` inside a pretty-printed array, `[]`, an object response; `omit/null_response`: `wrapMessages("messages", null)` still returns the "empty response" error.
- Acceptance 3 → `detail/*` through the fake (`dataHook` serving Skrzynki and WiadomoscSzczegoly by path, order from `f.requests()`): both own recipients → two pupils in order, Skrzynki before WiadomoscSzczegoly, other fields' values and key order kept; one foreign recipient dropped; non-string and blank-part entries skipped; duplicates kept; no own recipient, `odbiorcy` missing, `odbiorcy` not an array, non-object detail → no `pupils`; Skrzynki body that does not decode, or `null` → no `pupils`, no error; Skrzynki 502 → error and no WiadomoscSzczegoly request; Skrzynki answered with a login redirect once on a session over 60 s old → one relogin and success (the new pre-fetch is covered by the existing expiry path); existing `pupils` kept.
- Acceptance 4 → `mailboxes_unchanged` through the fake with a `dataHook` serving Skrzynki items that carry `skrzynka`; plus the whole package `go run ./cmd/tools/gotest2junit ./internal/connectors/uonet`.
- Acceptance 5 → `grep -n -E "skrzynka|pupils?|listed once|mask" docs/UONET.md` (each term present), and the review lanes.
- Acceptance 6 → e2e after the owner's elevated deploy of the branch build: `uonet.mailboxes`, `uonet.messages` (count items with `pupil` against items whose `skrzynka` is a mailbox, both children seen, paging with `last_id` if one page holds only one child), then `uonet.message` on a key taken only from a list item with `przeczytana: true` (no read side effect); counts recorded as test.kind=e2e.

**Existing tests.** `TestOpRequests` row "message" keeps passing (the default fake's Skrzynki answer has no `nazwa`, so the own set is empty and the array detail passes through); it gains an assertion that `api/Skrzynki` is requested before `api/WiadomoscSzczegoly`. `TestEndpointAllowlist` still passes (Skrzynki is in the endpoint table). `TestRelogin`, `TestFreshSessionExpiry` and `TestUpstreamFailures` do not call `message` and are unchanged; the "messages malformed" row (`[{"a":`) still errors because `addPupil` returns input it cannot decode unchanged and the wrapper's `json.Marshal` of the `RawMessage` rejects it as before (D5).

## Not changed

- Op definitions and params (`operations*.yaml`, `config.example/operations.yaml`), `uonet.students`, the student module, login and relogin, size limits.
- No mailbox or pupil filter parameter.
