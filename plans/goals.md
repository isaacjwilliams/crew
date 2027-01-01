# Goals and goal leads

A plan for Isaac to read before any of it is built. It covers goals as a whole: the goal lead, `max_in_flight`, priority, how `crew tick` dispatches a goal's tasks and follows up its goal lead, and the `crew goal` commands. It says what is wrong with goals today, what still needs a spike, and how goals should work after the [worker state machine](worker-state-machine.md)'s cutover, as decisions for Isaac with options and a recommendation.

> "Goal leads have been a bit neglected in all of our planning and changes. We need to revisit them generally after we get the state machine and the review plan through." (Isaac, 2026-12-06)
>
> "I think that we should probably integrate goals with the state machine. The main difference between a goal task and a task outside a goal is what happens when that task reaches certain states (E.G., ready, needs-input, etc.) For a task in a goal, those states should be routed to the goal lead by the state machine, instead of to the user, and the goal lead should have its own inbox that it works through (which can be sent messages to by leads working with the user, or by the task state machine) and lifecycle. There may be something simpler than that, though." (Isaac, 2026-12-06)

## In short

- **Nothing here is built before crew's goals 003 and 004, both running, are through**, except one cost saving that can go now: a goal lead should start fresh when resuming it would rewrite a cold cache, as a worker already does. Cold resumes cost $221, 40% of what goal-lead sessions have cost on this machine ([G1](#g1-a-goal-lead-resumes-however-cold-it-is)).
- **What's wrong** is mostly that goals were built beside the worker's path and never caught up with it: a goal lead isn't in the state machine plan ([G8](#g8-goal-leads-are-left-out-of-the-state-machine)), its questions show as the user's ([G3](#g3-a-question-for-the-goal-lead-shows-as-the-users)), it can't fix what its own splits break outside its goal ([G4](#g4-a-goal-lead-cant-repair-what-its-split-breaks-outside-its-goal)), and its session only ever grows ([G2](#g2-a-goal-leads-session-only-grows)).
- **Briefs a goal lead wrote alone** take almost every brief-review finding (98% to 99%, against 86% to 90% for briefs Isaac approved) and are split after dispatch more often, but so are briefs Isaac had a hand in, inside the same goals. The data can't yet say whether they cost Isaac more at review ([Figures](#how-goal-lead-briefs-fared)).
- **Recommended shape after the cutover:** a simpler form of Isaac's idea. Each wait in the state machine names the task's *approver*: the user outside a goal, the goal lead inside one, who may hand a question on to the user. The goal lead's inbox is the set of records waiting on it, worked out, not stored. The goal lead runs as calls through the workers' driver, one at a time for each goal, started whenever input waits and none is open, each fresh or resumed as a worker's would be ([Two shapes](#two-shapes-for-goals-after-the-cutover)).

## What this rests on

Every claim about code is true of `main` at `b8b0de6e`. File and line references are to that commit. Ledger facts are from this machine's ledger and transcripts on 2026-12-06, read with throwaway scripts kept out of this repo. No measurement started, resumed or stopped a session.

There are nine goals on this machine: crew's goals 001 to 004, and goals 001 to 005 of a Rails project, a client's. The Rails project is analysed here but not described.

| Project | Goal | Created | Status | Tasks | Goal-lead followups | Notes from Isaac |
|---|---|---|---|---|---|---|
| crew | 001 | 2026-11-14 | done | 17 | 11 | 5 |
| crew | 002 | 2026-11-25 | done | 42 | 36 | 10 |
| crew | 003 | 2026-12-02 | running | 23 | 12 | 11 |
| crew | 004 | 2026-12-02 | running | 49 | 15 | 14 |
| Rails | 001 | 2026-11-04 | done | 13 | 21 | 15 |
| Rails | 002 | 2026-11-06 | running | 86 | 158 | 91 |
| Rails | 003 | 2026-11-08 | done | 3 | 2 | 2 |
| Rails | 004 | 2026-11-12 | done | 4 | 2 | 0 |
| Rails | 005 | 2026-12-02 | running | 35 | 14 | 5 |

Followups and notes are the goal Logs' `followup (…)` and `note recorded` lines. The notes column matters: a goal lead hears from Isaac often. Rails goal 002 had 91 notes over a month.

## How goals work today

[ARCHITECTURE.md](../ARCHITECTURE.md#goals) and [LEDGER.md](../LEDGER.md#goals) describe goals in full. What follows is the part this plan builds on, with where it lives in the code.

- **A goal** is a file at `projects/<p>/goals/<id>.md` in the ledger. Its front matter holds `status` (draft, running, done, abandoned), `max_in_flight`, and the goal lead's state: `lead_session`, `lead_job`, `checkout`, `unsent_notes`, `interrupted`. Its body holds Goal (Isaac's words), Items, Decisions and Log. A goal's tasks carry `goal: <id>`.
- **The goal lead** is a `--bg` Claude session (`agents/goal-lead.md`) that `crew goal start` launches in a detached checkout, `_goal-<id>` under the project's work root (`cmd/crew/cmd_goal.go:161`, `:175`). It does the interactive lead's intake for each item, has each brief reviewed, marks it ready, answers its workers' questions, and parks with `crew ask` what it shouldn't decide alone. It hands a worker's question on to the user with `crew hand-on`.
- **Input** reaches it through `crew tick`. `tickGoal` (`cmd/crew/cmd_tick.go:592`) runs `crew goal followup` when `goalHasInput` (`:615`) finds Isaac's unsent notes, a worker's question for the goal lead that hasn't been routed, a spike's unsent report, or word that a pause cut a turn short, and the goal lead isn't busy. `goalFollowup` (`cmd/crew/cmd_goal.go:369`) resumes the session with a list of what's new, records each question as `routed`, and sets `report_sent: yes` on each spike it reported.
- **Dispatch:** a goal task is dispatched by `crew tick` once it's ready and its goal is running: marking it ready is the go-ahead (`cmd/crew/cmd_tick.go:551-556`). Ready tasks go highest `priority` first (`sortForDispatch`, `:535`), which only Isaac sets (`agents/goal-lead.md:22`). A goal may have `max_in_flight` tasks in flight, `GOAL_MAX_IN_FLIGHT` (3) by default, and every task of a stack counts (`cmd/crew/cmd_goal.go:297`, `:310`).
- **The end:** once every task is merged, done or abandoned and the goal lead is idle, the tick runs `crew goal done`, which removes the session and the checkout (`cmd/crew/cmd_tick.go:606`, `cmd/crew/cmd_goal.go:513`).

## What's wrong

Each shortcoming says what's wrong, the evidence, and what it costs. The lead found G1, G4, G8 and G11 on 2026-12-06. G5, G6 and G7 are open proposals, and two more are ruled out at the end. G2, G3, G9 and G10 came up while measuring.

### G1. A goal lead resumes however cold it is

**What.** A worker's followup starts a fresh session when its last request was more than an hour ago and its context is at least 100k tokens, because resuming would write the whole context to the cache again (`coldResume`, `cmd/crew/sessions.go:551-570`; used at `cmd/crew/cmd_followup.go:152`). `goalFollowup` never asks: it calls `relaunch` with `fresh` false (`cmd/crew/cmd_goal.go:444-449`). A goal lead is resumed however long it has been idle and however big its context.

**Evidence.** Over all nine goals' main sessions, 84 gaps of more than an hour came between a goal lead's requests. 73 of them ended in a resume with 100k tokens of context or more (median 366k, largest 805k). The first request after each wrote that context to the cache again: $221 in all, against $546 for every goal-lead session on this machine, 40%. By goal: Rails 002 had 35 of them, crew 002 13, Rails 001 9, crew 004 6, Rails 005 5, crew 003 3, Rails 003 2.

Taking a turn as the requests between gaps of more than 10 minutes:

| Turn | Turns | Median | Mean | Total |
|---|---|---|---|---|
| first turn of a fresh session | 38 | $1.49 | $3.09 | $117 |
| first turn after a cold resume | 73 | $4.01 | $4.38 | $320 |
| any other turn | 81 | $0.82 | $1.28 | $104 |

A fresh first turn read the goal file and its tasks from nothing, in a median of about 31 requests; a cold resumed turn took 9. Had each cold resume cost what a fresh first turn costs, the 73 would have cost about $94 less at the means, $184 at the medians. Fresh first turns did different work (most began a goal's intake), so [S1](#s1-what-does-a-goal-lead-turn-cost-fresh-against-resumed) measures the real threshold.

**Method.** Dollars at the API rates `crew costs` weighs tokens by. Each message counted once by its ID, keeping its fullest usage, since a resumed or forked session repeats its parent's messages.

**Cost saving, able to go now.** `followup` and `goalFollowup` share one choice between resuming and starting fresh: the cold-cache rule and the changed-settings rule in one function, which logs why it started fresh. Then a goal lead starts fresh when a worker would, and S1's threshold, when it comes, changes one place. `relaunch` already takes a fresh prompt for the goal lead (`cmd/crew/cmd_goal.go:446`), and the goal lead is told to read its goal file again at the start of every turn because its session can be replaced (`agents/goal-lead.md:20`). It's about ten lines and a Go test. S1 then tunes the threshold for goal leads.

### G2. A goal lead's session only grows

**What.** A followup resumes the goal lead's session unless its model, effort or settings changed (`changedSince`, `cmd/crew/sessions.go:1036`). The session is the goal lead's memory between turns, and it keeps everything.

**Evidence.** The largest context in a goal-lead session was 852k tokens, in a Rails 002 session of 407 requests; crew goal 004's first session reached 545k. Of the 271 followups in the nine goals' Logs, 242 resumed the session and 29 started fresh. Every request at 500k tokens re-reads them from the cache.

**Cost.** Each request costs more the longer the goal runs, and a long context makes the agent slower to act on new input. G1's fix cuts the cost only at cold resumes; [D3](#d3-the-goal-leads-lifecycle) decides whether a goal lead should keep a session at all.

### G3. A question for the goal lead shows as the user's

**What.** Question records already know whom they wait on (`for: goal-lead`, `WaitsOn`, `cmd/crew/questions.go:258`). Two places ignore it:

- `tickTask` sets any in-flight task with open questions to `needs-input` and reports it as "waiting on you" (`cmd/crew/cmd_tick.go:335-341`), a goal task whose question waits on its goal lead included.
- `crew status` counts any open question as waiting on the user (`waitingOf`, `cmd/crew/status_report.go:93-97`), and the row's note says so (`questionsNote`, `cmd/crew/status_wording.go:110-118`).

**Evidence.** Since crew began writing question records (2026-12-01), workers asked their goal lead 14 questions in crew and 15 in the Rails project, splits included. Each was answered or handed on in a median of 2 to 3 minutes, at most 6. The ledger also holds older questions that `crew migrate` turned into records: 36 more in crew and 148 in the Rails project, asked of a goal lead.

**Cost.** Small today: the goal lead answers within minutes, so the user rarely sees the wrong line. But it's the same flaw Isaac's idea is about: a goal task's state is read as the user's. [D1](#d1-whom-a-goal-tasks-waits-name) fixes it at the root.

### G4. A goal lead can't repair what its split breaks outside its goal

**What.** A goal lead may never act on a task outside its goal (`agents/goal-lead.md:77`). When it splits and abandons one of its own tasks, tasks outside the goal that depend on it are left pointing at a task that will never merge.

**Evidence.** Goal 004's lead split the restack task behind #216 into two pieces on 2026-12-06 and abandoned it at 05:11. Its Log line for the user that minute names the problem: v0.37.0's version bump, outside the goal, "still names 167 and needs 306 and 307 in its depends_on instead". The bump task was re-pointed at 11:54, 6 hours 43 minutes later, once Isaac took the goal lead's recommendation (the bump task's Log, and goal 004's at 11:55). Until then the bump couldn't dispatch.

**Cost.** A release's version bump waited most of a day on a one-line change the goal lead had already worked out.

### G5. A goal task can dispatch on a brief its goal lead is about to change

**What.** `tickDispatches` dispatches a goal task once it's ready and its goal is running (`cmd/crew/cmd_tick.go:555-556`). It doesn't look at the goal's waiting input (`goalHasInput`, `:615`), so a note that changes a ready brief can lose the race.

**Evidence.** The open proposal "crew tick holds a goal task's dispatch while the goal lead has unread notes" (2026-11-15): Isaac's note widening a goal 001 brief was recorded, and the same tick dispatched that task on its old brief after his merge of #42 freed a slot. The lead recorded the widening under the task's Decisions and messaged the busy worker by hand.

**Cost.** One known case. It gets likelier as notes do: Rails goal 002 took 91.

### G6. A goal task that can never dispatch is passed over quietly

**What.** A ready task whose dependency or stack parent is abandoned waits for good. The tick says so in its held-back lines each time, naming the dependency abandoned (`waitsFor`, `cmd/crew/cmd_tick.go:524`; `after`, `cmd/crew/status_report.go:1071`), but nobody is asked. The goal can't finish, since `goalFinished` needs every task finished (`cmd/crew/cmd_goal.go:474`), and its goal lead isn't told.

**Evidence.** The open proposal "Say when a goal task can never dispatch because its parent or a dependency is abandoned" (2026-11-13). G4 is the same flaw, with the waiting task outside the goal.

### G7. Nothing bounds "review it anyway" in a goal

**What.** When a worker's automated review doesn't settle, outside a goal the user chooses between "review it anyway" and "take it as it is". In a goal the goal lead chooses, and `agents/goal-lead.md:66` gives it no rule. It could answer "review it anyway" after every pass.

**Evidence.** The open proposal "Have the goal lead park a repeated 'review it anyway' for the user" (2026-11-16). In the records, goal leads answered "review it anyway" on 7 goal tasks (4 in crew, 3 in the Rails project), never twice on one task.

**Cost.** None measured. It's a gap in the rules, not a recurring cost.

### G8. Goal leads are left out of the state machine

**What.** The worker state machine leaves goal leads as they are:

- They keep `--bg`, and with it Claude Code's daemon, agent view, `claude agents` and `claude attach` ([Rules the design changes](worker-state-machine.md#rules-the-design-changes)). Its sessions table says of a goal lead: "out of scope. The same machine could run a goal lead's steps later; until then it keeps `--bg`" (`plans/worker-state-machine.md:1023`).
- Its measurements left goal leads out (`:1478`).
- The review plan's item 16 leaves the tick's goal dispatch and goal followups outside the cutover (`plans/review-findings.md:49`).

So after the cutover crew will run two kinds of agent in two ways: workers as `claude -p` calls under a driver, with stops, time limits and recorded results; goal leads as `--bg` sessions resumed by the tick, with none of those.

**And state in files.** A goal's front matter holds facts crew acts on (`unsent_notes`, `interrupted`, `lead_session`, `lead_job`, `checkout`), and a goal task's `report_sent` is a copy of one. Project memory says every fact crew acts on lives in records, and the proposal "Task files hold only context: retire front matter and crew's copies of recorded facts" retires task front matter; goal files have no such plan yet.

### G9. A goal lead has the interactive lead's authority

**What.** Goal leads run with the lead's settings (`cmd/crew/cmd_goal.go:166-171`), pre-approved for `Bash(crew *)`. `plans/review-findings.md:203-207` (finding 4, item 15) covers it for every role.

**Evidence.** Goal 001's lead ran `crew restack` itself and sent rebases to workers by hand (goal 001's Log, 2026-11-14 23:48 to 2026-11-15 01:33). What keeps a goal lead to its own commands is the list in its profile (`agents/goal-lead.md:22`), not its settings.

**Here:** nothing beyond item 15. What goals need from it is that a goal lead's allowed commands are written as a role, which [D4](#d4-how-it-fits-the-worker-state-machine) makes easier if a goal lead's calls go through the driver.

### G10. What a goal costs isn't visible

**What.** `crew costs` reports "Goal-lead sessions" and "Goal leads' agents" by project, not by goal (`cmd/crew/cmd_costs.go:30`, `:36`, `:178`). A brief review a goal lead starts is charged to the task it reviews (`cmd/crew/cmd_costs.go:443-460`), so a goal lead's figure leaves out its biggest helper. The figures below needed a script.

**Cost.** Nothing to save, but G1 and G2 went unnoticed for a month.

### G11. A goal lead's briefs skip Isaac's review, and nothing measured how they fare

**What.** By design, a goal lead's brief review stands in for Isaac's approval (`agents/goal-lead.md:14`).

**Evidence.** Measured for the first time [below](#how-goal-lead-briefs-fared): they take almost every finding, and they split after dispatch more often than briefs Isaac approved outside goals, as do the goal briefs he had a hand in. Whether they cost him more at review is [S3](#s3-do-goal-lead-briefs-cost-more-after-dispatch).

### Ruled out

- **"A forked goal-lead session takes its parent's identity and stands aside for itself"** (2026-11-20). Its revisit-when is "Once 086-quick-resume-no-copy merges, if forked sessions can still arise". That merged as #79 on 2026-11-20. Every goal-lead transcript on this machine that starts with a copy of another's messages began before then: crew goal 001's on 2026-11-15, Rails goal 002's between 2026-11-15 and 2026-11-20. None since. `goalFollowup` also refuses a busy goal lead now (`cmd/crew/cmd_goal.go:425`). The proposal can be closed.
- **"Cowboy mode: an agent merges what the lead would tell the user to merge"** (2026-11-15). It would weaken principle 6, only the user merges, which needs Isaac's say before any design ([CLAUDE.md](../CLAUDE.md)). Its revisit-when, a goal run overnight, is about how Isaac merges, not how goals work, so it stays a proposal of its own and nothing here depends on it.

## Figures

### What each goal lead costs

Dollars at the API rates `crew costs` uses, from every transcript in each goal's folder under `~/.claude/projects`, each message counted once. The session column is the goal lead's own sessions; brief reviews are the brief-reviewer agents it started (`crew costs` charges them to tasks); agents are the rest it started.

| Goal | Period | Session | Brief reviews it started | Other agents | Total | Per goal task |
|---|---|---|---|---|---|---|
| crew 001 | 2026-11-14 to 15 | $20.23 | $10.92 | $0 | $31.15 | $1.83 |
| crew 002 | 2026-11-25 to 12-04 | $58.96 | $33.22 | $0 | $92.18 | $2.19 |
| crew 003 | 2026-12-02 to 04 | $23.52 | $12.42 | $0 | $35.95 | $1.56 |
| crew 004 | 2026-12-02 to 06 | $53.74 | $64.11 | $24.13 | $141.98 | $2.90 |
| Rails 001 | 2026-11-04 to 22 | $51.49 | $16.26 | $7.17 | $74.91 | $5.76 |
| Rails 002 | 2026-11-06 to 12-06 | $275.84 | $114.75 | $140.71 | $531.30 | $6.18 |
| Rails 003 | 2026-11-08 to 09 | $12.73 | $5.17 | $0 | $17.90 | $5.97 |
| Rails 004 | 2026-11-13 | $2.69 | $0.70 | $0 | $3.40 | $0.85 |
| Rails 005 | 2026-12-02 to 06 | $46.85 | $24.74 | $10.20 | $81.79 | $2.34 |
| All | | $546.04 | $282.31 | $182.21 | $1,010.56 | |

No model went unpriced. Goals 003 and 004 of crew and 002 and 005 of the Rails project were still running; their figures run to the afternoon of 2026-12-06.

**Check against `crew costs`.** `crew costs --project isaacjwilliams-crew --from 2026-11-14 --to 2026-12-06` reports Goal-lead sessions $156 and Goal leads' agents $24. Summed over the same days, crew's goal leads come to $156.45 and $24.13. Its Brief review step, $223, holds the $120.68 of reviews crew's goal leads started and the interactive lead's. For scale, the same report gives Worker sessions $2,078 and Lead sessions $278, out of $3,340.

### How goal-lead briefs fared

**How each brief was classed.**

- **Isaac-approved:** a build or fix task outside every goal, opened by the interactive lead (its `crew new` is in the lead's transcripts), which Isaac approves before dispatch.
- **Mixed:** a goal task Isaac had a hand in before dispatch, in any of these ways (a task can have several):
  - moved into a goal after he approved it: opened before its goal, or opened by the interactive lead;
  - parked, then answered by him: a parked question before its first `working` status;
  - a decision of his recorded before dispatch (a `decided` record whose call is the user's);
  - re-briefed from his notes: a Log line before dispatch that changes the brief from his note, answer or decision.
- **Goal-lead alone:** a goal task opened by its goal lead (its `crew new` is in the goal's transcripts, or, for 5 crew and 13 Rails tasks, its creation time falls within two minutes of the goal lead's requests and none of the lead's) with none of the above.

Version bumps and spikes are left out: bumps have no brief review, and spikes have no PR. Tasks whose opener no transcript shows are left out too: 3 goal tasks and 9 outside goals in crew, 17 outside goals in the Rails project. Why mixed briefs were mixed, counting each way once a task: crew 54 re-briefed, 52 decided, 20 parked, 8 moved in; Rails 61 re-briefed, 64 decided, 11 parked, 45 moved in.

The known cases land where their Logs say: the restack task behind #216 is mixed (briefed with Isaac on 2026-11-27, re-briefed for goal 004) and split after dispatch; the seven goal 004 tasks finished from Isaac's answers of 2026-12-03 (goal 004's Log, 21:10) are mixed; the five abandoned goal tasks the brief names are abandoned, four never dispatched and one closed as a duplicate of a task Isaac had asked for.

**Outcomes.** Splits are tasks abandoned after dispatch because a worker's split was taken; closed PRs are tasks abandoned with a PR; fix tasks are tasks another task's `fixes` names. Percentages are of the column the outcome can happen to: findings of findings raised, splits of tasks dispatched, closed of tasks with a PR.

crew, tasks created 2026-11-14 (goal 001's start) to 2026-12-06:

| Class | Tasks | Dispatched | Briefs reviewed | Findings taken | Split after dispatch | PRs closed unmerged | Fix tasks |
|---|---|---|---|---|---|---|---|
| Isaac-approved | 89 | 72 | 73 | 367 of 408 (90%) | 3 (4%) | 2 of 69 | 1 |
| Mixed | 73 | 41 | 65 | 403 of 410 (98%) | 10 (24%) | 2 of 36 | 0 |
| Goal-lead alone | 51 | 32 | 33 | 167 of 168 (99%) | 6 (19%) | 2 of 27 | 1 |

The Rails project, tasks created 2026-11-04 (its goal 001's start) to 2026-12-06:

| Class | Tasks | Dispatched | Briefs reviewed | Findings taken | Split after dispatch | PRs closed unmerged | Fix tasks |
|---|---|---|---|---|---|---|---|
| Isaac-approved | 51 | 32 | 31 | 145 of 168 (86%) | 0 | 0 of 32 | 0 |
| Mixed | 93 | 75 | 54 | 268 of 311 (86%) | 6 (8%) | 4 of 71 | 0 |
| Goal-lead alone | 42 | 27 | 27 | 84 of 86 (98%) | 4 (15%) | 1 of 24 | 0 |

By goal, goal-lead-alone and mixed tasks, with their splits after dispatch:

| Goal | Goal-lead alone | Mixed | Splits (alone, mixed) |
|---|---|---|---|
| crew 001 | 12 | 4 | 0, 0 |
| crew 002 | 11 | 31 | 4, 9 |
| crew 003 | 9 | 11 | 0, 0 |
| crew 004 | 19 | 27 | 2, 1 |
| Rails 001 | 9 | 4 | 0, 1 |
| Rails 002 | 3 | 77 | 1, 5 |
| Rails 003 | 0 | 3 | 0, 0 |
| Rails 004 | 4 | 0 | 0, 0 |
| Rails 005 | 26 | 9 | 3, 0 |

**What it shows.**

- A goal lead almost never declines a brief-review finding: 1 of 168 in crew, 2 of 86 in the Rails project. With Isaac, about one finding in ten is declined. The data doesn't say whether the declined ones were wrong.
- Goal briefs split after dispatch more often than Isaac-approved ones, whoever wrote them. In crew, 13 of the 16 goal splits were goal 002's, which moved crew's facts onto records in pieces that kept outgrowing `MAX_PR_LINES`. Outside goal 002, crew's goal tasks split 3 times in 31 dispatches.
- Every crew PR closed unmerged, in or out of a goal, was closed because its task was split. In the Rails project, one goal-lead-alone PR was closed because Isaac's review showed its premise was wrong; the mixed ones, after a change of plan or a split.
- Fix tasks are too few to compare: `fixes` is set only when a lead opens a fix with it, since 2026-11-16, and 23 tasks in both projects have one.
- Goal tasks are rarely the goal lead's alone. In Rails goal 002, 77 of 80 had Isaac's hand in them, through 91 notes.

**What the data can't give.** Whether a goal-lead brief costs Isaac more after dispatch: more review rounds on its PR, more must-fix findings, more worker spend, a longer time to merge. Splits and closed PRs are too few and too tied to goal 002's work to answer it. [S3](#s3-do-goal-lead-briefs-cost-more-after-dispatch) would.

### Who questions go to

Question records by whom they were asked of, all time (including those `crew migrate` turned into records):

| | crew | Rails |
|---|---|---|
| a worker's, for the user | 56 | 72 |
| a worker's, for the goal lead | 44 | 158 |
| a split, for the goal lead | 6 | 5 |
| a split, for the user | 0 | 1 |
| parked by a goal lead, for the user | 25 | 19 |
| parked by the interactive lead, for the user | 7 | 0 |
| handed on by a goal lead to the user | 6 | 34 |
| a crew nudge | 1 | 14 |

## Questions that need a spike

Each spike reads data or runs its own throwaway sessions. None may run `crew tick`, `followup`, `goal followup`, `nudge`, `dispatch` or `restack` for a measurement: with `CREW_HOME` on a copy of the ledger they still act on this machine's real sessions. A spike that replays a goal lead runs it with every `crew` command that starts, resumes or stops a session denied, or with a `crew` that only records what it was asked.

### S1. What does a goal-lead turn cost fresh, against resumed?

**The question.** At each context size, what does a goal lead's turn cost when it resumes a cold session, and when it starts fresh from its goal file, and does the fresh one do the same work?

**The answer looks like.** For 10 to 20 inputs from this machine's goal Logs (notes, workers' questions, spike reports), a fresh goal lead's turn on a copy of the goal file and its tasks as they stood then, against the resumed turn's cost in the transcripts: a table of cost by context size, and for each input whether the fresh turn ran the same `crew` commands. Where a fresh turn missed something its session held, what it was.

**What waits on it.** The threshold G1's saving uses for goal leads (it ships with the workers' hour and 100k, then moves to what S1 shows), and [D3](#d3-the-goal-leads-lifecycle): whether a goal lead can start fresh on every input.

### S2. Can a goal lead's turn run as a `claude -p` call?

**The question.** The worker state machine's spike checked `claude -p` for workers (`plans/worker-state-machine.md:1474`, "What `claude -p` does" in `plans/review-findings.md`). A goal lead differs: it starts brief-reviewer subagents and waits for them, its turns can be long, it runs with the lead's settings and guard, and it edits files in the ledger. Do those work in a `-p` call, resumed and fresh, and can the driver stop one cleanly?

**The answer looks like.** Each of those checked on a real call with a throwaway goal on a copy of the ledger, pass or fail, with what failed. How long the longest goal-lead turns on this machine ran, so the call's time limit can be set.

**What waits on it.** [D2](#d2-how-input-reaches-the-goal-lead-and-when-it-runs) and [D4](#d4-how-it-fits-the-worker-state-machine): whether goal leads move onto the driver, or keep `--bg`.

### S3. Do goal-lead briefs cost more after dispatch?

**The question.** For tasks of each class ([above](#how-goal-lead-briefs-fared)), what happened between dispatch and merge: Isaac's review rounds on the PR, must-fix and should-fix findings in automated review, worker spend, and days from dispatch to merge, each against the PR's size?

**The answer looks like.** One table a project, by class, with medians and counts, from the round, review and finding records, `crew costs`' per-task figures, and the PRs' sizes, for tasks merged since 2026-11-14.

**What waits on it.** [D5](#d5-isaacs-part-in-a-goals-briefs): whether goal-lead briefs need more of Isaac before dispatch.

### S4. How often does Isaac take a goal lead's recommendation?

**The question.** For each question a goal lead parked or handed on, did Isaac's answer take the option it recommended?

**The answer looks like.** The 44 parked and 40 handed-on questions across both projects, each marked "as recommended", "another option" or "something else", read from the question and its answer, with the share by kind of question (scope, a gate's check, closing a PR, a design choice).

**What waits on it.** [D5](#d5-isaacs-part-in-a-goals-briefs): which questions a goal lead could settle itself, and which it should keep parking.

## How goals should work after the cutover

### Two shapes for goals after the cutover

These terms below are the state machine plan's, not yet on `main`: `Blocked` is a worker waiting on an answer to its question, `PassQuestion` the wait after an automated review that didn't settle, `SplitChosen` the wait for a lead to open a split's pieces, the *driver* (`crew drive`) the crew process that runs a task's calls, `called` the record it writes before each call, and `crew release` the command that runs a stopped call again.

Both shapes let the state machine know a goal task from any other, and both let a goal lead run the way workers will. They differ in how input reaches the goal lead.

**Shape A, Isaac's idea: routed states, an inbox and a lifecycle.**

- *What changes.* The state machine routes a goal task's states to its goal lead: when a goal task reaches `Blocked`, `PassQuestion`, a split, or `done` as a spike, the move writes a message to the goal lead's inbox instead of waiting on the user. The inbox is a new record kind on the goal, which anyone can write: the machine, the interactive lead (`crew goal note`), and crew itself (a task waiting on an abandoned one, say). Each message is marked read when a goal-lead call has had it. The goal lead has a lifecycle of its own, a second machine: idle, working on its inbox, stopped, paused, retired. A goal driver runs it, much as a task's driver runs a worker.
- *What it costs.* A new record kind and its migration from `unsent_notes`, `interrupted`, `report_sent` and the `routed` records; a second machine with its own step types, moves and tests; a goal driver beside the task driver; and each move that waits on the user needs a goal-task twin that writes to the inbox instead. Roughly as big as one of the state machine's larger items, past `MAX_PR_LINES`, so two or three PRs.

**Shape B, simpler: each wait names the task's approver.**

- *What changes.* Every wait in the state machine already has someone it waits on: a question record has `for`, `PassQuestion` waits on whoever chooses "review it anyway" or "take it as it is", and `SplitChosen` on the lead who opens the pieces (`plans/worker-state-machine.md:661`). Make that one fact of the task, its *approver*: the user outside a goal, the goal lead inside one. It's a function of the task's `goal`, with no field or record of its own. The approver may hand a question on, as a goal lead does today with `crew hand-on`; from then on it waits on the user, as `WaitsOn` reads it now (`cmd/crew/questions.go:256-262`). The machine's moves stay the same for every task; only the approver they name differs. The goal lead's inbox isn't stored: it's every record waiting on it that hasn't been sent (as `goalHasInput` reads today, onto records), plus Isaac's notes as `decided` records on the goal. A wait that names the goal lead only writes the record that waits on it: it never starts a call. The goal lead runs as a call through the same driver as workers', one call at a time for each goal under a driver lock of the goal's own. The driver starts a call whenever input waits and no call is open, fresh or resumed by the same rule as a worker (G1's saving). Input that arrives during a call goes into it or into the next one, so there's no timer and no minimum batch ([D2](#d2-how-input-reaches-the-goal-lead-and-when-it-runs) says what starts the driver). Its lifecycle is the goal's status (draft, running, done, abandoned) and whether a call is open, which the driver's `called` record already says.
- *What it costs.* An approver read in the places that wait on the user (the machine's waits, `crew status`'s `waitingOf`, the tick's needs-input), a goal's notes and reports as records, and the goal lead's call on the driver. No new machine: the goal lead's call is one step, with the goal file as its memory. About one PR for the approver and records, and one for the goal lead's call, once S2 says it works.

**Weighed.** A's inbox gives one place every kind of input goes, which B gets from records that already exist and know their addressee: a question's `for`, the routed record, a crew nudge's question (`asker: crew`). A's goal machine names states B gets from the goal's status and the driver's open call. What A adds that B lacks is messages that aren't about a task, from someone other than Isaac; nothing sends one today. B keeps one rule for every task, "a wait names its approver, who may hand it on", with no twin moves for goal tasks.

**Recommendation: Shape B.** It's Isaac's idea without the parts that only restate what records already say. If something later needs to message a goal lead about no task, a `note` record on the goal covers it, and that's still B.

### D1. Whom a goal task's waits name

How a goal task's states and questions reach the goal lead instead of the user.

- **(a) As today.** Questions carry `for`; `crew tick` routes the goal lead's and marks the task `needs-input` either way; `crew status` shows every open question as the user's (G3). *Changes:* nothing. *Cost:* G3 stays.
- **(b) The task's approver (Shape B).** The machine's `Blocked`, `PassQuestion`, split and spike-report waits name the approver; `waitingOf` and the tick count only what waits on the user, which for a question is what `WaitsOn` says. *Changes:* the approver, read in those places. *Cost:* small, and it fixes G3.
- **(c) Routed into an inbox (Shape A).** *Changes and cost:* as above.

**Recommendation: (b).** Depends on the cutover: the waits it changes are the machine's steps.

### D2. How input reaches the goal lead, and when it runs

- **(a) As today.** The tick resumes the `--bg` session with what's new, once it's free. *Cost:* G1, G2, and a second way to run agents (G8).
- **(b) A driver call whenever input waits and no call is open.** The goal's driver is the same `crew drive` loop as a task's, run for the goal. It starts the goal lead's calls, one at a time.
  - *A wait only writes a record.* A wait that names the goal lead, such as a worker's question, a `PassQuestion`, a split or a spike's report, writes the record that waits on it, and nothing more. It never starts a call. Neither does a note.
  - *What starts the driver.* Whatever writes input then wakes the goal's driver: it tells the running driver over its socket, or starts one when none runs, as `crew followup` and `crew release` do for a worker's (`plans/worker-state-machine.md:211-216`). For a note, that's `crew goal note`, which already resumes an idle goal lead at once today (`cmd/crew/cmd_goal.go:261`). For a wait the machine makes, it's the task's driver, once it has committed the move. The tick starts the goal's driver for any goal with input and no call open, so input missed by those waits one tick at most. Starting the driver doesn't start a call. The driver starts one only if it finds input and no call open.
  - *How input gathers.* There's no timer and no minimum batch. When the goal lead is idle, the first input starts a call at once, holding only that input. Input that arrives while a call runs goes into it while its input is open, as a note reaches a worker's open call (`plans/worker-state-machine.md:205`). Otherwise it waits, and when the call ends the driver starts the next call with everything that waited, in one prompt. So a batch forms only while a call runs, and no wait starts a goal lead of its own.
  - *One call per goal at a time.* The tick and `crew goal note` could each find input and no call open, and each start a call. As for a task (`plans/worker-state-machine.md:167`), the goal's driver first takes a driver lock for the goal: a `flock` on a file of the goal's own under `runs/`. The file is named for the project as well as the goal, since goal IDs repeat across projects (both projects here have goals 001 to 004). Only the driver holding the lock starts a call; a second driver finds it held and exits at once. Beside the lock is the goal's socket, through which commands reach a running goal-lead call as they reach a worker's (`plans/worker-state-machine.md:211-218`): a note goes into the open call or waits for the next one, a stop ends the call, and a pause asks it to wrap up and then ends it. With no driver running, a command acts itself while holding the lock, then starts a driver. The driver checks for input while it still holds the lock, just before it exits, so input that lands as it exits waits one tick at most.
  - *Goals run in parallel.* Each goal has its own lock, so goal leads of different goals run at the same time, as workers on different tasks do. A goal's lock isn't its tasks' locks either, so a goal lead runs beside its own workers. Nothing a goal lead's call runs needs its own goal's lock: the commands it runs (`crew answer`, `crew followup`, `crew hand-on`) act on its tasks, which have locks of their own.
  - *Changes:* `goalFollowup` becomes the goal lead's call on the driver, under the goal's lock. *Cost:* S2 must pass.
- **(c) A session that stays up and waits for messages.** *Cost:* a process for each goal while it's idle, against principle 10 (small and quiet), and the goal lead is told never to wait (`agents/goal-lead.md:73`).

**Recommendation: (b), with G1's saving now as a step towards it.** Depends on the cutover and on S2.

### D3. The goal lead's lifecycle

- **(a) One long session a goal, replaced only on a change of model or settings** (today). *Cost:* G2.
- **(b) A call for each batch of input, resumed while its cache is warm, fresh once it's cold** (`coldResume`'s rule, with S1's threshold). The goal file is its memory between calls, as `agents/goal-lead.md:20` already tells it. *Changes:* G1's saving, then the call.
- **(c) Every call fresh.** *Cost:* each call rebuilds from the goal file; S1 says whether that's cheaper and whether it loses anything.

States, for (b) or (c): the goal's own status, draft, running, done, abandoned, and whether a call is open. At most one is, since only the driver holding the goal's lock starts one ([D2](#d2-how-input-reaches-the-goal-lead-and-when-it-runs)); goal leads of different goals run in parallel. Pause stops the goal lead's call as it stops a worker's. A goal that's done retires its checkout as today.

**Recommendation: (b), moving to (c) if S1 shows a fresh call does the same work for less.** (b)'s first half is G1's saving and can go now; the rest depends on the cutover.

### D4. How it fits the worker state machine

- **(a) Outside it** (the plan today, `plans/worker-state-machine.md:1023`). Goal leads keep `--bg`, the tick keeps `tickGoal`, and crew keeps two ways to run agents.
- **(b) Goal tasks name their approver, and the goal lead's call runs on the driver.** One call type for the goal lead, with its prompt and a small result (the input it handled), and the driver's stops, time limits and process groups. The goal has a driver lock and a socket of its own, as a task does, so one goal-lead call runs per goal and goals run in parallel ([D2](#d2-how-input-reaches-the-goal-lead-and-when-it-runs)). *Changes:* the approver (D1), the goal lead's call, and `report_sent`, `unsent_notes` and `interrupted` replaced by records. Agent view, `claude agents` and `claude attach` can then be dropped for goal leads too (`:1428`).
- **(c) A machine of its own for the goal lead**, with steps for intake, answering, splitting and parking. *Cost:* the goal lead's judgment split into calls crew orders, which is a redesign of the goal lead, not a fit.

**Recommendation: (b).** Depends on the cutover: it builds on the driver and the machine's waits, and S2 must pass.

### D5. Isaac's part in a goal's briefs

- **(a) As today:** the goal lead's brief review stands in for Isaac's approval; it parks what's expensive to undo.
- **(b) Isaac approves each goal task's objective in a batch**, before its brief review: one read of a list, not a review of each brief.
- **(c) The goal lead declines findings as Isaac does:** it's told to weigh each finding, not to take it by default.

**Recommendation: (a) until S3 and S4 report.** The figures show goal-lead briefs differ (they take nearly every finding and split more), not that they cost Isaac more. (c) is a line in `agents/goal-lead.md` if S3 finds taken findings made briefs worse. Doesn't depend on the cutover.

### D6. Tasks that wait on an abandoned task

Covers G4 and G6, and the proposal of 2026-11-13.

- **(a) Let a goal lead re-point `depends_on` on tasks outside its goal** that name a task it abandoned. *Cost:* widens a goal lead's reach to tasks whose plans it doesn't own.
- **(b) crew asks the approver.** When a task waits on an abandoned task, the tick asks that task's approver once, as `crew nudge` asks today (a question with `asker: crew`): the goal lead for a goal task, the user (through the interactive lead) for any other. The question names the pieces, when the abandoned task was split. *Cost:* one check in the tick and a question record; no new authority.
- **(c) A split records what replaced the task.** When a task is abandoned for pieces, a crew command records the pieces, and crew re-points what waited on the task as a lead does by hand (`agents/lead.md:142-145`): a task that depended on it now depends on every piece, a task stacked on it moves onto the last piece's branch, and a go-ahead, which names one task, goes to the last piece. Only an abandon with no pieces leaves dependents for (b). *Cost:* a record kind and the re-pointing; it fixes G4 with no wait at all, where (b) waits on whoever is asked (6 hours 43 minutes in G4).
- **(d) As today:** the goal lead logs a line for the user and waits.

**Recommendation: (c), with (b) for an abandon that names no pieces.** It doesn't depend on the cutover's shape, but it touches the tick, so it waits with the rest.

### D7. Smaller changes

- **Hold a goal's dispatches while input waits for its goal lead, and until the goal lead's turn on it ends** (G5). `goalHasInput` alone isn't enough: the tick sends the input before it dispatches (`cmd/crew/cmd_tick.go:138-145`) and marks it sent as it goes (`cmd/crew/cmd_goal.go:452`), so it can be false by dispatch time. For the same reason, whether that turn is running is read after the followup, not from the list of agents the tick takes first (`cmd/crew/cmd_tick.go:116`). *Cost:* every ready task in the goal waits for that whole turn, not just the one a note is about, since crew can't tell from a note which task it concerns; a goal lead's turn can be long ([S2](#s2-can-a-goal-leads-turn-run-as-a-claude--p-call) measures how long). A task outside a goal doesn't race this way, since the interactive lead settles a note with Isaac before it marks the task ready. Recommended; doesn't depend on the cutover.
- **Bound "review it anyway"** (G7) in the machine, for every approver: after a pass that didn't settle was reviewed anyway once, the next `PassQuestion` on that PR offers only "take it as it is" or a split. Outside a goal this binds Isaac too, so it's his call; the narrower rule is a line in `agents/goal-lead.md:66` telling the goal lead to park the second one. Nothing measured makes it urgent: it never happened twice.
- **Keep `max_in_flight` and `priority` as they are.** Isaac uses `max_in_flight` as a throttle: crew's goal Logs show 18 changes, 9 in goal 002, and goal 004 started at 0 as a hold. Only he sets priority. Nothing measured asks for a change.

### D8. What a goal costs, shown

`crew costs --goal <id>`, or a goal row, with the brief reviews its goal lead started counted to it as well as to their tasks. **Recommended once the state machine plan's item 11, costs per step, lands** (`plans/worker-state-machine.md:1329`), since it changes the same command. Not a saving in itself.

## When it happens

Isaac's timing (2026-12-06): plan and measure now; change nothing until crew's goals 003 and 004 are through, because they're the top priority and the release plan is tied to them.

| Change | When | Waits on a spike | Depends on how the cutover lands |
|---|---|---|---|
| G1's saving: one resume-or-fresh choice for workers and goal leads | **can go now**, as a cost saving | no; S1 tunes it later | no |
| S1 to S4 | after goals 003 and 004 (they're for Isaac to open) | | S2 reads the driver as it lands |
| D1 (b): waits name the approver | after the cutover | no | yes: the machine's waits |
| D2 (b), D4 (b): the goal lead's call on the driver | after the cutover | S2 | yes: the driver and the call types |
| D3: fresh or resumed calls | with D2 | S1 | yes, through D2 |
| D5: Isaac's part in goal briefs | after S3 and S4 | S3, S4 | no |
| D6 (c): a split re-points what depended on it | after goals 003 and 004 | no | no |
| D7: holding dispatch for input | after goals 003 and 004 | no | no |
| D7: bounding "review it anyway" | after the cutover | no | yes: it's a `PassQuestion` rule |
| D8: cost by goal | after the state machine plan's item 11 | no | no |
| Close the forked-session proposal | now: a ledger change, not code | no | no |
