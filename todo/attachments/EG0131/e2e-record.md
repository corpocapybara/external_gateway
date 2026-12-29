# EG0131 desktop check (test.kind=e2e)

Runner: Claude Code (Opus) session 882068ea, 2026-12-29 23:37-23:58, owner at the desktop; scripts run in a real
terminal tab (not the agent shell), build de56b5d7 minus the last one-line config-row fix (a9c573c9 binaries).
Scratch: gateway `egw-test.exe` on 127.0.0.1:18931 (workspace egwtest, sites gdrive and gsheets with own access
secrets, fake Google client JSON), app `ExternalGateway-test.exe --data-dir/--build-dir/--install-dir` under the
todo temp folder, instance id 7c47079318ad4c74. Log: e2e-log.txt (tokens and consent URLs redacted).

| Step | Result |
|---|---|
| before | installed app: no ExternalGateway AUMID key, no externalgateway-* link type |
| a | notification raised 15 s after start (state.json shown=true); owner: name "External Gateway", clicked "Sign in to Google", accounts.google.com opened (400 from the fake client, expected); app then showed gdrive opened=True. 60 s on screen NOT timed (owner clicked earlier; UI Automation from the terminal could not see the toast; screen captures only cover a scaled part of the screen) |
| b | Chrome, ~1512 px: banner above the tabs on To-do and on the egwtest tab, two lines with end time; drawer above it; banner button -> line "Finish the sign-in in your browser" + "Open again". POST /admin/reload: both lines gone after 1.7 s. NOT done: 420 px (Chrome refused resize), sticky scroll (page too short) |
| c | link left to expire: `ended` message at 23:54:24 (the expiry second); link type opened by hand (same command as the button): app window came up, `ended` kept; gateway stopped + click: "Google sign-in for egwtest is not possible now"; new link, gateway stopped, no click: same message after 29.9 s (limit 45) |
| e | second notification of the workspace: owner saw one entry on screen and in the notification centre |
| d | app closed, owner clicked the notification: pid started with own -data-dir/-build-dir/-install-dir and `-- "<link>"`, link opened at once (opened=True) |
| f | app started elevated (UAC accepted), unelevated click: the elevated app (single process) opened the link |
| g | NOT done: owner did not approve the priority-list entry (Do not disturb not switched) |
| after | scratch app and gateway stopped by pid (elevated one via a second UAC prompt), scratch keys deleted, credential egw/egwtest/gclient deleted; installed app keys unchanged (still none) |
