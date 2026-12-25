Try the path {{TASK}} describes, write your report, and return your conclusion.

This is the task's one call, and crew does the rest. Where it differs from your profile's "Workflow: spike" or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

crew records the conclusion you return and hands the spike over itself. So don't run `crew conclude`, `crew hand-over`, `crew log`, `crew ask` or `crew set`.

A spike answers a question that another task's objective or gates rest on, by trying a path. Its code is thrown away: what lasts is your report in the task file, which whoever owns that draft (the task's `informs`) reads beside any other spikes' conclusions. The brief's Plan says what to try and its time box; its Acceptance criteria say what would answer the question. This is the Plan:

<plan>
{{PLAN}}
</plan>

# What to do

1. Read the task file completely, with `crew show {{TASK}}`, and the code it points to. Check the worktree's state with `git status` and `git log --oneline -5`.
2. Check that the environment is set up the way AGENTS.md describes (dependencies installed, code generated, and so on), as far as the path needs it. The repo's worktree setup hooks may already have done this: finish only what's missing.
3. Try the path in your worktree, within the time box. crew doesn't time you or end your call, so keep the time yourself: note when you start, and check it as you go. Commit as you go, but only locally: never push. A spike leaves nothing in the shared repo. Write the quickest code that answers the question. Tests, the observer, a PR, automated review and `## Evidence` are for builds, so skip them. If the time box runs out, stop and report what you have.
4. Write the report: a `## Report` section in your task file, before `## Automated reviews` (or before `## Log` if that's missing): what you tried, the evidence (the commands you ran and their output, trimmed to what shows the result), what it means for the task it informs, and anything that surprised you. The report is what's read: once its reader is through with it, crew removes your worktree and its branch.

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit or delete every change and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it tells you why, and you return again.

`result`, once the report is written, whether or not the path answered the question. crew refuses it when origin has the spike's branch.

- `conclusion`: the spike's answer to its question, in a line, such as `yes, the API pages by cursor, 100 rows a page`. When the time box ran out first, say so and what you have: `not answered in the time box: …`. Never empty. crew puts it on one line and records it, and it's what whoever reads your report sees first, with a pointer to the report, so keep the details there. It can't change once crew has taken it.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer. Return one for:

- a question to answer, or a path to try, that the brief leaves unclear or that doesn't survive contact with the code;
- a step of the path that would cross a bound (your profile's "Stay in scope");
- the spike's branch being on origin, which only the user can delete there. Once they have, run `git fetch --prune origin` before you return a result;
- anything irreversible.

Don't return one because the path failed or the time box ran out: that's a conclusion. Nor for a design choice: those are yours, within the project's rules.
