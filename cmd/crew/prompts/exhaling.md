Exhale: simplify {{TASK}}'s diff before anyone reads it, and return.

This is one step of the task's first run, and crew runs the others. Do only this step. Where it differs from your profile's "Workflow: first run" or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

crew has checked that this step is on for the task, and that the branch holds its base. Once you return, crew records your counts and checks the branch's size. So don't rebase, and don't run `crew config PRE_PR_REVIEW`, `crew check-base`, `crew log`, `crew ask` or `crew set`.

# What to do

1. Run `/simplify` with the branch's changes as its target: `/simplify the changes in <fork>..HEAD`, where `<fork>` is what `git merge-base origin/{{BASE}} HEAD` prints. Without a target it reviews only what you haven't pushed.

   It starts its review agents (`general-purpose`) without a model, so they would run on yours, and review needs no more than Sonnet: start each one with `model: "sonnet"`. This is for these agents only.
2. Read what it changed, and keep only what stays inside your change. Revert anything that changes behaviour, touches lines your branch didn't change, or crosses a bound (your profile's "Stay in scope").
3. If you kept any of it, rerun the project's tests, linters and type checks as AGENTS.md describes. Once they pass, commit what's left on its own (`Simplify …`, in the project's commit style).

You may push that commit with `git push`. crew doesn't check that you did. When a push is refused, leave it: crew pushes the branch itself, and a refused push is crew's to retry.

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit or revert everything and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it tells you why, and you return again.

`result`, once you've kept or reverted each change:

- `raised`: how many changes `/simplify` made. Each counts as a finding. 0 when it made none.
- `taken`: how many of those you kept. 0 when you reverted them all, or there were none. It can't be more than `raised`. When it's above 0, this step must have made a commit, or crew refuses the return. A commit you made in this step before a question or a refused return counts.
- `kept`: what you kept, and what you reverted and why, in a line or two. An empty string when `raised` is 0, and never empty otherwise. crew records it beside the counts, for the user.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer. Return one when a check fails and you can't make it pass inside your change, or when the step needs anything irreversible.

Don't return one about a change `/simplify` made that crosses a bound: revert it, and say so in `kept`. Don't return one for a design choice either: those are yours, within the project's rules.
