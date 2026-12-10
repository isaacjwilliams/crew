# Architecture

This document is for anyone changing the crew, human or Claude Code. `SETUP.md` covers installing and using it. This file holds what the code can't say: the design principles, how the pieces fit together, the rules a change must keep across files, the main flows, and what crew assumes of Claude Code. The code, its comments and its tests say the rest.

## What the system is

Claude Code agents, each with a role, run on one machine at a time (principle 8). You talk to a **lead**, from a terminal: it turns your requests into briefs, dispatches each task to a **worker**, and tells you where things stand. A worker is a background session in its own git worktree and branch; it opens a PR and addresses its review. A **goal lead** does the lead's intake for each item of a goal you started, without you. Read-only reviewers check a brief before you approve it, and a PR before you read it. Agents that run on a schedule turn merged commits, and your comments on PRs that automated review had been through, into proposals, never code. Each role's file in `agents/` says what it does.

They coordinate through the **ledger**: Markdown files under `projects/` in the crew home, a clone of the person's private repo, driven by a CLI, `crew`, and pushed to that repo as they change. The crew's code is a public repo; each person's private repo is a copy of it with the ledger added.

## Design principles

These are invariants. Breaking one changes the design, not just the implementation. A change that weakens one needs the user's say first: raise it before writing the code.

1. **Nothing coordination-related touches the shared repo.**
   - No labels, comments other than the ones below, committed config, or files in the working tree. The repo belongs to other people too.
   - The only repo-side footprints are:
     - task branches pushed under `BRANCH_PREFIX`, after every commit;
     - the PRs workers open, with the Evidence list `crew hand-over` writes at the end of each one's body, unless the project follows its repo's own PR conventions (`PR_CONVENTIONS`);
     - optional one-line replies to the user's own review comments: in the thread for an inline comment, otherwise as a PR comment that quotes the one it answers;
     - one comment per pass of automated review summing it up (`crew review-summary`), which a worker edits rather than posting a second for the same pass, unless the project turns them off (`REVIEW_SUMMARY`);
     - one comment for each commit CI went red on after the worker handed its PR over, saying why and what it did (`crew ci-summary`), edited rather than posted twice for the same commit;
     - 👀 and 🚀 reactions to the user's own review comments (`crew react`): picked up, and being changed;
     - two lines in `.git/info/exclude`, which is local to the clone.
2. **The ledger is the single source of truth, it's plain text, and it's pushed to the person's private remote.**
   - Every change is committed at once and pushed in the background, normally within seconds, so another machine can take over with what this one knew. A push that fails is retried by the next commit, and by every `crew tick`.
   - Agents never rely on their conversation for state. The lead is effectively stateless: every session starts by reading the ledger.
   - That holds for a long conversation too. The lead opens a draft task once the goal is agreed and writes each decision into it as it's made; the lead and workers reread the task file after a compaction or a resume. Compaction and fresh sessions lose nothing that matters, so no conversation has to live forever.
   - Task files hold the brief, the decisions, the review rounds, a log, and the worker's identifiers.
3. **Work has identity; sessions are disposable.**
   - A task file records how to reach its worker (`worker_session`, `worker_job`, `worker_name`) and where its work lives (`worktree`, `branch`, `pr`).
   - Routing feedback is a lookup, not something the lead has to remember.
   - Any worker can be replaced by a fresh one that rebuilds context from the task file and the branch.
4. **Judgment goes in at the objective, before the code.** The lead's intake produces a brief the user approves before any code is written: one objective a single task can reach, the gates that show it's met, the facts a worker needs, and a size estimate. It says nothing about how to meet the objective. The design is the worker's, held to the project's rules (AGENTS.md, the user's CLAUDE.md, these principles), which the worker follows and automated review applies before the user reads the diff. A gate measures the objective, never a way to it, so no gate stands between a worker and a better design. `crew ready` refuses a brief that says how, and `crew dispatch` one readied before briefs left that out.
   - **Goal tasks are the exception.** For the tasks of a goal the user started, the brief review and the goal lead stand in for the user's approval of the brief, so the user's judgment reaches the work at the PR instead. A wrong objective there costs a PR the user closes, not a brief the user fixes. Parking keeps the decisions that are expensive to undo with the user: anything irreversible, anything outside the goal, and any brief-review finding the goal lead can't settle with confidence.
5. **Throughput is capped by review capacity.**
   - `MAX_WORKERS` limits concurrent sessions.
   - A goal's `max_in_flight` (`GOAL_MAX_IN_FLIGHT` unless set) limits its dispatched-but-unmerged tasks, including open PRs and every task of a stack. Goals are where work outruns review: a goal lead readies tasks with nobody watching, and a stack it builds on a wrong turn has to be undone PR by PR. The lead's own tasks need no such cap, since the user approves each dispatch.
   - `crew dispatch` enforces both under the ledger lock.
6. **The user is the only one who merges.**
   - The agent prompts say exactly what each agent may do on GitHub. For workers that is: push their own task branch (and force-push it after a rebase, with a lease, only through `crew force-push`, which pushes no other ref), open a PR, edit it (its body through `crew pr-body`, which `crew hand-over` writes), post its automated-review summary, mark it ready after its first hand-over, rerun their PR's failed CI jobs once, post what they found about red CI, and publish evidence files for their own task to the project's evidence repo with `crew evidence`. Merging stays with the user.
   - crew pushes a task's branch itself in one case: a restack after the hand-over that needs no judgment. That's a rebase git makes on its own that keeps the branch's work as it was, in a worktree with nothing uncommitted, of a branch that's the same here and on origin. crew pushes it with a lease, as `crew force-push` does, and starts a session for any other restack. It runs no checks first: CI on the PR runs them, which is why crew needs CI on a project's PRs.
   - We rely on the prompts for GitHub behaviour and don't try to parse shell commands for it; that approach can't be made complete. `deny` rules in the settings files catch the obvious mistakes (`gh pr merge`, `git push --force`, `gh run cancel`). Branch protection, where the repo allows it, is the real backstop.
   - File edits are enforced mechanically: `crew guard` checks Edit/Write paths. Bash isn't sandboxed (see [Bash](#bash-no-sandbox)). Workers run it in auto mode, the same trust you give your own sessions, and the gardener only runs its read-only allow list, `crew show memory-suggestions` among it, and `crew remember`.
7. **Project-agnostic agents, project-specific conventions.**
   - Agents live at user level (`~/.claude/agents/`).
   - Project conventions come from the repo's `AGENTS.md`/`CLAUDE.md`, which Claude Code loads automatically for every session in the repo. The lead and brief-reviewer, which run outside every repo, read it explicitly. The user's personal taste goes in `~/.claude/CLAUDE.md` or `~/.claude/rules/`.
   - Facts about a project that the user approved, and that collaborators shouldn't see or that would be lost in a merged task's Decisions, go in its project memory in the ledger (see [Project memory](#project-memory)).
   - Agent prompts should stay generic.
8. **One machine runs the crew at a time.**
   - The home's `host` file names it, and a git push claims it, so two machines can't both believe they hold it.
   - Every change to the ledger checks it, and so does everything that starts a session, so two machines never dispatch the same task. Other machines only read.
   - Moving the crew is `crew host up --take` on the new machine. Work in flight carries on there with fresh workers: sessions stay behind, but task files and pushed branches don't.
9. **Plain words.**
   - Each concept gets an ordinary word, used in its ordinary sense: lead, worker, task, goal, proposal, memory.
   - A new concept gets a word a newcomer would guess right, not a coined term or a metaphor that needs a glossary.
   - Existing terms stay, crew's own among them (ledger, brief, gardener, stack and restack, crew home, goal lead, host). This principle is for what's added.
10. **Small and quiet.**
    - crew is one Go binary on the standard library, the agent files, and plain text. The one exception is Charm's modules for `crew status`'s live view: it uses bubbletea and lipgloss, and may add bubbles. There's no database. The dependency rules are in `CLAUDE.md`, under Conventions.
    - Plain `crew` commands on timers coordinate the work, not agents supervising agents. crew starts a worker, a goal lead, the gardener or the misses agent only when there's work for it: see [`crew tick`](#crew-tick) and [Gardener](#gardener) for when. The [review eval](#review-eval) runs only when the user runs it. So a crew with no work sends no model requests of its own. For the gardener, new commits on the default branch are work, whoever made them, and so is an open proposal, which work may have made obsolete; for the misses agent, a newly merged task with the user's comments after an automated review.
    - One process stays up while the crew is idle, and it's Claude Code's: the daemon that `claude --bg` hands workers and goal leads to, which outlives them. Claude Code's docs don't say it uses the model while it waits (see [Assumptions](#assumptions-about-outside-tools)).

## How it's built

The code is the reference for what each part does: this section says how the parts fit, and the rules a change must keep that no single file shows.

### Where things are

Each command is a `cmd…` function in its own `cmd/crew/cmd_<name>.go`, and `crew help` lists them. Each setting is in `config/defaults.env`, with its default and what it does. Each kind of record is a `cmd/crew/record_<kind>.go`, and each ledger format a step in `cmd/crew/cmd_migrate.go`. `LEDGER.md` gives the ledger's files, keys, statuses and sections. Each agent's file in `agents/` says in its `description` what the role does. What the write guard promises is its Contract, `contract/guard/README.md`, and what every agent crew runs promises is `contract/agent/README.md`. `tests/README.md` says what each suite covers and how to add a test. The comments at the top of a Go file say what it's for.

### The home

A crew home is a clone of its person's private repo, which is a copy of this public one with the ledger added. crew runs from the home and reads its settings and templates there. Only the state paths, `projects/` and `reports/`, hold the ledger: crew commits only them, agents edit only them, and this repo has nothing there but `projects/.gitkeep`, so merging a new version into a home never conflicts on state. What belongs to one machine, such as its clone's path, the binary, logs and locks, is gitignored and never committed.

`bin/crew` is a short `sh` launcher, the only `crew` on `PATH`. It runs the release binary for the home's `VERSION`, downloading it the first time, so a clone works on a machine without Go. When it can't get a binary that starts, `crew guard` exits 2, so a missing binary blocks edits rather than allowing them.

`crew install` puts copies of what Claude Code, the `PATH`, fish and systemd or launchd have to find outside the home, and changes nothing the home tracks. It finds what to ship by reading the source directories, so adding a file ships it and deleting one removes it at the next run. It replaces a file by renaming a new one over it, so a running hook never reads half a file, backs up what it replaces or removes, and a second run with nothing changed does nothing. Services are installed off: `crew host up` turns them on, on the machine that runs the crew.

### The `crew` binary

Go packages on the standard library and Charm's modules for the live view: `main` (`cmd/crew`); `proc` (`cmd/crew/proc`), which finds and ends processes: those a session leaves working in a worktree, and a group that holds every process a command starts, even those that leave its session or its directory; and `agent` (`cmd/crew/agent`), the one interface through which crew will start an agent call, steer it and read what it did, with `agenttest`, a fake agent for tests. Nothing calls `agent` yet. A command returns its refusal as an error, and `crew tick` runs each of its steps as a `crew` process of its own, so a refusal skips one step and not the rest.

- **Operations:** code inside a long-lived crew process calls some commands' work directly. The comment at the top of `cmd/crew/operation.go` gives the rule such a command keeps.
- **Outside tools:** every `claude`, `gh`, `wt` and `codex` command crew runs goes through the `tools` seam (`tools.go`), so a Go test can answer for the tool.
- **Ledger files** are read afresh for every value and written at once, under the ledger lock, since agents edit them too. A rewrite writes a temporary file and renames it over the old one, so a write that fails leaves the old file whole. Records are written only by crew commands, and never changed: see `records.go`.
- **Locks** are files in the home, taken with `flock(2)` (`lock.go`). Go opens files close-on-exec, so the sessions crew starts never hold one. No lock is held while a worktree is made, since Worktrunk hooks can take minutes.
- **One machine at a time:** every change to the ledger checks the lease after it takes the lock, and so does everything that starts a session (`lease.go`).
- **Each system** has its own files for what runs its tools (`_linux.go`, `_darwin.go`), and the parsing and choices around them are shared, so `go test` on Linux covers them.

### Sessions

Every session crew starts for a project gets its project and the home in the `env` of its `--settings`, never from the environment crew runs in, since one Claude Code daemon serves every project's background sessions at once. crew sets them last, so a project's own `worker-settings.json` can't change them; it can only add.

A resumed session keeps the instructions and settings it started with. A session's fingerprint is a hash of what a fresh session would load, from crew's agent files and settings to the plugins and skills the user has installed. When the fingerprint changes, or the model or effort does, crew starts a worker or goal lead fresh, instead of resuming it, the next time it has something for it.

crew never resumes a session whose process is still open and busy, and never starts a fresh one beside it: a resume would start a copy, and a fresh session would work beside the old one in the same directory.

A failed listing of the sessions is never read as nothing running. When `claude agents` fails, or lists what crew can't read, no command starts, resumes, stops or removes a session, removes a worktree or counts the workers by it: each says the listing failed and changes nothing. `crew status` says the count of workers is unknown.

### The write guard

`crew guard` checks the path of every Edit, Write and NotebookEdit call by the lead, goal leads, workers and the gardener. Its Contract says what it allows. It only ever errs toward blocking: when it can't work out where a path leads, it blocks.

The hook is in two places. The agent file's hook runs only while that agent runs, so it doesn't guard a subagent's edits. The settings file's hook does, since settings hooks fire for subagents' tool calls too. The agent file's copy stays for a session started without its settings file.

The lead and the implementer have no `tools:` allowlist, so they can start any general subagent. An allowlist can name MCP servers only one by one, so it would hide every repo's servers or show one repo's to all. Their settings deny the crew's own agents, and the agent types no role uses.

### Bash: no sandbox

No crew session runs in Claude Code's sandbox. It was tried and dropped. On Linux it gives sandboxed commands their own network, so test suites that need a local database or cache couldn't reach it. Exempting those commands depended on how the agent phrased them. And an exempt test runner runs code the worker wrote, so little protection was left. Wrapping a worker in a sandbox of crew's own doesn't work either: `claude --bg` hands the session to Claude Code's daemon, so it isn't a child of the command crew runs.

Bash is governed instead by the permission mode, which is auto by default for the lead and workers (`LEAD_PERMISSION_MODE`, `WORKER_PERMISSION_MODE`), as in your own sessions; by the `allow` and `deny` rules in the settings files; and by the agent prompts. The network is left open: a background session has nobody to answer a network prompt. `crew observe` runs with `readonly-settings.json` and no prompts, and the gardener and the misses agent with `gardener-settings.json`, which adds `crew remember`, so a command their list doesn't cover is denied. The read-only reviewers aren't held to a list. `crew review-eval`'s runs in auto mode with `readonly-settings.json`, so the classifier decides what the list doesn't cover, and the reviewer, casual observer and brief reviewer run in the mode of the worker or lead that starts them, with its rules. Their prompts keep them read-only. An allow rule's `*` goes after the subcommand, never before it: `Bash(git -C * show *)` would also approve `git -C . -c core.pager=<program> show`. An allow rule also approves every option its command takes, so a command with an option that writes a file or runs a program gets an exact rule instead (`Bash(sort -rn)`, `Bash(git fetch origin)`), or a deny rule for that option (`Bash(git log *--output*)`, `Bash(git grep -*)`). A force push is never allowed: no rule can tell a push of the worker's own branch from one that names another ref too, so workers force-push through `crew force-push`, which names the ref itself, and the leads' settings deny it. `permissions_test.go` matches each session's rules, as crew builds them, against such commands and against the ones agents are told to run.

### Agreements between files

Some files depend on each other where no compiler sees it: wording one writes and another matches, a field one writes and another reads, the shape of what an outside tool prints. When you change one side, find and change every other side. Each is kept in one of these ways:

- a test that fails when the sides disagree: `tests/guard.sh` checks the agent prompts against crew and the settings, and the Go tests check the ledger's statuses, kinds and tiers against `LEDGER.md`, and the gardener's cleanup proposals against `crew promote`, and the proposals it closes or pairs against `crew proposals` and `crew status`;
- for an outside tool, a fake in `cmd/crew/fakes_test.go` or a stub in `tests/stubs/` that prints what the tool prints, and the assumption about it in [Assumptions](#assumptions-about-outside-tools);
- a comment at a side that names the other sides.

A new one gets a test, or a comment at each side naming the others.

These aren't the Contract, which states what one component promises and ties each promise to a test (`contract/`).

## Main flows

Each flow says who does what, in what order, and why. How each step is done is in the code of the command that does it, its help and its tests, and in the agents' own instructions; this section doesn't repeat it. It names crew's commands, since they're what the user and the agents run, but not the code behind them.

### Intake and dispatch

The user talks to a **lead**, a session of its own outside every repo, for one project or for all of them. It runs on the user's machine rather than as a cloud session: cloud sessions load no user-level agents or plugins, run on throwaway machines and can't start background sessions. Once the user and the lead agree on what a piece of work is for, the lead opens a draft task and writes each point into it as it's agreed, so nothing that matters lives only in the conversation (principle 2).

The lead reads the code in a checkout of its own and writes the brief: the user's words, one objective a single task can reach, the gates that show it's met, the facts a worker needs that the code doesn't make obvious, a risk tier and a size estimate. It says nothing about how to meet the objective (principle 4). It picks the task's kind: a build, a fix for a defect live in production, a refine for any other change to existing work, or a spike that tries a path. Anything the objective or the gates rest on that nobody has checked becomes an item still to learn (see [Spikes](#spikes)). A plan past the size limit, or one holding two concerns that would be reviewed for different things, becomes several tasks before any of them is ready.

Before the user approves a brief, the lead has the brief reviewer read it in the background, given the task file and nothing else, so its read doesn't lean on the conversation. It asks whether the objective and the gates will get the user's problem solved, and never proposes a design. The lead settles what it can in the brief and raises the rest with the user. On the user's word, crew marks the task ready, refusing a brief that lacks what its kind needs, says how to do the work, or still has an item to learn.

Dispatch starts a worker. The lead dispatches a task on the user's word, and `crew tick` dispatches a goal's ready tasks and any task the user gave a go-ahead for (see [`crew tick`](#crew-tick)). crew checks that the task can go: each task it needs is merged or done, or below it in its stack and handed over (see Stacked tasks; an abandoned one holds it back for good), the project isn't paused, and there's room under the cap on workers and the goal's cap on work in flight (principle 5). It makes a worktree on a new branch from the base as origin has it, with the project's worktree tool, which may run the repo's own setup hooks. Setting up can take minutes, so the checks run again under the ledger lock once it's done. Then crew starts the worker as a background Claude Code session in the worktree, waits until Claude Code lists it with a session, and records in the task how to reach it (principle 3). A launch that fails records nothing.

The size limit is checked three times: at intake, where the brief's size is the lead's estimate and the brief reviewer checks it against the code; by the worker on its real diff before it opens a PR; and again when its automated review doesn't converge (below).

### Worker first run

The worker builds its context from the task file and the code, never from the lead's conversation. It commits in logical steps and pushes after each one, so its work is never only on one machine. Before it changes code that no test covers, it first commits tests that pin what the code does now, so the PR's diff shows what changed. A fix's worker first commits a test that reproduces the defect and fails.

Several later steps read the whole branch and cost a lot, so before each one the worker checks its base with `crew check-base`. If its parent moved or merged, or the lead moved the task to another base, the check gives it the commands to move the branch and the PR, and the worker runs them in its own session and carries on. A review of commits that a rebase then replaced would have to be paid for again. Before the first hand-over this is the worker's job, not a restack's: a fresh restack session would take over from a session in the middle of its own work, so `crew tick` and `crew restack` leave such a task alone and say why.

When the task asks for a review before the PR (always, for a high-risk task), the worker first simplifies its own diff, with review agents on a cheaper model, and keeps only what stays inside its change. Then it checks the branch's size once: past the limit, it proposes smaller pieces and asks, rather than open a PR too big to review well. When the task asks for that review, a casual observer reads the diff cold, knowing only what the change is for, as a teammate skimming the PR would. The worker fixes the findings that are right, asks about any whose fix would cross a bound of the brief or the project's rules, and records the ones it declines with its reasons, which go to the user with the PR. A high-risk task's worker also runs a security review.

For each gate, the worker runs what shows it holds and records the command and its output through crew, naming the commit it ran on. Screenshots and other files a reviewer should open never go onto the branch: they go to the project's evidence repo, when it has one. Then it opens its PR as a draft, unless the task wants none, its body built from the task and recorded with `crew pr-body`, all but the Evidence.

**Automated review.** Unless the project turns it off, or the lead did for a task that isn't high risk, the worker reviews its own PR before the user does. Independent reviewers read the change cold from a briefing: the reviewer agent and, when the project turns it on, Codex. Each writes its findings before it sees earlier reviews, and the two answer each other's findings in rebuttal rounds. The worker checks every finding against the code, records the review through crew (which numbers it) and writes it out in the task for people to read, and acts on each finding by its agreed severity: it fixes defects in the PR, writes a proposal for a later fix outside the PR's lines, and leaves for the user anything the reviewers dispute, anything whose fix would cross a bound, and a verdict that flipped since an earlier review. A finding already left for the user stays with them when it comes back, so the reviews don't argue it again. A later review reads only the commits since the last one. The worker reviews again until a review needs no fix, up to the project's limit for a pass, then posts one summary comment for the pass. Which reviews make up a pass is worked out from the task's record each time, never stored. A pass that ends with fixes still unreviewed asks the user rather than run past the limit: split the branch, review it anyway, or take it as it is. The user can ask for another pass later, in a review round.

**Hand-over.** `crew hand-over` is the only way into `pr-open`, so every time a task gets there, after its first run, a review round or a restack, crew checks the branch as it is then. crew decides from the evidence records alone, never from what's typed in the task: each gate needs evidence recorded that names a commit still holding the branch's own work. A restack, or a merge of the base without conflicts, keeps that work as it was, so the evidence stays good. Any other change makes all of it stale. Evidence recorded as not run counts only for a check the user made theirs, and a high-risk task needs its security review recorded. The first hand-over also refuses a branch that's off its base and a PR that targets another branch, with the commands that fix them, and an automated review that read other commits than the branch now holds. Once nothing refuses, hand-over writes the PR's whole body: the part the worker recorded with `crew pr-body`, then an Evidence item for each gate from its newest record. So the list on the PR always matches the records, and crew never reads a PR body back. When the task asks for a ready PR, the worker marks it ready after its first hand-over and never after a later one, since by then the user may have made it a draft again.

**Risk.** The tier is the lead's call at intake. crew only raises it: when the branch changes a file that matches the project's sensitive paths, it becomes high, at every hand-over and every sync. A high-risk task needs a security review before it hands over, and automated review can't be off for it: whether it's off is worked out from the tier each time rather than stored, so a raise turns it back on with nothing else to change. After the hand-over a raise can't refuse anything, so `crew status` says the security review is missing and the lead sends the worker back. Nothing lowers a tier. `crew status` lists each project's open PRs awaiting review with the cheapest look first, by tier.

The task file holds the whole state of the loop, so a worker resumed or compacted in the middle carries on from it. A blocked worker asks its question through crew, which lists it under Open questions; then the worker marks the task as waiting on input and ends its turn with the question.

### Spikes

A draft whose objective or gates rest on something nobody has checked keeps each such question as an item still to learn, and crew won't mark it ready until every item is settled. A **spike** answers one by trying a path. It's a task of its own that informs the draft, with a time box and gates that say what would answer the question. It's opened for one item, and crew records that tie beside the item, in the draft's records, so whoever reads a spike's report or its row in status knows which question it answers.

A spike leaves nothing in the shared repo. Its worker commits only locally, never pushes, and opens no PR: its code is thrown away, and its report in the task file is what lasts, written for people. It records its conclusion in a line with crew, and its hand-over checks that the conclusion is there and that nothing is left uncommitted, since cleanup skips a worktree with changes, then marks it done. The latest conclusion stands, and a done spike's can't change, so what its reader is sent is the one that stands. Because it never pushes, a spike takes no part in stacks: a restack pushes the branch, and a task stacked on it would wait for a branch that never reaches origin. Nor does crew look for a spike's PR: one under its branch's name would be an old one, and could mark it merged. A plain dependency on one clears once it's done. Spikes count toward a goal's cap while they run, since the cap is about work in flight (principle 5).

In a goal, crew sends the goal lead each spike's conclusion once. Outside one, `crew status` shows a draft's open items and its spikes on its row. Whoever owns the draft, the lead or the goal lead, puts the conclusions side by side and settles the item: workers never edit other tasks, and weighing several answers is a judgment.

A done spike stays in `crew status`, waiting on the user like a PR to review, until a lead dismisses it with `crew dismiss`: its report may hold something the user should hear even once its item is settled. A lead dismisses it once the report has been talked over with the user, or used to settle the draft's item. Nothing else dismisses one, so a spike leaves status only on a lead's call. Dismissal is a record of its own rather than a status, since done already means the conclusion is recorded, and it changes nothing else: the goal lead is still sent the conclusion once, and the draft's row still lists the spike as done.

### Fixes

A **fix** is a build for a defect live in production. Its task also names the merged task that caused the defect, or says it's unknown, and the check that should have caught it, from a short fixed list rather than free text, so that a later count can trace each fix to where the defect came in and which check missed it. Its worker commits a failing test that reproduces the defect before the fix, and its evidence shows both runs. crew doesn't check the order of the commits: it can't tell a test from a fix in an arbitrary repo, so the evidence is what the user checks.

### Review feedback

The user reviews on GitHub. `crew feedback`, which `crew tick` runs whenever a PR has changed, turns the user's own comments since it last read into a review round in the task file. Comments from collaborators with write access become open questions for the user instead, since only the user directs the work. It skips everyone else's, its own replies, and comments in reviews still pending.

`crew followup` sends the worker its unsent rounds once its turn has ended: delivering a message mid-turn takes something only a Claude session can do. It resumes the worker's own session when it can, and starts a fresh worker in its place when resuming would be wrong or wasteful: when what a worker loads (its instructions, its settings) has changed since it started, when the task's model or effort has, or when the session has been idle for over an hour with a big context. The prompt cache lasts an hour, so resuming a cold session writes its whole context again, and past about 100k tokens a fresh worker reading the task file costs less. A resume that fails also starts a fresh worker. A fresh worker is told to start from the rounds and the brief's bounds, and from any uncommitted work it finds.

The worker reacts to each comment, 👀 when it picks the round up and 🚀 when it starts changing code for a comment, so the user sees on GitHub where each stands. It deals first with a conflict with its base, then with red CI, so the comments are addressed on a branch that merges and passes. It adds commits rather than rewriting what the user has seen, replies to each comment in a line or two when told to, and hands over again.

Some rounds crew writes itself. Red CI on a handed-over PR becomes a round (`crew ci-fix`): the worker fixes it if its branch caused it, and otherwise reruns the failed jobs once and leaves the rest to a person, saying on the PR what it found. After a set number of rounds the branch caused, crew stops sending them and asks the user instead. A PR that stops merging cleanly into its base becomes a round too (`crew catch-up`), and the worker merges the base in. The user asks for another pass of automated review with `crew review`, or with a PR comment that says only "crew review".

### Stacked tasks

A task is **stacked** when its base is another task's branch; that task is its parent. Nothing else records the relationship, so it can never disagree with the base, and moving a task onto another base is one change. A task **needs** the tasks its `depends_on` names and its parent; it's **on** its parent and comes **after** the rest. Dispatch combines the two: a task it needs lets it go once it's merged, or once it's below it in its own stack and has handed over for the first time, so the task builds on work that has finished its first run, not work still being written. When a task is split, `crew split` puts the pieces where it was in these terms: each piece needs what it needed, a task that needed it needs every piece, one on it is on the last piece, and a go-ahead on it waits for every piece. Nothing else has to know a split happened. It records the parent's newest commit in the task's branch as the point where a later rebase cuts. The PR targets the parent's branch, so it shows only the task's own commits.

Whether a task needs a restack is worked out from git each time, never stored: it does when its parent merged or was abandoned, or when the parent's branch on origin has commits the task's branch lacks. The cut point is kept for as long as the task's branch contains it, since after a squash merge or a rebase of the parent, git's merge base falls back to before the parent's work. Whether the PR needs retargeting, because it points at another branch than the task's base, is a question of its own, so a parent whose PR points the wrong way never holds back its child's rebase. crew never rebases a task that isn't stacked.

After the hand-over, `crew tick` restacks, bottom-up, a task whose worker is idle. `crew sync` reports what needs a restack but never does one. When nothing needs judgment, crew does the restack itself, with no session: it rebases only the task's own commits in its worktree, force-pushes them with a lease, and only then records the new base and retargets the PR. The worker stays the one on record, so the next round resumes its session. CI on the PR runs the checks a session would have run. crew moves the branch here, and records the new base, only once origin has the rebase, so a restack whose push GitHub refused still shows as needed, and a later tick tries again. crew keeps what git said, and `crew status` shows it. The ticks are counted from the first refusal since a push last went through, the parent moving meanwhile or not, whether a tick tried the push or not: from the 10th on, a push git refuses again starts a session with what git said, so a push refused every time doesn't loop. A push runs the repo's pre-push hooks, which may take minutes, so crew lets go of the ledger lock while it pushes and while GitHub retargets the PR, and other commands carry on meanwhile. A restack record, written before the rebase starts, says what crew is doing: no session starts in the worktree while it's open, a task abandoned, set back or moved meanwhile gets no new base, and `crew sync` leaves its `base_sha` alone. When crew is stopped partway, killed say, the next tick finishes the restack from that record: once origin has the rebase, with no second push; before that, by giving it up, so the restack is still due. One crew command works in a task's worktree at a time: a restack, a cleanup, or a dispatch or followup until the session it starts is recorded. A command that finds another at work there waits for a later tick. A restack that needs judgment (the rebase conflicts or would drop a merge commit's change, the worktree holds uncommitted changes or is off its branch, the branch here and origin's disagree, or git has refused the push for 10 ticks) starts a fresh session on Sonnet that takes over as the task's worker. It gets the rebase and push to run, a line saying what it faces, and the task file's path, and nothing else: an unsent round waits for the next followup, which starts a fresh worker on the task's model. Resuming the worker's own conversation cost far more than the rebase, mostly to reread a long context. Its worker, too, pushes before it retargets the PR and records the new base. A PR that needs a retarget and no rebase crew retargets itself, with `gh pr edit --base` and no session, whether or not its worker is busy: it touches no branch and no worktree. Nothing restacks a whole stack at once: the task above needs its own restack only once the one below has pushed.

### Sync and cleanup

`crew sync` reads each task's PR from GitHub, finding it by its branch when the task doesn't name one yet: its state, the branch it targets, when it last changed, its CI and whether it merges cleanly. It marks a task merged when GitHub says so. Then it raises the risk of any branch that touches a sensitive path, and reports stacks that need a restack and PRs that need retargeting. A project it can't read, one with no clone on this machine say, holds up no other.

`crew cleanup` removes a finished task's worktree. It stops the worker first, so it doesn't carry on in a deleted directory, and removes it from Claude Code's list of sessions. Then it ends any background process still running in the worktree, a dev server say, which outlives the worker and would keep its port; a process with a terminal is the user's own, and is left alone. It removes the worktree with the project's worktree tool, so the repo's own remove hooks run, and deletes the local branch only once the work is delivered: merged, or a spike that's done. Stopping the worker, the processes and the hooks can each take minutes, so it does them without the ledger lock, holding only the task's worktree lock: no session starts there meanwhile, and other commands carry on. It reads the task again after the worker stops, and takes the ledger lock only to record what it did, from the task as it is then: a task set back meanwhile keeps its branch, and a worktree made again by hand stays, recorded. A worktree that has to stay, because of uncommitted changes or a worker that won't stop, is reported once with why. Cleaning up a merged parent is safe while tasks are stacked on it: their branches hold its commits, and a restack cuts at the point their task recorded.

### `crew tick`

`crew tick` is one pass over every project, or over one with `--project`, run by a timer every three minutes, by the lead, or by hand. Only one runs at a time. Each of its steps is a `crew` command run as a process of its own, so a step that refuses skips itself and not the rest. It prints a line for each thing it did and each thing it held back, with why, and nothing otherwise. A bare tick ticks every project, whatever `CREW_PROJECT` or the current directory says, so a one-project lead's tick still ticks them all.

It starts with two gates, run in its own process because they decide whether the tick does anything at all: if another machine has taken the lease, this one stands down (see [Hosting and failover](#hosting-and-failover)), and if this machine doesn't hold the lease, the tick stops. Then it syncs every project in its scope with GitHub and rebuilds the MCP servers' files. For each task it cleans up the finished, turns new comments, red CI and conflicts into rounds, gives a task that moved here from another machine a fresh worker, sends unsent rounds and carry-on notes to idle workers, nudges a worker that stalled, restacks and retargets, and marks a task with an open question as waiting on input. For each running goal it sends the goal lead what's new and closes a goal whose tasks are all finished. It dispatches last, and finally pushes the ledger in case a background push missed something.

**One rule for "waiting on you":** a task whose worker is idle and that has an open question waits on input. crew clears that only for a question it asked itself; whoever answers any other question sets the status back.

**A worker whose turn ended mid-task is nudged once.** A worker waiting on the user says so with a question, so a turn that ended with the task still in progress, no question asked and the transcript quiet for eight minutes, ended by mistake. The quiet time is there because a worker the user is talking to directly ends its turn after every reply. A worker waiting on background work of its own, a long command or a subagent, isn't stalled however long that takes, and its row in `crew status` says what it's waiting on. A stalled worker is resumed once with a note to carry on. After that only a new commit or a change of status counts as progress, since a worker could answer every nudge with a line in its Log, and a second stall becomes a question for the lead. crew settles its own nudge question once the worker moves on.

**Only changed PRs are read.** A PR's last-changed time from the sync decides whether feedback reads it, so a quiet PR costs one API call a tick instead of four.

**Nothing is sent twice.** Each round, restack, nudge, red build and conflict is recorded when it's sent, and checked before the next, so a worker that couldn't act on one isn't sent it again in a loop. A retarget crew makes itself is recorded once GitHub has taken it, so one GitHub refused is tried again on the next tick.

**CI and conflicts are the worker's own business until it hands over.** A red build while the worker is still at it, or before a rerun ends, isn't sent. After the hand-over, a conflict with the base is resolved by merging the base in, never by a rebase, so the commits the user may have reviewed stay as they were. A stacked task's conflicts are a restack's. crew reads the PR afresh before it acts on either, and takes the base's commit from origin, since what GitHub reports as the base can lag behind it.

**Dispatch comes last.** Rounds and restack sessions wake workers without counting the cap on workers, and a cleanup can stop one, so dispatching after them means the count sees what this tick already did. The cap is a soft limit: a round sent while every slot is taken puts the crew over it until that worker's turn ends.

**Priority orders the dispatch** across every goal and project, since the cap on workers counts them all: a free slot goes to the highest-priority task that its caps and dependencies let through. A task held back doesn't hold back those after it.

**Outside a goal, tick dispatches only on a go-ahead**, the user's word to start a task once one or more others reach a given status. The lead records it and never has to watch for the moment. It's met once each of the others has reached that status, even if it went past it between two ticks. It lasts only while the task is ready, so a task sent back to draft and made ready again needs a new word, and dispatch checks it again once the worktree is set up, so a go-ahead withdrawn meanwhile starts nothing.

**A paused project gets nothing new** (see [Pausing](#pausing)): the steps that would start a session are held back, and the ones that only record still run.

**A failed listing of the sessions holds back what goes by them** (see [Sessions](#sessions)): the tick still syncs, rebuilds the MCP servers' files and records comments, red CI and conflicts as rounds, and says for each project that it sent, cleaned up, marked and dispatched nothing, and why. A machine standing down still stands down, and warns that it stopped none of its sessions.

### What the lead hears

A lead hears, with each message the user sends it, what crew did since the previous one and what `crew tick` is holding back. It doesn't have to run a tick or ask. crew writes a timed line of news for each thing a tick does, and for each status a worker or goal lead sets and each hand-over; each tick also replaces the list of what it held back, and a tick scoped to one project replaces only that project's part of it. A hook on each lead's prompts prints what's new for that session.

Each session keeps its own record of what it has been told, so two leads each hear everything, and a session hears nothing from before it started. Writing and reading the news take the same lock, so no line lands behind a time a session has already passed. A held-back line is told once while it's held back, and again only if its reason changes or it's held back again later. Each lead hears its own scope, one project or all; only leads hear it, and the lead's own changes aren't news to it. When the news doesn't fit in what Claude Code passes on from a hook, the oldest lines are left out, with a line saying where to read them. News is this machine's own, not part of the ledger: after the lease moves, the new machine's leads hear only what happened there.

### Goals

The user hands the crew a **goal**, a list of items or a column on the project's tracker, and a **goal lead** works through it without them. The lead stays the user's interface to everything, goal leads included. The user and the lead agree what the goal is for, where its items come from and what bounds it; the lead writes the user's words into a goal file, and on their go-ahead starts the goal lead as a background session in a checkout of its own.

Like a task file, the goal file is the goal lead's record, so the session can be replaced. The goal lead does the lead's intake for every item, to the same standard, brief review included, and marks each task ready. An item it can't settle with confidence it parks: it leaves the task a draft with a question for the user, and the rest of the goal carries on. `crew tick` dispatches the goal's ready tasks as the caps allow, and resumes the goal lead, once it's free, with what's new: the user's notes, its workers' questions, its spikes' conclusions. Each is sent once, and a question the goal lead handed on to the user isn't sent to it again. The goal lead works one turn per input and never polls. It doesn't count toward the cap on workers; what it produces is capped where it reaches the user, by the goal's cap on work in flight. When every task is finished, crew closes the goal; ending a goal stops its goal lead and removes its checkout, and leaves its tasks alone. A note to a done goal reopens it, and an abandoned goal's ready tasks are the lead's to dispatch.

A task can wait on another in a different project, for a dependency or a go-ahead, and crew holds and releases it the same way. Stacks never cross projects. `crew status` works out what holds each task back with the same code the tick dispatches with, so the two agree on dependencies, caps and order.

Items come from wherever the goal says. From an external tracker, the goal lead reads them with the tools its session has and changes nothing there; how to reach a project's tracker belongs in that project's own instructions, never in crew.

### Gardener

Once a week a timer runs two agents over each project, one after the other, each from where it last stopped, so one failing doesn't hold back the other. The **gardener** reads the commits that reached the default branch since its last run, whoever made them, and turns what it finds into at most three refactor proposals. It also groups the open nits, proposals for small polish, that share an area and a kind into cleanup proposals, a task's worth each, so a week's nits come back as one task rather than one by one. A cleanup names its nits, so a nit is grouped once whatever becomes of the cleanup. And it reads every open proposal, whoever wrote it, against the code and the ledger, and closes each one that's done or superseded as `obsolete`, with the evidence in its Log, so the open list holds only live ideas. It never closes one for repeating another: it names the pair, for the lead to settle with the user. The **misses agent** reads the user's comments on merged PRs that automated review had already been through, each named in its prompt so it doesn't sort one twice, sorts each as a miss or not, and proposes a fix at the source: the repo's instructions, a lint rule, the user's taste file or crew's review rubric. Both read a checkout of the default branch made with plain git, since they only read and don't need the project's worktree setup. Neither starts a session when there's nothing new (for the gardener, no new commits and no open proposal), and each moves its mark forward only when its run succeeds.

### Review eval

`crew review-eval` reruns the reviewer on code automated review once passed and the user then found something in, and reports which of those misses it finds now. The user runs it by hand after changing the rubric, the reviewer's instructions or its model; crew never starts it, since each case costs a review.

The test set is derived from the ledger each time, never stored: each comment the user made after an automated review on a merged task, and each fix that names that task, is a case. Each case's review is rerun at the head it reviewed, from a briefing that holds only what existed when it ran, since anything later could hold the miss itself. The PR's description isn't kept as it was then, so the briefing leaves it out. A separate judge, with no tools and away from any repo, reads the miss and the reviewer's report and says whether it was found. The report compares the run with the project's last full run on the cases both judged, since the set grows as tasks merge and totals alone wouldn't compare. A run stops if the project is paused, or the rubric or the reviewer changes under it, which catches an upgrade even when its pause starts and ends inside one review.

### Proposals

A **proposal** is an idea worth keeping that isn't a task yet: a gardener refactor, a misses agent's fix at the source, or anything the user, a lead or a worker wants written down. Every source writes the same shape, naming who wrote it and, optionally, the condition that would make it worth acting on. `crew status` only counts the open ones, so they don't look like work in progress. The lead reads the open ones at intake and raises any that touch the task. Promoting one makes a draft task whose context says where the idea came from, and promoting a cleanup takes up its nits with it, so they leave the open list naming the task; a proposal accepted for a task stays linked to it, so it can't quietly lose the task it became. crew can't tell a lead from a worker, so that check catches mistakes rather than locks the file.

### Project memory

A project's **memory** is a file in the ledger of durable facts about the project that the user approved and every agent working on it should know: mostly settled domain decisions that outlive their task, and private facts collaborators shouldn't see. It isn't status, work, the repo's conventions or the user's taste. Claude Code's own memory can't do this job: it's kept per repository, so the lead and the brief reviewer, which run outside every repo, would never see it, and nobody reviews what goes into it.

Agents suggest facts with `crew remember`; the lead asks the user, and only the lead writes the file, on their say-so. Every session loads the whole file through a hook that runs at its start, resume and compaction, so it always has the memory as it is then; an instruction in a launch prompt would load only if the agent obeyed it, and a file passed as the system prompt would leave a resumed session on its old copy. A lead for every project has no one project's memory to load, and the brief reviewer, a subagent, gets no session-start hook, so both read a project's memory with a command instead, as their instructions say. The casual observer gets none on purpose: its value is the read of a teammate who knows little. The file is kept under what Claude Code passes on from a hook; past that, the hook tells the agent to read the file.

### MCP servers for one project

A project's own MCP servers, its tracker say, go in a file in the project's folder in the ledger. The repo's own MCP config doesn't fit, since collaborators see it and the lead, which doesn't run in the repo, never reads it; nor does the user's, which reaches every session in every project.

crew fills in each server's secrets from the project's settings, never from the environment, so a worker the timer starts gets what one started from the user's shell gets, and no secret goes on a command line. It names each server for its project, so names can't clash between projects and one permission rule works in every kind of session. It rebuilds the project's file before every launch, resumes included, and passes it to every worker and goal lead whether or not the project has servers yet, so one added later reaches sessions already running; a project that drops its servers gets an empty file, which a resumed session can still load. Leads load every project's servers from their own folder, and a lead for one project switches the others off by name. A project whose config is broken has its launches refused, naming the file, and holds up no other project.

### Public and private repos

crew's code is a public repo with no state in it. The person clones it, and `crew setup` makes the clone their crew home: it turns off pushing to it, so a ledger can never reach the public repo, creates the person's private repo as the home's origin, commits their settings there and claims the lease. Another of the person's machines clones the private repo and claims the lease when it takes over.

### Hosting and failover

One machine runs the crew at a time (principle 8). Claiming the lease means installing crew, writing this machine's name into the home's host file and pushing it; a rejected push means another machine moved first, so the claim is dropped. A lease another machine holds is taken only on purpose. The new machine then clones each project it lacks, has the user accept Claude Code's trust prompt for the work folder, since background sessions can't show it, and turns on its timers.

Every change to the ledger checks that this machine holds the lease, and every commit pushes in the background. When another machine takes the lease, this one's next push is rejected, and from then on it refuses every change. Its next tick stands down: it stops its sessions, keeps on a branch of its own whatever origin lacks, resets the home to origin, and turns its timers off last, so a stand-down that fails on the way is tried again by the next tick. On the new machine, a task in progress whose worker and worktree aren't there gets a fresh worker, and its worktree is made again from its pushed branch, or from its base if it never pushed. Handing over on purpose is refused while a task has unpushed commits; then it stops everything, pushes, and empties the lease, so the next machine needs no force.

Losing a machine loses little: the ledger is pushed seconds after each change, and workers push their branch after every commit. Session transcripts stay behind, which is why a moved task gets a fresh worker (principle 3).

### Pausing

`crew pause` stops new work on a project, or on every one, without losing work in progress. Its mark is in the ledger, so it's pushed and holds on whichever machine runs the crew. Nothing starts a session for a paused project: every command that would checks before its first side effect and again under the ledger lock, so a pause written in between still holds. The gardener skips the project, and a review eval waits. The user's own lead sessions are untouched.

A worker or goal lead in the middle of a turn is marked interrupted, and a hook that runs after each of its tool calls tells it to record where it is and end its turn. A session is marked interrupted before the wait, so a pause cut short still records it; so is one the pause stops while idle, since it may have been waiting on a background review that the stop ends. After a wrap-up time of about one tick, crew stops any still at work; forcing the pause stops them all at once. Stopping a session also ends the background processes it left in its worktree. The wait holds no lock, so workers can write where they stopped, and the stop takes the lock and stops only sessions whose project is still paused, so a resume during the wait lets them carry on. A failed listing of Claude Code's sessions is never read as nothing running. When the project resumes, the next tick tells each interrupted session to carry on.

Only workers and goal leads get the hook. A lead that ran the pause would be told to stop itself, and the gardener has nowhere to record where it stopped, so an early end would look like a finished review and move its mark past what it didn't read. A pause made by an upgrade is marked as the upgrade's, and the upgrade lifts only its own, so the user's pause outlasts an upgrade.

### Upgrading

A home moves only from release to release, so its agents' instructions and its binary always come from the same version. `crew upgrade` finds the newest release, fetches its binary first, refusing with nothing changed if the release isn't built yet, and asks the user to confirm, saying which sessions are mid-turn: the user chose a confirmation over refusing, or offering to wrap up, while sessions work. Then it pauses every project, so no session is mid-turn when the new version is merged, merges the release, installs it and migrates the ledger, and resumes the projects it paused. It knows its pause by the mark, not by memory, so marks a run cut short leaves are lifted by the next run. Once the merge has begun, the crew stays paused until the release is installed and the ledger migrated: after a conflict, git takes no ledger commit until the merge is settled, and sessions resumed on a half-installed release would act on the wrong instructions. Run again, the upgrade finds the release already merged, installs it and lifts the marks.

A session keeps the instructions and settings it started with. So after an upgrade, crew starts a worker or goal lead fresh, not resumed, the next time it has something for one whose instructions or settings changed; it rebuilds from its task or goal file. The user's own lead sessions are theirs, so crew never restarts one: a hook tells the lead its instructions changed, and the lead tells the user to start a new one.

Releases are made in the public repo, when the user pushes a version tag on a version bump's merge commit. The release workflow waits for the tests that the push to the default branch already ran on that commit, running them itself only when there's no such run, then builds the binaries for Linux and macOS and publishes them with the tag's message as the notes. Whichever run it reads, the tests pass when every job succeeded, with one exception: a macOS job that never got a runner doesn't count, since it ran no tests and GitHub often has no Mac free. A rerun that gets no Mac doesn't undo what an earlier attempt's Mac found, so the Mac job is judged by its last attempt that got a runner. Pull requests' CI makes no such exception. A private home that pushes a tag builds nothing.

## Assumptions about outside tools

crew leans on tools it doesn't control. Each entry below is something crew assumes of one of them, said so that someone can check it, with what goes wrong in crew if it stops being true where that isn't plain. When crew misbehaves after a tool updates, start here: "we assume X; is it still true?" The tests can't catch a false one: they run crew against stand-ins built on the same assumptions.

### Claude Code: background sessions

- `claude --bg` starts a session in the background and prints `backgrounded · <job>`, in colour. The job's ID is the first eight characters of its session's ID. The session runs under a daemon that outlives the command, and the daemon makes no model requests while it waits with nothing to do (principle 10 rests on this).
- A background session gets the environment of the daemon, not of the command that asked for it, and the first `claude --bg` on a machine starts the daemon. So crew gives each session its project and home in the `env` of its settings, and assumes they reach its hooks and its shell.
- A settings `env` value replaces a variable and can't add to it. So crew leaves a session's `PATH` as the daemon's, which holds the user's tools, and a session finds crew only if whatever started the daemon had crew first on its `PATH`.
- `claude agents --json --all` lists each session with its job, its session ID (a process that has just started may show a new one before it loads the session it resumes), a `pid` while its process is alive, its `state` and, while alive, its `status` (`busy`, `waiting` or `idle`), with `waitingFor` naming an open prompt.
- In that list, `blocked` means the session needs the user. `working` also covers work the session drives on its own after its turn has ended, a background command or subagent. If a session with background work running starts reading `done`, crew can nudge a worker whose subagent is still at work. `done` and `stopped` mean what they say, and a resume of a session that doesn't exist ends `failed` within seconds. This output is a research preview and the most fragile thing crew reads: if it changes, crew can't tell a busy worker from an idle one.
- `claude --resume <session> --bg` with no launch flags continues the session in place, with the agent, permission mode, settings, added folders, MCP config, auto-compact window, model and effort it started with. Passing launch flags again starts a copy under a new session, and so does resuming a session whose process is still open, as a finished session's stays for about an hour. A session resumed after `claude stop` lists its old entry for a few seconds, then shows its new process, which writes the prompt to the transcript a moment later; until then the session looks idle.
- A session keeps the system prompt it started with, its agent's instructions included, until it's compacted, even across `--resume` and `-c`; its settings are read afresh. So a worker whose instructions changed has to start fresh, and a lead the user continues after an upgrade runs on its old instructions.
- `claude stop` ends a session's process. Background shells and background subagents carry over to the session's next process, so stopping a session doesn't end them. `claude rm` removes a session from the list with no confirmation when there's no terminal, and leaves a worktree the user made.
- Attaching to a session leaves its state as it was, so an idle worker still takes a resume, and the resume ends the attach.
- `claude --resume <name>` resumes by name, and an interactive session whose name is already live gets a variant of it.
- A worker's turn sometimes ends mid-task with no question asked, after a background subagent reports or after `/simplify`'s summary, say, and resuming it with a note gets it going again.

### Claude Code: launch options and settings

- `--settings` given a JSON string applies just as a file would, hooks and `env` included.
- `haiku` names a model that supports auto mode from Claude Code 2.1.293 on, which is why crew needs at least that version; before it, a Haiku worker would start in manual mode.
- `claude -p --agent reviewer` prints the reviewer's final message on stdout, and `--tools ""` leaves a session no tools, as the review eval's judge needs.
- In `claude -p`, `--model haiku` runs Haiku, `--disallowedTools "mcp__*"` removes every MCP tool, `--strict-mcp-config` with no `--mcp-config` starts no MCP server (none from `.mcp.json`, `~/.claude.json` or a plugin), `--no-session-persistence` saves no session, and `--safe-mode` (from 2.1.169) loads none of the user's customizations, such as CLAUDE.md, plugins, hooks or an output style, while keeping their login, and prints nothing more on stdout. Admin-managed policy settings, and the hooks of managed plugins, still apply. With `--tools ""`, the live view's summary of a background command can only answer in words.
- `--permission-mode auto` works for background sessions and for `claude -p`, on a plan that has auto mode. It can't come from a project's settings file, so crew passes it on the command line.
- `--autocompact` takes `auto` or a token count from 100k to 1M, overrides the user's own auto-compact window, and holds across resumes. crew sets it because a worker on a 1M model otherwise compacts at about 967k.
- `--add-dir` takes every path that follows it, up to the next flag.
- A settings file's `"agent"` picks the session's agent, and `--agent` picks it when the settings name none.
- An agent's `initialPrompt` is put before a prompt given on the command line, and can't be skipped.
- An agent without a `tools:` list gets every tool of its session, MCP servers included, also when it's the main session; names in `disallowedTools` that match no tool are ignored.
- `claudeMdExcludes`, absolute-path globs in any settings layer, keeps an instruction file out of a session and its subagents. Instruction files in parent folders load otherwise. A repo's AGENTS.md loads only if the repo has no CLAUDE.md or CLAUDE.local.md, or the user set Project instructions to load both.
- `--settings` can turn off, for one session, what the user's setup would load, whichever settings file turned it on: a plugin (`enabledPlugins` set to `false`), a skill or a command by the name Claude Code gives it, bundled skills included (`skillOverrides` set to `"off"`), an MCP server by name in every scope (`deniedMcpServers`), and the Artifact tool (`enableArtifact: false`). A bundled skill added in a later version stays on until crew names it. The broader switches turn off too much: `disableBundledSkills` takes `/simplify` and `/security-review`, which workers use; `--strict-mcp-config` drops the repo's and the project's servers; `--setting-sources` drops the user's model and effort; and `syncClaudeAiSkills: false` moves the synced skills away.
- Workspace trust accepted in a folder covers every folder below it, for background sessions too, and a background session can't show the trust prompt. Hooks in the frontmatter of the user's own agents run without one.
- The allow rule `Bash(crew *)` approves a lone `crew …` call without auto mode's classifier, and a background command's completion notice carries its exit status and output. `git -C <path>` reads count as Claude Code's built-in read-only git, so the brief reviewer's run without a prompt.
- A Bash rule matches as `permissions_test.go` does: a rule without `*` matches the command exactly, `*` matches any text, spaces included, and a trailing ` *` that is the rule's only `*` matches the bare command too. A command line is split at `&&`, `||`, `;`, `|`, `|&`, `&` and newlines, and each part must be allowed; a deny rule wins over an allow rule. A part that redirects its output to a file (`>`, `>>`, `2>`) is checked as an edit of that file, not by the Bash rule: the rule allows the command, not where it writes. If matching grows looser, or a Bash rule comes to approve a redirect's target, a shipped allow rule may approve a force push or a command that writes a file.

### Claude Code: hooks

- SessionStart hooks fire for background sessions at their start, and again at each resume, clear, compaction and fork; in `claude -p` too; before an agent's `initialPrompt`; and never for subagents.
- UserPromptSubmit hooks fire on every prompt the user sends. Their input carries the session's `session_id`, which `-c` and `--resume` keep, and `hook_event_name` names the event.
- PostToolUse hooks with the matcher `*` fire after every tool call, in a background session too. Their input carries the `session_id`, and text in `hookSpecificOutput.additionalContext` reaches Claude, which acts on it mid-turn.
- A hook's plain output on exit 0 reaches the session's context, up to 10,000 characters. Past that, Claude Code shows a 2,000-character preview and a file path instead, and doesn't ask the agent to read it.
- Hooks given with `--settings` also fire for the session's subagents' tool calls, with `agent_type` set; hooks in an agent's frontmatter fire only for that agent. A deny rule `Agent(<name>)` blocks one subagent type.

### Claude Code: subagents and skills

- A subagent with `background: true` runs in the background even where fork mode is off, keeps Read, Grep, Glob and Bash, and its result arrives in a later turn as a notification, also to a background session that has ended its own turn and is resumed for it.
- A subagent loads the whole instruction file hierarchy, the user's own included, unless its frontmatter sets `omitClaudeMd`, and never sees its parent's conversation. A main session started with `--agent` loads the user's instruction file too.
- Claude Code loads skills from `.claude/skills/` in a folder given with `--add-dir`, and watches it for changes. A skill there whose name clashes with one of the repo's is called with a prefix, and `${CLAUDE_SKILL_DIR}` in a skill's text is its own folder.
- `/simplify` reviews a target named in its prompt instead of its default, the commits not yet pushed. It and `/security-review` run in a background worker with no prompt.

### Claude Code: MCP servers

- A background session started with `--mcp-config <file>` gets the file's servers, and a resume without flags keeps the path and reads the file again. A stdio server gets the `env` values in its config as written.
- A session reads `.mcp.json` from its own folder, not from the top of the git repo it's in, and `enableAllProjectMcpServers` in a local settings file approves those servers with no prompt.
- `disabledMcpjsonServers` given with `--settings` keeps those servers from connecting, over `enableAllProjectMcpServers`, with no prompt. If it stops doing so, a lead for one project would get every project's tools, and the way out is a lead folder for each project.
- A background session gets the repo's MCP servers and the user's connectors, and can use them in auto mode with no prompt. A sign-in to a server is kept for its URL, so one made in a lead serves every session that uses a server at that URL.

### Claude Code: transcripts

Transcripts aren't a documented interface, and crew reads them for whether a worker's turn has ended, what background work it's waiting on, what a review cost, and what work cost.

- A session's transcript is a JSON-lines file in a folder under Claude Code's projects folder named for its working directory, with every character but a letter or digit made `-`, and a name over 200 characters cut and ended with a hash. A subagent's transcript sits in a `subagents` folder under its session's, with a `.meta.json` beside it giving its `agentType`, `isBuiltIn` and the `toolUseId` of the call that started it.
- Each model reply is an `assistant` entry with a `timestamp`, `effort`, `entrypoint` (`cli` for `claude`, `sdk-cli` for `claude -p`) and a `message` holding its `id`, `model`, `content` and `usage`: input, cache-write, cache-read and output tokens, and the cache writes kept an hour. It's written again for each content block, and copied with its counts zeroed into a session that resumes it. Claude Code's own replies name the model `<synthetic>`. A session's own replies have `isSidechain` false.
- A session started with `--name X` writes a `custom-title` entry with `customTitle` `X`, and a session renamed later writes more, so its first is its name at the start. `crew costs --project` reads a lead's `lead-<project>` from it. If it stops being written, every one-project lead's spend counts as no project's: the report under-counts the project and over-states what it left out.
- A turn's end writes a `turn_duration` entry. If it stops being written, crew takes every `working` worker as mid-turn: rounds wait, and nothing is nudged or interrupted.
- A background command's start carries a `backgroundTaskId`, and its end comes back as a `<task-notification>` with the same ID and a status. A background subagent's launch and resumes carry its ID, and its end comes back the same way with a summary that says it finished, was stopped or didn't finish in time. Each line delivering a notice has a `uuid`. If an end stops matching its start, crew thinks the work still runs, and never counts that worker as stalled.
- Claude Code deletes a session's transcript, with its subagents', once the session has been idle for its cleanup period, and keeps one started or last continued in Claude Desktop or Cowork at any age. `crew costs` takes the transcripts as complete from the oldest command-line session's last write.

### GitHub

- When a merged PR's head branch is deleted, GitHub retargets the open PRs based on it to the branch it merged into; deleting an unmerged branch closes them instead. Without the deletion, a child PR keeps its base until someone changes it.
- `mergeable` is `CONFLICTING` against the base branch as it is now, and `UNKNOWN` while GitHub works that out. `baseRefOid` can be older than the base branch's tip.
- `reviewDecision` `CHANGES_REQUESTED` or `REVIEW_REQUIRED` stands in the way of a merge. `mergeStateStatus` is `BEHIND` only when the branch rules want the branch up to date with its base, and `BLOCKED` while any branch rule is unmet, a required check that hasn't reported included.
- A PR's `updatedAt` moves with every review and conversation comment. GitHub doesn't document it. If it stops, crew misses comments on a quiet PR until something else touches it.
- `gh pr view <url> --json <fields>` prints one object with those fields, and `gh pr list --head <branch> --state all --json url` lists the branch's PRs, newest first.
- `gh pr view <url> --web` opens the PR in the browser and exits 0, or exits non-zero and says why on stderr. The browser it starts may keep gh's stdout and stderr open after gh exits, so the live view stops waiting for them a second after. If gh's errors move to stdout, the view's `o` says only gh's exit status.
- `gh pr edit <url> --body-file -` reads the body from stdin and replaces the PR's whole body with it. GitHub refuses a body past 65,536 characters, and so does `gh`. If either changes, `crew hand-over` refuses with `couldn't write the PR body`, gh's own error above it, and the PR keeps its last body.
- A release's asset downloads from `https://github.com/<owner>/<repo>/releases/download/v<version>/<asset>`, which `curl -fsSL` follows through GitHub's redirect to its storage.

### GitHub Actions

- `actions/checkout@v7` and `actions/setup-go@v7`, which reads the Go version from the module file, work as the workflows use them. `ubuntu-latest` has jq, util-linux and shellcheck, which the suites and lint need.
- A tag push's `GITHUB_SHA` is the tagged commit.
- `gh run list --workflow <workflow> --branch main --event push --commit <sha>` lists only the run a push to `main` started on that commit, not a run a tag started on the same commit, with its latest attempt's status and its conclusion, empty until it finishes.
- `gh release create --notes-from-tag` reads the annotated tag's message from the local clone, so the release fetches the tag first.
- A job whose `needs` was skipped or failed is skipped too, unless its `if:` says otherwise, as `!cancelled()` does. A job GitHub cancels for lack of a runner doesn't make `cancelled()` true.
- A job that never got a runner has `runner_id` 0 in the REST API.
- A run's `run_attempt` is the number of its latest attempt, and the jobs of attempt n (`gh api repos/<repo>/actions/runs/<id>/attempts/<n>/jobs`) include those carried over from earlier attempts, all on one page for the suites' few jobs.
- The jobs of a called workflow are named `<calling job> / <job>`.

### Codex

As of `codex-cli` 0.167.0:

- `codex exec` takes `-c key=<TOML>`, `-m`, `--skip-git-repo-check`, `--json`, `-o <file>` for its last message, `-C <dir>`, and `-` to read the prompt on stdin. With `--json` it prints one event a line, each `{"type": …}`, and a turn's usage (`input_tokens`, which includes `cached_input_tokens`, and `output_tokens`) comes only in its `turn.completed` event.
- `codex login status` fails when signed out. `CODEX_HOME` is where Codex finds its `config.toml` and `auth.json`, and a repo's `.codex/config.toml` loads only for a project the user's config trusts.

### Worktrunk

As of `wt` 0.78:

- `wt switch --no-cd --format json --create <branch> --base <ref>` makes a worktree, runs the repo's hooks, and prints an object with its `action` and `path`; `--config-set worktree-path=<TOML string>` sets where it goes. A hook the user hasn't approved fails when stdin isn't a terminal, which is why crew never approves them for the user.
- `wt remove --no-delete-branch --foreground <path>` removes a worktree, runs the repo's remove hooks, and keeps the branch.

### systemd and launchd

- A oneshot service with `KillMode=process`, and a launchd job with `AbandonProcessGroup`, leave the Claude Code daemon a tick started, and the sessions it resumed, running after the tick ends.
- A user service on Linux can fetch and push the ledger without the user's ssh-agent. A LaunchAgent in the user's `gui` domain reaches the login Keychain and the ssh-agent while the user is logged in, so `claude`, `gh` and git work from a tick without a prompt.
- `systemctl --user list-timers --state=active <timer> --output=json` (checked on systemd 262) lists the timer only while it's on, with `next`, its next run, in microseconds since 1970. `next` is `null` while the service the timer started runs, and is set again once it ends, as when the run started plus `OnUnitActiveSec`. `systemctl show` leaves `NextElapseUSecRealtime` empty for a timer like crew's, which counts from boot and from its last run. With `AccuracySec=1s` the timer starts its service within a second of `next`; systemd's default lets it start up to a minute late. If this stops being true, the live view's bar counts down to the wrong time, or leaves the tick out.
- A plist's `Disabled` keeps its job off across a logout and login until `launchctl enable` overrides it, and an enabled job carries on after the Mac sleeps and wakes. A job that boots itself out ends there, so a stand-down on a Mac turns the jobs off last.
- Go's linker signs a darwin/arm64 binary ad hoc, and `curl` sets no quarantine attribute, so the binary crew downloads runs with no Gatekeeper prompt. `scutil` gives a Mac's name.
- On Linux, `/proc` gives each process's working directory and terminal; on a Mac, `lsof` and `ps` do. crew finds the processes a session left in a worktree that way.
- On Linux, `systemd-run --user --scope --unit <name> --collect --quiet --expand-environment=no -- <command>` puts the command in a scope of its own and then becomes it, and passes its arguments on as they are. Every process the command starts stays in the scope's cgroup, whatever it does: runs in the background, starts a session of its own, or leaves the directory. Only asking the user's systemd for a unit of its own takes it out, as `systemd-run` does. `systemctl --user show --property ControlGroup --value <name>.scope` gives the cgroup's path under `/sys/fs/cgroup` (cgroup v2), whose `cgroup.procs` lists its processes, and prints nothing once the scope has gone. `--expand-environment` needs systemd 254; from that version systemd-run would otherwise read a `$` in an argument as a variable. Checked on systemd 262, where `systemd-run` needs `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` to reach the user's systemd.
- On a Mac, a process inherits its starter's environment, so a marker set in a group's command finds what it starts. The sysctl `kern.procargs2` gives a process of the same user its arguments and then its environment, each entry ending in a NUL, after a count of the arguments and the executable's path (`<sys/sysctl.h>`); crew reads it with the standard library's unexported `syscall.sysctl`, which Go keeps linkable for `golang.org/x/net`. `ps -o pgid=` gives a process's process group, and no process takes a process group's number while any process is still in that group.

### The user's pager

- The live view runs `sh -c "$PAGER"` (or `less`), as git does, so `PAGER` may hold arguments (`less -R`). The pager reads what it shows on stdin, and has the terminal on stdout and stderr, where some pagers (`more`, `vim -`) read the user's keys. If one reads its keys from stdin, it can't take them while it shows the text. When it fails, the view says so from its exit status, and from `sh`'s 127 that the command wasn't found: what it wrote stays behind the view until you quit `crew status`.

### The model

- A fresh session on Sonnet can do a restack from its note and its instructions alone, reading the task file only where a step needs it.
- A fresh worker addresses review rounds from the rounds and the brief's bounds as well as a resumed one would, and one that takes over after a question carries on from the work it finds, uncommitted changes included.
- A session told by a hook to record where it is and end its turn does so.
