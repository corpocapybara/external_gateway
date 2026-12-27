---
date: 2026-12-27
author: agent
todos: [EG0131]
branches: []
sessions: []
---
# Handover: EG0131 design draft written and probed, two new owner requests to fit in, then review to designed

## Done
- EG0131 is `refined` (commit 89f896b). Owner scope: design up to `designed`, no product code.
- Design draft and mockup draft committed in de9aeba, not reviewed by anyone, not pushed (unreviewed), not linked in the todo's `design` field.
- Probed on the owner's screen, results in D8 of the design: own sender name works, the notification stays, a click on button and body starts the command unelevated, the same tag replaces. Real look: C:/Users/<user>/.todo/tmp/external_gateway-1f020df5/EG0131/ProbeA.png. All probe registrations and the restore task are removed.
- Finding: Windows Do not disturb was on for the owner and hid every notification. It is on again (switched back 19:15:51). It was off 18:58 to 19:03 and 19:13 to 19:15 on 2026-12-27 for the test, each with the owner's OK.
- Owner decisions of 2026-12-27, answers in the session:
  - Do not disturb: "Let it through": the owner adds External Gateway once to the Windows priority notifications after the build, the docs say how (D9; not probed that it lets the notification through).
  - New request in the owner's words: "this ought to be clearly visible in egw as well as expose API to invoke from ext app".
  - API, asked what a call by an external app does: "Open Google at once" (not chosen: prompt only, or both). The option's text said: the call opens the Google sign-in page in the browser immediately, without a notification; any program with a token could then open browser pages on the owner's screen.
  - Visibility: "Banner and permanent state": while a sign-in is needed a large banner with "Sign in to Google" above every tab; and the workspace page always shows the Google access state with a sign-in button, also when no link is open.

## Left, in order
1. `todo assign EG0131 --to-end`.
2. Decide the cut (agent's call by the one-change rule). Facts: `startConsent` in internal/server/oauth_consent.go opens a link only from a failed Google call; there is no endpoint to ask for one. The API and the button without an open link both need such an endpoint. The gateway runs as a LocalSystem service, so the browser page has to be opened by the desktop app, which today polls every 30 s: "at once" needs a faster path. Suggested, not reviewed: a new todo for the gateway endpoint, the API, the permanent state and its button; the banner stays in EG0131. The body of EG0131 still says a new link from the app is "not planned": correct it.
3. Change the acceptance of EG0131 for the banner and for the Do not disturb step in docs/GDOCS.md (allowed until designed, the owner asked for both), and have the design critics check the changed lines.
4. Design: add the banner, bring "Decisions in brief" (at most 2,000 characters) and the test plan in line. The text for no open link must fit the cut.
5. Mockup: add the banner above a workspace tab, wide and narrow, light and dark; draw the notification like ProbeA.png (generic icon, or set `IconUri` and say so; the Dismiss label comes from Windows in its language, "Odrzuć" here).
6. Render it, then lanes `Mockup EG0131 visual` and `Mockup EG0131 ux` on its sha256, and `Design critic EG0131 scope` and `Design critic EG0131 tests`, until green. Rules: .ai/shared/rules/todo.md "GUI work" and "Written design" (`todo rules` does not find "GUI work": read it in the file).
7. `todo attach` the mockup, show it with show_pane, ask once "Do you approve the EG0131 mockup?", then move to `designed` with design_review.* and design_review.signoff=owner. Push after the review passed.
8. Tell the owner about EG0134: only they can read the publishing status of the Google project (Google Cloud console, Google Auth Platform, Audience). In Testing the next lapse is due about 2027-01-03 18:09.
9. Send a two-line result to the session that asked for this work: SendMessage to local_<session>.

## Open sessions and agents
none

## Next briefs
none

## Key files
- docs/design/EG0131-google-signin-notification.md, docs/design/EG0131-mockup.html
- todo/EG0131.md; related drafts todo/EG0132.md, EG0133.md, EG0134.md
- cmd/egw-desktop/consent.go, checker.go, win.go, main.go, server.go, ui.html; internal/server/oauth_consent.go, server.go
- C:/Users/<user>/.todo/tmp/external_gateway-1f020df5/EG0131: probe.ps1, dnd.ps1, restore.ps1, run.ps1 and their logs
