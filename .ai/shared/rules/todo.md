# ToDo and handovers (repos with `todo/_config.yaml`)

**ToDo** is the tool for open work. It replaced the repos' old to-do list files. It is **not** Claude Code's
Task/TaskCreate tools or any in-session task list: "todo" and "the ToDo tool" mean this tool.
One todo = one file `todo/<ID>.md`. `todo/PRIORITY.md` lists every open todo in the order to take it (priority,
then `order`, then id). Work from the repo's main checkout, never inside a worktree.

**The tool is available** when the `todo` command is on PATH (a shim that runs
`C:/dev/shared/todo/server-go/bin/todo.exe`; run it from your own folder, e.g. `todo list`). Then edit todos and
handovers **only** through it (`todo list|show|new|set|move|…`); never by hand or with plain git. `todo <cmd> --help`
prints each command's options and examples; **DESIGN.md**, cited below by section, is the tool's design
(`C:/dev/shared/todo/DESIGN.md`): what the tool checks, refuses and prints is there, not here.
**CLI edits** (`set move block unblock`) are pending: written to the working tree, not committed; `new` and
`subtask` commit at once. Master gets a `todo:` commit only on creation, on a **park** (the claim released by
`todo work clear`, a handover or the session's end, or `owner_question` set or cleared, `external_blocker` set)
when the todo's content changed, on an `external_blocker` lift, and on done; workflow state (state, history,
review, test, branch) stays out of git (DESIGN.md 4.0, 14.7). `todo commit` commits every pending edit, workflow
included, when another clone must see it. Every rule above the last section applies **only while the tool is
running**; **without the tool** see the last section.

**A todo goes to the store of the repo whose code it changes**, not the one you work in (user, 2026-11-30): a gap in
egw, the ToDo tool, Watchdog, env-guard or a claude-shared hook is filed in that tool's own store with
`todo new --repo <store>`; the store paths are the prefix table in `C:/dev/STRUCTURE.md` (egw: `EG`,
`C:/dev/apps/external_gateway`).
**From another repo** only `todo new --repo <repo>` writes (a draft; `todo list --inbox` there shows it; DESIGN.md 15),
except from the store config's `work_repo`, where every command with `--repo <store>` runs as from the store (T0219).
Into a **non-git target** it is one write at once (id from `todo/_counter`, no commit, no queue); `todo split
--to-repo` (run from the home repo) writes a non-git target's parts as one nogit write (DESIGN.md 15, 16; design
`C:/dev/shared/todo/docs/design/nogit-cli-writes.md`). **Read another store** with `todo show ID --repo <repo>` /
`todo list --repo <repo>`, never by opening its `todo/*.md` or `_config.yaml`.
**Name another repo by its absolute path**: `todo <cmd> ID --repo C:/abs/repo`, or start the command with one plain
`cd C:/abs/repo &&` or `cd C:/abs/repo;` (TD0420: before `todo remove`, `todo split` or a sign-off the approval
guard reads that leading `cd` as naming the repo and judges the approval for that repo). A relative `cd` is refused:
after it the approval guard cannot tell which repo the call writes (TD0475). The guard reads Bash escaped quotes
as bash does (gated, not refused) and refuses a Bash command holding a CR that names a remove, split or sign-off
move; it gates a walking move that carries a sign-off (`move ID in-progress --evidence design_review.signoff=owner`
from refined, `move ID tested --evidence review.signoff=owner` from in-review) as that key's sign-off with the same
sentence (TD0719).

## States
`draft` → `refined` → `designed` → `in-progress` → `in-review` → `reviewed` → `in-testing` → `tested` →
done. Each history entry is one step. An agent's forward `todo move ID STATE` may name a later state when the work of
the states between is done: the tool walks every step, each with its own checks and entry, the `--evidence` given
at once (TD0566, owner 2026-11-29); a refused step writes nothing. Backward moves are allowed (`in-review` and later →
`in-progress`, `reviewed` and later → `in-review`, `designed` → `refined`); they clear `review` and `test`, and on
redesign `design_review`. Two exceptions: `in-testing` → `reviewed` and `tested` → `reviewed` (TD1211, owner
2027-01-02) keep `review` while the branch head equals `review.head` (a failed `todo deliver --test` on that head goes
there, and `todo deliver` when master moved in the branch's folders); a move into `in-review` keeps review.signoff
and `review.head` when that head is `none` or still the branch head, so re-entering `reviewed` on it asks no second
sign-off (TD0690, owner 2026-12-11); a branch head that moved through `tests/` paths only keeps it too, as the new
`review.head` (TD0740, owner 2026-12-12), and so does a rebase, by `todo deliver` or by hand, that left the branch's
own patch unchanged (TD1113, TD1114, owner 2026-12-22); any other change clears it, and `todo deliver` stops a signed
todo at `in-review`. A CLI move that keeps it commits the store's pending edits first; the commit check accepts it by the same two rules. The retired `no-design-needed` state takes no new todos (DESIGN.md 3.1).

| State | Means | Needs (cumulative) |
|---|---|---|
| `draft` | Someone wrote it down (a found-work report, the owner, a `TODO` note). A title is enough. | — |
| `refined` | Refinement review done (below); acceptance still open to the design step | non-empty `acceptance`; `refine_review` passed |
| `designed` | Design written and passed the design critics, or no design needed; **acceptance frozen** | `design` link and `design_review` passed; or `design: none` (never `size: L`; above S a move note gives the reason) |
| `in-progress` | Dispatched | `branch`; never `size: L` (split it), except an umbrella parent (below) |
| `in-review` | Review lanes running | — |
| `reviewed` | Review lanes passed | `review` block: `head`, `lanes` |
| `in-testing` | Tests running on the reviewed head | — |
| `tested` | Tests passed on the reviewed head | `test` block: `head` equal to `review.head`, and the run (Test runs) |

**Reopen** (TD0672, TD0673): `todo reopen ID STATE` brings a done todo back into `draft`, `refined`, `designed` or
`in-progress`, at or before its last state, in any store (git: restored from history; without git:
`todo/done/<ID>.md` moves back); `todo done` then judges it only on commits after the reopen.

**Umbrella parent** (TD0764, owner 2026-12-14): a size L todo with sub-todos does no branch work itself; with its own
`work_repo: none` it moves to `in-progress` and on with no branch (`todo move ID in-review work_repo=none`), the
agent move check `umbrella` needing a live sub-todo (`parent: ID`) at the step into in-progress, or an `umbrella-key:`
line with rows naming another id, wherever they live (TD1185). It closes by the
"Without git" path: `review.lanes=none` with a `no-panel:` note, heads `none` with a proof, evidence, announce, and
under a flow with `tests` a test block of a listed kind (e.g. e2e naming its sub-todo's run). A todo with an
`umbrella-key:` body line and no `branch` (TD1117) instead closes by itself in any live state: `todo done`, and the web
server's umbrella sweep every 10 minutes, close it in its own store once every row of its table is done or removed in
its own store, with no evidence, override or session of its own. Its rows are the body's lines that open with a todo id
(table or list); an unfiled row, a live sub-todo, an external_blocker, an owner_question or another session's claim
holds it too, and `kept <ID>:` says which.

**Blocked is not a state** (TD0552, owner 2026-11-28): a todo may name a live blocker (an undone id in `blockers`,
foreign ids too) in any state. **Blocker kinds** (TD1158, owner 2026-12-29), per entry: a plain `ID` lets the todo
be refined and designed while it is live, `ID@refined` lets it be refined only, `ID@draft` keeps it in `draft`
(`todo block T0042 T0040@draft`); a forward move above the lowest such ceiling is refused. `todo assign`, `todo
deliver` and `todo done` never look at blockers (DESIGN.md 3.1).

### Starting work

**Starting work: `todo assign ID`** (owner 2026-11-11), the first step of any work on a todo in any state, claims it
for this session. Taking a todo no other session holds (none named and the task is to take one: the top unclaimed
one of `PRIORITY.md` with no live blocker holding its next move, no `owner_question` or `external_blocker`) and choosing where its work runs
(here, a subagent, a session) are the agent's call (owner 2026-12-23): assign it, never ask the owner whether to;
work the owner named a place for goes there.
Refused: another session holds it: stop and report (an orchestrator skips it). Take a claim over
(`--takeover`) or clear another holder's only on the brief's or the owner's word, or when that session is gone;
"needs --session": carry on without the claim. **When the step is done** (the todo moved on) **or the session stops
working on it**, release it with `todo work clear ID` so the next session can assign it (DESIGN.md 17). A session whose
claim was released (a step end, a turn's end) runs `todo assign ID` again before it works on the todo; `move`, `set` and
`split` refuse a session without a claim while another session holds the todo (TD0359).
**A to-the-end run** (the owner or the brief says "to the end", deliver or finish it; owner 2026-11-21) assigns with
`todo assign ID --to-end`: the claim then survives step ends while the session works or waits on background work
(no re-assign after a move); it ends when a turn ends with nothing pending (in delivery: at the end after the question below), on an API error (e.g. a usage limit), or
with the session: a desktop session once archived or deleted, a terminal session when its process exits.
**A turn end short of done is asked about once** (TD0807, owner 2026-12-16): the Stop hook stops a turn that ends with nothing pending
while a todo you assigned is in-progress to tested, and names the ways on: finish it, hand it over, set `owner_question`
or `external_blocker`, or, only for a stop the owner named, `todo work clear ID --no-handover`.
A Claude session whose transcripts (subagents included) and claim are idle 1 h counts as stalled: the next `todo
assign` of that todo, `todo work list` or a running web server (`serve.ps1`, within 30 s, TD0549) releases its claim and
leaves state, branch and worktree as they are (TD0532, owner 2026-11-26); a session that resumes after that runs `todo
assign ID` again. `todo assign ID --worktree` also checks out the todo's branch (default `agent/<id>`) in
`.worktrees/<ID>` and records it in the `branch` field (TD0360). `todo assign` prints the todo's fields, body,
acceptance, `work_repo`, `attachments`, `review` and `test` (TD1156; the body with the rules block, a section index whose full text is one `todo rules STATE` or `todo rules --section NAME` away, TD1182), and `todo move` prints `ID now STATE ...` after the move, so neither needs a `todo show` (TD0566).
`todo assign` also prints the todo's temp folder (TD0981): set TEMP, TMP and TMPDIR to it for every command and test
run, never the bare user Temp folder.
A session that starts a child for work touching a todo it holds tells the child in its brief that the parent keeps the
claim and the child must not assign it.

### Refinement

**`draft` → `refined`: the refinement review.** The orchestrator refines the todo itself, through the tool,
for every size: no refiner agents (owner 2026-12-21, T0467). Refining means:
1. Set every field: `priority` from the project's goals (`P!` for really important work, at most 5 open per repo,
   DESIGN.md 22; a todo whose parent in the same repo counts does not count itself, and losing that exemption is
   never refused, TD0747; `P4` for trivial / nice-to-have work), `bucket` from the files it touches (replace
   `unset`), `size`.
   Decide the **risk**: high when it touches a public API, persistence/schema, concurrency or another bucket, else low.
   In a store without git, set `work_repo` (the repo the work lands in: a path, absolute or relative to the dev root
   `C:/dev`, e.g. `shared/todo-tasks`; or `none`) unless the store config has a
   default; an agent's move into `designed` is refused as `work-repo` without one (TD0488).
2. Write acceptance as checkable outcomes (an observable behaviour, an exact test or command, a file). Each one
   traces to the todo's problem, and nothing goes beyond it. A test item names the affected tests, never a full suite
   (core rule "Tests stay quick"), unless it quotes the owner's sign-off with its date (CS0189).
   A measurement or investigation todo (its deliverable is a number or a finding) ships a report,
   `docs/reports/<ID>-<slug>.md` with the script that reproduces it beside it ("Reports"), committed on the todo's
   branch; its acceptance names that file, never the todo body, which `todo done` deletes (owner 2026-12-28, CS0063).
3. Check the claim against the code. Already implemented: say so with `file:line`. Duplicate or superseded:
   report it, don't refine it. Work wholly in another project -> `todo move-repo`; work in two projects ->
   `todo split ... --to-repo R`.
4. Make it **one atomic change** (one branch, one merge), even if the feature is still incomplete. Too big: narrow
   it to the first slice and create the others as `draft` todos ordered with `blockers`; an umbrella parent with no
   acceptance of its own is unlinked and reported. A todo whose title, body or linked design names more than one
   tool or deliverable is split here, before design (`todo split`, one todo each); the critic checks title and body
   (and a linked design's task list) and reports one covering more as blocking (TD0574).
5. Put every uncertainty only the owner can settle to the owner as a question (not a wording question a probe
   settles: "Acceptance freeze"). If one cannot wait, record it as a blocker or in the body;
   the todo stays `draft` until it is answered.

**Name each critic spawn** (spawn check, TD0639): the todo id and `refine` in its description, and its lane: M, L or
risk high one spawn per lane (`Refine critic TD0042 scope`), else one for both (`Refine critic TD0042 scope tests`).
Then an **independent critic agent** (never the author) checks the todo. **Hard rule: review until green.** Apply
or reject (with a reason) its findings and send the changed todo to a critic for another round. Only a round that
returns PASS with no open **blocking** finding lets the todo move to `refined`; a written fix is not a pass, notes
go to the design step (one it leaves open goes to the follow-up todo, "Found work"), and a finding naming a missing test
or an unproven acceptance item is blocking. Rounds follow the core rule "Review loops converge"
(`.ai/shared/rules/core.md`): round 1 is a full pass (each acceptance item checked for traceability, checkability
against the code and a named test; stress-style acceptance moves to an opt-in script; an item that demands a full
suite without the owner's quoted sign-off is blocking, CS0189), later rounds verify the fixes
only. Every critic brief states "round N" and, from round 2, carries the finding ledger and the diff (bigger cap: about
40 tool calls, 500 words; a blocking defect in unchanged text is "missed in round 1"). There is no round limit: until a
round is green, fix and run the next round, with one rewrite per round and from round 2 one verifier, never a relaunch
of the round-1 lanes (one exception: a todo that grows to M/L or risk high after a combined round-1 critic adds the
critic of the lane that critic did not run on its own, "Review lanes"; that added lane critic is not a relaunch); a
finding the critic defers to design is a note unless it names a missing test or an unproven acceptance item (core
"Tight rounds", T0472). A round counts only when the critic ends with `checked: …`; what it did
not check goes to a continuation critic in the same round. Record the move as `todo move ID refined --evidence
refine_review.result=passed --evidence refine_review.rounds=N --evidence refine_review.lanes=scope,tests --note "round 1
PASS; risk: low; gui: no; design: not needed (no trade-off)"`
(refused without it; lanes: "Review lanes", T0250); with 2+ rounds the note also carries
`r2+: new N, narrow N, missed N, unapplied N` (`r2-classes`, T0558). The note names the rounds, every rejected finding and
`risk: high (<reasons>)` or `risk: low`, names the **gui answer** `gui: yes (...)` or `gui: no` as a `;`
part (is any part of the change a GUI, as "GUI work" below defines it; the refine critic checks the answer against
the files the todo touches; the tool refuses the move without it, check `refine-gui`, TD0635; both:
`refine-gui-mixed`, no override, TD0651), and ends with the **design verdict** (owner 2026-11-11):
`design: needed (<which point below holds>)` or `design: not needed (<why none holds>)`, by the no-design test below.
When not needed, the refining session sets `design=none` and moves the todo on to `designed` at once (that move's note
repeats the reason). **One round for a small design** (owner 2026-12-16, TD0776): an S todo with risk low whose verdict
is `design: needed` writes its design ("Written design") before the refine critic round, and one critic spawn named
`Refine and design critic <ID>` checks the todo and the design together; on its pass the todo moves to `refined` and
then to `designed` (its `design_review` evidence names the same rounds and lanes). A separate design round still runs
for size M or L, when that critic reports risk high or asks for one, and a bucket's owner design sign-off still comes
before `designed`.

**Refinement does not review the design** (TD1116): when the design gets its own critic round (size M or L, or risk
high, with verdict `design: needed`), the refine critics judge title, body, fields and acceptance only. A design doc or
mockup that already exists is not given to them to review; a brief names it only for step 4's one-deliverable check,
and a step 4 finding still blocks. Any other finding on it, its test plan included, is a note for the design step and
never blocks; findings on title, body, fields and acceptance block as before, and "missing test" or "unproven
acceptance item" mean the todo's acceptance, not the design's test plan. The design critics then review the design
once, in the design round. The mockup lanes ("GUI work") are not refine critics and do not change; design findings a
combined round (TD0776) already raised keep their severity.

### Review lanes

**Lanes scale with the refinement's verdict** (trial, owner 2026-11-10). An M or L todo, or one with
`risk: high`, gets two lanes in parallel in round 1 of every review (refinement, design and code review). In
refinement and design they are *code and scope* (every caller by grep, every cited anchor resolved in the current
tree) and *tests and edge cases* (a named test per acceptance item, failure paths, races); in code review it never
takes the core map's (lane map, `.ai/shared/rules/core.md`) one-lane tier, takes its no-panel tier only with
`no-panel: <reason>` in the reviewed move note (TD0503), and `risk: high` takes its high-risk panel. An S or XS
todo with `risk: low` gets one critic covering both critic lanes (still recorded `scope,tests`), and in code review the
core map's small-todo tier: one combined correctness+tests lane (record `correctness,tests`), a verifier only after a
blocking finding, unless that tier names a case that keeps the full set. **A todo that grows** to M/L or
`risk: high` after a combined round-1 critic (owner 2026-12-18) needs one more
spawn, id, `refine` and the other lane (`Refine critic TD0042 tests`), a full pass next to that round's verifier, its
findings join the ledger; the combined critic counts for the first lane; record `lanes=scope,tests`. Round
2+ is one verifier on the
round-1 model; move notes give rounds and lanes. `review.lanes` names every lane that reviewed the todo, round 1's
panel included even when an earlier session ran it: a later round adds its lanes, never replaces them (T0546). An agent's forward move into reviewed needs a `rounds: N` note part
(`review-rounds`). With 2+ rounds (`refine_review.rounds` into refined, `design_review.rounds` into designed, the
note's rounds into reviewed; `result: imported` blocks and design none are exempt) it also needs the part
`r2+: new N, narrow N, missed N, unapplied N` (`r2-classes`): new: a defect in the previous round's fix; narrow: the
fix missed a sibling of the finding; missed: present in material an earlier round checked; unapplied: a finding the
previous fix did not apply. Neither check can be overridden (TD1119). The code-review lane briefs are
`.ai/shared/rules/review-lanes.md`: run a lane as the installed `review-<lane>` agent, else a read-only agent
briefed with that section. **Acceptance must be meetable before done** (TD0457, owner 2026-11-26): in a
refinement the *code and scope* critic runs each command an acceptance item names (`--help` or dry) or greps its
refusal paths in the current tree; a command the tree refuses is blocking, as is an item whose evidence exists
only after the merge (reword it to be provable on the branch, or name a follow-up check).
**Closing a finding** (TD0785): an applied review finding is closed by its own reproduction: the command, request or
DOM measurement that failed and its passing re-run (a finding with none: the changed `file:line` and the grep or read
that shows the fix). That record is the finding's closure evidence: it goes in the finding ledger the round-2 verifier gets, which audits the closure evidence instead of a lane running again,
and the move note that ends the review (`reviewed`, or a move back) carries it. A rejected finding keeps its reason
("apply or reject"), a mockup major its withdrawal or owner decision ("GUI work"). A lane is re-dispatched only when
the fix changes that lane's subject, which today is only the mockup lanes' verdict on a new mockup version ("GUI
work"); "never a relaunch of the round-1 lanes" stands. **High-risk waves** (TD0785):
a risk-high code review runs correctness, scope, design and tests (plus visual for a GUI change) in round 1, and the adversarial lane once, as a full pass on the head after the round-1 rewrite
beside the verifier of the round-1 fixes, in round 2 of `rounds: N` (when round 1 needs no rewrite it runs at once,
in round 1); its findings count as first-pass findings (no `r2+` class), also on lines the round-1 rewrite changed;
they go through one rewrite and the next round's verifier checks them; `review.lanes` still names
every lane. **Target** (TD0785): T0419 (size M, risk high) is the baseline: 86 min implementation against
5 h 39 min of review and fixes, 28 dispatches, 19 findings, 3 rounds (6 lanes in round 1, 2 relaunched in round 2,
then a verifier). The goal for a todo of that shape is at most one round per lane and at most three fix dispatches;
a goal, not a round cap (core "No round limit" stands).
**Lane names**: `review.lanes` takes only names in the store's `review_lanes` (`todo/_config.yaml`; or `none`
alone), else `lane-names`; `todo config add-lane NAME` adds one (TD0507). The high-risk panel's adversarial
challenge is the lane `adversarial` (owner 2026-11-19; add it first if missing). **Recorded and checked** (TD0280,
TD0474): the critic lanes go in `refine_review.lanes` and `design_review.lanes`, only `scope` and `tests`, else
`critic-lanes`; no `--override` passes either. An agent's forward move into
`refined`, `designed` (design not none) or `reviewed` is refused when its lanes do not fit size and risk as above; a
justified exception reruns with `--override "<reason>"` after ID STATE, logged; one covers every failed check, its reason answering each; a move-note defect (`refine-risk`,
`refine-verdict`) is fixed in the note, never overridden (TD0630).
**Spawn check** (TD0437, owner 2026-11-21): the same moves also need, in the Claude or opencode transcripts of every
session that claimed the todo or runs the move, a spawned agent naming the todo id per claimed lane
(reviewed: the todo id or the Jira key its title opens with, TD0812; agent type
`review-<lane>` or the lane in its description; refined/designed: in round 1 named as Refinement says, or agent type
`review-<lane>`), else `spawn-review` / `spawn-refine` / `spawn-design`; an unreadable transcript
with a lane missing is `spawn-unverified`; both refuse. The phase word (`refin…`, `design…`) is read only from
agent type and description, never the prompt: a verifier counts only with it in its
description (`Refine verifier TD0042`). A `review-design` agent never counts as a
design critic (TD0598), nor an opencode spawn in state `error` (aborted, cancelled). For `reviewed`, a refine or
design critic (its description's first word or its agent type starts `refin…` or `design…`) covers no review lane,
whatever its agent type (TD1076); a change with no review panel records `review.lanes=none` with `no-panel: <reason>`.
`TODO_SPAWN_CHECK=off` (tests only) skips it, logged.
An external agent without spawn records may set `TODO_EXTERNAL_HARNESS=1` for its process: it skips only the
spawn-transcript check (logged `spawn-skipped`). Never for Claude or OpenCode sessions.

### No design

**`refined` → `designed` with `design: none`** (no design needed) right away when none of these holds:
- more than one plausible approach with a real trade-off;
- a new model, formula or derivation to work out;
- a change to a public API, persistence/schema or a cross-bucket interface;
- open owner questions;
- a GUI change (see GUI work); a todo refined `gui: yes` is refused `design: none` by the tool in every bucket (TD0635).

Never for `size: L`. Otherwise the todo goes to design.

### Written design

**A written design** is a Markdown file at `docs/design/<ID>-<slug>.md`, linked from the todo's `design` field
(`todo set <ID> design=…` or `--evidence design=…` on the move). Its headings, in order (template: DESIGN.md 18):
`# <ID> design: <title>`, `## Decisions in brief` (at most 2,000 characters, one line per owner decision and frozen
choice, each naming the section that explains it), `## Acceptance` (restated), `## Anchors` (repo-relative file and
symbol, never a line number), `## Decisions` (D1, D2, …), `## Test plan` (one named test per acceptance line),
`## Not changed`. **Commit the design file in the main checkout before you link it** (without git: on disk). The
design critics check `## Decisions in brief` (there, within 2,000 characters, in line with the doc) and resolve each
anchor against the current tree; a line-number or unresolved anchor is blocking. Design critics are named
likewise (`Design critic TD0042 scope`); the move records `--evidence design_review.result=passed --evidence
design_review.rounds=N --evidence design_review.lanes=scope,tests` (TD0639; with 2+ rounds the note's `r2+:`
part, T0558). An S todo with risk low runs its design
in its refine round ("Refinement", TD0776): one `Refine and design critic <ID>` spawn counts for both moves.

### GUI work

**The design is judged on the mockup, the finished GUI is only compared with it** (owner 2026-12-25, all repos: "as part
of refining/design visual and ux lanes should critically evaluate mockup. This mockup is then presented to owner. After
implementation ONLY if built stuff matches it is checked."). A GUI is what a person looks at or clicks: a web page and
its static files, an app window, a tray menu; not CLI output or generated reports. Order: mockup, both lanes pass, owner
OK, code, match check.
- **Mockup before code.** A GUI todo is never `design: none`: its written design holds a graphical design, a mockup
  the owner sees (an HTML page or PNG under `docs/design/<ID>-*`, or an annotated screenshot; a small fix may use a
  before/after screenshot), linked from the design doc. Design critics block a GUI design without one. The mockup
  shows the whole page (for a small fix with a screenshot: the part it changes, at one width) as the user gets it
  (header, navigation, the panels that stay), with realistic data, every state the change has (empty, loading, error,
  expanded) and, for a resizable GUI, a wide and a narrow width. Once both mockup lanes passed (next point), show it
  to the owner, get an OK in chat before the move to `designed`, and quote it in that move's `--note` (`owner OK
  mockup: ...`). Ask that OK once, in a question that names the id (`Do you approve the T0042 mockup?`): its answer is
  the sign-off; never add a second question that pastes the guard's sentence (owner 2026-12-07). No GUI code before
  that OK. Enforced with `design.owner_signoff: design` (the web-gui flow): the move into `designed` needs `--evidence
  design_review.signoff=owner`, the approval guard prints `Sign off T0042 "<title>" (state refined, branch none):
  designed`, and `design: [none]` is refused (TD0570, TD0571). The same gate holds in every bucket, whatever its flow,
  for a todo whose recorded gui answer is yes (TD0635, TD0731): an agent's move into `designed` is refused with `<ID>:
  cannot enter designed (GUI todo, recorded gui answer yes): owner sign-off required: ask the owner in chat, then move
  with --evidence design_review.signoff=owner`, and `design: [none]` is refused for it, signed or not. The recorded
  answer is the refined note's, else the latest forward `designed` move note's (`designed-gui`: a designed move with
  no refined gui answer names one, `gui: yes (...)` or `gui: no` as its own `;` part of the `--note`; a refined answer
  always wins). Only a new refinement from draft changes the refined answer (a `todo set --note` entry does not).
- **Both mockup lanes pass before the owner sees it.** In the refine or design step the lanes `review-visual` (style,
  typography, hierarchy, spacing, contrast, states, widths) and `review-ux` (the page's main question, task flow,
  density, use of space, wording, the whole page in context) run in parallel in PROPOSAL mode on renders of the
  mockup. Name each spawn `Mockup TD0042 visual` or `Mockup TD0042 ux`, without the words refine or design: the spawn
  check would take it for the critic of that step. Their brief gives the page's user and purpose, the owner's request,
  the mockup's version (first 12 characters of its sha256; the HTML is self-contained, and a mockup of several images
  lists each file's) and never narrows the lanes to the change: a fault shared with a sibling page or already on the
  old page counts. A PASS needs no open blocking or major finding and holds only for the version it names. A major
  closes by a changed mockup, by the lane withdrawing it, or by the owner's quoted decision, never by the author's
  rejection. The owner's decision on a fault from outside the change (a shared header) holds for later mockups until
  the todo that fixes it is done. Any edit after a PASS, also one the owner asks for, needs both lanes' verdict on the
  new version before the owner is asked again; from round 2 a lane checks its open findings and the changed parts.
  Only a finding that needs the owner's decision goes to the owner earlier, as a question in words, not as a mockup to
  approve. The approval question and the `designed` move note name the pass: `mockup <version>: visual PASS round N,
  ux PASS round N` as its own `;` part (the critic lanes stay scope and tests; no `ux` in `review_lanes`); without it
  the tool refuses the move into `designed` as `mockup-lanes` (TD1108). A GUI todo already `designed` or
  later, not yet merged, without both passes gets them, and the owner's OK on the version that passed, before its page
  code is written or
  merged.
- **Show the visual with the ask** (TD0722). Before the mockup OK or a sign-off on a finished GUI that differs, store
  each visual (png/jpg/gif/webp screenshot, mp4/webm recording, html mockup) with `todo attach ID PATH`. The one
  question that names the id (no second question) lists each on a line of its own holding only its absolute path in
  the todo's store (`<store>/todo/attachments/<ID>/<name>`) or a full URL: no quotes, markdown or other words on that
  line, before or after an approval sentence, never splitting it. The web page's questions view shows them inline
  (TD0721); Watchdog shows such lines as links with image previews (WD0273). In the Claude desktop app the file pane
  refuses a store path outside the session's folders: also open each visual with `mcp__ccd_view__show_pane` (pane
  `file`) from a copy inside them. A todo with a branch also pastes the branch diff stat into that question (Flow
  rules, TD0736).
- **After the build: does it match, nothing else.** Code review runs the `review-visual` lane in MATCH mode on
  screenshots or a recording of the finished GUI in the running app next to the design's approved mockup, at the same
  widths and states, recorded as `visual` in `review.lanes` (a store without it runs `todo config add-lane visual`
  first) and as `review.mockup=matches` or `=differs` in `--evidence` on the `reviewed` move (TD0716). Name it `Match
  TD0042 visual`, and name that run in the `reviewed` note: a mockup run does not count for it (the spawn check counts no spawn whose
  description starts `Mockup` for a review lane, TD1108). No design critique
  there and no `ux` lane: an idea for a better design is a new todo. The functional check in the running app (core
  "Tests stay quick") and the code lanes stay as they are. On `differs`, change the GUI until it matches, or ask the
  owner to accept the difference: the sign-off on the move `in-review` -> `reviewed`, as "Flow rules" says
  (`--evidence review.signoff=owner`). `matches` skips the implementation sign-off of an `owner_signoff: review` gate;
  `differs` or no record still requires it, and the implementer merges only after it, so "delivers to the end without
  waiting" and any standing merge approval stop there. A `text` gate and the `visual-lane` check stay.
  A bucket that owns GUI files sets `owner_signoff: review` (`todo flow set --bucket B review.owner_signoff=review`)
  so the CLI enforces it; a GUI todo in another bucket (a mixed bucket, a found fix) asks and records it the same way.
  In such a bucket the tool refuses an agent's move into `reviewed` as `visual-lane` while `review.lanes` lacks
  `visual`, also with `none` or the small-todo tier (TD0587; the lane needs the `review-visual` agent, CS0037).
  A bucket whose review flow also sets `gui_paths` (fnmatch globs; `todo flow set --bucket B review.gui_paths=a,b`;
  `*` crosses `/`) is checked against the diff: the refusal fires only when the branch diff against the done branch
  (to `review.head` and to the branch tip) touches a matching file, so a backend-only change needs no override; a diff
  that cannot be read refuses as before (TD0628), and the refusal says why `gui_paths` could not be applied (TD1147).
  A store without git reads no diff: there a `gui: no` recorded in the refined or designed note passes (TD1148).
  A bucket without `gui_paths` falls back to the recorded gui
  answer: a todo whose refined or designed note says `gui: no` needs no visual lane, while `gui: yes` or no answer is refused, and
  the refusal names `todo flow set --bucket B review.gui_paths=...`, which checks the diff instead (TD0646).
  A bucket whose sign-off covers text only (replies, comments to be posted) sets `owner_signoff: text` instead: the
  sign-off is enforced the same way, with no `visual-lane` check (TD0596).

### Reading a design doc

**Read a design doc by section** (TD0250). The refining session, critics, implementers and the subagents they brief
read a design doc's `## Decisions in brief` first, then only the section a question needs: list the headings with
`grep -n '^## ' <doc>` and read that heading's line range, or grep for the symbol or anchor. Never read a whole
design doc for one fact; DESIGN.md is read the same way. Only writing or reviewing that design reads the whole doc.
A brief that sends a subagent (worker, review lane or critic) to a design doc names by heading the sections it
needs and tells it to read only those line ranges, since a subagent does not
load this rule (T0226); a critic of that design is briefed to read it whole.

### Acceptance freeze

**Acceptance freezes when the todo lands in `designed`** (owner 2026-11-10; a move back to `refined` lifts it).
While `refined`, the design step or no-design check puts every question touching acceptance that only the owner can
answer (a product choice) to the owner, all together, writes the answers into `acceptance` (the design critics check
them), and moves only when none is open.
**A probe answers a wording question** (TD0574): while acceptance is open (`draft`, `refined`), a question about an
item's wording that a probe settles (a command run, a measurement, the code) is not put to the owner (unless the
owner set or approved that wording): apply the probe's answer to `acceptance` and record the probe and its result
in the next move note. Frozen acceptance (below; TD0457, "Who moves them") and a flow's owner sign-off ("Flow
rules") stay the owner's call.
**Changing frozen acceptance** (TD0553, owner 2026-11-28): the owner edits it in the web page or runs `todo set ID
--acceptance-file <path> --by human` in a real terminal (never piped `-`); after the owner's OK in chat, an agent
runs `todo set ID --acceptance-file <path> --evidence acceptance.owner=ok --note "owner OK: <the owner's words>"`
(logged for the daily review).
**An owner's numeric target** (TD0688, owner 2026-12-09) stated in chat for a todo goes into its acceptance at once,
in every state: `todo set` in draft and refined; from designed on the statement is the owner's OK, so the agent runs
the owner-OK form above with the owner's words in the note. The edit clears recorded acceptance evidence. `todo done
--apply` and `todo deliver` refuse an item with a number and `%` unless its evidence starts `target=met <value>%` or
`target=missed <value>%`; `missed` refuses with no override: reopen or file a follow-up.

### Done

Done is not a move target. `todo done --apply` deletes each `tested` todo whose work landed on the done branch (no
`--apply`: a dry run; DESIGN.md 4.3); `todo done <ID> --apply` closes only the listed todos,
all or nothing, so another session's tested todo stays (TD0274). Work in another repo: first `todo set ID
work_repo=<repo>`. With `announce: required` in the config, done keeps a todo without `announce` and an agent's move
into `tested` is refused as `announce` (set it before; TD0488); each deleted todo's announce (not `none`) becomes a
line of `todo/CHANGES.md` (TD0442). Reopen: States.
With git, a non-merge commit subject on the todo's branch names its id (`todo:`, `tasks:` and `docs:` subjects never
count, DESIGN.md 4.3); an agent's move into `in-review` checks it as `commit-names` (not for a `work_repo` todo;
TD0458). The todo's commits go on its own branch, never straight on the done branch: an agent's move into
`in-review` is refused as `own-branch` when the branch tip is already on the done branch, and into `reviewed` when
`review.head` is (a work repo too; a `branch` naming the done branch is exempt; TD0463, DESIGN.md 23). A todo whose
only work is the tool's own commits on the done branch in the main checkout (`todo bucket`, `todo flow set`, `todo
config set`) takes that exemption: `todo move ID in-progress branch=master`, no worktree, no `--override`; it closes
after an empty commit naming it there (`git commit --allow-empty -m "ID: <title>"`; owner 2026-11-30, T0354). A
config-only flow change may instead use the todo's worktree, where `todo flow set` commits as `ID: flow set ...`
(TD0641).
A bucket flow `test.done: mr-open` closes a tested todo on its open MR instead (Flow rules, TD0763).

## Who moves them
The tools enforce the field and step rules above; the roles below are convention.
- **Orchestrator** (the agent that dispatches work): creates todos, moves them (a later state walks the steps between,
  TD0566), and sets `branch` at dispatch.
- **Implementer** (the agent working on the todo: the orchestrator itself or a session it dispatched) **delivers it
  to the end** (owner 2026-11-10), without waiting for anyone: records the review lanes' and test verdicts as
  evidence, merges, pushes and closes the todo (Delivery, below; 2 to 4 small todos together: Batch delivery).
  **Acceptance evidence** (TD0456, TD0484): from `in-progress` to `tested`, `todo evidence ID N TEXT`
  records what proves acceptance item N (a test and its result, a command and its output); `todo deliver` and `todo
  done --apply` refuse a size M or L todo with an item lacking it (`--override "<reason>"` passes, logged), and a
  todo of any size whose item with a number and `%` lacks `target=met|missed <value>%` (TD0688). Moves into
  `reviewed`..`tested` print a `hint:` line naming items without it or without target evidence (TD0627, TD0688); a backward move keeps it, an acceptance change drops it (owner 2026-12-08).
  Its todo writes go to the main checkout (`--repo <main checkout>`), never to a worktree copy. Its worktree goes at
  `<main checkout>/.worktrees/<id>`, never a sibling folder (owner 2026-11-11).
  Never filter a `todo set`/`todo move` call's output or chain a set to its move with `;` (a refusal goes unseen):
  use `&&` or set the field in the move.
  Before it changes course on a design point it quotes the design section or dated owner decision that settles it,
  else asks the owner; leftover code of a retired part is no decision to revive it.
  It and its lane and subagent briefs read the design's `## Decisions in brief` and only the sections it names.
  **It delegates parts of the build** (owner 2026-12-26): a size M or L todo with two or more independent parts of
  one deliverable (code areas, its docs, gate scripts, ...) stays one todo with one refine and one review, since a
  split repeats both; Refinement's split of several tools or deliverables and the size L split still apply. Before
  the first edit the implementer lists the parts, each with its files, acceptance items and named tests, and starts
  a subagent per part, together and in the background; each brief holds its part and the shared context it needs.
  No two parts write the same file; parts that must compile together, or need another's output (goldens), go to one
  subagent or run in turn. Briefs forbid commit, stash, checkout, restore, reset and tree-wide format or generate.
  The implementer works on while they run, reads each finished diff, commits it by its paths (never `git add -A`),
  runs the named tests once all parts are in, and does review and delivery once over the whole. Message a running
  subagent only to change its part: a message can cancel the write in progress.

  Neither changes `acceptance` from `designed` on nor writes as human.
- **Review lanes, critics and the subagents an implementer spawns never write todos.** They supply verdicts, and
  the implementer records them.
- **Owner** (human): may change frozen acceptance, jump states, and mark a todo done from the web page.

### Delivery
From the review on, the implementer takes the todo to done.
- **Review and test moves.** The core map's no-panel tier (docs-only, isolated test-only, one-line config) is recorded
  `review.lanes=none`; size M/L or `risk: high` also needs `no-panel: <reason>` in the reviewed move note (TD0503),
  else `review-lanes`. Each phase is a persisted state (TD0145; a later state is fine once its work is done,
  TD0566): `in-review` when the lanes start, `reviewed` when they pass, `in-testing`/`tested` likewise for the
  tests; moves stay in the main checkout's working tree, no commit (TD0338). A review fix stays in `in-review`
  (re-reviewed on the new head); a test fix moves back to `in-review`; with no new commit (a missing e2e kind)
  `in-testing` -> `reviewed` (and `tested` -> `reviewed`, TD1211) is allowed while the branch head is `review.head`
  (owner 2026-12-08); a big change (new
  approach, changed design, a large diff) moves back to `in-progress` with the reason in the move note.
- **Merge and close.** The tests behind the move into `tested` run on the branch rebased onto current master, never
  on a head that lacks master's commits touching the change (CS0248); rebase before the review, since a later rebase
  keeps `review.head` only when it leaves the branch's own patch unchanged. The implementer merges the branch to
  master with `--no-ff` at once (standing approval). When master gained commits after that test run that touch
  the changed files, their callers or their tests (owner 2026-11-24: other commits, such as `todo:` ones, need no
  rerun), a hand merge reruns the affected tests on the merge commit before the push and fixes a failure before
  pushing; `todo deliver` from `tested` runs no test unless master gained, since `test.head`, a commit changing a file
  directly in a folder where the branch changed one (TD1176): then it moves back to `reviewed` and reruns the recorded
  `test.command` (TD1211); with none recorded, one the `--test` checks refuse, or a branch head other than
  `review.head`, it refuses and says why: `todo move ID reviewed`, then `todo deliver ID --test CMD`, or merge by hand. It does not check callers or tests in other folders: such commits
  still mean a hand merge with the rerun. `todo deliver --test` rebases and then tests; each time a commit in the
  branch's folders lands on master during a passing run or before the merge, it rebases and reruns its tests, with no
  limit (TD1211, owner 2027-01-02); a per-repo delivery lock makes a second delivery wait until the first has pushed; for commits touching callers or tests elsewhere, run the affected
  tests on master once it ends and fix a failure at once. The implementer then pushes (when there is a
  remote; owner 2026-12-23: an Opus or Fable session without asking in every repo, any other asks the owner first, so before a
  `todo deliver`; asked on every model: a force push, a first push that creates or publishes a repo, a push of work
  whose review or tests did not pass), sets the changelog line before the move into `tested` (`todo set ID
  announce="<what changed for users>"`, at most 200 characters, prefixed `contract: ` when a command, option, field,
  rule or file format other projects use changes; `announce=none` if internal-only, except a todo that ships a report, whose announce names it ("Reports"); required under `announce: required`, see Done), runs `todo done
  <ID> --apply`, then removes its branch; `todo deliver ID` does all of these from `tested` (from `reviewed` with
  `--test CMD`). Done and deliver remove the todo's worktree, scratch and temp folders by force; done keeps a todo
  while one survives (TD0981): don't delete them by hand.
  **Docs-only work** in the core map's no-panel tier needs no lanes, and no test run unless a test
  reads the doc: once the author's check passed it is committed, merged and pushed under the same push rule, after any owner sign-off its
  bucket asks for; test-only and config changes still run their affected tests.
  **Under `done: mr-open`** (Flow rules) there is no merge to master, so never `todo deliver` (it merges): once review and tests passed, an Opus or Fable
  session pushes the branch and opens the MR, title and description included, without asking; any other asks the owner
  before the push. Asked on every model: merging the MR, a comment or reply on it, and the pushes named above (owner
  2026-12-28).
  **Merge right after the sign-off** (the move into `reviewed` and its tests): a reviewed branch left waiting is
  rebased when another lands first.
  Serialise todos whose branches touch the same core files: an agent's move into `in-review` or `reviewed` warns
  per other open todo branch that edits one of its files, never refuses (TD0681).
- **`todo deliver`.** **`--test` CMD names the tests (functions, classes or methods)** (owner 2026-12-02, TD0625): `go -C <module dir>
  test -run <names>`, in a Python repo `python -X utf8 -m unittest tests.test_x.Class[.test_y]`, never a whole module,
  except a full suite the owner signed off (asked first; TD0429, CS0189); it holds the changed code's own tests and its
  callers' (core rule "Tests stay quick"; a repo with both Go and Python: its "Exception, Go"). A
  rerun after a flake names only the failed test(s) if the failed run ended (no timeout or crash) on the head being
  delivered. `todo deliver` runs detached by default, taking over the
  session's claim as a testing marker: start it, skip `todo work clear`, end the turn (`--wait`: foreground). A
  failed run leaves a `failed` marker (and an owner_question when a step failed): the next session reads the run log
  it names, assigns (dropping the marker; owner 2026-12-08) and fixes. **Worktree held on Windows** (DESIGN.md 4.3): the step fails while the worktree's folder is still there: close what holds it, clear
  `owner_question` and the marker, rerun.
  A merge, checkout or editor save that rewrites this hard-linked rule file breaks its link: run the fix
  `todo check` prints and re-check the link right before reporting. `todo deliver`'s links step fails only on a
  forked `.ai/shared` copy the todo's merge changed; a fork outside its diff is a warning line in the run's output
  and the run goes on (TD1189): report it to the owner, never run `link.py fix --adopt` or `--discard` for it alone.
  A frozen acceptance item that cannot be met as written (a command the tree refuses, evidence only
  once merged) is the owner's call (TD0457, owner 2026-11-26): set `owner_question` and ask before `todo deliver`,
  also on a to-the-end run; never reword, drop or bypass it alone. Right before `todo deliver` run each command
  an acceptance item names dry or with `--help` (neither: grep its refusal paths).
- **Without git** (no branch, merge or push): attach the review verdict and the test output (`todo attach ID
  FILE`), record `review.head=none review.proof=<name>` and `test.head=none test.proof=<name>`, and after `tested`
  run `todo done <ID> --apply`; so does a git-store todo with own work_repo: none.
- **Owner input.** When a review or test needs the owner's input, set `owner_question=<one line>`, ask in chat,
  keep working on what does not depend on it; once answered, clear it (`owner_question=`) and record the answer in
  the next move note. Answer options go at its end as `Ship it? [options: Yes | Not yet]` (`\|`, `\]`, `\[`, `\\`
  inside a label): the watchdog card shows one button each (DESIGN.md 19).
  A question asked in chat or with AskUserQuestion that refers to a file, image, page or URL gives each on a line of
  its own, one absolute path or full URL and nothing else on the line, never inside a sentence; a one-line
  `owner_question` names a todo attachment by its file name only and keeps its `[options: ...]` ending (TD0722).
  A sign-off (Flow rules) is the exception: ask in chat without setting it, clearing one already set first (a
  set after the OK is stale: TD0421, TD0666, TD0680).
  **No answer in time** (TD0574; a held AskUserQuestion, a sign-off): never poll; do the rest, then start
  the wait the hold text names (`approvals wait <id> --background`, Bash `run_in_background`; WD0320: up to 24 h, headless
  50 min) and end the turn: the answer wakes the session. No handover and no new session while it waits. Only when the
  wait's own end text says to park, or it cannot run: park, `todo handover new`, `## Left, in order` carrying the
  question and a sign-off's exact guard sentence.
  With the watchdog installed, `todo set`/`move` and a failed `todo deliver` step also send it there as a
  needs-user item (DESIGN.md 19), removed once cleared or changed; the next `todo` command records the owner's answer.
  A todo waiting on something outside the repo gets `external_blocker=<one line>` (DESIGN.md 21) in one of four forms:
  `mr <url>: <text>`, `jira <KEY> <WORD>: <text>`, `after <date>: <text>` or `other: <text>` (no hook lifts `other:`);
  `todo set` refuses any other note, and a wait for an MR is always `mr <url>: <text>`. Lift it
  once resolved (`external_blocker=`), naming who did. The web server (`serve.ps1`) and `todo lift-due` lift
  `after YYYY-MM-DD: <note>` (or `+3d`) on that day, `mr <url>: <note>` once EGW reports it merged; a tested todo is closed once its MR merges
  (a `test.head: none` work_repo todo only on its own MR: source branch its branch, target the work repo's
  done branch, project its remote's path), else it stays tested with `lifted, not closed`. A wait for another repo's todo is a
  foreign id in `blockers`, not an external_blocker.
  EGW client, lift-due output, `GET /api/fate`: docs/agent-reference.md "EGW client and lift-due".

### Batch delivery
One session delivers 2 to 4 related todos together (T0251) when they share one store and bucket, each is size S
or smaller and risk low, and the combined diff stays under 150 changed lines. The author checks these (the page's
Deliver N checks only state, size, owner_question).
**Batching is the default for ready todos that qualify** (owner 2026-11-28, T0335; kept by CS0066: size-matched S
todos, n=51 batched against 90 single, w6 median 0.4M against 0.6M;
`C:/dev/_tools/session-reviews/investigations/2026-12-26-CS0066-batch-trial.md`). Steps:
- `todo assign ID --to-end` for each. Refine the drafts together: one small-todo-tier critic over all, its spawn
  description naming every id. Design none.
- One branch `agent/<first id, lower case>-batch`: the first todo takes `todo assign ID --worktree BRANCH`, each
  other `todo set ID branch=BRANCH` (never `--worktree`: one branch, one worktree).
- Each commit subject names every id it covers. One review over the combined diff: one spawn whose description
  names every id and the lanes.
- Each todo moves through `reviewed`, `in-testing` and `tested` on the same final tip, the author testing each
  there (`done` checks only that the tip is on master).
- One `--no-ff` merge to master and push (who pushes unasked: "Merge and close"), then one `todo done <ID> <ID> ... --apply` naming the batch's todos
  (each with its own entry; it removes the worktree), then `git branch -d BRANCH`.
  Never `todo deliver`: it removes the branch after the first todo.
- A todo found risk high or bigger than S leaves the batch: `todo work clear ID`, deliver the rest, report it.

## Flow rules
`todo assign ID` and `todo show ID` print the project's flow for the todo's bucket (`flow (<bucket|default>,
<phase>):`; DESIGN.md 2.3). Read it at assign and follow it in each phase: `tests` is the kind of test run that
satisfies the test phase (enforced at the move into `tested`; `none`: record `none` in `test.command`/`line`),
`done: mr-open` (test phase; TD0763, DESIGN.md 4.3) makes `todo done` close a tested todo with a branch once its
merge request is open: record `test.mr=<MR URL>` (`--evidence` on the move into `tested`, or `todo set ID
test.mr=<url>` after it); done asks EGW and deletes the todo when the MR is opened or merged and the branch tip still
equals `test.head` (a `test.head` already on the done branch closes as today, no EGW query); a missing or non-MR
`test.mr`, a moved branch, another MR state or EGW down keeps it, with the reason. A bucket's `test` entry replaces
the default's whole, so set it with the bucket's `tests`: `todo flow set --bucket B test.tests=scripted
test.done=mr-open`,
`owner_signoff: review` (or `owner_signoff: text`, the text-only form, TD0596) means the owner looks at the output
before the review passes (ask the owner): the move `in-review` -> `reviewed` by an agent is refused (`owner sign-off
required: ask the owner in chat, then move with --evidence review.signoff=owner`; enforced, TD0172). Ask the owner in
chat, then run the move with `--evidence review.signoff=owner` and the OK quoted in `--note` (the owner's own path stays
`--by human`). The approval guard denies that call first and prints the sentence `Sign off T0042 "<title>" (state
in-review, branch <branch|none>): reviewed`. Any chat message, next-step box ask or AskUserQuestion question that
names T0042 asks it (TD0643, owner 2026-12-06; TD0489), and an OK or "signed off" approves it: ask once, e.g. the
owner-look question itself; in an AskUserQuestion with several questions, when some questions naming the id ask for the
sign-off (they hold the sentence or say sign off), only their answers must approve, otherwise the answer to each
question naming the id must; no answer may refuse (TD0637, TD0730). Then rerun the call unchanged
(TD0396; plain form only, which may carry `--override "<reason>"`, TD0449). **The sign-off question shows the
code** (TD0736, owner 2026-12-12): for a todo with a branch it holds the branch's `git diff --stat` and the full-diff
command, both printed by the CLI's sign-off refusal (`todo move` without the signoff evidence), since the desktop
app's View changes card shows only uncommitted files in the session's folder, not the todo branch. The OK goes stale only on the last change
of the sentence after it (TD0666 in a git store, TD0680 without git): a backward move, a title or branch change, or (git)
a removal; forward moves, evidence, notes, attachments and other writes keep it. The sign-off move clears
owner_question itself (TD0421: do not clear it or re-claim before asking). Where the guard cannot read that (no or
unreadable history; without git also a log line older than TD0680, or a log tail that starts after the OK) the OK must
be later than the todo's last write: a git store uses the todo file's mtime inside the `updated.at` minute (TD0643), a
store without git the todo's latest `_log.jsonl second + 1 s` in that minute (TD0481). A Watchdog answer to a question
naming the id (its `todo-answers` copy) counts in any session, so a continuation moves without asking again, under the
same floor (TD0544, TD0666, TD0680). In opencode (no transcript
reaches the guard) the sign-off move, a removal or a split opens opencode's permission prompt with the sentence instead:
the owner approves there, not in chat (TD0604, TD0786). `owner_signoff: design` (`design` phase) gates the move `refined` -> `designed` the same
way with `--evidence design_review.signoff=owner` and the sentence `Sign off T0042 "<title>" (state refined, branch
none): designed`; `design: [none]` is refused under that flow (TD0570, TD0571). A todo's `also` buckets add their
own flow entries' sign-off gates to both steps (never the default's; TD0811): the refusal names it `(flow <bucket>
override, also bucket)`; assign/show flow blocks stay the primary bucket's only. Paraphrase the
OK in `--note` with no `$`, backticks, `%x%`, word starting `#` or doubled quotes (the guard denies those). The `note`
of the flow entry is the project's own instruction.
**Change a flow only with `todo flow set [--bucket B] PHASE.FIELD=VALUE ...`** (TD0314, DESIGN.md 2.3): it sets the
project's default flow, or bucket B's with `--bucket`, in one `todo: flow set` commit (an empty value clears the
field); the ToDo-file guard denies a hand edit of `todo/_config.yaml`. The store's default work repo is set the same
way with `todo config set work_repo=<repo|none>` (empty removes it; git or not; TD0488, DESIGN.md 2.3).
The optional config key `web.name` (TD0715) is set by no todo command: the owner adds it by hand, an agent never
does. A non-blank single line of at most 40 characters, it is the project's display label on the web page (without
it the page shows the folder path); URLs, filters, the API and `--repo` keep the folder path.
A session in the work repo runs the whole flow on its store with `--repo <store>`, under opencode too: the access
guard links the work repo to its store (reads and todo CLI calls pass, hand writes are refused; model-autofixer
MA0057, TD0469). A further work-repo store needs its own `linkedRoots` entry there.

## Removing a todo
A todo that should not exist (empty umbrella, duplicate, superseded) is removed with `todo remove ID --reason "..."`
(DESIGN.md 4.7). From `in-progress` to `in-testing` the approval hook denies the call and prints a sentence
`Remove T0042 "<title>" (…): <reason>`: paste it as is in a chat message (or hold it whole in an AskUserQuestion
question or the next-step box; a split sentence the same; in an AskUserQuestion with several questions the answer to
each question holding the sentence must approve and no answer may refuse; TD0588, TD0637, owner 2026-12-05), wait for
the user's OK, then repeat the same call (approval in a subagent does not count). Use the plain command form only (no
`bash -c`, `$(…)`, variables, no word starting with `#`). `git revert` of the removal commit brings a todo back.
A help call passes the guard (TD0476): `todo remove`, `todo split` or the sign-off move with
an exact `--help` or `-h`, in a plain command with no `--`, prints the help instead of being refused.

## Splitting a todo
- A todo too big for one atomic change is split (DESIGN.md 4.8), every part with its size, the other fields carried:
  `todo split ID --reason "..." [--blocks 1,2] --title T --size S [--acceptance A]... --title T2 --size S2 ...`.
  A part of size S or smaller is refused unless the original is itself S or smaller (no size counts as bigger), by the
  tool and by the approval hook (owner 2026-12-19, TD0892).
  The original stays as the parent of its parts (TD0743): its acceptance becomes one item naming them, its body gets
  one line with the reason (the reason may not contain `Split into `), an original in `in-progress` goes back to
  `designed`, and it closes with its last part through `todo done`. A split with a `--to-repo` part keeps it too; the part written in R carries `parent: ID` unless both repos share an id prefix.
  Its home commit may then keep a single local part: it names the foreign parts in `Split-Foreign-Repo: <R>` and one
  `Split-Foreign: <Rid>` trailer each, which the kept-parent split hooks accept (TD0752; `todo split` writes them).
- Text holding both quote kinds: `--parts-file PATH --parts-sha256 HEX` in place of the part options (DESIGN.md 4.8,
  TD0616; mixed with one, refused), a UTF-8 JSON list of part objects (keys as the part options) pinned by its
  sha256 (a missing or wrong pin is refused with the real one; after a `cd` give PATH absolute), so the approval
  sentence carries each item verbatim.
- A split that creates no part of size S or smaller and keeps the frozen acceptance verbatim in this repo (and, below,
  no part `gui: no` under a parent's yes) needs no OK, from `in-progress` too for a todo bigger than S (owner
  2026-12-23, TD1088). From `designed` a split that rewords, cuts, adds or drops an acceptance item, a split from
  `in-progress` of a todo of size S or smaller, and in every state a split with a part for another project (`--to-repo
  R --bucket B`) need the user's OK on the `Split …` sentence the approval hook prints, as for a removal.
- A part's gui answer: `--gui yes|no` after its `--title` (file key `gui`) writes `split from <ID>; gui: <answer>` into
  that part's history and is read as the part's answer (DESIGN.md 4.8, TD0732); a part without it keeps the parent's.
  A part `gui: no` of a parent whose recorded answer is yes needs the user's OK on the sentence, which names it
  (`gui #k no`); other answers are shown there and need none of their own. Never write a note starting `split from `
  by `move --note` or `set --note`: they are refused, and the staged check refuses one added to an existing todo.

## Grooming
Grooming re-orders and merges the open todos of one repo, on the owner's request (owner 2026-11-20). It changes
fields, bodies and blockers and removes merged or obsolete todos through the CLI; it never moves a state. The rules
are the same in every repo; the priority levels come from that repo's `todo/_config.yaml`, and their meanings from
the repo's own priority text where it has one (rule 4).
1. Read every open todo (front-matter and body) and `todo/.working.json`. A todo a live session holds is not changed,
   even where rule 4 would move it; the plan names it. Check each premise against the current code, config and data
   (one bounded command each): a todo other work already did or made moot is removed with
   `--reason "obsolete: <evidence>"`; a blocker that is done is dropped (`todo unblock`); a stale path or name in a
   draft's acceptance is corrected; a todo whose acceptance looks met is named for its own flow to close.
2. Merge todos that change the same function or module and its tests, or fix the same proven root cause, when all
   are `draft`, none is held, the owner did not split them on purpose (a dated owner note), and the result is still
   one atomic change of size M or less. The survivor is the lowest id: it takes every acceptance item (deduplicated),
   each other body under a `Merged from <ID> (grooming <date>):` line, the combined size and the union of blockers;
   its priority is then set by rule 4. The others are removed with `--reason "merged into <survivor>"`.
3. Do not merge a size-S todo with checkable acceptance into a bigger one or one without acceptance, nor a todo with a
   proven cause into one whose cause is only suspected: order them with `todo block`, the quick or proven one first.
   Same area but separate code: leave both; block only when one builds on the other.
4. Priority: the levels of the repo's `priorities`; a repo without `P!` has no owner pin, one without `P4` puts a
   placeholder at its lowest level. `P!` only by the owner (at most 5). `P0`: master is broken now (a failing test, an
   unusable command). `P1`: a flaky test on master, lost edits or wrongly closed todos, a blocker of P1 work, or an
   owner request. `P2`: a defect with a workaround, or a measured cost. `P3`: rare, cosmetic, or an unproven premise.
   `P4`: a placeholder with nothing to act on. A blocked todo does not rank above its open blockers: lower it or raise
   the blocker. A priority the owner set (dated note) stays unless the owner agrees.
   **A store's own priority meanings** (2026-12-01, CS0039): a store whose owner wrote its own meanings keeps them in
   a heading or bold lead starting "Priorities" in its `AGENTS.md`, `CLAUDE.md` or `docs/INDEX.md`, the only files
   searched; grooming finds them with `grep -n -i -s -E '^ *(- +)?(#+ +|\*\*)priorit' AGENTS.md CLAUDE.md
   docs/INDEX.md`, run in the store's root (no output: no such text; the exit code is not the signal). The text is
   each hit line through the end of its block (the next heading or blank line; a heading hit first skips the blank
   lines right after it); a hit that defines no level meanings (e.g. a "Priority order" heading) is ignored. The
   store's meanings replace the P0-P4 meanings above for the levels they define; a level they do not define keeps
   the meaning above, and the levels stay those of the config's `priorities` (a meaning for a level absent there is
   ignored and named in the plan). Two texts that disagree on a level are named in the plan and asked as a rule-6
   owner question. `P!` only by the owner, a blocked todo not above its blockers, owner-dated priorities and rule 8
   still apply; rule 8 lowers a fix one level from the level the store's meanings give it.
5. Inside one priority, `order` (`todo set ID order=N`; absent sorts last) puts an open blocker before what it
   blocks. A todo whose files another bucket owns moves to that bucket.
6. The plan lists every todo that waits on an owner answer (a question in its body or `owner_question`) with the
   question; they are asked together with the plan, and each answer goes into the todo body as a dated owner note.
   Grooming does not set `owner_question` (it stops forward moves). It also lists the stalled ones from
   `todo list --idle` (refined and designed todos no session works on, with no owner_question, external_blocker or
   live blocker holding their next move; longest idle first; TD0241), each to dispatch or ask about.
7. Have a critic try to break the plan first (core rule "Never present an unreviewed outcome"). Then apply every
   line it supports at once (each merge, removal, block, order and bucket change), except priority changes (rule 8's
   lowering aside), and
   `todo commit` (owner 2026-11-24). Field, block and unblock changes go in bulk calls (`todo set --many -`,
   `todo block --many -`, `todo unblock --many -`; TD0487): one call, one claim pass and one commit each, instead of
   assign, set and work clear per todo. Priorities are the one thing asked: show the owner the todos grouped by kind
   (feature, bug, perf, tests, docs, tooling, investigation) with each proposed priority and its reason, apply what
   they answer with the `order` changes it implies (rule 5) and a dated owner note for the kind ranking, then
   `todo commit`. The skill `groom` runs this.
8. **Payback gate on tooling todos** (owner 2026-11-30, T0356; each open todo whose work is in the scope of core
   rule "Payback gate for tooling fixes", judged per todo, so a mixed store too). Classes: a *fix* changes tooling to
   cut waste or remove a defect; not a fix are a *repair* (something blocks or breaks work now: a failing test, an
   unusable command, lost edits), a *feature*, a *measurement* (its deliverable is a number or a finding) and a *rule or
   doc change*; a todo that mixes them takes the class of what its acceptance ships. *Measured* is a per-day figure,
   weighted tokens or minutes (the checkpoint's `waste.txt` class row, `fix-history.txt`, the daily review's counts, or
   the todo's own); a per-session or per-1000-calls figure counts only with its conversion to per day shown. Three
   checks, in this order:
   - **Follow-ups**: a fix whose body names an earlier todo's non-blocking review notes or test gaps as its source
     and that fails the gate is removed with `--reason "fails payback gate: <why>"` ("Found work"); from
     `in-progress` to `in-testing` it is only named. A pooled `Follow-ups: <bucket>` draft ("Found work") is
     judged per item: a failing item is cut from its body with that reason in the note, the draft stays.
   - **Fixes**: each other fix gets a body line `Payback gate (grooming <date>): <waste per day, source>; <verdict>`
     (the core rule's sum; an unstated effect gives the break-even effect), or `Payback gate (grooming <date>): not
     measured`. A fix not measured is lowered one priority level and set by `order` after the measured fixes of its
     new level, applied with the rule-7 bulk call without asking the owner (owner 2026-11-30); its level keeps a held
     todo, a `P!` or owner-dated priority, a todo at P3 or P4 (in a store without P4: at its lowest level) and a
     todo from `in-progress` on (marker only for these), and a blocker is lowered only as far as the highest open
     todo it blocks (rule 4).
   - **Measurements**: each gets `Payback gate (grooming <date>): measured by <command>` (run in the pass) or
     `... missing: <what>` (date-bound: `missing: data until <date>`); one whose number the command already prints
     is removed with `--reason "answered by: <command>"`.
   The report gives the count of each and the ids lowered and removed.

## Test runs
A worker brief allows no measurement run outside a perf todo and no full-suite run without the owner's sign-off,
which it quotes, whatever the acceptance says: only the affected tests (core rule "Tests stay quick"); stress runs:
an opt-in script. A `tested` record without a run says so in `command` and `line`
(e.g. `none` / `no code changed`).
Run a signed-off full suite or any run over a few minutes as `todo run <ID> -- <command>` (DESIGN.md 19).
`todo show ID` ends with a `held:` block of calls waiting for the owner: work on, name them in the closing report.
The `test` block records a scripted run (`command`, `line`), an end-to-end run (`test.kind=e2e`, an agent or a person
driving the app: `runner`, `steps`, `line`, no `command`) or a manual check (`test.kind=note`: `steps`, `line`).
UI work reaches `tested` only on a run in the running app (`test.kind=e2e`;
`runner`, `steps`: who checked what); if the app could not run, it stays: set `owner_question` naming the open check
and ask the owner.

## Found work
A small finding is fixed in the todo's own branch, never a new todo (core rule "Small findings are fixed along the
way", owner 2026-11-21): the worker fixes it with its test, and names it under "Fixed along the way" in the commit
and closing report. The frozen acceptance stays as it is; the fix rides along and the review lanes cover it.
A small finding that needs one or two owner answers is still fixed there: ask, keep working, fix it once answered.
A defect in a tool, guard, checker or prompt of another repo goes to that tool's store and bucket from the intake map `C:/dev/shared/todo/docs/intake-map.md` (`todo new --repo <store>`; T0447).
Only bigger found work (or one that sits in files another session is editing) goes into the closing report: title,
why, proposed acceptance. **So does every critic and review note left open, none dropped** (owner 2026-11-25,
T0277; one exception at the end of this section): a refinement, design, code-review lane or verifier note neither fixed
nor rejected with a reason in a move note (a small one is fixed in the branch as above, so only a deferred one is left).
Each phase's move note (`refined`, `designed`, `reviewed`; a test-phase note in the closing report) names that round's
notes still open; at delivery the implementer gathers every one from the todo's move notes and lists each in the closing
report. The orchestrator (the implementer, when it runs the todo alone) puts the lot from that report, also when it
holds only notes, into the follow-up draft of the todo's bucket, one item per listed note and finding, no more and no
fewer (TD0574: one pooled draft, not a todo per delivery). That draft is the `draft` titled `Follow-ups: <bucket>`
(`todo list --state draft`; several: the oldest): when one exists and `todo assign` on it is not refused (no other
session holds it), add the items to its body (`todo set ID --body-file`: its current body plus the new items under a
line naming the source todo) and release it with `todo work clear ID`; otherwise create a new draft with that
title. Older follow-up drafts stay as they are. Such scope never widens the todo's frozen acceptance.
**Except a note that fails the payback gate on a tooling todo** (owner 2026-11-30, T0356): on a todo in the scope of
core rule "Payback gate for tooling fixes", a non-blocking review note or test gap whose fix fails that gate (no
measured waste per day that repays it, no measured time loss) is written in that phase's move note as `dropped:
fails payback gate (<why>)` and is not listed for the follow-up todo; one that passes is listed with its waste.

## Reports
A **report** is a measurement, investigation or analysis write-up whose deliverable is a number or a finding.
Defect notes (`.ai/findings`) and design docs are not reports (owner 2026-12-28, CS0231), nor is generated output
that code writes to fixed paths.
- **Where**: `docs/reports/` of the todo's effective work repo (its `work_repo`, else the store config's default,
  else the store's own repo); no other folder name (owner 2026-12-28). A new report is `<ID>-<slug>.md`, its script
  and data files beside it under the same `<ID>-` prefix; a report written before this rule without a todo id keeps
  its file name when moved.
- **What it holds**: the question, the verdict before the method, the method with the command that reproduces it,
  the data, and the date.
- **Link**: the todo's `announce` names the report by its path relative to `C:/dev` (e.g.
  `shared/claude-shared/docs/reports/CS0063-big-read-excess.md`), so its `todo/CHANGES.md` line points at it, even
  when the work is otherwise internal (Delivery).
- **Cross-project and session-review investigation write-ups**, daily follow-ups included, go to
  `C:/dev/shared/claude-shared/docs/reports` (CS0233); one without a todo id takes a dated name (daily follow-ups:
  `<date>-daily-followups.md`). Existing files in `C:/dev/_tools/session-reviews/investigations` stay where they are
  and will be indexed. Generated daily, session and weekly reports stay in `C:/dev/_tools/session-reviews`.
- **Before an investigation**, grep the report index `C:/dev/shared/claude-shared/docs/reports/INDEX.md` (CS0243)
  for the question when that file exists.

## Handovers
Handovers live in `handovers/` at the root of the store's main checkout (the repo root, not the `todo` folder); for the
dev root store (todo files in `C:/dev/todo`) that is `C:/dev/handovers`. A note is `handovers/<descr>_<YYYY-MM-DD>.md`.
Create one with `todo handover new <descr>`; every run of whitespace in DESCR becomes one `-`, then leading and
trailing `-` are stripped; a slug that is empty, starts with a dot or is longer than 80 characters is refused
(exit 1) and nothing is written; the slug names the file, the commit, the rider and the heading (TD0529, TD0576).
The body is prose. `--todo ID` (repeatable) names the todos it is about and releases
the writing session's claims on them. The skeleton holds the front-matter (`date`, `author`, `todos`: every todo id
the note talks about, `branches`, `sessions`), the title `# Handover: …` and exactly these headings in order (an
empty one says `none`; the skeleton writes it under all but `## Open sessions and agents`): `## Done`,
`## Left, in order`, `## Open sessions and agents`, `## Next briefs`, `## Key files`. `## Open sessions and agents`
lists each stopped or in-flight session and agent with its id and its output path, or the sha of the commit holding
its diff, in a `--body-file` note too; `none` only when none is stopped or in flight (the skeleton asks for this,
TD0321). A line under Done or Left, in order that starts with a todo id must name a live or done todo. `todo done`
prunes a note once every todo it names is done (DESIGN.md 7).

## Command reference
`todo <cmd> --help` prints the options and examples of every command (also `unblock attach fold bucket flow show
deliver stats audit priority`); one or more examples each. Another repo: `todo <cmd> ID --repo
C:/abs/repo`; a relative `cd` is refused (an absolute `cd C:/abs/repo &&` at the start is accepted).

```
todo new --title "Parser keeps CRLF" --bucket core --priority P2 --size S --acceptance "parse() keeps CRLF" --acceptance "Test: TestParseCRLF"
todo new --title "README names CRLF" --bucket core --also docs --priority P3 --size S --acceptance "README says parse() keeps CRLF"
```
```
todo set T0042 priority=P2 bucket=core size=S
todo set T0042 acceptance="parse() keeps CRLF" acceptance="Test: TestParseCRLF"
todo set T0042 --body-file - <<'EOF'
First line of the body.
Any number of lines, read from stdin.
EOF
todo set T0042 --acceptance-file - <<'EOF'
parse() keeps CRLF (one acceptance item per paragraph; new takes the flag too)

Test: TestParseCRLF
EOF
todo set T0042,T0043 bucket=docs
todo set --many - <<'EOF'
T0042 order=1
T0043 order=2
EOF
```
```
todo move T0042 tested --evidence test.head=1a2b3c4 --evidence "test.command=go test -run TestParse ." --evidence "test.line=ok, 12 tests"
todo move T0042 in-review --commit
todo move T0042 refined --override "reason"
todo move T0042 reviewed --evidence review.head=1a2b3c4 --evidence review.lanes=correctness,tests --note "rounds: 1; round 1: both lanes PASS; open notes: none"
todo move T0042 reviewed --evidence review.head=1a2b3c4 --evidence review.lanes=correctness,tests --evidence review.signoff=owner --note "rounds: 1; round 1 PASS; owner OK in chat, looks right"
```
Into `reviewed` (TD0574; the last two calls above): `review.head` is the reviewed commit (the branch tip, not yet
on the done branch), `review.lanes` the lanes that ran (names from the store's `review_lanes`), the note its
`rounds: N` part (with 2+ rounds also the `r2+:` part) and the notes left open; the later `test.head` must equal `review.head`. Under `owner_signoff: review` or
`owner_signoff: text` the second form, after the owner's OK on the printed sentence ("Flow rules").
```
todo block T0042 T0040
todo block --many - <<'EOF'
T0042 T0040
T0043 T0040
EOF
```
```
todo show T0042 T0043
todo show T0042 T0043 --git
```
`show` takes several ids in one call: never loop over it.
```
todo check
```
```
todo assign T0042
todo assign T0042 --worktree
todo rules in-testing
```
```
todo handover new parser-fix --todo T0042 --branch agent/t0042-crlf
todo handover new parser-fix --no-commit --body-file -
```
```
todo deliver T0042 --test-timeout 45
todo deliver T0042 --wait --session S1
```
```
todo commit
```
```
todo evidence T0042 3 "TestParseCRLF passes: go test -run TestParseCRLF ., ok"
todo evidence T0042 --items 2-5 "TestParseCRLF passes"
```
```
todo done T0042 --apply
```
```
todo attach T0042 notes.md
todo attach T0042 notes.md --replace
todo attach T0042 screenshot.png --name bug.png
```
```
todo detach T0042 notes.md
```
`todo evidence` records the evidence of acceptance item 3, or one text for items 2-5 in one call (`--all-remaining`: every item without evidence; TD0894). `todo attach --replace` overwrites the listed
attachment's bytes (identical bytes print `unchanged`; the old bytes stay only in git history; TD0373). `todo
detach` removes the attachment's list entry and its file in one commit (TD0483).

## Without the tool
When the tool is not running, none of the process above applies (owner 2026-11-10): no states, roles, review
rounds or handover flow. Todos are plain files:
- **Pick work** from `todo/PRIORITY.md`, top down; read `todo/<ID>.md` for what to do.
- **Edit** `todo/<ID>.md` directly (UTF-8, LF), copying the shape of an existing one.
- **New todo:** next free id after the live `todo/` files; add its line to `PRIORITY.md`.
- **Done:** delete the file and drop its line from `PRIORITY.md`.
- Keep `PRIORITY.md` in step in the same commit, in the same line format, so the tool reads consistent data.
- When the tool is back, run `todo check` and `todo priority` and fix what they report.
