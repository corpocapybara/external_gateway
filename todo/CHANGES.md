# Changes

- 2026-11-25 EG0075 egw acme: mcp.call accepts only the read-only Rovo tools (getContentFormatGuide, getTeamworkGraphContext, getTeamworkGraphObject); any other tool is refused 403 validation
- 2026-11-28 EG0077 uonet connector: read-only Vulcan UONET+ e-diary ops (students, grades, attendance, timetable, exams, homework, messages) for edu.gdansk.pl
- 2026-11-30 EG0078 uonet: an expired answer within 60 s of a login fails without another login (at most one login a minute); refusal hints read only real class attributes; known limits in docs/UONET.md
