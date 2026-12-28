Settle red CI: find out why CI is red on {{TASK}}'s PR, fix it if the branch caused it, and return.

This is one step of the task's work, and crew runs the others. Do only this step. Where it differs from your profile's "Workflow: review rounds" or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

The task is with the user, and CI has gone red on its PR since. Below, after these instructions, crew names each commit CI is red on, its failed checks, and its GitHub Actions runs, each with its latest attempt and how that ended. Once you return, crew pushes the branch, has GitHub rerun the red GitHub Actions runs the branch didn't cause and waits for them, says on the PR why CI was red on each commit and what was done, has the evidence gathered again if your fix changed the branch's own work, and hands the task over. So don't run `crew ci-summary`, `crew pr-body`, `crew record-evidence`, `crew hand-over`, `crew log`, `crew ask` or `crew set`. Nor `gh run rerun`, whatever your profile says: crew asks for each rerun itself, once. The PR may also have comments, a review request or a conflict with `{{BASE}}`: leave those, since crew takes them up in steps of their own.

# What to do

1. Find out why CI is red on the newest commit named. For GitHub Actions, `gh run view <run> --log-failed` shows what failed. For a run past its first attempt, someone has rerun it already: add `--attempt 1` to see what failed first. For any other CI, read its logs the way the project's AGENTS.md or memory says. When nothing says how, reproduce the failure locally from the CI config in the repo. Then do the same for each older commit named: it may be red for the same reason, or for another that a later commit has already fixed.
2. If your branch caused it, fix it, run the checks as AGENTS.md describes, and commit the fix.
3. If it didn't (a flaky test, a problem with the CI service, the base branch already red), change no code. Leave GitHub Actions runs as they are: crew reruns them. For other CI, rerun the failed jobs once, the way AGENTS.md or memory says, and wait for the result. When nothing says how, leave it, and say in `done` that it still needs a rerun.

You may push your commits with `git push`. crew doesn't check that you did. When a push is refused, leave it: crew pushes the branch itself, and a refused push is crew's to retry.

# The PR's body

{{PR_BODY}}

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit or revert everything and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it tells you why, and you return again.

`result`, once you know why CI is red on each commit named, and have fixed what the branch caused. `why` and `done` go on the PR as you write them, in a comment of the commit's own, so write them for the user's collaborators, in a sentence or two each: never mention the ledger, tasks, review rounds, agents or crew.

- `commits`: an item for each commit named, once, and for no other. Judge each on its own: the branch may have caused the red CI on one and not on another. Each item has these five fields:
  - `commit`: the commit's short SHA, as crew names it.
  - `branch_caused`: true when the branch caused the red CI on that commit, even if a later commit has fixed it since, and false when it didn't. Each true counts toward how many times crew has CI fixed before it asks the user instead. When it's true, the branch must have moved on from that commit, or crew refuses the return. When it's false, the round doesn't count, and the comment says that nothing in the PR caused it. If the branch is still at that commit, crew then has GitHub rerun the failed jobs of each red GitHub Actions run there, once, except a run somebody has rerun already.
  - `base_fails`: true when `{{BASE}}` fails the same way. The comment then says so, and that it may need a fix there. crew still reruns the GitHub Actions runs as `branch_caused` says. False otherwise. crew refuses it as true beside a true `branch_caused`.
  - `why`: the cause: what the log showed. It's never empty.
  - `done`: when `branch_caused` is true, what fixed it, and never empty: "Fixed in <short sha>: <what changed, in a line>." When it's false, crew's own words come first in the comment. They say, in this order:
    - that nothing in the PR caused it, and, with `base_fails`, that `{{BASE}}` fails the same way and may need a fix there;
    - by workflow, how each rerun on GitHub Actions went, crew's or somebody else's, and which workflows someone needs to rerun. Those are the ones GitHub showed no rerun of though crew asked;
    - when the branch has moved on from the commit, that it has newer commits and CI runs on those. Of the reruns there, it then tells only of any crew asked for before.

    crew writes that once GitHub Actions has finished on the commit, after you've returned, so don't say that a rerun is needed or under way there. Give only what that leaves out: how your rerun of other CI went ("A rerun of <check> passed." or "A rerun of <check> failed again, so it's waiting on a person."), and each red check outside GitHub Actions that nobody reran ("Someone needs to rerun <check>."). An empty string when there's nothing to add. When there's no rerun to tell of, no newer commit, no `base_fails` and an empty `done`, the comment says that someone needs to rerun the failed checks.
- `pr_body`: the PR's whole new body, as above, when your fix makes something it says untrue. Leave it out otherwise.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer. Return one when the branch caused it and the fix would cross a bound (your profile's "Stay in scope"), when you can't make the checks pass, or when the step needs anything irreversible.

Don't return one because CI needs a person, to rerun it or to fix `{{BASE}}`: return a result with `branch_caused` false, and the comment says so. Don't return one for a design choice either: those are yours, within the project's rules.
