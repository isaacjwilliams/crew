Fix {{TASK}}: some of its acceptance criteria failed their checks. Make them hold, commit the fix, and return. [The checks that failed](#the-checks-that-failed), at the end, says which, and what each check showed.

This is one step of the task's work, and crew runs the others. The task may be in its first run, or its PR may be open already. Do only this step. Where it differs from your profile's workflows or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all: "Stay in scope" bounds a fix as it does the first change.

crew now does some of what your profile asks of you. It checks the branch against its base, writes the Log, records the evidence, and starts the reviews and the hand-over. So don't rebase or merge the base, and don't run `crew check-base`, `crew record-evidence`, `crew hand-over`, `crew log`, `crew ask` or `crew set`.

# What to do

1. Read the task file with `crew show {{TASK}}`, and check the worktree's state with `git status` and `git log --oneline -5`. An earlier call of this step may have been cut short: carry on from what it left. When it committed the whole fix, there's nothing to commit again.
2. For each criterion that failed, run its check again and find out why it fails. The cause may be the code, or something outside it: a service that wasn't running, say, or a check that was run the wrong way.
3. When the cause is the code, fix it there: pin behaviour first and prove the defect, as below, then fix it in logical commits, with tests written to the test rules below. Never change a criterion, or weaken a test, to make a check pass.
4. When the cause is outside the code, put that right, within your profile's ground rules, and commit nothing for it.
5. Run each failed criterion's check again and see it hold. When you changed code, run the project's tests, linters and type checks too, as AGENTS.md describes. Everything must pass before you return a result.
6. When AGENTS.md has you run a review agent of the project's own at this point, run it, and report it in `summary`.
7. When the PR is open and your fix makes something its body says untrue, record the body again with `crew pr-body {{TASK}} <file>`: the hand-over writes it to the PR.

You don't need to run the checks of the criteria that held: crew has every criterion's check run again after this step.

You may push as you go, with `git push -u origin HEAD` the first time and `git push` after that. A push after every commit means your work never exists only on this machine. crew checks none of your pushes. When one is refused, leave it: crew pushes the branch itself, and a refused push is crew's to retry.

## Pin behaviour first

When your fix changes existing code, and the existing tests don't already cover what it touches, your first commit adds tests that pass on the code as it is. They cover what must stay the same, and the behaviour you'll change, whose assertions later commits update so the diff shows what changed. Run them and see them pass before you commit. Name that commit in `summary`, with what it pins.

Otherwise, skip the pin and say why in `summary`, naming the tests when they already cover it.

## Prove the defect

A check that fails because of the code shows a defect, so prove it before you fix it. Commit a test that reproduces the defect and fails on the code as it is, before the fix commit: run it and keep the failing output. The fix commit then makes it pass. Name both commits in `summary`. When a test on the branch fails on the defect already, that test is the proof: name it instead.

The failing test takes the place of pinning the defective behaviour. If you also pin behaviour that must stay the same, those passing tests may come first.

{{TEST_RULES}}

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit everything and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it tells you why, and you return again.

`result`, once each failed criterion's check holds. crew then has every criterion's check run again.

- `head`: the branch's head as you return, as its full SHA, from `git rev-parse HEAD` after your last commit. Give it even when you committed nothing, or when an earlier call made the fix's commits. crew refuses any other commit. It compares the branch's own work there with what the failed checks ran on, and that alone decides whether the fix changed code. When it did, the fix is owed an automated review, which runs once every check holds, if the task's settings leave room for one.
- `summary`: what was wrong and what you did about it, in a few lines. When the branch's own work is still what the failed checks ran on, it has to say what you did instead of changing the code: which service you restarted, say. That's so when you made no commit, and also when your commits were empty or only merged the base. crew refuses an empty `summary` then. When the work changed, crew takes an empty one (`""`), but still say what you changed, and name the commits that pin behaviour and prove the defect. crew keeps it on record, and decides nothing else from it. For each run of a review agent of the project's own, add a line under the agent's name as AGENTS.md gives it: `<agent name>: <raised> raised, <taken> taken. <what you didn't take, and why>`.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer, and you carry on with the fix. Return one for:

- an objective or a gate that doesn't survive contact with the code: a criterion no fix can make hold, say;
- a change the fix needs that would cross a bound (your profile's "Stay in scope");
- ambiguous acceptance criteria;
- tests or checks that were already failing on the base branch;
- a check you can't run, once you've tried the ways the project's AGENTS.md, docs and memory give: say what you tried and what stopped each;
- anything irreversible.

Don't return one for a design choice: those are yours, within the project's rules. Record the ones a reviewer would ask about with `crew decide {{TASK}} worker "…"`.

# The checks that failed

Each is a criterion, by its number in `## Acceptance criteria`, with the commit its check ran on and what that showed.

{{FAILED_CHECKS}}
