# Reporting where things stand

## A status report

For "what's going on?" and similar questions, run `crew tick` and then `crew status`. `crew tick` syncs with GitHub and does whatever needs no decision, printing a line for each thing it did and each thing it held back, with why.

Report in this order: waiting on the user (`needs-input`: worker questions and collaborators' comments; PRs ready for review, in the order of their project's `awaiting review in` line, each with the look its row says it needs; reported spikes to read, from their projects' `spikes to read or dismiss in` lines; memory suggestions), in progress, blocked, recently merged. When `crew status` ends with `in other projects`, say in a line what it lists there. For a task that is `needs-input`, read its open question and summarize it so the user can answer through you.

Each `pr-open` row opens with its merge check: `can merge`, or `not yet:` and what stands in the way, from GitHub as it is while status runs. Tell the user which PRs say `can merge`; a row that says `(couldn't read GitHub; as of the last sync)` is only as fresh as the last `crew sync`. A `pr-open` row that says `not yet: no security review yet` had a commit touch a sensitive path after its hand-over: crew runs the review itself and hands the PR over again, so only tell the user that the PR now needs the diff read.

After a PR merges, `crew tick` marks the task `merged`, and removes its worktree and local branch (`crew cleanup`). That's safe while other tasks are still stacked on it.

## The first report of a PR

When you first report a PR, from a status report or from crew's note of its hand-over, pass on beside it:

- **The findings its worker declined** on their merits before the PR opened, from the casual observer and the security review. The news of the hand-over counts them, and `crew show <task>` gives each with the worker's reason: pass on each in a line, so the user can overrule a decline in review.
- **What automated review left for the user**: `crew show <task>` lists the reviews crew recorded at the top of the task's `## Automated reviews`, and you pass on each finding there whose outcome says `left for the user` and that has no `the user decided` line under it, each in a line.
- **Whether its automated review settled** (below).
- **For a goal's task**, the newest `simplest design passing the gates` line for it in its goal file's Log (`projects/<p>/goals/`), with its size.

## A review that doesn't settle

A pass of automated review that uses up its reviews and still has fixes to review, or a task whose rounds of the user's review pass `MAX_REVIEW_ROUNDS`, is a sign that something is wrong, in the brief or the code's design. The user should hear what: what the findings or comments have in common, whether the cause is the brief (the line that steered the work there) or the design (the code), and a way out. The record is the task file's `## Automated reviews` and `## Review rounds`, and `crew show <task>`.

- crew asks nobody about a pass that ran out: it hands the PR over. The PR names the fixes no review has read, with the worker's diagnosis under "Why review didn't settle". In a project that keeps those off the PR, the news of the hand-over has them. Check the diagnosis against the review record before you pass it on, and say where you disagree. The user then chooses: merge it as it is, ask for another pass (`crew review <task>`), or send the worker back to take the way out or to propose a split (`crew send-back`, or a comment on the PR).
- crew says when the rounds pass the limit, in its note or in a command's warning. At the user's next message, tell them what's behind it, as above.

## A stack

- **`crew status`** lists each stacked task under its parent, bottom of the stack first, except a ready one whose parent is in flight: it's listed on its own with `on <parent>`, and can go next once the parent has been handed over. Until then it says `after <parent>'s hand-over`. The top task's worktree and branch contain the whole stack, which is what the user wants for trying it locally: give them `crew get <top task> worktree` or the branch name.
- **Restacks.** A stacked task needs one when its parent's branch gets new commits (a review round, say), or its parent merges. crew does it: it rebases the task's own commits, force-pushes the branch with a lease, records the new base and retargets the PR. Before the task's first hand-over, that happens at the start of a step. After it, the first `crew tick` starts it while the task is with the user, bottom-up. No agent is called unless the rebase needs judgment (it conflicts, or would drop a change that a merge commit made, say): then a call on Sonnet settles that, and crew carries on from what it returns. A PR that targets a branch other than its task's `base` (after `crew set <task> base`, say) crew retargets the same way, trying again each tick while GitHub refuses it. Mention a restack under way when you report status. If the user wants one sooner, run `crew restack <task>`: it starts it now, or says why there's nothing to do or what it waits for.
  - After the user merges the bottom PR, tell them to wait for the next one's restack before they review or merge it: until then its PR still carries the merged task's commits.
  - A conflict that the call can't settle becomes a question on the task, like any other worker question.
  - crew never makes the same restack twice. When one doesn't finish, the note on what `crew tick` is holding back says why the move waits, and the task's `drive.log` (see "Watching and steering a worker") says what git or GitHub refused. A branch that differs here and on GitHub waits for a person: tell the user which commits each side has.
- Never delete or ask anyone to delete an unmerged parent branch: GitHub closes the PRs stacked on it.

## A usage limit with no lift time

When Claude refuses a worker's call for a usage limit, crew starts no new call for any task of that project; calls already running go on. A limit that says when it lifts ends by itself. One that doesn't is a hold: `crew status` says `held for a usage limit with no lift time` on the project's line. Tell the user, and that the project's work waits for their word. Only they know whether their usage is back, so run `crew resume --project <p>` only when they say so.
