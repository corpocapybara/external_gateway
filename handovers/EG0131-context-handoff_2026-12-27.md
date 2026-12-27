---
date: 2026-12-27
author: agent
todos: [EG0131]
branches: []
sessions: []
---
# Handover: EG0131 refined review passed, move it and take it to designed

## Done
- Refinement of EG0131 (Google sign-in notification of egw-desktop) reviewed until green: round 1 scope FAIL and tests FAIL, round 2 verifier FAIL (3 blocking), round 3 verifier PASS with 0 blocking. The text in todo/EG0131.md is the one that passed. The state is still draft: a hook refused the move in the old session because of its context size, nothing else.
- Split off as drafts: EG0132 (one reminder, blocked by EG0131), EG0133 (page of an expired link), EG0134 (docs: Google project in Testing, 7 days).
- Owner scope, relayed on 2026-12-27 by the session local_<session>, in the owner's words: "and by refine - deliver up to designed". No product code.

## Left, in order
1. `todo assign EG0131 --to-end`, then the move to refined (critics ran in session <session>, which had claimed the todo, so the spawn check should find them):
   `todo move EG0131 refined --evidence refine_review.result=passed --evidence refine_review.rounds=3 --evidence refine_review.lanes=scope,tests --commit --note "round 1: scope FAIL (7 blocking), tests FAIL (12 blocking), rewritten to one notification per workspace and quiet hour; round 2 verifier FAIL (3 blocking: failed polls and the hour, replacement unproven, doc check already true); round 3 verifier PASS; rejected: none; open notes for the design: quit the scratch app before deleting state.json, say plainly that off then on after a shown one gives none, start the scratch app outside the agent shell for the registration checks; split off: EG0132, EG0133, EG0134; risk: high (kept state in state.json, per-user Windows registration, click path from outside the app); gui: yes (notification, two messages in the desktop app); design: needed (GUI change, more than one way to register the sender and the click, kept state)"`
2. Probe on this machine what the body's design notes leave open: a sticky toast with a protocol button, the sender name through the HKCU registration, an unelevated click against an elevated running app. Registry writes from an agent shell inside the Claude desktop app may land in a private copy: probe from a real terminal. Clean up after it.
3. Write docs/design/EG0131-<slug>.md (rules: "Written design" and "GUI work" in .ai/shared/rules/todo.md) with a mockup of the notification and of the two messages in the app. Settle the three open notes named in the move above; wording fixes to the acceptance are allowed until designed.
4. Mockup lanes visual and ux, design critics scope and tests, until green. Then show the mockup to the owner and ask for the OK in one question that names EG0131. Then the move to designed with design_review.signoff=owner.
5. Tell the owner about EG0134: only they can read the publishing status of the Google project (Google Cloud console, Google Auth Platform, Audience). In Testing the next lapse is due about 2027-01-03 18:09.

## Open sessions and agents
none

## Next briefs
none

## Key files
- todo/EG0131.md: acceptance, facts from the code and logs, notes for the design
- cmd/egw-desktop/win.go, checker.go, consent.go, main.go, tray.go, server.go, ui.html, consent_test.go
- docs/design/EG0100-desktop-google-consent.md and EG0100-mockup.html: the present sign-in entry
- .ai/DEVELOPMENT.md, section on running the desktop app
