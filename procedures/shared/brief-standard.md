# The brief standard

A worker starts with no memory of the conversation that led to its task. It gets the task file, the repo, and AGENTS.md. So a brief says what done looks like, and gives the facts a capable engineer new to the work would otherwise dig for. It never says how to get there: that's the worker's, held to the project's rules.

- **Goal**: the user's own words, quoted, then the objective in a sentence or two, with why it matters. The quote stays even when the restatement seems clearer: it's how the user, the workers and any reviewer can see if the two drift apart.
- **Context**: facts, not instructions. Where the relevant code lives now and how neighbouring code does the same job, named as they appear in the code; traps (a value counted twice, a cache that hides a change); decisions the user made, with why when it isn't obvious; what a parent task provides; links. "Filters live in `FilterPanel`'s local state and never reach `SearchQuery`" is a fact; "add a `filters` field to `SearchQuery`" is a design.
- **Acceptance criteria**: the gates, one `- ` item each. `crew ready` refuses criteria in any other form.
- **Size**: `About <n> lines: <areas>`, the lines the PR will add plus remove, tests and docs included. `crew ready` refuses a build without one. A task is too big when it's past `MAX_PR_LINES` (`crew config MAX_PR_LINES --project <p>`; 0 sets no limit), or when it holds two concerns that would be reviewed for different things: it's split before it's dispatched. Small PRs get better reviews, and crew checks the branch against the same limit before it opens the PR.
- **Out of scope**: tempting adjacent cleanups, and anything the user rules out (a migration, a new dependency). Follow-ups stay out of the diff; the worker writes down those worth keeping as proposals.
- **Nothing about how**: no structure, plan steps, names for new code, or conventions the project's rules already state. When you catch yourself writing one, ask what it's for, and write that as a gate or a fact. `crew ready` refuses a build's brief with anything under Structure, Plan or Constraints and conventions, the sections briefs once held the design in, and `crew dispatch` refuses a task readied before then. A spike is the exception: its Plan says what to try.

## The objective

One outcome that a single task can reach from the code as it is, stated so that anyone can tell whether it's been reached: "a saved search reopens with the filters it was saved with", not "improve saved searches". It's the user's problem as their words state it, not a narrower, wider or different one.

## The gates

A gate is a checkable statement that shows the objective is met, with how to check it. crew has evidence gathered for each one before it hands the PR over. State each as the rule it checks ("the menu link is highlighted on every admin page except the setup page"), not as an expression.

- **A gate measures the objective, never a way to reach it.** For the objective "the search page's p95 response time falls from 100ms to under 50ms", the gate is "p95 is under 50ms on <the stated benchmark>", not "search results are cached".
  - A gate, or any clause of one, that only one design could pass prescribes that design: one that says where code lives, which unit does the work or what it's called. So does one that rules a way out, however risky that way looks. Write instead what the design was for: "not in a background job" becomes "the page shows the new total as soon as the form is saved". A way the user rules out goes under Out of scope.
  - A gate that names the mechanism behind an outcome prescribes a design too, even when it only explains the user's own words: what a person gets is the outcome, and how the code delivers it is design.
- **A gate checks what the objective says.** One that checks something else (that no other dependency moves, say) means one of them is wrong: it goes in the objective if the user asked for it, or the gate is dropped.
- **Its check says how to see that it holds**: a command's output, a measured number, a quoted record, a page to look at, a comparison with a known answer. It never asks for a new test: no kind of test, no number of them, none that must stay in the suite. It may name existing tests that must keep passing, to measure what stays as it was. Which tests the change keeps is the worker's to decide, from the project's testing rules and its reviewers.
- **It's hard to pass with a wrong result.** The answer to a cheap wrong way through is a sharper measure (the right numbers, a known answer to check against, every case the user cares about, what must stay as it was), never a gate on the method.
- **Its tolerance** (how close, how fast, how far off an input may be) comes from the need the user stated, not from what would be nicest.
- **It's a check on the outcome, not a step of the work.** What the project's rules already ask of every change, such as docs kept current or the test suite passing, needs no gate of its own; a gate that lists files to edit is a step.
- **The worker can run its check** from its worktree, with what the project documents. A gate only the user can check, such as a live smoke test or a look at production, is a user check, which the user has to agree to: `crew user-check <task> <n> "<why only the user can check it>"` records it, `crew show` marks it `User check, recorded …`, and its evidence is what to try. crew refuses to hand over with evidence recorded as not run for any other gate. Rewording a gate's first line drops its user check, so it's recorded again after.

## An objective about how code is organised

Its shape is the outcome, so its gates measure that shape. Hold it to simple design, XP's standard (the tests pass, the code reveals its intention, no duplication, fewest elements, in that order), and to the rule for splits: split a unit that does two jobs; a split is wrong when its pieces need, to work, state that more than one of them owns, an answer worked out in more than one of them, a protocol between them (a hold and release, a rule about which starts first, an event that passes on another piece's news), or links that run both ways. Pieces that need any of these are one job: keep them together and simplify inside the unit.

- The objective names the outcome a teammate gets ("a teammate changing X reads one place", where one place may be an existing unit) and never asks for a split.
- The gates measure how every unit the change leaves, new ones included, depends on the others: one owner for each piece of shared state, no answer worked out twice, no protocol, every link listed with its direction and none both ways, and, for a split that would need any of these left together, evidence saying so. A gate that only asks for a table of where each method went passes a split whose pieces need each other.
- Context may say what a unit does today, as facts. It doesn't divide the unit into jobs: that is the worker's to settle, by the rule above.

## A brief that follows an earlier attempt

What an earlier try or a bigger task's branch built, and the approaches its reviews set aside, are design calls. A brief may give one only as a fact in Context. It goes in the objective, a gate or Out of scope only if the user's own words decided it. When you can't tell whose a call was, it isn't theirs.
