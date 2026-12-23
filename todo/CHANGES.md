# Changes

- 2026-11-25 EG0075 egw acme: mcp.call accepts only the read-only Rovo tools (getContentFormatGuide, getTeamworkGraphContext, getTeamworkGraphObject); any other tool is refused 403 validation
- 2026-11-28 EG0077 uonet connector: read-only Vulcan UONET+ e-diary ops (students, grades, attendance, timetable, exams, homework, messages) for edu.gdansk.pl
- 2026-11-30 EG0078 uonet: an expired answer within 60 s of a login fails without another login (at most one login a minute); refusal hints read only real class attributes; known limits in docs/UONET.md
- 2026-12-04 EG0085 slack.file_content serves images (png/jpeg/gif/webp) and PDF as base64 with an encoding field; new op field slack_file_max_bytes (default 1 MB, max 10 MB)
- 2026-12-04 EG0086 Example slack.messages returns files[] metadata and legacy attachments[] (unfurl/bot card) text
- 2026-12-04 EG0081 postgres.exec: one DELETE/UPDATE with WHERE on dev/stg, row cap, preview; env_scope constraint; int params refuse fractions
- 2026-12-07 EG0089 Gmail enabled for a workspace (list_mailboxes, search, read, send); docs/GMAIL.md gains a no-echo App Password store script, a Verify step and the search criteria note
- 2026-12-09 EG0095 uonet: a 409 from the messages host on a long-idle session now triggers one re-login instead of failing every call until restart
- 2026-12-12 EG0099 Google Sheets ops gsheets.list/get/read/update/append on a gsheets site sharing the gdocs OAuth tokens; new array param type
- 2026-12-12 EG0101 [contract] uonet.messages items gain pupil (the child, parsed from the mailbox name); uonet.message gains pupils and fetches api/Skrzynki before the detail
- 2026-12-18 EG0105 [contract] gmail.search/hotmail.search (and example email.search) take an optional text param: server-side IMAP SEARCH TEXT ANDed with since/before, newest 200 matches
- 2026-12-20 EG0106 egw logs every rejected Google OAuth consent callback (reason expired/superseded/bad_state/replay) and every dropped pending consent
- 2026-12-21 EG0109 grafana.es: prod log search through Grafana (Elasticsearch _msearch) over a gateway-supervised Teleport app tunnel; http-rest sites can use teleport_app instead of base_url
- 2026-12-22 EG0110 New op grafana.query: read-only Grafana /api/ds/query (raw InfluxQL SELECT/SHOW) through the Teleport app tunnel, limited to the op's datasource uid allow-list (ds_query block)
- 2026-12-22 EG0114 deploy/update.ps1 checks every workspace's config and ops with the new egw.exe --check-config and stops before touching any service when one is refused
- 2026-12-22 EG0118 egw-desktop: publish checks config and ops with the installed egw.exe first and writes nothing if refused; failed elevated actions are reported and re-checked
- 2026-12-22 EG0119 deploy/update.ps1 exits 1 and names the gateways that did not come up, instead of printing Deploy done
- 2026-12-23 EG0116 grafana.es on the live workspace now searches any logs-* index (was one application's logs); docs/TELEPORT.md says what that exposes.
