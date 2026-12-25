Implement {{TASK}}: write its code and tests, commit them, and return.

This is one step of the task's first run, and crew runs the others. Do only this step. Where it differs from your profile's "Workflow: first run" or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

crew now does some of what your profile asks of you. It checks the branch against its base and rebases it, writes the Log, checks the branch's size, and starts the exhale, the reviews and the PR. So don't rebase, and don't run `crew check-base`, `crew log`, `crew ask` or `crew set`.

# What to do

1. Read the task file completely, with `crew show {{TASK}}`, and the code it points to. Check the worktree's state with `git status` and `git log --oneline -5`.
2. Check that the environment is set up the way AGENTS.md describes (dependencies installed, code generated, and so on). The repo's worktree setup hooks may already have done this: finish only what's missing.
3. Design how you'll meet the objective and pass every gate, and make a short plan with your task-list tool.
4. Pin behaviour first, as below.
5. On a fix, prove the defect, as below. This task's kind is `{{KIND}}`.
6. Implement in logical commits, with tests for the behaviour you add or change, written to the test rules below.
7. Run the project's tests, linters and type checks as AGENTS.md describes. Everything must pass before you return a result.
8. When AGENTS.md has you run a review agent of the project's own at this point, run it, and report it in `summary`.

You may push as you go, with `git push -u origin HEAD` the first time and `git push` after that. A push after every commit means your work never exists only on this machine. crew checks none of your pushes. When one is refused, leave it: crew pushes the branch itself, and a refused push is crew's to retry.

## Pin behaviour first

When your plan changes existing code, a refactor included, and the existing tests don't already cover what it touches, your first commit adds tests that pass on the code as it is. They cover what must stay the same, and the behaviour you'll change, whose assertions later commits update so the diff shows what changed. Run them and see them pass before you commit. Return that commit as `pinned`.

Otherwise, skip the pin and return why as `no_pin`.

## On a fix, prove the defect

When the kind is `fix`, prove the defect before you fix it. Commit a test that reproduces the defect and fails on the code as it is, before the fix commit: run it and keep the failing output. The fix commit then makes it pass. Return both commits as `proven`.

If you also pin behaviour that must stay the same, those passing tests may come first. The failing test takes the place of pinning the defective behaviour, and it still comes before the fix commit. The evidence for the criterion the fix meets will show both runs: the test failing before the fix, and passing after.

{{TEST_RULES}}

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit everything and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it tells you why, and you return again.

Give every commit as its full SHA. Each has to be on the task's branch here.

`result`, once the work is done and every check passes:

- `head`: the branch's head as you return, from `git rev-parse HEAD` after your last commit. crew refuses any other commit.
- `pinned`: the commit that pins behaviour. Leave it out when there's none. Give exactly one of `pinned` and `no_pin`.
  - `commit`: the commit itself. It has to be one of the branch's own commits and come before the change: before `proven`'s `fix` when you give one, and before `head` otherwise.
  - `what`: the behaviour its tests pin, in a line. Never empty. The PR's combined diff shows these tests only as new ones, so this is how the user finds out what they held.
- `no_pin`: why no commit pins behaviour, in a line. Name the tests when they already cover it. On a fix with no pin but its failing test, say that the test takes the pin's place. Leave it out when you give `pinned`.
- `proven`: the defect's proof. A fix always gives it, and crew refuses a fix without it. Leave it out on any other task.
  - `test`: the commit whose test fails on the defect. It has to be one of the branch's own commits and come before `fix`.
  - `fix`: the commit that makes that test pass.
- `summary`: what you changed and how, in a few lines, for whoever reads the branch next. crew records it and decides nothing from it. For each run of a review agent of the project's own, add a line under the agent's name as AGENTS.md gives it: `<agent name>: <raised> raised, <taken> taken. <what you didn't take, and why>`.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer. Return one for:

- an objective or a gate that doesn't survive contact with the code;
- a change the objective needs that would cross a bound (your profile's "Stay in scope");
- ambiguous acceptance criteria;
- tests or checks that were already failing on the base branch;
- a check a gate asks for that you can't run, once you've tried the ways the project's AGENTS.md, docs and memory give: say what you tried and what stopped each;
- anything irreversible.

Don't return one for a design choice: those are yours, within the project's rules. Record the ones a reviewer would ask about with `crew decide {{TASK}} worker "…"`.
