# EG0131 design: Google sign-in prompt: a notification of External Gateway that stays, with a Sign in to Google button, and a banner above the tabs

Mockup: [EG0131-mockup.html](EG0131-mockup.html) (the notification, the banner, both messages, the other states).

## Decisions in brief

- Owner (2026-12-27): "EGW should prompt me to do this"; scope up to `designed`, no product code (Acceptance).
- Owner (2026-12-27): "Do not disturb" hides every notification; the owner adds External Gateway once to the Windows priority notifications, the docs say how (D9).
- Owner (2026-12-27): a large banner with "Sign in to Google" above every tab: here, while a link is open (D10). The permanent Google access state is EG0135, the API for external apps EG0136.
- One instance id per data dir gives the mutex name, the sender id and the link type (D1).
- Sender: `HKCU\Software\Classes\AppUserModelId\<id>` with `DisplayName`; no shortcut, no COM (D2).
- Click: a link type of the app's own that starts the exe with its own folders; `--` ends the flags, so nothing in a link can become a flag (D3).
- The started process hands the click to the running app, or becomes the app; an elevated running app counts as running (D4).
- A click asks the gateway anew: one link opens, several show in the banner, none or a failure shows a message on To-do (D5, D6).
- Quiet hour: per workspace the latest expiry and whether a notification was shown, in `state.json`, decided under the app lock where the links are stored (D7).
- The sign-in leaves the "N new problems" notification; one notification per workspace replaces its predecessor by tag (D7, D8).
- Off and on again in the tray: a held-back sign-in is raised by the next new link; after one was shown, none until the quiet hour is over (D7).
- Notifications still go out through PowerShell; no new module (D8).

## Acceptance

The todo's list, restated by number (its text is the binding one):
1. Every notification is sent as "External Gateway"; the present sender only when Windows refuses the registration.
2. Another `--data-dir` registers its own sender and click action and leaves the first one's.
3. The sign-in notification asks Windows to stay on screen; the others close as today.
4. It names workspace and Google site, has the button "Sign in to Google"; button and body do the same.
5. A click asks the gateway at that moment: one link opens, several open the app, whose banner lists all links of that answer.
6. No open link, or a failure: a message with the reason; no Google page and no dead address opens.
7. App not running: the click starts it and does the same, without waiting for a poll.
8. No link and no session key in the notification; an outside caller can cause at most what a click causes.
9. One notification per workspace, then none until a link first seen 1 hour or more after the latest expiry.
10. A new one replaces that workspace's earlier one, not another workspace's.
11. The sign-in has its own notification and is not counted in the other one.
12. "Notifications" off: none is shown, and one held back does not count as shown.
13. While a link is open, a large banner stands above the tabs on every tab, also when scrolled; one line and button per link; not repeated in the To-do list, still counted.
14. After a link was opened the app asks every 5 seconds, so the banner is gone within 15 seconds after the sign-in.
15. `docs/GDOCS.md` describes it, with the "Do not disturb" step.
16. Desktop check with a scratch gateway and a scratch app, Do not disturb and banner included.

## Anchors

- `cmd/egw-desktop/win.go`: `showToast`, `acquireSingleInstance`, `instanceMutex`, `openUnelevated`, `openWindow`, `xmlEscape`.
- `cmd/egw-desktop/consent.go`: `consentLoop`, `consentPollInterval`, `pollConsents`, `consentTodos`, `openConsent`, `openURL`, `parseConsents`, `consentRow`.
- `cmd/egw-desktop/checker.go`: `notifyNew`, `todos`, `todo`.
- `cmd/egw-desktop/main.go`: `main`, `app`, `stateFile`, `loadState`, `saveState`, `signalRunningInstance`, `previousInstance`, `uiURL`, `openUI`.
- `cmd/egw-desktop/gateway.go`: `info`, `gateway`, `adminToken`, `workspaceNames`, `workspaceKey`, `sha256Hex`.
- `cmd/egw-desktop/server.go`: `serve` (route map), `apiOverview`, `decode`.
- `cmd/egw-desktop/tray.go`: `redeployFromTray`, `trayReady`.
- `cmd/egw-desktop/ui.html`: `renderTodo`, `renderTabs`, `doTodo`, `loadOverview`, `selectTab`, the `eg-tab` start-up code.
- `cmd/egw-desktop/consent_test.go`: `TestConsentTodos`, `TestConsentPoll`, `TestConsentOpen`.
- `docs/GDOCS.md`: the paragraph on the desktop app's To-do item.

## Decisions

**D1. One id per instance.** `instanceID(dataDir)` = first 16 hex digits of `sha256Hex` over the lower-case absolute, cleaned path. `acquireSingleInstance` uses it (same mutex name as today for an absolute path), the sender is `ExternalGateway.<id>` and the link type is `externalgateway-<id>`. So a scratch instance never writes the installed app's keys.

**D2. Sender.** `registerSender(root registry.Key, id string) error` writes `Software\Classes\AppUserModelId\ExternalGateway.<id>` with `DisplayName` = `External Gateway`. `main` calls it and `registerClick` (D3) at every start, after the single-instance check and before the loops, so a moved exe repairs itself. `app.sender` holds the result; after an error it is the present PowerShell id. `root` is a parameter so that a test writes under a scratch key of its own. Rejected: a Start menu shortcut with the id (Microsoft's documented way: a visible file to create, move and remove, and COM code to set the property); a COM activator (needs a registered class and a message loop, and gives nothing the link type does not).

**D3. Click action.** `registerClick` writes `Software\Classes\externalgateway-<id>` (`URL:External Gateway`, `URL Protocol`) with the command `"<exe>" -tray -data-dir "…" -build-dir "…" -install-dir "…" -- "%1"`, absolute paths, each quoted by `syscall.EscapeArg`. Go's flag parsing stops at `--`: whatever stands in the link, even with quotes, stays a plain argument. `main` accepts exactly one such argument of the form `externalgateway-<id>:signin?ws=<name>` with its own id (`parseClick`); anything else, more arguments included, ends the process without any effect. `ws` must pass `validName`; other query keys are ignored, so a URL in the link is never read. If `registerClick` fails, the sign-in notification has no button and no launch link, its text says "Open External Gateway > To-do.", and it closes like the others.

**D4. Reaching the app.** A click starts an unelevated process. If no instance holds the mutex, that process is the app: it starts as with `-tray` and then runs `a.consentClick(ws)`. If one does, it posts `{ws}` to `/api/consent-click` of the port in `instance.json` with its `X-Session` (the way `signalRunningInstance` does), up to 10 seconds long while the port does not answer (the app may just be starting), and exits; if that fails it raises a plain notification "External Gateway does not answer. Quit it in the tray and start it again.". `acquireSingleInstance` today takes every error but "already exists" for "I am the first". An unelevated process that opens the mutex of an elevated app gets access denied, so `ERROR_ACCESS_DENIED` counts as held too.

**D5. What a click does.** `func (a *app) consentClick(ws string)`: `ws` not in `workspaceNames()` gives the failure message without the name. Else `fetchConsents(ws)` (split out of `pollConsents`, with the error kept; it does not use `consentGate`, which hides the reason) asks the gateway, and `holdConsents` (D7) stores the answer, so the banner shows all its links. Rows whose expiry has passed are dropped. One row: the https check of `openConsent`, moved to `openConsentURL(row)`, then `openURL`; success clears an older message. Several: `openUI` on To-do. None or an error: set the message (D6), then `openUI` on To-do. Two clicks at once run one after the other (a mutex of their own); a poll that started before a click's answer was stored does not overwrite it (a counter per workspace, compared under `a.mu`).

**D6. Messages.** `app.notice` = `{kind, title, text}`, in memory only, in `apiOverview` as `notice`; `renderTodo` shows it first, as in the mockup, with a Dismiss button (`/api/notice/dismiss`). A later click replaces or clears it. `openUI` for a click adds `&tab=todo` to the address, and the start-up code prefers it to the saved `eg-tab`; windows already open keep their tab and show the message on To-do.
- None open: "No Google sign-in is open for <ws>" / "A sign-in link lives 10 minutes. This one has expired or was already used. If Google access still fails, run the program that needs it again: the new link then appears here."
- Failure: "The Google sign-in for <ws> could not be opened" / the reason: "The gateway egw-<ws> does not answer. Once it runs, run the program that needs Google access again."; no admin token: "External Gateway has no valid admin token for <ws>. Set it on the <ws> tab."; 401: "The gateway refused the admin token of <ws>. Set it on the <ws> tab."; 404: "The gateway egw-<ws> is too old to list sign-ins. Re-deploy it."; other status: "The gateway answered <status>."; unreadable: "The gateway's answer could not be read."; not https: "The sign-in link is not an https address, so it was not opened."; browser: "The browser did not start: <error>."; unknown workspace: title "The Google sign-in could not be opened", text "This notification names a workspace that External Gateway does not have."

**D7. Quiet hour.** `stateFile` gains `consent: {<ws>: {latest_expiry, shown}}`; a file without it loads as empty, and old sign-in keys in `notified` are dropped by the next `notifyNew`. `holdConsents(ws, rows, now, click)` stores the rows and decides, in one step under `a.mu`, on every answer with rows, changed or not:
1. No entry, or `now` ≥ `latest_expiry` + 1 h: a new period, `shown` = false. An entry more than 2 hours ahead of `now` counts as none (the clock was set back).
2. `fresh` = some live row expires later than the old `latest_expiry`; then `latest_expiry` = the maximum over all rows. It never goes down.
3. Not `shown`, `fresh`, and notifications on: `shown` = true and a notification goes out. A click's answer sets `shown` without one, since the owner is already acting.
4. `state.json` is written before the notification is raised; the raise happens outside the lock.
So a failed poll, a restart of the gateway or the app and a finished sign-in change nothing, and of two checks at the same moment one raises. Off, then on after one was shown: none, until a link is first seen an hour or more after the latest expiry. Off, then on with none shown: the next new link raises it. `consentTodos` sets `Notify` false, so `notifyNew` neither shows nor counts a sign-in.

**D8. The notification.** `toastXML(t toastSpec) string` builds the content, `raiseToast(sender, spec)` (a variable, replaced in tests) sends it through PowerShell as today; `showToast(title, body)` stays for the other three callers. The sign-in: title "Sign in to Google for <ws>", body "<site> does not work until you sign in." (several sites: "gsheets and gcalendar do not work until you sign in."), `scenario="reminder"`, `launch` and the button "Sign in to Google" with the same link and `activationType="protocol"`, and a system "Dismiss" button. `Tag` = first 16 hex digits of `sha256Hex(ws)`, `Group` = `signin`: the same tag replaces on screen and in the notification centre. The link holds the workspace name only.

Probed on the owner's Windows 11 on 2026-12-27 from a real terminal, with a scratch sender and link type, both removed afterwards:
- The sender shows the registered `DisplayName`, with a generic icon (no `IconUri` was set).
- `scenario="reminder"` with a protocol button plus the system "Dismiss" button was still on screen after 30 seconds and until the owner clicked its button after 37 seconds. With the protocol button alone it was still there after 15 seconds. Staying for 60 seconds was not reached; the desktop check does that.
- The owner's click on the button, and a click by UI automation on the notification itself, each started the registered command with its link, unelevated.
- A second notification with the same tag and group replaced the first on screen, and the notification centre held one entry; with another tag it held two.
- An empty label gives the Dismiss button in the language of Windows ("Odrzuć" on this machine).
- Do not disturb was on, and no test notification appeared on screen until it was switched off.
Not probed: an elevated running app with an unelevated click.

**D9. Do not disturb.** While it is on, Windows shows no notification on screen and puts it in the notification centre; `scenario="reminder"` does not change that. Owner decision 2026-12-27: let it through. The owner adds External Gateway once under Settings > System > Notifications > Set priority notifications > Add apps; this works only for a sender of its own (D2). `docs/GDOCS.md` gives the step. The app neither changes that setting nor checks it. That the priority list lets it through is Microsoft's documented purpose of the list and not probed here: the desktop check proves it. If it does not, `scenario="urgent"` is the next candidate and goes back to the owner.

**D10. The banner.** `<div id="signin">` between `<header>` and `<nav class="tabs">`, empty when no link is open. `renderSignin()`, called by `loadOverview`, draws one line per item of `ov.todos` whose action is `google-signin`: "Sign in to Google for <ws>", "<site>/<env> does not work until you sign in. This link works until <time>." and the button "Sign in to Google", which runs `doTodo` with the item's index as the To-do row does today. So `todo` gains `until` (the expiry); no new endpoint. `position: sticky; top: 0` without a z-index keeps it in view on a scrolled page and under the drawer. The element is rewritten only when its HTML changed, so a pressed button keeps its busy state and the keyboard focus.
`renderTodo` leaves these items out of its list, since the banner stands right above it; the count on the tab and the dot of the workspace stay. If nothing else is left, the list says "Nothing else to do." instead of "All clear". The banner does not follow the "Notifications" switch: it is not a notification. Rejected: a banner inside `<main>` (scrolls away and is redrawn with the tab), a Dismiss button (it would hide the one thing the owner asked to see; it goes by itself).
How fast it goes: after `openURL` succeeded, `openConsent` and `consentClick` put the link's address and expiry in `app.consentWatch`. `consentLoop` ticks every 5 seconds; `consentDue(now)` gives all workspaces when 30 seconds have passed since the last full poll, else those with a watched link. A valid answer without the address, or the expiry, ends the watch; a failed poll does not. With the page's own refresh every 5 seconds the banner is gone within 15 seconds.
Limit: between an expired link and the next failed Google call no link is open and no banner shows. The gateway does not tell more today; EG0135 closes that.

## Test plan

New tests in `cmd/egw-desktop/toast_test.go` and `consent_notice_test.go`; `raiseToast`, `openURL`, `openUIFn` and the clock are replaced. Registry tests write under a scratch key of `HKCU\Software` and delete it.
1. `TestToastSender`: id and `DisplayName`; a root that refuses writes gives the PowerShell sender for all kinds.
2. `TestToastSender`: two data dirs; sender, click key and command of the first unchanged after the second.
3. `TestToastContent`: `reminder` only in the sign-in kind; no launch and no button in the others; without a click registration no button and no `reminder`.
4. `TestToastContent`: texts with one and two sites, label, equal links of button and body.
5. `TestConsentNoticeClick` (fake gateway as in `TestConsentPoll`): the notification's link, a newer one, another site's, two not polled yet (none opened, both in `todos()`); a poll started before the click does not overwrite its answer.
6. `TestConsentNoticeClick`: every row of D6 with its text; `openURL` never called, except in the browser case.
7. `TestConsentNoticeClick`: an app that polled nothing; `TestClickArgs`: the registered command split by Windows rules gives the instance's folders and one link. `TestSingleInstanceDenied`: a mutex whose security descriptor refuses the caller counts as held.
8. `TestToastContent`: neither `https` nor the session in the XML; `TestConsentNoticeClick`: unknown workspace, a link with a URL in it; `TestClickArgs`: a link with quotes and `-helper deploy`, a foreign id and a second argument are refused. `/api/consent-click` without `X-Session` answers 403.
9. `TestConsentQuietHour`: every case of the acceptance line with a fixed clock, plus the clock set back.
10. `TestToastContent`: tag equal for one workspace, different for two. On screen: probed (D8) and seen in the desktop check.
11. `TestNotifySeparatesConsent`: alone, with one other problem, with several.
12. `TestNotifySeparatesConsent`: off then on with none shown (the open link gives none, the next gives one), off then on with one shown (none).
13. `TestConsentTodos`: one item per open link with `until`, none for an expired one. What the page draws, on To-do, on a workspace tab and scrolled: the desktop check, with screenshots.
14. `TestConsentWatch` (fixed clock, fake gateway): opened then gone; opened then expired; none opened (30 seconds); gateway not answering keeps the watch; another workspace is not asked every 5 seconds.
15. `git grep -n "quiet hour" -- docs/GDOCS.md` and `git grep -n "priority notifications" -- docs/GDOCS.md`.
16. Desktop check, scratch gateway as in the EG0100 test plan item 8, scratch app `ExternalGateway-test.exe` with its own data, build and install folders. Start the app from a real terminal, not from an agent shell in the Claude app: its registry writes land in a private copy. Quit the scratch app before deleting its `state.json`: the running app would write it back. Do not disturb: off for the 60 seconds step with the owner's OK; then on, with the scratch sender in the priority list, one notification must show; the entry is removed afterwards. Export the installed app's two keys before and after and compare; delete the scratch keys at the end. One step with an elevated running app and an unelevated click (the owner confirms the UAC prompt).

Banner step: open the page on To-do and on the workspace tab, at 1200 and 420 pixels, scroll the latter; click the banner's button; then `POST /admin/reload` on the scratch gateway drops the link, as a finished sign-in does for the list, and the banner is gone within 15 seconds.

`TestConsentTodos` changes to `Notify` false.

## Not changed

- The gateway, its endpoints and the link's life of 10 minutes.
- `/api/oauth-consent/open` as a request, the tray menu, the 30 second poll while no link was opened.
- The text of the other notifications.
- No reminder after a dismissed notification (EG0132), no page for an expired link (EG0133), no word on the 7-day limit (EG0134).
