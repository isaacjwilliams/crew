# Architecture

What crew is, and the principles a change to it keeps. The code, its comments and its tests say the rest; `SETUP.md` covers setting it up, upgrading, moving and removing it.

## What the system is

Claude Code agents, each with a role, run on one machine at a time (principle 8). You talk to a **lead**, from a terminal: it turns your requests into briefs, dispatches each task to a **worker**, and tells you where things stand. Each task has a git worktree and branch of its own, and a **worker** does its work there. crew takes the task through its steps and makes every move: a step that takes judgment is a call to an agent session, and crew does the rest itself, such as opening the PR and posting on it. A **goal lead** does the lead's intake for each item of a goal you started, without you. Read-only reviewers check a brief before you approve it, and a PR before you read it. Agents that run on a schedule turn merged commits, and your comments on PRs that automated review had been through, into proposals, never code. Each role's file in `agents/` says what it does.

They coordinate through the **ledger**: Markdown files under `projects/` in the crew home, a clone of the person's private repo, driven by a CLI, `crew`, and pushed to that repo as they change. The crew's code is a public repo; each person's private repo is a copy of it with the ledger added.

## Design principles

These are invariants. Breaking one changes the design, not just the implementation. A change that weakens one needs the user's say first: raise it before writing the code.

crew is opinionated. It follows [Impatient Programming](https://impatientprogramming.org) (IMP), "eXtreme Programming, revisited for the age of coding agents", and keeps XP's values: communication, simplicity, feedback, courage and respect. Its standard for design is XP's simple design, Kent Beck's four rules in priority order: the tests pass, the code reveals its intention, there's no duplication, there are the fewest elements. IMP's own rules don't state those four, so they are credited to XP.

Fewest elements comes last, so each piece a split adds has to pay for itself by revealing intention or removing duplication. So a unit that does two jobs is split, and pieces that need shared state, an answer worked out twice, a protocol between them or links both ways are one job and stay together.

1. **Nothing coordination-related touches the shared repo.**
   - No labels, comments other than the ones below, committed config, or files in the working tree. The repo belongs to other people too.
   - The only repo-side footprints are:
     - task branches under `BRANCH_PREFIX`: crew pushes one whenever origin lacks some of it, never a spike's, and a worker may push as it goes;
     - the PRs crew opens, and their bodies, with the Evidence list crew writes at the end of each one's body, unless the project follows its repo's own PR conventions (`PR_CONVENTIONS`);
     - optional one-line replies to the user's own review comments: in the thread for an inline comment, otherwise as a PR comment that quotes the one it answers;
     - one comment per pass of automated review summing it up (`crew review-summary`), which crew edits rather than posting a second for the same pass, unless the project turns them off (`REVIEW_SUMMARY`);
     - one comment for each commit CI went red on after the task was handed over, saying why and what was done, edited rather than posted twice for the same commit;
     - one comment each time crew judged which evidence a change to the branch leaves true, unless the project follows its repo's own PR conventions;
     - one comment for each conflict settled after an automated review had read the branch: what conflicted, how it was settled, and whether it needs another review and why;
     - each comment above, and each PR body, begins with a line saying Claude posted it through crew, with crew's logo from the public repo;
     - 👀 and 🚀 reactions to the user's own review comments (`crew react`): picked up, and being changed;
     - two lines in `.git/info/exclude`, which is local to the clone.
2. **The ledger is the single source of truth, it's plain text, and it's pushed to the person's private remote.**
   - Every change is committed at once and pushed in the background, normally within seconds, so another machine can take over with what this one knew. A push that fails is retried by the next commit, and by every `crew tick`.
   - Agents never rely on their conversation for state. The lead is effectively stateless: it reads the ledger before it acts, so any new session can take over.
   - The lead opens a draft task once the goal is agreed and writes each decision into it as it's made; the lead and workers reread the task file after a compaction or a resume.
   - Task files hold the brief, the decisions, the review rounds and a log. crew's records beside them hold every step the task has taken and every call it made, with the session it ran in.
3. **Work has identity; sessions are disposable.**
   - A task's records say which step it's in and which session each of its calls ran in (`stepped`, `called`, `call_ended`), and its file says where its work lives (`worktree`, `branch`, `pr`).
   - Routing feedback is a lookup, not something the lead has to remember.
   - Any step can start in a fresh session, which rebuilds context from the task file and the branch.
4. **Judgment goes in at the objective, before the code.** The lead's intake produces a brief the user approves before any code is written: one objective a single task can reach, the gates that show it's met, the facts a worker needs, and a size estimate. It says nothing about how to meet the objective. The design is the worker's, held to crew's own standard, XP's simple design. The brief standard states it for splits, and the review rubric applies it. The worker also follows the project's rules (AGENTS.md, the user's CLAUDE.md, these principles), and automated review applies all of it before the user reads the diff. A gate measures the objective, never a way to it, so no gate stands between a worker and a better design. `crew ready` refuses a brief that says how, and `crew dispatch` one readied before briefs left that out.
   - **Goal tasks are the exception.** For the tasks of a goal the user started, the brief review and the goal lead stand in for the user's approval of the brief, so the user's judgment reaches the work at the PR instead. Parking keeps the decisions that are expensive to undo with the user: anything irreversible, anything outside the goal, and any brief-review finding the goal lead can't settle with confidence.
5. **Throughput is capped by review capacity.**
   - `MAX_WORKERS` limits how many tasks have a call running when another is dispatched.
   - A goal's `max_in_flight` (`GOAL_MAX_IN_FLIGHT` unless set) limits its dispatched-but-unmerged tasks, including open PRs and every task of a stack. The lead's own tasks need no such cap, since the user approves each dispatch.
   - `crew dispatch` enforces both under the ledger lock.
6. **The user is the only one who merges.**
   - The agent prompts say exactly what each agent may do on GitHub. A worker may push its own task branch (and force-push it with a lease after a rebase of its own, only through `crew force-push`, which pushes no other ref), read its PR and CI runs, react 🚀 to a comment it's starting on (`crew react`), and publish evidence files for its own task to the project's evidence repo with `crew evidence`. crew does the rest itself: it opens the PR, writes its body, marks it ready, posts the review summaries, replies and comments, and reruns failed CI jobs. Merging stays with the user.
   - crew pushes a task's branch itself. A restack that needs no judgment crew makes and pushes with a lease on its own; a call settles the rest. It runs no checks first: CI on the PR runs them, which is why crew needs CI on a project's PRs.
   - We rely on the prompts for GitHub behaviour and don't try to parse shell commands for it; that approach can't be made complete. `deny` rules in the settings files catch the obvious mistakes (`gh pr merge`, `git push --force`, `gh run cancel`). Branch protection, where the repo allows it, is the real backstop.
   - File edits are enforced mechanically: `crew guard` checks Edit/Write paths. Bash isn't sandboxed. Workers run it in auto mode, the same trust you give your own sessions, and the gardener only runs its read-only allow list, `crew show memory-suggestions` among it, and `crew remember`.
7. **Project-agnostic agents, project-specific conventions.**
   - Agents live at user level (`~/.claude/agents/`).
   - Project conventions come from the repo's `AGENTS.md`/`CLAUDE.md`, which Claude Code loads automatically for every session in the repo. The lead and brief-reviewer, which run outside every repo, read it explicitly. Crew's process is a standard of its own, stated in the agent files, the leads' procedures and the step prompts. The user's personal taste goes in `~/.claude/CLAUDE.md` or `~/.claude/rules/` and adds to it: where such a file gives an order against crew's process, a worker follows crew's.
   - Facts about a project that the user approved, and that collaborators shouldn't see or that would be lost in a merged task's Decisions, go in its project memory in the ledger.
   - Agent prompts should stay generic.
8. **One machine runs the crew at a time.**
   - The home's `host` file names it, and a git push claims it, so two machines can't both believe they hold it.
   - Every change to the ledger checks it, and so does everything that starts a session, so two machines never dispatch the same task. Other machines only read.
   - Moving the crew is `crew host up --take` on the new machine. Work in flight carries on there: sessions stay behind, but task files, records and pushed branches don't, so a step runs again in a fresh session.
9. **Plain words.**
   - Each concept gets an ordinary word, used in its ordinary sense: lead, worker, task, goal, proposal, memory.
   - A new concept gets a word a newcomer would guess right, not a coined term or a metaphor that needs a glossary.
   - Existing terms stay, crew's own among them (ledger, brief, gardener, stack and restack, crew home, goal lead, host). This principle is for what's added.
10. **Small and quiet.**
    - crew is one Go binary on the standard library, the agent files, and plain text. There are two exceptions: Charm's modules for the live views, which use bubbletea, lipgloss and bubbles, and invopop/jsonschema, which generates the JSON Schema each worker step's call is held to. There's no database. The dependency rules are in `CLAUDE.md`, under Conventions.
    - Plain `crew` commands on timers coordinate the work, not agents supervising agents. crew starts a worker, a goal lead, the gardener or the misses agent only when there's work for it. So a crew with no work sends no model requests of its own, but for one thing: crew checks that Claude Code still does what crew relies on, in short calls on Haiku costing about 10 cents a run. It does so after Claude Code or crew changes version, or a project is added, and tries again each hour while a check couldn't be judged. For the gardener, new commits on the default branch are work, whoever made them, and so is an open proposal, which work may have made obsolete; for the misses agent, a newly merged task with the user's comments after an automated review.
    - No worker process runs while a task waits on someone: `crew drive` runs only while a task has a move to make, and a stopped task runs nothing. One process does stay up while the crew is idle, and it's Claude Code's: the daemon that `claude --bg` hands goal leads to, which outlives them. Claude Code's docs don't say it uses the model while it waits.
