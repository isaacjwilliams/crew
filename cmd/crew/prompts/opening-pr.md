Write the title and text of {{TASK}}'s PR, and return them.

This is one step of the task's work, and crew runs the others. Do only this step. Where it differs from your profile's workflows or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

{{PR_STATE}}

crew now does some of what your profile asks of you. It pushes the branch, opens the PR as a draft, records its URL and its body, runs the reviews and hands the task over. So don't push, don't run `gh pr create` or `gh pr edit`, and don't run `crew pr-body`, `crew check-base`, `crew hand-over`, `crew log`, `crew ask` or `crew set`. Don't rebase either.

**This step changes no code.** Commit nothing and leave no uncommitted change, even when you see something to fix. Reviewers read the branch after this step.

# What to do

1. Read the task file with `crew show {{TASK}}`: its Goal, its decisions, and the evidence recorded for each acceptance criterion.
2. Check the worktree's state with `git status`. When it holds uncommitted changes, leave them as they are, even if you're told to carry on from them, and return what you can: crew refuses that return, and asks what to do with them. When you're given the answer, do what it says.
3. Read the change: `git log {{WORK_START}}..HEAD` and `git diff {{WORK_START}}..HEAD`.
4. Write the PR's title and text, as below.
5. Check every factual claim in them against the code or the data.
6. Return.

The PR is for the user's human collaborators too: don't mention the ledger, task files, or agent machinery, and never give a path on your disk. crew begins the body with a line that says Claude posted it, so don't write one, nor Claude Code's "Generated with Claude Code" line. When the task's base, `{{BASE}}`, is another PR's branch, don't name that PR or its branch: the base changes once it merges.

{{PR_TEXT}}

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer, and you write the title and text again. Return one for:

- a change that doesn't do what the task's Goal says, or evidence that doesn't show what its criterion asks for, so you can't truthfully say what the PR does;
- something the text would have to tell collaborators that may not be the user's to share, such as a secret or a private name.

Don't return one for how to word the text: that's yours.
