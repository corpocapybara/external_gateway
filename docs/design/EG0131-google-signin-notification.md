# EG0131 design: Google sign-in prompt: a notification of External Gateway that stays, with a Sign in to Google button, and a banner above the tabs

Mockup: [EG0131-mockup.html](EG0131-mockup.html) (the notification, the banner, both messages, the other states).

## Decisions in brief

- Owner (2026-12-27): "EGW should prompt me to do this" and "this ought to be clearly visible in egw" (D8, D10).
- Owner (2026-12-27): "Do not disturb" hides every notification; the owner adds External Gateway once to the Windows priority notifications, the docs say how (D9).
- Owner (2026-12-27): a large banner with "Sign in to Google" above every tab (D10). The permanent Google access state is EG0135, the API for external apps EG0136.
- One instance id per data dir gives the mutex name, the sender id and the link type (D1).
- Sender: `HKCU\Software\Classes\AppUserModelId\<id>` with `DisplayName`; no shortcut, no COM (D2).
- Click: a link type of the app's own that starts the exe with its own folders; `--` ends the flags, so nothing in a link can become a flag (D3).
- The started process hands the click to the running app, or becomes the app; an elevated running app counts as running (D4).
- A click asks the gateway anew: one link opens, several show in the banner, none or a failure gives a message in the banner (D5, D6).
- Quiet hour: per workspace the latest expiry and whether a notification was shown, in `state.json` (D7).
- The sign-in leaves the "N new problems" notification; one per workspace, replaced and removed by tag (D7, D8, D10).
- Notifications still go out through PowerShell; no new module (D8).
- The banner stays with a message when a link ended and the app saw no sign-in; an opened link that is gone early counts as signed in (D10).
- While the gateway of an open link does not answer, a message replaces its line and button: the sign-in ends in the gateway, so it could not finish (D10).

## Acceptance

The todo's list, restated by number (its text is the binding one):
1. Every notification is sent as "External Gateway"; the present sender only when Windows refuses the registration.
2. Another `--data-dir` registers its own sender and click action and leaves the first one's.
3. The sign-in notification asks Windows to stay on screen; the others close as today.
4. It names workspace and Google site, has the button "Sign in to Google"; button and body do the same. No button only when Windows refuses the click registration.
5. A click asks the gateway at that moment: one link opens, several open the app, whose banner lists all links of that answer.
6. No open link, or a failure: a message in the banner with the reason; no Google page and no dead address opens.
7. App not running: the click starts it and does the same, without waiting for a poll.
8. No link and no session key in the notification; an outside caller can cause at most what a click causes.
9. One notification per workspace, then none until a link first seen 1 hour or more after the latest expiry.
10. A new one replaces that workspace's earlier one, not another workspace's; after a sign-in through a link the app opened it is removed, unless another link of the workspace is still open.
11. The sign-in has its own notification and is not counted in the other one.
12. "Notifications" off: none is shown, and one held back does not count as shown.
13. A large banner above the tabs on every tab, also when scrolled: a line and button per open link, "finish in your browser" once opened, a message when a link ended and the app saw no sign-in. While the gateway does not answer, a message in place of its lines and buttons. Not in the To-do list, links shown still counted, no "All clear" beside it.
14. After a link was opened the app asks every 5 seconds, so its line is gone within 15 seconds after the sign-in; a gateway that does not answer delays no other, and a link gone after that does not count as signed in.
15. `docs/GDOCS.md` describes it, with the "Do not disturb" step.
16. Desktop check with a scratch gateway and a scratch app, Do not disturb and banner included.

## Anchors

- `cmd/egw-desktop/win.go`: `showToast`, `acquireSingleInstance`, `instanceMutex`, `openUnelevated`, `openWindow`, `xmlEscape`.
- `cmd/egw-desktop/consent.go`: `consentLoop`, `consentPollInterval`, `pollConsents`, `consentTodos`, `openConsent`, `openURL`, `parseConsents`, `consentRow`.
- `cmd/egw-desktop/checker.go`: `notifyNew`, `todos`, `todo`, `refresh`, `changed`.
- `cmd/egw-desktop/main.go`: `main`, `app`, `stateFile`, `loadState`, `saveState`, `signalRunningInstance`, `previousInstance`, `uiURL`, `openUI`.
- `cmd/egw-desktop/gateway.go`: `info`, `gateway`, `adminToken`, `workspaceNames`, `workspaceKey`, `sha256Hex`.
- `cmd/egw-desktop/server.go`: `serve` (route map), `apiOverview`, `deploy`, `decode`.
- `cmd/egw-desktop/elevate.go`: `validName`.
- `cmd/egw-desktop/tray.go`: `redeployFromTray`, `trayReady`.
- `cmd/egw-desktop/ui.html`: `renderTodo`, `renderTabs`, `wsDot`, `doTodo`, `loadOverview`, `selectTab`.
- `cmd/egw-desktop/consent_test.go`: `TestConsentTodos`, `TestConsentPoll`, `TestConsentOpen`.
- `docs/GDOCS.md`: the paragraph on the desktop app's To-do item.

## Decisions

Owner scope for this todo: design up to `designed`, no product code before that.

**D1. One id per instance.** `instanceID(dataDir)` = first 16 hex digits of `sha256Hex` over the lower-case absolute, cleaned path. `acquireSingleInstance` uses it (same mutex name as today for an absolute path), the sender is `ExternalGateway.<id>` and the link type is `externalgateway-<id>`. So a scratch instance never writes the installed app's keys.

**D2. Sender.** `registerSender(root registry.Key, id string) error` writes `Software\Classes\AppUserModelId\ExternalGateway.<id>` with `DisplayName` = `External Gateway`. `main` calls it and `registerClick` (D3) at every start, after the single-instance check and before the loops, so a moved exe repairs itself. `app.sender` holds the result; after an error it is the present PowerShell id. The package function `showToast` becomes the method `a.toast(title, body)`, so all three callers (`notifyNew`, two in `tray.go`) send under `app.sender`; the two texts of the re-deploy move into `redeployDone(err error)`, which a test can call without UAC and tray. `root` is a parameter, also of `registerClick`, so that a test writes under a scratch key of its own. Rejected: a Start menu shortcut with the id (Microsoft's documented way: a visible file to create, move and remove, and COM code to set the property); a COM activator (needs a registered class and a message loop, and gives nothing the link type does not).

**D3. Click action.** `registerClick` writes `Software\Classes\externalgateway-<id>` (`URL:External Gateway`, `URL Protocol`) with the command `"<exe>" -tray -data-dir "…" -build-dir "…" -install-dir "…" -- "%1"`, absolute paths, each quoted by `syscall.EscapeArg`. Go's flag parsing stops at `--`: whatever stands in the link, even with quotes, stays a plain argument. `main` accepts exactly one such argument of the form `externalgateway-<id>:signin?ws=<name>` with its own id (`parseClick`); anything else, more arguments included, ends the process without any effect. `ws` must pass `validName`; other query keys are ignored, so a URL in the link is never read. If `registerClick` fails, the sign-in notification has no button and no launch link, its text says "Open External Gateway and click Sign in to Google.", and it closes like the others.

**D4. Reaching the app.** A click starts an unelevated process. If no instance holds the mutex, that process is the app: it starts as with `-tray` and then runs `a.consentClick(ws)`, once `trayReady` has set `a.onChange`. If one does, `forwardClick` calls `AllowSetForegroundWindow(ASFW_ANY)`, so that the running app may bring its window to the front, and posts `{ws}` to `/api/consent-click` with the `X-Session` of `instance.json` (the way `signalRunningInstance` does). It tries for 10 seconds and reads `instance.json` again before each try, since the app may just be starting. The handler checks `ws`, answers at once and does the work in a goroutine, so a slow gateway never looks like a dead app. If no try succeeds, a plain notification says "External Gateway does not answer. Quit it in the tray and start it again."; its sender is the id of D2 if that key exists, else PowerShell. `acquireSingleInstance` today takes every error but "already exists" for "I am the first". An unelevated process that opens the mutex of an elevated app gets access denied, so `ERROR_ACCESS_DENIED` counts as held too.

**D5. What a click does.** `func (a *app) consentClick(ws string)`: `ws` not in `workspaceNames()` gives the failure message without the name. Else `fetchConsents(ws)` (split out of `pollConsents`, with the error kept and a limit of 10 seconds; it does not use `consentGate`, which hides the reason) asks the gateway, and `holdConsents` (D7) stores the answer, so the banner shows all its links. Rows whose expiry has passed are dropped. One row: the https check of `openConsent`, moved to `openConsentURL(row)`, then `openURL`; success ends the messages `open`, `none` and `fetch`, not `ended`, and starts the watch (D10). Several: `openUIFn` (a variable, `openUI`), the banner lists them. None or an error: set the message (D6), then `openUIFn`. When "no answer" is set, by a click or by a poll, `a.refresh(ws, false)` runs first, so that To-do has "Start service" for a stopped gateway at once and not at the next check in up to 30 minutes. The button in the banner asks the gateway first too (`openConsent` calls `fetchConsents`): no answer sets the message "no answer". A valid answer goes through `holdConsents`; then the link of the same site and env opens, with the address of that answer. If it has none, nothing opens: the message is `none` when no link of the workspace is open, else the banner just shows the open ones. After any other failure the held link opens. When nothing opened, `openConsent` returns an error, so that the page does not say "Opened Google sign-in in your browser". Every end calls `changed()`, so the tray follows. Two clicks at once run one after the other (a mutex of their own); a poll that started before a click's answer was stored does not overwrite it (a counter per workspace, compared under `a.mu`).

**D6. Messages.** `app.messages[ws]` = `{kind, title, text}`, one per workspace, in memory only, in `apiOverview` as `messages`; the banner shows it on every tab (D10), with a Dismiss button (`/api/signin-message/dismiss`, body `{ws}`). A later message of the workspace replaces it, with one exception: "no answer" only covers an `ended` message, which shows again once the gateway answers, unless a new link came or the owner dismissed it before.
- `ended` (set by D10): "The Google sign-in link for <ws>: <site>/<env> ended" / "It ended at <time> and External Gateway saw no sign-in. No link is open now; a link lives 10 minutes. If Google access still fails, run the program that needs it again: a new link then appears here." When a second link of the workspace ends, both are named: "The Google sign-in links for <ws>: <a> and <b> ended" / "The last one ended at <time> and ...". While another link of the workspace is open, the sentence "No link is open now; a link lives 10 minutes." is left out.
- `none`: "No Google sign-in is open for <ws>" / "A sign-in link lives 10 minutes. This one has ended or was already used, or the gateway was restarted. If Google access still fails, run the program that needs it again: a new link then appears here." A click that finds no link keeps an `ended` message, which says more.
- `fetch`, title "The Google sign-in for <ws> could not be opened", text by reason:
  - no answer, with a title of its own, "Google sign-in for <ws> is not possible now": "The gateway egw-<ws> does not answer, and a sign-in needs it. Start or restart it on To-do or on the <ws> tab. Then run the program that needs Google access again." Set by a click, and by a poll while a link is held (D10).
  - no admin token: "External Gateway has no valid admin token for <ws>. Set it on the <ws> tab."; 401: "The gateway refused the admin token of <ws>. Set it on the <ws> tab."
  - 404: "The gateway egw-<ws> is too old to list sign-ins. Re-deploy it from the tray menu."
  - other status: "The gateway egw-<ws> answered <status>. Restart it on the <ws> tab."; unreadable: the same with "gave an answer that could not be read".
  - config: "The configuration of <ws> could not be read: <error>. Correct the file."
  - The texts for no admin token, 401, 404, another status, an unreadable answer and the configuration end with "An open sign-in then appears here. If none does, run the program that needs Google access again."; while a link of the workspace is shown, with "You can still try the button above." instead.
- `open`, title "The Google sign-in for <ws>: <site>/<env> could not be opened": not https: "The sign-in link is not an https address, so it was not opened. Check auth_uri in the Google client JSON of <site>, then run the program that needs Google access again."; browser: "The browser did not start: <error>. Use the button of this sign-in above to try again." The page's own button gives these too.
- Unknown workspace: title "The Google sign-in could not be opened", text "This notification names a workspace that External Gateway does not have."; kept under the empty name.
When they go: a valid answer with an open link of the workspace ends `ended`, `none` and `fetch`, except that `ended` stays when the open link was there before the other one ended; a valid answer without any link turns `fetch` into `none`, or back into the `ended` it covered (also when a further link ended meanwhile); a successful open ends `open`, and so does the end or loss of its link; Dismiss ends any. A dismissed "no answer" comes back only with a new click or when the gateway stops answering again after a valid answer; the lines stay away meanwhile.

**D7. Quiet hour.** `stateFile` gains `consent: {<ws>: {latest_expiry, shown}}`; a file without it loads as empty, and old sign-in keys in `notified` are dropped by the next `notifyNew`. `holdConsents(ws, rows, now, click)` first runs `endExpired(now)`, then stores the rows and decides, in one step under `a.mu`, on every answer with rows, changed or not:
1. No entry, or `now` ≥ `latest_expiry` + 1 h: a new period, `shown` = false. An entry more than 15 minutes ahead of `now` counts as none (a link lives 10 minutes, so the clock was set back). `loadState` reads `consent` on its own, also when `notified` is missing; a missing or broken file gives no entry.
2. `fresh` = some live row expires later than the old `latest_expiry`; then `latest_expiry` = the maximum over all rows. It never goes down.
3. Not `shown`, `fresh`, and notifications on: `shown` = true and a notification goes out. A click's answer with a live row sets `shown` without one, fresh or not, since the owner is already acting.
4. `state.json` is written before the notification is raised; the raise happens outside the lock.
So a failed poll, a restart of the gateway or the app and a finished sign-in change nothing, and of two checks at the same moment one raises. Off, then on after one was shown: none, until a link is first seen an hour or more after the latest expiry. Off, then on with none shown: the next new link raises it. `consentTodos` sets `Notify` false, so `notifyNew` neither shows nor counts a sign-in.

**D8. The notification.** `toastXML(t toastSpec) string` builds the content, `raiseToast(sender, spec)` (a variable, replaced in tests) sends it through PowerShell as today; `a.toast` (D2) uses it too. The sign-in: title "Sign in to Google for <ws>", body "<site> does not work until you sign in." (two: "gsheets and gcalendar do not work until you sign in."; more: "gsheets, gcalendar and 2 more"; the names of the live rows without the env, each once, sorted), `scenario="reminder"`, `launch` and the button "Sign in to Google" with the same link and `activationType="protocol"`, and a system "Dismiss" button. `Tag` = first 16 hex digits of `sha256Hex(ws)`, `Group` = `signin`: the same tag replaces on screen and in the notification centre. The link holds the workspace name only. `removeToast(sender, ws)` (a variable) calls `ToastNotificationManager.History.Remove(tag, group, sender)` the same way (D10).

Probed on the owner's Windows 11 on 2026-12-27 from a real terminal, with a scratch sender and link type, both removed afterwards:
- The sender shows the registered `DisplayName`, with a generic icon (no `IconUri` was set).
- `scenario="reminder"` with a protocol button plus the system "Dismiss" button was still on screen after 30 seconds and until the owner clicked its button after 37 seconds. With the protocol button alone it was still there after 15 seconds. Staying for 60 seconds was not reached; the desktop check does that.
- The owner's click on the button, and a click by UI automation on the notification itself, each started the registered command with its link, unelevated.
- A second notification with the same tag and group replaced the first on screen, and the notification centre held one entry; with another tag it held two.
- `History.Remove(tag, group, id)` took one of two test entries out of the notification centre and left the other (sent silently, under the PowerShell id).
- An empty label gives the Dismiss button in the language of Windows ("Odrzuć" on this machine).
- Do not disturb was on, and no test notification appeared on screen until it was switched off.
Not probed: an elevated running app with an unelevated click; removal of a notification that is on screen. The desktop check does both.

**D9. Do not disturb.** While it is on, Windows shows no notification on screen and puts it in the notification centre; `scenario="reminder"` does not change that. Owner decision 2026-12-27: let it through. The owner adds External Gateway once under Settings > System > Notifications > Set priority notifications > Add apps; this works only for a sender of its own (D2). `docs/GDOCS.md` gives the step. The app neither changes that setting nor checks it. That the priority list lets it through is Microsoft's documented purpose of the list and not probed here: the desktop check proves it. If it does not, `scenario="urgent"` is the next candidate and goes back to the owner.

**D10. The banner.** `<div id="signin">` between `<header>` and `<nav class="tabs">`, empty when there is no open link and no message. `renderSignin()`, called by `loadOverview`, draws first one line per item of `ov.todos` whose action is `google-signin`, the one that ends first on top, then one line per message.
- Link: "Sign in to Google for <ws>: <site>/<env>" / "<site>/<env> does not work until you sign in. The link works until <time>." with the button "Sign in to Google", which runs `doTodo` as the To-do row does today. Once opened: "Finish the sign-in in your browser. The link works until <time>." and a plain button "Open again". `todo` gains `until` and `opened`; its `Detail`, no longer shown, becomes that text.
- Message: title and text of D6 with Dismiss; `ended` and `open` in the warning colours, so that beside an open link only the link is red, `none` neutral, `fetch` in the problem colours. Its text is at most 860 px wide, and "sign-in" in a title does not break at its hyphen.
Page: `position: sticky; top: 0; z-index: 1; max-height: 45vh; overflow-y: auto`; the drawer and its background get `z-index: 2`. The element is rewritten only when its HTML changed, so a pressed button keeps its busy state and the focus. `renderTodo` skips the link items inside its `map`, so each row keeps its index in `ov.todos` for `doTodo`. The count on the tab stays. While the banner shows anything and the list is empty, To-do says "Nothing else to do." instead of "All clear"; a message other than `none` makes the dot of its workspace at least yellow. The banner ignores the "Notifications" switch: it is not a notification. On the way: the count badge takes `--accent-text` (white on light red is unreadable in dark), and up to 760 px "Last check" goes on its own line so that both header buttons stay in the first.
Watch: a successful open puts the link's address and expiry into `app.consentWatch[ws]` (a map by address, so several links are held). `consentLoop` ticks every 5 seconds from the start of the app, and each tick and each `apiOverview` first ends the held links whose time is over (`endExpired(now)`), so the line of a link and its `ended` message change places at once. `consentDue(now)` gives the workspaces to ask: those with a watched link, and all when 30 seconds have passed since the last full round (the first after 15 seconds, as today). Each workspace is asked in its own goroutine, never twice at a time, with the limit of 10 seconds of `fetchConsents`; `consentPolling` becomes a flag per workspace.
What happens to the held links of a workspace:

| The app gets | Held links |
|---|---|
| valid answer without a watched link, before its end | signed in: the watch ends; `removeToast` if no link of the workspace is left at that moment (it is not made up for later: the notification then stays until dismissed) |
| the same, but the last answer before it was "no answer" (a flag per watched link, cleared by a valid answer that has the link) | the restart may have dropped it: gone, no `removeToast`; "no answer" becomes `none`, or just ends when another link is open |
| valid answer without a link not watched, before its end | used elsewhere or dropped by a reload: gone, no message (if "no answer" stood: `none`, or nothing when another link is open) |
| no answer, or `GatewayUp` false | kept until their end, the watch too, but not shown: neither in the banner nor in `todos()`. If one is held, the message "no answer" is set |
| no valid admin token, 5xx, unreadable, workspace config not readable | kept until their end and shown, the watch too |
| 404 or another status, no Google OAuth env in the config | gone, no message, as today |
| nothing: the end of a link is reached (`endExpired`) | gone, message `ended`; while the gateway does not answer, "no answer" stays instead and becomes `none`, or the `ended` it covered, at the next valid answer without a link |

The consent listener lives in the gateway process, so a stopped gateway cannot finish a sign-in, and a started one has lost the link. That is why the lines go while it does not answer. If it only hung, the next valid answer brings them back. `app.consentDown[ws]` holds this state; every valid answer clears it. `consentGate` returns a reason instead of a bool: "no OAuth env" drops, "not reachable" and "no token" keep.
Accepted: a sign-in refused at Google also ends an opened link early, so it counts as signed in; the next failed call opens a new link and the banner is back. A gateway restart that falls between two polls looks like a finished sign-in too. When no link was seen at all, no banner shows: EG0135.
Rejected: a banner inside `<main>` (scrolls away); messages on To-do only (a missed sign-in must be seen on every tab); a Dismiss button on an open link (it would hide the one thing the owner asked to see).

## Test plan

New tests in `cmd/egw-desktop/toast_test.go` and `consent_notice_test.go`; `raiseToast`, `openURL`, `openUIFn`, `serviceState` (which becomes a variable) and the clock are replaced. Registry tests write under a scratch key of `HKCU\Software` and delete it.
1. `TestToastSender`: id and `DisplayName`; new-problem, sign-in and both re-deploy notifications reach `raiseToast` with the own sender; a closed root key (every write fails) gives the PowerShell sender for all.
2. `TestToastSender`: two data dirs; sender, click key and command of the first unchanged after the second.
3. `TestToastContent`: `reminder` only in the sign-in kind; no launch and no button in the others.
4. `TestToastContent`: texts with one, two and four sites and one site in two envs, label, equal links of button and body; without a click registration no button, no `reminder`, the other text.
5. `TestConsentNoticeClick` (fake gateway as in `TestConsentPoll`): the notification's link, a newer one, another site's: `openURL` once, `openUIFn` never; two not polled yet: none opened, both in `todos()`, `openUIFn` once; a poll started before the click does not overwrite its answer; two clicks at once.
6. `TestConsentNoticeClick`: every text of D6 set by a click, `openUIFn` once each; "no answer" with a stopped service gives the "Start service" item in `todos()`; a click after a link ended keeps `ended`; `openURL` never called, except in the browser case.
7. `TestConsentNoticeClick`: an app that polled nothing; `TestClickArgs`: the registered command split by Windows rules gives the instance's folders and one link. `TestSingleInstanceDenied`: a mutex whose security descriptor refuses the caller counts as held. `TestForwardClick`: `instance.json` that appears or changes between tries, a handler that answers before a slow gateway does, no answer gives the notification (short time limit as a parameter). The start itself: step d of the desktop check.
8. `TestToastContent`: the content raised by `holdConsents` for a row with a URL, in an app with a session, holds neither. `TestConsentNoticeClick`: unknown workspace, a link with a URL in it. `TestClickArgs`: a link with quotes and `-helper deploy`, a foreign id and a second argument are refused. `TestConsentClickSession`: `/api/consent-click` without `X-Session` answers 403.
9. `TestConsentQuietHour`: every case of the acceptance line with a fixed clock, plus: the clock set back by 30 minutes, `state.json` missing, broken, and with `consent` but no `notified`, a click that sets `shown`.
10. `TestToastContent`: tag equal for one workspace, different for two. `TestConsentWatch`: removal as in item 14.
11. `TestNotifySeparatesConsent`: alone, with one other problem, with several.
12. `TestNotifySeparatesConsent`: off then on with none shown (the open link gives none, the next gives one), off then on with one shown (none); `redeployDone` raises its message while off.
13. `TestConsentTodos`: one item per open link with `until` and `opened`, none for an expired one. `TestConsentMessages`: ended without a sign-in seen; ended while the gateway did not answer; gone after it was opened; gone early, not opened; two ended, both named; one ended while the other is open; new link; `fetch` then a valid empty answer, `fetch` then a valid answer with the same link; no answer while a link is held: message, no link in `todos()`, "Start service" there; then back with the link, back without it (`none`), the end passing meanwhile (`none`), dismissed meanwhile; back with one of two links (no message); an `ended` message covered and shown again; no answer with no link held: no message; an answer stored after the end but before the next tick still gives `ended`; `open` ends with its link; dismissed; two workspaces; every row of the table in D10 (`healthz` failing, no answer, 500, unreadable, no token, config not readable, 404, no OAuth env). What the page draws: step b of the desktop check.
14. `TestConsentWatch` (fixed clock, fake gateway): opened then gone (notification removed); opened then gone with a second link open (kept); opened then expired (kept); two opened, one by banner and one by click, one gone: the other still asked every 5 seconds; none opened: 30 seconds; no answer keeps the watch, and the link gone after it leaves the notification; no answer, back with the link, then gone: notification removed; a gateway that hangs does not delay another; first round after 15 seconds, a watched link before it.
15. `git grep -n "quiet hour" -- docs/GDOCS.md` and `git grep -n "priority notifications" -- docs/GDOCS.md`.
16. Desktop check, `test.kind=e2e` with runner, steps and screenshots. Scratch gateway as in the EG0100 test plan item 8, with two sites `gdocs` and `gsheets` that have access secrets of their own, so two links can be open. Scratch app `ExternalGateway-test.exe` with its own data, build and install folders, started from a real terminal, not from an agent shell in the Claude app: its registry writes land in a private copy. Quit the scratch app before deleting its `state.json`: the running app would write it back.
   Before: export the installed app's two keys; note the state of Do not disturb and of the priority list. Ask the owner's OK for each: switching Do not disturb off, switching it on, the entry in the priority list, the UAC prompt.
   a. Do not disturb off: the notification shows the name External Gateway, is on screen after 60 seconds, its button opens the link.
   b. Banner with two links: on To-do and on the workspace tab, at 1200 and 420 pixels, the latter scrolled, with the drawer open; each button opens its own link; the line then says to finish in the browser. `POST /admin/reload` drops the links, as a finished sign-in does for the list: both lines are gone within 15 seconds, and so is a notification still on screen.
   c. Quit the app, delete `state.json`, start it, a new notification; let its link expire: the banner says so on every tab; the button of the notification, still on screen, opens the app with that message. Then stop the scratch gateway and open the link type by hand (`Start-Process "externalgateway-<id>:signin?ws=egwtest"`), since the click took the notification away: "not possible now". With a new open link, stop the gateway without a click: within 45 seconds the same message stands in place of the line.
   d. `state.json` deleted, a new notification, the scratch app closed: its button starts that instance with its own folders and opens the link.
   e. A second notification of the workspace replaces the first on screen.
   f. Elevated scratch app, unelevated click: the same app acts, its window comes to the front.
   g. Do not disturb on, the scratch sender in the priority list: a notification shows on screen.
   After: Do not disturb and the priority list as noted before; stop scratch app and gateway by pid, also the one started by the click; compare the installed app's keys; delete the scratch keys, the credentials `egw/egwtest/*` and the scratch folders.

`TestConsentTodos` changes to `Notify` false. `TestConsentOpen` gains the button of the banner: no answer (message, nothing opened), link gone (`none`, nothing opened), a newer link of the same site and env (that one opens), only a link of another site (nothing opened, no `none`), answer 500 (the held link opens).

## Not changed

- The gateway, its endpoints and the link's life of 10 minutes.
- `/api/oauth-consent/open` as a request, the tray menu, the 30 second poll while no link was opened.
- The rest of the page: the light badges, button outlines and long paths keep their present look.
- The text of the other notifications.
- No reminder after a dismissed notification (EG0132), no page for an expired link (EG0133), no word on the 7-day limit (EG0134).
