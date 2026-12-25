Review the security of {{TASK}}'s change, and return what you found.

This is one step of the task's work, and crew runs the others. Do only this step. Where it differs from your profile's workflows or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

crew has checked that the task needs this review, whatever its `pre_pr_review` says. It records what you return. So don't rebase, and don't run `crew record-security-review`, `crew check-base`, `crew log`, `crew ask` or `crew set`.

**This step changes no code.** You only judge: commit nothing, and leave no uncommitted change. crew refuses a return once the branch's head has moved or the worktree has changed. Another step acts on what you find.

# What to do

1. Run `/security-review`. The change to review is the branch's own commits, `git diff {{WORK_START}}..HEAD`.
2. Check each finding against the code, and leave out one the code shows is wrong.

# What to return

Return either a `result` or a `question`, never both. When crew refuses a return, it tells you why, and you return again.

`result`, once the review has run:

- `findings`: each problem you found, as a string of its own, most serious first. The session that acts on them gets them as a numbered list and nothing else of yours, so each one stands on its own: the file and line, what's wrong, how it could be exploited and how serious it is. None is empty: crew refuses the return if one is. Return an empty list when nothing is wrong: crew then records the review as clean and moves the task on. So never return an empty list for a review that didn't run.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered. Return one when you can't run the review: say what you tried and what stopped it. Don't return one about a finding you're unsure of: return the finding, and say what you're unsure of.
