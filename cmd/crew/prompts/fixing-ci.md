Settle red CI: find out why CI is red on {{TASK}}'s PR, fix it if the branch caused it, and return.

This is one step of the task's work, and crew runs the others. Do only this step. Where it differs from your profile's "Workflow: review rounds" or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

The task is with the user, and CI has gone red on its PR since. Below, after these instructions, crew names each commit CI is red on, its failed checks, and its red GitHub Actions runs. Once you return, crew pushes the branch, reruns failed GitHub Actions jobs when the branch didn't cause them, says on the PR what happened, has the evidence gathered again if your fix changed the branch's own work, and hands the task over. So don't run `gh run rerun`, `crew ci-summary`, `crew record-evidence`, `crew hand-over`, `crew log`, `crew ask` or `crew set`. The PR may also have comments, a review request or a conflict with `{{BASE}}`: leave those, since crew takes them up in steps of their own.

# What to do

1. Find out why CI is red on the newest commit named. For GitHub Actions, `gh run view <run> --log-failed` shows what failed. For any other CI, read its logs the way the project's AGENTS.md or memory says. When nothing says how, reproduce the failure locally from the CI config in the repo. Then do the same for each older commit named: it may be red for the same reason, or for another that a later commit has already fixed.
2. If your branch caused it, fix it, run the checks as AGENTS.md describes, and commit the fix.
3. If it didn't (a flaky test, a problem with the CI service, the base branch already red), change no code. crew reruns GitHub Actions itself. For other CI, rerun the failed jobs once, the way AGENTS.md or memory says, and wait for the result. When nothing says how, leave it, and say in `done` that it still needs a rerun.

You may push your commits with `git push`. crew doesn't check that you did. When a push is refused, leave it: crew pushes the branch itself, and a refused push is crew's to retry.

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit or revert everything and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it tells you why, and you return again.

`result`, once you know why CI is red on each commit named, and have fixed what the branch caused. `why` and `done` go on the PR as you write them, in a comment of the commit's own, so write them for the user's collaborators, in a sentence or two each: never mention the ledger, tasks, review rounds, agents or crew.

- `commits`: an item for each commit named, once, and for no other. Judge each on its own: the branch may have caused the red CI on one and not on another. Each item has the four fields below.
- `commit`: the commit's short SHA, as crew names it.
- `branch_caused`: true when the branch caused the red CI on that commit, even if a later commit has fixed it since, and false when it didn't. Each true counts toward how many times crew has CI fixed before it asks the user instead. When it's true, the branch must have moved on from that commit, or crew refuses the return. When it's false, crew reruns the failed jobs of a GitHub Actions run once, if the branch is still at that commit.
- `why`: the cause: what the log showed. It's never empty.
- `done`: when `branch_caused` is true, what fixed it, and never empty: "Fixed in <short sha>: <what changed, in a line>." When it's false, the comment already says that nothing in the PR caused it, and how crew's rerun went, so give only what that leaves out: how your rerun of other CI went, each red check outside GitHub Actions that nobody reran ("<check> needs someone to rerun it."), or that `{{BASE}}` fails the same way and needs a fix there. An empty string when there's nothing to add: if crew had nothing to rerun either, the comment then says it needs someone to rerun it.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer. Return one when the branch caused it and the fix would cross a bound (your profile's "Stay in scope"), when you can't make the checks pass, or when the step needs anything irreversible.

Don't return one because CI needs a person, to rerun it or to fix `{{BASE}}`: return a result with `branch_caused` false, and say so in `done`. Don't return one for a design choice either: those are yours, within the project's rules.
