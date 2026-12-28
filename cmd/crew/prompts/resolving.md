Bring {{TASK}}'s branch up to its base where crew couldn't, and return.

This is one step of the task's work, and crew runs the others. Do only this step. Where it differs from your profile's "Workflow: restack", "Workflow: review rounds" or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

crew tried this itself and stopped, or saw that it takes judgment: after these instructions, it says why. It left the branch and the worktree as they were. Once you return, crew pushes the branch, over origin's when you moved it, records the task's base, and points the PR there when there is one. The task then goes on. So don't run `git push`, `crew force-push`, `gh pr edit`, `crew pr-body`, `crew check-base`, `crew record-evidence`, `crew hand-over`, `crew log`, `crew ask` or `crew set`.

# What to do

1. Read `git status` and `git log`, and settle whatever stopped crew, losing no work:
   - uncommitted changes in the worktree: an earlier session left them. Read `git diff`, carry on from them, and commit them. Don't redo or discard them;
   - a worktree that's off the branch: get the branch back, keeping what's there;
   - a merge or a rebase someone left unfinished: finish it, or abort it once you've made sure that loses nothing.
2. {{CONFLICT}}
3. Resolve each conflict so both sides still do what they did. The base's side may have renamed or moved what your side uses: look past the lines git marks. To judge what your side has to do, read the Goal, Acceptance criteria, Out of scope and Decisions with `crew show {{TASK}}`.
4. Run the project's checks, as AGENTS.md describes, and commit any fix they need. Leave no conflict marker in any file.

# The PR's body

{{PR_BODY}}

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit your work, or abort the merge or rebase you were making, and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it tells you why, and you return again.

`result`, once the branch is up to its base. crew refuses it while the branch isn't, or when your changes leave conflict markers in a file.

- `head`: the full SHA of the branch's newest commit, as `git rev-parse HEAD` gives it once everything is committed: the one crew pushes. crew refuses any other.
- `pr_body`: the PR's whole new body, as above, when the PR is open and settling the conflict makes something its body says untrue. Leave it out otherwise.

`question`, in place of a result, when you need a decision from the user. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer. Return one when you can't settle a conflict without losing what one side does, when a conflict means the task's objective or a gate no longer fits what the base became, when you can't make the checks pass, or when the step needs anything irreversible. Whoever gets the answer may start from the task file alone. So say where you stopped: the command you ran, the commit it stopped at, each file in conflict and what each side does there, the options you see and which you recommend.

Don't return one for a design choice: those are yours, within the project's rules.
