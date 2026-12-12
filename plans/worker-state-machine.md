# The worker state machine

A design for Isaac to read before any of it is built. It becomes a goal that waits on goal 002 (moving crew's text-read facts onto records), and the drafts parked on it (082, 079, 080, 081, 083, 076, 075, 220, 227) are settled by it in [Parked drafts](#parked-drafts).

> "I wonder if we need a 'real boy' state machine that orchestrates worker calls. Those calls can be on the same session, but they are calls nonetheless -- crew defines the state machine, and when a step executes, it executes with an agent." (Isaac, 2026-12-01)
>
> "I want a state machine, in Go, type-checked and tested, that executes its steps on agents." (Isaac, 2026-12-02)

## In short

- **crew holds each task's step.** A step is a Go type, and a move is a method on the step it leaves that returns the step it enters. A move that isn't written doesn't compile.
- **A step that needs judgment is a call.** crew starts it with the step's prompt and a JSON schema for its result, in the worker's session or in a fresh one, and waits for it to end. What the call returns, and what crew then checks for itself, picks the next move.
- **A step judges or changes code, never both.** A judging step's return alone decides the move: nothing wrong moves on, something wrong moves to the step that fixes it ([the rule](#the-rule-a-step-judges-or-changes-code)).
- **A step with no judgment is crew's own code:** checking and moving the base, the size check, opening the PR and keeping its evidence current, the review summary, reactions, replies, rerunning CI, the hand-over, marking the PR ready.
- **crew records what a step returns.** The evidence, a security review, an automated review with its findings' outcomes, and the user's decisions on findings come back in the step's result, and crew writes goal 002's records from it, in the same commit as the move. The worker runs no command to record them ([why](#results-that-crew-records)).
- **crew makes every move.** No hook drives or observes a step, and no step waits on the worker running a crew command to say it's done.
- **Three new record kinds** say where a task is: `stepped` (it entered a step), `called` (a call is about to start) and `call_ended` (it ended, and how). The status a person sees is worked out from the step.
- **One interface stands between crew and Claude Code.** The driver and `crew attach` see only package `agent`. Claude Code is its one implementation, so another CLI or SDK could take its place, and `crew doctor` checks on Haiku that the installed Claude Code still keeps the interface's promises.
- **You can watch and steer a running call.** `crew attach` shows the call live. `crew stop` interrupts it as Ctrl-C does, then ends it and everything it started; `crew release` resumes its session in a new call. A note from `crew followup` goes to the driver, never around it: into the running call, or at the top of the next.

One release cuts over from today's prompt-driven workflow to the machine, with a planned upgrade (see [the migration plan](#migration-plan)).

## What's decided, and what's a sketch

Some of this doc binds whoever builds the goal's items, and the rest shows one way to build it. Where the code shows a sketch is wrong, the builder changes it and gives the reason in the item's PR. "The plan said so" is no reason to keep a detail.

**Decided.** An item changes these only with Isaac's say:

- **The core.** crew makes every move. Steps are types, so a move that isn't allowed doesn't compile. No hook drives or observes a step. crew does the steps that need no judgment itself.
- **Isaac's decisions of 2026-12-02:**
  - Calls run `claude -p`, behind one agent interface that another CLI or SDK could implement, and `crew doctor` checks its contract.
  - crew may run a process of its own, `crew drive`, while a task has a move to make, relaxing ARCHITECTURE.md's principle 10.
  - A call's processes end as a group, in a systemd scope on Linux.
  - There's one stop, and a release. Notes go through `crew followup`, and `crew attach` is crew's own view.
  - Schemas come from invopop/jsonschema.
  - crew records what a step returns.
  - One release cuts over, with a planned upgrade.
- **Isaac's decisions of 2026-12-12** ([the rule](#the-rule-a-step-judges-or-changes-code) says what each makes of the steps):
  - **One rule for steps.** "One rule for steps: a step either judges or changes code, never both. A judging step's return decides the move, deterministically: nothing wrong moves on; something wrong moves to the step that fixes it." "The rule as you stated it is right, and the benefit is great. 30k tokens is worth that." The same rule holds for the observer's step and the security review's: a judging call whose findings crew records before any fix, then a fixing step in the worker's session. The exhale stays whole, a step that changes code.
  - **`Reviewing` only runs the reviewers**, which crew starts as side calls as it does the observer, and returns the review's findings, which crew records before any code changes. A new `AddressingReview`, in the worker's session, checks each finding against the code and fixes or settles it: the pr-review skill's steps 5 to 7 move to it, so the reviewers' rounds are reviewer against reviewer, and the author's verdict goes with each outcome. One consequence Isaac hasn't seen, which the goal lead asked for: with the author out of the rounds, a light *matcher* side call inside `Reviewing` does step 5's matching and step 6's "what's open" ([A review pass](#a-review-pass)). `AddressingReview` keeps the rest of steps 5 to 7: checking each finding against the code, the verdict and the agreed severity.
  - **`GatheringEvidence` only gathers.** "GatheringEvidence should be held to gathering evidence only (as the name suggests)": its return says, for each criterion, whether its check held. All held moves on as before; any failed moves to a new `FixingEvidence`, which fixes the code. `GatheringEvidence` never commits.
  - **Only two fixes go to `Reviewing` on their own:** "Only a gate fix or a review finding should automatically go to Reviewing", and only while the pass has review budget (`AUTO_REVIEWS`). "Some fixes, e.g. a comment fix in response to a user comment, don't need it": `FixingCI` and `Answering` go on to the hand-over, and the user asks for a review when they want one.
  - **With the budget spent, `Reviewing` is skipped** and the PR tells the user which fixes no automated review read. A review beyond the limit is the user's to authorize: "it's expensive". This replaces the pass question: a pass that runs out of budget while still fixing hands over, and the PR carries the worker's diagnosis of why review didn't settle ("I always ask the lead 'Why didn't review settle?' That question should be answered before I get to the PR, and probably by the worker."). The user decides on the PR.
- **The invariants:**
  - A task has one call at a time.
  - A move is one commit.
  - A call is on record (`called`) before its process starts.
  - When a call or crew stops partway, nothing is sent twice and nothing is lost.
  - Every action on GitHub is safe to repeat.
- **The records** `stepped`, `called` and `call_ended`, and what each answers ([Where a task is](#where-a-task-is)).
- **The migration plan**, with its one migration, M1.

**A sketch.** The builder of each item may change these:

- the Go code's exact types, fields and JSON tags, and how the types encode the rules (`once` and `withPR`, `BaseChecked`, the generic helpers);
- the driver's mechanics: the socket, paths, timeouts, the lock file's contents and the reply format;
- the `claude -p` flag lines and environment variables, which rest on the live checks;
- the Mac's ways of finding a call's processes;
- `crew attach`'s UI and keys;
- the test sketches and helpers;
- the retry counts, and the rule for counting refused hand-overs;
- the jsonschema reflector's options;
- the step list itself: an item may merge or split steps when it writes their prompts, with the reason. The rule below is decided, so a split or a merge keeps it.

## The rule: a step judges or changes code

**A step that makes an agent call either judges code or changes it, never both.** A judging step's return alone picks the move: a return with nothing wrong moves on, and starts no fixing call; only one that names something wrong goes to the step that fixes it. Where "moving on" leads may also rest on recorded facts (whether a PR is open, whether the pass has review budget), never on a second look at the code. A fixing step is given what is wrong and ends in a return that says what it did about it. It may find the input mistaken, such as a finding that isn't one or a comment asking for nothing, and settle it with no code change. The input to a fixing step is somebody else's judgment: crew's check, a reviewer's finding, red CI or a user's comment.

The rule is about agent calls. crew's own steps (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver`) merge, rebase and check without judgment, and the waits (`WithUser`, `SizeQuestion`, `Blocked`, `Stopped`, `SplitChosen`) neither judge nor change code.

| Step | Judges, or changes code | Nothing wrong | Something wrong | What decides |
|---|---|---|---|---|
| `Implementing` | changes code | | | |
| `Exhaling` | changes code, with its own small judgment about its own edits (Isaac, 2026-12-12) | | | |
| `Observing` | judges (side) | `SecurityReviewing` | `AddressingObserver` | the return's findings: none, or some |
| `AddressingObserver` | changes code | | | |
| `SecurityReviewing` | judges (side), high risk only | `GatheringEvidence` | `AddressingSecurity` | the return's findings: none, or some |
| `AddressingSecurity` | changes code | | | |
| `GatheringEvidence` | judges: runs each criterion's check, never commits | `OpeningPR`, or `HandingOver` when a PR is open or `pr_mode` is none | `FixingEvidence` | each criterion's `Held`: all, or any `false`. Where "nothing wrong" leads rests on `pr` |
| `FixingEvidence` | changes code | | | |
| `Reviewing` | judges (the reviewers, as side calls) | `HandingOver`, the pass ending clean | `AddressingReview` | the return's findings: none, or some. With no findings and the Claude reviewer not reporting, `HandingOver` as the pass's third ending |
| `AddressingReview` | changes code, or settles a finding without a change | | | |
| `FixingCI` | changes code. Red CI is its input, and like any fixing step it may find the input mistaken (a flaky job the branch didn't cause) and settle it with a rerun and no change | | | |
| `Answering` | changes code, or settles a comment without a change | | | |
| `Resolving`, `ResolvingRestack` | changes code | | | |
| `ProposingSplit` | changes no code, and judges nothing: it returns a plan, and its one move goes to `SizeQuestion` | | | |
| `OpeningPR` | writes the PR's text; changes no code | | | |
| `Trying` | changes code, thrown away; its conclusion is a report, not a judgment of the branch | | | |

A fixing step's return never picks a branch on the quality of the code. Its moves, where it has more than one, rest on recorded facts (the pass's budget, whether one is open) or on what the input asked for. [The moves](#the-moves) lists where.

### A review pass

The tasks that build the review read these passages (each name is a bold paragraph lead-in below). 345-driver-review-pass reads this section and "A pass ends three ways". 366-driver-run-reviewers reads "Who writes the briefing, and how Codex runs" and "Who matches the findings and decides what's open". 340-driver-review-return reads the same two. 363-driver-addressing-review reads "A pass ends three ways" and "Whether the fixing steps check their base". 364-driver-fixing-evidence reads "The bound on a check that keeps failing" and "Whether the fixing steps check their base". 264-driver-first-run-to-pr reads "Where the PR tells the user", "How a split asked for on the PR runs" and "The bound on a check that keeps failing".

**When a pass is open.** A pass starts only at the first run (`OpeningPR.Opened`), on the user's request (`WithUser.ReviewAsked`, from `crew review` or a PR comment asking), or when the hand-over finds no automated review recorded at all (`HandingOver.RefusedNoReview`, only while `AUTO_REVIEWS` is above 0). It stays open until one of its endings. Crew reads whether one is open from the `stepped` records: the newest move that starts a pass or ends one is a start. No new record kind. So after a pass ends, a fix for a failed gate finds no pass open. Whether it then gets a review, when the pass ended with budget unspent, is open ([Open choices](#open-choices)): read as the plan has it, the fix is only named on the PR.

**A pass ends three ways.** Each ending is a move into `HandingOver`; crew posts the pass's summary in it when `REVIEW_SUMMARY` is yes, and logs the pass as the Log line says today.

1. **Clean.** The Claude reviewer reported and nothing was fixed at must fix or should fix: `Reviewing.Clean` when there were no findings, `AddressingReview.Clean` when there were and none needed a fix. crew works this out from the findings' and outcomes' records (`AutomatedReview.Clean()`).
2. **Out of budget while still fixing.** `AddressingReview.OutOfBudget`, after a review the pass had none left to follow, where a finding at must fix or should fix was fixed. The call that ended the pass wrote its diagnosis, as the next passage says. The PR names the fixes no review read.
3. **The Claude reviewer failed, and nothing was fixed.** `Reviewing.Incomplete` when the reviewer failed after its one rerun and there were no findings, or `AddressingReview.Incomplete` when there were findings (Codex's, say) and none was fixed at must fix or should fix. A review that Claude didn't report is never clean, so another review would run the same reviewer on the same head: both moves go to the hand-over whatever budget is left. The PR says no complete review read the branch. There's no diagnosis: nothing was fixed.

A pass that isn't clean, with budget left, goes on: `AddressingReview.ReviewAgain` to `Reviewing` with the next number. That's one of two moves into `Reviewing` within a pass, the other being `FixingEvidence.FixedInPass` when a pass is open with budget left.

**The diagnosis.** It's written by the `AddressingReview` call that follows the pass's last review: crew's prompt tells it "review N of N, the last this pass may run", and its return has a `Diagnosis` that crew requires when a must or should fix was fixed. It has the findings of every review of the pass in its context. It says what the findings have in common, whether a line of the brief or the design steered into it, and a way out. crew passes it on in the PR without deciding from it, and keeps it in the call's `Result`.

**Where the PR tells the user.** crew writes what no review read from its records: the commits that `FixingEvidence` and `AddressingReview` made after the head the pass's last review read, the findings they addressed, and the diagnosis. crew knows them from the `stepped` records, which carry the head each move was made at (`Stepped.Head`): the commits between a fixing step's head and the next move's head are that step's. (The fixes of `FixingCI` and `Answering` aren't listed, since the user asked for them.) A rebase or a `Resolving` between the review and the first hand-over rewrites the reviewed head, so the list can't be a range from it: the recorded heads then name commits that no longer exist, and no mapping to their rewrites is kept (a resolution may change the patch). When the reviewed head isn't an ancestor any more, crew says "rebased since the last review" and lists the findings those steps addressed, from the outcome records, with the commits' subjects from the records, and no SHAs. That's the conservative form: the user reads what was fixed, and the rewritten commits are in the PR's own list. By setting (`PR_CONVENTIONS`, `REVIEW_SUMMARY`):

| `PR_CONVENTIONS` | `REVIEW_SUMMARY` | Where |
|---|---|---|
| `crew` | yes or no | a "No automated review read" section in the PR body, written at each hand-over from the records with the Evidence list. It works either way, since crew writes the whole body |
| `repo` | yes | the pass's summary comment: its ending lists the commits and carries the diagnosis. Each later hand-over edits that comment when the list has changed (a second post in the same pass edits the first, as `crew review-summary` does today), so a fix after the pass ends is on it too |
| `repo` | no | **open, for Isaac.** The body is the repo's own, byte for byte, and the project wants no summary comment: no place on the PR is both. I'd tell the user in the hand-over's notice (`crew status`, and the lead's report) and leave the PR alone |

**Who writes the briefing, and how Codex runs.** crew writes the reviewers' briefing, as it does the observer's: a template with the scope line, the rubric and the stated intent the skill's step 3 names, verbatim and no more: the user's quoted request, the user's recorded decisions, the user's review comments, the PR's title and body and the commits' messages. The brief's objective, gates and Context stay out, so a reviewer doesn't inherit the lead's framing. Later reviews also get the earlier-reviews file the skill describes, read after the reviewer's own findings. **crew picks the review's range by the rule in the `pr-review` skill's step 2** (from the last reviewed head when it is an ancestor of the branch and the fork point is the same, otherwise from the fork point). It's deterministic, so no call makes it. `Reviewing` has no worker. The Claude reviewer is a side call (role `reviewer`). Codex, when it's turned on, runs as crew's own process in the worktree, through `crew codex`'s code, not through the agent interface, as the skill runs it today. Both read the branch cold. A reviewer that fails to report is run again once inside the step.

**Who matches the findings and decides what's open.** When both reviewers report, a side call on the light model, the *matcher*, reads the two reports and does the skill's step 5 matching and step 6's "what's open": it joins findings worded differently that are one defect, and lists which items are still open to which reviewer. Matching is judgment, so a call does it. crew starts the rebuttal rounds from its list, as more reviewer side calls, each reviewer given the other's findings and nothing from the author, up to `AUTO_REVIEW_REBUTTALS`, and the matcher runs again after each round. The rounds are reviewer against reviewer: the author is out of them. `Reviewing`'s return is the findings with the severities the two agreed: crew builds it, from the reviewers' reports and the matcher's last run, by the rules of the skill's step 7 (withdrawn when no reviewer holds a finding, split when one holds it and the other refutes it, otherwise the highest severity held), and marks a finding flipped by reading the earlier reviews' records. `PreExisting` is the reviewers' own tag: `AddressingReview` settles it against the fork point, as step 7 has it. No call owns it: the reviewers write reports, the matcher joins them, and crew applies the rules. `AddressingReview` then does the author's part (the skill's steps 5 and 7): it checks each finding against the code, settles a finding still split between the reviewers, gives each a verdict and the agreed severity, and acts.

**Whether the fixing steps check their base.** None of `FixingEvidence`, `AddressingReview` and `AddressingSecurity` is a `BaseChecked` step. Each follows a step that checked its base as it started, and works on the head that step read: a rebase inside it would move the head under the findings or the failed criteria it was given. The next `BaseChecked` step checks it (`Reviewing`, `GatheringEvidence`, `HandingOver` always), and a conflict found there goes to `Resolving` and back, as for any other.

**The bound on a check that keeps failing.** `GatheringEvidence` and `FixingEvidence` can send a task round and round. crew counts the `stepped` records into `FixingEvidence` since the last hand-over or answered question (three, a sketch). At the third it makes the move, then asks the lead before the call: `Asked(FixingEvidence{}, q)`, with the criteria that failed each time. The answer resumes the step with the answer in its prompt, and the count starts again. An `AddressingReview` loop is bounded by the pass's budget. `FixingEvidence` has two moves, `FixedInPass` to `Reviewing` when a pass is open with budget left, and `Fixed` to `GatheringEvidence` otherwise. Today's flow reaches the first only if `GatheringEvidence` is entered while a pass is open, which it never is: evidence is gathered before a pass starts and after it ends (`HandingOver.RefusedEvidence`). The move is written because Isaac's decision names it; whether to build it is open ([Open choices](#open-choices)).

**How a split asked for on the PR runs.** With the pass question gone, a split is the user's comment. It's an ordinary round: the comment goes to `Answering`, which has a `Split` in its return, a `SplitPlan` it proposes (the same plan `ProposingSplit` returns), and crew posts it as the reply. The user's next comment, "split as proposed", is another round, and its return says `SplitChosen`; crew then moves `Answering.SplitChosen` to `SplitChosen`, which asks the lead to open the pieces and abandon this task, as for the size check's. The pieces are proposed from the branch and its reviews, as `implementer.md`'s "Workflow: split proposal" says. No step is added, and the user's other answers ("review it anyway", "take it as it is") are a `crew review` and a comment that says nothing needs doing.

## The call

### How a call runs

A call is one `claude -p` run, started by crew through [the agent connection](#the-agent-connection) and run to its end. This is what its Claude Code implementation runs, in a sketch that rests on the live checks; nothing outside that implementation sees these flags. Item 2's spike (Claude Code 2.1.333, 2026-12-03) ran them with a scratch `--agent` and `--settings`, and all it tried held. It didn't try `--autocompact`, `--add-dir`, `--effort`, crew's real profile and settings, or `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS`:

```
claude -p --input-format stream-json --output-format stream-json --verbose \
  --replay-user-messages --forward-subagent-text \
  --json-schema '<the result type's schema>' \
  --session-id <uuid crew chose>           # a fresh session, or
  --resume <the worker's session>          # the worker's own session
  --agent implementer --permission-mode auto --autocompact <window> \
  --settings '<worker settings>' --add-dir <home> --mcp-config <file> \
  [--model <m>] [--effort <e>]
```

- **The prompt** carries the step's procedure, so the implementer's profile keeps only what applies to every step (item 20 of the review plan, `plans/review-findings.md`). It names the task file and what the step must return. It's the first message written to the call's stdin, as a stream-json user message (`{"type":"user","message":{"role":"user","content":"…"}}`), not an argument. No `initialize` control request is needed before it (L12).
- **Input and output.** The call prints each event on stdout as it happens, one JSON line each: the worker's messages and tool calls, its subagents' (`--forward-subagent-text`, tagged with the `parent_tool_use_id` of the Agent call that started them), each message crew sent, echoed (`--replay-user-messages`), `command_lifecycle` events for each message sent with a `uuid`, tasks as they start and end (`task_started`, `task_notification`, `background_tasks_changed`), and a `result` line at the end of each turn. stdout goes straight to the run file, `runs/<task>/<call>.jsonl`, so the call writes it whether or not its driver is alive. The run file is in Claude Code's format, and only the implementation's `Read` decodes it, into crew's events. stdin is a pipe the driver holds, to send notes and the interrupt (see [Watching and steering a call](#watching-and-steering-a-call)). For `Read` (L12, L15):
  - A subagent's closing words aren't a text block: they're the `message` input of its `SubagentHandback` tool call, which `Read` turns into the subagent's `Said`. Thinking blocks come through empty.
  - `Call.Send` sets each message's `uuid`, so it knows the ID in advance, and Claude Code then gives `command_lifecycle` `queued`, `started` and `completed` events for it. `Taken` comes at `started`. The echo is no sign of its own: it's printed about when the message is taken in, and its `timestamp` is when the message was written.
  - `Read` holds a `TurnEnded` back while a message has `started` and not yet reached `completed`, so the driver never closes stdin on one still being answered.
  - Foreground commands give a `task_started` too. Only `background_tasks_changed` lists the background work.
  - `rate_limit_event`, `system/thinking_tokens`, `keep_alive`, `tool_progress`, `system/task_progress` and `system/task_updated` lines can be skipped.
- **The schema** is generated from the step's result type (`Return[R]`, below) with [invopop/jsonschema](https://github.com/invopop/jsonschema) (Isaac, 2026-12-02), so the prompt, the schema and the Go code can't disagree. In this sketch it writes every type out in place rather than by reference, so the agent needn't follow `$ref`s. It also drops the reflected `$schema`: Claude Code refuses a draft 2020-12 or 2019-09 one, and accepts a schema with none, or draft-07 (L2):

  ```go
  // Schema is the JSON Schema a step's call is held to: its Return[R], with
  // every type written out in place, so the agent needn't follow references.
  func Schema[R any]() []byte {
  	r := jsonschema.Reflector{DoNotReference: true, ExpandedStruct: true}
  	s := r.Reflect(new(Return[R]))
  	s.Version = "" // Claude Code refuses a draft 2020-12 $schema
  	b, err := json.Marshal(s)
  	if err != nil {
  		panic(err) // the result types are crew's own, and all marshal
  	}
  	return b
  }
  ```

  `Schema[Exhaled]()` gives, in the scratch module below: `{"properties":{"result":{"properties":{"raised":{"type":"integer"},"taken":{"type":"integer"},"kept":{"type":"string"}},"additionalProperties":false,"type":"object","required":["raised","taken","kept"]},"question":{"type":"string"}},"additionalProperties":false,"type":"object"}`. That exactly one of `result` and `question` is set stays crew's check, at decode.
- **The session.** crew chooses a fresh session's ID before it starts (`--session-id`; an ID already in use is refused before any model call, L4), so the `called` record names the session before there is one (review-plan item 13's "a session is on record before it starts"). Whether a worker call resumes the task's worker session or starts it afresh is one function, `sessionFor`, over the `called` and `call_ended` records: afresh when there's none yet, it can't be resumed, the last call ran on another host, the model, effort or fingerprint (`Agent.Fingerprint`) changed, or it's cold (`Agent.Cold`, which for Claude Code is today's `coldResume` rule). A side session (the observer, the security review, the reviewers and the matcher, a restack's conflict) is always fresh, and no later call resumes it.
- **The end of a call.** The driver closes the call's stdin (`Call.CloseInput`) once it has a return (a `TurnEnded`), every message it sent has been taken in (`Taken`), and no background task is running (the newest `background_tasks_changed`, L15). It checks again at each later event, since no further result may come. A closed stdin tells a `-p` run that no more input comes: it exits once the background work it started is done ([headless.md, "Background tasks at exit"](https://code.claude.com/docs/en/headless#background-tasks-at-exit)). The implementation sets `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS` to the step's deadline, so the run's 10-minute idle cap doesn't drop a background subagent's result.
- **The return** is the run file's last `result` line that isn't empty. Claude Code ends each turn with one, holding `structured_output` (the result, held to the schema), `session_id`, `is_error`, `subtype`, `num_turns`, `result_index`, `terminal_reason`, `usage`, `modelUsage` and `total_cost_usd` (L1, L12), which `Read` turns into an `agent.Return`. crew reads it from the run file, not a pipe, so it survives crew stopping first.
  - Background work can start another turn after a result (headless.md), so a later result replaces an earlier one.
  - Some `result` lines are empty: 0 turns, no `terminal_reason`, `structured_output: null` and no `result` text. They come after a background notification that needs no turn, and first in a resume after the group was ended. `Read` skips them, so one never replaces a real return. A hook that blocks a prompt answers with 0 turns too, but with its message in `result`; that one isn't skipped, and is a `Failed` with the message as its `Why`.
  - A turn with `terminal_reason: completed` and a null `structured_output` is `ErrNoResult`, whatever `is_error` says: for a schema the agent can't meet, Claude Code gives `subtype: success` and `is_error: false`, with the agent's reason in the line's `result` text (L2).
  - Usage comes from that same line: the token counts from `modelUsage`, summed over its models, and the dollars from `total_cost_usd`. Both include subagents, and both are the session's totals, not the call's: a resumed call starts from what Claude Code saved of the earlier calls' spend, and it saves that only when a process exits normally ([cost tracking](https://code.claude.com/docs/en/agent-sdk/cost-tracking), 2.1.277). So `Return.Usage` holds the session's totals, and the driver records the call's share in `call_ended`: those totals less what the session's earlier calls that exited normally recorded. `usage` is only the last turn's main thread (L1, L8); its `iterations[-1]` is the last request, whose input, cache write and cache read are `Usage.Context`.
    - A call cut short records no usage, so any of its spend that Claude Code saved falls to the next call. What a resume restores after `Group.End` isn't checked.
    - A result whose totals are all zero, as a crash's may be (the same page), says nothing. The driver keeps the totals of the `TurnEnded` before it, and with none the call records no usage.
- **The group.** Every process the call starts runs in the call's group, `crew-call-<task>-<call>`, so crew can end them all ([below](#ending-a-call-and-everything-it-started)).

### Ending a call and everything it started

A stop, a pause, a merge or an abandon ends a call and everything it started: its background commands, its subagents, its MCP servers, a dev server it left running. Each call runs in a group of its own, and ending the group ends them all. The group is one small type in package `cmd/crew/proc`, whose methods `group_linux.go` and `group_darwin.go` each define, as `services_linux.go` and `services_darwin.go` do for services, so callers never branch on the system. A Go interface type would have one implementation in each build, so it would add nothing.

```go
// A Group holds every process a call starts, so crew can end them all at once.
// group_linux.go and group_darwin.go each define its methods.
type Group struct {
	Name string // crew-call-<task>-<call>, from the called record
	Dir  string // the task's worktree
}

// Command is name run with args inside the group.
func (g Group) Command(name string, args ...string) *exec.Cmd

// Running lists the group's processes still running.
func (g Group) Running() ([]Process, error)

// End sends every process in the group TERM, then KILL to any still running
// after grace, and returns what still runs after that.
func (g Group) End(grace time.Duration) ([]Process, error)
```

**On Linux, a cgroup** (Isaac, 2026-12-02). `Command` runs `systemd-run --user --scope --unit <name> --collect --quiet -- <name> <args>`. systemd-run puts itself in a new scope unit and then becomes the command, so the driver's pipes and the pid are the call's own. A cgroup holds every process started in it, whatever that process does: one that calls `setsid`, double-forks or changes directory stays in. `Running` reads the scope's `cgroup.procs` (its path from `systemctl --user show -p ControlGroup`). `End` is `systemctl --user kill --signal SIGTERM`, then `SIGKILL` after the grace. A driver taking over from a dead one finds the group by its name, which the `called` record gives, so it needs no pid. The call also no longer leans on the tick service's `KillMode=process` to outlive the tick: its scope is a unit of its own. crew already needs the user's systemd for its timer. Checked on this machine (systemd 262, cgroup v2), with a shell in place of `claude`:

```
$ echo hello | systemd-run --user --scope --unit=crew-call-scratch-c1 --collect --quiet -- \
    sh -c 'read x; echo "got $x"; sleep 300 & setsid sh -c "cd /; sleep 301" & sleep 302' &
got hello
$ cat /sys/fs/cgroup$(systemctl --user show -p ControlGroup --value crew-call-scratch-c1.scope)/cgroup.procs
1237375   sh -c read x; …          # the pid the caller started: systemd-run became it
1237400   sleep 300                # in the background
1237401   sleep 301                # in a session of its own (setsid), working in /
1237402   sleep 302
$ systemctl --user stop crew-call-scratch-c1.scope
$ ps -eo pid,args | grep -E 'sleep 30[0-2]$' || echo "no sleep 300-302 left"
no sleep 300-302 left
```

Item 2's spike ran the same with a real `claude -p` (Claude Code 2.1.333, 2026-12-03), and the group held: the MCP server, the foreground and background Bash commands and a `setsid` command that had moved to `/` were all in the scope, SIGTERM alone ended them within 0.4 s, and the session then resumed in a new scope. Two things for the driver:

- `systemd-run --user` needs `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS`, so the driver mustn't scrub them from the call's environment.
- Run from inside `crew-tick.service`'s cgroup, `systemd-run --scope` still put the call in a unit of its own, so a driver that tick starts can do the same.

**On a Mac, three looks** (a sketch). A Mac has no cgroups, so `Command` starts the call in a process group of its own (`Setsid`) with `CREW_CALL=<name>` in its environment, and `Running` takes every process that any of three looks finds: it holds the marker (`ps -E`, which shows a process's environment as it started; children inherit it, so it survives `setsid` and a double fork, L16); it's in the process group; or it works in the worktree (`lsof`, as `stopProcessesIn` does today, L11). `End` sends TERM, then KILL, to what the looks find.

The marker is likely the look that matters. Claude Code starts every Bash command in a session and process group of its own (seen on Linux, 2.1.333), so a Mac's process group will very likely hold `claude` and its MCP servers but no Bash command. On Linux every process carried the marker; whether `ps -E` shows it on a Mac is still to check (L16). If it doesn't, a stop finds the Bash commands by their working directory (L11), which misses any that left the worktree, and says what it couldn't find. The marker is kept only for the Mac: on Linux the cgroup finds every process, so the `/proc` scan for the marker goes.

Neither finds work handed to a daemon: a `docker run` container, a `launchctl` job, a `systemd-run` unit the agent started itself. The reply to a stop lists what crew ended, and says it can't see work handed to a daemon.

Today's `proc.go`, `proc_linux.go` and `proc_darwin.go` (`stopProcessesIn`, for `pause --force` and `crew cleanup`) move into the same package, and the Mac's group uses their look at working directories.

### Who runs it

`crew tick` stays a one-shot run every 3 minutes, and only runs other crew commands. When a task has a move to make, tick starts `crew drive TASK` as a detached process of its own and goes on. Tick tells that from what `crew sync`, `crew feedback` and the records already hold, and makes no GitHub call of its own. The driver:

1. takes the task's driver lock (`flock` on a file per task outside the ledger, as `takeLock` does, so only one driver runs a task), and writes `drive <pid>` into the lock file. Like every crew lock it's close-on-exec (`lock.go`), so no process the driver starts holds it: a held lock means its driver is alive, and the file names it;
2. reads the task's step from its records, and asks the step what it needs: a check of crew's own, or a call;
3. listens on the task's control socket, `runs/<task>/drive.sock`, for the commands `crew attach`, `crew followup`, `crew stop` and `crew release` send (see [How commands reach the driver](#how-commands-reach-the-driver)), and writes a line to `runs/<task>/drive.log` for each thing it does. `runs/` is a new folder in the home, gitignored like `logs/`;
4. for a call: writes the `called` record and commits, then starts the call through `agent.Agent` in the call's group, with no terminal, in the task's worktree, its output to the run file and its input from the driver. It writes the prompt, then waits in one loop over the call's output, the socket and the ledger (every 30 seconds, for a pause, an abandon or a merge), so a command is acted on as it comes and never in the middle of a move;
5. reads the return, makes crew's checks, does the step's own work (post the replies, open the PR), then makes the move: `call_ended`, the records the step's work wrote and the next `stepped` record, in one commit (item 13's "a transition is one write");
6. carries on with the next step until the task waits on someone outside crew (the user, the lead, a parent task, CI) or the user stops it, then exits.

A driver runs only while its task has a move to make, so an idle crew runs no process for its workers: there's no worker daemon either. Goal leads keep `--bg`, and Claude Code's daemon with it (see [Rules the design changes](#rules-the-design-changes)). systemd's `KillMode=process` and launchd's `AbandonProcessGroup` already let a process a tick started outlive the tick (Assumptions, "systemd and launchd"), and on Linux a call runs in a scope of its own besides. If the driver dies, the next tick sees a `called` record with no `call_ended` and a free lock, and starts a driver that ends the call if it still runs, then picks up from the run file (see [Stops partway](#stops-partway)).

### Why `claude -p`, not `--bg`

`claude --bg` returns nothing to crew: today crew learns that a turn ended from `claude agents --json` and the transcript's `turn_duration` entry, and what the worker did from what it wrote with crew commands. Isaac wants the state tracking built in, and with `--bg` it can't be. `claude -p` returns when the call ends, with a result held to a schema, its usage and its cost. crew already runs `-p` for `crew observe`, the gardener and the review eval. Isaac chose `-p` for those benefits (2026-12-02).

### What `-p` costs the user

- **Agent view and `claude attach`.** A `-p` run isn't a background job: agent view doesn't list it (L6) and `claude attach` can't reach it. `crew attach` takes their place, below, and `crew status` shows each task's step and the call running, from the records.
- **Typing into the call.** A call has no terminal to type in. You send it a note through crew. Isaac doesn't expect to work in a worker's session himself, so crew offers no take-over (2026-12-02); `claude --resume` in the worktree still opens a session crew isn't running.
- **SendMessage.** A lead can't reach a `-p` call with SendMessage, and no longer needs to: a note goes through `crew followup`, so crew sees every note (Isaac, 2026-12-02).

The live checks named L1 to L17 are listed in [Claude Code behaviour it relies on](#claude-code-behaviour-it-relies-on).

### Watching and steering a call

Isaac asked (2026-12-02) to stop a worker the way Ctrl-C does in Claude Code, leaving its context intact, with its background work ended too, and for an attach that watches the call and sends commands to the driver. So `crew attach TASK` becomes crew's own view rather than a hand-off to Claude Code, and `crew followup`, `crew stop` and `crew release` send the same commands from any terminal.

**Watching.** The view and its keys below are a sketch. `crew attach TASK` opens a live view, built like `crew status`'s (bubbletea). It follows the call's run file as the call writes it, through `Agent.Read`: the worker's text, each tool call on a line (`Bash  go test ./...`), its result cut to a few lines, and each subagent's messages indented under the Agent call that started it. Background commands and subagents show as they start and end. Between the call's lines come crew's own, from `drive.log`: "base: on main", "size: 640 lines, under 1000", "posted 2 replies". The top line holds the step, since when, how long the call has run, its context and its cost so far. When no call runs, the view shows how the last one ended and what the task waits on. Reading needs no driver, any number of views can watch one call, and leaving the view (`q`) changes nothing. Its keys send the commands below: `s` stop (after a yes or no), `n` a note, `N` a note now, `r` release.

**Stop** (`crew stop TASK`, or `s`). The call's turn is interrupted as Ctrl-C interrupts one, so the transcript ends cleanly, and then the call ends with everything it started (Isaac, 2026-12-02: one stop, not a stop and a kill). The driver:

1. commits the move `Stop` to `Stopped`, whose `Then` is the step the call is in;
2. interrupts the turn (`Call.Interrupt`: Claude Code's interrupt request on stdin, `{"type":"control_request","request_id":"<id>","request":{"subtype":"interrupt"}}`, L14), and waits up to 10 seconds for the turn to end with `ErrInterrupted`. Claude Code answers with a `control_response` holding that `request_id`, ends the running command, and ends the turn with an `error_during_execution` result whose `terminal_reason` is `aborted_tools`; the process stays up until stdin closes. The session's context stays as it was ([streaming input](https://code.claude.com/docs/en/agent-sdk/streaming-vs-single-mode));
3. ends the call's group (`Group.End`, TERM then KILL after 10 seconds): the `claude` process, its subagents and MCP servers, and every command it left running;
4. records `call_ended` `stopped`, with what was left for the reply, and exits.

If the turn doesn't end in time, crew ends the group anyway: SIGTERM ends a `-p` run cleanly too, and the session stays resumable ([headless.md, "Stop a run with SIGTERM"](https://code.claude.com/docs/en/headless#stop-a-run-with-sigterm), L9). No process is held for a stopped task: one wouldn't survive a reboot, and every table would need a case for it. Nothing restarts a `Stopped` task on its own: only a release changes it. A stop that comes while crew runs a step of its own holds the task at its next call: crew makes the step's move (it takes seconds), then enters `Stopped` instead of starting the call. If the task reaches a wait first (`WithUser`, a question), there's nothing to stop, and the reply says so.

**Release** (`crew release TASK [NOTE]`, or `r`). `Stopped.Released` moves back to the step, and the step's call runs again in a new call, resuming the session, with "the user stopped your last call" and the note at the top of its prompt.

**Notes** (`crew followup TASK --note TEXT`, or `n`). A note never goes around crew, and `crew followup` no longer refuses because the worker is busy (Isaac, 2026-12-02). It hands the note to the driver. If a call runs and its input is open, the driver sends the note into the call (`Call.Send`): Claude Code takes it in once the tool calls running have finished, or starts a new turn for it if the turn had ended (streaming input). The note counts as delivered when the call takes it in (a `Taken` event, L13), and the `followed_up` record names the call it reached. Otherwise the note waits, at the top of the step's next call's prompt, and `followed_up` says so. A task in `WithUser` takes a note as a round from the lead (`WithUser.Comments`), as `crew review` is.

`crew followup --now TASK --note TEXT` (or `N`) is a stop and then a release with the note: two moves, `Stop` and `Stopped.Released`, so the step's call runs again, resuming the session, with the note on top.

### How commands reach the driver

A sketch of the mechanics. The driver listens on `runs/<task>/drive.sock`, a Unix socket (a Mac limits its path to 104 bytes; a home whose path makes it longer uses a short name under `$TMPDIR` instead). A command writes one JSON line and reads one back, saying what the driver did ("stopped call c7, reviewing"; "the note waits for the next call"). The driver reads the socket in the same loop as the call's output, so it acts at once, not at its next read of the ledger.

| When the command comes | What happens |
|---|---|
| a driver runs the task | the driver acts and replies |
| no driver, and no call is open: the task waits, or is `Stopped` | the command acts itself, holding the driver lock. A release makes the move and starts `crew drive TASK` detached, so the call doesn't wait for the tick. A note waits for the next call, or is a `WithUser` task's round, and starts a driver the same way. A stop says nothing runs |
| the lock is free but a `called` record is open: the driver died | a stop takes the lock and does what the next driver would (see [Stops partway](#stops-partway)): it ends the call's group, with no input left to interrupt through, records `call_ended` `stopped` and makes its move to `Stopped`. A note waits for the next call |
| the lock is held but the socket doesn't answer within 5 seconds: a driver that's stuck, or one just starting | the command says so and does nothing behind a live driver's back |
| the call ends while the command is on its way | the driver's loop takes them in order. A stop after the call's return holds the task at the step's next call, as above. A note after the call's input closed waits for the next call |

`crew pause` and a stand-down use the same socket, so a driver hears of them at once.

## The agent connection

Isaac asked (2026-12-02) for the agent connection to sit behind a strict interface in a package of its own, so that another SDK or CLI could take Claude Code's place, and for this refactor to be the time to make room for that. The interface is designed and tested against Claude Code and a fake; no second implementation is built.

| Package | Holds | Imports |
|---|---|---|
| `cmd/crew/agent` | the interface, its events, returns and errors, and its contract | `proc` |
| `cmd/crew/agent/claude` | Claude Code's implementation: the flags, stream-json, the run file's format, the cache rule, the prices, and Claude Code's own contract checks | `agent`, `proc` |
| `cmd/crew/agent/agenttest` | `Fake`, the agent the driver's tests use, which meets the same contract | `agent`, `proc` |
| `cmd/crew/proc` | `Group`, and `stopProcessesIn` ([above](#ending-a-call-and-everything-it-started)) | nothing of crew's |
| `cmd/crew/worker` | the steps, moves and results ([The Go types](#the-go-types)) | `agent` |

Only crew's wiring, one function (`c.agent()`), imports `agent/claude`: it builds the implementation once, from what only Claude Code reads (`claude.New(claude.Config{…})`: the settings file, the MCP config, the permission mode and the lean settings). A Go test lists the imports of `worker`, of the driver and of the record kinds (`go list -deps`), and fails if `agent/claude` is among them.

### What crosses it

```go
// An Agent starts calls and reads back what they did.
type Agent interface {
	// Start starts a call and sends it spec.Prompt. Every process the call
	// starts runs in spec.Group. What the call prints goes to spec.Output as it
	// runs, in the agent's own format, so it's kept if crew stops first. It
	// takes no context: a call outlives what started it, and only its input
	// closing, or its group ending, ends it.
	Start(spec Spec) (Call, error)
	// Read decodes a call's output from offset on, into events, and says where
	// the next read starts. The driver follows its call this way, crew attach
	// does too, and so does a driver taking over from one that died.
	Read(output string, offset int64) (events []Event, next int64, err error)
	// Cold says resuming a session idle that long, with context tokens at its
	// last request, would cost more than starting a fresh one.
	Cold(idle time.Duration, contextTokens int) bool
	// Fingerprint changes when what role loads changes (its instructions, its
	// settings), so crew doesn't resume a session that started with others.
	Fingerprint(role Role) string
}

// A Call is a running call. The driver that started it holds it; a driver
// that takes over from one that died has only the call's Group and Output.
type Call interface {
	// Send writes a message into the call, under an id it chooses. A Taken event
	// with id comes back once the agent has taken it in.
	Send(text string) (id string, err error)
	// Interrupt ends the call's turn as Ctrl-C ends one; the session stays as
	// it was. The turn's TurnEnded holds ErrInterrupted.
	Interrupt() error
	// CloseInput says no more messages come: the call exits once its work is done.
	CloseInput() error
	// Wait waits for the agent's own process to exit.
	Wait() error
}

// A Role is who runs a call, by crew's name for it. The implementation loads
// the role's standing instructions.
type Role string

const (
	Implementer Role = "implementer"
	Observer    Role = "casual-observer"
	Reviewer    Role = "reviewer" // the Claude reviewer of an automated review
	Matcher     Role = "matcher"  // matches the reviewers' findings and lists what is open (a light side call)
)

// Light is the model a call runs on when its step asks for a lighter one
// than the task's: the implementation picks it.
const Light = "light"

// A Spec is everything a call starts from.
type Spec struct {
	Role     Role
	Session  string // the session's ID: one crew chose for a new session, or one to resume
	Resume   bool
	Prompt   string        // the call's first message
	Schema   []byte        // the JSON Schema its result is held to
	Model    string        // the task's model, Light, or "" for the agent's default
	Effort   string        // "" for the agent's default
	Dirs     []string      // other directories it may use besides Group.Dir, where it works: crew's home
	Deadline time.Duration // how long its background work may run on after its turn
	Output   string        // the file its output goes to: the run file
	Group    proc.Group
}

// An Event is one thing a call did, as crew attach shows it and the driver
// reads it. Agent is "" for the call's own agent; for a subagent, it's the ID
// of the ToolCall that started it. A ToolDone has its ToolCall's ID.
type Event interface{ event() }

type (
	Said     struct{ Agent, Text string }
	ToolCall struct{ Agent, ID, Tool, Input string }
	ToolDone struct {
		Agent, ID, Output string
		Failed            bool
	}
	Taken      struct{ ID string }        // a message from Send, taken in
	Background struct{ Running []string } // what runs in the background now, by description
	TurnEnded  struct{ Return Return }    // a later turn's replaces an earlier one's
)

func (Said) event()       {}
func (ToolCall) event()   {}
func (ToolDone) event()   {}
func (Taken) event()      {}
func (Background) event() {}
func (TurnEnded) event()  {}

// Return is what a turn gives back.
type Return struct {
	Result  json.RawMessage // held to Spec.Schema; nil when Err is set
	Session string
	Turns   int
	Usage   Usage
	Err     error // nil, ErrInterrupted, ErrNoResult, a UsageLimit or a Failed
}

// Usage is tokens, and what the agent says they cost. A Return's are the
// session's totals so far; a call_ended's are that call's share, which crew
// costs adds up. Context is the last request's size in both, never a total.
type Usage struct {
	Input      int     `json:"input"`
	CacheWrite int     `json:"cache_write"`
	CacheRead  int     `json:"cache_read"`
	Output     int     `json:"output"`
	Context    int     `json:"context"` // tokens the last request sent
	Dollars    float64 `json:"dollars"`
}

var (
	ErrInterrupted = errors.New("the turn was interrupted")
	ErrNoResult    = errors.New("the turn ended without a result that meets the schema")
)

// UsageLimit: the account behind the agent reached a limit. No call can
// start until Until; it's zero when the agent didn't say.
type UsageLimit struct{ Until time.Time }

func (UsageLimit) Error() string { return "usage limit reached" }

// Failed is any other error the agent reported, in its words.
type Failed struct{ Why string }

func (f Failed) Error() string { return f.Why }
```

- **Starting or resuming a session** is `Start`, with `Spec.Session` and `Spec.Resume`. crew chooses the session's ID; `sessionFor` decides whether to resume, from the records and `Agent.Cold`.
- **Sending a message** is `Call.Send`; a `Taken` event says it arrived. **Interrupting** is `Call.Interrupt`; the turn ends with `ErrInterrupted` in its return.
- **Ending** is `Call.CloseInput`, which lets the call finish its work and exit. Ending it at once, with everything it started, is crew's, through `Spec.Group`: the implementation's one obligation there is to run every process inside the group, so `Group.End` reaches them all.
- **Events** come from `Read`, never from the call: the driver, a driver taking over from a dead one and `crew attach` all follow the run file with it. The run file stays in the agent's own format, so it's kept whole for a person to read.
- **The return** is a `TurnEnded`'s `Return`: the result as JSON, the session, the turns, the usage with its cost in dollars, and an error of one of four kinds. A call that exits with no `TurnEnded` is crew's `cut_short`, whatever the agent.

The records hold only crew's words: `called` holds the role, model and effort crew asked for, the session, and the call's ID, which names the run file and the group; `call_ended` holds the outcome, an `agent.Usage` and the result. None holds a line of Claude Code's output. There's no field naming the implementation until there's a second one.

### What's Claude Code's, and where it lives now

| Claude Code's | Where it lives now | What keeps it out of the machine and the records |
|---|---|---|
| `claude -p`'s flags, stream-json in and out, the interrupt request, `--replay-user-messages`, `command_lifecycle` and the message's `uuid`, `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS` | `claude.Start` and its `Call` | `Spec` in, events out |
| the run file's format (stream-json lines) | `claude.Read`, its only reader | `crew attach` and the driver read events; the `called` record names the file and never reads it |
| `coldResume`'s cache rule (idle past an hour, with 100k tokens of context) | `claude.Cold` | `sessionFor` passes the idle time from `call_ended`'s time and the context from its `Usage.Context`, so it no longer reads a transcript |
| the session fingerprint (`fingerprint`, of the launch flags and the agent file) | `claude.Fingerprint` | the `called` record keeps it as a string crew only compares |
| the result line's fields, `is_error` and `subtype`, which result lines are empty, and what a usage limit looks like (L10) | `claude.Read`, into `Return` and the four error kinds | `call_ended`'s outcome is crew's word for the error's kind |
| the prices: `apiRates` and the cache-write multipliers | package `claude`, which fills `Usage.Dollars` from `total_cost_usd`, Claude Code's own figure at list price; `crew costs` reads the table from there for the sessions it still prices from transcripts | costs per step add `Dollars` from `call_ended` |
| the settings, the MCP config, the permission mode and the lean settings (`lean.go`) | `claude.Config`, built once in `c.agent()` | `Spec` has no field for them |
| agent profiles: `--agent implementer`, `--agent casual-observer`, and the files under `agents/` | `claude.Start` maps `agent.Role` to the profile's name | steps name a role; the profiles stay Claude Code files, which `crew install` installs. Claude-only for now |
| model and effort names (`opus`, `sonnet`, `high`), and which model is light | `claude.Start` maps `agent.Light` to `sonnet`; the task's `model` and `effort` and the ledger's lists of them pass through as strings | steps say "the task's" or `Light`, never a model's name. The lists stay Claude's for now |
| skills the step prompts invoke (`/simplify`, `/security-review`) | the step prompts' text, and `.claude/skills/` | a step names its prompt, never a skill; its result type is the same whoever runs it. Claude-only for now: another agent would need prompts of its own |
| the hooks that stay: the guard (`crew-guard`), the commit hook and the memory hook | the worker's settings file, in `claude.Config` | none of them decides a move. A second implementation must keep what each promises (the guard's above all), or it doesn't meet the contract. Claude-only for now |
| what the guard reads from a hook's input (`CLAUDE_PROJECT_DIR`, the tool's input as JSON) | `crew guard`, unchanged | outside the machine. Claude-only |
| the lead and goal leads: `--bg`, `claude agents`, `claude attach`, `crew lead` | unchanged | they aren't worker calls. Claude-only |
| `crew costs` for the sessions the machine doesn't run, from Claude Code's transcripts | unchanged | outside the machine. Claude-only |
| setup: the trust dialog, `claude plugin validate`, `crew install`'s agents and settings | `crew install` and `crew doctor` | outside the machine. Claude-only |

`crew observe`, the gardener and the review eval run `claude -p` today. They move onto `agent.Agent` too (item 12), so `cmd/crew` has one place that starts `claude -p`.

### The contract, and crew doctor

```go
// A Check is one promise every implementation keeps. go test runs each against
// agenttest's fake; crew doctor runs each against Claude Code, on its light model.
type Check struct {
	Name string // what it promises, as crew doctor prints it
	// Each Agent newAgent makes shares nothing in memory with the others, so a
	// check can read a call through an Agent that didn't start it.
	Run func(ctx context.Context, newAgent func() Agent, dir string) error
}

// Contract is every Check, in the order crew doctor prints them.
var Contract []Check
```

`agent.Contract` is the interface's contract tests. `go test` runs each check against `agenttest.Fake`, so the fake the driver's tests use behaves as the interface says. `crew doctor` runs the same checks against the installed Claude Code on Haiku (Isaac, 2026-12-02), each in a scratch git repo under a temp directory, so an upgrade of Claude Code that breaks what crew relies on is found by doctor, not by a worker. Package `claude` adds checks of its own, for what only Claude Code has. The live checks L1 to L17 below become these checks:

| Check | Live checks it covers |
|---|---|
| a call returns a result held to its schema, in a fresh session with the ID crew chose, with its usage and cost | L1, L2, L4, L12 |
| a call that can't meet its schema returns `ErrNoResult` | L2 |
| a resumed call carries on its session in place | L3 |
| a call's events come as it runs: its text, tool calls, a subagent's text, background work starting and ending | L12, L15 |
| a message sent into a running call is taken in | L13 |
| an interrupt ends the turn, and what it was running, with `ErrInterrupted`, and a call resuming the session carries on from it | L14 |
| a call whose input closes mid-turn finishes its turn or stops, and says which (Claude Code finishes it) | L17 |
| a call exits only once its background work is done | L5 |
| ending the group leaves nothing running: a background command, a `setsid` command, a process that left the worktree | L11, L16 |
| reading a running call's output in pieces gives the same events as reading it whole | none: the run file's reader |
| a call's events can be read before its turn ends | L12 |
| a reader that didn't start a call reads the same events as the one that did | none: `crew attach` |
| (`claude`'s own) a resumed call keeps its role | L3 |
| (`claude`'s own) ending the group ends an MCP server the call started | L16 |
| (`claude`'s own) a PostToolUse hook fires | L7 |
| (`claude`'s own) a skill loads and runs | L8 |
| (`claude`'s own) `--agent` loads the role's profile | the launch options already in Assumptions |

L10 can't be brought on at will: the first usage-limit result anyone sees is kept as a fixture for `claude.Read`'s test. L3's question about sessions started with `--bg` and L8's about whether `usage` counts subagents were the spike's alone (item 2): crew resumes no `--bg` session, and the second matters only to how costs are read. Both are answered, as L6 and L9 are, so doctor doesn't check them.

Two things for whoever writes the checks. A check that needs a command to run a while can't use a foreground `sleep`, which Claude Code refuses (2.1.333). The spike used `timeout N tail -f /dev/null`, but a Mac has no `timeout`, so a check brings a waiting command of its own. And `init` lists `capabilities`, among them `interrupt_receipt_v1`, `interrupt_cancel_queued_v1` and `msg_lifecycle_v1`, so a check can test for what it needs rather than for a version.

The checks run at once, about ten short calls. From item 2's measurement, a run costs a few cents at most. Its slowest checks wait on a running command or background work, so expect 20 to 30 seconds ([Measurements](#measurements)). `crew doctor` runs them every time it runs, which is at `crew host up` and whenever you run it; it prints one line for each check, as it does for its other checks. They make no move and write no record, so they can ship before the cutover.

## The Go types

The types live in a package of their own, `cmd/crew/worker`, so the compiler holds every caller to them. It imports `agent` for a call's role and model, and nothing of Claude Code's. The code below is quoted from a scratch module, not committed, that `go vet` and `go build` passed before Isaac's decisions of 2026-12-12; the steps and moves they add (the judging and fixing steps, `AddressingReview`, `FixingEvidence`, `AddressingSecurity`) are written the same way and haven't been compiled, so item 4 builds them first; the one file it leaves out gives each step its `Name()`, and each step that makes a call its `Call()`: the role, the session and the model its row in [the moves](#the-moves) names. The Go is a sketch: it shows one way to meet the decisions and invariants ([What's decided](#whats-decided-and-whats-a-sketch)), and where it disagrees with them, they win. [The steps](#the-steps) and [The moves](#the-moves) below say the same in words, workflow by workflow and move by move.

A step named for an action (`Exhaling`, `Answering`) is crew or an agent at work; any other name (`WithUser`, `SizeQuestion`, `Blocked`) is the task waiting on someone, or done.

### Steps, calls and returns

```go
// A Step is where a task is. Each step is a type of its own, and each move is a
// method on the step it leaves that returns the step it enters. A move that has
// no method doesn't compile.
type Step interface {
	Name() string // as the step record stores it
}

// Session says which session a call runs in.
type Session int

const (
	// WorkerSession is the task's worker session. crew resumes it, or starts
	// it afresh when it can't or shouldn't resume it (sessionFor, in How a call runs).
	WorkerSession Session = iota
	// SideSession is a fresh session that no later call resumes.
	SideSession
)

// A Call is one agent call a step makes, through agent.Agent, run to its end
// by crew. The driver adds the step's prompt, its result's schema and its
// deadline (a spike's is its time box).
type Call struct {
	Role    agent.Role
	Session Session
	Model   string // "" for the task's own, or agent.Light
}

// A Caller is a step that makes an agent call.
type Caller interface {
	Step
	Call() Call
}

// Return is what every worker call gives back: its step's result, or a
// question that stops the task until someone answers it. Exactly one is set;
// crew refuses a return with both or neither.
type Return[R any] struct {
	Result   *R     `json:"result,omitempty"`
	Question string `json:"question,omitempty"` // with its options and a recommendation
}

// Results: one type for each step that makes a call. crew gives the call the
// type's JSON schema, and decodes the return into it.
type (
	Implemented struct {
		Head    string `json:"head"`    // the commit the worker says it pushed
		Summary string `json:"summary"` // for the Log
	}
	Exhaled struct {
		Raised int    `json:"raised"`
		Taken  int    `json:"taken"`
		Kept   string `json:"kept"`
	}
	Observed struct {
		Findings []string `json:"findings"` // none: nothing wrong
	}
	Addressed struct { // the observer's findings, or the security review's
		Taken    []int      `json:"taken"`
		Declined []Declined `json:"declined"`
	}
	Declined struct {
		Finding int    `json:"finding"`
		Why     string `json:"why"`
	}
	SecurityReviewed struct {
		Findings []string `json:"findings"` // none: nothing wrong
	}
	Gathered struct {
		Evidence []Evidence `json:"evidence"` // one for each acceptance criterion
	}
	Evidence struct {
		Criterion int    `json:"criterion"` // its number, from 1
		Commit    string `json:"commit"`    // the commit its check ran on, in full
		Held      bool   `json:"held"`      // its check held; true for a user check that a user_check record allows (Ran false)
		Ran       bool   `json:"ran"`       // false only for a user check
		Shows     string `json:"shows"`     // what ran and what it showed; or why it can't run, and what to try
	}
	Fixed struct { // what FixingEvidence returns
		Head    string `json:"head"`
		Summary string `json:"summary"`
	}
	PRText struct {
		Title     string `json:"title"`
		Objective string `json:"objective"`
		Risk      string `json:"risk"`
		Revert    string `json:"revert"`
		Notes     string `json:"notes"`
	}
	Reviewed struct { // what Reviewing returns, which crew records before any fix
		From      string    `json:"from"` // the commits the reviewers read, in full
		Head      string    `json:"head"`
		Fork      string    `json:"fork"`
		Reviewers []string  `json:"reviewers"`        // claude, and codex when it ran
		Failed    []string  `json:"failed,omitempty"` // those that didn't report
		Findings  []Finding `json:"findings"`         // in the order the review numbers them; none: nothing wrong
	}
	Finding struct {
		Severity    string `json:"severity"` // the severity the reviewers agreed, in the rubric's words
		Title       string `json:"title"`
		Flipped     bool   `json:"flipped,omitempty"` // an earlier review settled it as not a defect and this one holds it at must or should fix; crew works it out from the earlier reviews' records
		Split       bool   `json:"split,omitempty"`    // one reviewer holds it and the other refutes it
		PreExisting bool   `json:"pre_existing,omitempty"`
	}
	// ReviewAddressed is what AddressingReview returns: the author's verdict and
	// the outcome of each finding.
	ReviewAddressed struct {
		Outcomes  []Outcome `json:"outcomes"`
		Diagnosis string    `json:"diagnosis,omitempty"` // required of the call that follows the pass's last review, when it fixed at must fix or should fix
	}
	Outcome struct {
		Finding  int    `json:"finding"`  // its number in the review, from 1
		Verdict  string `json:"verdict"`  // agree, disagree or uncertain, as the skill's step 7 has it
		Severity string `json:"severity"` // the agreed severity once the author has judged it: what every reader of a finding's severity takes
		Outcome  string `json:"outcome"`  // in implementer.md's words: "fixed in <sha>", "left for the user: …"
	}
	Answered struct {
		Replies     []Reply    `json:"replies"`
		Decided     []Decided  `json:"decided,omitempty"`      // findings left for the user that a comment decides
		Split       *SplitPlan `json:"split,omitempty"`        // pieces proposed because a comment asked for a split
		SplitChosen bool       `json:"split_chosen,omitempty"` // a comment chose them
	}
	Reply struct {
		Comment string `json:"comment"` // the comment's ID
		Text    string `json:"text"`
	}
	Decided struct {
		Finding  string `json:"finding"` // N.k
		Decision string `json:"decision"`
	}
	CIExplained struct {
		BranchCaused bool   `json:"branch_caused"`
		Why          string `json:"why"`
		Done         string `json:"done"`
	}
	Resolved struct {
		Head string `json:"head"`
	}
	SplitPlan struct {
		Pieces []Piece `json:"pieces"`
	}
	Piece struct {
		Title   string   `json:"title"`
		Commits []string `json:"commits"`
		Builds  string   `json:"builds_on"`
	}
	Concluded struct {
		Conclusion string `json:"conclusion"`
	}
)
```

### Results that crew records

`GatheringEvidence`, `SecurityReviewing`, `Reviewing` and `AddressingReview` return what goal 002's records hold, and crew writes the records from the return, in the same commit as the move: an `evidence` record for each criterion whose check held, the `security_review`, the review's `automated_review` with a `finding` for each of its findings (from `Reviewing`'s return, before any code changes), and an `outcome` for each (from `AddressingReview`'s). The `outcome` record gains the author's `Verdict` and `Severity`; the `finding` keeps the reviewers' own severity, so both judgments stay on record, and every reader takes one effective severity, the outcome's when there is one and the finding's otherwise (`Finding.agreed()` becomes that rule, and `Clean()`, `crew show`'s lines, the pass summary and the statistics will all call it: today it renders the finding's own severity, and only `reviewLines` calls it), with the reviewers' own severity kept beside it, so a should fix the author lowers with evidence doesn't spend another review. `Answering` returns the user's decisions on findings left for them, and crew writes a `user_decided` for each. The record kinds are goal 002's, with two changes below: what crew writes into the `security_review` record, and the fields of an `outcome`. What changes is who writes them. Goal 002 has the worker write them as it goes, with `crew record-evidence`, `crew record-security-review`, `crew automated-review`, `crew finding`, `crew outcome` and `crew user-decided`. I looked for a reason to keep that, and none holds:

- **"A call that's stopped or cut short keeps what it recorded."** It keeps it anyway. A stopped call is released, and a cut-short one runs again, each resuming the same session, whose transcript holds what the call had done (L9, L14). The work is lost only when `sessionFor` starts the next call afresh: on another host, with another model, or cold. That's rare. In the 30 days measured, a pause cut short 6 worker turns across 343 tasks, and no worker hit a usage limit. The costly loss would be a review, whose reviewers would run again: a median of 287k weighted, from 411 reviews' recorded costs. This plan once weighed keeping a review safe with a step boundary between the review and its outcomes, at 18k, and found it cost more than it saved. Isaac settled that the other way on 2026-12-12 (\"30k tokens is worth that\"): `Reviewing` ends, and crew records the review's findings, before `AddressingReview` fixes any. A fixing call that dies partway loses no finding and reviews nothing twice (see [Stops partway](#stops-partway)), and because the reviewers are side calls, the boundary isn't the worker's.
- **"Evidence builds up criterion by criterion over a long call."** crew decides from the evidence only once it's whole, at the move. Until then it's the call's work in progress, and the transcript holds it.
- **"A finding's outcome is recorded as it's settled."** crew decides `AddressingReview`'s move from all the outcomes together, so recording each one early gains only what the first point gains. The findings themselves are on record before the first outcome.

What returning them gains:

- **A step's records are whole, or not there.** crew checks the whole result before it records any of it, then writes it all in the move's commit. Commands can stop halfway, so goal 002 gave the review record `finding_count` and `replaces`, and `recordedReviews` skips a review whose findings aren't all in. A review written from a return is always whole. Those fields stay, for the records written before the cutover.
- **One refusal names everything wrong.** crew runs the checks the commands run today (each record's `check`, and `readOutcomeWords` for an outcome's words) on the whole return. If any fail, the call runs again with all of the reasons ([What crew checks](#what-crew-checks-of-a-result)).
- **No requests spent recording.** Over the whole ledger, a task has a median of 5 criteria (243 tasks), and 2.2 automated reviews with 2.9 findings each (607 reviews). That's about 25 recording commands a task at one a request, or at least 6 when the worker batches them by step. Today's requests that write an evidence entry or an Outcome line into the task file cost 32k weighted each, on average (53 requests). So the commands would cost about 0.2M to 0.8M a task, 5% to 23% of the median task's 3.48M. The return holds the same text, so only the requests are saved. This is an estimate: workers don't run goal 002's commands yet.

The worker still runs a crew command for what isn't its step's result ([The moves](#the-moves)): `crew evidence` publishes a file and prints the line the worker places in what a criterion shows, and crew decides nothing from it.

**Evidence is gathered in one step, and never commits.** A step that moves the head (`AddressingReview`, `FixingEvidence`, `FixingCI` or `Answering`) doesn't rerun the evidence. `HandingOver` finds the evidence names an older head than the branch's own work, and sends the task to `GatheringEvidence`, which comes back through `AllHeldNoPR`. So a pass whose two reviews each fix something gathers the evidence once, where implementer.md has it rerun after each review. It costs one more call boundary for each hand-over whose head moved. A criterion whose check failed gets no `evidence` record: crew records only those that held, and puts what a failed one showed in `FixingEvidence`'s prompt. The fix moves the head, so every criterion's check runs again.

**A result and its record are declared once.** Where a result holds just what a record stores (`Concluded`), the record's payload embeds the result type. Its fields are declared once, and its JSON is unchanged. `Evidence` isn't one: it carries `Held`, which no record stores, so crew fills the `evidence` record from it (only for criteria that held), and the record is unchanged. `SecurityReviewed` isn't one either: the `security_review` record keeps its one text field, which crew writes as the findings, one to a line, or "none found" when there are none, so the record's `check` still has a text to accept. After `AddressingSecurity`, crew writes the record again with what was done about each finding under it; a later record replaces the earlier, as today. No migration is needed. Where crew adds to the result (a finding's number and review, an outcome's kind), the record keeps its own type, and crew fills it from the result.

### Step types

```go
// once is embedded in every step: what can happen to a task wherever it is.
type once struct{}

func (once) Abandon() Abandoned { return Abandoned{} }

// withPR is embedded in every step after the PR is open: only those can merge.
type withPR struct{ once }

func (withPR) Merged() Delivered { return Delivered{} }

// The first run. Each step either judges or changes code (the rule): Observing,
// SecurityReviewing and GatheringEvidence judge, and their fixing steps follow.
type (
	Implementing   struct{ once }
	Exhaling       struct{ once }
	CheckingSize   struct{ once }
	ProposingSplit struct{ once }
	SizeQuestion   struct {
		once
		Plan SplitPlan
	}
	Observing          struct{ once } // judges
	AddressingObserver struct{ once }
	SecurityReviewing  struct{ once } // judges
	AddressingSecurity struct{ once }
	GatheringEvidence  struct{ once } // judges; never commits
	FixingEvidence     struct{ once } // after a failed gate; a PR may be open
	OpeningPR          struct{ once }
)

// From the PR on.
type (
	Reviewing struct { // judges
		withPR
		Review int // in this pass, from 1
	}
	AddressingReview struct {
		withPR
		Review int // the review whose findings it addresses
	}
	HandingOver struct{ withPR }
	WithUser     struct{ withPR } // pr-open: the task waits on the user
	MergingBase  struct{ withPR } // crew merges the base for a conflict
	FixingCI     struct{ withPR }
	Answering    struct{ withPR }
	Restacking   struct {
		withPR
		Target string
	}
	// ResolvingRestack settles a restack's conflict in a side session.
	ResolvingRestack struct{ withPR }
	Retargeting      struct {
		withPR
		Base string
	}
)

// Steps that more than one part of the run shares.
type (
	// Resolving settles a conflict in a call, then goes back to the step that
	// found it.
	Resolving struct {
		once
		Then BaseChecked
	}
	// Blocked waits on an answer to a question asked from a step, by its call or
	// by crew at a retry limit, then resumes that step with the answer in its prompt.
	Blocked struct {
		once
		Question string // the question record's ID
		Then     Caller
	}
	// SplitChosen waits on the lead to open the pieces and abandon this task.
	SplitChosen struct{ once }
	// Stopped holds a task the user stopped, until they release it. Nothing
	// restarts it on its own.
	Stopped struct {
		once
		Then Caller
	}
	// Trying is a spike's one call.
	Trying    struct{ once }
	Delivered struct{} // merged, or a spike concluded
	Abandoned struct{}
)

// BaseChecked is a step that checks the branch is on its base as it starts.
// A conflict found there can only send the task back to one of these.
type BaseChecked interface {
	Step
	baseChecked()
}

func (Exhaling) baseChecked()          {}
func (Observing) baseChecked()         {}
func (GatheringEvidence) baseChecked() {}
func (Reviewing) baseChecked()         {}
func (HandingOver) baseChecked()       {}

// FixingEvidence, AddressingReview and AddressingSecurity aren't BaseChecked: they work
// on the head the judging step before them read (see the review pass).
```

### Move methods

```go
// Each move returns the one step it enters. Where a result can lead two ways
// there are two moves, and the driver picks one from the result and the
// records. A move out of a step that makes a call takes the call's result.

func (s Implementing) Implemented(Implemented) Exhaling { return Exhaling{} }

func (s Exhaling) Exhaled(Exhaled) CheckingSize { return CheckingSize{} }
func (s Exhaling) Skipped() CheckingSize        { return CheckingSize{} } // PRE_PR_REVIEW is no

func (CheckingSize) Under() Observing                    { return Observing{} }
func (CheckingSize) Over() ProposingSplit                { return ProposingSplit{} }
func (ProposingSplit) Proposed(p SplitPlan) SizeQuestion { return SizeQuestion{Plan: p} }
func (SizeQuestion) Split() SplitChosen                  { return SplitChosen{} }
func (SizeQuestion) ReviewAnyway() Observing             { return Observing{} }

// A judging step has two moves, picked from its return alone: one for nothing
// wrong, one for something wrong. A fixing step's moves rest on recorded
// facts or on what its input asked for, never on how good the code is.
func (s Observing) Found(Observed) AddressingObserver { return AddressingObserver{} } // some findings
func (s Observing) Nothing(Observed) SecurityReviewing { return SecurityReviewing{} } // none
func (s Observing) Skipped() SecurityReviewing         { return SecurityReviewing{} } // PRE_PR_REVIEW is no

func (AddressingObserver) Addressed(Addressed) SecurityReviewing { return SecurityReviewing{} }

func (SecurityReviewing) Found(SecurityReviewed) AddressingSecurity    { return AddressingSecurity{} }
func (SecurityReviewing) Nothing(SecurityReviewed) GatheringEvidence   { return GatheringEvidence{} }
func (SecurityReviewing) Skipped() GatheringEvidence                   { return GatheringEvidence{} } // risk isn't high
func (AddressingSecurity) Addressed(Addressed) GatheringEvidence       { return GatheringEvidence{} }

func (s GatheringEvidence) AllHeld(Gathered) OpeningPR           { return OpeningPR{} }
func (s GatheringEvidence) AllHeldNoPR(Gathered) HandingOver     { return HandingOver{} } // a PR is open already, or pr_mode none
func (s GatheringEvidence) SomeFailed(Gathered) FixingEvidence   { return FixingEvidence{} }

// FixingEvidence goes to Reviewing only while a pass is open and has budget (crew
// reads both from the records); otherwise the check runs again.
func (FixingEvidence) Fixed(Fixed) GatheringEvidence { return GatheringEvidence{} }
func (FixingEvidence) FixedInPass(Fixed, review int) Reviewing { return Reviewing{Review: review} }

func (OpeningPR) Opened(PRText) Reviewing     { return Reviewing{Review: 1} } // a pass starts
func (OpeningPR) NoReview(PRText) HandingOver { return HandingOver{} }        // AUTO_REVIEWS 0

// The pass's three endings are the moves into HandingOver that name them.
func (s Reviewing) Found(Reviewed) AddressingReview { return AddressingReview{Review: s.Review} }
func (s Reviewing) Clean(Reviewed) HandingOver      { return HandingOver{} } // ending 1: no findings, the Claude reviewer reported
func (s Reviewing) Incomplete(Reviewed) HandingOver { return HandingOver{} } // ending 3: no findings, the Claude reviewer failed

func (s AddressingReview) Clean(ReviewAddressed) HandingOver       { return HandingOver{} } // ending 1: nothing fixed at must or should fix
func (s AddressingReview) ReviewAgain(ReviewAddressed) Reviewing   { return Reviewing{Review: s.Review + 1} }
func (s AddressingReview) OutOfBudget(ReviewAddressed) HandingOver { return HandingOver{} } // ending 2
func (s AddressingReview) Incomplete(ReviewAddressed) HandingOver { return HandingOver{} } // ending 3, with findings

// crew hand-over's refusals, by what settles them.
func (s HandingOver) RefusedEvidence(why string) GatheringEvidence { return GatheringEvidence{} }
func (s HandingOver) RefusedNoReview(why string) Reviewing         { return Reviewing{Review: 1} } // no review recorded at all: a pass starts
func (s HandingOver) RefusedSecurity(why string) SecurityReviewing { return SecurityReviewing{} }
func (s HandingOver) HandedOver() WithUser                         { return WithUser{} }

func (WithUser) Conflict() MergingBase            { return MergingBase{} }
func (WithUser) CIRed() FixingCI                  { return FixingCI{} }
func (WithUser) Comments() Answering              { return Answering{} }
func (WithUser) ReviewAsked() Reviewing           { return Reviewing{Review: 1} } // a pass starts
func (WithUser) ParentMoved(t string) Restacking  { return Restacking{Target: t} }
func (WithUser) BaseChanged(b string) Retargeting { return Retargeting{Base: b} }

func (MergingBase) Clean() HandingOver { return HandingOver{} }

// A resolved merge changed the branch's own work, so the evidence is run again.
func (MergingBase) Conflicted() Resolving          { return Resolving{Then: GatheringEvidence{}} }
func (FixingCI) Explained(CIExplained) HandingOver { return HandingOver{} }
func (Answering) Answered(Answered) HandingOver    { return HandingOver{} }
func (Answering) SplitChosen(Answered) SplitChosen { return SplitChosen{} } // the user chose the pieces proposed on the PR
func (Restacking) Clean() HandingOver              { return HandingOver{} }
func (Restacking) Conflicted() ResolvingRestack    { return ResolvingRestack{} }
func (Retargeting) Retargeted() HandingOver        { return HandingOver{} }

func (r Resolving) Resolved(Resolved) BaseChecked      { return r.Then }
func (ResolvingRestack) Resolved(Resolved) HandingOver { return HandingOver{} }
func (b Blocked) Answered(string) Caller               { return b.Then }
func (s Stopped) Released(note string) Caller          { return s.Then }
func (Trying) Concluded(Concluded) Delivered           { return Delivered{} }

// Asked stops a step on a question: one its call asked, or crew's own to the
// lead at a retry limit, before the step's call. The answer resumes that same
// step. A step that makes no call can't be passed in.
func Asked[S Caller](s S, question string) Blocked { return Blocked{Question: question, Then: s} }

// Conflicted sends a step whose base check found a conflict to Resolving, which
// comes back to it. Only a step that checks its base can be passed in.
func Conflicted[S BaseChecked](s S) Resolving { return Resolving{Then: s} }

// Stop holds a step at its call, the one running or the next it would start.
// The running call's turn is interrupted as Ctrl-C does, then the call ends
// with everything it started. Only a step that makes a call can be passed in.
func Stop[S Caller](s S) Stopped { return Stopped{Then: s} }
```

**A step that's turned off is still entered.** `Exhaling.Skipped`, `Observing.Skipped` and `SecurityReviewing.Skipped` move on at once when `PRE_PR_REVIEW` or the risk says so. The `stepped` record still shows the step was passed, which is what 081 and 083 want to count.

**With `pr_mode` none there's no PR.** `GatheringEvidence.AllHeldNoPR` goes straight to `HandingOver`, so `OpeningPR` and its call never run, and the task waits in `WithUser` with no PR, as a pr-open task with none does today, until the lead moves it on. Its `withPR` moves never fire, since GitHub has no PR to report on.

### What the compiler rejects

The compiler rejects a move a step has no method for (`Merged` comes only with `withPR`), a move to another step than the method declares, a question from or an answer to a step that makes no call (`Asked` and `Blocked.Then` take only a `Caller`), a stop of such a step (`Stop` and `Stopped.Then` take only a `Caller`), and a conflict found by, or resolved back into, a step that doesn't check its base (`Conflicted` and `Resolving.Then` take only a `BaseChecked`). `Resolving`, `Blocked` and `Stopped` are the exception to the first: they have no `Merged`, and a merge while a task is in one is handled at run time ([below](#whats-refused-only-at-run-time-and-why)). This scratch file tries eight, and `go build` refuses each:

```go
func moves() {
	_ = worker.Implementing{}.HandedOver()                               // hand over before the PR's steps
	_ = worker.Implementing{}.Merged()                                   // merge before there's a PR
	_ = worker.Blocked{Then: worker.CheckingSize{}}                      // an answer resuming a step that makes no call
	_ = worker.Asked(worker.CheckingSize{}, "q1")                        // a question from a step that makes no call
	var next worker.Exhaling = worker.Asked(worker.Implementing{}, "q1") // a question that doesn't stop the task
	_ = worker.Conflicted(worker.OpeningPR{})                            // a conflict found by a step that doesn't check its base
	_ = worker.Resolving{Then: worker.OpeningPR{}}                       // a conflict resolved back into such a step
	_ = worker.Stop(worker.CheckingSize{})                               // a stop of a step that makes no call
	_ = next
}
```

```
$ go build ./bad
# sm/bad
bad/bad.go:7:28: worker.Implementing{}.HandedOver undefined (type worker.Implementing has no field or method HandedOver)
bad/bad.go:8:28: worker.Implementing{}.Merged undefined (type worker.Implementing has no field or method Merged)
bad/bad.go:9:27: cannot use worker.CheckingSize{} (value of struct type worker.CheckingSize) as worker.Caller value in struct literal: worker.CheckingSize does not implement worker.Caller (missing method Call)
bad/bad.go:10:18: in call to worker.Asked, S (type worker.CheckingSize) does not satisfy worker.Caller (missing method Call)
bad/bad.go:11:29: cannot use worker.Asked(worker.Implementing{}, "q1") (value of struct type worker.Blocked) as worker.Exhaling value in variable declaration
bad/bad.go:12:23: in call to worker.Conflicted, S (type worker.OpeningPR) does not satisfy worker.BaseChecked (missing method baseChecked)
bad/bad.go:13:29: cannot use worker.OpeningPR{} (value of struct type worker.OpeningPR) as worker.BaseChecked value in struct literal: worker.OpeningPR does not implement worker.BaseChecked (missing method baseChecked)
bad/bad.go:14:17: in call to worker.Stop, S (type worker.CheckingSize) does not satisfy worker.Caller (missing method Call)
exit 1
```

### What's refused only at run time, and why

- **Reading a step back from its record.** A `stepped` record stores the step's name and its fields; `load` turns the name into a type with a `switch` and unmarshals the fields into it. A name it doesn't know (a newer crew wrote it, say) is refused, as records are today. Types don't survive a file.
- **Which of a step's moves to make.** The choice rests on values: the size against `MAX_PR_LINES`, the number of reviews against `AUTO_REVIEWS`, whether `crew hand-over`'s checks pass, whether the base merges cleanly. The driver's `switch` on the result picks the method; the method fixes the target.
- **Outside moves into steps that share both halves of the run.** `Resolving`, `Blocked` and `Stopped` come before and after the PR, so they have no `Merged`. A PR merged while its task is in one of them (the user merges while a round's question waits) is seen by the driver at run time: it ends the call if one runs, and records `Delivered` with the merge as its reason. Giving them a `withPR` twin each would double them for a case that happens rarely.
- **Which call a stop holds.** A stop can come while crew runs a step of its own; it then holds the next step that makes a call. Which step that is depends on the move crew makes, so the driver keeps the stop until it reaches a `Caller` and passes that one to `Stop`. A stop that reaches a wait first lapses.
- **A call's return.** Its JSON is held to the schema by the agent (`--json-schema`, for Claude Code), then decoded into the result type by crew. A return that doesn't decode, or holds both a result and a question, is refused, and the step's call runs again (see [What crew checks](#what-crew-checks-of-a-result)).
- **The rules around dispatch:** paused, `MAX_WORKERS`, a goal's slots, dependencies and go-aheads stay where they are, in `dispatchChecks`. They decide whether `Implementing` starts at all, from values.
- **Status changes by hand.** `crew set TASK status` stays for the lead's own statuses (draft, ready, abandoned). For a task the machine holds, it's refused with the move to use instead.

### How each move is tested

Each move is tested in Go on the tools seam (item 22), with no real model session. The tests and helpers below are a sketch.

- **The moves themselves** are pure: one table test in `worker/moves_test.go`, a row per move, asserts the step each returns, including what `Then` carries.
- **The driver** is tested a move at a time, with `newTestCrew` on a real git repo and a temp ledger, and `agenttest.Fake` as its agent ([The agent connection](#the-agent-connection)). The fake records every `Spec` it's started with and holds a queue of returns keyed by the step's name, so a test says "the `exhaling` call returns this". The test asserts the call's `Spec` (fresh or resumed, which session, role, model and schema), the `called`, `call_ended` and `stepped` records written, and what crew did on GitHub through `fakeGH` (a reply posted, the PR opened, the PR marked ready). One test starts from a task M1 brought in at `WithUser`, with its PR open and no `opening-pr` record: `GatheringEvidence` goes through `AllHeldNoPR` straight to `HandingOver`.
- **crew's own steps** (`CheckingSize`, `MergingBase`, `Restacking`, `HandingOver`) run on real git: a branch over the limit, a base that merges cleanly, one that conflicts, a third refused hand-over that asks the lead from the step the refusal leads to and starts no call.
- **Steering a call** is tested on the driver, with the fake holding a call open: it takes each `Send` in with a `Taken` event, ends its turn with `ErrInterrupted` on `Interrupt`, and starts a child process (`sleep`) in the call's group. A test sends each command to the socket and asserts what it changed: a note is taken in and recorded once; a stop commits `Stopped` before the interrupt goes, and leaves nothing running in the group; a release starts a new call resuming the session, with the note on top; `--now` makes the two moves; a command with no driver acts itself and starts one. `crew attach`'s view is tested on its model, events in and its lines out, as `crew status`'s live view is. `proc.Group` has tests of its own, on real processes: a child that calls `setsid` and one that leaves the worktree are both ended. They need the user's systemd on Linux, so they skip where it's missing (CI's runner, if it has none) and run with `tests/run.sh` locally.
- **Stops partway** have a test each: a run file with no return (the call died); no return and a free lock, with the call still running in the worktree (its driver died), including while the project is paused, and with a call that won't stop, which starts no second call; and a return but no `call_ended`, before and after the step's work on GitHub (crew died). Each asserts the move is made once, and no second call starts while the first is alive.

A driver test would read like this; `taskAt`, `Returns`, `drive` and the two asserts are helpers the machine's first item adds:

```go
func TestExhalingMovesToCheckingSize(t *testing.T) {
	tc := newTestCrew(t, "git")
	task := tc.taskAt(t, worker.Exhaling{})
	tc.fakes.agent.Returns("exhaling", `{"result":{"raised":3,"taken":2,"kept":"…"}}`)
	tc.drive(t, task)
	tc.assertCall(t, task, "exhaling", worker.WorkerSession, "")
	tc.assertStep(t, task, "checking-size")
}
```

## The steps

Every step of every workflow in `agents/implementer.md`, as a state or as work within one. The list is a sketch: an item may merge or split steps when it writes their prompts, with the reason. "Session" is the worker's session (resumed, or started afresh by `sessionFor`); "side" is a fresh session no later call resumes; "crew" is crew's own code, with no model. A call runs on the task's `model` unless its row names another (Opus for 86% of worker requests in the last 30 days; see [Measurements](#measurements)).

### First run

| implementer.md | State | How it runs | What crew checks before it moves on |
|---|---|---|---|
| 1–3. Read the task and the code, set up, design and plan | work within `Implementing` | the first call, in a new worker session, the task's model | nothing: they leave no trace crew could check, and "set up" is the repo's, in AGENTS.md. A spike branches at step 3 today; crew branches at dispatch instead, from `kind`, to `Trying` |
| 4. Pin behaviour, or prove a fix's defect | work within `Implementing` | as above | the commits the return names exist on the branch, in order (pin, or failing test, before the fix). That the pinned tests passed and the fix's test failed first is the agent's word: crew can't run a project's tests |
| 4. Implement, commit, push, run the checks | `Implementing` | as above | origin has the commit the return names, the worktree is clean. That the checks pass is the agent's word; CI checks it on the PR |
| 4. Check the base | work within each `BaseChecked` step, as it starts | crew | the branch is on its base (`restackReason`, `refuseOffBase`). A clean rebase crew makes and pushes with a lease; a conflict moves to `Resolving` |
| 4. The exhale | `Exhaling` | session: `/simplify` with its agents on Sonnet | the worktree is clean and pushed; a return that kept changes (`Taken` > 0) has a new commit. The counts are the agent's word |
| 4. The size check | `CheckingSize` | crew | the branch's insertions plus deletions against `MAX_PR_LINES`; an answered split question in the records skips it |
| Workflow: split proposal 1–2 | `ProposingSplit` | session | the return lists pieces whose commits are on the branch |
| Split proposal 3 (at the size check, no summary) and 4 (ask) | `SizeQuestion` | crew asks the question (`crew ask --split`'s record) | an `answered` record on it |
| Split proposal 4, "split as proposed" | `SplitChosen` | crew asks the lead to open the pieces | nothing: the lead's abandon ends it |
| 5. Pre-PR review: the observer (judges) | `Observing` | side: `claude -p --agent casual-observer --model sonnet`, given the base ref and the summary `Implementing` returned | the return decodes; it starts the base check first. No findings: on to `SecurityReviewing`, and no fixing call |
| 5. Act on the observer's findings (changes code) | `AddressingObserver`, entered only when the observer found something | session | every finding is taken or declined with a reason; a taken one has a commit. crew logs "Pre-PR review: raised, taken" itself |
| 5. The repo's own review agents | work within `Implementing` | session | nothing: crew can't know a repo's agents; the return's summary names them for the Log |
| 5. Security review (judges) | `SecurityReviewing` | side: `/security-review`, returning what it found; crew records the `security_review` with its findings before any fix. Skipped unless the risk is high | the return decodes. No findings: on to `GatheringEvidence` |
| 5. Act on the security review's findings (changes code) | `AddressingSecurity`, entered only when it found something | session | every finding is taken or declined with a reason; a taken one has a commit; crew records what was done about each as the `security_review`'s outcome |
| 6. Record the evidence (judges) | `GatheringEvidence` | session runs each criterion's check and returns, for each, whether it held and what it showed; it commits nothing; crew records an `evidence` record for each criterion that held | an item for every criterion, each naming a commit the branch holds (`crew hand-over`'s checks, run early); a worktree left dirty is refused. All held: on. Any failed: `FixingEvidence` |
| 6. Fix a failed gate (changes code) | `FixingEvidence` | session, with what each failed check showed | clean and pushed; the head moved, or the return says what was done instead. Then the check runs again, or a review does when the head moved and a pass is open with budget |
| 7. Open the PR | `OpeningPR` | session writes the text; crew opens it | the return decodes. crew fills `templates/pr-body.md` from it and the evidence records, and runs `gh pr create --draft` |
| 8. Record the PR and the proposals | work within `OpeningPR` | crew records the PR; proposals stay the worker's, in any call | that `crew propose` records exist is the agent's word: what's worth keeping is judgment |
| 9. Automated review: run the reviewers (judges; skill steps 1 to 4, and 5's matching and 6's "what's open" by the matcher) | `Reviewing` | crew starts the reviewers as side calls, the Claude reviewer and Codex when it's on, then their rebuttal rounds ([A review pass](#a-review-pass)). It returns the review, and crew records the `automated_review` and a `finding` for each, before any code changes. The evidence waits for the hand-over | the review's commits and reviewers; every finding has a severity crew knows and only the labels it can carry ([What crew checks](#what-crew-checks-of-a-result)). No findings: the pass ends, with no fixing call |
| 9. Automated review: check, settle and act (changes code; skill steps 5 and 7 and 2 of the workflow) | `AddressingReview`, entered only when the review has findings | session: checks each finding against the code, settles one still split, gives each its verdict, and fixes or settles it. crew records an `outcome` for each | every finding has an outcome in one of implementer.md's forms; a "fixed in" commit is on the branch |
| Automated review 3: clean, again, out of budget, or incomplete | the move out of `AddressingReview` | crew | from the review, finding and outcome records: clean is `AutomatedReview.Clean()`, the Claude reviewer reported and nothing was fixed at must or should fix. The number of reviews in the pass against `AUTO_REVIEWS`. Out of budget hands over with the diagnosis; there's no question ([A review pass](#a-review-pass)) |
| Automated review 4: the summary | work within the move that ends a pass | crew renders `templates/review-comment.md` from the records and posts it when `REVIEW_SUMMARY` is yes | the comment is on the PR (`crew review-summary` already edits one rather than post twice) |
| 10. Hand over | `HandingOver` | crew rewrites the PR body's Evidence from the `evidence` records when they've changed (`gh pr edit`), then runs `crew hand-over`'s checks | they pass, or the refusal goes to the step that settles it, with its reason: evidence that's missing, or names an older head than the branch's own work, to `GatheringEvidence` (the usual route after a step that moved the head), no review recorded at all to `Reviewing`, a raised risk to `SecurityReviewing`. A review that no longer covers the branch refuses nothing: the PR names the fixes it didn't read |
| 10. Mark the PR ready | work within `HandingOver`, first time only | crew: `gh pr ready` when `pr_mode` is ready | the PR isn't a draft |
| 10. The report (and review rounds' 11, restack 7) | the return's summary | crew writes it to the Log | nothing |

### Spike

| implementer.md | State | How it runs | What crew checks |
|---|---|---|---|
| 1. Try the path, within the time box | `Trying` | a new worker session, the task's model; the time box is the call's deadline | nothing is pushed: origin has no branch for it |
| 2. Write the report | work within `Trying` | as above | nothing: the report is the task file's context, and crew doesn't read prose |
| 3–4. Record the conclusion, hand over | the move `Trying.Concluded` | crew records `concluded` from the return | the return has a conclusion; the worktree is clean, as `crew hand-over` checks today |

### Review rounds

| implementer.md | State | How it runs | What crew checks |
|---|---|---|---|
| 1. React 👀 | work within the move out of `WithUser` | crew, through `crew react`'s code | nothing more: it's crew's own call to GitHub |
| 2. Read the rounds and the decisions | work within the round's call | session | nothing |
| 3. A conflict with the base | `MergingBase` | crew merges `origin/<base>`; a clean merge it commits and pushes | conflicted: `Resolving`, then the evidence |
| 4. Red CI | `FixingCI` | session diagnoses and fixes; crew reruns failed jobs once (`gh run rerun --failed`, `gh run watch`) when the return says the branch didn't cause it | a fix has a pushed commit; crew posts `templates/ci-comment.md`, filled from the return, with `crew ci-summary`'s code |
| 5. Address each comment | `Answering` | session | every comment the round lists has a reply in the return, or none has when `REPLY_TO_THREADS` is off (the prompt says which); each change has a pushed commit |
| 5. React 🚀 as work starts | work within `Answering` | the worker runs `crew react` mid-call | the agent's word: it's a courtesy to the reviewer, not a state |
| 6. Commit, push, rerun the evidence | the commits within `Answering` or `FixingCI`, which go on to the hand-over with no automated review; the evidence in `GatheringEvidence`, where the hand-over sends a task whose head moved, and `FixingEvidence` when a check fails | session | as for first-run step 6 |
| 7. Reply | work within the move out of `Answering` | crew posts the return's replies when `REPLY_TO_THREADS` is yes, each tagged with its comment's ID | each reply is on the PR |
| 8. Automated review requested | `Reviewing`, a pass that starts | as in the first run | as in the first run |
| 9. Close proposals | work within `Answering` | session runs `crew set` on its proposals | the agent's word: whether a round did a proposal's work is judgment |
| 10. Tick the rounds and hand over | `HandingOver` | crew | the round is recorded as addressed by the `stepped` record that left it |
| When the user decides a finding | work within `Answering` | session acts on the decision and returns it; crew records a `user_decided` for each | each finding the return names was left for the user |
| Workflow: split proposal, at the end of a pass | work within `Answering`, from the user's comment, then the move `Answering.SplitChosen` | session proposes the pieces in its return and crew posts them as the reply; a later comment choosing them is another round, and crew asks the lead to open them ([A review pass](#a-review-pass)) | each piece's commits are on the branch; the pieces cover the branch's commits |

### Restack and stacked tasks

| implementer.md | State | How it runs | What crew checks |
|---|---|---|---|
| Stacked tasks: the parent moved, before hand-over | work within each `BaseChecked` step | crew | as "Check the base" above |
| Restack 1: run the rebase | `Restacking` | crew, in the worktree, after checking it's clean | the rebase applies; `git log <onto>..HEAD` holds only the task's commits |
| Restack 2: resolve conflicts | `ResolvingRestack` | side session, Sonnet (as today's restack session) | the return's head is pushed and on the new base |
| Restack 3: run the project's checks | work within `ResolvingRestack` only | the conflict's call | the agent's word. A clean rebase by crew runs no checks: CI on the PR runs them, which is a change from today |
| Restack 4: force-push with the lease | work within `Restacking` | crew, with the lease it recorded | origin has the rebased head |
| Restack 5: retarget, record the base | `Retargeting`, or work within `Restacking` | crew: `gh pr edit --base`, `base` | the PR's base is the task's base |
| Restack 6: log, hand over | `HandingOver` | crew | as above |

### When you're blocked

| implementer.md | State | How it runs | What crew checks |
|---|---|---|---|
| 1. Ask with `crew ask` | the move `Asked(step, question)`, from any `Caller` step | the call returns a question; crew records it with `crew ask`'s code | the return has the question and no result |
| 2. Set needs-input | `Blocked` | crew: the status follows from the step | nothing more |
| 3. The answer comes back | `Blocked.Answered` | crew resumes the step the question stopped, with the answer in its prompt | an `answered` record on the question |

### When you stop it

No section of implementer.md has this: today you stop a worker in agent view. Here it's a move of the user's (see [Watching and steering a call](#watching-and-steering-a-call)).

| You | State | How it runs | What crew checks |
|---|---|---|---|
| `crew stop`, or `s` in `crew attach` | the move `Stop(step)`, from any `Caller` step | the driver commits the move, interrupts the call's turn, then ends the call and everything it started | which processes were left, for the reply |
| (nothing) | `Stopped` | nothing restarts it, and its status is needs-input ("stopped by you") | nothing more |
| `crew release`, or `r` | `Stopped.Released` | crew runs the step's call again, resuming the session, with the note on top | nothing |
| `crew followup --now`, or `N` | `Stop(step)`, then `Stopped.Released` | a stop, then a release with the note | as for each |

## The moves

One row per move, with the call the step it enters makes, if any. "Decides" is what picks this move over the step's others.

| Move | From → to | Call the entered step makes | It returns | Decides |
|---|---|---|---|---|
| dispatch | ready → `Implementing` | implementer, session (a new one), the task's model | `Return[Implemented]` | outside: `crew dispatch`'s checks (paused, slots, dependencies, go-ahead), from the ledger |
| dispatch a spike | ready → `Trying` | implementer, session (a new one), the task's model, with a deadline | `Return[Concluded]` | `kind` is spike |
| `Implementing.Implemented` | → `Exhaling` | implementer, session, `/simplify` | `Return[Exhaled]` | a result that passes crew's checks |
| `Asked` | any `Caller` step → `Blocked` | none: crew records the question | | a question in the return, not a result; or crew's own question to the lead at a retry limit. The observer's, the security review's and the reviewers' results aren't a `Return`, so they can't ask |
| `Exhaling.Skipped` | → `CheckingSize` | none | | `PRE_PR_REVIEW` is no |
| `Exhaling.Exhaled` | → `CheckingSize` | none | | a result that passes crew's checks |
| `Conflicted` | any `BaseChecked` step → `Resolving` | implementer, session | `Return[Resolved]` | crew's base check, as the step starts, finds a conflict |
| `CheckingSize.Under` | → `Observing` | casual-observer, side, Sonnet | `Observed` | size within `MAX_PR_LINES`, or 0, or a split answered already |
| `CheckingSize.Over` | → `ProposingSplit` | implementer, session | `Return[SplitPlan]` | size past `MAX_PR_LINES` |
| `ProposingSplit.Proposed` | → `SizeQuestion` | none: crew asks | | a plan that passes crew's checks |
| `SizeQuestion.Split` | → `SplitChosen` | none | | outside: the answer "split as proposed" |
| `SizeQuestion.ReviewAnyway` | → `Observing` | casual-observer, side, Sonnet | `Observed` | outside: either other answer |
| `Observing.Found` | → `AddressingObserver` | implementer, session | `Return[Addressed]` | the observer's return holds findings |
| `Observing.Nothing` | → `SecurityReviewing` | implementer, side, `/security-review`, when the risk is high | `SecurityReviewed` | the observer's return holds no findings |
| `Observing.Skipped` | → `SecurityReviewing` | as above | as above | `PRE_PR_REVIEW` is no |
| `AddressingObserver.Addressed` | → `SecurityReviewing` | as above | as above | every finding taken or declined |
| `SecurityReviewing.Skipped` | → `GatheringEvidence` | implementer, session | `Return[Gathered]` | the risk isn't high |
| `SecurityReviewing.Nothing` | → `GatheringEvidence` | implementer, session | `Return[Gathered]` | the return holds no findings; crew records the `security_review` |
| `SecurityReviewing.Found` | → `AddressingSecurity` | implementer, session | `Return[Addressed]` | the return holds findings; crew records the `security_review` with them before the call |
| `AddressingSecurity.Addressed` | → `GatheringEvidence` | implementer, session | `Return[Gathered]` | every finding taken or declined; crew records what was done about each |
| `GatheringEvidence.AllHeld` | → `OpeningPR` | implementer, session | `Return[PRText]` | every criterion's check held (crew records the evidence); no `pr` yet, and `pr_mode` isn't none |
| `GatheringEvidence.AllHeldNoPR` | → `HandingOver` | none | | every check held; a `pr` already (a refused hand-over, a round, or a task that joined the machine with its PR open), or `pr_mode` none |
| `GatheringEvidence.SomeFailed` | → `FixingEvidence` | implementer, session, with what each failed check showed | `Return[Fixed]` | some criterion's `Held` is false (a user check a `user_check` record allows is `Held`, with its instructions, and isn't sent here); crew records the evidence of those that held |
| `FixingEvidence.Fixed` | → `GatheringEvidence` | implementer, session | `Return[Gathered]` | the return's `Fixed` says the head moved and is pushed, or says what was done with no change; no pass is open, or it has no budget (the fixes no review read are named on the PR) |
| `FixingEvidence.FixedInPass` | → `Reviewing` | reviewer, side; Codex as crew's own process | `Reviewed` | the head moved and is pushed; a pass is open with budget left. A fix that moved nothing goes through `Fixed`, whatever the pass. A start of a pass it isn't: it carries on the open one |
| `OpeningPR.Opened` | → `Reviewing` | reviewer, side; Codex as crew's own process | `Reviewed` | `AUTO_REVIEWS` above 0 and a PR to review: a pass starts |
| `OpeningPR.NoReview` | → `HandingOver` | none | | `AUTO_REVIEWS` is 0 |
| `Reviewing.Found` | → `AddressingReview` | implementer, session | `Return[ReviewAddressed]` | the review holds findings; crew records the review and its findings before the call |
| `Reviewing.Clean` | → `HandingOver` | none: crew records the review and posts the summary | | no findings, and the Claude reviewer reported: the pass ends clean |
| `Reviewing.Incomplete` | → `HandingOver` | none: crew records the review, posts the summary | | no findings, and the Claude reviewer failed after its rerun: the pass ends, third way |
| `AddressingReview.Clean` | → `HandingOver` | none: crew records the outcomes and posts the summary | | `AutomatedReview.Clean()`: the Claude reviewer reported, nothing fixed at must or should fix. The pass ends clean |
| `AddressingReview.ReviewAgain` | → `Reviewing` | reviewer, side; Codex as crew's own process | `Reviewed` | not clean because something was fixed at must or should fix, and the pass has reviews left |
| `AddressingReview.OutOfBudget` | → `HandingOver` | none: crew records the outcomes and the diagnosis and posts the summary | | not clean, and the pass has none left: the pass ends, second way |
| `AddressingReview.Incomplete` | → `HandingOver` | none: crew records the outcomes and posts the summary | | the Claude reviewer failed and nothing was fixed at must or should fix, whatever budget is left: the pass ends, third way. No diagnosis |
| `HandingOver.HandedOver` | → `WithUser` | none | | `crew hand-over`'s checks pass, after crew has brought the PR body's Evidence up to date |
| `HandingOver.RefusedEvidence` | → `GatheringEvidence` | implementer, session, with the refusal | `Return[Gathered]` | they refuse the evidence: a criterion has none, or it names an older head than the branch's own work, as after any step that moved the head. No pass is open then |
| `HandingOver.RefusedNoReview` | → `Reviewing` | reviewer, side; Codex as crew's own process | `Reviewed` | `AUTO_REVIEWS` is above 0 and no automated review is recorded at all (today's `AwaitsAutomatedReview`): a pass starts. A review that no longer covers the branch refuses nothing |
| `HandingOver.RefusedSecurity` | → `SecurityReviewing` | implementer, side, `/security-review`, with the refusal | `SecurityReviewed` | the hand-over raised the risk to high |
| `WithUser.Conflict` | → `MergingBase` | none: crew merges | | outside: GitHub says the PR conflicts (`mergeable`), the task isn't stacked |
| `WithUser.CIRed` | → `FixingCI` | implementer, session | `Return[CIExplained]` | outside: GitHub's checks are red (`ci_state`, then `crew ci-fix`'s read) |
| `WithUser.Comments` | → `Answering` | implementer, session | `Return[Answered]` | outside: a review round from GitHub or the lead (`crew review`) |
| `WithUser.ReviewAsked` | → `Reviewing` | reviewer, side; Codex as crew's own process | `Reviewed` | outside: the user's comment asking for one (`crew review`, or a PR comment): a pass starts, with its budget `AUTO_REVIEWS`, at least 1 |
| `WithUser.ParentMoved` | → `Restacking` | none: crew rebases | | outside: the parent's branch moved or merged (`restackReason`, from git) |
| `WithUser.BaseChanged` | → `Retargeting` | none: crew retargets | | outside: the task's base differs from the PR's (`retargetReason`) |
| `withPR.Merged` | → `Delivered` | none | | outside: GitHub says merged (`pr_state`, from `crew sync`) |
| `once.Abandon` | → `Abandoned` | none | | outside: the lead abandons the task |
| `MergingBase.Clean` | → `HandingOver` | none | | the merge has no conflict |
| `MergingBase.Conflicted` | → `Resolving` | implementer, session | `Return[Resolved]` | it has one |
| `FixingCI.Explained` | → `HandingOver` | none: crew posts the CI comment, and reruns the failed jobs once when the branch didn't cause it | | a return that passes crew's checks |
| `Answering.Answered` | → `HandingOver` | none: crew posts the replies when `REPLY_TO_THREADS` is yes | | a return that passes crew's checks. It goes on to the hand-over with no automated review, as does `FixingCI` |
| `Answering.SplitChosen` | → `SplitChosen` | none: crew asks the lead | | the return says the user's comment chose the pieces proposed on the PR |
| `Restacking.Clean` | → `HandingOver` | none | | the rebase applied |
| `Restacking.Conflicted` | → `ResolvingRestack` | implementer, side session, Sonnet | `Return[Resolved]` | it didn't |
| `ResolvingRestack.Resolved` | → `HandingOver` | none | | the head is pushed and on the new base |
| `Retargeting.Retargeted` | → `HandingOver` | none | | `gh pr edit --base` succeeded |
| `Resolving.Resolved` | → its `Then` | that step's call | that step's return | the head is pushed and on the base |
| `Blocked.Answered` | → its `Then` | that step's call, in the session `sessionFor` picks (a side step's is fresh), with the question and the answer in its prompt | that step's return | outside: an `answered` record |
| `Stop` | any `Caller` step → `Stopped` | none: crew interrupts the running call's turn, then ends the call and everything it started | | outside: `crew stop`, `crew followup --now`, or a key in `crew attach` |
| `Stopped.Released` | → its `Then` | that step's call, resuming the session, with the note on top | that step's return | outside: `crew release`, `crew followup --now`, or a key in `crew attach` |
| `Trying.Concluded` | → `Delivered` | none | | the return has a conclusion; nothing pushed |

Outside moves make no call of their own: crew reads the ledger (an answer, an abandon, a dispatch), GitHub through `crew sync` (a merge, red CI, a conflict, comments), git (a parent that moved) or the driver's socket (a stop, a release). A pause makes no move at all: it ends calls, and the step stays as it was. Nor does a note. `crew followup --now` is two moves, a stop and a release, so the step starts again with the note on top.

No move is started by the worker or by a hook. A worker runs a crew command only for what isn't its step's result: `crew evidence` publishes a file and prints the line the worker places in what a criterion shows; `crew react` 🚀 marks when work on a comment starts; `crew propose`, `crew decide` and `crew set` on its own proposals keep ideas and choices for later. crew decides no move from them. `crew ask` is gone, replaced by the return's question.

## Sessions today, and what each becomes

Every way crew starts, resumes, interrupts or stops a worker session, from the callers of `launchSession`, `relaunch`, `stopJobs`, `stopCrewJobs` and `removeSession`, and from `pauseHook` and `markInterrupted`.

| Today | Where | Becomes |
|---|---|---|
| dispatch, a spike's included: a fresh session with the first-run prompt | `cmdDispatch` → `launchSession` (cmd_dispatch.go) | the move dispatch: `Implementing`'s call, fresh, with an ID crew chose. A spike's: `Trying`'s, where today the worker branches at first-run step 3 |
| followup with a note from the lead | `followup` → `relaunch`; refused while the worker is busy, which tells the lead to SendMessage it instead | not a move, and never refused for a busy worker. `crew followup` hands the note to the driver over its socket. While a call runs, the driver sends the note into it and records that it did, once the call takes it in (L13); with `--now`, it stops the call and releases it with the note, so the step's call runs again with the note on top. Otherwise the note waits for the step's next call, at the top of its prompt. The `followed_up` record crew writes today gains the note's text and the call it reached, or says it waits. When the task is in `WithUser` the note is a round from the lead: `WithUser.Comments`, as `crew review` is. When it's `Blocked`, an answer comes through `crew answer`, not a note |
| attaching to a worker | `crew attach` → `claude attach <job>` (`syscall.Exec`); agent view | crew's own live view of the call, from its run file and `drive.log`, with keys that send the driver commands: stop, release, a note, a note now (see [Watching and steering a call](#watching-and-steering-a-call)). No take-over |
| stopping a worker by hand | Ctrl-C or stop in agent view, or `claude stop`; crew doesn't know | `crew stop`: the move `Stop`, which ends the call and everything it started, and which nothing undoes but `crew release` |
| a review round: comments | `forWorker` → `crew followup` | `WithUser.Comments` → `Answering` |
| a review round: red CI | `crew ci-fix`, then followup | `WithUser.CIRed` → `FixingCI` |
| a review round: a conflict | `crew catch-up`, then followup | `WithUser.Conflict` → `MergingBase`; a session only on a real conflict |
| a review round from `crew review` | the lead, then followup | `WithUser.Comments`, the comments being the lead's |
| automated review requested | a round line, then followup | `WithUser.ReviewAsked` → `Reviewing` |
| a nudge: turn ended mid-task | `forWorker`'s `stalled` → `crew nudge` → `followup` | goes. A call always ends with a return; one that fails crew's checks is called again, in the same step, with what was missing (see [What crew checks](#what-crew-checks-of-a-result)) |
| a carry-on after a pause | `interrupted` → followup with `carryOn` | not a move: the step's call ran short, its `call_ended` says so, and the same step's call runs again once the pause ends |
| a task moved here | `movedHere` → `followup --fresh` with a note | not a move: `sessionFor` starts the next worker call afresh, because the newest `called` record names another host |
| a fresh session for a changed model, effort or settings | `relaunch`'s `changedSince` | not a move: `sessionFor`, when the `called` record's model, effort or fingerprint differs |
| a fresh session after a cold resume | `coldResume` | not a move: `sessionFor`, from the last `call_ended`'s time and context size |
| a resume that fails, started again fresh; a resume that started a copy | `relaunch` (sessions.go) | not a move: a same-session call that can't resume runs fresh with the picking-up prompt, and its `called` record says so. A copy shouldn't happen with `-p --resume` (L3) |
| a fresh session after a restack session | `followup`'s `afterRestack` | goes: `ResolvingRestack` runs in a side session, so the next worker call resumes the worker's own |
| a restack | `crew restack` → `startRestack` → `relaunch`, fresh, Sonnet | `WithUser.ParentMoved` → `Restacking`, crew's; a session only for `Restacking.Conflicted`, a side one |
| a retarget | the same, with the retarget in the note | `WithUser.BaseChanged` → `Retargeting`, crew's alone |
| a split answer | the answer, then followup | `SizeQuestion`'s moves; at the end of a pass there is no question, and the user's comment on the PR is a round for `Answering` ([A review pass](#a-review-pass)) |
| a pause | `pause` → `markPaused` (busy sessions `interrupted`), `waitForTurnsToEnd`, then `stopSessions` → `stopJobs`; with `--force`, no wait, and `endBackgroundWork` | drivers start no call while the mark is there. `crew pause` tells each driver over its socket, so it doesn't wait for its next read of the ledger. The driver sends its running call a message to wrap up (L13), gives it `WRAP_UP_SECONDS` (none with `--force`), then interrupts it and ends it as a stop does, background work included. A call whose driver died is ended by the next driver, which a pause doesn't stop from doing that (see [Stops partway](#stops-partway)). Its `call_ended` says `cut_short`. |
| the pause hook | `pauseHook`, a PostToolUse hook in worker settings | goes: the driver's wrap-up message replaces it (L13): see [Other hooks](#other-hooks) |
| the `interrupted` key | `pauseHook` sets it through `markInterrupted`; `markPaused` and `stopSessions` set it too | goes: `call_ended` with `cut_short` replaces it |
| stand-down and host down | `standDown`, `hostDown` → `stopCrewJobs` | stop every driver on this host (over its socket, or SIGTERM to the pid in each held lock's file that says `drive`), and each driver ends its call first; then end each call whose driver had died, as the next driver would. A call that won't stop fails the stand-down before the services go off, so the next tick tries again, as `standDown` does today. Each call's `call_ended` says `cut_short`. The host that takes over sees calls named for another host, and runs them again fresh |
| a session refused because it's busy | `closeSession` | the driver lock: one call per task at a time |
| the old job removed when a fresh one starts | `launchSession` → `removeSession` | goes: `-p` leaves no job to remove |
| cleanup of a merged or done task | `crew cleanup` → `removeSession`, then the worktree | the worktree and the task's run files go; there's no job to stop |
| a goal lead | `cmd_goal.go`: its start, followups, `retireGoal` | out of scope. The same machine could run a goal lead's steps later; until then it keeps `--bg` |

## Facts

Every fact a move is decided from today, built from what `tickTask` (with `movedHere` and `prMayHaveNewComments`), `forWorker`, `followup`, `stalled`, `cmdNudge`, `startRestack`, `cmdDispatch` and `pause` read. No new front-matter key, and crew writes no copy of a recorded fact into the task file. Front-matter keys that aren't the worker's state stay where goal 002 leaves them, read through their accessors, until the proposal "Task files hold only context" retires front matter.

### Statuses

| Status | Today | In the design |
|---|---|---|
| draft, ready | `status` records, the lead's | the same: they come before the machine |
| working | `status` record, from dispatch, followup, restack | worked out from the step: any first-run step, `Trying`, `Resolving` before hand-over |
| needs-input | `status` record, from the worker or tick's "waiting on you" | worked out: `Blocked`, `SizeQuestion`, `SplitChosen`, and `Stopped` ("stopped by you") |
| pr-open | `status` record, from `crew hand-over` | worked out: `WithUser` |
| addressing-feedback | `status` record, from followup | worked out: any step after the first hand-over but `WithUser` and the questions |
| merged | `status` record, from `crew sync` | worked out: `Delivered`, from a merge |
| done | `status` record, from a spike's hand-over | worked out: `Delivered`, from `Trying` |
| abandoned | `status` record, the lead's | the lead's `status` record, which is also the move `Abandon` |

`Status()` reads the newest of the lead's `status` records and the `stepped` records. For a task in the machine, no command writes a `status` record, so there is one place each status comes from.

### Keys and other facts

| Fact | Read today by | Record that holds it | Decides |
|---|---|---|---|
| `kind` | dispatch (the spike branch is the worker's) | front matter, the brief's | dispatch → `Implementing` or `Trying`; a fix's checks in `Implementing` |
| `risk` | the worker, through `crew config` | front matter, the brief's | `SecurityReviewing.Skipped` |
| `pre_pr_review` | the worker, through `crew config` | front matter, the brief's | `Exhaling.Skipped`, `Observing.Skipped` |
| `pr_mode` | the worker | front matter, the brief's | `GatheringEvidence.AllHeldNoPR` when none, so `OpeningPR` never runs; `gh pr ready` at the first hand-over |
| `auto_review` | the worker, through `crew config` | front matter, the lead's | the reviews a pass may run (`AUTO_REVIEWS`): `AddressingReview.ReviewAgain` or `OutOfBudget`, `FixingEvidence.FixedInPass`, `OpeningPR.NoReview` |
| `model` | `launchWorker`, `changedSince` | front matter, the brief's | a worker call's model |
| `effort` | `launchWorker`, `changedSince` | front matter, the brief's | a worker call's effort |
| `worker_model` | `changedSince` | the newest worker `called` record | a fresh call when the task's `model` differs |
| `worker_effort` | `changedSince` | the newest worker `called` record | a fresh call when the task's `effort` differs |
| `worker_fingerprint` | `changedSince`, `afterRestack` | the newest worker `called` record | a fresh call when the agent or settings changed |
| `worker_job` | `tickTask`, `forWorker`, `followup`, `startRestack`, `Dispatched`, `movedHere` | retired: `-p` has no job | |
| `worker_session` | `stalled`'s transcript, `coldResume`, `relaunch` | the newest worker `called` record | the session a same-session call resumes |
| `worker_name` | `launchSession` | the `called` record | the session's name |
| `worktree` | everywhere a session starts; `movedHere` | front matter, as today | where calls and crew's git work run |
| the host a session runs on | `movedHere` (a worktree not here, a job not listed) | the newest `called` record's host | a fresh call when another host made the last one |
| `branch` | restacks, hand-over, dispatch | front matter, as today | the branch crew checks and pushes |
| `base` | restacks, hand-over, dispatch | front matter; crew writes it itself after a restack | `BaseChecked`'s check, `BaseChanged` |
| `base_sha` | `restackReason`, `restackTarget` | front matter, crew's, as today | `ParentMoved` |
| `earlier_base_shas` | `restackTarget` | front matter, crew's, as today | where a restack cuts |
| `restack_sent` | `forWorker` | retired: the `stepped` record into `Restacking` holds its target | no restack onto the same target twice |
| `retarget_sent` | `forWorker` | retired: the `stepped` record into `Retargeting` holds its base | no retarget to the same base twice |
| `depends_on` | `tickDispatches`, `dispatchChecks` | front matter, as today | dispatch |
| `go_ahead` | `dispatchChecks` | front matter, as today | dispatch |
| `goal` | `tickDispatches`, `dispatchChecks` | front matter, as today | dispatch (a goal's slots) |
| `pr` | everything after the PR | front matter, written by crew at `OpeningPR` (today the worker sets it) | the `withPR` steps; which move leaves `GatheringEvidence` |
| `pr_state` | `tickTask`, `crew sync` | front matter, `crew sync`'s read of GitHub | `Merged` |
| `pr_base` | `retargetReason` | front matter, `crew sync`'s read | `BaseChanged` |
| `ci_state` | `tickTask` (`crew ci-fix`) | front matter, `crew sync`'s read | `CIRed` |
| CI rounds the branch caused | `tickTask` (`redCIRounds`, `ciFixes`) and `crew ci-fix`'s limit | the round records goal 002 adds, with the worker's word (`ci_cause`) recorded by `crew ci-summary`'s code, which crew runs from the return's `BranchCaused` | `CIRed`, or `crew ci-fix`'s question to the user past the limit, as today |
| `mergeable` | `tickTask` (`crew catch-up`) | front matter, `crew sync`'s read | `Conflict` |
| `merge_state` | `crew ci-fix`, `crew catch-up` | front matter, `crew sync`'s read | `Conflict`, and whether CI is red or only pending |
| `pr_updated` | `prMayHaveNewComments` | front matter, `crew sync`'s read | whether `crew feedback` reads the PR |
| `feedback_since` | `prMayHaveNewComments` | front matter, `crew feedback`'s | the same |
| `review_rounds` | `forWorker`, `followup` | the round records goal 002 adds (177, 179) | `Comments`, `CIRed`, `Conflict`, `ReviewAsked` |
| `last_round_sent` | `forWorker`, `followup` | retired: the `stepped` record into `Answering`, `FixingCI`, `MergingBase` or `Reviewing` that names the round | no round sent twice |
| `interrupted` | `forWorker`, `followup` | retired: `call_ended` with `cut_short` | the step's call runs again after a pause |
| `report_sent` | `cmd_goal.go` (a goal lead's) | as today | out of scope |
| open questions | `tickTask`, `stalled`, `followup` | `question` and `answered` records | `Blocked.Answered`, the question steps |
| nudged without progress | `cmdNudge` (`NudgedWithoutProgress`) | retired with the nudge; `nudged` records stay readable as history | |
| how many times a step's call has run | (nothing today) | the `called` records since the step's `stepped` | the retry limit |
| handed over at least once | `HandedOver` (the status history) | the first `stepped` record into `WithUser`, or the status history for a task handed over before the machine | `BaseChecked`'s rebase-or-merge rule; `gh pr ready` once |
| paused | `refuseIfPaused`, `markPaused` | the mark file `projects/<p>/paused`, as today | no call starts |
| evidence | `crew hand-over` | `evidence` records (goal 002), which crew writes from `GatheringEvidence`'s return, for the criteria whose check held | `GatheringEvidence`'s moves, `HandingOver` |
| user checks | `crew hand-over` | `user_check` records | the same |
| automated reviews, findings, outcomes | `crew hand-over`, the worker | `automated_review`, `finding` records, which crew writes from `Reviewing`'s return, and `outcome` records, from `AddressingReview`'s | `Reviewing`'s moves, `AddressingReview`'s, and whether a pass is open (the `stepped` records that start and end a pass) |
| security review | `crew hand-over` | `security_review` records, which crew writes from `SecurityReviewing`'s return, and what was done about each from `AddressingSecurity`'s | `SecurityReviewing`'s moves, `HandingOver` |

### Liveness

| Fact | Read today | In the design |
|---|---|---|
| a worker is busy (`busy()`: working and mid-turn, or waiting) | `claude agents --json` | a `called` record with no `call_ended`, whose run file has no `TurnEnded` yet and whose driver lock is held |
| its turn ended (`turn_duration`) | the transcript | a `TurnEnded` read from the run file (Claude Code's `result` line, unless it's empty) |
| it waits on background work (`readBackground`) | the transcript's task notifications | the newest `Background` event read from the run file (Claude Code's `background_tasks_changed`, L15). The driver closes the call's stdin only once nothing runs, and `-p` waits for its background work before it exits (L5) |
| a task the user stopped | (nothing today) | `Stopped`, with a `call_ended` `stopped`; `crew status` shows "stopped by you" |
| quiet for `stallAfter` | the transcript | goes with the nudge. A call past its step's deadline is ended and run again once |
| resume or fresh (`coldResume`: idle past `cacheLife` with 100k+ of context) | `claude agents` and the transcript | `Agent.Cold`, given the time since the last `call_ended` and its `Usage.Context`: the last request's, which Claude Code's implementation reads from the last result's `usage.iterations[-1]` (L1) |
| workers running, for `MAX_WORKERS` | `runningWorkers(c.agents())` | tasks with a call running, from the records. Still a soft limit (project memory) |

## Where a task is

Three record kinds, written only by crew, in the task's records file like the others:

```go
// Stepped: the task entered a step. Written by the move, in the same commit as
// the records the move's own work wrote. Its time is "since when".
type Stepped struct {
	Step  string `json:"step"`            // the Step's Name()
	Move  string `json:"move"`            // the method that made it: "Implemented"
	Round int    `json:"round,omitempty"` // the round the move took up
	Head  string `json:"head,omitempty"`  // the branch's head when the move was made, in full
	Why   string `json:"why,omitempty"`   // a refusal's reason, for the step it sends back to
	// The step's own fields (a review's number, a restack's target, the step a
	// Resolving or Blocked goes back to), as the step marshals them. load reads
	// them back through the step's type, a nested step through load again.
	Data json.RawMessage `json:"data,omitempty"`
}

// Called: crew is about to start a call. Written and committed before the
// process starts, so a session is on record before there is one.
type Called struct {
	Call        string `json:"call"` // its ID; also the run file's name
	Step        string `json:"step"` // the stepped record's ID
	Role        string `json:"role"` // agent.Role
	Session     string `json:"session"`
	Fresh       bool   `json:"fresh"`
	Worker      bool   `json:"worker"` // the task's worker session, which later calls resume
	Model       string `json:"model"`
	Effort      string `json:"effort,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Host        string `json:"host"`
}

// CallEnded: how a call ended, and what it cost.
type CallEnded struct {
	Call    string          `json:"call"`
	Outcome string          `json:"outcome"` // returned, refused, cut_short, failed, timed_out, stopped
	Why     string          `json:"why,omitempty"`
	Turns   int             `json:"turns"`
	Usage   agent.Usage     `json:"usage"`            // its tokens, its last request's context, its cost in dollars
	Exited  bool            `json:"exited,omitempty"` // its process exited normally, so a resume restores its spend
	Result  json.RawMessage `json:"result,omitempty"` // the return, once crew's checks pass
}
```

What each gives:

- **The step a task is in:** its newest `stepped` record. **Since when:** that record's `at`. `crew status` shows both, with the call running if there is one ("reviewing, review 2, call running 6 min") — 220's objective.
- **Every session and call each step made:** the `called` records whose `step` is that step's `stepped` ID. A session is on record before it starts (item 13). Subagents a call runs (`/simplify`'s agents) have their transcripts under the session's `subagents` folder; the `call_ended`'s usage includes theirs, since Claude Code's `modelUsage` and `total_cost_usd` count them, though its `usage` field doesn't (L8).
- **Costs per step:** the `Usage.Dollars` of the step's `call_ended` records, added up. They come from Claude Code's `total_cost_usd` ([How a call runs](#how-a-call-runs)) — 076's objective, and what 075 compares against value.
- **What a step yielded:** the records its work wrote (findings, outcomes, evidence), and the return kept in its `call_ended`. The exhale's and the observer's raised and taken come from `Exhaled` and `Addressed` there, after crew's checks have held them to the commits: 083's objective.

### A worked example

Task `301-example` (risk low, pre-PR review on, `AUTO_REVIEWS` 2, `pr_mode` ready, `REPLY_TO_THREADS` yes), through its first run and one review round. Each line is a record in `301-example.records.jsonl`, shortened: `id` and `by` left out, times in UTC.

```jsonl
{"at":"09:00","status":{"to":"ready"}}
{"at":"09:02","stepped":{"step":"implementing","move":"dispatch"}}                        # s1
{"at":"09:02","called":{"call":"c1","step":"s1","role":"implementer","session":"7f3a…","fresh":true,"worker":true,"model":"opus","host":"tower"}}
{"at":"09:41","call_ended":{"call":"c1","outcome":"returned","turns":96,"usage":{"context":131000,"dollars":4.10, …}}}
{"at":"09:41","stepped":{"step":"exhaling","move":"Implemented"}}                         # s2
{"at":"09:41","called":{"call":"c2","step":"s2","role":"implementer","session":"7f3a…","worker":true,"model":"opus","host":"tower"}}
{"at":"09:48","call_ended":{"call":"c2","outcome":"returned","turns":9,"usage":{"dollars":0.61, …}}}
{"at":"09:48","stepped":{"step":"checking-size","move":"Exhaled"}}                        # s3
{"at":"09:48","stepped":{"step":"observing","move":"Under"}}                              # s4
{"at":"09:48","called":{"call":"c3","step":"s4","role":"casual-observer","session":"a91c…","fresh":true,"model":"light","host":"tower"}}
{"at":"09:51","call_ended":{"call":"c3","outcome":"returned","turns":14,"usage":{"dollars":0.12, …}}}
{"at":"09:51","stepped":{"step":"addressing-observer","move":"Found"}}                    # s5: the observer found something
{"at":"09:51","called":{"call":"c4","step":"s5","session":"7f3a…","worker":true, …}}
{"at":"09:58","call_ended":{"call":"c4","outcome":"returned", …}}
{"at":"09:58","stepped":{"step":"security-reviewing","move":"Addressed"}}                 # s6
{"at":"09:58","stepped":{"step":"gathering-evidence","move":"Skipped"}}                   # s7: the risk isn't high
{"at":"09:58","called":{"call":"c5","step":"s7","session":"7f3a…","worker":true, …}}
{"at":"10:10","call_ended":{"call":"c5","outcome":"returned", …}}
{"at":"10:10","evidence":{"criterion":1,"commit":"4be21c0", …}}                           # crew's, from the return
{"at":"10:10","evidence":{"criterion":2,"commit":"4be21c0", …}}
{"at":"10:10","stepped":{"step":"opening-pr","move":"AllHeld"}}                           # s8
{"at":"10:10","called":{"call":"c6","step":"s8","session":"7f3a…","worker":true, …}}
{"at":"10:11","call_ended":{"call":"c6","outcome":"returned", …}}                         # crew opens the PR, sets pr
{"at":"10:11","stepped":{"step":"reviewing","move":"Opened","data":{"Review":1}}}         # s9: a pass starts
{"at":"10:11","called":{"call":"c7","step":"s9","role":"reviewer","session":"d3e1…","fresh":true,"model":"opus","host":"tower"}}   # a side call
{"at":"10:30","call_ended":{"call":"c7","outcome":"returned", …}}
{"at":"10:30","automated_review":{"number":1, …}}                                         # crew's, from the return: before any fix
{"at":"10:30","finding":{"review":1,"n":1,"severity":"should fix", …}}
{"at":"10:30","stepped":{"step":"addressing-review","move":"Found","data":{"Review":1}}}  # s10
{"at":"10:30","called":{"call":"c8","step":"s10","session":"7f3a…","worker":true, …}}
{"at":"10:38","call_ended":{"call":"c8","outcome":"returned", …}}
{"at":"10:38","outcome":{"finding":"1.1","outcome":"fixed in 9d0e5a1"}}                  # crew's, from the return
{"at":"10:38","stepped":{"step":"reviewing","move":"ReviewAgain","data":{"Review":2}}}    # s11
{"at":"10:38","called":{"call":"c9","step":"s11","role":"reviewer","session":"41b8…","fresh":true, …}}
{"at":"10:53","call_ended":{"call":"c9","outcome":"returned", …}}
{"at":"10:53","automated_review":{"number":2, …}}                                         # no findings: crew posts the summary
{"at":"10:53","stepped":{"step":"handing-over","move":"Clean"}}                           # s12: the pass ends clean
{"at":"10:53","stepped":{"step":"gathering-evidence","move":"RefusedEvidence"}}           # s13: the evidence names 4be21c0, before the fix
{"at":"10:53","called":{"call":"c10","step":"s13","session":"7f3a…","worker":true, …}}
{"at":"11:01","call_ended":{"call":"c10","outcome":"returned","usage":{"context":145000, …}}}
{"at":"11:01","evidence":{"criterion":1,"commit":"9d0e5a1", …}}
{"at":"11:01","evidence":{"criterion":2,"commit":"9d0e5a1", …}}
{"at":"11:01","stepped":{"step":"handing-over","move":"AllHeldNoPR"}}                     # s14
{"at":"11:01","stepped":{"step":"with-user","move":"HandedOver"}}                         # s15; crew ran gh pr ready
```

That afternoon the user leaves two comments, and `crew feedback` records round 1.

```jsonl
{"at":"14:20","round":{"n":1,"comments":["c-881","c-882"], …}}                            # goal 002's round record
{"at":"14:21","stepped":{"step":"answering","move":"Comments","round":1}}                 # s16; crew reacted 👀
{"at":"14:21","called":{"call":"c11","step":"s16","session":"b2d4…","fresh":true,"worker":true, …}}  # cold: see below
{"at":"14:33","call_ended":{"call":"c11","outcome":"returned", …}}                        # crew posts the two replies
{"at":"14:33","stepped":{"step":"handing-over","move":"Answered","round":1}}              # s17
{"at":"14:33","stepped":{"step":"gathering-evidence","move":"RefusedEvidence"}}           # s18: the change moved the head
{"at":"14:33","called":{"call":"c12","step":"s18","session":"b2d4…","worker":true, …}}
{"at":"14:40","call_ended":{"call":"c12","outcome":"returned", …}}
{"at":"14:40","evidence":{"criterion":1,"commit":"e27f9b3", …}}
{"at":"14:40","evidence":{"criterion":2,"commit":"e27f9b3", …}}
{"at":"14:40","stepped":{"step":"handing-over","move":"AllHeldNoPR"}}                     # s19
{"at":"14:40","stepped":{"step":"with-user","move":"HandedOver"}}                         # s20
```

From these records alone:

- At 10:20 the task was "reviewing, review 1, since 10:11, call c7 running".
- Its first run made 10 calls in 4 sessions, 7 of them in the worker's. The two reviews were side calls (c7 and c9), so they added no boundary to the worker's session; the fix cost c8, and the evidence on the fixed head cost c10.
- Round 1 was sent at 14:21 (the `stepped` record that names it) and done at 14:40.
- c11 started a fresh worker session, by `sessionFor`'s cold rule: the last call ended 3 h 20 min earlier, past `cacheLife`, with 145k of context at its last request.

## What crew checks of a result

One row per step that makes a call, and one for the rest. "Checks" is what crew sees for itself; "on the agent's word" is what it can't, and why.

| Step | crew checks | On the agent's word, and why |
|---|---|---|
| every call | the return decodes into its type; exactly one of result and question; the worktree is clean; every commit it names is on origin | |
| `Implementing` | the head the return names is origin's; for a fix, a test commit before the fix commit | that the pinned tests passed and the fix's test failed first, and that the project's checks pass: what they are and how to run them is the project's AGENTS.md, which crew doesn't parse. CI checks the PR later. Reading, setup and the plan leave nothing to check |
| `Exhaling` | clean and pushed; `Taken` > 0 means a new commit | `Raised` and `Kept`: `/simplify`'s changes that were reverted leave no trace |
| `ProposingSplit` | each piece's commits are on the branch; the pieces cover the branch's commits | that each piece is one concern: judgment |
| `Observing` | the return decodes; findings or none picks the move | the findings: they're the observer's reading |
| `AddressingObserver` | each finding is taken or declined; a taken one moved the head | that a declined finding's reason is right: the user reads the reasons in the PR |
| `SecurityReviewing` | the return decodes; findings or none picks the move; the `security_review` record is written from it before any fix | its content |
| `AddressingSecurity` | each finding is taken or declined; a taken one moved the head | that a declined finding's reason is right: the user reads the reasons in the PR |
| `GatheringEvidence` | an item per criterion, naming a commit that holds the branch's own work as it is now, and `Held` for each; a user check only where a `user_check` record allows one; the worktree is clean and the head hasn't moved (it never commits) | that the output is what the command printed, and that `Held` is true: crew doesn't rerun checks. The PR shows the output for the user to judge |
| `FixingEvidence` | the worktree is clean, and the head is pushed; a head that didn't move needs a `Summary` saying what was done instead (a service restarted, say) | that the fix makes the check hold: `GatheringEvidence` runs it again |
| `OpeningPR` | each field present | the text: crew assembles the body around it |
| `Reviewing` | the review read up to the head the call started on, from the fork point or the last review's head; its reviewers are ones crew knows, and whether the Claude reviewer reported; every finding has a severity crew knows and only the labels it can carry (the checks `crew finding` makes today). It changes nothing, so the head hasn't moved and the worktree is clean | the findings: they're the reviewers' reading |
| `AddressingReview` | every finding of the review has an outcome in one of implementer.md's forms and a verdict (the checks `crew outcome` makes today); a "fixed in" commit is on the branch; the call that follows the pass's last review, and fixed at must or should fix, has a diagnosis | that a fix fixes its finding, which the next review reads; and the diagnosis's content |
| `FixingCI` | a fix moved the head; after a rerun, the checks' state from GitHub | `BranchCaused`: the diagnosis is judgment. A wrong "not the branch" costs one rerun, and CI fails again, so it can't hide a defect |
| `Answering` | a reply for every comment in the round, or none when `REPLY_TO_THREADS` is off; each decision names a finding left for the user; a `Split`'s pieces are on the branch and cover its commits | that each reply is right; `crew react` 🚀 sent as work started |
| `Resolving`, `ResolvingRestack` | the head is on the base and pushed; no conflict markers in the diff | that the resolution keeps both sides' behaviour: the evidence gathered before the hand-over and CI check it |
| `Trying` | nothing pushed; the worktree clean; a conclusion | the report and the conclusion: a spike's answer is its judgment |
| no call: crew's own (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver`) and the waits (`WithUser`, `SizeQuestion`, `Blocked`, `Stopped`, `SplitChosen`); `Delivered` and `Abandoned` end the task | no agent's result: crew reads what its own git and GitHub work did, and a wait reads the record that ends it | nothing |

A return that fails a check isn't a move, and crew records nothing from it: not the evidence, nor the review or any of its findings. crew records `call_ended` with `refused` and the reasons, all of them at once, and calls again in the same session: "Your last call returned X, but Y. Do Z, then return." After three refused returns in a step (`called` records since its `stepped`; the counts here are a sketch), crew asks the lead instead, and the task is `Blocked` with the step as its `Then`. Each refused hand-over enters a new step and so restarts that count, so crew counts them apart: the `stepped` records out of `HandingOver` with a `Refused…` move since the last `HandedOver` or answered question. At the third, crew makes the refusal's move as usual, then asks the lead from the step it leads to, before that step's call: `Asked(GatheringEvidence{}, q)` for an evidence refusal. The answer resumes that step, with the refusal and the answer in its prompt, and starts the count again. 078 found background workers act well on a refusal: none of about 100 refused calls was retried as it was, and none ended the turn.

## Stops partway

For each kind of move, what happens when the call or crew stops partway (a pause, a crash, a usage limit), and how crew carries on so the move happens once.

The driver commits twice for each call: `called`, before the process starts; then, after the call and the step's own work on GitHub, `call_ended`, the records of that work and the next `stepped`, together. A tick that finds a task whose newest `called` has no `call_ended` looks at its run file:

| What the tick finds | What it means | What crew does |
|---|---|---|
| a return in the run file (a `TurnEnded`, read with `Agent.Read`) | the call ended; crew stopped before it committed the move | reads it and makes the move, work and all |
| no return, the driver lock held | the call is running, and its driver waits for it | nothing |
| no return, the lock free | the driver died, and its call died with it or still runs | a new driver, holding the lock, ends the call's group (`Group.End`): it finds the group by the name the `called` record gives, so it needs no pid. `End` returns what still runs after its SIGKILL, or that it couldn't list the processes. While anything does, the driver records nothing and starts no call: it exits, and the next tick tries again. Once nothing runs there, `call_ended` `cut_short`; the step's call runs again, resuming the same session with "your last call was cut short; carry on from the branch and the task file" |
| a return with a `UsageLimit` | the call hit a limit | `call_ended` `failed`, with the time the limit lifts if the return says it; no call starts for the project until then |
| a `called` from another host | the task moved here | `call_ended` `cut_short`, by this host; the next call is fresh |
| the task `Stopped`, its newest `called` with no `call_ended`, the lock free | the driver died after it committed the stop, before the call was ended | a new driver, as for one that died: it ends the call's group and records `call_ended` `stopped`. It makes no move, so the task stays `Stopped` |

A driver that dies mid-call closes the call's stdin with it. The call finishes its turn, waits for its background work and then exits (L17), so its return usually reaches the run file and the first row applies; if it exits without one, the third does. A note the driver sent counts as delivered only if the run file holds its `Taken`; otherwise the next driver puts it in the next call's prompt, so a note is never lost and never sent twice.

So only one call runs a task at a time: a new driver starts a call only once the old one is gone. The tick starts that driver even while the project is paused, or the task is `Stopped`; it ends the call and starts none.

Crew may have died after some of the step's work on GitHub, so the next driver may do it again. Every piece of it is safe to run twice:

| Move's work | Why running it twice is safe |
|---|---|
| reactions | GitHub keeps one reaction of each kind per person |
| replies | crew tags each reply with its comment's ID and looks for the tag on the PR before posting. Today's `crew reply` does neither (one tag for every reply, posted unconditionally), so item 6b adds both |
| the review summary | `crew review-summary` edits the pass's comment rather than post another |
| the PR body's Evidence | it's written whole from the records, so a second write changes nothing |
| the CI comment | one per sha: crew looks for its own on that sha first |
| opening the PR | `gh pr list --head <branch>` first; an open PR is recorded, not opened again |
| `gh pr ready`, `gh pr edit --base` | the same state twice is no change |
| a crew rebase or merge | it starts from origin's branch and the recorded lease; a push refused because origin moved stops the move, and the next tick sees why |
| rerunning CI | crew reruns a run's failed jobs only while the run is on its first attempt (`gh run view --json attempt`), so at most once per run |
| the records | a move's records, its `call_ended` and its `stepped` are one commit, written together or not at all. That includes the evidence, the review and its outcomes a call returned |

Per kind of move:

| Moves | Pause | Crash of the call | Crash of crew | Usage limit |
|---|---|---|---|---|
| a worker call (`Implementing`, `Exhaling`, `AddressingObserver`, `AddressingSecurity`, `GatheringEvidence`, `FixingEvidence`, `OpeningPR`, `AddressingReview`, `FixingCI`, `Answering`, `ProposingSplit`, `Resolving`, `Trying`) | the driver asks the call to wrap up; after `WRAP_UP_SECONDS` crew ends it: `cut_short`; after the resume the same step's call runs again in the same session | `cut_short`, then the same | the next tick reads the run file | `failed`, the step waits for the limit, then the same |
| a side call (`Observing`, `SecurityReviewing`, `Reviewing`, `ResolvingRestack`) | the same, but a cut-short side call simply runs again fresh: the observer is cheap (58k weighted median), a restack's conflict starts again from origin, and a review's reviewers run again before anything is recorded (a median 287k, about 2% of reviews) | the same | the same | the same |
| crew's own (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver`) | crew finishes the move it's making: none waits on a model, and each takes seconds | | the next driver makes the move again: each starts from origin and the records | |
| outside moves (dispatch, answer, merge, abandon, round) | dispatch waits; the rest are recorded and made after the resume | | the record that triggers them is still there, so the next tick sees it again | |

**A fixing call that dies partway loses no finding and reviews nothing twice.** A judging step's move is made, with its records (the review, its findings, the `security_review`, the evidence that held), before the fixing step's call starts. If `AddressingReview`, `AddressingObserver`, `AddressingSecurity` or `FixingEvidence` is cut short, crashes or hits a usage limit, the findings or failed criteria are on record, and the same step's call runs again with them in its prompt and "your last call was cut short": it carries on from the branch (a commit it pushed is a "fixed in" it can see). The reviewers don't run again, and no review is recorded twice. Only a review cut short itself, before its move, starts again: its reviewers run again, as for any side call. A finding crew has recorded and an outcome not yet recorded is the normal state of a task in `AddressingReview`.

A merge or abandon while a call runs: the driver, which reads the ledger while it waits, ends the call (`cut_short`) and makes the move; if the driver had died, the next one does. An abandoned task's call isn't resumed. A merge or abandon of a `Stopped` task runs no call, so it only makes the move.

A stop or a release is a move like the others: one commit, made by whoever holds the driver lock. The driver commits `Stopped` before it interrupts the call, so a crash between the two leaves a task nothing restarts, and the next driver ends the call (the row above).

## Migration plan

The goal's items in dispatch order. It waits on goal 002, whose records (rounds, reviews, evidence, questions) the steps' checks read. Sizes are rough, against `MAX_PR_LINES` (1000).

One release cuts over (Isaac, 2026-12-02: "Move fast, break things!"). The driver takes over dispatch and every round, and the old path goes in the same release: there's no period where both run, no marker for a task on the old path, and no code to adopt one. The upgrade is planned instead ([below](#the-upgrade)). Clean restacks ship first, on their own, because they save money now.

**Main stays releasable.** Items 3a to 8 merge to main before the cutover, but nothing a user or a tick runs reaches them: they register no command, hook or setting, and write no record outside their tests. The one exception is `crew doctor`'s live checks (3c), which a user does reach: they make no move and write no record, so they change no decision. A release cut from main meanwhile behaves as the one before it, so crew still decides from what it read before, as project memory asks. Items 9a, 9b, 10a and 10b are the cutover's fact group, the code that writes the new records, its migration and the code that reads them, and go in the next release together. The cost is code that runs only in tests on main for as long as items 3a to 8 take, so they go back to back.

| # | Item | Objective | Size | Migrations |
|---|---|---|---|---|
| 1 | Clean restacks by crew | a clean restack or retarget runs no model session: crew rebases, pushes with the lease, retargets and sets `base`. A conflict still starts today's fresh Sonnet restack session (167, review-plan item 5). Since crew leaves the worker's fingerprint as it was, the next round resumes the worker's session rather than starting fresh (`afterRestack`), so most fresh pick-ups after a restack go too | ~600 | none: `restack_sent` and `retarget_sent` keep their meaning |
| 2 | Spike: `claude -p` for worker calls | run L1 to L5 and L11 to L17 below, one real call each, with the call in a systemd scope; say whether the agent connection and `crew attach` work as designed, and measure one run of the contract's checks on Haiku | no PR | none |
| 3a | The agent connection | package `agent`: the interface, its events, returns and errors, the contract's checks, and `agenttest.Fake`, which passes them | ~600 | none |
| 3b | Process groups | package `proc`: `Group` on Linux (a systemd scope) and on a Mac (a process group, the marker and the worktree), with tests on real processes; today's `proc*.go` move into it | ~500 | none |
| 3c | Claude Code's implementation | package `agent/claude`: the flags, stream-json, `Read`, `Cold`, `Fingerprint`, the prices, the error kinds and `claude.Config`, tested on fixtures of its output; Claude Code's own checks; `crew doctor` runs the contract on Haiku | ~900 | none |
| 4 | The machine's types | the `worker` package's step types, their names, `load`, their results' schemas (invopop/jsonschema), the `stepped`, `called` and `call_ended` record kinds, and the moves' table test | ~700 | none |
| 5 | The driver | `crew drive`'s loop, unregistered: the driver lock, the socket, the ledger read, stops partway, crew's checks of a result, the retry limit, and crew's own steps (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver` with its refresh of the PR body's Evidence) | ~1000 | none |
| 6a | Rounds: conflicts and CI | `WithUser`'s `Conflict` and `CIRed` moves, `FixingCI`, `Resolving` | ~600 | none |
| 6b | Rounds: comments and review requests | `Answering` (with a split asked for on the PR), `Reviewing` and `AddressingReview` for a requested pass, `GatheringEvidence.AllHeldNoPR` and `FixingEvidence`; crew posts replies (tagged per comment, so a second run posts none) and summaries, and records the evidence, the review with its findings' outcomes, and the user's decisions from the returns ([Results that crew records](#results-that-crew-records)) | ~1,100: it may split at `Reviewing` | none |
| 7a | The first run, to the PR | `Implementing` to `OpeningPR` as calls and crew's steps: the judging steps (`Observing`, `SecurityReviewing`, `GatheringEvidence`) each with the fixing step that follows (`AddressingObserver`, `AddressingSecurity`, `FixingEvidence`), the `security_review` recorded from the judging return, and the step prompts as new files: `implementer.md` stays as it is until the cutover (review-plan item 20) | ~1,050: it may split at the observer | none |
| 7b | The first run: automated review and hand-over | `Reviewing`'s pass and `AddressingReview`, the matcher's profile (`agents/matcher.md`), prompt and schema, `agents/reviewer.md` and the rubric's round text without the author's evidence, the pass's endings and the PR's list of fixes no review read ([A review pass](#a-review-pass)), the first `HandingOver` and `gh pr ready` | ~700 | none |
| 7c | Spikes | `Trying` and its conclusion | ~300 | none |
| 8 | Watching and steering | `crew attach`'s live view (its model and keys), the socket's client, and stop, release and notes in the driver | ~600 | none |
| 9a | The cutover | register `crew drive`, `crew stop` and `crew release`; `crew attach` and `crew followup` switch to the driver; dispatch and tick start drivers; pause and stand-down go through the socket; `crew status` shows steps; `implementer.md` shrinks to what applies to every step, and `lead.md` loses its busy-worker and `SendMessage` advice; the pr-review skill is retired with the recording commands in 10b, since its step 8 records through them and its round text no longer matches the reviewer's profile: a manual review is `crew review`, which runs `Reviewing` through the driver; `crew nudge` goes. After it, nothing starts or resumes a worker with `--bg` | ~1000: it may split at the prompts | M1 ([below](#the-upgrade)) |
| 9b | The rules | ARCHITECTURE.md's principles, Sessions, Main flows and Assumptions, CLAUDE.md, LEDGER.md and SETUP.md say what the machine does | docs only | none |
| 10a | Delete the old path | `stalled`, `markInterrupted`, `readBackground`, followup's resume path, the restack note and its `tests/guard.sh` check, the readers of the keys [Keys and other facts](#keys-and-other-facts) marks retired, and the pause hook | ~700, mostly deletion | none |
| 10b | Delete the recording commands | `crew record-evidence`, `crew record-security-review`, `crew automated-review`, `crew finding`, `crew outcome` and `crew user-decided`, with their tests and completions: after the cutover crew records what they did from the steps' returns | ~1,900, all deletion. It's past `MAX_PR_LINES`, which counts deletions; whole files deleted read quickly, so I'd take it whole when the split question comes | none |
| 11 | Costs per step | `crew costs` and `crew stats` group `call_ended` usage by step (076, 075) | ~400 | none |
| 12 | The other calls | `crew observe`, the gardener and the review eval start their calls through `agent.Agent`, so nothing else in crew runs `claude -p` | ~400, any time after 3c | none |

**What Isaac's four decisions of 2026-12-02 change here.** Not the plan's shape: the same items in the same order, one cutover, one migration. Item 3 splits in three, because the agent connection, the process groups and Claude Code's implementation each stand on their own and together pass `MAX_PR_LINES`; the record kinds move to item 4, beside the types they store. Item 8 shrinks by about 300 lines with no take-over, kill or held call. Item 12 is new. In all, the goal grows from about 9,200 lines in 14 PRs to about 10,800 in 17, 17% more. Most of the growth is the interface's own weight: its contract, its fake and the mapping between crew's types and Claude Code's.

Having crew record the results (Isaac's decision of the same day) adds about 350 lines to 6b and 7a, and item 10b, which deletes the six commands goal 002 gave workers for recording: about 1,900 lines, all deletion. So the goal writes about 11,150 lines and deletes 1,900, in 18 PRs.

Each item adds the moves it makes, with their rows in the moves' table test, so no type waits unused for a later PR. Each item's docs for what it adds go in its own PR, as CLAUDE.md asks; 9b sweeps what the cutover changes.

### Releases

| Release | Items | Migrations |
|---|---|---|
| R1 | 1 | none |
| any release meanwhile | whichever of 3a to 8 have merged, unused but for `crew doctor`'s live checks; 12, once merged | none |
| R2, the cutover | 9a, 9b, 10a, 10b, and any of 3a to 8 not yet released | M1 |
| any release after | 11, and 12 if it comes later | none |

No release comes between 9a and 10b, and R2 has one migration. Before R2 is tagged, its version bump's worker runs R2's `crew migrate` twice on a copy of `~/crew`: the second run finds nothing to do (project memory).

### The upgrade

R2 is the one upgrade that changes how a task in flight runs. Isaac plans it, and fixes anything that breaks badly with plain Claude Code.

**Before.**

1. Pick a quiet time. A task mid-way through its first run is the costly case (below), so stop dispatching a day or so before, and let first runs reach their hand-over. Tasks waiting on you, or on a round, carry over as they are.
2. `crew pause --all`. It waits up to `WRAP_UP_SECONDS` for each worker to end its turn, then stops every job. Your own pause outlives `crew upgrade`, which lifts only the one it makes, so the crew stays paused until you've looked.
3. `crew upgrade`. It merges R2, installs it and runs `crew migrate`, which is M1.

**What M1 does to each task.** It writes one `stepped` record per task in flight, from its status and its records, then drops the keys [Keys and other facts](#keys-and-other-facts) marks retired. A second run finds every task in flight has a `stepped` record and does nothing.

| Status before | `stepped` record M1 writes | What happens next |
|---|---|---|
| draft, ready, merged, done, abandoned | none | as before: the machine starts at dispatch |
| pr-open | `with-user`, whose round is `last_round_sent` | the next round goes through the driver |
| addressing-feedback | `with-user`, whose round is the one before `last_round_sent` | the round was cut short by the pause, so the driver sends it again: `Answering`, `FixingCI` or `MergingBase`. Replies posted before the upgrade carry today's one tag, not the comment's, so a comment answered before it may get a second reply |
| working, no PR yet | `implementing` (`trying` for a spike) | its call starts fresh (below) and returns once the implementation is pushed, so work already done isn't redone. The pre-PR steps after it run again even if the worker had done them: an exhale, and an observer (58k weighted, its median) |
| working, PR open, before the first hand-over | `handing-over` | crew's hand-over checks send it to the step it's missing (`GatheringEvidence` or `Reviewing`), or hand it over |
| needs-input | `blocked`, on its open question. Its `Then` is the step a working row gives it before its first hand-over, or its round's step after | the answer resumes that step |

M1 writes no `called` or `call_ended` for a task's old `--bg` session, so the task's next call starts a fresh one, with the picking-up prompt, from its task file and its branch. For a session that wasn't cold, that costs about 405k weighted (077's median). Resuming it instead would charge the call the spend Claude Code restores with it (L3's reported a `total_cost_usd` of $0.0146, $0.0043 of it saved under `--bg`), and would keep its old system prompt, the whole of today's `implementer.md`.

A restack session cut short by the pause needs nothing: `restackReason` is worked out from git, so the driver restacks again. Goal leads keep `--bg` and carry on as they are.

**After.**

1. `crew status`: each task shows its step. Check they're what you expect.
2. `crew resume --all`.
3. Watch the first drives with `crew attach`: a round, and the first dispatch.

### Parked drafts

| Draft | Its objective | In the design |
|---|---|---|
| 082 task session records | record every session and subagent as it starts | taken in by item 4: `called` is written before a session starts. Subagents aren't seen as they start without hooks; crew reads them from the transcript when the call ends and adds them to `call_ended` |
| 079 worker step records | the step of each session, from hooks and commands | dropped: it rests on hooks. `stepped` records replace it (item 4) |
| 080 brief review records | brief reviews recorded per task | left: brief reviews are the lead's, outside the worker machine. When the lead's brief review runs as a call, it can use the same records |
| 081 worker step order | hold the review steps to their order, with a size check crew runs | taken in: the order is the moves' types, and `CheckingSize` is crew's (items 4 and 5) |
| 083 review count records | raised and taken counts in records, not wording | taken in: `Exhaled` and `Addressed` carry them, checked against commits; reviews' counts come from goal 002's finding and outcome records |
| 076 step cost records | per-step cost per finished task | taken in by item 11, from `call_ended` grouped by `stepped` |
| 075 step cost table | `crew stats` per-step cost against value, before and after a date | taken in by item 11, for the steps that run as calls, from the cutover (R2). Before it there are no `call_ended` records; the "before" side is dropped, or estimated from transcripts as 077 and 078 did |
| 220 status shows worker step | `crew status` shows the step | taken in by item 9a, from `stepped` |
| 227 round step records | steps of rounds, restacks and fresh sessions, by kind | taken in: the round steps are their own types (`MergingBase`, `FixingCI`, `Answering`, `Restacking`), and `called` says fresh or resumed |

### 167 and the review plan

| Item | In the design |
|---|---|
| 167 crew does clean restacks | taken in as item 1. It needs no agent connection, since a clean restack makes no call, so it doesn't wait on the rest |
| review-plan 5: a clean restack starts no model session | the same: item 1 |
| review-plan 12: the multi-machine crew | left: it needs its own intake. The design doesn't stand in its way: a call records its host, and nothing assumes a step runs where the last one did |
| review-plan 13: one write per transition; a session on record before it starts | taken in: a move's records and its `stepped` go in one commit, and `called` comes before the process. Item 13's other half, every other command's writes, stays its own |
| review-plan 14: the legal status transitions in one place | replaced for tasks the machine holds: the moves are those transitions, and the compiler holds them. Item 14 still covers the lead's statuses (draft, ready, abandoned) |
| review-plan 15: roles and authority | left: it needs its own intake. The machine already keeps a worker from clearing its own gates, since crew checks results and makes the moves |
| review-plan 16: the tick calls its steps and hears what they did | replaced for workers: the driver calls each step in-process and reads its result. Tick still starts drivers as processes, as CLAUDE.md asks; item 16 still covers the tick's other steps |
| review-plan 20: the implementer loads each procedure when its phase begins | taken in by items 7a and 9a: each call's prompt carries its step's procedure, and `implementer.md` keeps what applies to every step |

## Rules and assumptions

### Rules the design changes

| Rule | Where | Change |
|---|---|---|
| Principle 10, small and quiet: "One process stays up while the crew is idle, and it's Claude Code's" | ARCHITECTURE.md | idle, no process of the workers' runs (goal leads keep `--bg`, and Claude Code's daemon with it); while a task has a move to make, its `crew drive` process runs. A task you stopped runs nothing. Plain crew commands still coordinate; agents still don't supervise agents. Isaac accepted relaxing it (2026-12-02) |
| Principle 3, work has identity, sessions are disposable | ARCHITECTURE.md | kept, and stronger: every step can start fresh from the records and the branch. Its "A task file records how to reach its worker (`worker_session`, `worker_job`, `worker_name`)" changes: the `called` records do |
| Principle 1: "the PRs workers open", what "a worker edits" | ARCHITECTURE.md | crew opens the PR and writes its body; the worker still edits only the task's branch |
| Principle 2: "Task files hold … the worker's identifiers" | ARCHITECTURE.md | records hold them; the keys are retired (M1) |
| Principle 5: "`MAX_WORKERS` limits concurrent sessions" | ARCHITECTURE.md | it limits tasks with a call running |
| Principle 6: what workers may do on GitHub | ARCHITECTURE.md | the shorter list in the CLAUDE.md row below |
| Sessions, `crew tick`, Pausing, Worker first run, Review feedback, Stacked tasks | ARCHITECTURE.md, How it's built and Main flows | rewritten for the driver and the steps |
| "`crew tick` only runs other `crew` commands" | CLAUDE.md | kept: tick starts `crew drive` |
| "`syscall.Exec` (`crew attach`, `crew lead`)" | CLAUDE.md | `crew lead` keeps `syscall.Exec`. `crew attach` becomes crew's own live view, tested in Go on its model like `crew status`'s; it runs no `claude` |
| Stacks: "`crew restack` only starts a fresh worker on Sonnet…", "The worker pushes, retargets its PR and sets `base` last", "The restack note and … `implementer.md` must say the same" | CLAUDE.md | crew rebases, pushes, retargets and sets `base`; a conflict is a fresh Sonnet call; the restack note goes, and its `tests/guard.sh` check with it |
| "What workers may do on GitHub is spelled out in `implementer.md`" | CLAUDE.md, `config/worker-settings.json` | the list shrinks: crew opens the PR, edits its body, marks it ready, posts summaries and replies, and reruns CI. The worker keeps push, force-push with lease (for its own rebase in `Resolving`), `gh pr view`/`diff`/`checks`, `gh run view`, `crew react` and `crew evidence` |
| `Status` values | LEDGER.md | the same values; for a task in the machine they're worked out from `stepped` records, and LEDGER.md says which step gives which |
| front-matter keys | LEDGER.md, `templates/task.md` | retired: those [Keys and other facts](#keys-and-other-facts) marks so. None added |
| The pause | ARCHITECTURE.md, Pausing | the pause stops calls, not sessions, through each driver's socket; `interrupted` goes |
| "`crew followup` says the worker is busy", and the lead's `SendMessage` advice | SETUP.md, `lead.md` | goes: a note never goes around crew, and followup takes one whatever the call is doing |
| Assumptions about outside tools: agent view, `claude agents --json` and `claude attach` for workers | ARCHITECTURE.md | dropped for workers (goal leads keep them). Added: `-p`'s stream-json input and output, the interrupt control request, and the behaviour L12 to L17 check, each with the contract check that watches it; under "systemd and launchd", that `systemd-run --user --scope` puts a command and all it starts in a cgroup that `systemctl --user kill` ends, and that a Mac's `ps -E` shows a process's environment as it started |
| "Don't add other Go modules", and "one Go binary on the standard library" | CLAUDE.md, Conventions; ARCHITECTURE.md, principle 10 and How it's built | one more module, [invopop/jsonschema](https://github.com/invopop/jsonschema) v0.14.0, for the steps' schemas (Isaac, 2026-12-02). It brings four indirect ones: `bahlo/generic-list-go`, `buger/jsonparser`, `pb33f/ordered-map/v2`, and `go.yaml.in/yaml/v4` at `v4.0.0-rc.2`, a release candidate. Only `worker.Schema` imports it |
| "One Go package" | ARCHITECTURE.md, How it's built | `main` and five packages beside it: `agent`, `agent/claude`, `agent/agenttest`, `proc` and `worker` ([The agent connection](#the-agent-connection)). Commands stay in `main`, a file each |
| "Code that runs a system's own tools goes in a `_linux.go` file with a `_darwin.go` beside it" | CLAUDE.md, Conventions | kept: `proc.Group`'s methods are defined in `group_linux.go` and `group_darwin.go`, as services' are, so callers never branch on the system. Its tests on real processes skip where the user's systemd is missing, which may be CI's runner |
| MAX_WORKERS is a soft limit | project memory | kept: counted from running calls, at dispatch only |

### Other hooks

| Hook | Stays? | Why |
|---|---|---|
| `crew-guard` (PreToolUse on Edit/Write) | stays | it keeps edits in the worktree; it's safety, not a step |
| `crew commit --hook` (PostToolUse) | stays | it commits ledger edits an agent makes (evidence, outcomes, proposals) so they reach the private remote; it observes no step |
| `crew memory --hook` (SessionStart) | stays | it loads project memory into a session: context, not a step. It fires in `-p` (Assumptions, hooks) |
| the pause hook (PostToolUse) | goes | the driver sends the running call a message to wrap up (L13), which saves the work a hard stop would lose, and `call_ended` says the call was cut short |
| `crew lead --hook` | out of scope | the lead's |

### Claude Code behaviour it relies on

| Behaviour | Checked |
|---|---|
| `claude -p` prints the final message on stdout; `--agent` works with it | checked: Assumptions, "launch options and settings" (`claude -p --agent reviewer`) |
| `--permission-mode auto` works for `claude -p` | checked: Assumptions, "launch options and settings" |
| SessionStart hooks fire in `claude -p` | checked: Assumptions, "hooks" |
| a `-p` reply is written to the transcript with `entrypoint` `sdk-cli`; subagents' transcripts sit under `subagents/` with their `toolUseId` | checked: Assumptions, "transcripts" |
| a resume within an hour reads the cache, so a same-session call costs about 18k weighted | checked by 077 (146 resumes within an hour, 145 read the cache), and measured again below |
| a session keeps its system prompt across resumes | checked: Assumptions, "background sessions" (for `--bg`; L3 for `-p`) |
| a background worker acts on a refusal rather than retrying blindly | checked by 078 (about 100 refusals in worker transcripts: none retried as it was, none ended the turn) |
| a process a tick started outlives the tick | checked: Assumptions, "systemd and launchd" |
| L1: a `result` line gives `structured_output`, `session_id`, `is_error`, `subtype`, `num_turns`, `usage` and `total_cost_usd`; is `usage` the last request's or the run's total? | holds (2.1.333, 2026-12-03). It also gives `modelUsage`, `result_index` and `terminal_reason`. `usage` is the last turn's main thread; `modelUsage` and `total_cost_usd` run over the whole session, resumes included |
| L2: `--json-schema` holds the final result to the schema; what comes back when the agent can't meet it? | holds in part (2.1.333, 2026-12-03). A `$schema` of draft 2020-12 or 2019-09 is refused before the call starts; none, or draft-07, works. A schema the agent can't meet gives `subtype: success`, `is_error: false` and `structured_output: null` |
| L3: `claude -p --resume <id>` continues that session in place (no fork), keeps its agent and system prompt, and works on a session started with `--bg` | holds (2.1.333, 2026-12-03), `--bg` included, once its job is stopped: while it runs, the resume is refused, not forked. The agent is kept even without `--agent`. `--settings` isn't kept, so every call passes them |
| L4: `--session-id <uuid>` starts a fresh session with that ID | holds (2.1.333, 2026-12-03). An ID already in use is refused: `Session ID … is already in use` |
| L5: a `-p` call exits only once its subagents and background commands are done (51% of worker turns today end with background work running) | holds (2.1.333, 2026-12-03): a real call stayed up 41 s past its closed stdin and took a turn as each task finished. The docs ([headless.md, "Background tasks at exit"](https://code.claude.com/docs/en/headless#background-tasks-at-exit)) say: once the turn ends and stdin closes, `-p` waits for background commands the main conversation started until each exits or hits its time limit, for background subagents and workflows until each finishes or a 10-minute idle cap passes (`CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS`; crew sets it to the step's deadline), and for Monitor watches; background work that starts another turn ends with that turn's result. Two gaps the docs name: a subagent's command that went to the background at its timeout can let `-p` exit first, and `-p` doesn't wait for MCP servers' background work |
| L6: whether `claude agents` lists `-p` sessions | not needed: `crew attach` takes agent view's place for workers, and agent view refuses `--bg` with `-p` |
| L7: PostToolUse hooks fire in `-p` (`crew commit --hook`) | to check live |
| L8: skills (`/pr-review`, `/simplify`, `/security-review`) run in `-p`; do `-p`'s `usage` and `total_cost_usd` include subagents? | skills: to check live. Usage (2.1.333, 2026-12-03): `usage` doesn't include subagents; `total_cost_usd` and `modelUsage` do |
| L9: SIGTERM to a `-p` run leaves its transcript resumable | checked by the docs ([headless.md, "Stop a run with SIGTERM"](https://code.claude.com/docs/en/headless#stop-a-run-with-sigterm)): it exits 143 with no result, ends the process tree of any Bash command running, runs SessionEnd hooks, and leaves the session resumable with the cut turn as it was. To end the turn first, send SIGINT or the interrupt request, which a stop does |
| L10: what a `-p` run returns at a usage limit | to check live |
| L11, on a Mac: a `claude -p` process keeps the worktree as its own working directory whatever its Bash tool `cd`s to, so the Mac's group finds it by its working directory | still unchecked: it needs a Mac. Linux predicts it holds: the process kept its directory after a Bash `cd /` (2.1.333, 2026-12-03). On Linux the cgroup holds it wherever it works |
| L12: `claude -p` with `--input-format stream-json`, `--output-format stream-json --verbose` and `--json-schema`, its prompt the first message on stdin, writes each event as a line and ends each turn with a `result` line holding `structured_output`, with no `initialize` control request before the prompt | holds (2.1.333, 2026-12-03). Some `result` lines are empty (0 turns, `structured_output: null`) |
| L13: a user message written to a running call's stdin is taken in once the tool calls running have finished, or starts a new turn if the turn had ended, and is echoed with `--replay-user-messages` | holds (2.1.333, 2026-12-03). A message sent with a `uuid` is taken in at its `command_lifecycle` `started`; its echo is printed about then |
| L14: the interrupt control request ends the turn with an `error_during_execution` result, and a later `claude -p --resume` of the session carries on from the interrupted turn | holds (2.1.333, 2026-12-03): the turn ended within 0.1 s and the running command with it, and a resume carried on knowing the turn was cut |
| L15: forwarded subagent text, `task_started`, `task_notification` and `background_tasks_changed` come in the CLI's stream-json output, not only the SDK's | holds (2.1.333, 2026-12-03). A subagent's closing words come in its `SubagentHandback` call; `task_started` fires for foreground commands too |
| L16, on a Mac: processes a call starts (Bash commands, background ones, MCP servers) inherit `CREW_CALL` in their environment, and stay in the call's process group unless they make their own | still unchecked: it needs a Mac. Linux predicts (2.1.333, 2026-12-03) that the marker holds and that Bash commands leave the process group ([Ending a call](#ending-a-call-and-everything-it-started)) |
| L17: what a `-p` run does when its stdin closes mid-turn | holds (2.1.333, 2026-12-03): it finishes the turn, waits for its background work, then exits. A dead driver usually leads to the first row of [Stops partway](#stops-partway) |

The goal's item 2, a spike, ran the checks answered above on real Haiku calls on Linux (Claude Code 2.1.333, 2026-12-03). The one decided part changed since is M1, which doesn't resume the old `--bg` sessions ([The upgrade](#the-upgrade)). L7, L8's skills, L10, L11 and L16 are still to check. `crew doctor` will run [the contract's checks](#the-contract-and-crew-doctor) on every run, so a Claude Code upgrade that breaks one is found there.

## Measurements

Read from this machine's worker transcripts (goal leads left out) and its ledger, 2026-11-02 to 2026-12-01 (30 days, nothing after), with read-only scripts. Tokens are weighted as `crew costs` and 077 weigh them: input 1, cache write 2, cache read 0.1, output 5.

| What | Today | Expected |
|---|---|---|
| fresh worker sessions | 486 for 343 tasks (1.42 a task): 344 dispatches, 98 "picking up", 44 restacks | 344 dispatches and 76 picking up (the 22 after a restack go); 7 restack sessions (only the conflicts) |
| fresh sessions after a restack | 22 (`followup (fresh: its last session only ran a restack)`) | none: a conflict call isn't the worker's session. About 9M weighted saved (22 × 405k, 077's median for a fresh pick-up) |
| restack sessions | 44: 7 hit a conflict, 37 clean. 5.20M weighted, median 98k; the clean ones 3.76M | 7 fresh Sonnet calls; 3.76M saved, 0.2% of worker spend |
| resumes of a worker session by crew | 485: 259 notes, 170 rounds, 50 nudges, 6 carry-ons | notes and rounds the same; the 50 nudges become re-calls after a refused return, which should be rarer: 078 found 4 real refusals in 108 hand-overs |
| calls in a first run | 1 session, resumed by crew only to nudge or carry on | 4 to 11 calls in the worker's session: implement, exhale, evidence and PR text always (4), then a fixing call only for a judging step that found something (the observer, the security review, a review's findings, each a call), two calls for each failed check (`FixingEvidence`, then the evidence again), and the evidence again when a fix moved the head. A high-risk task with a failed check and two reviews with findings reaches 11. Plus side calls (the observer, the security review, each review's reviewers, the matcher), which add no boundary to the worker's session |
| cost of a same-session call's boundary | first request after a warm resume: median 18.2k weighted, p75 23.6k, context median 136k (386 resumes within an hour; 93 later, cold) | 3 to 10 boundaries in a first run, one before each call after the first: 55k to 182k at the median (3 to 10 × 18.2k), about 2% to 5% of the median task (3.48M weighted, p75 5.98M). Against the plan before these decisions (5 to 7 boundaries, 91k to 127k): a judging step that finds nothing saves its fixing boundary (the observer, the security review, a clean review: -18k each); a security finding or an observer finding nets 0, since the call that fixes it was a session call already; **a failed check adds two boundaries (+36k)**, `FixingEvidence` and the evidence again, where the old design fixed inside the evidence call. So a task with one failed check and no savings passes the 30k Isaac accepted, and each further failed check adds 36k. The rate of failed checks is not measured. Reviewing as side calls avoids the boundary the lead's "nearer 40k" assumed for each review |
| requests that run a deterministic command crew would run itself | 885 requests in 278 tasks, 16.02M weighted, 58k a task: `crew hand-over` 326, `gh pr ready` 143, `crew config` 130, `crew check-base` 129, `crew review-summary` 71, `crew ci-summary` 30, `git diff --shortstat` 25, `crew react` 24, `gh run watch` 7 | up to 58k a task saved. It's an upper bound: some of those requests did other work too |
| recording evidence and reviews | today workers write them into the task file: 25 requests that wrote an evidence entry (25 tasks, 0.79M weighted) and 28 that wrote a finding's Outcome line (20 tasks, 0.91M), 32k each on average. Goal 002 moves them to commands. Over the whole ledger, a median task has 5 criteria (243 tasks), and 2.2 reviews of 2.9 findings each (607 reviews), so about 25 commands, or at least 6 batched by step | none: crew records them from the returns. 0.2M to 0.8M a task saved against goal 002's commands; an estimate, since workers don't run them yet |
| work lost when a call stops partway | 6 worker turns cut short by a pause, in 343 tasks; no usage-limit hit in 346. An automated review's reviewers cost a median 287k weighted, p75 416k (411 reviews' recorded costs, over the whole ledger) | crew records a review before any fix, so a fixing call that dies loses no finding; only a review cut short itself runs again, about 6k a review at 2% of reviews ([Results that crew records](#results-that-crew-records)) |
| the model running steps | main-thread worker requests: 62,713 on Opus, 9,981 on Sonnet (86% Opus) | crew's own steps leave the model entirely; the observer stays on Sonnet; restack conflicts stay on Sonnet |
| the casual observer | 293 runs, all Sonnet, median 58k weighted, first-request context median 13k | the same agent and model, as a fresh `-p` session. Its start may cost more than a subagent's (a session's own system prompt and tools); to measure in item 7a |
| worker turns ending with background work still running | 1,877 of 3,672 (51%) | none should: a call returns when its work is done (L5). The 8-minute stall rule and its nudges go |
| `crew doctor`'s live checks | (none today) | about ten short calls on Haiku, run at once, each sending about 20k tokens of system prompt and tools. Measured with a trivial call held to a schema on 2026-12-03 (list prices): one took 3.1 s and $0.0014 with the prompt cached; ten at once took 5 s and $0.0041; with nothing cached, $0.003 to $0.004 a call. The checks that wait on a running command take as long as it runs, so a run is expected to take 20 to 30 s |
| total worker spend in the window | 1,599M weighted: dispatched sessions 1,435M (90%), picking up 158M (10%), restacks 5.2M (0.3%) | |

So the design costs 55k to 182k weighted a task in call boundaries (3 to 10 boundaries at the median), against 91k to 127k in the plan before Isaac's decisions of 2026-12-12: a clean judging step saves 18k, and a failed check adds 36k. The 30k he accepted is passed by a task with a failed check that has no savings to set against it. It saves about 58k at most in deterministic work, 26k a task in fresh sessions after restacks (9M over 343 tasks) and 11k a task in clean restacks (3.76M). Against today the net is close to even, within a few percent of a task's cost either way. Against goal 002 as it stands, where workers record evidence and reviews with commands, it also saves the 0.2M to 0.8M a task those commands would cost: 5% to 23% of the median task. What it buys is that crew knows where every task is, and checks each step's result before it moves on.

## Open choices

Isaac settled eight on 2026-12-02: calls run with `claude -p`, not `--bg`; `crew attach` is crew's own view of a running call, with commands to the driver; the migration is one cutover with a planned upgrade; a note from the lead goes through the driver, into the running call when it can; a call's processes end through a cgroup on Linux and the best looks a Mac has, behind one type; there's one stop and no take-over or kill; the steps' schemas come from invopop/jsonschema; and the agent connection is an interface of its own, with Claude Code its one implementation and `crew doctor` checking its contract live. Three are left:

1. **Rounds of mixed kinds.** The design takes one kind of round at a time, each ending in a hand-over, so a task with a conflict and comments goes to `WithUser` and straight out again. 078's brief counted 1 round in 127 that mixed kinds, so I'd keep it simple.
2. **Does a fix for a failed gate get a review when a pass ended with budget unspent?** (Task 345's brief says no, as today.) Two readings of decision 4. (a) A pass stays open until its budget is spent, so a gate fix after a clean pass with reviews left goes to `Reviewing` (`FixingEvidence.FixedInPass`), and the pass ends only on the budget or a clean review of the final head. (b) As the plan has it, a pass ends at its first ending, so evidence is gathered before and after it, no pass is open when a check fails, and the move is unreachable. Under (a) a failed check costs one review more. The plan is written as (b), with `FixedInPass` kept in the sketch; I lean to (b), which keeps the pass's endings simple. Isaac to say.
3. **Where the PR names the fixes no review read, for a repo's own conventions with the summary off.** With crew's conventions it's a section of the body; with the repo's and the summary on, the pass's summary comment. With the repo's and no summary there is no place that fits. I'd put it in the hand-over notice (`crew status` and the lead's report); Isaac to decide.
4. **Who referees between the reviewers: `Reviewing`'s matcher, or `AddressingReview`?** Isaac's answer (a) put the skill's steps 5 to 7, refereeing included, in `AddressingReview`. With the author out of the rounds, someone still has to match findings worded differently and decide what's open to which reviewer, and that is judgment. The plan gives matching and "what's open" to a light *matcher* side call inside `Reviewing`, and leaves the verdict and severity with `AddressingReview`, so the rounds stay reviewer against reviewer. The other reading puts all of it in `AddressingReview`, and the rounds then run in the worker's session: the author sees the reviewers' arguments, which (a) set out to avoid. The plan is written the first way; the goal lead asked for it. Isaac to say.
