# ToDo and handovers (repos with `todo/_config.yaml`)

**ToDo** is the tool for open work. It replaced the repos' old to-do list files. It is **not** Claude Code's
Task/TaskCreate tools or any in-session task list: "todo" and "the ToDo tool" mean this tool.
One todo = one file `todo/<ID>.md`. `todo/PRIORITY.md` lists every open todo in the order to take it (priority,
then `order`, then id). Work from the repo's main checkout, never inside a worktree.

**The tool is available** when the `todo` command is on PATH (a shim that runs
`python -I -X utf8 C:/dev/shared/todo/todo.py`; run it from your own folder, e.g. `todo list`). Then edit todos and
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

**From another repo** only `todo new --repo <repo>` writes (a draft; `todo list --inbox` there shows it; DESIGN.md 15),
except from the store config's `work_repo`, where every command with `--repo <store>` runs as from the store (T0219).
Into a **non-git target** it is one write at once (id from `todo/_counter`, no commit, no queue); `todo split
--to-repo` (run from the home repo) writes a non-git target's parts as one nogit write (DESIGN.md 15, 16; design
`C:/dev/shared/todo/docs/design/nogit-cli-writes.md`). **Read another store** with `todo show ID --repo <repo>` /
`todo list --repo <repo>`, never by opening its `todo/*.md` or `_config.yaml`.
**Name another repo by its absolute path**: `todo <cmd> ID --repo C:/abs/repo`, or start the command with one plain
`cd C:/abs/repo &&` (TD0420: judged against that repo). A relative `cd` is refused: after it the approval guard
cannot tell which repo the call writes (TD0475).

## States
`draft` → `refined` → `designed` → `in-progress` → `in-review` → `reviewed` → `in-testing` → `tested` → done.
Each history entry is one step. An agent's forward `todo move ID STATE` may name a later state when the work of
the states between is done: the tool walks every step, each with its own checks and entry, the `--evidence` given
at once (TD0566, owner 2026-11-29); a refused step writes nothing. Backward moves are allowed (`in-review` and later → `in-progress`, `reviewed` and later →
`in-review`, `designed` → `refined`); they clear `review` and `test`, and on redesign `design_review`. The retired
`no-design-needed` state takes no new todos (DESIGN.md 3.1).

| State | Means | Needs (cumulative) |
|---|---|---|
| `draft` | Someone wrote it down (a found-work report, the owner, a `TODO` note). A title is enough. | — |
| `refined` | Refinement review done (below); acceptance still open to the design step | non-empty `acceptance`; `refine_review` passed |
| `designed` | Design written and passed the design critics, or no design needed; **acceptance frozen** | `design` link and `design_review` passed; or `design: none` (never `size: L`; above S a move note gives the reason) |
| `in-progress` | Dispatched | `branch`; never `size: L` (split it) |
| `in-review` | Review lanes running | — |
| `reviewed` | Review lanes passed | `review` block: `head`, `lanes` |
| `in-testing` | Tests running on the reviewed head | — |
| `tested` | Tests passed on the reviewed head | `test` block: `head` equal to `review.head`, and the run (Test runs) |

**Blocked is not a state** (TD0552, owner 2026-11-28): a todo may name a live blocker (an undone id in `blockers`,
foreign ids too) in any state; while one is live every forward move is refused; `todo assign`, `todo deliver` and
`todo done` never look at blockers (DESIGN.md 3.1).

### Starting work

**Starting work: `todo assign ID`** (owner 2026-11-11), the first step of any work on a todo in any state, claims it
for this session. Refused: another session holds it: stop and report (an orchestrator skips it). Take a claim over
(`--takeover`) or clear another holder's only on the brief's or the owner's word, or when that session is gone;
"needs --session": carry on without the claim. **When the step is done** (the todo moved on) **or the session stops
working on it**, release it with `todo work clear ID` so the next session can assign it (DESIGN.md 17). A session whose claim was
released (a step end, a turn's end) runs `todo assign ID` again before it works on the todo; `move`, `set` and
`split` refuse a session without a claim while another session holds the todo (TD0359).
**A to-the-end run** (the owner or the brief says "to the end", deliver or finish it; owner 2026-11-21) assigns with
`todo assign ID --to-end`: the claim then survives step ends while the session works or waits on background work
(no re-assign after a move); it ends when a turn ends with nothing pending, on an API error (e.g. a usage limit), or
with the session: a desktop session once archived or deleted, a terminal session when its process exits.
A Claude session whose transcripts (subagents included) and claim are idle 1 h counts as stalled: the next `todo
assign` of that todo or `todo work list` releases its claim and leaves state, branch and worktree as they are
(TD0532, owner 2026-11-26); a session that resumes after that runs `todo assign ID` again.
`todo assign ID --worktree` also checks out the todo's branch (default `agent/<id>`) in `.worktrees/<ID>` and records
it in the `branch` field (TD0360).
A session that starts a child for work touching a todo it holds tells the child in its brief that the parent keeps the claim and the child must not assign it.

### Refinement

**`draft` → `refined`: the refinement review.** The orchestrator refines the todo through the tool. It may
dispatch refiner agents (**at most 3 per wave**); they return proposed fields and **never write**, and the
orchestrator is the single writer during the wave. Refining means:
1. Set every field: `priority` from the project's goals (`P!` for really important work, at most 5 open per repo,
   DESIGN.md 22; `P4` for trivial / nice-to-have work), `bucket` from the files it touches (replace `unset`), `size`.
   Decide the **risk**: high when it touches a public API, persistence/schema, concurrency or another bucket, else low.
   In a store without git, set `work_repo` (the repo the work lands in, or `none`) unless the store config has a
   default; an agent's move into `designed` is refused as `work-repo` without one (TD0488).
2. Write acceptance as checkable outcomes (an observable behaviour, an exact test or command, a file). Each one
   traces to the todo's problem, and nothing goes beyond it.
3. Check the claim against the code. Already implemented: say so with `file:line`. Duplicate or superseded:
   report it, don't refine it. Work wholly in another project -> `todo move-repo`; work in two projects ->
   `todo split ... --to-repo R`.
4. Make it **one atomic change** (one branch, one merge), even if the feature is still incomplete. Too big: narrow
   it to the first slice and create the others as `draft` todos ordered with `blockers`; an umbrella parent with no
   acceptance of its own is unlinked and reported.
5. Put every uncertainty to the owner as a question. If one cannot wait, record it as a blocker or in the body;
   the todo stays `draft` until it is answered.

Then an **independent critic agent** (never the author) checks the todo. **Hard rule: review until green.** Apply
or reject (with a reason) its findings and send the changed todo to a critic for another round. Only a round that
returns PASS with no open **blocking** finding lets the todo move to `refined`; a written fix is not a pass, notes
go to the design step (one it leaves open goes to the follow-up todo, "Found work"), and a finding naming a missing test or an unproven acceptance item is blocking. Rounds follow
the core rule "Review loops converge" (`.ai/shared/rules/core.md`): round 1 is a full pass (each acceptance item checked for traceability,
checkability against the code and a named test; stress-style acceptance moves to an opt-in script), later rounds
verify the fixes only. Every critic brief states "round N" and, from round 2, carries the finding ledger
and the diff (bigger cap: about 40 tool calls, 500 words; a blocking defect in unchanged text is "missed in round
1"). There is no round limit: until a round is green, fix and run the next round. A round counts only
when the critic ends with `checked: …`; what it did not check goes to a continuation critic in the same round.
Record the move as `todo move ID refined --evidence refine_review.result=passed --evidence refine_review.rounds=N
--evidence refine_review.lanes=scope,tests --note "..."` (refused without it; an S todo with risk low: one critic
covering both lanes, T0250). The note names the rounds, every rejected finding and `risk: high (<reasons>)`
or `risk: low`, and ends with the **design verdict** (owner 2026-11-11): `design: needed (<which point below
holds>)` or `design: not needed (<why none holds>)`, by the no-design test below. When not needed, the refining
session sets `design=none` and moves the todo on to `designed` at once (that move's note repeats the reason).

### Review lanes

**Lanes scale with the refinement's verdict** (trial, owner 2026-11-10). A todo of `size` M or L, or with
`risk: high`, gets two lanes in parallel in round 1 of every review (refinement, design and code review). In
refinement and design they are *code and scope* (every caller by grep, every cited anchor resolved in the current
tree) and *tests and edge cases* (a named test per acceptance item, failure paths, races); in code review it never
takes the core map's (lane map, `.ai/shared/rules/core.md`) one-lane tier, takes its no-panel tier only with
`no-panel: <reason>` in the reviewed move note (TD0503), and `risk: high` takes its high-risk panel. An S (or smaller) todo with
`risk: low` gets one critic covering both critic lanes (still recorded `scope,tests`), and in code review the core
map's small-todo tier: one combined correctness+tests lane (record `correctness,tests`), a verifier only after a
blocking finding, unless that tier names a case that keeps the full set (T0250). Round 2+ is one verifier on the round-1 model. Move notes give rounds, lanes and the r2+
finding classes. The code-review lane briefs are `.ai/shared/rules/review-lanes.md` (T0097): run a lane as the
installed `review-<lane>` agent, else as a read-only agent briefed with that lane's section.
**Acceptance must be meetable before done** (TD0457, owner 2026-11-26): in a refinement the *code and scope* lane
(or the one combined critic) runs every command an acceptance item names with `--help` or its dry form, or greps its
refusal paths, in the current tree; a command the tree refuses is a blocking finding. So is an acceptance item
whose evidence can only exist after the merge (a job for the merge commit, a production reading): reword it to
something provable on the branch, or move it to a follow-up check named in the todo.
**Lane names**: `review.lanes` accepts only the names in the store's `review_lanes` (`todo/_config.yaml`; plus
`none` alone); any other value (e.g. a bracketed `[scope]`) is refused, in the moves below as `lane-names`, which
no `--override` passes. A store adds a lane with `todo config add-lane NAME` (TD0507). The high-risk panel's
adversarial challenge is the lane `adversarial` (owner 2026-11-19): record it in `review.lanes`; a store whose
`review_lanes` lacks it adds it first (`todo config add-lane adversarial`). The critic lanes
(`refine_review.lanes`, `design_review.lanes`) accept only `scope` and `tests`; any other name, `none` too, is
refused as `critic-lanes`, which no `--override` passes either (TD0474).
**Recorded and checked** (TD0280, owner 2026-11-21): the critic lanes go in `refine_review.lanes` and
`design_review.lanes` (*code and scope* as `scope`, *tests and edge cases* as `tests`; `none` is not a lane there).
An agent's forward move into `refined` (note names the risk and the design verdict), `designed` (design not none) or
`reviewed` is refused when its lanes do not fit size and risk as above; the refusal names the rule. A justified
exception: rerun with `--override "<reason>"` after ID STATE; every miss is logged for the daily review.
**Spawn check** (TD0437, owner 2026-11-21): the same moves also need, in the Claude or opencode transcripts of the
sessions that claimed the todo (every past claimer, so lanes run before a handover count; TD0458), a spawned
agent naming the todo id per claimed lane (reviewed: agent type `review-<lane>` or the lane in its description;
refined/designed: as many refine/design spawns as the lane need above, 1 for an S todo with risk low; TD0451),
else `spawn-review` / `spawn-refine` / `spawn-design`; an unreadable transcript, while a lane is still missing, is
`spawn-unverified`. Both refuse like the checks above.
`TODO_SPAWN_CHECK=off` is for tests only: it skips the check and logs the skip.

### No design

**`refined` → `designed` with `design: none`** (no design needed) right away when none of these holds:
- more than one plausible approach with a real trade-off;
- a new model, formula or derivation to work out;
- a change to a public API, persistence/schema or a cross-bucket interface;
- open owner questions;
- a GUI change (see GUI work).

Never for `size: L`. Otherwise the todo goes to design.

### Written design

**A written design** is a Markdown file at `docs/design/<ID>-<slug>.md`, linked from the todo's `design` field
(`todo set <ID> design=…` or `--evidence design=…` on the move). Its headings, in order (template: DESIGN.md 18):
`# <ID> design: <title>`, `## Decisions in brief` (at most 2,000 characters, one line per owner decision and frozen
choice, each naming the section that explains it), `## Acceptance` (restated), `## Anchors` (repo-relative file and
symbol, never a line number), `## Decisions` (D1, D2, …), `## Test plan` (one named test per acceptance line),
`## Not changed`. **Commit the design file in the main checkout before you link it** (without git: on disk). The
design critics check `## Decisions in brief` (there, within 2,000 characters, in line with the doc) and resolve each
anchor against the current tree; a line-number or unresolved anchor is blocking.

### GUI work

**Every GUI change needs the owner's approval twice** (owner 2026-11-29, all repos). A GUI is what a person looks at
or clicks: a web page and its static files, an app window, a tray menu; not CLI output or generated reports.
- **Mockup before code.** A GUI todo is never `design: none`: its written design holds a graphical design, a mockup
  the owner sees (an HTML page or PNG under `docs/design/<ID>-*`, or an annotated screenshot; a small fix may use a
  before/after screenshot), linked from the design doc. Design critics block a GUI design without one. Show the
  mockup to the owner, get an OK in chat before the move to `designed`, and quote it in that move's `--note`
  (`owner OK mockup: ...`). No GUI code before that OK. Enforced with `design.owner_signoff: design` (the web-gui
  flow): the move into `designed` needs `--evidence design_review.signoff=owner`, the approval guard prints `Sign off
  T0042 "<title>" (state refined, branch none): designed`, and `design: [none]` is refused (TD0570, TD0571).
- **Sign-off before merge.** The owner signs off the finished GUI (screenshots or the running app) on the move
  `in-review` -> `reviewed`, as "Flow rules" says (`--evidence review.signoff=owner`); the implementer merges only
  after it, so "delivers to the end without waiting" and any standing merge approval stop there for a GUI change.
  A bucket that owns GUI files sets `owner_signoff: review` (`todo flow set --bucket B review.owner_signoff=review`)
  so the CLI enforces it; a GUI todo in another bucket (a mixed bucket, a found fix) asks and records it the same way.

### Reading a design doc

**Read a design doc by section** (TD0250). Refiners, critics, implementers and the subagents they brief read a
design doc's `## Decisions in brief` first, then only the section a question needs: list the headings with
`grep -n '^## ' <doc>` and read that heading's line range, or grep for the symbol or anchor. Never read a whole
design doc for one fact; DESIGN.md is read the same way. Only writing or reviewing that design reads the whole doc.
A brief that sends a subagent (worker, review lane or critic) to a design doc names by heading the sections it
needs and tells it to list the headings with `grep -n '^## ' <doc>` and read only those line ranges, since a
subagent does not load this rule (T0226: a worker briefed without them read a whole 36k design); a critic of that
design is briefed to read it whole.

### Acceptance freeze

**Acceptance freezes when the todo lands in `designed`** (owner 2026-11-10; a move back to `refined` lifts it).
While `refined`, the design step or no-design check puts every question touching acceptance to the owner, writes
the answers into `acceptance` (the design critics check them), and moves only when none is open.
**Changing frozen acceptance** (TD0553, owner 2026-11-28): the owner edits it in the web page or runs `todo set ID
--acceptance-file <path> --by human` in a real terminal (never piped `-`); after the owner's OK in chat, an agent
runs `todo set ID --acceptance-file <path> --evidence acceptance.owner=ok --note "owner OK: <the owner's words>"`
(logged for the daily review).

### Done

Done is not a move target. `todo done --apply` deletes each `tested` todo whose work landed on the done branch (no
`--apply`: a dry run; DESIGN.md 4.3); `todo done <ID> --apply` closes only the listed todos (all must be done, else
nothing goes; TD0274): the implementer's form, so another session's tested todo stays. Work landed in another repo: first `todo set ID work_repo=<repo>`. Where the
config says `announce: required`, done keeps a todo without `announce`, and an agent's move into `tested` is
refused as `announce` (set it before; TD0488); each deleted todo's announce (not `none`)
becomes a line of `todo/CHANGES.md` (TD0442). Where it also says `contract_docs: fan_out`, `--apply` appends the
run's `[contract]` lines to the docs draft of every other ToDo workspace, or creates one there (a busy git one gets
them queued, `docs queued in <workspace>`, and applies them on its next clean write; TD0472, TD0473, DESIGN.md 4.3). With git, a non-merge commit subject on the todo's branch names its
id (`todo:`, `tasks:` and `docs:` subjects never count, DESIGN.md 4.3); an agent's move into `in-review` checks it
as `commit-names` (not for a `work_repo` todo; TD0458). The todo's commits go on its own branch, never straight on the
done branch: an agent's move into `in-review` is refused as `own-branch` when the branch tip is already on the done
branch, and into `reviewed` when `review.head` is (a work repo too; a `branch` naming the done branch is exempt;
TD0463, DESIGN.md 23).

## Who moves them
The tools enforce the field and step rules above; the roles below are convention.
- **Orchestrator** (the agent that dispatches work): creates todos, moves them (a later state walks the steps between, TD0566), and sets `branch`
  at dispatch.
- **Implementer** (the agent working on the todo: the orchestrator itself or a session it dispatched) **delivers it
  to the end** (owner 2026-11-10), without waiting for anyone: records the review lanes' and test verdicts as
  evidence (the tests run after rebasing onto master), merges the branch to master with `--no-ff` at once (standing
  approval; no re-test on the merge, even if master moved), pushes (when there is a remote), sets the changelog
  line before the move into `tested` (`todo set ID announce="<what changed for users>"`, at most 200 characters,
  prefixed `contract: ` when
  a command, option, field, rule or file format other projects use changes; `announce=none` for an internal-only
  change; where the config says `announce: required` an agent's move into `tested` is refused as `announce` without
  it, and `todo done` and `todo deliver` need it too), runs `todo done <ID> --apply`, then removes its worktree and
  branch (2 to 4 small todos together:
  Batch delivery below); `todo deliver ID` does all of these from `tested`
  (from `reviewed` with `--test CMD`). Never filter a `todo set` or `todo move` call's output (`grep`, `head`,
  `tail`), and never chain a set to the move it gates with `;`, since a refusal (e.g. the announce cap) then goes
  unseen: join them with `&&` or set the field in the move itself (`todo move ID tested announce="..."`).
  `todo deliver` runs detached by default (TD0223): the run takes over the session's claim
  as a testing marker, so the implementer starts it, does not run `todo work clear`, and ends its turn (`--wait`
  runs it in the foreground). A failed run leaves a `failed` marker (and an owner_question when a step failed):
  the next session reads the run log the marker names, runs `todo work clear ID --session <S>`, fixes, then
  assigns. **Worktree step fails on Windows** (`git worktree remove`: `Permission denied` or `Device or resource
  busy`; a process holds a file): run `git worktree prune`. No longer listed (`git worktree list`): clear
  `owner_question` and the marker as above and rerun `todo deliver ID`; it skips the worktree, deletes the branch
  and runs `todo done`; delete the leftover folder later, once nothing holds it. Still listed: close what holds its
  files, run `git worktree remove --force <path>` (a plain remove refuses once files are partly deleted), then
  rerun. It
  runs the affected tests on master after the push and fixes a failure forward. Its todo writes go to the main
  checkout (`--repo <main checkout>`), never to a worktree copy. Its worktree goes at
  `<main checkout>/.worktrees/<id>`, never a sibling folder (owner 2026-11-11: outside paths make edits ask).
  A merge, checkout or editor save that rewrites this hard-linked rule file breaks its link (TD0293): run the fix
  command `todo check` prints for a forked copy (`todo deliver`'s links step re-links it too), and re-check the link
  right before reporting, since other sessions re-link.
  Before it changes course on a design point (keeps, revives, removes or reworks a part, interface or approach), it
  quotes the design-doc section or the dated owner decision that settles it; leftover code of a retired part is a
  thing to remove or report, not a decision to revive. When nothing settles it, it asks the owner before reworking.
  It and its lane and subagent briefs read the design's `## Decisions in brief` and only the sections it names.
  Without git there is no branch, merge or push: attach the review verdict and the test output (`todo attach ID
  FILE`), record `review.head=none review.proof=<name>` and `test.head=none test.proof=<name>`, and after `tested`
  run `todo done <ID> --apply`. The core map's (`.ai/shared/rules/core.md`) no-panel tier (docs-only, isolated test-only, one-line config) is recorded
  as `review.lanes=none`; on a todo of size M/L or `risk: high` the reviewed move note names the reason,
  `no-panel: <reason>` (e.g. `no-panel: docs-only`; TD0503), else the move is refused as `review-lanes`.
  Each phase is a persisted state (TD0145; a long review or test run shows in it, and a move to a later state is
  fine once that work is done, TD0566): `in-review` when the lanes start, `reviewed` when they pass,
  `in-testing` when the tests start, `tested` when they pass; each move is kept in the main checkout's working tree
  and needs no commit (TD0338). A review fix stays
  in `in-review` (re-reviewed on the new head); a test fix moves back to `in-review`; a big change (new approach,
  changed design, a large diff) moves back to `in-progress` with the reason in the move note.
  When a review or test needs the owner's input, set `owner_question=<one line>`, ask in chat and keep working on
  what does not depend on it; once answered, clear it (`owner_question=`) and record the answer in the next move note.
  Answer options go at its end as `Ship it? [options: Yes | Not yet]` (`\|`, `\]`, `\[`, `\\` inside a label): the
  watchdog card then shows one button per option (an older watchdog or a label it would refuse: text only; DESIGN.md
  19, TD0434).
  A sign-off (Flow rules) is the exception: ask in chat without setting it and clear one already set before asking,
  since an update after the OK makes that OK stale; the sign-off move clears one still set (TD0421).
  With the watchdog installed, `todo set`, `todo move` and a failed `todo deliver` step also send the question to
  it as a needs-user item (`approvals add`, DESIGN.md 19); a cleared or changed question removes the todo's stale
  needs-user items (`approvals remove`). An answer the owner gives there is recorded by the next `todo` command in
  this repo, a read such as `todo list` too (owner_question cleared, a history note `owner answered (watchdog
  <id>): <text>`). Not installed: nothing changes. The owner's web edits are not sent.
  A todo waiting on something outside the repo gets `external_blocker=<one line>` (DESIGN.md 21); once resolved,
  lift it with `external_blocker=`, naming who lifted it.
  A frozen acceptance item that cannot be met as written (a command the tree refuses, evidence that exists only
  once merged) is the owner's call (TD0457, owner 2026-11-26): set `owner_question` and ask before `todo deliver`,
  also on a to-the-end run, and keep working on what does not depend on it; never reword, drop or work around it
  alone. Right before `todo deliver` (not at `in-progress`) run each command an acceptance item names in its dry
  form or with `--help` (neither: grep its refusal paths).

  Neither changes `acceptance` from `designed` on, writes a jump as human, or writes as human.
- **Review lanes, critics and the subagents an implementer spawns never write todos.** They supply verdicts, and
  the implementer records them.
- **Owner** (human): may change frozen acceptance, jump states, and mark a todo done from the web page.

### Batch delivery
One session delivers 2 to 4 related todos together (T0251) when they share one store and one bucket, each is size S
or smaller and risk low, and the combined diff stays under 150 changed lines. The author checks these (the page's
Deliver N keeps only small draft or refined todos; nothing checks risk or diff size).
**Trial 2026-11-29 to 2026-12-05** (owner 2026-11-28, T0335): batching is the default. An orchestrator with two or
more ready todos that meet these conditions delivers them 2 to 4 per session by the steps below, not one per
session. T0336 then re-measures the week and keeps or drops the default. Steps:
- `todo assign ID --to-end` for each. Refine the drafts together under the small-todo tier: one critic over all of
  them, its spawn description naming every id. Design none.
- One branch `agent/<first id, lower case>-batch`: the first todo takes `todo assign ID --worktree BRANCH`, each
  other `todo set ID branch=BRANCH` (never `--worktree`: git checks a branch out in one worktree only).
- Each commit subject names every id it covers. One review over the combined diff: one spawn whose description
  names every id and the lanes.
- Each todo moves through `reviewed`, `in-testing` and `tested` on the same final tip; testing each on that tip is
  the author's step (`done` checks only that the tip is on master).
- One `--no-ff` merge to master and push, then one `todo done <ID> <ID> ... --apply` naming the batch's todos
  (each with its own entry), then `git worktree remove .worktrees/<first ID>` and `git branch -d BRANCH`.
  Never `todo deliver`: it removes the branch after the first todo.
- A todo that turns out risk high or bigger than S leaves the batch: `todo work clear ID`, deliver the rest, and
  report it.

## Flow rules
`todo assign ID` and `todo show ID` print the project's flow for the todo's bucket (`flow (<bucket|default>,
<phase>):`; DESIGN.md 2.3). Read it at assign and follow it in each phase: `tests` is the kind of test run that
satisfies the test phase (enforced at the move into `tested`; `none`: record `none` in `test.command`/`line`),
`owner_signoff: review` means the owner looks at the output before the review passes (ask the owner): the move
`in-review` -> `reviewed` by an agent is refused (`owner sign-off required: ask the owner in chat, then move with
--evidence review.signoff=owner`; enforced, TD0172). Ask the owner in chat, then run the move with `--evidence
review.signoff=owner` and the OK quoted in `--note` (the owner's own path stays `--by human`). The approval guard
denies that call first and prints the sentence `Sign off T0042 "<title>" (state in-review, branch <branch|none>):
reviewed`: paste it as is (or ask in the next-step box or an AskUserQuestion, where `Sign off T0042` is enough and
"signed off" approves, TD0489), wait for the owner's OK, rerun the call unchanged (TD0396; plain form only, which may carry `--override "<reason>"`, TD0449); touch the todo in between and the OK is stale (the
sign-off move clears owner_question itself, TD0421; the OK must be later than the todo's last write: a git store
keeps its minute, a store without git uses the todo's latest `_log.jsonl second + 1 s` in that minute (none: the
minute), so an OK after a same-minute write passes, TD0481). A Watchdog answer to the sign-off question (its
`todo-answers` copy) counts in any session, so a continuation moves without asking again; any write to the todo after
the answer, or an answer in the same minute as the last write, makes it stale (TD0544). `owner_signoff: design`
(`design` phase) gates the move `refined` -> `designed` the same way with `--evidence design_review.signoff=owner`
and the sentence `Sign off T0042 "<title>" (state refined, branch none): designed`; `design: [none]` is refused under
that flow (TD0570, TD0571). Paraphrase the
OK in `--note` with no `$`, backticks, `%x%`, word starting `#` or doubled quotes (the guard denies those). The `note`
of the flow entry is the project's own instruction.
**Change a flow only with `todo flow set [--bucket B] PHASE.FIELD=VALUE ...`** (TD0314, DESIGN.md 2.3): it sets the
project's default flow, or bucket B's with `--bucket`, in one `todo: flow set` commit (an empty value clears the
field); the ToDo-file guard denies a hand edit of `todo/_config.yaml`. The store's default work repo is set the same
way with `todo config set work_repo=<repo|none>` (empty removes it; git or not; TD0488, DESIGN.md 2.3).
A session in the work repo runs the whole flow on its store with `--repo <store>`, under opencode too: the access
guard links the work repo to its store (reads and todo CLI calls pass, hand writes are refused; model-autofixer
MA0057, TD0469). A further work-repo store needs its own `linkedRoots` entry there.

## Removing a todo
A todo that should not exist (empty umbrella, duplicate, superseded) is removed with `todo remove ID --reason "..."`
(DESIGN.md 4.7). From `in-progress` to `in-testing` the approval hook denies the call and prints a sentence
`Remove T0042 "<title>" (…): <reason>`: paste it as is in a chat message, wait for the user's OK, then repeat the
same call (approval in a subagent does not count). Use the plain command form only (no `bash -c`, `$(…)`,
variables, no word starting with `#`). `git revert` of the removal commit brings a todo back.
A help call passes the guard (TD0476): `todo remove`, `todo split` or the sign-off move with
an exact `--help` or `-h`, in a plain command with no `--`, prints the help instead of being refused.

## Splitting a todo
- A todo too big for one atomic change is split (DESIGN.md 4.8), every part with its size, the other fields carried:
  `todo split ID --reason "..." [--blocks 1,2] --title T --size S [--acceptance A]... --title T2 --size S2 ...`.
- From `designed` a split that rewords, cuts, adds or drops an acceptance item, every split from `in-progress`, and
  every split with a part for another project (`--to-repo R --bucket B`) need the user's OK on the `Split …` sentence
  the approval hook prints, as for a removal.

## Grooming
Grooming re-orders and merges the open todos of one repo, on the owner's request (owner 2026-11-20). It changes
fields, bodies and blockers and removes merged or obsolete todos through the CLI; it never moves a state. The rules
are the same in every repo; only the priority levels come from that repo's `todo/_config.yaml`.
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
   placeholder at its lowest level. `P!` only by the owner (at most 5). `P0`: master is broken now (a failing test, an unusable command).
   `P1`: a flaky test on master, lost edits or wrongly closed todos, a blocker of P1 work, or an owner request. `P2`: a
   defect with a workaround, or a measured cost. `P3`: rare, cosmetic, or an unproven premise. `P4`: a placeholder
   with nothing to act on. A blocked todo does not rank above its open blockers: lower it or raise the blocker. A
   priority the owner set (dated note) stays unless the owner agrees.
5. Inside one priority, `order` (`todo set ID order=N`; absent sorts last) puts an open blocker before what it
   blocks. A todo whose files another bucket owns moves to that bucket.
6. The plan lists every todo that waits on an owner answer (a question in its body or `owner_question`) with the
   question; they are asked together with the plan, and each answer goes into the todo body as a dated owner note.
   Grooming does not set `owner_question` (it stops forward moves). It also lists the stalled ones from
   `todo list --idle` (refined and designed todos no session works on, with no owner_question, external_blocker or
   live blocker; longest idle first; TD0241), each to dispatch or ask about.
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
   rule "Payback gate for tooling fixes", judged per todo, so a mixed store too). Classes: a *fix* changes tooling to cut waste or remove a defect; not a fix are
   a *repair* (something blocks or breaks work now: a failing test, an unusable command, lost edits), a *feature*,
   a *measurement* (its deliverable is a number or a finding) and a *rule or doc change*; a todo that mixes them
   takes the class of what its acceptance ships. *Measured* is a per-day figure, weighted tokens or minutes (the
   checkpoint's `waste.txt` class row, `fix-history.txt`, the daily review's counts, or the todo's own); a
   per-session or per-1000-calls figure counts only with its conversion to per day shown. Three checks, in this order:
   - **Follow-ups**: a fix whose body names an earlier todo's non-blocking review notes or test gaps as its source
     and that fails the gate is removed with `--reason "fails payback gate: <why>"` ("Found work"); from
     `in-progress` to `in-testing` it is only named.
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
A worker brief forbids measurement runs and full-suite runs unless the todo is a perf todo: it runs only the affected
tests (core rule "Tests stay quick", `.ai/shared/rules/core.md`); stress runs live in an opt-in script. A `tested` record without a run says so in
its `command` and `line` (e.g. `none` / `no code changed`).
Run a full suite, or any run likely to exceed a few minutes, as `todo run <ID> -- <command>` (DESIGN.md 19).
`todo show ID` may end with a `held:` block: those calls wait for the owner; continue independent work and name them
in the closing report.
The `test` block records a scripted run (`command`, `line`), a non-scripted end-to-end run (`test.kind=e2e`: an
agent or a person driving the app; `runner`, `steps`, `line`, no `command`) or a manual check with no command and no
app run (`test.kind=note`, e.g. a rules change read through: `steps`, `line`).
UI work (a change a user sees in an app's UI; core rule "Tests stay quick") moves to `tested` only on a run in the
running app: `test.kind=e2e`, its `runner` and `steps` name who ran the run-app check and what was checked. If
the app could not be run, the todo does not move to `tested`: set `owner_question` naming the open check and ask
the owner.

## Found work
A small finding is fixed in the todo's own branch, never a new todo (core rule "Small findings are fixed along the
way", owner 2026-11-21): the worker fixes it with its test, and names it under "Fixed along the way" in the commit
and closing report. The frozen acceptance stays as it is; the fix rides along and the review lanes cover it.
A small finding that needs one or two owner answers is still fixed there: ask, keep working, fix it once answered.
Only bigger found work (or one that sits in files another session is editing) goes into the closing report: title,
why, proposed acceptance. **So does every critic and review note left open, none dropped** (owner 2026-11-25,
T0277; one exception at the end of this section): a refinement, design, code-review lane or verifier note neither fixed nor rejected with a reason in a move
note (a small one is fixed in the branch as above, so only a deferred one is left). Each phase's move note
(`refined`, `designed`, `reviewed`; a test-phase note in the closing report) names that round's notes still open;
at delivery the implementer gathers every one from the todo's move notes and lists each in the closing report.
The orchestrator (the implementer, when it runs the todo alone) creates one todo (`draft`) for the lot from that
report, also when it holds only notes, with one item per listed note and finding, no more and no fewer. Such scope
never widens the todo's frozen acceptance.
**Except a note that fails the payback gate on a tooling todo** (owner 2026-11-30, T0356): on a todo in the scope of
core rule "Payback gate for tooling fixes", a non-blocking review note or test gap whose fix fails that gate (no
measured waste per day that repays it, no measured time loss) is written in that phase's move note as `dropped:
fails payback gate (<why>)` and is not listed for the follow-up todo; one that passes is listed with its waste.

## Handovers
Handovers live in `handovers/` at the root of the store's main checkout (the repo root, not the `todo` folder); for the
dev root store (todo files in `C:/dev/todo`) that is `C:/dev/handovers`. A note is `handovers/<descr>_<YYYY-MM-DD>.md`.
Create one with `todo handover new <descr>`; every run of whitespace in DESCR becomes one `-`, then leading and
trailing `-` are stripped. The body is prose. `--todo ID` (repeatable) names the todos it is about and releases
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
deliver stats audit priority serve`); one or more examples each. Another repo: `todo <cmd> ID --repo
C:/abs/repo`; a relative `cd` is refused (an absolute `cd C:/abs/repo &&` at the start is accepted).

```
todo new --title "Parser keeps CRLF" --bucket core --priority P2 --size S --acceptance "parse() keeps CRLF" --acceptance "Test: tests/test_parse.py test_crlf"
todo new --title "README names CRLF" --bucket core --also docs --priority P3 --size S --acceptance "README says parse() keeps CRLF"
```
```
todo set T0042 priority=P2 bucket=core size=S
todo set T0042 acceptance="parse() keeps CRLF" acceptance="Test: tests/test_parse.py test_crlf"
todo set T0042 --body-file - <<'EOF'
First line of the body.
Any number of lines, read from stdin.
EOF
todo set T0042 --acceptance-file - <<'EOF'
parse() keeps CRLF (one acceptance item per paragraph; new takes the flag too)

Test: tests/test_parse.py test_crlf
EOF
todo set T0042,T0043 bucket=docs
todo set --many - <<'EOF'
T0042 order=1
T0043 order=2
EOF
```
```
todo move T0042 tested --evidence test.head=1a2b3c4 --evidence "test.command=python -I -X utf8 run_tests.py" --evidence "test.line=Ran 12 tests, OK"
todo move T0042 in-review --commit
todo move T0042 refined --override "reason"
```
```
todo block T0042 T0040
todo block --many - <<'EOF'
T0042 T0040
T0043 T0040
EOF
```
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
todo done T0042 --apply
```

## Without the tool
When the tool is not running, none of the process above applies (owner 2026-11-10): no states, roles, review
rounds or handover flow. Todos are plain files:
- **Pick work** from `todo/PRIORITY.md`, top down; read `todo/<ID>.md` for what to do.
- **Edit** `todo/<ID>.md` directly (UTF-8, LF), copying the shape of an existing one.
- **New todo:** next free id after the live `todo/` files; add its line to `PRIORITY.md`.
- **Done:** delete the file and drop its line from `PRIORITY.md`.
- Keep `PRIORITY.md` in step in the same commit, in the same line format, so the tool reads consistent data.
- When the tool is back, run `todo check` and `todo priority` and fix what they report.
