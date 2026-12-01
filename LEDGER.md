# Agent ledger

The coordination state for the crew: the `lead`, `implementer` workers, `casual-observer`, `gardener` and `misses`. It lives in the crew home (`~/crew`, a clone of the crew repo), under `projects/`, outside every repository you work on, so none of it shows up for collaborators. The home is a git repo: `crew` commits the ledger after every mutating command, so `git log -- projects` there is the history of who decided what. Those commits take only the ledger, never the home's code or config. Each one is pushed to the home's `origin`, your private repo, in the background a moment later, and `crew tick` pushes anything that didn't make it.

## Layout

```
~/crew/
  bin/crew               the CLI's launcher (on PATH through crew install's link in ~/.local/bin)
  bin/crew-guard         PreToolUse hook the agents use
  bin/lead               the lead command, which runs crew lead (linked into ~/.local/bin too)
  bin/release/           the CLI's binary for this machine, from its release (not committed)
  config/defaults.env    every setting, its default and what it does (from upstream)
  config/crew.env        your own settings, over the defaults (caps, branch prefix, PR mode, ...)
  config/*-settings.json permission rules passed to sessions with --settings
  lead/.mcp.json         every project's MCP servers, for the leads; written by crew (not committed)
  templates/             task.md, goal.md, proposal.md, review-comment.md, ci-comment.md and pr-body.md
  projects/<project>/
    project.env          REMOTE, DEFAULT_BRANCH, per-project overrides (e.g. WORKTREE_TOOL)
    local.env            REPO: this machine's clone of the project (not committed)
    worker-settings.json optional: settings added to this project's workers (add-only)
    mcp.json             optional: MCP servers for this project's sessions, secrets as ${NAME} (see SETUP.md)
    mcp.local.json       written by crew from mcp.json, values filled in; never edit (not committed)
    tasks/NNN-<name>.md  one file per task; <name> is the branch name without BRANCH_PREFIX
    tasks/NNN-<name>.records.jsonl  the task's records, which only crew commands write (see Records)
    ledger-format        the format the project's ledger is in, which only crew migrate changes (see Records)
    goals/NNN-<slug>.md  one file per goal: a batch of items a goal lead works through
    proposals/*.md       ideas worth keeping that aren't tasks yet (see Proposals)
    memory.md            facts about the project the user approved (see Project memory)
    memory-suggestions.md  a heading and a comment naming the commands; crew reads nothing typed into it
    memory-suggestions.records.jsonl  facts suggested for memory.md, and how each was settled (see Records)
    gardener.last        last commit the gardener reviewed
    misses.last          newest merge time of the tasks the misses agent read
    review-eval/*.md     one report per crew review-eval run, named for when it started (see Review eval)
    paused               there while the project is paused (see Pausing)
  reports/               free-form notes the lead keeps
  host                   the machine that runs the crew; `crew host up` claims it
  logs/                  gardener, misses and review eval runs, Worktrunk hook output and background pushes (not committed)
```

`<project>` is `<owner>-<repo>` from the `origin` remote.

`crew show` prints a file you'd read without your typing its path: a type word, then what names the file. `crew show task 7` (or `crew show 7`), `proposal <id>`, `goal <id>`, `memory`, `memory-suggestions`, and `file <name>` for a file in `reports/`, `logs/`, `news/` or a project's `review-eval/` (`crew help` lists them all). `crew path` takes the same and prints the path.

Worktrees live outside both the ledger and the repo, at `$WORK_ROOT/<project>/<task-id>` (default `~/agent-work`). A task's `worktree` is this machine's path: when the task moves to another machine, `crew followup` makes the worktree there, from the branch on origin, and records the new path. A goal's goal lead reads the code in a detached checkout beside them, `$WORK_ROOT/<project>/_goal-<goal-id>`, and the lead in `$WORK_ROOT/<project>/_lead`, which `crew checkout <project>` brings up to date.

## One machine at a time

Only the machine named in `host` changes the ledger. On any other, `crew` reads (`crew status` pulls first and says it's read-only) and refuses every change, naming the machine that runs the crew. `crew host up` claims it for this machine with a push, `--take` from another machine, and `crew host down` hands it over. A machine that finds the lease gone stands down at its next `crew tick`: what origin never got stays on a branch `lost/<host>-<time>`.

## Task lifecycle

| status | meaning | set by |
|---|---|---|
| `draft` | brief being written with the lead | `crew new` |
| `ready` | brief complete and approved: by you, or for a goal's task by its goal lead | `crew ready` |
| `working` | worker running on first pass | `crew dispatch` |
| `needs-input` | waiting on you: an unchecked item under Open questions (a worker's question, from `crew ask`, a collaborator's PR comment, CI still red after `MAX_CI_FIXES` CI rounds the branch caused, or a stalled worker `crew nudge` couldn't help; `crew settle` checks that last one off, with what settled it, once its worker moves on, and then the task goes back to the status it had before). In a goal's task, the goal lead sees a worker's question first | worker, or `crew tick` once the worker is idle |
| `pr-open` | PR is up and waiting for your review | `crew hand-over` only: the worker's, or the lead's for a task whose worker isn't running. It refuses until every acceptance criterion has evidence |
| `addressing-feedback` | worker handling a review round | `crew followup` |
| `merged` | PR merged | `crew sync` (and so `crew tick`) |
| `done` | a spike's conclusion is recorded (see Kinds of task) | `crew hand-over` |
| `abandoned` | dropped | you or the lead via `crew set` |

Every change of status, whichever command makes it, adds a line `status → <status>` to the task's Log (see Log); setting the status a task already has adds none.

"In flight" means `working`, `needs-input`, `addressing-feedback`, or `pr-open`. "Finished" means `merged`, `done` or `abandoned`; `crew cleanup --merged` and `crew tick` remove the worktree and local branch of a `merged` or `done` task. `MAX_WORKERS` caps how many worker sessions can be running at once, and a goal's `max_in_flight` caps how many of its tasks can be in flight at once (see Goals).

## Kinds of task

A task's `kind` says what it makes, and so what `crew ready` asks of its brief and what `crew hand-over` checks. A task without one is a build. `crew new --kind <kind>` sets it.

| kind | makes | its brief needs | `crew hand-over` checks, then sets |
|---|---|---|---|
| `build` | a PR | Goal (the user's words, then the objective), Acceptance criteria (the gates that show it's met), Size (the lead's estimate), and a `risk`; nothing under Structure, Plan or Constraints and conventions (below) | evidence for every acceptance criterion (and a security review if high risk); `pr-open` |
| `spike` | a report, from a path tried on a branch nobody merges | Goal, Plan (what to try) and Acceptance criteria (what would answer the question); no Size and no `risk` | a `concluded` record (`crew conclude`), and the worktree has nothing uncommitted; `done` |
| `fix` | a PR that mends a defect live in production | a build's, and `fixes` and `missed_by` (see Fixes) | a build's; `pr-open` |
| `refine` | a PR that changes existing work in any other way | a build's | a build's; `pr-open` |

A build's brief says what done looks like and leaves how to the worker. Structure, Plan and Constraints and conventions are where briefs once held the design: `crew ready` refuses a build's brief with anything under them, and `crew dispatch` refuses a task readied before then, from `crew tick` too. SETUP.md's "Rewriting briefs that still have a plan" has the prompt that has a lead rewrite them.

A **spike** answers a question a draft's objective or gates rest on. Those questions are the draft's items still to learn: records in `tasks/<id>.records.jsonl` (see [Records](#records)), added with `crew to-learn <draft> "<item>"` and settled with `crew learned <draft> <item> "<answer>"`. `crew ready` refuses the draft while any is open, and `crew show <draft>` lists them under `## Still to learn`, each with its answer. `crew new --kind spike --informs <draft>` ties a spike to the draft (`informs`), and several spikes may inform one draft. A spike is dispatched like any task, and counts as in flight, toward `MAX_WORKERS` and its goal's `max_in_flight`, while it runs. Its worker commits locally and never pushes: the code is thrown away, and the report in the ledger is the record. So a spike takes no part in stacks: it can't be stacked, and nothing can stack on it; `crew new --on` and `crew set` of a `base` or `kind` refuse either. A task that `depends_on` a spike can be dispatched once the spike is done. It writes `## Report`, before `## Automated reviews` (or before `## Log`): what it tried, the evidence (commands and outputs), what it means for the brief, and surprises. The report is prose for people; crew reads none of it. The worker records its conclusion, the spike's answer to its question, with `crew conclude <spike> "<one line>"`, and may record a better one before its hand-over: the last one stands, and `crew show` gives it under `## Conclusion`. `crew hand-over` refuses the spike until one is recorded, then sets `done`, after which `crew conclude` refuses. A goal's done spike reaches its goal lead through `crew goal followup`, once (`report_sent`); outside a goal, `crew status` shows each draft's open items and its spikes on its row (`2 to learn; 041 done, 042 working`). Whoever owns the draft settles the item with the spikes' conclusions side by side, and finishes the brief.

## Fixes

A **fix** is only for a defect that is live in production: released or deployed, and affecting users now. A defect in unreleased work, a bug found in review, or polish is a `refine`, which has a build's rules. Keeping them apart means a fix always marks a defect that got past every check.

A fix's brief names where the defect came from, in two keys, and `crew ready` refuses it until both are set:

- `fixes`: the merged task whose change introduced the defect, or `unknown` when it predates the ledger or can't be traced (say why under `## Context`). `crew new --kind fix --fixes <task>` sets it, resolving the task as `--on` does; `crew set` checks it the same way and records the task's ID; `crew set <task> fixes ""` clears it, as an empty value clears any key.
- `missed_by`: the check that should have caught it, one of:

| missed_by | the check |
|---|---|
| `brief-review` | the brief review before the task was marked ready |
| `tests` | the tests the task added or ran |
| `pre-pr-review` | the casual observer's read before the PR opened |
| `security-review` | `/security-review` on a high-risk task |
| `automated-review` | the worker's `pr-review` passes |
| `ci` | the checks on the PR |
| `user-review` | your own review before you merged |

`crew stats` traces each fix to its task through `fixes`, and counts fixes by `missed_by`.

Its worker commits a test that reproduces the defect, and fails on the code as it is, before the commit that fixes it. Its `## Evidence` shows both runs: the test failing before the fix, and passing after. crew doesn't check the order of commits; the evidence shows it.

## Risk tiers

A task's `risk` says what kind of look its PR needs from you before you merge it. The lead sets it at intake, from what meeting the objective will touch, and `crew ready` refuses a task without one.

| risk | look | when the lead sets it |
|---|---|---|
| `low` | approve from the evidence | the change adds no structure: docs, copy, tests, a fix inside existing code |
| `medium` | read the diff | the change adds or changes structure |
| `high` | read the diff; security review ran | the change touches a sensitive path, or does something irreversible: a migration, a public API, a new dependency, a change to a design principle |

A project lists its sensitive paths in `SENSITIVE_PATHS`, in its `project.env`: git pathspecs, such as `db/migrate` or `:(glob)app/**/auth*`, space-separated, without quotes of their own. When a task's branch changes a file that matches one, crew raises its `risk` to `high` and logs `risk → high: touches <file>`: at `crew hand-over`, and at every `crew sync` while the task is in flight, so a commit after the hand-over raises it too. Both fetch first and look at the branch both here and on origin. Crew never lowers a tier, and `crew hand-over` refuses when it can't check, for a pathspec git rejects, say. A high-risk worker runs `/security-review` before it hands over and records what came of it as a `### Security review` entry under `## Evidence`; `crew hand-over` refuses a high-risk task without one. `crew status` says each open PR's look, and `not yet: no security review yet` in the merge check of a task raised after its hand-over, and `no risk tier: read the diff` for one marked ready before tiers existed, and lists the project's open PRs on one line, cheapest look first.

## Front-matter keys (task files)

`id`, `title`, `project`, `status`, `kind` (`build`, `spike`, `fix` or `refine`; empty means build; set by `crew new --kind`; see Kinds of task), `informs` (a spike's draft: the task whose question it answers; set by `crew new --informs`, and `crew set` checks it the same way), `fixes` (a fix's cause: the merged task that introduced the defect, or `unknown`; set by `crew new --fixes`; see Fixes), `missed_by` (a fix's missed check: the one that should have caught the defect; see Fixes), `report_sent` (`yes` once a goal's done spike's report has gone to the goal lead; written by `crew` only), `goal` (the goal the task belongs to, if any; set by `crew new --goal`), `base` (the branch the task starts from and its PR targets), `base_sha` (written by `crew` only; see Stacked tasks), `earlier_base_shas` (the values `base_sha` moved from, newest first, so evidence from before a restack can still be checked; written by `crew` only), `restack_sent` (the commit the last `crew restack` asked the worker to rebase onto; written by `crew` only), `retarget_sent` (the base the last `crew restack` asked the worker to point its PR at; written by `crew` only), `branch`, `depends_on` (task ids, space or comma separated; `crew set` drops the merged tasks and done spikes from what it writes, since they hold nothing back), `go_ahead` (your word to dispatch a ready task outside a goal once another task in its project reaches `pr-open`, `merged` or `done`, as `<task id> <status>`, such as `221-upgrade-node-22 pr-open`. `crew tick` dispatches the task once that task's Log shows the status, or it's merged or done, but never once it's abandoned. Set and withdrawn with `crew set`; cleared, with a Log line, when the task leaves `ready`), `priority` (a whole number, higher first, empty means 0; orders `crew tick`'s dispatch of running goals' ready tasks and of those whose go-ahead is met; set with `crew set`), `risk` (`low`, `medium` or `high`, the look the PR needs; set by the lead, raised to `high` by `crew`; a spike has none; see Risk tiers), `pre_pr_review` (yes/no: whether the worker runs its `/simplify` and casual-observer passes before the PR; the lead sets `no` at intake by the rule for turning off automated review; a high-risk task runs them whatever it says, and the worker reads that through `crew config PRE_PR_REVIEW --task`), `pr_mode` (draft/ready/none), `model` (`opus`, `sonnet` or `haiku`: the model the worker runs on; empty means Claude Code's default; set by the lead at intake; see How a worker is found again), `effort` (`low`, `medium`, `high`, `xhigh` or `max`: the effort the worker runs at; empty means the user's own setting; set with `crew set`; see How a worker is found again), `auto_review` (`no` turns the worker's automated review off while the task isn't high risk; empty means `AUTO_REVIEWS`; set by the lead at intake; see Automated reviews), `worktree`, `pr`, `pr_state`, `pr_base` (the branch the PR targets on GitHub, from `crew sync`; written by `crew` only), `pr_updated` (when GitHub last saw a change to the PR, from `crew sync`; written by `crew` only), `ci_state` (the checks on the PR's head commit: `running` while any hasn't finished, then `failing` if one failed, `cancelled` if one was cancelled or went stale, else `passing`, and empty when it has none; from `crew sync`, for `crew tick`'s filter for running `crew ci-fix`, which only `failing` passes, and for `crew status` when it can't read GitHub; written by `crew` only), `mergeable` (`conflicting` while GitHub says the PR conflicts with its base, `unknown` while GitHub is still working it out, else empty; from `crew sync`, for `crew tick`'s filter for running `crew catch-up` and for `crew status` when it can't read GitHub; written by `crew` only), `merge_state` (GitHub's verdict on merging the PR now, its `mergeStateStatus` in lower case: `clean`, `behind`, `blocked` and so on; from `crew sync`, for `crew status` when it can't read GitHub; written by `crew` only), `worker_name`, `worker_job`, `worker_session`, `worker_fingerprint` (what the worker loaded when it started; written by `crew` only, see below), `worker_model` (the model the worker started on; written by `crew` only, see below), `worker_effort` (the effort the worker started at; written by `crew` only, see below), `review_rounds`, `last_round_sent` (the newest round a worker was sent), `interrupted` (when a pause caught the worker mid-turn; written by `crew pause`, and cleared by the followup that tells the worker to carry on), `feedback_since` (UTC), `questions_routed` (a checksum of the worker's open questions last sent to the goal lead; written by `crew` only), `created`, `updated`.

Front matter is flat `key: value`. Edit it with `crew set` rather than by hand when a session might be writing at the same time.

## Goals

A goal is a batch of items, listed in its file or on a tracker, that the user hands the crew to work through without them. `crew goal start` launches its **goal lead**, a background session that writes a brief for every item, has it reviewed and marks it `ready`. `crew tick` dispatches those as `MAX_WORKERS` and the goal's `max_in_flight` allow, highest `priority` first, then by project and ID, across every running goal. Every task of the goal that's in flight counts toward `max_in_flight`, each task of a stack too. An item the goal lead shouldn't decide alone is **parked**: its task stays `draft`, with the question under Open questions for you.

| status | meaning | set by |
|---|---|---|
| `draft` | Goal section being written with the lead | `crew goal new` |
| `running` | the goal lead is working through it | `crew goal start` (or a `crew goal note` to a done goal) |
| `done` | every task finished (merged, done or abandoned); goal lead and checkout removed | `crew goal done` (and so `crew tick`) |
| `abandoned` | stopped; goal lead and checkout removed, tasks left as they are | `crew goal abandon` |

Front-matter keys: `id`, `title`, `project`, `status`, `checkout` (the goal lead's working directory), `lead_name`, `lead_job`, `lead_session` (its session, like a worker's three identifiers), `lead_fingerprint` (what it loaded when it started, like a worker's; written by `crew` only), `unsent_notes` (your notes the goal lead hasn't been sent yet; written by `crew` only), `interrupted` (as a task's, for the goal lead; cleared by `crew goal followup`), `max_in_flight` (how many of its tasks may be in flight at once; empty means `GOAL_MAX_IN_FLIGHT`; set by `crew goal new --max-in-flight` and `crew goal cap`), `created`, `updated`. Sections: Goal (your words, including where the items come from), Items (written by the goal lead), Decisions (your notes from `crew goal note`, and the goal lead's own calls), Log.

The goal lead hears about three things, through `crew goal followup`, which `crew tick` runs once it's free: your notes, new questions from its tasks' workers, and its spikes' reports, each once. A question it can't answer it hands on with `crew hand-on`, which logs a "For the user" line in the task's Log, and it reaches you through the lead like any worker question.

## Proposals

A proposal is an idea worth keeping that isn't ready to be a task, in `proposals/<YYYY-MM-DD>-<slug>.md`. The gardener writes refactor proposals on its schedule, and the misses agent proposals that fix the cause of your review comments that automated review missed; the user, a lead or a worker writes one with `crew propose "<title>" --why "<a paragraph>"`. A proposal stays out of the task list, so it doesn't look like work in progress. The lead raises an open one at intake when it touches the task's area, and `crew promote` turns one into a draft task.

| status | meaning | set by |
|---|---|---|
| `open` | kept, not acted on yet | `crew propose`, the gardener or the misses agent |
| `deferred` | set aside for now; can still be promoted | you or the lead via `crew set` |
| `accepted` | promoted, or done in a task; `task` names the task that took up its work. A `Target:` proposal (below) is never promoted: it's accepted once you've made its change, with a Log line saying so | `crew promote`, the worker that wrote it once a review round does its work (only from `open` or `deferred`), or the lead via `crew set` |
| `rejected` | not wanted; the Log says why | you or the lead via `crew set` |

Front-matter keys: `id`, `title`, `project`, `status`, `source` (who wrote it: `gardener`, `misses`, `user`, `lead` or `worker:<task id>`), `revisit_when` (optional: one line naming the condition that makes it worth acting on, such as "a second pricing rule beyond the tax rate varies by place"), `size` (S, M or L, when known), `task` (the task that took up its work: set by `crew promote`, or by the worker that wrote it, on closing it), `created`, `updated`. Sections: Friction observed, Evidence, Why it matters, Proposal, First step, Risks and coordination, Log. The gardener and the misses agent fill them all. For the others only Why it matters is needed, which is where `crew propose` puts its paragraph; the rest can stay empty.

An accepted proposal with a `task` stays with that task: `crew set` won't change or clear its `task`, or move it out of `accepted`, and says to raise it with the lead. That guards against mistakes, not deliberate edits: `crew` can't tell a lead from a worker, so it isn't a lock. When the link is wrong, the lead fixes it on purpose by editing the proposal's front matter by hand. A proposal with no `task` takes any status.

A proposal from the misses agent may target a file outside the project: your `~/.claude/CLAUDE.md`, or crew's review rubric (`.claude/skills/pr-review/rubric.md` in crew's repo). Its Proposal section then starts `Target: <file>. A change for you to make, not a task in this project.` You make the change by hand, and the lead sets the proposal `accepted`.

## Review eval

`crew review-eval` writes `review-eval/<YYYY-MM-DD-HHMMSS>.md` in the project's directory, one per run, and commits it. Nothing else reads or writes there. Its test set isn't stored: each run finds the cases in the task files again, from the user's comments in rounds after an automated review and from fix tasks' `fixes`.

A report starts with `- Rubric:`, `- Reviewer:` and `- Claude Code:` lines naming what the run tested with (a path and a short hash of the file, or the version), and `- Cases:`, `all` or the `--task`/`--limit` that narrowed the run, followed by `, cut short: <why>` if the run stopped early (`all, cut short: the project was paused`, say). Then the totals and, once there's an earlier full run (not narrowed, not cut short, and with at least one case judged), a comparison with the newest one. Under `## Cases`, a line per case: ``- `<task>/round-<n>/comment-<id>` **found** — `<fork>..<head>` — <the miss> — <the finding the judge matched>``. The verdict is `found`, `missed`, `not a review finding` or `not run`. The next run reads these lines back to compare, so keep their shape if you edit a report by hand.

## Project memory

`memory.md` holds durable facts about a project that the user approved and every agent working on it should know: mostly settled domain decisions that outlive the task that made them, and private working facts collaborators shouldn't see. It isn't status, work (tasks and proposals), conventions collaborators follow too (the repo's AGENTS.md) or the user's taste across projects (their `~/.claude/CLAUDE.md`). Agents load all of it at session start through a SessionStart hook, `crew memory --hook`; `crew memory --project <p>` prints it anywhere. Neither file has front matter.

- **Suggestions.** Anyone suggests a fact with `crew remember "<fact>" --why "<reason>" [--source S]`, which adds a `suggested` record beside `memory-suggestions.md` (see [Records](#records)) and prints its ID. It creates the file the first time, with a heading and a comment naming the commands. `source` is as for proposals: `lead` (the default), `user`, `gardener` or `worker:<task id>`. Each suggestion waits on the user, like an open question, and `crew status` counts them. The lead settles each with the user: `crew keep <id>` or `crew decline <id> --why "<reason>"`. Both refuse an ID that isn't a suggestion or is already settled. `crew show memory-suggestions` lists every suggestion, the open ones unticked, each with its ID and under it how it was settled:

  ```
  - [ ] 3f9a1c2e **Dashboard columns are unlimited** The user chose it over a cap of 12. (worker:042-dashboard-columns, 2026-11-09)
  - [x] 7b04d5aa **PR screenshots go in Dropbox** Collaborators can't see them. (lead, 2026-11-10)
    - declined 2026-11-11 09:30 by crew decline: Screenshots go in the PR.
  ```

  crew decides from the records alone: a line typed into `memory-suggestions.md`, ticked or not, counts for nothing, and `crew show` lists such lines apart, under a line that says so.
- **Entries.** Only the lead writes `memory.md`, and only on the user's say-so; `crew guard` blocks workers' and the gardener's edits of it. It's the heading `# Project memory: <project>`, then one `- ` item per fact. An approved suggestion's text after its ID moves into it unchanged: `- **<fact>** <reason>. (<source>, <date>)`. Keep it under 9,000 characters (`wc -m`): every agent loads all of it at session start, and Claude Code passes on at most 10,000 characters of a hook's output. Past that, `crew memory --hook` prints only its header and an instruction to read the file.

## Pausing

`crew pause [--project P|--all] [--force]` writes `projects/<project>/paused`, a file of front matter only: `by` (`crew pause`, `crew pause --force` or `crew upgrade`), `at` and `host`. While it's there, nothing starts a session for the project: `crew dispatch`, `crew followup`, `crew restack`, `crew goal start` and `crew goal followup` refuse with exit 4, and `crew tick` sends its workers and goal leads nothing (it still records feedback, red CI, conflicts and questions, and cleans up). `crew gardener` skips it. A pause leaves an existing mark alone, unless `crew upgrade` wrote it, so your own pause outlasts an upgrade.

A session that's mid-turn when the pause starts gets `interrupted` set on its task or goal file, is told to record where it is and end its turn, and is stopped if it's still mid-turn after `WRAP_UP_SECONDS`. One idle then that starts a turn during the pause gets `interrupted` from the hook that tells it to stop. `--force` stops every worker and goal lead of the project at once instead, even one whose task or goal is finished. Every session a pause stops gets `interrupted` too, unless its task or goal is finished. `crew resume [--project P|--all]` removes the file, and the next `crew tick` follows up each worker and goal lead whose file has `interrupted`, telling it to carry on.

## Stacked tasks

A task whose `base` is another task's `branch` is stacked on that task, its parent. `crew new --on TASK` sets that up (and adds the parent to `depends_on`); `crew set TASK base <branch>` does the same for an existing task. There is no other marker.

- A stacked task can be dispatched once its parent's branch is on GitHub. Its other `depends_on` entries must still be merged (or, for a spike, done).
- `base_sha` is the last commit of the parent's in the task's branch. `crew dispatch` records it and `crew sync` keeps it current, keeping the ones it moved from in `earlier_base_shas`; a restack cuts there.
- `crew sync` and `crew status` report a stacked task that needs a restack: its parent's branch has new commits, or its parent merged. Before the task's first hand-over, its own worker moves the branch: `crew check-base`, which it runs before each costly step of its first run, and `crew hand-over` refuse while the branch doesn't hold its parent's latest commit, and give the worker the rebase to run. After that, `crew restack TASK` starts a fresh worker on Sonnet, in place of the task's worker, with the rebase to run. It waits until the task is `pr-open`, and its worker isn't busy. After a merge the worker also retargets the PR and sets `base` to the branch the parent merged into, which is what ends the stacking.
- `crew sync` and `crew status` also report any task, stacked or not, whose open PR (`pr_base`) targets a branch other than the one the task belongs on now: its `base`, or, once its parent has merged, what the parent merged into. They wait until origin has that branch: `PR targets <pr_base>, not <base>`. `crew restack TASK` then has its worker run `gh pr edit --base`, with the rebase when one is needed, or alone. Before the task's first hand-over, `crew hand-over` refuses such a PR instead, and gives the task's own worker the same commands. Moving a task onto another task's branch is `crew set TASK base <branch>`; `crew tick` does the rest. A task that isn't stacked gets a retarget alone only when its branch starts on its new base (`base_sha` is on it). Otherwise `crew restack` refuses, since crew rebases only stacked tasks, and its worker needs a note from you; before the first hand-over, `crew hand-over` tells the worker to ask.
- Restack from the bottom of a stack up; `crew restack` refuses a task whose parent needs a rebase first (a retarget alone never waits). It also refuses to send the same rebase twice (`restack_sent`), or the same retarget (`retarget_sent`): if a worker didn't manage the last one, its Open questions and log say why. `--again` sends it anyway.

## How a worker is found again

`crew dispatch` records three identifiers for the worker, and a fingerprint of what it loaded. `crew followup` uses them to resume the same session, in the same worktree, with its full history. It resumes with no launch flags: the session keeps the agent, permission mode and settings it was started with, and passing them again would make Claude Code start a copy. So when what a fresh worker would load has changed since this one started (its agent file or a subagent's, its settings or its launch flags, after an upgrade say), or the task's `model` or `effort` has, or the worker is a restack session (`crew restack`), `crew followup` starts a fresh worker instead, says why, and records the new fingerprint, model and effort. So does a task with no `worker_fingerprint`, dispatched before crew recorded one. `--fresh` starts one whatever the fingerprint says. Resuming a session whose process is still open (a finished worker keeps one for about an hour) would also start a copy, so `crew followup` stops that process first. If the process stays open, `crew followup` sends nothing and says so; a review round waits in the ledger for `crew tick`. If Claude Code starts a copy anyway, `crew followup` records the copy, so the next followup continues from it. If that session can't be resumed (for example, its transcript was cleaned up), `crew followup` starts a fresh worker that rebuilds context from the task file and the branch. `--fresh` forces that.

| identifier | example | what it's for |
|---|---|---|
| `worker_name` | `crew-<project>-<task-id>` | shows in agent view; the `SendMessage` target while the session is busy (mid-turn, or holding a prompt open). A copy gets a different name |
| `worker_job` | short ID | used by `claude attach`, `claude logs`, and `claude stop`; `MAX_WORKERS` counts these |
| `worker_session` | full UUID | used by `claude --resume` |
| `worker_fingerprint` | 12 hex characters | a hash of the agent files, settings and launch flags the worker started with, and for a restack session its restack-only prompt; a followup that would load something else starts fresh |
| `worker_model` | `sonnet` | the model the worker started on: the task's `model`, empty for the default, or `sonnet` for a restack session; a followup on another model starts fresh |
| `worker_effort` | `medium` | the effort the worker started at: the task's `effort`, empty for the user's own setting, and always empty for a restack session; a followup at another effort starts fresh. A worker recorded before crew kept efforts has none, which counts as no effort |

## Records

**Records** are facts crew decides from, kept beside the ledger file they belong to: a task's in `tasks/<id>.records.jsonl`, a project's memory suggestions in `memory-suggestions.records.jsonl`. Only crew commands write them: the guard refuses an edit of the file, for every role. Each record is one JSON line, appended under the ledger lock and never changed, with an `id`, the time it was written (`at`) and the command that wrote it (`by`), and one payload. A later fact is a new record that names the one it follows. Two clones that each add records merge without a conflict: `.gitattributes` has git keep both sides' lines. crew reads the file strictly: a line it can't read, from a newer crew or typed by hand, stops any decision that rests on the records, naming the file and line, rather than reading as fewer records.

| Payload | Written by | What it says |
|---|---|---|
| `to_learn` (`text`) | `crew to-learn TASK "<item>"` | something a draft's objective or gates rest on that nobody has checked yet |
| `learned` (`item`, `answer`) | `crew learned TASK ITEM "<answer>"` | the answer that settles the `to_learn` record `item`; two clones may each settle one, and both answers are kept |
| `suggested` (`fact`, `why`, `source`) | `crew remember "<fact>" --why TEXT` | a fact suggested for the project's `memory.md`, waiting on the user |
| `kept` (`suggestion`) | `crew keep ID` | the user kept the `suggested` record `suggestion`, and the lead wrote it into `memory.md` |
| `declined` (`suggestion`, `reason`) | `crew decline ID --why TEXT` | the user turned the `suggested` record `suggestion` down, and why |
| `concluded` (`conclusion`) | `crew conclude TASK "<conclusion>"` | a spike's conclusion, its answer to its question, in a line; the last one recorded stands |
| `question` (`kind`, `asker`, `for`, `text`, `head`) | `crew ask`, `crew feedback`, `crew ci-fix`, `crew nudge` | a question opened on a task: a worker's (`worker`) or its proposal to split its branch (`split`), asked by the `worker` and waiting on its `goal-lead` in a goal or the `user` outside one; a draft parked for the `user` (`parked`), asked by the `lead` or the `goal-lead`; a collaborator's PR comment (`collaborator`, asked by its `@login`) or red CI past `MAX_CI_FIXES` (`red-ci`, asked by `crew` on the commit `head`), waiting on the `user`; or a stalled worker (`nudge`, asked by `crew`), waiting on the `lead` |
| `handed_on` (`question`, `why`) | `crew hand-on TASK QUESTION "<why>"` | the open `question` record `question` now waits on the user, and why; it stays open |
| `routed` (`question`) | `crew goal followup` | the goal lead was sent the open `question` record `question`, a worker's question, split proposal or nudge question; it stays open |
| `answered` (`question`, `text`) | `crew answer TASK QUESTION "<answer>"`, `crew settle` | what settled the `question` record `question`: its answer or, for a nudge question `crew settle` settles, the worker moving on |
| `automated_review` (`number`, `from`, `fork`, `head`, `reviewers`, `failed`, `finding_count`, `replaces`) | `crew automated-review TASK N FROM..HEAD --fork SHA --reviewers claude[,codex] [--failed NAME[,NAME]] --findings K` | automated review `number`, which read the commits `from..head` of the task's branch, whose PR forks from its base at `fork`; the reviewers that ran it, those that didn't report (`failed`; one that failed only in a round reported), and how many findings it has. `replaces` is the record of the same review that a step 8 cut short before the text recorded first |
| `finding` (`review`, `number`, `title`, `severity`, `split`, `flipped`, `pre_existing`) | `crew finding TASK SEVERITY "<title>" [--split\|--flipped] [--pre-existing]` | finding `number` of the `automated_review` record `review`, at the severity the review agreed on, with its labels |
| `outcome` (`finding`, `kind`, `still_open_from`, `text`) | `crew outcome TASK REVIEW.FINDING "<outcome>"` | what the worker did about the `finding` record `finding`: the outcome's `text`, as its Outcome line has it, and its `kind`, the first words crew tells apart (`fixed`, `proposal`, `left for the user`, …), with the review a repeat is `still open from`; the last one recorded stands |
| `user_decided` (`finding`, `decision`, `undone`) | `crew user-decided TASK REVIEW.FINDING "<decision>"`, or `--undo TASK REVIEW.FINDING` | your decision on the `finding` record `finding`, which the worker left for you; the last one recorded stands. An `undone` one takes back a decision recorded on the wrong finding |

Every question is opened through crew: `crew ask TASK "<question>"` opens a worker's question (`--split` for a proposal to split its branch), waiting on its goal lead in a goal and on you outside one, or, on a draft, a lead's question that parks it for you. `crew hand-on TASK QUESTION "<why>"` leaves an open question for you, as a `handed_on` record, and `crew answer TASK QUESTION "<answer>"` settles one with an `answered` record. When `crew goal followup` sends a goal lead its task's questions, it adds a `routed` record the first time it sends each one. crew still decides from the unticked items under Open questions, not from `question` records: each question is also an item there, written with its record, whose first line ends `(question <id>)`. `crew show TASK` gives each question's record under its item: what it's about, who asked it and when, who it waits on or what settled it, and when it was sent to the goal lead or handed on to you. An item that was ticked or removed by hand shows as settled, since crew no longer counts it, and a line with no record shows as written. A project not yet migrated has no question records, so `crew ask`, `crew hand-on`, `crew answer`, `crew feedback`, `crew ci-fix`, `crew nudge` and `crew settle` refuse to open or settle a question there, naming `crew migrate`, and write nothing: `crew tick` tries again after the migration.

crew still decides from the text under `## Automated reviews`, not from `automated_review`, `finding`, `outcome` and `user_decided` records: the `pr-review` skill records each review and its findings through crew, then writes the text under the heading and numbers crew prints, and the worker records each finding's outcome, and your decision on one, then writes the Outcome line crew prints (see Automated reviews). Before `crew migrate`, the commands refuse, and the skill and the worker write the text alone.

A project's `ledger-format` says which records its ledger has: `1` once its still-to-learn checkboxes are records, `2` once its memory suggestions are too, `3` once its spikes' conclusions are. crew refuses to read the records of a project with an older format, telling you to run `crew migrate`, and of one with a newer format, telling you to run `crew upgrade`. `crew project add` writes it for a new project, and `crew upgrade` runs `crew migrate` after installing a release. `crew migrate` moves each task's checkboxes under `## Still to learn` into records, a ticked one with its answer: the lines under it or, with none, what follows its first `? `. The section keeps any other line, under the template's comment. It moves each line of `memory-suggestions.md` into a `suggested` record, made on the line's date, and a ticked one into a `kept` or `declined` record after it, with its reason. The file keeps any other line, under the heading and comment `crew remember` writes. A line it can't read stops the migration, naming it, before it changes the suggestions. For each spike whose `## Report` starts with `Answer:`, as reports did before format 3, and that has no `concluded` record yet, it records what follows as the spike's conclusion, leaving the report as it is.

## Decisions

A task's `## Decisions` holds one dated line per decision about the task: your answers and instructions, and the leads' and the worker's own calls. Each line ends with whose call it was: `(user)` when it records your own words or answer, otherwise `(lead)` or `(worker)`. Only a `(user)` line counts as yours: a worker's automated review gives its reviewer those lines as your decisions, and no others.

## Evidence

A task's `## Evidence`, just before `## Automated reviews`, is where its worker shows that the change works: one `### <n>. <the criterion> (on <sha>)` entry for each top-level item of `## Acceptance criteria`, in order, naming the commit it ran on and holding the command that shows it and its output (or, where only a look shows it, what the worker saw and how; or, for a user check, why it can't run there, then `To try:` and what to try). A user check is a criterion that starts `User check:`, or one a Decision of yours makes yours: `- <date> — Criterion <n> is a user check: <why> (user)`. `crew hand-over` refuses evidence that says any other check wasn't run. The worker records it before opening its PR, builds the PR body's Evidence from it, one `<n>. <the criterion> (on <sha>): …` item each, and records it again after any change to its own work.

`crew hand-over`, the only way into `pr-open`, refuses until every criterion has an entry with something under its heading, and an item in the PR body, each naming a commit that holds the branch's own work as it is now, here and on origin. A restack, or a merge of the base that git makes on its own, leaves the branch's own work as it was, so it keeps the evidence current: the work in the commit named, replayed onto where the branch starts now, gives exactly the branch's files. A new commit, a dropped or unpushed one, an amend, or a merge whose conflicts were resolved makes every item stale. crew checks where the evidence ran, and doesn't judge what it shows. It runs every time a task goes back to `pr-open`, after a review round or a restack too. So that each criterion has a number, `crew ready` refuses criteria that aren't `- ` items.

## Automated reviews

After opening its PR, a worker reviews it with its `pr-review` skill, up to `AUTO_REVIEWS` times: the first *pass* of automated review. A task's `auto_review: no` turns it off, for a change with nothing left to judge, such as a version bump, but only while the task isn't high risk. The worker reads the number with `crew config AUTO_REVIEWS --task <task>`. `crew hand-over` refuses a task with a PR while automated review is on for it and no review is recorded, and, at the first hand-over, one whose newest review read other commits than the branch holds now (its `Range:` line's fork point isn't where the branch leaves `origin/<base>`, or the branch no longer holds its head), as after a rebase. When crew raises an `auto_review: no` task to high risk, its log line ends `; automated review back on`. When a review round asks for another (below), it runs another pass, of up to `AUTO_REVIEWS` reviews and at least one. A pass is the reviews after the last `Summary posted` line, and numbers carry on across passes. The worker records each review in the task file, under `## Automated reviews` (just before `## Review rounds`), as `### Automated review N`. The record holds the loop's whole state, so a worker resumed or compacted in the middle carries on from it:

- the range reviewed: `<from sha>..<HEAD sha>`, what it starts from (`since <base branch>` for a review that read the whole PR, or `since review N` for one that read only the commits since review N's head) and the fork point (`fork point <sha>`). The first review reads the whole PR; a later one reads only the new commits, unless the branch was rebased or its base moved. The reviewers (the Claude reviewer, and Codex when `CODEX_REVIEW` is on; each marked `failed` when it didn't report), how many rounds they had between them, and each one's derived intent and reading of the stated intent;
- what each run of a reviewer cost, under `Cost:`, one line for each reviewer in the review and in each round (`Round <n>, Codex: …`), a run that failed or stalled included. The worker copies each line from crew: `crew review-cost <agent id>` reads a Claude reviewer's transcript, and `crew codex` writes the line for its own run to `<out prefix>.cost`. A line is `<total> tokens (<counts>); <wall time>; <model> at <effort> effort`, with the tokens as the source reports them, and `not reported` for anything the source didn't report. For the Claude reviewer the counts are input, cache write, cache read and output, which don't overlap, so the total is their sum. Codex counts its cache read inside its input, so its total is input plus output. Codex reports tokens only when its turn completes, so a run it was stopped in has a time but `tokens not reported`;
- every finding a reviewer raised, as a `####` heading with its severity, and lines for who raised it (`both`, `Codex` or `Claude reviewer`), whether it's `new` or a `repeat of review N #k` (only a reviewer marks a repeat; the worker may reject the mark, never add one), the finding (quoted), each round's replies to it (quoted), the worker's verdict and evidence, the agreed severity, and the outcome. Besides the rubric's four, an agreed severity can be `pre-existing: <severity>` (every reviewer that holds it tagged it `pre-existing`, in its report or a round, and the worker found the same failure at the fork point), `withdrawn` (its raiser took it back in a round, and no reviewer holds it), `split` (one reviewer holds it and the other refutes it; the worker settles it), `flipped: <severity>, was <earlier> in review N` (a repeat that an earlier review settled as not a defect, and a reviewer now holds at must fix or should fix), `disputed` (the worker disagrees, with evidence, and no reviewer does) or `uncertain`. The worker fills in the outcome once it has acted:
  - `fixed in <sha>`: a must fix or should fix, or a fix-later or nitpick finding in the PR's lines; with `(<n> instances)` when it fixed more than one instance of the finding's class, and `; left for the user: also at the fork point, <path:line>, …` when it found old instances no finding covers;
  - `proposal <file name>`: a fix-later finding outside the PR's lines;
  - `recorded`: a nitpick outside the PR's lines, or a pre-existing nitpick;
  - `withdrawn in round <n>`;
  - `not a defect: <evidence>`: a split it set aside;
  - `left for the user`: a finding it disputes or can't settle;
  - `left for the user: its fix would cross <the bound>`: a finding that's right, but whose fix would break one of the task's gates, reach into its Out of scope or go against a project rule;
  - `left for the user: pre-existing, <the fix's size>; proposal <file name>`: a defect that already failed the same way at the fork point;
  - `left for the user: verdict changed since review N`: a flipped finding;
  - `left for the user: still open from review N`: a repeat of a finding an earlier review left for the user, which the user hasn't decided since;
  - `left for the user: <the cost>`: a must fix that only a deploy step or the docs could close. The cost says what fails, for whom, and for how long;
  - `left for the user: <the fix's cost>`: a fix-later finding in the PR's lines whose fix is too big for the PR. The cost says the fix's size and what it touches;
  - `left for the user…; decided by the user: <the decision>`: any of these once the user has decided it. The worker adds the decision to the end of the finding's outcome, and of each later repeat's (`left for the user: still open from review 2; decided by the user: no change`). `crew stats` still counts it as left for the user; `crew status`'s `finding(s) left for you` doesn't;
- each reviewer's conclusion and what they couldn't check;
- `Summary posted`, under the newest review, once the worker has posted the pass's summary comment with `crew review-summary`. That comment is filled in from `templates/review-comment.md` and this record alone. It carries `<!-- crew -->`, so `crew feedback` skips it, and `<!-- crew review-summary: review N -->`, N the newest review, so a second `crew review-summary` for the same review edits it instead of posting another.

Before it writes a review's text, the skill records the review through crew (see [Records](#records)): its number, one past the last `### Automated review` heading, its range, fork point, reviewers and how many findings it has with `crew automated-review`, which prints the heading; then each finding's severity and labels with `crew finding`, which prints its number as `N.K` for the `#### K.` heading. They refuse a severity or reviewer crew doesn't know, a finding with no review recorded, and a range that isn't commits of the task's branch. A skill cut short before the text runs step 8 again from the start, and the same number records the review anew in place of the first try.

The worker records each outcome the same way, before its line: `crew outcome TASK N.K "<outcome>"` refuses an outcome that doesn't start with words crew knows (`left for user`, say), and prints the finding's Outcome line. Once you decide a finding left for you, `crew user-decided TASK N.K "<decision>"` records it, and prints the line with `; decided by the user: <decision>` added. Both refuse a finding that isn't recorded, and `crew user-decided` one whose outcome isn't, naming `crew outcome`. Run again in the same words, a command prints the same line. In other words, it records them in place of the old ones: that's how the worker corrects an outcome, or records your change of mind. `crew user-decided --undo TASK N.K` takes back a decision recorded on the wrong finding. Before it records a corrected outcome, the worker empties the finding's line, so a session stopped in between leaves an empty line for it to come back to. A decision it checks against yours: a line whose decision isn't your latest on that finding (for a line `still open from review <N>`, on the finding it's still open from) is one it comes back to. A review written before crew recorded reviews takes its outcomes in the text alone.

A pass that has run all its reviews, and still needed fixes for the last one, didn't converge. The PR isn't marked ready, and the worker asks what to do with `crew ask`, rather than review again on its own. When the branch is past `MAX_PR_LINES` or holds two concerns, its summary proposes smaller pieces, and it asks whether to split the branch into them (`split as proposed`, `review it anyway` or `take it as it is`), as it does before a PR on a branch that big. Otherwise it asks only `review it anyway` or `take it as it is`. The answer goes under Decisions, like any other.

## Review rounds

`crew feedback TASK` pulls the PR comments that are newer than `feedback_since`. *Your* comments are appended as `### Round N`. Collaborators' comments (people with write access, not bots) go under Open questions as unchecked items, for you to decide on; nobody acts on them until you do. Anyone else's are ignored. Each comment and review summary is listed with its ID. Workers react to them with `crew react` (👀 when they pick a round up, 🚀 before changing code for a comment), and answer them with `crew reply`: an inline comment in its thread, and a conversation comment or review summary with a PR comment that quotes it (GitHub has no threads for those). `crew reply` refuses an ID that isn't on the task's own PR. It appends a hidden `<!-- crew -->` marker so later `crew feedback` runs don't read those replies back as new feedback (the replies are posted under your GitHub account).

A round can also ask for another pass of automated review, with the line `- [ ] Automated review requested (<source>)`, last in the round: one line for each request, and one pass answers them all. The source is `comment <id>`, for your PR comment whose whole text is `crew review` (which the round lists in place of the comment), or `crew review`, for a round of its own that the `crew review TASK` command appends. The worker runs the pass after the round's comments, and ticks the line; the pass's summary comment answers it. A round that only asks for a pass counts toward `MAX_REVIEW_ROUNDS` like any other.

When CI goes red on a PR its worker has handed to you (`pr-open`), `crew tick` runs `crew ci-fix TASK`, which appends a round of its own holding one line: `- [ ] CI failed on <short sha>: <check>, <check>`. It does so once every check on that head commit has finished, and once for each head: the line is the record, and no key keeps it. The worker deals with it before any comments in the same round, posts a comment with `crew ci-summary` saying why CI was red and what it did, and ticks the line. When its branch didn't cause the red CI, it passes `--not-the-branch`, and crew ends the line with ` (the branch didn't cause it)`: `- [x] CI failed on <short sha>: <check> (the branch didn't cause it)`. A later `crew ci-summary` for the same head without the flag takes it off. That comment carries `<!-- crew -->` and `<!-- crew ci-summary: <short sha> -->`, so a second `crew ci-summary` for the same head edits it. The worker names the head (`crew ci-summary TASK SHA FILE`), which a CI line must report. A round that only reports red CI doesn't count toward `MAX_REVIEW_ROUNDS`. Once a task has had `MAX_CI_FIXES` of these lines without that ending, red CI on a new head goes under Open questions instead, as `- [ ] CI is still red on <short sha> after <n> CI rounds the branch caused (MAX_CI_FIXES=<n>): <checks>. Look at it yourself, or tell the worker to try again.`, and `crew tick` marks the task `needs-input`. That question is yours even in a goal's task: the goal lead isn't sent it. The lead ticks it once you've answered, and sets the task back to `pr-open` if the worker isn't resumed.

When a PR its worker has handed to you (`pr-open`) stops merging cleanly into the task's `base`, and the task isn't stacked, `crew tick` runs `crew catch-up TASK`, which appends a round of its own holding one line: `- [ ] Conflicts with <base> at <short sha>`, the SHA being the base branch's tip on origin when crew saw the conflict. It does so once for each commit of the base: the line is the record, and no key keeps it. While GitHub is still working out whether a PR conflicts, and when the PR targets a branch other than the task's `base`, it waits. The worker merges the base in before anything else in the round, resolves the conflicts, runs the checks, pushes without force, and ticks the line. It posts no comment: the merge commit says what happened. A round that only reports a conflict doesn't count toward `MAX_REVIEW_ROUNDS`. A stacked task's conflicts are a restack's (see Stacked tasks).

## Log

A task's `## Log` is always its last section: a line for each thing that happened, `- YYYY-MM-DD HH:MM — <message>`, written by `crew` and by `crew log`. Every change of status has a line of its own, `status → <status>`, and `crew hand-on` logs `For the user: <why>` for a question a goal lead leaves for you. `crew nudge` logs `nudged: turn ended mid-task at <short sha>` when it resumes a stalled worker, with the head of its branch (a worker waiting on a background command or subagent it started hasn't stalled); until a new commit or a `status → ` line follows it, the next stall goes to the lead instead.

Each run of a review step logs a record of what it found: a line whose message starts `<step>: <raised> raised, <taken> taken`, then anything, such as how each finding was settled. `<raised>` is how many findings the run raised, and `<taken>` how many of them changed the work: the brief, for a brief review, and the branch for the others. The steps are:

- `Brief review`: the brief reviewer, run by the lead or a goal lead;
- `Exhale`: the worker's `/simplify`, which makes its changes rather than listing them. Each change it makes is a finding raised, and each one the worker keeps is taken;
- `Pre-PR review`: the casual observer;
- `Security review`: `/security-review`, on a high-risk task;
- `<agent name>`: a review agent that the repo's AGENTS.md has the worker run, named as AGENTS.md names it.

A rerun is logged under its step's name, though a label such as `Brief review (2nd): …` is read as the same step. Automated review keeps its own record (see Automated reviews): there, every finding counts as raised, and one fixed as taken. Records from before this form count as runs whose value is unknown, never as runs that took nothing: `Plan review: …` (the brief review's old name), `Exhale: folded …`, an agent's `test-review: no findings` or `test-review x2`, and two that say only that the step ran in the task: a `Pre-PR review` inside another entry, and a `### Security review` entry under Evidence. An old record doesn't count once a record of its step in this form has come at or before it: from then on the step's runs are counted, so an old-form line only names one of them again. Those last two don't count if the task has a record of their step in this form at all.

`crew stats` reads the status lines (for a task from before them, the `dispatched`, `followup (…)` and `PR merged` lines), the `For the user:` lines, the lines ending `recorded under Open questions for the user`, the `Reviewers:`, `Agreed severity:` and `Outcome:` lines under Automated reviews, and the comment items of Review rounds. The misses run of `crew gardener` reads when a task merged, the comment items, and the times in the headings of review rounds and automated reviews. So their forms are an agreement with both: a change to one needs a change to them.
