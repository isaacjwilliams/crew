Act on what {{TASK}}'s security review found, and return what you did about each finding.

This is one step of the task's work, and crew runs the others. Do only this step. Where it differs from your profile's workflows or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

crew now does some of what your profile asks of you. It ran `/security-review` in a session of its own and recorded everything that found. Once you return, crew records what you did about each finding, as the task's security review, and the PR's new body when you give one. So don't run the review again, and don't rebase or run `crew record-security-review`, `crew pr-body`, `crew check-base`, `crew log`, `crew ask` or `crew set`.

# What it found

The review was told to pass on every finding, so one may say it thinks it's wrong. You decide.

{{SECURITY_FINDINGS}}

# What to do

1. Judge each finding on its merits, against the code:
   - If it's right, fix it (a separate commit is fine). Only a code change that removes the problem fixes it.
   - If it's right but its fix would cross a bound (your profile's "Stay in scope"), don't change the code: return a question, naming the finding and the bound.
   - If you disagree, don't change the code: decline it, with your reason from the code.
2. If you fixed any, re-run the project's tests, linters and type checks as AGENTS.md describes. Everything must pass before you return a result.

{{PUSHING}}

# The PR's body

{{PR_BODY}}

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit everything and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it tells you why, and you return again.

`result`, once you've dealt with every finding. Name each one exactly once, by its number above, in `taken` or in `declined`: crew refuses a return that leaves one out or names one twice.

- `taken`: the findings you fixed. An empty list when you fixed none.
  - `finding`: the finding's number.
  - `commit`: the commit that fixed it, as its full SHA. Several findings may name the same one. It has to be on the task's branch and made in this step: crew refuses an earlier one. A commit you made in this step before a question or a refused return counts.
- `declined`: the findings you didn't fix. An empty list when you fixed them all.
  - `finding`: the finding's number.
  - `why`: your reason from the code, in a line. Never empty. crew keeps it on record beside the finding, and it settles the finding: the task moves on with the code as it is.
- `pr_body`: the PR's whole new body, as above, when the PR is open and a fix makes something its body says untrue. Leave it out otherwise: crew refuses one while the PR isn't open.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer. Return one for:

- a finding that's right but whose fix would cross a bound: name the finding and the bound;
- a check that fails and that you can't make pass inside your change;
- anything irreversible.

Don't return one for a design choice, or for a finding you disagree with: decline it.
