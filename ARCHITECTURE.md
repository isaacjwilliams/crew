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
     - the PRs workers open;
     - optional one-line replies to the user's own review comments: in the thread for an inline comment, otherwise as a PR comment that quotes the one it answers;
     - one comment per pass of automated review summing it up (`crew review-summary`), which a worker edits rather than posting a second for the same pass;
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
   - The agent prompts say exactly what each agent may do on GitHub. For workers that is: push their own task branch (with `--force-with-lease` allowed after a rebase), open a PR, edit it, post its automated-review summary, mark it ready after its first hand-over, rerun their PR's failed CI jobs once, post what they found about red CI, and publish evidence files for their own task to the project's evidence repo with `crew evidence`. Merging stays with the user.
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
    - Plain `crew` commands on timers coordinate the work, not agents supervising agents. crew starts a worker, a goal lead, the gardener or the misses agent only when there's work for it: see [`crew tick`](#crew-tick) and [Gardener](#gardener) for when. The [review eval](#review-eval) runs only when the user runs it. So a crew with no work sends no model requests of its own. For the gardener, new commits on the default branch are work, whoever made them; for the misses agent, a newly merged task with the user's comments after an automated review.
    - One process stays up while the crew is idle, and it's Claude Code's: the daemon that `claude --bg` hands workers and goal leads to, which outlives them. Claude Code's docs don't say it uses the model while it waits (see [Assumptions](#assumptions-to-re-check-when-claude-code-updates)).

## How it's built

The code is the reference for what each part does: this section says how the parts fit, and the rules a change must keep that no single file shows.

### Where things are

Each command is a `cmd…` function in its own `cmd/crew/cmd_<name>.go`, and `crew help` lists them. Each setting is in `config/defaults.env`, with its default and what it does. Each kind of record is a `cmd/crew/record_<kind>.go`, and each ledger format a step in `cmd/crew/cmd_migrate.go`. `LEDGER.md` gives the ledger's files, keys, statuses and sections. Each agent's file in `agents/` says in its `description` what the role does. What the write guard promises is its Contract, `contract/guard/README.md`. `tests/README.md` says what each suite covers and how to add a test. The comments at the top of a Go file say what it's for.

### The home

A crew home is a clone of its person's private repo, which is a copy of this public one with the ledger added. crew runs from the home and reads its settings and templates there. Only the state paths, `projects/` and `reports/`, hold the ledger: crew commits only them, agents edit only them, and this repo has nothing there but `projects/.gitkeep`, so merging a new version into a home never conflicts on state. What belongs to one machine, such as its clone's path, the binary, logs and locks, is gitignored and never committed.

`bin/crew` is a short `sh` launcher, the only `crew` on `PATH`. It runs the release binary for the home's `VERSION`, downloading it the first time, so a clone works on a machine without Go. When it can't get a binary that starts, `crew guard` exits 2, so a missing binary blocks edits rather than allowing them.

`crew install` puts copies of what Claude Code, the `PATH`, fish and systemd or launchd have to find outside the home, and changes nothing the home tracks. It finds what to ship by reading the source directories, so adding a file ships it and deleting one removes it at the next run. It replaces a file by renaming a new one over it, so a running hook never reads half a file, backs up what it replaces or removes, and a second run with nothing changed does nothing. Services are installed off: `crew host up` turns them on, on the machine that runs the crew.

### The `crew` binary

One Go package, on the standard library and Charm's modules for the live view. A command returns its refusal as an error, and `crew tick` runs each of its steps as a `crew` process of its own, so a refusal skips one step and not the rest.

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

### The write guard

`crew guard` checks the path of every Edit, Write and NotebookEdit call by the lead, goal leads, workers and the gardener. Its Contract says what it allows. It only ever errs toward blocking: when it can't work out where a path leads, it blocks.

The hook is in two places. The agent file's hook runs only while that agent runs, so it doesn't guard a subagent's edits. The settings file's hook does, since settings hooks fire for subagents' tool calls too. The agent file's copy stays for a session started without its settings file.

The lead and the implementer have no `tools:` allowlist, so they can start any general subagent. An allowlist can name MCP servers only one by one, so it would hide every repo's servers or show one repo's to all. Their settings deny the crew's own agents, and the agent types no role uses.

### Bash: no sandbox

No crew session runs in Claude Code's sandbox. It was tried and dropped. On Linux it gives sandboxed commands their own network, so test suites that need a local database or cache couldn't reach it. Exempting those commands depended on how the agent phrased them. And an exempt test runner runs code the worker wrote, so little protection was left. Wrapping a worker in a sandbox of crew's own doesn't work either: `claude --bg` hands the session to Claude Code's daemon, so it isn't a child of the command crew runs.

Bash is governed instead by the permission mode, which is auto by default for the lead and workers (`LEAD_PERMISSION_MODE`, `WORKER_PERMISSION_MODE`), as in your own sessions; by the `allow` and `deny` rules in the settings files; and by the agent prompts. The network is left open: a background session has nobody to answer a network prompt. `crew observe` runs with `readonly-settings.json` and no prompts, and the gardener and the misses agent with `gardener-settings.json`, which adds `crew remember`, so a command their list doesn't cover is denied. The read-only reviewers aren't held to a list. `crew review-eval`'s runs in auto mode with `readonly-settings.json`, so the classifier decides what the list doesn't cover, and the reviewer, casual observer and brief reviewer run in the mode of the worker or lead that starts them, with its rules. Their prompts keep them read-only. An allow rule's `*` goes after the subcommand, never before it: `Bash(git -C * show *)` would also approve `git -C . -c core.pager=<program> show`.

### Agreements between files

Some files depend on each other where no compiler sees it: wording one writes and another matches, a field one writes and another reads, the shape of what an outside tool prints. When you change one side, find and change every other side. Each is kept in one of these ways:

- a test that fails when the sides disagree: `tests/guard.sh` checks the agent prompts against crew and the settings, and the Go tests check the ledger's statuses, kinds and tiers against `LEDGER.md`;
- for an outside tool, a fake in `cmd/crew/fakes_test.go` or a stub in `tests/stubs/` that prints what the tool prints, and the assumption about it in [Assumptions](#assumptions-to-re-check-when-claude-code-updates);
- a comment at a side that names the other sides.

A new one gets a test, or a comment at each side naming the others.

These aren't the Contract, which states what one component promises and ties each promise to a test (`contract/`).

## Main flows

### Intake and dispatch
```
you ⇄ lead (a session in <home>/lead, for one project or every one; reads code in crew checkout <p>)
  lead: confirm goal → crew new "<title>" --branch <name> → investigate
        → its kind: a fix only for a defect live in production, naming fixes and missed_by (see "Fixes")
        → what's still to learn, if anything: spikes (see "Spikes") → the objective, with its risk tier → its gates (Acceptance criteria)
        → size estimate (## Size); past MAX_PR_LINES or two concerns → split ("Splitting a task")
        → brief-reviewer subagent in the background (task file path only) → summary right away
        → review arrives → findings settled in the brief, never as a gate on the method → Raise findings to you
        (each point written into the draft task file as it's agreed)
  you: "go"                             # if the review is still running, the lead dispatches once it's settled
  lead: crew ready TASK                 # checks the sections and keys its kind needs (a build: Goal / Acceptance criteria /
                                        #   Size, and a risk tier) and the ones it leaves empty (a build: Structure / Plan /
                                        #   Constraints and conventions), the criteria are '- ' items,
                                        #   and no item still to learn is open (its records)
        crew dispatch TASK
          ├─ lock; check status, the brief says nothing about how (as crew ready), with --tick (crew tick's) that tick
          │     still dispatches it (tickDispatches), depends_on (this project or another, must be merged or done),
          │     MAX_WORKERS, the goal's max_in_flight; unlock
          │     a stacked task's parent is exempt from "must be merged or done";
          │     a parent that has already merged → base rewritten to its base
          ├─ git fetch origin <base> (must succeed for a stacked task: the parent's branch has to be pushed);
          │   create ~/agent-work/<p>/<id> on a new <branch> from origin/<base>, recorded as base_sha:
          │     WORKTREE_TOOL=git        git worktree add --no-track -b …
          │     WORKTREE_TOOL=worktrunk  wt switch --create … --no-cd --format json --config-set worktree-path=…
          │                              (runs the repo's pre-start hooks; output → logs/worktree-<p>-<id>.log)
          ├─ copy WORKTREE_COPY files
          ├─ lock; record worktree; repeat the checks
          ├─ cd worktree; claude --add-dir <home> --bg --agent implementer --permission-mode … \
          │     --autocompact <WORKER_AUTOCOMPACT_WINDOW> --settings <worker settings, env: project and home> --name crew-<project>-<id> "<prompt>"
          ├─ strip color codes; parse "backgrounded · <job>"; poll `claude agents --json --all` until the job's
          │     process reports a session ID that starts with the job ID (job `failed` → stop, record nothing)
          └─ record worktree, worker_name/job/session; status → working
```

Size is checked against one setting, `MAX_PR_LINES`, three times: at intake, where the brief's `## Size` is the lead's estimate and the brief reviewer's Size question checks it against the code; by the worker on its real diff before it opens a PR; and again when its automated review doesn't converge (both below).

### Worker first run
The worker reads the task file, then implements with commits, pushing its branch after each one so its work is never only on one machine, and runs the checks from `AGENTS.md`. When its plan changes existing code that no test covers yet, refactors included, its first commit adds tests that pin its behaviour as it is, and it logs that commit's SHA (`Pinned in …`) or why it skipped the pin. Once the checks pass, it checks its base with `crew check-base TASK` before each step that reads the branch and costs a lot: the exhale, the pre-PR review, the evidence and each automated review (see below). Then, if `crew config PRE_PR_REVIEW --task` says `yes` (always, for a high-risk task), it runs `/simplify` on its branch's changes, starting that skill's review agents (`general-purpose` agents) on Sonnet, not on its own model, keeps what stays inside its change as a commit of its own, and logs what it folded (`Exhale: …`). Then it checks the branch's size once, against `MAX_PR_LINES`: past it, it goes to "Workflow: split proposal" (below) instead of opening a PR. Next it spawns casual-observer (if `crew config PRE_PR_REVIEW --task` says `yes`), fixes the findings it agrees with, design ones included, asks the user about one whose fix would cross a bound (a gate, Out of scope or a project rule), and logs the ones it declines, with its reasons, under "Findings declined" for the lead to pass on. A high-risk task's worker then runs Claude Code's `/security-review` and records what came of it as `### Security review` under `## Evidence`. For each acceptance criterion it runs what shows it holds and records the command and its output under `## Evidence`, one `### <n>.` entry per criterion. Screenshots and other files a reviewer should open never go on the branch: when the project has an `EVIDENCE_REPO`, the worker publishes them with `crew evidence` and puts the Markdown line it prints for each in the entry, so they show on the PR. It pushes, runs `gh pr create --draft` (a draft whatever `pr_mode` says, until the hand-over) with a body filled in from `templates/pr-body.md`, its Evidence built from the task's, and records the PR with `crew set TASK pr …` and `crew log`.

Then, unless its task's `AUTO_REVIEWS` is 0, it reviews its own PR. It reads that with `crew config AUTO_REVIEWS --task`: the project's, or 0 when the lead turned the task's `auto_review` off at intake and the task isn't high risk.

```
worker: crew check-base TASK  (before each review, until the first hand-over)
              → readTaskPRs and git fetch origin, then refuseOffBase under the lock, as the first hand-over below
              → refused: the rebase, push and retarget to run (Workflow: restack), then check again
              → "nothing to move: carry on"
        → /pr-review TASK  (the skill, from the home's .claude/skills/)
          ├─ range: fork point of the PR's baseRefOid and HEAD (the change); a later review reads only the commits
          │    since the last reviewed head (the new commits), unless that head isn't an ancestor or the fork point moved
          ├─ briefing (Scope, How to verify, Hard constraints, Stated intent) in a temp dir
          ├─ from the second review: earlier-reviews.md beside it, quoting each earlier finding, severity and outcome (and a withdrawal's reply)
          ├─ CODEX_REVIEW=yes: crew codex, in the background: the same briefing, rubric and earlier reviews
          ├─ reviewer subagent: the range, the rubric's path, the briefing's path, the earlier reviews' path
          │    (read only after it has written its findings; it marks each new or a repeat)
          ├─ each run's cost, as crew writes it: crew review-cost <agent id>, and crew codex's <out>.cost
          ├─ both reported: up to AUTO_REVIEW_REBUTTALS rounds between them, while anything is open
          │    (each reviewer started fresh, with a round file: its report, earlier rounds, this round's items)
          └─ checks each finding and repeat mark, settles its severity (flipped: when an earlier review set it aside),
               crew automated-review TASK N FROM..HEAD --fork SHA --reviewers … --findings K (N one past the last
               heading; prints the heading) and crew finding TASK SEVERITY "<title>" [labels] for each (prints N.K),
               then appends "### Automated review N" under "## Automated reviews", with crew's heading and numbers
        → per finding, by agreed severity: fix and push (a small fix later in the PR's own lines too) / crew propose
          (a fix later outside them) / settle a split / left for the user (flips, and repeats of what was already
          left for the user, among them) → its Outcome line, with "; decided by the user: …" added once the user decides it
        → evidence the fixes changed, rerun and updated in the task and the PR body
        → again, until a review is clean or AUTO_REVIEWS have run
        → templates/review-comment.md → crew review-summary TASK FILE → "Summary posted"
        → converged: crew hand-over TASK
              ├─ before the lock: gh pr view --json body (PREvidence), unless pr_mode is none; at the first
              │    hand-over, the PR and its parent's as crew sync reads them (readPR); then git fetch origin,
              │    so the refs hold whatever those PRs say merged
              ├─ first hand-over (refuseOffBase): records each PR in its own task (gitHubPR.record), and the
              │    parent's merge (noteMerge), as crew sync does, and moves base_sha (noteBaseSHA), as crew sync
              │    and crew restack do, then refuses while a stacked branch doesn't hold its parent's latest
              │    commit, with the rebase (rebaseFor) and, after a merge, the new base to record (afterPush), or
              │    while the PR targets another branch (retargetReason), with the gh pr edit --base to run: with
              │    the rebase, alone (onBase), or, for an unstacked branch that doesn't start on its base, a word
              │    to ask
              ├─ refuses until every acceptance criterion has an entry and a PR-body item (Evidence.Gaps)
              │    naming the commit it ran on (Evidence.Unnamed), and that commit holds the branch's own
              │    work at each tip, here and on origin (ownWork, branchWork.unchangedSince: its work,
              │    from where it starts (workIn: base_sha, earlier_base_shas), replayed with
              │    git merge-tree --merge-base onto where the tip's starts, gives the tip's tree)
              ├─ refuses an entry or item whose words say its check wasn't run (Evidence.NotRun),
              │    unless its criterion is a user check (Task.UserChecks)
              ├─ raiseRisk: the branch changes a file matching SENSITIVE_PATHS → risk: high, logged
              ├─ refuses a high-risk task without "### Security review" under ## Evidence
              ├─ first hand-over, automated review on (staleReview): refuses a newest review whose fork point
              │    isn't where the branch leaves origin/<base> now, or whose head the branch no longer holds
              └─ status pr-open, "handed over" in the Log
          → gh pr ready (pr_mode ready, PR still a draft)
        → didn't converge (fixes for the last review): the summary, then a question, never another review
              ├─ past MAX_PR_LINES or two concerns: split proposal, the summary with the proposed pieces
              └─ otherwise: review it anyway or take it as it is
```
The risk tier is the lead's call at intake; `raiseRisk` only checks it against the diff. It works on the project's clone, without the worktree: `git diff --name-only` from where the branch left `origin/<base>` to the branch, limited to the `SENSITIVE_PATHS` pathspecs, so git does the matching. It looks at the local branch and origin's, after a fetch, since either may have commits the other lacks: the worker's own commits are in the local branch (its worktree is on the clone), and a suggestion applied on GitHub only on origin. For a stacked task whose parent was rebased, or whose merged parent's branch is gone from origin, the diff starts at `base_sha` instead, as a restack cuts there, so the parent's changes aren't counted as the task's. A check that fails (a fetch, no merge base, a pathspec git rejects) refuses the hand-over. It runs again at every `crew sync`, so a commit after the hand-over raises the tier too; that can't refuse anything, so `crew status` says `not yet: no security review yet` in the row's merge check instead, and the lead sends the worker back to run the review before it hands over again. Nothing lowers a tier. `crew status` gives each `pr-open` row the look its tier asks for (`lookNote`), and puts each project's `to review in` line above the projects, its open PRs cheapest look first, then by number (`toReview` sorts them into the report, and the printer words the line).

A pass that didn't converge ends in a question, never another review, so no pass runs more than `AUTO_REVIEWS` reviews without an answer: the user's, or in a goal the goal lead's. When the branch is past `MAX_PR_LINES` or holds two concerns, it's the split question, the one a worker also asks before a PR past `MAX_PR_LINES`, in the implementer's "Workflow: split proposal": the worker says what got in the way, proposes smaller pieces to replace the branch (each naming the commits and paths it carries over), and asks under Open questions: split as proposed, review it anyway, or take it as it is. The question takes the usual path to the user, or in a goal to the goal lead, which answers it: to split, it opens the pieces with `crew new … --goal`, moves the tasks stacked on or depending on the old one to the pieces, and abandons it (`lead.md` "Splitting a task"). Otherwise the branch has nothing to split, and the worker asks only whether to review it anyway or take it as it is.
That's the first pass of automated review. A review round with an `Automated review requested` line (below) has the worker run another, once it has addressed the round's comments. A pass is the reviews after the last `Summary posted`, derived from the record rather than stored: it runs up to `AUTO_REVIEWS` reviews (at least one when the user asked for it), numbered on from the last pass, and posts a summary comment of its own.

**Before the first hand-over, a task's own worker moves its branch and PR.** A parent can get new commits or merge while its child's first run is still making the branch, and the lead can move a task to another base (`crew set TASK base`). `crew hand-over` is where every first run ends, so that's where crew checks (`refuseOffBase`), and the worker makes the same check earlier, with `crew check-base TASK`, before each costly step of its first run: `/simplify`, the pre-PR review, the evidence and each automated review. Each of those reads the branch, and a rebase after it would leave a review of commits the PR no longer holds, to be paid for again. `crew check-base` reads the PRs (`readTaskPRs`) and fetches as the first hand-over does, runs `refuseOffBase` under the lock, and says `nothing to move: carry on` when it passes; it refuses a task already handed over, since `crew tick` restacks those. Both refuse while a stacked branch doesn't hold the parent's latest commit, or the PR targets another branch than the task's base, and the refusal is what `crew restack` would send: the restack note's rebase and leased push (`rebaseFor`), plus, after a merge, the base to record and the PR to retarget, or a retarget alone (`afterPush`, `retargetReason`, `onBase`). It reads the PR and the parent's PR from GitHub and moves `base_sha` first, as `crew sync` would, so a PR the worker just moved, a parent that just merged, or a branch the worker just rebased, isn't judged by what sync last saw. The worker runs them in its own session, on its own model, keeps its uncommitted work, and carries on. `crew tick`, `crew restack` and `crew sync` leave such a task alone and say so (`movesBeforeHandOver`): a fresh restack session would take over a session mid-way through its own work. A worker idle before it reached the hand-over is nudged as any stalled worker is, and meets the refusal at its next check. The check runs before the one for a PR, since a merged parent's deleted branch can't take one. The hand-over's own check stays for a parent that moves after the worker's last `crew check-base`. A rebase after the automated review would still leave the review describing other commits than the PR holds, so the first hand-over also refuses a newest review that read from another fork point than the branch's now, or whose head the branch no longer holds (`staleReview`). It accepts a head the branch still holds, since a fix-later or nitpick fix may follow the last review (implementer "Workflow: automated review" step 3). Later hand-overs skip both checks: a restack is crew tick's then, and a review round's new commits aren't automated review's.

With `AUTO_REVIEWS` at 0 it goes straight from opening the PR to `crew hand-over`. A task's `auto_review: no` doesn't hold once the task is high risk (`AutomatedReviewOff`), so crew works that out from `risk` rather than storing it: a raise (`raiseRisk`) logs that review is back on, and `crew hand-over` refuses such a task until it records a review. The hand-over is the only way into `pr-open`, since `crew set` refuses that status, so every later move there, after a review round, a restack or a question, checks the branch as it is then. Only the first marks the PR ready.

The task file's record holds the loop's whole state, so a worker resumed or compacted in the middle carries on from it. If it gets blocked, it asks with `crew ask`, sets `status needs-input`, and ends its turn with the question.

### Spikes
A draft whose objective or gates rest on something nobody has checked has each question as an item still to learn, a record crew keeps beside the task file (see the comment at the top of `cmd/crew/records.go`), and `crew ready` refuses it until every item is settled. A **spike** answers one by trying a path:

```
lead: crew to-learn DRAFT "<question>"   # an item still to learn: a to_learn record; prints its ID
      crew new "<what it tries>" --kind spike --informs DRAFT [--goal GOAL]   # refuses an informs that isn't a draft
      brief: Goal (the question), Plan (what to try, a time box), Acceptance criteria (what would answer it)
      crew ready SPIKE      # no Size, no risk, and its Plan is allowed: the kind tries a path
      crew dispatch SPIKE   (or crew tick, for a goal's)                  # in flight while it runs, like any task
worker: first-run steps 1-3 → "Workflow: spike": try the path, commits local only → "## Report", prose for people
        crew conclude SPIKE "<the conclusion, in a line>"   # a concluded record; the last one stands
        crew hand-over SPIKE → checks a conclusion is recorded (handOverReport) → status done
crew tick: a done task's worktree and local branch → crew cleanup
           a goal's done spike, report_sent not yes → crew goal followup: "<spike> reported: <conclusion>; it informs <draft>"
lead or goal lead: crew learned DRAFT ITEM "<the spikes' conclusions, side by side>" (a learned record) → finish the brief
```

- **What a kind asks is one table**, `kinds` in `ledger.go`: the sections `crew ready` needs, whether it makes a PR (`pr`: then it needs a risk tier and takes part in stacks), the other front-matter keys it needs set (a fix's `fixes` and `missed_by`), each checked as `crew set` checks it (`checkValue`), the link key `crew new` may set and the status the linked task must have (a spike's `informs`, a draft; a fix's `fixes`, a merged task or `unknown`), and the check `crew hand-over` runs and the status it moves to. `crew new`, `crew ready` and `crew hand-over` ask the task's rules (`Task.rules`) and never a kind's name. A task without a `kind` is a build.
- **A spike leaves nothing in the shared repo.** Its worker never pushes, and opens no PR: the code is thrown away, and the report in the ledger is the record. So nothing needs cleaning up on origin, and `crew cleanup` deletes the local branch as it does a merged task's (`Status.Delivered`: merged or done). `crew hand-over` refuses a spike whose worktree has changes it didn't commit, since cleanup skips a dirty worktree. `crew sync` looks for no PR for a spike: one under its branch's name would be an old one, and could mark it merged. A spike takes no part in stacks: a restack has its worker push, and a task stacked on it would wait for a branch that never reaches origin. So `stackRefusal` refuses both ways up, wherever a stack is made: `crew new --on`, and `crew set` of a `base` or a `kind`. A plain `depends_on` a spike clears once it's done (`pendingDeps`).
- **`done` always means the conclusion is recorded**: only `crew hand-over` sets it, after `Task.Conclusion` finds a `concluded` record, and `crew set` refuses it. `crew conclude` refuses a done spike, so the conclusion the goal lead is sent is the one that stands, and `report_sent` keeps it from being sent twice. crew reads nothing in `## Report`: the report is prose for people, and only `crew migrate` reads its first line, once, for spikes from before the records.
- **Before `crew migrate`, a spike waits.** In a home that upgraded but hasn't migrated, `Task.Conclusion` fails as every records reader does: `crew hand-over` refuses, and `crew goal followup` leaves the report unsent, with a warning, and sends the rest of the goal lead's input. Both go on once the ledger is migrated.
- **Spikes count toward `max_in_flight`** while they run. Not counting them would change what the cap is for (principle 5); they're short, and `MAX_WORKERS` counts them either way.
- **The conclusions are put side by side by whoever owns the draft**, not by the spikes' workers: workers never edit other tasks, and weighing several conclusions is a judgment. Outside a goal, `crew status` shows the draft's open items and its spikes on its row.

### Fixes
A **fix** is a build for a defect live in production; any other correction is a **refine**, with a build's rules. The two keys a fix needs let a later count trace each fix to the task that caused it and to the check that missed it:

```
lead: crew new "<title>" --kind fix [--fixes TASK|unknown]   # refuses a TASK that isn't merged
      crew set FIX fixes TASK|unknown; crew set FIX missed_by <check>   # one of missedBy in ledger.go
      crew ready FIX        # a build's brief, plus fixes and missed_by
worker: step 4: a failing test that reproduces the defect, committed before the fix → ## Evidence shows both runs
```

- **A short list, not free text, for `missed_by`**, so the misses can be counted. A new check joins the list when one exists.
- **crew doesn't check the order of commits.** It can't tell a test from a fix in an arbitrary repo; the evidence of the two runs is what the user checks.

### Review feedback
```
you review on GitHub → tell the lead (or run it yourself):
  crew feedback TASK     # your comments newer than feedback_since → "### Round N" before "## Log"
                         # collaborators' comments (write access, not bots) → questions for the user
                         # skips: anyone else's comments, replies tagged <!-- crew -->,
                         #        comments in PENDING reviews; inline comments timed by review submitted_at
  crew followup TASK     # refuses if the worker is busy (mid-turn or on an open prompt), or if there's no new round and no --note
                         # refuses a finished task (merged, done or abandoned), checked under the ledger lock
                         # a worker that isn't busy but whose process is still open (pid set) → claude stop <job> first,
                         #   whether crew resumes it or starts a fresh worker in its place; still open after that, or busy
                         #   again → sends nothing, "job <job> is still running … Stop it in claude agents, then try again",
                         #   and a round waits for crew tick
                         # what a fresh worker would load (worker_fingerprint) changed since it started, or it has none,
                         #   or the task's model or effort isn't the one it started with (worker_model, worker_effort)
                         #   → fresh worker instead, "(fresh: <why>)" in the log line and the output
                         # otherwise, its last request (its transcript's last reply of its own, not a subagent's) was over an
                         #   hour ago with 100k tokens of context or more (coldResume) → fresh worker, "(fresh: idle 9h, with 143k
                         #   tokens of context)": resuming would write that whole context to the cache again
                         # resume: claude --resume <worker_session> --bg "<prompt>" in the worktree, with no launch flags:
                         #   the session keeps its own agent, permission mode, settings and --add-dir, and
                         #   passing any of them again makes Claude Code start a copy instead, as does an open process
                         # waits until the resumed process has taken its prompt, so the next command finds it busy
                         # a copy anyway (session ID changed) → warn, record the copy's job and session
                         # if resume fails, or its job ends `failed` → fresh worker with a "pick up this task" prompt
                         # a fresh worker's prompt (pickUpPrompt) has it read the whole task file and the branch first,
                         #   but for a new round, start from the rounds and the Goal, Acceptance criteria, Out of scope
                         #   and Decisions; and if the worktree has uncommitted changes, read git status and git diff
                         #   before acting
                         # a new round's prompt says whether to reply on the PR (REPLY_TO_THREADS)
                         # records last_round_sent; status → addressing-feedback for a new round;
                         #   a note alone → working from needs-input or pr-open, but back to addressing-feedback for a question asked
                         #   in a review round (the Log tells); it leaves working or addressing-feedback as they are
  crew review TASK       # another automated review: a round holding only "- [ ] Automated review requested (crew review)";
                         # refuses a task with no open PR; sends it now (crew followup) if the worker is idle,
                         # else leaves it for crew tick. Your PR comment "crew review" (its whole text, any case)
                         # becomes the same line in crew feedback's round: "(comment <id>)", one line for each
  crew ci-fix TASK       # red CI: run by crew tick (below); a round holding only "- [ ] CI failed on <sha>: <checks>"
  crew settle TASK       # a nudge question whose worker moved on: run by crew tick (below)
  crew catch-up TASK     # a conflict with the base: run by crew tick (below); a round holding only
                         # "- [ ] Conflicts with <base> at <sha>"
worker: crew react TASK eyes <every ID in the unsent rounds>
        → a "Conflicts with" line first: git fetch origin, git merge origin/<base>, resolve, run the checks,
          commit the merge, git push (never force) → tick the line; no PR comment
        → then a "CI failed on" line: find why (gh run view --log-failed for GitHub Actions, else as the project says)
          → the branch caused it: fix, commit, push; or not: rerun the failed jobs once (gh run rerun --failed), and
          if still red, leave it to a person, without asking → crew ci-summary [--not-the-branch] TASK SHA FILE
          (templates/ci-comment.md) → tick the line
        → address each comment, oldest round first (crew react TASK rocket <id> before changing code for it)
        → commit (no force-push) → push
        → crew reply TASK <id> "…" (if told to) → an "Automated review requested" line: a new pass → crew hand-over TASK
                         # crew reply: an inline comment → reply in its thread (to the thread root);
                         #   a conversation comment or review summary → a PR comment quoting it;
                         #   refuses an ID that isn't a comment or review on the task's own PR
                         # crew react: GraphQL addReaction on each one's node_id, the same for all three kinds;
                         #   eyes or rocket only; checks every ID first (on the task's own PR, the user's own)
                         #   and reacts to none if one fails
```

### Stacked tasks
A task is *stacked* when its `base` is another task's `branch`; that task is its *parent*. Nothing else records the relationship (`parentOf` looks the base up among the project's task branches), so it can't disagree with `base`, and `crew set TASK base <a task's branch>` stacks an existing task. `crew set TASK depends_on` drops the merged tasks and done spikes from what it writes, since they hold nothing back (`withoutDelivered`); abandoned ones stay, because they block for good. Entries already in a task file stay until crew next writes the list.

```
crew new "<title>" --on PARENT   # base = parent's branch, depends_on = parent; refuses a finished parent or a spike
crew dispatch TASK               # needs origin/<parent branch>, not a merged parent; records base_sha = the parent's tip
worker                           # gh pr create --base <parent branch>; PR body starts "Stacked on #N."
crew sync                        # the PR pass records pr_base (baseRefName); then git fetch origin (only for
                                 #   projects with a live stacked task, SENSITIVE_PATHS or a PR on another
                                 #   branch), move base_sha forward, print "<task>: needs a restack,
                                 #   <parent> moved|merged" and, for any task, "<task>: PR targets <pr_base>,
                                 #   not <base>"
crew status                      # children listed under their parent, with "needs restack: …"; a pr-open row's merge check
                                 #   says "PR targets …" and "stacked on …";
                                 #   a ready child of a parent in flight is listed on its own, "on <parent>"
crew restack TASK                # nothing to rebase but a PR to retarget → a "Retarget (…)" note: gh pr edit --base <base>;
                                 #   no rebase, never waiting on the parent; not twice (retarget_sent) unless --again
                                 # otherwise refuses while a live parent needs a restack itself (bottom-up),
                                 #   and a restack onto the commit it already sent (restack_sent) unless --again
  ├─ git fetch origin; target = origin/<effective base>:
  │     parent unmerged → the parent's branch; parent merged → the parent's base, following merged parents
  │     upwards (the default branch when a stack merges bottom-up)
  └─ crew followup TASK --note "…git rebase --onto <target sha> <base_sha>…
                                  git push --force-with-lease=<branch>:<origin/<branch> sha> origin <branch>…"
worker: rebase → checks → the note's push, as a command on its own
        → if the base changed: gh pr edit --base <new>; crew set TASK base <new>
        → if the PR targets another branch than base: gh pr edit --base <base>
        → crew hand-over TASK if it was pr-open, else its status as it was
```

- **`base_sha`** is the newest commit of the parent's branch that the task's own branch contains, the cut point for `git rebase --onto`. `crew dispatch` records it and `noteBaseSHA` (from `crew sync` and `crew restack`) moves it to the two branches' merge base. Once the parent is squash-merged or rebased, that merge base falls back to a commit before the parent's work, so the recorded value is kept for as long as the task's branch still contains it. When it moves, the old value goes to the front of `earlier_base_shas`, so `crew hand-over` can still find where the work in evidence from before the restack starts (`workIn`). Only `crew` writes either.
- **Whether a restack is needed is computed, never stored** (`restackReason`): the parent is `merged` or `abandoned`, or `origin/<parent branch>` isn't an ancestor of the task's local branch. It reads the refs as last fetched, so `crew status` is as fresh as the last `crew sync`.
- **Whether a PR needs retargeting is a question of its own** (`retargetReason`): the task is in flight with an open PR, `pr_base` (what `crew sync` last read from GitHub) isn't empty and isn't the branch the task belongs on now (`effectiveBase`: its `base`, or what a merged parent merged into, where GitHub moves the PR itself when it deletes the parent's branch), and `origin/<that branch>` exists, since GitHub can't target a branch it doesn't have. `crew sync` fetches for such a PR, so a branch pushed from elsewhere is seen. It applies to any task with a PR, stacked or not, and makes no GitHub call. `restackReason` doesn't consult it, so a parent whose PR targets the wrong branch never holds back its child's rebase. A rebase note carries the retarget whenever it's due; a retarget alone goes out only when the branch needs no rebase (`onBase`): a stacked task's holds its parent's latest commit, and an unstacked task's starts on its base (`base_sha` is on it). crew never rebases an unstacked task, so one whose branch doesn't start on its new base (moved to `main` off an abandoned parent, say) gets no note, and `crew restack` says why. This is what lets the lead move a task with `crew set TASK base` alone.
- **Before its first hand-over, a task isn't crew restack's.** Its own worker moves the branch and PR when `crew check-base` or `crew hand-over` refuses (see "Worker first run"), so `crew restack` refuses it (exit 4), `crew tick` holds it back and says why, and `crew sync` names who moves it.
- **A restack runs in a fresh session on Sonnet** (`startRestack`, `launchRestack`), which takes over as the task's worker. Resuming the worker's own conversation cost far more than the rebase: a median of 491k weighted tokens a restack on this machine, in November 2026, mostly for rereading a long context. The session gets the restack note and the task file's path, and nothing else: an unsent round, or word of a pause, waits for the next followup, which starts afresh on the task's model: the restack session's fingerprint takes in its prompt, so `followup` tells it from a worker's, even on a task whose own model is Sonnet, and gives that as the reason. It starts only while the task is `pr-open` and its worker isn't busy, and once the worker's process has closed (`launchSession`). A conflict with an unstacked task's base isn't a restack: `crew catch-up` sends it to the worker as a round.
- **The worker changes `base` and the PR's base, last.** `crew restack` returns as soon as the restack session has started. If it rewrote `base` itself, a rebase that then failed would leave a task that no longer looks stacked, with the parent's commits still in it.
- **A goal's `max_in_flight`** (`goalInFlight`) counts every task of a stack, as `MAX_WORKERS` counts every session. A deep stack is the case it's for.
- **`restack_sent`** is the commit the last `crew restack` asked the worker to rebase onto, and **`retarget_sent`** the base it last asked the worker to point the PR at. `crew restack` refuses to send the same one again unless `--again`, so a worker that couldn't restack isn't sent the same note in a loop. Only `crew` writes them.
- **`crew sync` never restacks.** `crew tick` does, through `crew restack`. Nothing restacks a whole stack at once: each restack is a background worker, and the next task up only needs one after the worker below it has pushed.
- **`crew observe TASK`** compares against `base_sha` when `origin/<base>` is gone.

### Sync and cleanup
- `crew sync` finds missing PR URLs by branch (`gh pr list --head`), records `pr_state`, `pr_base`, `pr_updated`, `ci_state` (from `statusCheckRollup`, by `rollup` in `cmd_ci.go`), `mergeable` (`conflicting` when GitHub says the PR conflicts with its base, `unknown` while it works that out) and `merge_state` (GitHub's `mergeStateStatus`, in lower case), and sets `status: merged` when GitHub says merged. Then, for each task in flight, it raises the risk of one whose branch touches a sensitive path (`raiseRisk`, see "Worker first run") and checks the stacks and each PR's base, as above. A project it can't load, with no clone on this machine say, holds up no other: sync names it, skips it, and exits 1 once it has synced the rest.
- `crew cleanup TASK|--merged` stops the worker and removes it from agent view (`removeSession`), then ends any background process still running in the worktree (`stopProcessesIn`: TERM, then KILL after 10 seconds), then removes the worktree (`git worktree remove`, or `wt remove --no-delete-branch --foreground` so the repo's remove hooks run) and deletes the local branch (merged tasks and done spikes only: `Status.Delivered`). It removes the worktree the task file records and any at the task's own path `$WORK_ROOT/<p>/<id>`: a failed Worktrunk dispatch leaves one there, unrecorded, and its branch goes too when it has no commits of its own. A task with no worktree anywhere gets no ledger change and no log line. The worker goes first so that it doesn't carry on in a deleted directory. Its leftover processes go next: a dev server it started in a background shell outlives `claude stop`, and would otherwise keep running, holding its port, after the worktree is gone. They're found by working directory: in `/proc` on Linux, with `lsof` and `ps` on a Mac. Only processes without a terminal are ended: one with a terminal is the user's, such as their shell sitting in the worktree. crew's own process and those that started it are left alone too. A worker whose process won't close keeps its worktree until a later cleanup; one that `claude rm` won't delete only gets a warning. A task whose worktree stays (not finished, uncommitted changes, a worker that won't stop, a remove that fails, such as a directory that isn't a worktree) is warned of last, as "<task>: worktree stays: <why>", and cleanup exits `exitNotYet`; crew tick then holds back that line rather than reporting the worktree cleaned up, so the leads hear it once. Cleaning up a merged parent is safe while tasks are still stacked on it: their branches contain its commits, a restack cuts at `base_sha`, and nothing reads the parent's local branch.

### `crew tick`
One pass over every project, run by `crew-tick.timer` every 3 minutes (the `crew-tick` job on a Mac), by the lead (at session start and for status), or by hand. A second tick while one runs exits at once (it doesn't wait for `.crew-tick.lock`). Each step is a `crew` command run as a process of its own, so one that refuses doesn't stop the rest. It prints one line per thing it did, and one per thing it holds back, with why; nothing otherwise. It keeps both for the leads (see [What the lead hears](#what-the-lead-hears)).

```
crew tick
  ├─ git fetch origin (soft). origin's host names another machine, and this one held the lease
  │    → stand down: crew-* sessions stopped, unpushed ledger work kept on
  │      lost/<host>-<time>, home reset to origin, services disabled; nothing else happens
  ├─ require_host: this machine holds the lease, or the tick stops
  ├─ crew sync --all: names any project it can't load, which the rest of the tick skips
  ├─ crew mcp sync: every project's mcp.local.json, then lead/.mcp.json
  ├─ for each task (a paused project's get only cleanup, feedback, ci-fix, catch-up and needs-input):
  │    merged or done, worktree still recorded   → crew cleanup (exit 4: held back, with why it stays)
  │    in flight, PR changed since last read     → crew feedback (the user's comments → a round;
  │                                                  collaborators' → questions for the user)
  │    pr-open, ci_state failing                 → crew ci-fix: reads the head's checks again; once all have finished
  │                                                  and one failed, a round "CI failed on <sha>", once a head; past
  │                                                  MAX_CI_FIXES rounds the branch caused, an unchecked Open
  │                                                  question instead
  │    pr-open, unstacked, mergeable conflicting → crew catch-up: reads the PR again; while it conflicts with the
  │                                                  task's base, a round "Conflicts with <base> at <sha>", once for
  │                                                  each commit of the base on origin (git ls-remote)
  │    working or addressing-feedback, its job   → crew followup --fresh --note "This task moved to <host>…"
  │      unknown here and no worktree here          (moved_here: a task that moved here; next tick its new job is listed)
  │    worker busy (mid-turn, or a prompt open)  → stop here, holding back what it would send; the next tick tries again
  │    review_rounds > last_round_sent           → crew followup
  │    interrupted (a pause cut its turn short)  → crew followup, which tells it to carry on
  │    working or addressing-feedback, no Open   → crew nudge: resumes it once to carry on; stalled again with
  │      question, worker not stopped, its turn     no new commit or change of status, or no worktree here,
  │      ended, no background work of its own     → an unchecked Open question for the lead instead
  │      running, and its transcript 8 min quiet
  │    an open nudge question, worker moved on     → crew settle: checks it off, and a needs-input task
  │      since (commit, status, followup)             waiting on nothing else goes back to its old status
  │    pr-open, needs a restack, parent doesn't, → crew restack (held back, with why, before the first hand-over,
  │      and restack_sent isn't the target yet      when the task isn't pr-open, its parent's restack comes first,
  │                                                 or its parent was abandoned)
  │    pr-open, no rebase needed, PR targets     → crew restack (a retarget alone)
  │      another branch, retarget_sent isn't base
  │    not needs-input, an open question         → crew set TASK status needs-input
  ├─ for each running goal:
  │    a note, a worker question it hasn't had,  → crew goal followup, once the goal lead is free and its project
  │      a spike's unsent report, or interrupted    isn't paused (held back, with why, until then)
  │    every task finished                        → crew goal done
  ├─ dispatchReady: the ready tasks of running goals, and those outside a goal whose
  │    go-ahead is met (tickDispatches), every unpaused project's together,
  │    highest priority first, then by project and ID (sortForDispatch)
  │    waiting on other tasks (pendingDeps)     → held back, naming those it waits for next
  │    the rest                                  → crew dispatch, each in turn (exit 4, a dispatch that has to
  │                                                  wait: held back with its reason, and the next task is tried)
  ├─ news/held-back: what this tick held back, replacing the last tick's
  └─ push_ledger in the foreground (soft): whatever a background push missed
```

The stand-down and the lease check are gates, not steps: they decide whether the tick does anything, so they run in the tick's own process rather than as `crew` commands of their own.

- **One rule for "waiting on you":** a task whose worker is idle and that has an open question, one its records leave unsettled, is `needs-input`. A task whose questions crew can't read, before `crew migrate` say, is left as it is, and tick says why. `crew tick` sets it, and clears it only for a question crew asked itself: `crew settle` checks off a nudge question once its worker moves on, and puts the task back in the status it had before `needs-input`. Whoever settles any other last question sets the status back: the worker when it's resumed with the answer, the lead otherwise. Going back automatically for those would hide the questions of workers still running on a prompt from before questions were checkboxes.
- **A worker whose turn ended mid-task is nudged, once** (`crew nudge`). A worker waiting on the user sets `needs-input`, so a turn that ended while the task still says `working` or `addressing-feedback`, with no Open question, ended by mistake (see "Stalls" under Assumptions to re-check). That holds whatever `claude agents` lists for it, short of `stopped`, which a pause or the user did on purpose. A worker waiting on background work it started (`Background`), a command or a subagent, hasn't stalled either, however long that runs: its status row names each piece, and the user judges the wait. When the transcript can't say what runs, the worker stalls as before, unless it shows a background subagent started: then crew can't tell whether its last notice has come, and holds the nudge. Once every subagent's last notice has come, the quiet time runs from it, since the notice is written to the transcript. The transcript must have been quiet for 8 minutes (`stallAfter`), since a worker you're talking to through `crew attach` ends its turn after every reply, and a resume ends the attach. Only a new commit on the branch or a change of status counts as progress after a nudge: a worker could answer every nudge with a Log line. A second stall without either becomes an Open question for the lead, naming the branch's head and the worker's transcript, which outlives its process. So does a stall whose worktree isn't on this machine: making it again can take minutes of a repo's hooks, and `crew followup --fresh` does it once the lead asks. The question stands until its worker moves on, and `crew tick` runs `crew settle` first for any task with one open: it checks the question off with `Settled: <what>` (a new commit since the question's head, a status change to anything but `needs-input` (tick's own mark for the question isn't one), or a followup logged since), logs `nudge question settled: <what>`, and puts a `needs-input` task with no question left back in the status it had before (`statusBeforeNeedsInput`): its worker's turn, or `pr-open` when tick marked a handed-over task. Only nudge questions, the question records of kind `nudge` (`QuestionNudge`), are settled this way: a worker's own, a collaborator's and a CI or conflict question wait for a person. A question about a missing worktree has no commit to compare, so only a status change or a followup settles it. `crew nudge` reads `claude agents` again under the ledger lock before it resumes anyone, so a worker resumed since tick looked isn't nudged.
- **Rounds wait for the end of the worker's turn.** Delivering one mid-turn would need `SendMessage`, which only a Claude session can call.
- **Only changed PRs are read.** `crew sync` records each PR's `updatedAt` as `pr_updated`, and `crew tick` runs `crew feedback` only when that is newer than `feedback_since`. A quiet PR then costs one API call per tick instead of four.
- **Nothing is sent twice:** `last_round_sent` for rounds, `restack_sent` for restacks, `retarget_sent` for retargets, and a nudge's Log line, `nudged: turn ended mid-task at <short sha>`, for nudges, until a new commit or a change of status. Red CI is recorded once for each head commit: a round's `CI failed on` line, or past `MAX_CI_FIXES` a `red-ci` question naming the head, is the record (`Task.CIReported`), not a key. So is what the worker found: `crew ci-summary --not-the-branch` ends the round's line with `(the branch didn't cause it)`, and such a round doesn't count toward `MAX_CI_FIXES` (`Task.CIFixes`). A conflict with the base is recorded once for each base commit, the same way: its `Conflicts with` line is the record (`Task.ConflictReported`).
- **CI is the worker's own business until it hands the PR over.** `crew ci-fix` acts only on a `pr-open` task whose PR is still open and whose head's checks have all finished, so a red build while the worker is still at it, or before a rerun ends, isn't sent. `ci_state` only spares a tick the call while CI isn't failing; `crew ci-fix` reads the checks again and decides.
- **So is a conflict with the base, and after the hand-over it's merged, never rebased.** `crew catch-up` acts only on a `pr-open` task that isn't stacked, whose PR is open, targets the task's base and conflicts with it; `UNKNOWN` (GitHub still working it out) waits for a later tick. The base commit is the base branch's tip on origin (`git ls-remote`), not GitHub's `baseRefOid`, which can lag behind it. The worker merges the base in and pushes without force, so the commits the user may have reviewed stay as they were. A stacked task's conflicts are a restack's. `mergeable` is crew tick's filter, like `ci_state`, and what crew status goes by when it can't read GitHub; neither acts on it without reading the PR afresh.
- **Dispatch comes last.** A review round resumes an idle worker, and a restack starts a fresh one in its place, without checking `MAX_WORKERS`, and a merged task's cleanup can stop a worker that is still busy. Dispatching after every other step means `crew dispatch`, which counts busy workers afresh, sees what this tick has already done. Rounds and restacks still don't check `MAX_WORKERS` themselves, so one sent while every worker slot is taken puts the crew over it until that worker's turn ends.
- **A task's `priority` orders the dispatch** (a whole number, higher first, empty is 0; set with `crew set`). It's one order across every goal and project, because `MAX_WORKERS` counts busy workers across them all: a free worker slot goes to the highest-priority task that its caps and dependencies let through. A task they hold doesn't hold back the ones after it, since caps are per goal and dependencies per task. (A project can set a lower `MAX_WORKERS` of its own, which holds back its tasks while another project's go ahead.) A value written by hand that isn't a whole number counts as 0, with a warning.
- **Outside a goal, tick dispatches only on a go-ahead.** The user's word to dispatch a task once another reaches `pr-open`, `merged` or `done` is its `go_ahead` key (`GoAhead`), which the lead records with `crew set`; the lead never watches for the moment itself. It's met once the other task's Log has the status line, or that task is merged or done, so a task that went past the status between two ticks still counts, and an abandoned one never does. It lasts only while the task is `ready`: `Task.SetStatus` clears it on any other status, so a task sent back to draft and made ready again needs a new word. Dispatching ends it the same way, and the news says what it was. Tick runs `crew dispatch --tick`, which checks `tickDispatches` again under the lock once the worktree is set up, so a go-ahead withdrawn or a goal abandoned meanwhile starts no worker.
- **A paused project gets nothing new** (see [Pausing](#pausing)). The tick checks each project once, and holds back the steps that would start a session, saying so: followups, restacks, goal followups, dispatches. The ones that only record still run.
- **Restacks need no word from the user any more.** `crew sync` still never restacks; `crew tick` does, bottom-up, only for a task that has been handed over, is `pr-open` and whose worker is idle. Before the first hand-over, `crew check-base` and `crew hand-over` have the task's own worker do it. A restack force-pushes the task's branch.

### What the lead hears
A lead hears, with each message the user sends it, what crew did since the previous one, and what `crew tick` is holding back. It doesn't have to run `crew tick` to find out, or wait to be asked.

```
crew tick, each thing it did                     → news/<day>.log: the time, the project, the line
crew set TASK status, crew hand-over, run by a   → news/<day>.log, the same way
  worker or goal lead
crew tick, what it held back                     → news/held-back, replaced at the end of each tick
crew lead --hook (SessionStart, UserPromptSubmit) → the news since the session's previous prompt;
                                                    its record is news/sessions/<session_id>
```

- **A session hears nothing from before it started.** Its start (SessionStart) or, failing that, its first prompt only begins its record: the time, and the held-back lines as they are. Each prompt after that hears the lines written since the record's time, then the held-back lines it hasn't been told. Each session keeps its own record, so two leads each hear everything.
- **No line is missed.** A line is timed and written under `.crew-news.lock`, and a session reads the news and moves its record's time under it too, so no line can land behind a time a session has already passed.
- **A held-back line is told once while it's held back.** The record keeps the held-back lines the session has been told, and drops one once a tick no longer holds it back. A reason that changes is a new line, so it's told; a task held back again later is told again.
- **Each lead hears its own scope:** `CREW_PROJECT`, so a lead for one project hears that project and a lead for every project (`all`) hears every one, with each line's project before it, since two projects can have tasks of the same name. A line about every project (a stand-down) reaches every lead.
- **Only leads hear it.** Workers and goal leads have an empty `CREW_LEAD_FINGERPRINT` (`inWorkerOrGoalLead`), so the hook prints nothing for them. What they do that the lead would want to know, a status they set or a hand-over, is written to the news instead. The lead's own `crew set` isn't: it knows what it did.
- **What doesn't fit is left out, oldest first.** A hook's output is cut at 10,000 characters (`hookOutputCap`), so the news gets what's left after the hook's other line, and a first line says how many lines were left out and where to read them.
- **News is this machine's own**, like `logs/`: it isn't ledger, and isn't committed. After a lease moves, the new machine's leads hear only what happened there. `crew tick` removes day files and session records older than 30 days.

### Goals
The user hands the crew a goal, a list of items or a column on the project's tracker, and a **goal lead** works through it without them. The interactive lead stays the user's interface to everything, goal leads included.

```
you ⇄ lead: what the goal is for, where its items come from, what bounds it
  lead: crew goal new "<title>" → the user's words into the goal file's Goal → your go-ahead
        crew goal start GOAL
          ├─ detached checkout ~/agent-work/<p>/_goal-<id> at origin/<default> (plain git, like the gardener's)
          └─ claude --name crew-<p>-goal-<id> --add-dir <home> --bg --agent goal-lead
               --permission-mode <LEAD_PERMISSION_MODE> --settings "<lead settings without agent, env: project and home>" "<prompt>"
  goal lead, for every item, in one turn: crew new … --goal GOAL → intake to the brief standard
        → brief-reviewer → findings settled → crew ready TASK, or parked (draft, with Open questions)
  crew tick: dispatches the goal's ready tasks, highest priority first, as MAX_WORKERS / the goal's max_in_flight allow;
             resumes the goal lead (crew goal followup) with the user's notes, its workers' questions and its spikes' reports;
             closes the goal (crew goal done) once every task is finished
```

- **A goal is a ledger file**, `projects/<p>/goals/NNN-<slug>.md`, with flat front matter (`status`: `draft`, `running`, `done` or `abandoned`; the goal lead's `checkout`, `lead_name`, `lead_job`, `lead_session` and `lead_fingerprint`; `unsent_notes`; `max_in_flight`) and the sections Goal (the user's words, quoted, including where the items come from), Items (each one with its task, written by the goal lead), Decisions and Log. Like a task file, it is the goal lead's record, and the session can be replaced.
- **A task belongs to a goal through its `goal:` key**, set by `crew new --goal`. `crew status` lists each goal with its tasks under it, grouped by where they stand: in flight; next, numbered in the order `crew tick` dispatches them (`sortForDispatch`); waiting on other tasks, with `after <tasks>`, in the order they can run (`inRunOrder`): each row after every row holding a task one of its own waits for (when two rows wait for each other, by what their top tasks wait for), and otherwise in dispatch order; drafts with open questions, under `parked`; and the other drafts, under `planning`. A goal that isn't running lists its ready tasks under `ready`, unnumbered.
- **Parked is a task state, not a goal one.** The goal lead parks an item by leaving its task in `draft` and asking its question with `crew ask`, so the rest of the goal carries on. The user answers through the lead, which records the answer in the task, settles the question with `crew answer` and passes it on with `crew goal note`.
- **The goal lead is told only what's new.** `crew goal note` records the user's words under the goal's Decisions and counts them in `unsent_notes`. A goal task's worker question is found from its records: an open question that waits on the goal lead and has no `routed` record is new (`unroutedQuestions`). `crew goal followup` adds a `routed` record for each question it sends, so none goes twice, and one the goal lead handed on to the user (`crew hand-on`) waits on the user and isn't sent again. Before `crew migrate` it sends no question, and sends them once the project is migrated. A done spike's report is sent once too, with its answer and the draft it informs, and `report_sent` records it. `crew goal followup` sends all three, once the goal lead is free, and resets them.
- **The goal lead works one turn per input** and never polls (its prompt, and `disallowedTools` without `ScheduleWakeup` or cron). Every turn starts in a freshly fetched checkout. It doesn't count toward `MAX_WORKERS`, which caps workers: what it produces is capped where it reaches the user, by the goal's `max_in_flight`.
- **Dispatches wait, saying why.** `dispatchChecks` refuses with exit 4 (`notYet`) when a task only has to wait: a paused project (checked first), a goal or go-ahead that no longer lets tick dispatch it (with `--tick`, which tick passes, since either can change while the worktree is set up), a dependency that isn't merged or done yet (`pendingDeps`), a cap, or a stacked parent that hasn't pushed. It counts the caps only once the dependencies are through, since counting the workers running asks `claude agents`. `crew tick` leaves out paused projects' tasks, skips a task with pending dependencies without running `crew dispatch` for it, and holds back the rest of exit 4 with the reason `crew dispatch` gave (the last line it printed, after `crew: `); it tries them all again next tick, and the leads hear each reason (see [What the lead hears](#what-the-lead-hears)). Any other refusal is a warning.
- **A wait can cross projects.** An entry of `depends_on` or `go_ahead` that starts `<project>/`, where project is a project's name, names a task in that project (`waitedOn`); any other entry names one in the task's own project, so a project crew doesn't know matches nothing, as an own-project name that matches nothing does. crew holds and releases the task the same way either way. Wherever it shows another project's task, it names it with its project (`namedFrom`), and the task waited on names, in its own project's status, the tasks elsewhere that wait on it until they're dispatched: `<project>/<task> waits on it` and `go-ahead for <project>/<task> once it's <status>`. Stacking never crosses projects: a parent is found among the project's own branches.
- **`crew status` shows what holds dispatch back**, from the same `pendingDeps`, `workerSlots`, `goalSlots` and `sortForDispatch`, so the two agree on dependencies, caps and order. It counts the caps once for each project and goal, not for each task. A cap set to something that isn't a whole number shows as `?`, with the error on that project's or goal's line. Each note means one thing:
  - `after <tasks>`: the dependencies that haven't merged, less any that another of them, or the task's stack parent, waits for too (`dependencies.next`); `crew tick`'s held-back news names the same ones. An abandoned one is always named, `<task> (abandoned)`, since it never will. A stacked task's abandoned parent counts, whether it's in `depends_on` or only the `base`.
  - `on <parent>`: a ready task whose parent is in flight. It can go once the parent's branch is on origin, which status can't see. When the task's own parent has merged, the parent named is the first task down the stack that hasn't (`liveParent`), since that's where `crew dispatch` puts the task.
  - `full` on a goal's line: the goal is at its `max_in_flight`.
  - `full` on the `workers running` line: no project has a worker slot free. A project may set its own `MAX_WORKERS`, higher or lower, so each full project's line says `workers full` with its own limit.
  - `go-ahead once <task> is <status>`: a ready task outside a goal that `crew tick` dispatches once that task gets there, and `go-ahead met: <task> reached <status>` once it has: the next tick dispatches it, as its caps allow. `go-ahead never met: <task> abandoned`, with `dispatch by hand`, when the task it waits on was abandoned.
  - `dispatch by hand`: a ready task no running or draft goal, and no go-ahead, will dispatch. `goal <id> full` beside it means a done or abandoned goal's cap still holds it; a bad cap on that goal is said there too, since status doesn't list the goal.
  - `N to learn; <spike> <status>, …` on a draft: its open items still to learn, from its records, and the spikes that inform it. `informs <draft>` on a spike.
  - `N draft(s)`: drafts outside a goal with no open questions and nothing to learn (no open item, every spike finished), counted rather than listed.
  - `automated review off` on a task: the lead's choice at intake (`auto_review`). Its other choices, `model` and `effort`, have columns of their own.
  - `paused (crew resume --project <p>)` on a project's line: nothing dispatches for it, whatever its groups say, until it's resumed. `interrupted by a pause` on a task: the pause cut its worker's turn short, and `crew tick` tells it to carry on once the project is resumed.
  - Status lists a project's next tasks even when it isn't cloned here, though `crew tick` dispatches only projects cloned on its machine.
- **Ending a goal** (`crew goal done` or `abandon`) stops and removes the goal lead, any background process still running in its checkout, and the checkout, and leaves the tasks alone. A note to a done goal reopens it, for items added later. The ready tasks of an abandoned goal are the lead's to dispatch.
- **Items come from wherever the goal says.** If that's an external tracker, the goal lead reads it with the tools its session has and changes nothing there. How to reach a project's tracker belongs in that project's `AGENTS.md`, never in this repo.

### Gardener
`crew gardener [--all|--project P]` runs two agents over each project, one after the other. Each has a cursor of its own, so one failing doesn't hold back the other. It exits non-zero if any run fails.

1. Fetches the default branch and moves `_gardener` to `origin/<default>`. This checkout always uses plain `git worktree`, whatever `WORKTREE_TOOL` says: both agents only read, so they don't need the project's per-worktree setup.
2. **The gardener** (`reviewCommits`): sets the review range to `gardener.last..HEAD`. On the first run it starts from the commit before `GARDENER_LOOKBACK`. With no new commits, it starts no session.
3. **The misses agent** (`sortMisses`, `tasksToSort`): picks the project's merged tasks whose merge (the Log's, `mergedAt`) is after the time in `misses.last` and that have a comment of the user's after an automated review (`Task.CommentsAfterReview`). On the first run it starts from the date of the default branch's newest commit before `GARDENER_LOOKBACK`. A task merged in the current minute waits for the next run, so one synced later in that minute can't tie with the cursor. With no tasks, it starts no session.
4. Each runs `claude -p --add-dir <home> --agent <gardener|misses> --permission-mode acceptEdits --permission-prompts none --max-turns … --settings "<gardener settings, env: project and home>" "<prompt>"` (`runAgent`), writing its output to `logs/`. The misses agent's prompt lists the task files, and under each the comments to sort (`tasksToSort`), so the agent doesn't pick them again.
5. On success, each updates its cursor and commits (`advance`): `gardener.last` to the head it reviewed, `misses.last` to the newest merge time it read.

### Review eval
`crew review-eval [--project P] [--task T] [--limit N] [--rubric PATH]` reruns the reviewer on code automated review once passed, where the user then found something it missed, and reports which of those misses it finds now. The user runs it by hand after changing the rubric, the reviewer's prompt or its model. crew never starts it: each case costs a review.

1. **The test set** is derived from the ledger, never stored (`evalCases`). For each merged task, each comment the user made in a round after an automated review (`Task.CommentsAfterReview`) is a case, and so is each fix task naming it (`Task.Fixes`), unless abandoned, against the task's last review. A case's ID is the same in every run: `<task>/round-<n>/comment-<id>` (`review-<id>` for a review summary) or `<task>/fix-<fix task>`. A review whose `Range:` line crew can't read gives no case. `--task` keeps one task's cases (a task of the project `--project` names, when it's given), and `--limit N` the first N. A paused project's eval waits (exit 4), and a project runs one eval at a time (`.crew-eval-<p>.lock`): two would move each other's checkout. Before it starts each session, the run checks that the project isn't paused and that the rubric and the installed reviewer still have the hashes it started with (`evalRun.goOn`). If not, it stops for good: the remaining cases are `not run`, and the report says the run was cut short. The hashes catch `crew upgrade`, which replaces both, even when its pause starts and ends inside one review.
2. **Rerunning a review** (`evalRun.rerun`): `_eval` is a detached checkout (`detachedCheckout`), moved to the review's head. When the clone doesn't have that commit, crew fetches `refs/pull/<n>/head`: a squash-merged PR's commits aren't on the default branch. The range is always the whole PR as it was, `<fork point>..<reviewed head>`, also for a review that read only the commits since an earlier one. Cases on the same review share one rerun, since the reviewer gets the same briefing for each.
3. **The briefing** (`evalBriefing`) has the skill's first line and four headings (SKILL.md step 3), holding only what existed when the review ran: the Goal's quote, the `(user)` Decisions dated before the review's day (a decision has no time), the user's comments in rounds before the review, and the range's commits. The PR's text isn't recorded as it was then, so it's left out. Nothing later goes in: it could hold the miss itself.
4. The reviewer runs as `claude -p --agent reviewer --add-dir <run's log dir> --add-dir <rubric's dir> --permission-mode auto --permission-prompts none --settings config/readonly-settings.json "<SKILL.md step 4's prompt>"` in `_eval`: in auto mode, as it does under a worker, with the read-only `allow` list.
5. **The judge** (`judge`, `parseJudgement`) is `claude -p --tools "" --permission-prompts none "<prompt>"`, run in the temp directory, away from any repo's CLAUDE.md. Its prompt holds the miss (an inline comment after its place, ``On `a.go:3`: …``), the brief and what the user had said before the review (`briefBefore`: the Goal's objective and the task's Context, Acceptance criteria and Out of scope, with an older brief's Structure, Plan and Constraints, which the reviewer's briefing leaves out, then the briefing's request, decisions and comments) and the report, and asks for `found`, `missed` or `not a review finding` on the first line (the kinds in `notAFinding`, which are `agents/misses.md`'s not-a-miss items), then the finding that matches. The reviewer never sees the miss. A case whose rerun or judgement failed is `not run`, and counts in neither total.
6. **The report** goes to `projects/<p>/review-eval/<YYYY-MM-DD-HHMMSS>.md` and is committed (`evalRun.record`): what the run tested with (the rubric's and the installed reviewer's paths with a short hash of each, `claude --version`, and the `--task`/`--limit` that narrowed it, or `all`, then why it was cut short, if it was), the totals (found, of found and missed), a comparison with the project's newest earlier full run (`lastFullEval`: a narrowed run is a trial, and a cut-short run or one that judged nothing is partial, so neither is ever the baseline) on the cases both judged (`compareEvals`: now found, now missed, new cases, and which of the three changed), and a line per case. Totals alone wouldn't compare: the test set grows as tasks merge. What each session was given and said is in `logs/review-eval-<p>-<time>/`, which the report names.

### Proposals
A proposal is an idea worth keeping that isn't ready to be a task: a gardener refactor, a misses agent's fix at the source, or something the user, a lead or a worker wants written down. `crew status` shows only how many are open, so they don't look like work in progress.

- **One shape for every source.** Each is a file from `templates/proposal.md`. Its `source` says who wrote it: `gardener`, `misses`, `user`, `lead` or `worker:<task id>`. `revisit_when`, optional, is the condition that makes it worth acting on.
- **`crew propose "<title>" [--why TEXT] [--revisit-when TEXT] [--source S]`** writes one from a title and a paragraph (under Why it matters), with `source: lead` by default and the evidence sections left empty. A `worker:` source must name one task of the project; crew records its full ID.
- **`crew proposals [--any-status] [--all|--project P]`** lists the open ones, or all of them with `--any-status` (for P, the default project, or every project), with their source, and `revisit_when` on a line below. The lead runs it at intake and raises any whose title or `revisit_when` touches the task.
- **`crew promote`** turns an `open` or `deferred` proposal into a draft task. The task's Context names the proposal and who wrote it, its `revisit_when`, and whichever of Why it matters, Proposal and First step have text (`Proposal.TaskContext`).
- **An accepted proposal stays with its task.** `crew set` given a proposal's file runs the proposal's check (`Proposal.CheckSet`) and none of a task's: once it's `accepted` with a `task`, it refuses a new or empty `task` and any other status, so a promoted proposal can't quietly lose the task it became. `crew` can't tell a lead from a worker, so this catches mistakes rather than locking the file: the lead repairs a wrong link by editing the front matter by hand.

### Project memory
A project's memory is `projects/<p>/memory.md`: durable facts about the project that the user approved and every agent working on it should know, mostly settled domain decisions that outlive their task and private working facts collaborators shouldn't see. It isn't status, work, the repo's conventions (AGENTS.md) or the user's taste (`~/.claude/CLAUDE.md`). Claude Code's auto memory can't do this job: it's per repository, so the lead and brief-reviewer, which run outside every repo, never see it, and nobody reviews what goes in.

```
any agent: crew remember "<fact>" --why "<reason>" --source S
  → a suggested record in memory-suggestions.records.jsonl; prints its ID   crew status counts it
lead ⇄ user: keep it? (crew show memory-suggestions: - [ ] <id> **<fact>** <reason>. (<source>, <date>))
             → the text after the ID, unchanged, into memory.md, then crew keep <id>;
             or crew decline <id> --why "<reason>"
session start, resume, clear, compaction: SessionStart hook → crew memory --hook
             → the memory of CREW_PROJECT, into the session's context
```

- **Agents suggest, the user approves.** Only the lead writes `memory.md`, on the user's say-so; `crew guard` blocks the worker and gardener roles from editing it. Everyone else suggests with `crew remember`, whose `--source` is checked by `ledgerSource`, as for proposals.
- **Every agent loads the whole file**, mechanically. A SessionStart hook with no matcher, in `lead/.claude/settings.json` (so goal leads too), `config/worker-settings.json` and `config/gardener-settings.json`, runs `crew memory --hook`, and Claude Code adds its stdout to the session's context. It runs again at every resume, clear, fork and compaction, so a session gets the memory as it is at that moment; a change made since reaches it at the next one. Launch-prompt lines would load only if the agent obeyed, and `--append-system-prompt-file` would keep a resumed session on its old copy.
- **The hook prints the memory of `CREW_PROJECT`**, after a line naming the file and the rule for weighing it (`memoryRule`, the only place that rule is written). It prints nothing for no project or `all`, so a lead started for every project, and brief-reviewer (a subagent gets no SessionStart), run `crew memory --project <p>` instead, as their prompts say. It always exits 0.
- **casual-observer gets none**, on purpose: its value is the read of a teammate who knows little. `crew observe` runs it with `readonly-settings.json`, which has no hooks, and without `CREW_PROJECT`.
- **The whole file is loaded**, and Claude Code passes on at most 10,000 characters of a hook's output, so the lead keeps `memory.md` under 9,000. Past the cap, Claude Code would replace the output with a 2,000-character preview and a file path, without asking the agent to read it, so `crew memory --hook` prints its header and an instruction to read the file instead (`hookOutputCap`). Loading an index and fetching entries on demand is the next step once a memory nears that.

### MCP servers for one project
A project's MCP servers, a tracker say, go in `projects/<p>/mcp.json`, the same shape as a repo's `.mcp.json`. A repo's `.mcp.json` doesn't fit: collaborators see it, and the lead, which doesn't run in the repo, never reads it. User scope doesn't either: it reaches every session in every project.

```
projects/<p>/mcp.json  (committed; a secret only as ${NAME}, a setting from the project's settings files, local.env for a secret)
  → projects/<p>/mcp.local.json   each server named <p>_<server>, ${NAME}s filled in
       → workers and goal leads of <p>: claude --mcp-config <it>   (rebuilt before every launch, resumes too)
  → lead/.mcp.json                every project's mcp.local.json servers
       → every lead, as the servers of its folder, approved by enableAllProjectMcpServers
       → a lead for Q: --settings {"disabledMcpjsonServers": [every server not in Q's mcp.local.json]}
```

- **crew fills in the values,** not Claude Code, so the rule is the same for every kind of session and no secret goes in a session's environment or on a command line. A value comes only from crew's settings, not the environment, so a worker the timer dispatches gets what one dispatched from your shell gets, as long as `local.env` holds the value itself: a `$VAR` in a settings file is still read from the environment.
- **Names are `<project>_<server>`** in both generated files. A project's name is `[a-z0-9-]`, so names can't clash between projects. A repo's own `.mcp.json` could still use such a name, which the prefix makes unlikely but doesn't prevent. One permission rule or `AGENTS.md` line works in every kind of session.
- **A resume takes no flags,** so a resumed worker keeps the `--mcp-config` path it started with. `launchSession` rebuilds the file first, so it's current. Every worker and goal lead starts with the path, whether or not its project has an `mcp.json` yet, so one added later reaches sessions already running. Generated files are never deleted: a project that drops its `mcp.json` gets one with no servers, which a resumed session can still load.
- **A lead for one project switches the others off** by exact name, from its own project's `mcp.local.json`, never by parsing names. It reads `lead/.mcp.json` as it is on disk, the file the session loads, so a server the last sync left there is switched off too. Leads get their servers from a file in `lead/`. The fallback, if `disabledMcpjsonServers` doesn't work as assumed, is a lead folder per project.
- **Keeping it current:** `crew tick` runs `crew mcp sync`. `crew install` and `crew lead` call the same code, `crew lead` before it starts. Building one project's file, as a dispatch does, never reads another project's.
- **A broken `mcp.json`** stops its project's dispatches and followups before anything starts, with an error naming the file and the setting, and `crew doctor` reports it. `crew mcp sync` reports it and leaves that project's `mcp.local.json` as it was.

### Public and private repos
```
public crew repo (code, no state)
  └─ git clone → ~/crew; crew setup
       ├─ origin → upstream, its push URL DISABLED: a ledger can never reach the public repo
       ├─ gh repo create <login>/crew --private --source . --remote origin
       ├─ config/crew.env from templates/crew.env → commit → push
       └─ crew host up (below)
another machine of the person's: git clone <their private repo> ~/crew; crew host up [--take]
```

### Hosting and failover

**Claiming the lease** (`crew host up [--take]`):
1. `crew install`.
2. Pull, write this machine's name in `host`, commit, push. A rejected push means another machine moved first: drop the claim and look again. Without `--take`, a lease another machine holds is refused.
3. Clone each project this machine has no clone of into `$WORK_ROOT/<p>/repo`, and record it in `local.env`.
4. If `$WORK_ROOT` isn't trusted yet, open Claude Code there for the user to accept the trust dialog (`trustWorkRoot`), since workers' background sessions can't show it. crew catches Ctrl+C and hangup until `claude` exits, so leaving it any way goes on to step 5. Without a terminal, `crew doctor` says how.
5. Enable the services (`crewServices`: `crew-tick.timer` and `crew-gardener.timer`, or on a Mac the jobs `crew-tick` and `crew-gardener`), and run `crew doctor`.

**Holding it:** every change takes `lock`, which runs `requireHost`: `host` must name this machine, and `.crew-lease-lost` must not exist. Every ledger commit starts a background push (`pushSoon`).

**Losing it** (another machine ran `crew host up --take`):
1. This machine's next background push is rejected, finds origin's `host` names the other machine, and creates `.crew-lease-lost`. From then on this machine refuses every change.
2. Its next `crew tick` fetches, sees the same, and stands down: its `crew-*` sessions stopped, what origin lacks kept on a branch `lost/<host>-<time>`, the home reset to origin, and its services off. That removes `.crew-lease-lost`, as a later `crew host up` would. The services go off last, so a stand-down that fails on the way leaves the tick on, and the next tick tries again.

**Carrying on, on the new machine:** its `crew tick` gives a working task whose worker and worktree aren't there a fresh worker (`movedHere`, `crew followup --fresh`). `crew followup` and `crew restack` recreate a missing worktree from `origin/<branch>`, or start over from `origin/<base>` when the branch was never pushed.

**Handing over on purpose** (`crew host down [--force]`): refused while a task worktree has unpushed commits; then the services off, sessions stopped, the ledger pushed, and an empty `host` pushed. `crew host up` on the next machine needs no `--take`.


- **Losing a machine loses little:** the ledger is pushed seconds after each change, and workers push their branch after every commit. Session transcripts stay on the old machine, which is why a moved task gets a fresh worker: principle 3 already lets any worker be replaced.

### Pausing
```
crew pause [--project P|--all] [--force]
  lock → projects/<p>/paused (by: crew pause, at, host), unless a pause other than crew upgrade's is there
       → busySessions: the projects' workers and goal leads mid-turn → interrupted: <time> on the file of each
         whose task or goal isn't finished
       → commit → unlock
  wrap-up: up to WRAP_UP_SECONDS (180, one tick), polling claude agents; then, under the lock, claude stop
           on any still mid-turn whose project is still paused, logged "stopped by crew pause before it ended
           its turn". Idle sessions are left as they are. A session that won't stop is named, and the pause exits 1
  --force: claude stop on every open worker and goal lead the projects' files record, busy or idle, finished
           or not, logged "stopped by crew pause --force"; then ends what closed ones left running in the
           background in their worktrees and checkouts (endBackgroundWork)
  every stop also ends the background processes in the session's worktree or checkout (stopProcessesIn), and
  sets interrupted on its file unless its task or goal is finished
  each worker's and goal lead's PostToolUse hook, crew pause --hook: CREW_PROJECT is paused → "record where you are, end your turn",
  and interrupted on the session's own file (markInterrupted, by the session_id on its input)
crew resume [--project P|--all]
  lock → remove the marks → commit; the next crew tick follows up each file with interrupted
```

- **The mark is in the ledger**, so it's committed, pushed, and holds on whichever machine runs the crew. `Project.Paused` and `Project.PausedBy` are the only readers. `by` is for code to read: a pause leaves another's mark alone, except one `crew upgrade` wrote, and the upgrade lifts only a mark it wrote, so the user's pause outlasts an upgrade.
- **Nothing starts a session for a paused project.** `crew dispatch` (once it takes the lock, and in `dispatchChecks`), `crew followup`, `crew restack`, `crew nudge`, `crew goal start` and `crew goal followup` refuse with exit 4 (`refuseIfPaused`), before their first side effect and again under the ledger lock, so a pause written in between holds. `launchSession` doesn't check: it runs after its callers' side effects, too late to hold them back. `crew gardener` skips the project. `crew review-eval` refuses with exit 4 before it starts, and checks again before each session it starts. The user's interactive leads are untouched.
- **Interrupted work carries on.** `interrupted` is set before the wait, so a pause cut short (Ctrl-C, a Bash timeout) still records it. A session the pause stops gets it too, busy or idle: an idle one may have been waiting on a background review, which the stop ends. `crew followup` and `crew goal followup` deliver it ("crew was paused while you were working…", `carryOn`) and clear it once the session has started, the way `crew followup` owns `last_round_sent`. `crew tick` only reads it. A session started before its settings had the hook starts fresh (its fingerprint changed) and rebuilds from its file.
- **The hook is added by `addPauseHook`**, not listed in a settings file, so only workers and goal leads get it. A lead running `crew pause` would otherwise be told to stop itself. The gardener doesn't get it either: it has no file to note where it stopped, and `crew gardener` would take an early end for a finished review and move `gardener.last` past what it didn't read. A gardener run that started before the pause runs to its end. Until the project is paused, the hook reads only `CREW_PROJECT` and the mark, since it runs after every tool call. Once it is, the hook also finds its session's file by the `session_id` on its input and marks it interrupted, once: a session idle when the pause began can start a turn later, when a background review reports back, and nothing else would record that it was cut short.
- **The wait holds no lock**, so workers can `crew log` where they stopped while it runs. The stop holds it, and stops only the sessions whose project is still paused, so a `crew resume` during the wait lets them go on, and no followup can start one between the check and the stop. `stopJobs` stops them together, with one 10-second wait, and `stopProcessesIn` then ends their background processes with one more, to keep that hold short.
- **A failed `claude agents` is never read as nothing running** (`listAgents`, where `agents` gives an empty list): the pause fails before it writes anything, a failed poll in the wait counts for nothing, and a job counts as stopped only once it's listed closed or not at all.

### Upgrading
```
crew upgrade [--yes]
               .crew-upgrade.lock, held to the end; a second upgrade refuses at once
               → lock (the host only) → refuse a dirty home
               → the newest v<version> tag upstream has (git ls-remote --tags upstream) → unlock
               → CREW_VERSION=<version> bin/crew version: the launcher downloads that release's binary;
                 if it can't (the release may still be building), refuse, with nothing changed
               → confirmUpgrade: the versions, the sessions mid-turn (busySessions), what happens to them;
                 then the y/N prompt on a terminal, or --yes; without either, refuse, with nothing changed
               → unless HEAD has the tag already (a run that stopped after its merge), pauseAndMerge:
                 pause every project, by: crew upgrade (see Pausing): the wait holds no lock
                 → lock → refuse a dirty home or a newer tag → git fetch upstream tag v<version>
                   → stillPaused: refuse a project resumed or added during the wait, or a session mid-turn
                     (one that woke during it)
                 → git merge --no-edit v<version> → unlock
                 a refusal lifts this run's marks, not an earlier run's; a conflict (only the person's own edits to crew's files can
                 conflict) stops with the merge left in progress, the crew still paused
               → the new version's bin/crew install (--yes with --yes); a failure stops, the crew still paused
               → resume the projects whose mark says crew upgrade
               → remove the other versions' binaries from bin/release/
```

- **The upgrade pauses the crew**, so no worker or goal lead is mid-turn when the release is merged. A session that wakes during the install isn't caught: the install takes seconds. It's what `crew upgrade` always does, behind a yes: the user chose a confirmation over an option to wrap up or a refusal while sessions work. A lead runs it once without `--yes` to get the text to show the user, then again with `--yes` on their go-ahead.
- **The upgrade knows its pause by the mark**, not by memory: it lifts every mark whose `by` is `crew upgrade`, so a run cut short (Ctrl-C, a closed terminal, a lead's Bash timeout) leaves marks the next one lifts. A project the user paused keeps its own mark. A failure before the merge lifts the pause it made, but not marks an earlier run left, whose release may be merged and not installed. Once the merge has begun, the crew stays paused until the release is installed and the ledger migrated (`runNewVersion` runs the new version's `crew install`, then its `crew migrate`): after a conflict git takes no ledger commit until the merge is settled, and after a failed install the sessions would resume on a half-installed release. `crew upgrade` run again then finds the tag in HEAD, so it pauses nothing, installs, and lifts the marks.

A session keeps the agent file and settings it started with, so after an upgrade:

- **Workers and goal leads** start fresh, not resumed, the next time crew has something for them, when their instructions or settings changed (`<prefix>_fingerprint`, see `relaunch`), or a worker's model or effort did (`worker_model`, `worker_effort`). They rebuild from their task or goal file. One whose didn't change keeps its conversation.
- **A cold worker with a big context starts fresh too** (`coldResume`, in `followup`). Its prompt cache lasts an hour after its last request, so resuming it later writes the whole context to the cache again. Once that context reaches 100k tokens, a fresh worker rebuilding from the task file costs less: on this machine's workers in November 2026, it did in 61 of 70 such rounds, and lost below 100k. crew reads the last request from the session's transcript, by its reply's timestamp rather than the file's, since a session writes other entries after it, and leaves out its subagents' requests, which keep no cache of the session's. A transcript that can't say, because there's none, it holds no request, or a line in it doesn't read (a reply cut off as it was written, say), resumes as before. Goal leads always resume: they don't go through `followup`.
- **Interactive leads** are the user's sessions, so crew never restarts them. `crew lead` puts `leadFingerprint` in the session's environment as `CREW_LEAD_FINGERPRINT`, and the lead's UserPromptSubmit hook, `crew lead --hook`, prints a line once it differs from the current one, which Claude Code adds to the prompt. The lead tells the user to start a new `lead`. `claude` strips the variable, and `sessionSettings` sets it empty, since a background session takes the environment of whatever started Claude Code's daemon (a lead's own `claude agents`, say). So goal leads, which share the lead's settings, never hear it.

A home moves only from release to release, so its agent prompts and its binary always come from the same one. Releases are made in the public repo: pushing the tag `v<version>` (it must match `VERSION`) runs `.github/workflows/release.yml`. The tagged commit is a bump PR's merge commit, whose push to `main` already started the tests every pull request gets (`test.yml`), so the release waits for that run (`.github/main-checks.sh`) rather than run them again: it fails, naming the run, unless the run passed, and runs `test.yml` itself only when `main` has no run on the commit, or only cancelled ones. A run passes when every job succeeded, and `.github/suites-passed.sh` allows one exception, for `main`'s run and the release's own alike: a macOS job that never got a runner doesn't count, since it ran no tests and GitHub often has no Mac free. A rerun that gets no Mac doesn't undo an earlier attempt's result: the Mac job is judged by the last attempt that got a runner, so the script reads the jobs of every attempt. Pull requests' CI makes no such exception. Once the tests have passed, one way or the other, the release builds `crew-Linux-x86_64`, `crew-Linux-aarch64`, `crew-Darwin-arm64` and `crew-Darwin-x86_64` with the version stamped in, and publishes them as the tag's release, titled `crew <version>`, the tag's message as its notes. It refuses a lightweight tag, for which `gh` would publish the commit's message instead. The workflow runs only in the public repo, so a private home that pushes a tag builds nothing.

## Assumptions to re-check when Claude Code updates

Built against Claude Code 2.1.281–2.1.285 docs and CLI (September 2026); the portable crew (the home, the lease) against 2.1.296 (October 2026).

- **Live checks still open** for the portable crew, each in a person's real setup:
  - L4: a question the lead ticks reaches `origin` within seconds as "edit projects/…".
  - L5: brief-reviewer's `git -C` commands run without a denial or a prompt (check its transcript). No allow rule covers them since 0.5.1: its reads are assumed to count as Claude Code's built-in read-only git, and auto mode's classifier judges the fetch.
  - L6: a failover drill with one `pr-open` and one `working` task: `crew host up --take` on another machine, its tick re-homing the working task, and the old machine standing down when it's back on the network.
  - L7: a goal lead started with the lead's settings minus `agent` runs as goal-lead.
- **Live checks on a Mac** (0.3.0), each in a person's real setup. None has run yet:
  - M1: a clone of the private home in `~/crew`, `~/crew/bin/crew install` with no Go installed: the binary downloads and runs without a Gatekeeper prompt (`codesign -dv ~/crew/bin/release/crew-0.3.0` shows a signature: Go's linker signs darwin/arm64 ad hoc, and `curl` sets no quarantine attribute), `crew doctor` passes, and `crew host` shows the name from `scutil`.
  - M2: after `crew install`, a logout and login leave the jobs off (`launchctl print gui/$(id -u)/crew-tick` fails): the plist's `Disabled` holds.
  - M3: `crew host up --take`: `launchctl enable` overrides `Disabled`, `crew-tick` runs every 3 minutes (`~/crew/logs/crew-tick.log`), and a tick reaches `claude` and `gh` and pushes the ledger with no Keychain prompt or auth error: a LaunchAgent in the `gui` domain is assumed to reach the login Keychain and the ssh-agent.
  - M5: workers a tick dispatched keep running when it ends: `AbandonProcessGroup` is assumed to do what `KillMode=process` does (L2 on the Mac).
  - M6: `crew cleanup` on a merged task stops a dev server left in its worktree and leaves a process started from a terminal there alone. Swap real `ps` and `lsof` output into `proc_test.go` while there.
  - M7: after the Mac sleeps and wakes, the ticks carry on. `crew host down` turns the jobs off, and they stay off after a logout and login.
  - M8: L6, the failover drill, between the Linux machine and the Mac, both ways. On the Mac, the stand-down runs inside `crew-tick` and its last step boots that job out, which ends the tick: `~/crew/logs/crew-tick.log` says "stood down", the home is reset, `.crew-lease-lost` is gone, and `launchctl print gui/$(id -u)/crew-tick` fails.
- **A lone `crew …` call is approved by the `Bash(crew *)` allow rule without the classifier, and a background command's completion notice carries its exit status and output.** `pr-review` launches `crew codex` that way and reads a stall (124) or a failure from the notice. From the permissions docs, not live; the check is a worker's automated review after an upgrade: its `- Reviewers:` line names Codex as having run, or as failed for a stall or failure, never a denial.
- **Releases** have been made since v0.1.0, which checked the Linux side of what follows. `bin/crew` fetches `https://github.com/isaacjwilliams/crew/releases/download/v<version>/crew-<uname -s>-<uname -m>`, GitHub's documented download URL for a release asset, with `curl -fsSL` (which follows GitHub's redirect to its storage). `.github/workflows/test.yml`, whose run on the tagged commit the release waits for, assumes `actions/checkout@v7` and `actions/setup-go@v7` (with `go-version-file`), and that `ubuntu-latest` has jq, util-linux and shellcheck for the test suites and lint; `release.yml` assumes `gh release create --notes-from-tag` reads the annotated tag's message from the local clone, hence the explicit fetch of the tag. `main-checks.sh` assumes a tag push's `GITHUB_SHA` is the tagged commit, which the runs API listed as v0.30.0's release run's `head_sha`; and that `gh run list --workflow test.yml --branch main --event push --commit <sha>` lists only the run the push to `main` started, not the release's own run on the same commit, with its latest attempt's status and conclusion, the conclusion empty until it finishes (checked against v0.30.0's commit on 2026-11-30, after its failed jobs were rerun, and a queued run). `suites-passed.sh` assumes that a job that never got a runner has `runner_id` 0 in GitHub's REST API (seen on test run 46707643401's `macos` job, cancelled while queued); that a run's `run_attempt` is its latest attempt's number, and `gh api repos/<repo>/actions/runs/<id>/attempts/<n>/jobs` lists attempt n's jobs, those carried over from earlier attempts included, all on one page for `test.yml`'s few (checked on that run's two attempts, on which the jobs list's `filter=all` got HTTP 502); that the runner has `jq`; and that a called workflow's jobs are named `<calling job> / <job>` (seen on v0.30.0's release run). `release.yml`'s publish job relies on GitHub's documented rule that a job whose `needs` was skipped or failed is skipped too unless its `if:` says otherwise, here with `!cancelled()`, and assumes that a job GitHub cancels for lack of a runner doesn't make `cancelled()` true: the user's check on the next release is the first run of it. The first release that runs the suites itself while GitHub has no Mac is the first live run of that path. Not yet checked: the Darwin binaries, which v0.3.0 is the first to have.
- **Settings and instructions for the lead in `lead/`:** a project's `"agent"` setting picks a session's agent. From the docs, not live: `claudeMdExcludes` (absolute-path globs, any settings layer) keeps a CLAUDE.md out of a session, and CLAUDE.md files in parent directories load by default, hence the exclude for the home's `CLAUDE.md`. `auto` can't come from a project settings file, so the mode is passed on the command line (`LEAD_PERMISSION_MODE`).
- **`initialPrompt` is prepended to a prompt given on the command line** (`lead "<request>"`), and can't be skipped. From the `sub-agents` docs, not live. The lead's `initialPrompt` tells it to start on a request that follows.
- **Cloud sessions were ruled out** for the lead: they load no user-level agents or plugins, run on throwaway machines, and have no `--bg`.

- **Agent view / background sessions** (`--bg`, `claude agents --json`, `claude rm`) are a research preview. Their output formats are the most fragile things crew reads.
- **Resuming a background session:** `claude --resume <session> --bg` with launch flags (`--agent`, `--settings`, …) starts a copy under a new session, whether or not the session's process is still open. 2.1.284 says so in a `note:` line ("keeps its own saved options, so the flags you passed started a copy… Without flags, the same command continues <session> itself") and prints the job ID in color. `crew followup` resumes with no flags and relies on the session keeping its agent, permission mode, auto-compact window, settings and `--add-dir`. A finished session also keeps its process open for about an hour (state `done`, `pid` set), and resuming it then starts a copy too ("session <id> is already running in the background"), so `crew followup` runs `claude stop` on it first. A live run confirmed both causes of a copy. On 2.1.328 a live run confirmed that a resume after `claude stop` continues the session in place, and timed it. For about 3 seconds `claude agents` lists the old entry (`done`, `pid` null). Then the new process shows `working` with a `pid` and no `status`, then `idle`, then `busy`. Its transcript still ends with the last turn until about half a second after the process shows, when the prompt is written. In that half second the session reads as idle, and a second `crew goal note` stopped it or resumed it into a copy. The resume touches the transcript and appends metadata before the prompt (seen in the 2.1.328 code), so a changed transcript isn't enough: `waitForLaunch` waits for a prompt or a reply past where the transcript ended before the launch, and `launchSession` sends nothing to a session whose process stays open.
- **Removing a background session:** the agent-view docs say `claude rm` removes a session from the list, and leaves "a worktree you created yourself and started the session inside". They don't say whether it ends a process that's still open, so `crew cleanup` runs `claude stop` first. That `claude rm` needs no confirmation when run without a terminal hasn't been confirmed by a live run.
- **Confirming a launch:** `crew` counts a launch as started once `claude agents` lists the job with a `pid` and a `sessionId` that starts with the job ID, and the session's transcript has a prompt or a reply past where it ended before the launch, or it has none: a resumed process takes its prompt a moment after it shows ("Resuming a background session"). On 2.1.296 every job's ID was its session's first 8 characters. A resumed job's `pid` and `sessionId` come from its live process. A process that has just started can show a new session ID before it loads the resumed one. A resume of a missing session ends in `failed` about 10 seconds after launch ("source session … not found"). This comes from one incident and from reading the 2.1.296 code; a live run hasn't confirmed the timing.
- **A resumed background session keeps its model and effort.** crew passes `--model` and `--effort` only on a fresh start (`launchSession`), and starts a worker fresh when its task's model or effort changed, so a resume relies on the session keeping what it started with, like its other launch options. Not confirmed by a live run. Check: dispatch a task with `model: sonnet` and `effort: medium`, `crew followup` it with a note, and see in its transcript that the replies before and after the resume ran on Sonnet, and name `"effort":"medium"`.
- **A Haiku worker runs in auto mode.** From 2.1.293, `haiku` resolves to Haiku 5.5 on the Anthropic API, which supports auto mode. Earlier versions resolve it to Haiku 4.5, which doesn't, so the session would start in Manual instead (the `model-config` and `permission-modes` docs). That's why `minClaude` is 2.1.293. Not confirmed by a live run. Check: dispatch a task with `model: haiku` and see that it runs its tests without a permission prompt.
- **`--autocompact <auto|tokens>`** sets a session's auto-compact window (100k–1M, per `claude --help` in 2.1.285) and overrides the user's `autoCompactWindow` setting. Workers on a 1M model otherwise compact at about 967K. That a resumed worker keeps the window it was started with hasn't been confirmed by a live run.
- **AGENTS.md loading** is automatic only when no `CLAUDE.md`/`CLAUDE.local.md` is present, unless Project instructions is set to `claude-md-and-agents-md`.
- **`--settings` given a JSON string** (every worker, goal lead and gardener) is assumed to apply the same way as a file, hooks included. This hasn't been confirmed by a live run.
- **Resumed conversations keep their system prompt** until they're compacted (`--system-prompt-snapshot`, on by default). We assume that includes the `--agent` instructions, so a resumed worker or goal lead runs on the agent file it started with, and `relaunch` starts one fresh when that changed. This hasn't been confirmed by a live run.
- **A continued lead (`lead -c`, `lead --resume`) isn't told it runs on old instructions.** It's a new process, so `crew lead` gives it the current `CREW_LEAD_FINGERPRINT`, and `crew lead --hook` stays quiet. But the CLI reference ("System prompt flags in resumed conversations") says the system prompt is recorded on a conversation's first request and reused after `--continue` and `--resume` until it's compacted, and an agent's prompt replaces the system prompt (`sub-agents`). So a lead continued after an upgrade keeps its old `lead.md`, while its settings file is read afresh. This is a known gap. Check: change `agents/lead.md` in a test home, `crew install`, run `lead -c`, and ask it to quote the new line.
- **UserPromptSubmit hooks** in `lead/.claude/settings.json` fire on every prompt the user sends a lead, and plain stdout on exit 0 is added to the context Claude sees with the prompt, up to 10,000 characters (the `hooks` docs). Whether they fire for a `--bg` goal lead's resumes doesn't: its settings set `CREW_LEAD_FINGERPRINT` empty, so the hook prints nothing. Also assumed: the hook's input carries the session's `session_id`, which `lead -c` and `lead --resume` keep, so a continued lead hears what happened since its last prompt; SessionStart hooks fire before the `initialPrompt`; and `hook_event_name` names the event. Not confirmed by a live run. Check: in a lead session, after a tick has acted, send any message; the lead should know what the tick did.
- **Session names:** `claude --resume <name>` resumes by name, and an interactive session whose name is already live gets a variant of it. A lead session is named `lead`, or `lead-<project>` for one project, so several past sessions share a name.
- **Environment:** a background session (`claude --bg`) gets the environment of Claude Code's daemon, not of the `claude --bg` that asked for it. The first `claude --bg` on a machine starts the daemon, and every later session, whatever its project, gets the daemon's environment. Seen live on 2026-11-10 (2.1.319) in `/proc`: a daemon started by crew's launch of one project's worker gave that `CREW_PROJECT` to every session after it, including other projects' workers. So crew gives a session its project and home in its `--settings` `env` (`sessionSettings`), which Claude Code sets for the session and the commands it runs; that this reaches a live `--bg` session's hooks and shell hasn't been confirmed by a live run. `PATH` isn't set that way: a settings `env` value replaces a variable and can't add to it, and a session needs the user's own `PATH` for their tools. It gets the daemon's `PATH`, which finds this home's `crew` whoever started the daemon: the systemd units, the launchd jobs and crew's `claude` put `bin/` first, and a daemon started from your own shell finds `crew` through the `~/.local/bin` link, as long as that's on your `PATH`.
- **Auto mode** (`--permission-mode auto`) needs a plan that has it. The lead and workers default to it, and `crew review-eval` runs its reviewer in it with `claude -p`, which isn't confirmed live.
- **`crew review-eval`** (not confirmed live): `claude -p --agent reviewer` prints the reviewer's report, its final message, on stdout; `--tools ""` leaves the judge no tools. Check: `crew review-eval --project <p> --limit 2` on a real project, then read its report and the run's log directory.
- **Stacked PRs on GitHub:** when a merged PR's head branch is deleted, GitHub retargets the open PRs based on it to the branch it merged into; deleting an unmerged branch closes them instead. Without the deletion, a child PR keeps targeting the merged branch until its worker runs `gh pr edit --base`. Either way the child's branch needs the rebase.
- **A PR's mergeability on GitHub:** `gh pr view --json mergeable` is `CONFLICTING` against the base branch as it is now, and `UNKNOWN` while GitHub works it out. `baseRefOid` isn't the base as it is now: on 2026-11-15 an open PR whose head was pushed after `main` moved still gave an older `main`. So `crew catch-up` reads the base's commit from origin.
- **Whether GitHub would merge a PR now:** `crew status` reads `gh pr view --json reviewDecision,mergeStateStatus`. It takes `reviewDecision` `CHANGES_REQUESTED` and `REVIEW_REQUIRED` to stand in the way, and `mergeStateStatus` `BEHIND` only when the branch rules want the branch up to date with its base, and `BLOCKED` for any branch rule still unmet, a required check that hasn't reported included. Neither has been seen live on a repo with branch rules; the stub `gh` sends `APPROVED` and no merge state. Check: on a repo whose branch rules need a review and an up-to-date branch, open a PR and run `gh pr view <url> --json reviewDecision,mergeStateStatus` before and after approving it and after its base moves.
- **Attaching to a worker** (`crew attach`): an attached client leaves the session's agent state as it was, so an idle worker still takes a followup, and the resume ends the attach. A live run with `claude attach` confirmed both: `crew tick` resumed the attached worker with a message, and the attach ended. Check after an update: attach to an idle worker, run `crew followup TASK --note hi` from another terminal, and see that the followup goes through and the attach ends.
- **A restack in a fresh session:** `crew restack` relies on a fresh Sonnet session doing the restack from its note and "Workflow: restack" alone, reading the task file only where a step needs it, and on the next followup starting afresh on the task's model. Neither has been confirmed by a live run. Check: let a real restack run after the release, see the next review round start a fresh session on the task's model, and weigh the restack session's transcript (input 1, cache write 2, cache read 0.1, output 5) against a resumed restack's median under "A restack runs in a fresh session".
- **A cold worker started fresh:** `followup` relies on a fresh worker addressing review rounds from the rounds and the brief's bounds alone as well as a resumed one would, and on one taking over after a question carrying on from its unfinished work, uncommitted changes included. Neither has been confirmed by a live run. Check: after a worker has been idle for over an hour with a big context, send it a review round, and see the Log say it started fresh and its replies and commits read as a resumed worker's would; then answer a question a worker asked mid-task, after the same wait, and see it carry on without redoing or losing its work.
- **Codex** (built against `codex-cli` 0.167.0): the `codex exec` flags and event shape `cmd/crew/cmd_codex.go` uses, mirrored in `tests/stubs/codex`, and its usage only in `turn.completed` (true of all 103 events files of reviews on this machine on 2026-11-16). Run `codex exec --help` after upgrading it.
- **Worktrunk** (built against `wt` 0.78): the `switch`/`remove` flags and JSON shape `cmd/crew/worktree.go` uses, mirrored in `tests/stubs/wt` and `fakeWT`. Run `wt switch --help` after upgrading it.
- **Frontmatter hooks** in `~/.claude/agents/` run without a workspace-trust prompt; project-level agent hooks would need trust.
- **Workspace trust** covers the folders below the one it was accepted in. Seen live on 2026-10-21: trust accepted in `~/crew/lead` was recorded in `~/.claude.json` for the repo's top level, `~/crew`, and `claude` in `~/crew/lead` then didn't ask again. `crew doctor` counts a folder above as trust for that reason. Background sessions are assumed to inherit it the same way from `~/agent-work`; that hasn't been confirmed by a live run.
- **MCP servers for one project** (not confirmed live). Each says how to check it, after `crew install` with a project that has an `mcp.json`:
  - A background session started with `--mcp-config <file>` gets those servers. Check: a dispatched worker for that project finds their tools with ToolSearch, and one for another project doesn't.
  - A session resumed without flags keeps its `--mcp-config` and reads the file again. Check: `crew followup` that worker; `claude agents` shows the same session, not a copy, and it still has the tools. Then remove the `mcp.json`, run `crew mcp sync` and follow up again: it resumes cleanly.
  - A stdio server gets the `env` values in its config as written. Check: a stdio server whose key comes from `local.env` starts and works.
  - Claude Code reads `.mcp.json` from `lead/`, the session's folder, not from the home's git root, and `enableAllProjectMcpServers` in `lead/.claude/settings.local.json` approves those servers, with no prompt. The docs list that setting as settable in any file. Check: `lead` lists the servers in `/mcp` without asking to approve them.
  - `disabledMcpjsonServers` passed with `--settings` keeps those servers from connecting, over `enableAllProjectMcpServers`, with no approval prompt. The `mcp` docs say it "blocks it in every permission mode"; that it wins over `enableAllProjectMcpServers` is assumed. Check: with servers for two projects, `lead --project Q` has only Q's tools, and `/mcp` shows the other project's disabled or absent. If not, the fallback is a lead folder per project.
  - An OAuth login made in one session serves background sessions. The `mcp` docs say Claude Code keeps sign-ins per endpoint, so a login for a server's URL is assumed to serve every server with that URL, the one in `lead/.mcp.json` and the one in a worker's `mcp.local.json` alike. Check: sign in once with `/mcp` in `lead --project <p>`, then a dispatched worker for `<p>` uses the server.
- **`/simplify` with a range as its target** (not confirmed live): a background worker can run Claude Code's built-in `/simplify` skill. Its prompt (2.1.325) reviews a target it's given instead of its default diff, `@{upstream}...HEAD`, which is empty once the worker has pushed, so the exhale names the branch's range. Check: in a worker's transcript, the exhale's `/simplify` call names `<fork>..HEAD`, it reviews that diff, and the edits the worker keeps stay on the lines the branch changed. Also check that the exhale's review agents run on Sonnet, which the worker's instructions ask for: in the worker's `<session>/subagents/agent-<id>.jsonl`, their `message.model` is a Sonnet, while the worker's own messages and a `general-purpose` agent started outside `/simplify` keep theirs.
- **Skills from `--add-dir`** (not confirmed live): the skills docs say Claude Code loads `.claude/skills/` from a directory passed with `--add-dir`, and watches it for changes. Workers and goal leads get `pr-review` that way, from the home; a plain `claude` session elsewhere doesn't. A skill there whose name clashes with one of the repo's own is run as `/<prefix>:pr-review` (2.1.309 and later). `${CLAUDE_SKILL_DIR}` in a skill's text is its own folder. To check: after `crew upgrade`, `/pr-review` is offered in a worker session and not in a `claude` session outside the home.
- **Tool inheritance:** an agent without `tools:` inherits every tool in its session, MCP servers included, also when it runs as the main session with `--agent`. `disallowedTools` names that don't resolve are assumed to be ignored. Neither has been confirmed by a live run.
- **SessionStart hooks** from `--settings` and from `lead/.claude/settings.json` are assumed to fire for `--bg` sessions, for their resumes (`crew followup`), after compaction, and in `claude -p` (the gardener), and not for subagents. The `hooks` docs list the sources (startup, resume, clear, compact, fork), say plain stdout reaches the context, and cap it at 10,000 characters; the rest is inferred, and none of it has been confirmed by a live run. Whether each resume adds another full copy to the context, beside the one already in the transcript, is also unchecked.
- **PostToolUse hooks** (the `hooks` docs): matcher `*` fires after every tool call, and `{"hookSpecificOutput": {"hookEventName": "PostToolUse", "additionalContext": "…"}}` on stdout hands Claude the text, up to 10,000 characters. The hook's input on stdin carries the `session_id` of the session it runs in, which `markInterrupted` matches against `worker_session` and `lead_session`. `crew pause --hook` relies on it reaching a `--bg` session mid-turn, and on the session then logging and ending its turn. Not confirmed by a live run. Check: dispatch a tiny task, and while its worker is mid-turn run `crew pause --project <p>` with a long `WRAP_UP_SECONDS`; the worker logs where it is and ends its turn before the wait runs out, and `crew resume` then has the next tick follow it up. Background subagents a stopped session started carry over to its next process (the `agent-view` docs, "The supervisor process"), so a pause can't end them; whether one that finishes starts the stopped session again while it's paused hasn't been checked.
- **What a session loads of the user's setup** (`lean.go`), from the `settings` docs; only `enabledPlugins`, `skillOverrides` and `disableClaudeAiConnectors` were checked live, with `/context` (2.1.328):
  - `enabledPlugins` with `false` in `--settings` turns off a plugin the user's settings enable.
  - `skillOverrides` with `"off"` turns off a skill by its folder's name, a synced one included, a command file by the name Claude Code gives it (`a/b.md` and `a/b/SKILL.md` are both `a:b`, as its 2.1.328 loader names them; not confirmed live), and a bundled one by its name, wherever it comes from: the repo's or crew's of the same name too (hence `theirs`). `bundledSkills` lists the bundled skills as of 2.1.328: a new one stays on in every role until it's listed. `disableBundledSkills` was ruled out: it also turns off `simplify` and `security-review`, which workers use.
  - `deniedMcpServers` with `serverName` in `--settings` turns off a server by name in every scope, the repo's `.mcp.json` and `--mcp-config` included (hence `theirs`). Not confirmed live.
  - `enabledPlugins` with `false` turns off a plugin by its id whichever settings file enables it, the repo's included (hence `theirs`). Not confirmed live.
  - `enableArtifact: false` takes the Artifact tool away. Not confirmed live.
  - `--strict-mcp-config` was ruled out (it drops the repo's and the project's servers), as were `--setting-sources` (it drops the user's model and effort) and `syncClaudeAiSkills: false` (it moves the synced skills into a `.trash` folder).
  - Check: `/context all` in a fresh `lead` and in a worker of each project lists only what that role and project keep, and `ls -a ~/.claude/skills ~/.claude/plugins` is the same before and after.
- **Hooks from `--settings`** fire for tool calls in subagents, with `agent_type` set, while frontmatter hooks run only for their own agent. `Agent(<name>)` deny rules block one subagent type. Neither has been confirmed by a live run.
- **Background subagents:** `background: true` keeps brief-reviewer in the background even where fork mode is off, so the lead stays free to talk while it runs. Its result arrives in a later turn as a completion notification. A background subagent keeps Read, Grep, Glob and Bash, which is all brief-reviewer uses. Documented in `sub-agents`; not confirmed by a live run.
- **CLAUDE.md in subagents:** a subagent loads the whole CLAUDE.md hierarchy (`~/.claude/CLAUDE.md`, the project's CLAUDE.md or AGENTS.md) unless its frontmatter sets `omitClaudeMd`, and never sees the parent's conversation. brief-reviewer relies on both: the user's own rules arrive that way, and its read stays independent of the lead's. As a subagent of the lead, which runs outside every repo, it gets no project CLAUDE.md or AGENTS.md, and reads them at the task's base through `git -C` instead. The lead's `claudeMdExcludes` (in `lead/.claude/settings.local.json`) is assumed to keep the home's `CLAUDE.md` out of brief-reviewer too; not confirmed by a live run. Documented in `sub-agents`; not confirmed by a live run. The implementer, a main session started with `--agent`, is assumed to load `~/.claude/CLAUDE.md` the same way: it has no coding standards of its own. Documented in `memory`; not confirmed by a live run.
- **Worker states** (`claude agents --json`): `state` blocked means the session needs the user, whether it asked a question or holds a prompt open; `status` (busy, waiting or idle) is set only while the process is alive, and `waitingFor` names an open prompt when `status` is waiting. Documented in `agent-view`. Seen live on 2026-10-15: a worker that ended its turn on a question read `blocked`, `busy` (a dev server it had started was still running), with no `waitingFor`. A permission prompt reading `waiting` hasn't been seen live. Seen live on 2026-10-16 (2.1.296): after a turn ended cleanly, a worker whose dev server was still running read `working`, `busy` for over two hours, while its terminal showed "done · 1 shell still running"; its transcript had the turn's `turn_duration` entry. The docs say `working` covers "work it drives on its own". That dev server, started the day before, also survived two `claude stop`s and resumes: the docs say background shells carry over to the session's next process. Seen live on 2026-11-17: a worker whose turn had ended, and whose process had exited, still read `working` with no `pid` nearly two hours later, and `done` a few minutes after that, so `TurnEnded` is read whether the process runs or not.
- **Stalls** (`crew nudge`): seen live three times by 2026-11-18, a worker ended its turn mid-task with no question asked: once waiting on a background subagent whose result started no new turn, and twice right after the exhale's `/simplify` summary. `claude agents` listed them `working`, then `done`. Resuming the session with a note woke it each time, once after `claude logs` had stopped finding its job. Check after an update: let a worker's transcript go 8 minutes quiet with its task `working` and no Open question, and see that the next `crew tick` prints "its worker's turn ended mid-task; nudged it" and that the worker carries on. A worker waiting on a background command it started isn't stalled: on 2026-11-24 one whose clone checks ran 17 to 20 minutes in the background was nudged four times, and asked the lead three times, while they ran. Nor is one waiting on a background subagent. Crew reads a worker's background work only while `claude agents` lists it `working` with its turn ended: the agent-view docs say `working` covers work a session drives on its own, and on 2026-11-24 (task 131's spike) a session read `working` while a background subagent or that subagent's own background work ran. If it starts reading `done` then, the subagent goes unread and its worker can be nudged while it runs, which is what to check: start a background subagent that takes more than 8 minutes, end the turn, and see `crew status` name it and `crew tick` leave the worker be.
- **Transcripts** aren't a documented interface. If Claude Code moves them or stops writing `turn_duration`, `turnEnded` finds nothing and a `working` worker counts as mid-turn again: rounds wait for it, as before 2026-10-16, and nothing is interrupted. `readBackground` reads the background command shapes `scanBackground` describes, seen in 2.1.328 (that worker's transcript, and 73 of this machine's on 2026-11-25, where no `TaskStop` of a Bash command wrote a notification; by 2026-11-28, 95 notices of commands lost with the session's last process, all `stopped`). If a start loses `backgroundTaskId`, a notice loses its task ID, or gives a status crew doesn't know, crew names no command, and the worker stalls and is nudged as before, unless a subagent still runs; but if a finish's task ID stops matching the start's, the entry that carries it changes, or the finish isn't written, a finished command's start stays unmatched and its worker is never counted as stalled, with the command still named on its row, which is what to check: start a short background command, let it finish, and see the row stop naming it. It reads the background subagent shapes in the same row, seen from 2.1.319 to 2.1.328 in 365 of this machine's transcripts on 2026-11-28 (2,342 launches, 57 resumes); every notice of a subagent one launched had one of the three summaries crew reads as an end (`finished`, `was stopped by …`, `didn't finish before …`), or the interim one, seen only in 2.1.328. The other summaries crew reads are taken from the notices 2.1.328's code writes. Deliveries are told apart by `uuid`, which every attachment and prompt holding a notice had on 2026-11-28 (3,906 lines in 545 transcripts); replayed over those transcripts, reading notices by delivery rather than by text changed none of their background work. If deliveries lose their `uuid`, one that copies no queued notice reads like a line that doesn't, so a worker that launched a subagent and was sent such a notice is never counted as stalled, which is what to check: that the lines delivering a `<task-notification>` still have a `uuid`. If a launch or a resume changes shape, crew can't name it and holds the nudge for a worker that launched a subagent, as it does when a notice of one is in a shape crew doesn't know; a worker whose subagent's notice never comes, or no longer matches its ID, is never counted as stalled, with the subagent still named on its row. A Monitor's events don't count. If subagent transcripts move, `crew review-cost` refuses and a review records its Claude reviewer's cost as `not reported`; if their usage changes shape, the counts in its line are what to check. Checked on 2026-11-16 (2.1.325) against the completion notice of reviewer runs: the time from a subagent's first entry to its last matched the notice's `duration_ms` to within a second. `crew costs` reads the same transcripts across the machine: if their folders stop being named for the working directory (Claude Code cuts a name over 200 characters and ends it with a hash, which `transcriptFolder` repeats), everything lands in "Other Claude Code sessions"; if `.meta.json` loses `agentType`, a task's subagents land in "unnamed agent", and if it loses `isBuiltIn` or `toolUseId`, a skill's agents lose its step; if a skill starts its agents some other way than straight after its Skill call, or starts agents of the person's own, they land in a step named for their agent. Checked on 2026-11-23 against a week's transcripts (task 111's Evidence). `crew costs` also takes the transcripts as complete from the oldest session's last write, which holds while Claude Code deletes a session by how long it has been idle (the settings docs' `cleanupPeriodDays`: "inactive for longer than this period"), not yet seen against a live cleanup. It dates a session by its own transcript, as its subagents' go with it ("removed with the parent session transcript when it ages out", the `.claude` directory docs), and counts only sessions run only from the command line (every line's `entrypoint` is `cli` or `sdk-cli`): Claude Code keeps a session started or last continued in Claude Desktop or Cowork at any age (the `.claude` directory docs), and an empty transcript too, as one from 2026-09-18 outlived the 30-day default. If Claude Code stops writing `entrypoint`, no session dates the transcripts, and they're taken as complete only from when they were read. If cleanup goes by when a session began, a range near the cutoff may miss a session and not say so, and a task begun after `completeFrom` may have lost one.
- **Goal leads** haven't been run live. Three things they rely on are untested: that a background session gets the repo's MCP servers and the user's connectors (a tracker, say) and can read them in `auto` mode without a prompt; that `brief-reviewer`'s reports reach a background session in a later turn after it ends its own; and that a goal lead whose turn has ended while reviews still run takes a resume without losing them (the docs say background subagents carry over to the next process).
- **A PR's `updatedAt`** equalled the time of the last review or conversation comment, to the second, on every open PR in cli/cli and rails/rails whose last event was one (checked 2026-10-15). GitHub doesn't document it. If it stops holding, `crew tick` misses comments on quiet PRs until something else touches them; drop `prMayHaveNewComments`.
- **An idle crew uses no model** (principle 10; not confirmed live). crew sends nothing while idle, but Claude Code's daemon stays up. The agent-view docs tie model requests to a session's turns and the summaries written as each ends, and say the daemon (their "supervisor") stops a session's process once it has waited unattached for about an hour. The page doesn't say whether the waiting daemon makes model requests. To check: leave the crew with nothing in flight for a day, with the gardener's timer paused, and compare your usage before and after.
- **`crew tick` from systemd:** `claude --bg` run from a oneshot service with `KillMode=process` is assumed to leave the background-session daemon, and the workers it resumes, running after the service exits. It also assumes `git fetch` works without your ssh-agent. Neither has been confirmed by a live run. `crew doctor` checks that the unit's `PATH` finds the tools `crew` needs.
- **`/security-review` in a background worker** (not confirmed live): Claude Code's built-in skill, "a security review of the pending changes on the current branch", is assumed to run in a `--bg` worker as `/simplify` does, with no prompt. Check: a high-risk task's worker runs it before its hand-over, and its `### Security review` entry under `## Evidence` says what it found.
- **Live verification:** the lead, implementer, gardener and misses agent haven't been run end to end against a real model. Do a smoke test with a tiny task after any significant change.
