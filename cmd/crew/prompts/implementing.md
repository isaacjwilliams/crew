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

## Write tests to the narrowest-layer rule

Your acceptance criteria say what to prove, not which tests to keep: these rules and your reviewers decide that, though a criterion that does name a test still binds you. Where the project's own testing guide or AGENTS.md says more or says otherwise, it wins. Otherwise:

- Test behaviour, not the absence of arbitrary behaviour.
- Inspect the existing coverage before you add an example.
- Give each example one primary behaviour owner and one clear reason to fail, and put it in the narrowest layer that exercises the component responsible for the behaviour. A focused test may still use real supporting objects: unrelated implementation details just shouldn't decide its result.
- Cover branches and edge cases in focused tests. Use integration tests where the collaboration between components is the behaviour, and keep a few to prove the important seams.
- A test at a higher layer checks only what its own component adds, so don't repeat the same matrix of cases at the unit, request and whole-system layers. A test of an endpoint checks what the handler does with an authorization answer, such as refusing the request when the answer is no, not the rules that decide the answer. What an integration test adds is the collaboration. Test a component's rules in its own tests: before you remove a higher layer's test of them, make sure those tests cover them.
- Don't test a framework's or library's own behaviour.
- Test inherited behaviour at the class that owns it, and shared (mixed-in) behaviour once, through one representative class that uses it.
- A regression test runs the production path through the component or seam that caused it, never a stub of the behaviour under regression. It asserts the changed output, state or side effect rather than only running the code, and it would fail without the change.
- Where to stub: when swapping one implementation for another should leave the consumer unchanged, stub the interface and test the consumer against each meaningful response. Test an implementation directly when it derives its answer, branches, transforms, enforces an invariant or has side effects. When it only returns a literal, don't test one arbitrary implementation or repeat the assertion for each. When the wiring is a real risk, add one integration test for that seam, not one for every combination of consumer and implementation.
- Double stable public interfaces, never private methods. Assert the subject's output, state change or side effect, not its internal call sequence; expect a message to be sent only where sending it is the behaviour.
- Don't assert incidental exact copy, layout geometry, CSS values or visual design, unless they're a stable behavioural contract.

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
- `purpose`: what the change is for, in one sentence. Never empty. crew gives it to the observer, who reads the branch next and hasn't seen your reasoning. So say what the change gives whoever uses it, and leave out how you built it and why.
- `summary`: what you changed and how, in a few lines, for whoever reads the branch next. crew records it and decides nothing from it. For each run of a review agent of the project's own, add a line under the agent's name as AGENTS.md gives it: `<agent name>: <raised> raised, <taken> taken. <what you didn't take, and why>`.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer. Return one for:

- an objective or a gate that doesn't survive contact with the code;
- a change the objective needs that would cross a bound (your profile's "Stay in scope");
- ambiguous acceptance criteria;
- tests or checks that were already failing on the base branch;
- a check a gate asks for that you can't run, once you've tried the ways the project's AGENTS.md, docs and memory give: say what you tried and what stopped each;
- anything irreversible.

Don't return one for a design choice: those are yours, within the project's rules. Record the ones a reviewer would ask about with `crew decide {{TASK}} worker "…"`.
