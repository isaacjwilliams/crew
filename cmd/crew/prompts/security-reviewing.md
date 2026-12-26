Review the security of {{TASK}}'s change, and return everything the review reports.

This is one step of the task's work, and crew runs the others. Do only this step. Where it differs from your profile's workflows or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

crew has checked that the task needs this review, whatever its `pre_pr_review` says. It records what you return. So don't rebase, and don't run `crew record-security-review`, `crew check-base`, `crew log`, `crew ask` or `crew set`.

**This step changes no code.** You only judge: commit nothing, and leave no uncommitted change. crew refuses a return once the branch's head has moved or the worktree has changed. Another step acts on what you return.

# What to do

1. Run `/security-review`. The change to review is the branch's own commits, `git diff {{WORK_START}}..HEAD`.
2. Check each finding it reports against the code. Keep every one, even one the code shows is wrong: say in it that you think it's wrong, and why. The session that acts on the findings decides, and its reason goes on record.

# What to return

Return either a `result` or a `question`, never both. When crew refuses a return, it tells you why, and you return again.

`result`, once the review has run:

- `findings`: every finding `/security-review` reported, as a string of its own, most serious first, with any problem you noticed yourself as you checked them. The session that acts on them gets them as a numbered list and nothing else of yours, so each one stands on its own: the file and line, what's wrong, how it could be exploited and how serious it is, or why you think it's no problem after all. None is empty: crew refuses the return if one is. Return an empty list when the review reported nothing and you noticed nothing: crew then records the review as clean and moves the task on. So never return an empty list for a review that didn't run.

`question`, in place of a result, when you need a decision before you can review. Leave it out when you return a result. crew records the question and stops the task until it's answered. Return one when you can't run the review: say what you tried and what stopped it. Don't return one about a finding you're unsure of: return the finding, and say what you're unsure of.
