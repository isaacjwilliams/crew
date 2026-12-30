# The worker state machine

A design for Isaac to read before any of it is built. It becomes a goal that waits on goal 002 (moving crew's text-read facts onto records), and the drafts parked on it (082, 079, 080, 081, 083, 076, 075, 220, 227) are settled by it in [Parked drafts](#parked-drafts).

> "I wonder if we need a 'real boy' state machine that orchestrates worker calls. Those calls can be on the same session, but they are calls nonetheless -- crew defines the state machine, and when a step executes, it executes with an agent." (Isaac, 2026-12-01)
>
> "I want a state machine, in Go, type-checked and tested, that executes its steps on agents." (Isaac, 2026-12-02)

Each fact is stated once, and other passages link to it. [The steps](#the-steps) says how each step runs and what crew checks of it; [Move methods](#move-methods) gives every move, with the step it enters and what decides it; [Measurements](#measurements) holds the figures; [Claude Code behaviour it relies on](#claude-code-behaviour-it-relies-on) holds the live checks and what they found.

## What's decided, and what's a sketch

Some of this doc binds whoever builds the goal's items, and the rest shows one way to build it. Where the code shows a sketch is wrong, the builder changes it and gives the reason in the item's PR. "The plan said so" is no reason to keep a detail.

**Decided.** An item changes these only with Isaac's say:

- **The core.** crew holds each task's step and makes every move. Steps are types, so a move that isn't allowed doesn't compile. A step that needs judgment is an agent call, and crew does the steps that need no judgment itself. No hook drives or observes a step, and no step waits on the worker running a crew command to say it's done.
- **Isaac's decisions of 2026-12-02:**
  - Calls run `claude -p`, not `--bg` ([why](#why-claude--p-not---bg)), behind one agent interface in a package of its own, which another CLI or SDK could implement ([The agent connection](#the-agent-connection)). `crew doctor` checks its contract against the installed Claude Code, on Haiku (asked for with a flag, since Isaac's decision of 2026-12-17).
  - crew may run a process of its own, `crew drive`, while a task has a move to make, relaxing ARCHITECTURE.md's principle 10.
  - A call's processes end as a group: in a systemd scope on Linux, and through the best looks a Mac has, behind one type.
  - There's one stop, not a stop and a kill, and no take-over. A stop works as Ctrl-C does in Claude Code, leaving the session's context intact, and ends the call's background work too; a release resumes a stopped call. A note from the lead goes through `crew followup` to the driver, into the running call when it can, and `crew followup` no longer refuses because the worker is busy. Since his decision of 2026-12-26, that holds for the worker's own calls: a note sent while a side call runs goes only to the worker's next call, "so reviewers always read the work cold". `crew attach` is crew's own view of a running call, with commands to the driver.
  - Schemas come from invopop/jsonschema.
  - crew records what a step returns ([why](#results-that-crew-records)).
  - One release cuts over, with a planned upgrade: "Move fast, break things!"
- **Isaac's decisions of 2026-12-12:**
  - **One rule for steps.** "One rule for steps: a step either judges or changes code, never both. A judging step's return decides the move, deterministically: nothing wrong moves on; something wrong moves to the step that fixes it." "The rule as you stated it is right, and the benefit is great. 30k tokens is worth that." The rule holds for the observer's step and the security review's too, and the exhale stays whole, a step that changes code ([The rule](#the-rule-a-step-judges-or-changes-code)).
  - **`Reviewing` only runs the reviewers**, which crew starts as side calls as it does the observer, and a new `AddressingReview` checks each finding against the code and fixes or settles it. crew records the review's findings in between, before any code changes. The pr-review skill's steps 5 to 7 move to `AddressingReview` ([A review pass](#a-review-pass)).
  - **`GatheringEvidence` only gathers.** "GatheringEvidence should be held to gathering evidence only (as the name suggests)": its return says, for each criterion, whether its check held, and a new `FixingEvidence` fixes the code when one didn't.
  - **Only two fixes go to `Reviewing` on their own:** "Only a gate fix or a review finding should automatically go to Reviewing", and only while the pass has review budget (`AUTO_REVIEWS`). "Some fixes, e.g. a comment fix in response to a user comment, don't need it": the user asks for a review after `FixingCI` or `Answering` when they want one.
  - **With the budget spent, `Reviewing` is skipped** and the PR tells the user which fixes no automated review read. A review beyond the limit is the user's to authorize: "it's expensive". This replaces the pass question: the PR carries the worker's diagnosis of why review didn't settle ("I always ask the lead 'Why didn't review settle?' That question should be answered before I get to the PR, and probably by the worker."). The user decides on the PR.
  - **A first hand-over after the pass ended out of budget while still fixing leaves the PR a draft**, whatever `pr_mode` says: "(a) leave it a draft" (answering the question on `265-driver-first-handover`, "With pr_mode ready, should that first hand-over mark it ready?"). It stays a draft too when the pass fixed something and the Claude reviewer couldn't finish the review after it, "for the same reason as when a pass runs out while still fixing: nobody has read its last fix" (2026-12-27). An incomplete pass with no such fix is marked ready.
- **Isaac's decisions of 2026-12-14:**
  - No matcher, no referee and no rebuttal rounds: `Reviewing` runs the configured reviewers in parallel, and crew records each report as it is. The rounds have been off in both projects since 2026-11-22 with no quality drop Isaac noticed. They're dropped for good at cutover, and `AUTO_REVIEW_REBUTTALS` goes.
  - No new record kind, and no state of being open: a clean review only hands over, and the review budget alone decides whether a fix for a failed gate goes to `Reviewing`, even after a pass ended clean.
  - With the repo's PR conventions and no summary comment, the PR is left alone, and the fixes no review read are in the hand-over's notice ([Where the PR tells the user](#a-review-pass)).
- **Isaac's decisions of 2026-12-17, on `crew doctor`'s live checks:** they run only when asked for, with `crew doctor --with-agents`: "Yes, that cost is fine, but I would like a flag for it, like `crew doctor --with-agents` or something like that." Plain `crew doctor`, and so `crew host up`, makes no call, and reminds you to run them when they haven't all passed on this machine on the Claude Code installed now: "Oh yeah, that would be great!" Asked for, a check that fails makes doctor fail (the goal lead, the same day). How it's built here: [The contract, and crew doctor](#the-contract-and-crew-doctor).
- **Isaac's decision of 2026-12-16:** a review only reads a head whose gates hold. A gate fix goes to `Reviewing` through `GatheringEvidence`, not straight from `FixingEvidence`: every move out of `FixingEvidence` goes back to `GatheringEvidence`, which goes on to `Reviewing` (`AllHeldForReview`) when every check held, a review is owed, and the pass has reviews left (when a review is owed: the decision on owed reviews, below). A review fix still goes straight to `Reviewing` (`AddressingReview.ReviewAgain`): the next review judges it. "We could do this way, 'the right way' per my rules, and see if the second GatheringEvidence ever finds gaps in what FixingEvidence did."
- **Isaac's decision of 2026-12-16, on settled conflicts:** a conflict settled after an automated review has read the branch is judged by a step of its own, `JudgingResolution`, before the task goes on. It replaces today's first-hand-over check, which flags every rebase, clean or not, so Isaac had to ask each time whether it needed a review. The step is a fresh side call on `agent.Light` that reads only the resolution (the merge's remerge-diff, or the rebase's range-diff, which one diff has since replaced: [why](#a-review-pass)) and returns whether it needs a review and why. crew posts the verdict on the PR (what conflicted, how it was settled, review or not and why) and keeps it in the call's `Result`. It covers `Resolving`, `ResolvingRestack` and `MergingBase`'s conflict, before the hand-over and after it. A clean rebase or merge never reaches it, and neither does a resolution when no review has read the branch yet, or when the step it goes back to is `Reviewing`. It judges and changes nothing ([the rule](#the-rule-a-step-judges-or-changes-code)). "A small model -- Sonnet, probably -- can perform this step perfectly well, I'd think. The major judgement is in the review, which is heavy." How it's built here: the skips are moves (`Resolving.Resolved` and `ResolvingRestack.Resolved` go straight on, and `ResolvedAfterReview` goes to the judge), and `NeedsReview` starts a pass whose first stop is `GatheringEvidence`, not `Reviewing`: a resolution changes the branch's own work, and a review only reads a head whose gates hold (the decision above), so `AllHeldForReview` sends it to the review once every check holds.
- **Isaac's decisions of 2026-12-16, after round 2:** `JudgingResolution` runs with no role, its instructions in its prompt. A role loads its agent's whole definition (instructions, tools, default model), so `reviewer` would have run the judge with the full review rubric: "the rebase judge should not reuse agent.Reviewer; that's a fat Opus model with code review instructions, not a lightweight side call." `agent.Role`'s comment now says a call picks a role for its instructions, not its name, and `Reviewer`'s that it's for an automated review only. And whether a review is owed rides on the step, not on the records: `GatheringEvidence` and `FixingEvidence` carry `ReviewOwed`, and the move out of `GatheringEvidence` is picked from it and the budget, with no look back through earlier `stepped` records. It replaces the records-based condition of the first decision above. "What is ReviewIt, and why doesn't GatheringEvidence carry the needed state? That seems wrong." The budget stays counted from the records (2026-12-14). How it's built here: [an owed review rides on the step](#a-review-pass), and `ReviewIt` is now `NeedsReview`, after the verdict's field.
- **Isaac's decision of 2026-12-16, on evidence after a change:** a change to the branch's own work reruns only the checks it could affect. As the task comes to `GatheringEvidence`, before its call, a judge (Sonnet, a side call with no role's definition and no tools) says for each criterion whether the change could alter what its evidence shows; the call runs the checks that are left, and with none left there's no call. Any check may be kept, a hand-run one included, because crew says on the PR which it kept and why, in a comment of its own for each judging, and the user can have any kept check run again by asking. How it's built here: [evidence is gathered in one step](#results-that-crew-records).
- **Isaac's decision of 2026-12-16, on security fixes:** a security fix that moved the head is owed a review, as a `FixingEvidence` fix is. With a PR open, `HandingOver.RefusedSecurity` leads through `SecurityReviewing` to `AddressingSecurity`, whose fix changes code after a review read the branch; it went on to a plain `GatheringEvidence`, which broke the rule above that a fix that moved the head is owed a review. So `AddressingSecurity` has two ways out, divided as `FixingEvidence`'s are: `Addressed` when some finding was taken, which moved the head, owes a review, and `AllDeclined` when every finding was declined owes none. Before the PR, `AllHeld` goes on whatever `ReviewOwed` says, as for any fix. This adds a third fix to the two of 2026-12-12 that go to `Reviewing` on their own, through `GatheringEvidence`. How it's built here: [an owed review rides on the step](#a-review-pass).
- **Isaac's decision of 2026-12-18, on an origin out of reach:** "I definitely don't want an offline origin to completely halt crew work. I think that's not negotiable, esp. given GitHub's recent flakiness. It's bad enough that when GitHub is down I can't merge or make releases. Not being able to work at all would be crippling." (on PR #300, `400-driver-return-checks`). It replaces the rule that every call's work is on origin before its return is taken. [When origin is out of reach](#when-origin-is-out-of-reach) states the rule; how crew keeps it there is a sketch.
- **The decided moves.** The rule fixes the judging steps' moves: `Observing.Found` and `Nothing`, `SecurityReviewing.Found` and `Nothing`, `GatheringEvidence.AllHeld`, `AllHeldNoPR` and `SomeFailed`, and `Reviewing.Found` and `Clean`. The decisions of 2026-12-12, 2026-12-14 and 2026-12-16 fix `FixingEvidence.Fixed`, `GatheringEvidence.AllHeldForReview`, `Resolving.ResolvedAfterReview`, `ResolvingRestack.ResolvedAfterReview`, `JudgingResolution.NoReview` and `NeedsReview`, `FixingEvidence.FixedOutsideCode`, `AddressingSecurity.Addressed` and `AllDeclined`, `AddressingReview.Clean`, `ReviewAgain`, `OutOfBudget` and `Incomplete`, `Reviewing.Incomplete`, `FixingCI.Explained` and `Answering.Answered`. [Move methods](#move-methods) states each.
- **The invariants:**
  - A task has one call at a time.
  - A move is one commit.
  - A call is on record (`called`) before its process starts.
  - When a call or crew stops partway, nothing is sent twice and nothing is lost. There's one exception, Isaac's decision of 2026-12-26: when a driver died with no record of whether its call took in a note, the worker's next call is told the note again, and that an earlier call may have had it.
  - Every action on GitHub is safe to repeat.
- **The records** `stepped`, `called`, `call_ended` and `evidence_committed`, and what each answers ([Where a task is](#where-a-task-is)).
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
- the step list itself: an item may merge or split steps when it writes their prompts, with the reason. The rule is decided, so a split or a merge keeps it.

## The rule: a step judges or changes code

The rule is about agent calls. A judging step's return alone picks the move, and a return with nothing wrong starts no fixing call. Where "moving on" leads may also rest on recorded facts (whether a PR is open, whether the pass has review budget), never on a second look at the code. A fixing step is given what is wrong, by somebody else's judgment: crew's check, a reviewer's finding, red CI or a user's comment. It ends in a return that says what it did about it. It may find the input mistaken, such as a finding that isn't one or a comment asking for nothing, and settle it with no code change. A fixing step's return never picks a move on the quality of the code: where it has more than one, they rest on recorded facts (the review budget) or on what the input asked for.

crew's own steps merge, rebase and check without judgment, and the waits neither judge nor change code.

## When origin is out of reach

Origin is the project's git remote. GitHub is also the API that `gh` calls. Either may be out of reach while the other works.

**The rule** ([decided](#whats-decided-and-whats-a-sketch), 2026-12-18). An origin out of reach stops no step that doesn't need it. A step that needs origin or GitHub waits while it can't reach them, and carries on once it can. The wait is nobody's failure: it refuses no call's return, and runs no call again. Once origin takes pushes, a task's committed work doesn't stay only on this machine past the step that made it. A spike's work stays off origin.

The rest of this section is how crew keeps the rule, a sketch.

**The steps that need origin or GitHub**, and the part of each that waits. Where the whole step waits, it does nothing until origin answers, since it starts from a fetch or a GitHub call. Where only the part after a call's return waits, the call needs neither:

| Step | What waits |
|---|---|
| `OpeningPR` | after its call's return: crew's push, pushing the evidence clone, a fetch of the base, and `gh pr create` |
| `HandingOver` | the whole step: its base check reads a fresh fetch; the push, the PR body, the pass's summary and `gh pr ready`. A fault on this machine fails it at once, also while origin or GitHub is out of reach |
| `MergingBase`, `Restacking` | the whole step: a fetch of the base or the parent, and the push |
| `Retargeting` | the whole step |
| `FixingCI` | its call: crew reads the branch's runs (`gh run list`) before the call starts; then the rerun, until GitHub has finished it, and the CI comment |
| `Answering`, `JudgingResolution` | after the call's return: posting the replies, or the verdict |
| `WithUser` | nothing new: its outside moves come from `crew sync` and `crew feedback`, which find nothing while GitHub doesn't answer, and tick goes on when they fail, as it does today |

Every other step runs on the worktree and on origin's refs as crew last fetched them. A base check tries a fetch and, when it fails, reads `origin/<base>` as it stands. When the task's parent has merged and crew can't fetch the merge, the branch stays on the parent until a later base check can: a rebase onto the base as last fetched would drop the parent's work. A clean rebase it makes reaches origin at crew's next push, and the PR moves to its base once origin has it. Before anything a step does, the driver settles a restack that crew was stopped in, whichever command was making it. In one case it has to wait for origin: `crew restack` pushes its rebase before it moves the branch here, so once the rebased commit is on record and the branch here doesn't hold it, only origin can say whether the push went through. No call goes on record while a restack is open, as no session starts then today (`launchSession`): one that opens while the driver prepares a call leaves the step to the next driver. `CheckingSize`, the observer's base ref and the reviewers' range read the same refs. The reviewers' briefing comes from the records, the task file and git.

**The wait.** A step reaches the part that needs origin or GitHub and tries it. When git or `gh` fails, the driver writes what it said to `drive.log` and exits, and the task stays in the step. If the step made a call, its return has already passed crew's checks: the driver commits `call_ended` `returned`, with the result, on its own. The step's work and its move are made later, from that result, with no new call. On a paused project they wait for the resume, since they may change the PR. `OpeningPR` has one exception: when the branch's own work changed while the PR waited, the text isn't about it, so `OpeningPR.WorkChanged` goes back to `GatheringEvidence`, and a new call writes the text once every check holds. A task that waits like this has a move to make, so each tick (every 3 minutes) starts a driver for it, and that driver tries again. The tries have no count and no limit on purpose: a wait is no one's failure, and [a fault that doesn't clear](#when-origin-is-out-of-reach) is told by time. Its `call_ended` frees its slot under `MAX_WORKERS`.

`FixingCI` also waits like this on CI: the call has returned, git and GitHub answer, and a run on a red commit hasn't finished. Each tick's driver looks again.

Any failed git or `gh` call is a wait: crew doesn't read git's words to tell an outage from another refusal. There are two exceptions. A `gh pr create` that failed without GitHub's own refusal may have opened a PR, so the driver after it looks for one, and [asks when it finds none](#stops-partway). The other is a comment crew posts that GitHub will never take, a reply of `Answering`'s or a pass's summary or reply: its text is past GitHub's limit, or GitHub says the PR's conversation is locked (`neverTaken`). Waiting on it would hold the task up for good, so the driver gives it up, as it does a reply whose comment is gone from the PR, and `drive.log` says so. It gives up a pass's summary or reply too when a finding's outcome is recorded only in words, as `crew outcome` records it, since it can't write that finding's line. When it gives up on a pass's summary or reply, the lead's news also says so, and how the pass ended. One refused push is more than a wait: when a fetch shows origin's branch at a commit the branch here never held (one its reflog doesn't reach), someone else pushed to it. crew never pushes past their commits. The task waits as for any wait, and the tick's news names the branch at once, without waiting for [the bound](#when-origin-is-out-of-reach). Once a person brings those commits into the branch here, or takes them off origin, the next push goes through.

**Who pushes.** crew pushes a task's branch whenever it holds commits origin lacks, whatever step the task is in until it ends: each driver before its first step, after each step that made some and before it exits, and tick by starting a driver for any task whose branch holds them. A pause, a usage limit or a stop holds back none of that. A driver started only to push makes no call. A conflict's unsettled work is the exception (below), and tick doesn't count it. A spike's branch is never pushed, and nothing below counts its commits. Nor is an ended task's, from when its merge or abandon is on record: GitHub deletes a merged PR's branch, and a push would bring it back. From the cutover (item 9a), crew never pushes a branch origin no longer has for a task that has a `pr`, since GitHub deletes the branch before crew records the merge. While the task's newest call has no end on record, no driver moves its branch, here or on origin, since what the call started may still be working in the worktree. A call made on another host works in no worktree here, so picking it up fast-forwards the branch here before it records the call's end, and pushes only after. Nor does what a call of `Resolving` or `ResolvingRestack` did reach origin before its return passes crew's checks: until then, also while a question or a stop holds the task there, crew pushes only the branch as it was when crew came to the conflict. It does so before the call, by the rules below. Once a call has moved the branch, crew pushes that commit only when it adds to origin's branch. A push runs in the task's finished worktree, since the repo's pre-push hooks check the code they run beside. When this machine has none and the branch holds commits to push, the driver makes it first, also for a task that waits on someone; while it can't, the commits wait here and `drive.log` says so. crew's clone of the evidence repo is one for the project, so no task's driver pushes it before the steps that need it (below): tick does, whenever the clone holds commits its repo lacks, whatever has become of the tasks they're of or of the project, in a process it doesn't wait for (`crew evidence --push`). Whether to push is worked out from git, as `crew host down`'s check of unpushed commits is today, never stored. Each driver fetches first, before its first step as well as before it exits. When origin's branch holds every commit the branch here has, as when someone pushed on top of it from elsewhere, crew fast-forwards the branch here, and its worktree, to origin's, and the task goes on. Otherwise crew pushes, with a lease on origin's branch as the fetch found it. It pushes over origin's commit only when the branch here has held it (its reflog reaches it), as after a rebase here. When origin's branch is at a commit the branch here never held, the branches have diverged: someone else pushed it. crew pushes nothing over it and leaves origin's branch as it was, after a rebase here too. That holds up no move out of a step that doesn't need origin, and the task waits at the first step that needs origin to hold its branch. Nor does any other failed push hold up a move out of a step that doesn't need origin. So once origin takes pushes, the work reaches it within a tick, unless a conflict holds it back. Meanwhile a return is checked against the branch here ([The steps](#the-steps)), and whether origin has its commits decides nothing.

The worker may still push as it goes, so a machine lost mid-call loses less. crew checks none of those pushes, and the prompt says a refused one is crew's to retry.

**An origin that never answers.** A fetch or a push may rightly take minutes, so a tick, a dispatch or a driver first asks origin for one ref (`asksRemote`), which has a limit of 15 seconds. So does a command that talks to the evidence repo, and the fetches and pushes that follow share one limit: 25 seconds in `crew evidence` when there's a clone, since a worker waits for it, and 5 minutes elsewhere. A sync asks GitHub about no more PRs once one read has timed out. So a tick reaches its last task within minutes, and a dispatch goes by the refs last fetched. It waits instead when a task it needs has merged and those refs lack the merge, which the record of the merge names by its commit.

**Partial failures.** When fetches work and pushes are refused, base checks read a fresh base, the steps that don't need origin go on, and the steps that need it wait on the push. When git works and GitHub's API doesn't, work reaches origin as it's made, `crew sync` and `crew feedback` fail as tick carries on, and the steps that call `gh` wait.

**Evidence and reactions.** `crew evidence` commits a file to crew's clone of the evidence repo, writes an `evidence_committed` record with the commit, and prints its line, pinned to that commit, whether or not the clone's push goes through. While the clone holds commits origin has never had, crew merges origin's branch into the clone's, and never resets to it or rebases onto it, so each line's commit is the one that reaches origin. A commit origin once had and lacks now was taken out of it, to remove a secret say, so crew doesn't push it again, unless commits origin never had are built on it. Where both changed one file, the clone's stays. Two locks guard the clone: one that a command holds while it talks to the repo, and one it holds only while git works in the clone, so `crew evidence` commits while another command waits for a repo that doesn't answer. With no clone yet, it can't publish until the repo answers. When `EVIDENCE_REPO` changes, crew makes no clone of the new repo until the old one has every commit of its clone, and says how a person gets past an old repo that's gone for good. `OpeningPR` and `HandingOver` push the clone before any of its lines reach the PR, and so does `crew hand-over`, so a link on the PR opens. Reactions are courtesies: crew's 👀 and the worker's 🚀 are skipped when GitHub doesn't answer, and nothing waits on them. While a call of `Answering` runs, crew reacts 👀 to the comments it answers.

**What the user sees.** A task waiting keeps its status and its step. `crew status` adds "waits on origin since 10:12" (or on the evidence repo, GitHub or CI), and "3 commits only on this machine" when the branch holds commits origin lacks. A wait began at a record: the `call_ended` with no move after it, or the `stepped` into a step that waits before any call (one crew runs itself, or `FixingCI`). How long work has been only on this machine comes from git: the commit time of the oldest commit origin lacks. The records don't say what a task waits on, so the driver keeps that on this machine, with what git or `gh` last said, in `last-tries.json` beside `drive.log`, which stays for people to read. What it keeps names the record the task stood at, so it says nothing of a task that has moved on. A machine that doesn't run the crew has neither the file nor the worktree, so its rows give the step and since when, and claim no wait.

**A fault that doesn't clear.** Expired credentials, a revoked token or a remote that moved fail every try alike. When a project's tasks have waited on origin, or held work origin lacks, for longer than a bound (a sketch: 2 hours), the tick's news names them, with since when and what git or `gh` last said. The last try has to have failed more than that bound after the wait began, or after the oldest commit was made: one that failed early on, before the machine slept say, doesn't show that the fault is still there. The news gives the time of that try, since a pause or a usage limit may have kept crew from another. While a call runs, crew pushes nothing: the last push's try counts then, and so does an origin that doesn't answer. `crew lead --hook` tells the lead, once until it clears, also through a pause, whatever git's words are by then or whichever tasks join, and `crew status` shows it as it stands on the project's line. A task that has waited on CI that long is named too: a rerun stuck for 2 hours needs a person's look as well. The tasks go on waiting, their work committed here. Fixing the credentials or the remote is all it takes: the next tick's try goes through. `crew doctor` checks that each project's origin, and its evidence repo when it has one, takes a fetch and a dry-run push, and that `gh` reaches the project's repo. A dry run doesn't show a rule or hook that refuses the real push.

**Stops partway.** Work committed here survives a pause, a crash or a reboot in the worktree, and the next driver pushes it. `crew host down` still refuses while a task's branch holds commits origin lacks, and now while the evidence clone does too; `--force` still leaves them behind. Each `stepped` record names the commit origin's branch was at (`origin_head`). So for a branch gone from origin after its PR opened, host down goes on when a record shows that origin held the commit the branch is at, and otherwise refuses.

**Another machine.** A driver makes the worktree of a task it runs when this machine has none (`driver_worktree.go`): the task moved here, or someone removed the folder. The worktree is on the task's branch, with every commit it has here or on origin. A branch that's in neither place starts from the task's base, and so does a spike's that isn't here. One that has gone different ways here and on origin waits for a person. A task that waits on someone gets its worktree when it has commits to push, or else with its next move. One that's over gets none. While a restack that crew was stopped in is open, the branch stays where it is, here and on origin, until its worktree is made: the restack is then settled as its record says. It waits for a person instead when either branch is at a commit the record doesn't name, when the task has another branch now, when its branch is in neither place, or when this machine doesn't have the rebased commit on record. The same goes when the worktree is here, but on no branch. A `worktree_begun` record, written before the folder is made, stays open until the setup has finished. Until then no call starts there, and the next driver removes the folder, and makes it again. What it can't remove, such as a worktree it was killed making and still locks, waits for a person.

When a machine is lost, the one that takes over (`crew host up --take`) also looks for work that stayed behind (this part is a proposal for after v0.39.0). It reads a task's records back from the newest, twice: the heads named by `stepped` records and by `call_ended` records that returned, against origin's branch, and the commits named by `evidence_committed` records, against the evidence repo. Each read stops at the first commit its remote holds, or at the task's newest `stepped` record into `LostWork`, since an earlier takeover reported what came before it. Every commit read before that point is missing, with the commits under it, which no record names. The step that made one is named by the oldest record that names it: the step whose call a `call_ended` ended, the step a `stepped` record moved out of, or the step the task was in when the evidence was committed. A task with missing commits makes the outside move `Lost` into `LostWork`, whatever step it was in, and the takeover tells the lead which steps' work is missing, with the newest commit of each. `LostWork` waits for a person: `crew release TASK [--to STEP] [NOTE]` sends it back to the step it was in, or to one of the steps the takeover named, and that step's next call starts fresh with those commits and the note at the top of its prompt. Say `Implementing` made A and B, `Exhaling` made C, the task was in `Reviewing`, and origin got only A, from the worker's own push: the lead hears that B was made by `Implementing` and C by `Exhaling`, and the person sends the task back to `Implementing`. The ledger reaches its own origin apart from the branch, so the two can disagree. When the ledger is behind, the newest head it names is one origin's branch holds, and nothing is missing. When a rebase reached origin but its records didn't reach the ledger's origin, the commits it replaced read as missing: the person sees the rebased work on origin's branch and sends the task back to the step it was in. Either way the cost is a person's look at each task the lost machine held work for, and the calls that make the missing work again.

## The steps

Every step, what kind it is, how it runs, and what crew checks of its result before it moves on. "Session" is the worker's session, `WorkerSession` ([Steps, calls and returns](#steps-calls-and-returns)): resumed, or started afresh by `sessionFor` ([How a call runs](#how-a-call-runs)). "Side" is a `SideSession`. "crew" is crew's own code, with no model. A call runs on the task's `model` unless its row names another ([Measurements](#measurements) has which models run worker requests today). A step is entered by the moves in [Move methods](#move-methods), and the list is a sketch ([What's decided](#whats-decided-and-whats-a-sketch)).

For every call, crew checks that the return decodes into its result type (a worker call's into a `Return`, with exactly one of a result and a question), that the worktree is clean and on the task's branch, and that every commit it names is on the task's branch here: whether origin has them yet decides nothing ([When origin is out of reach](#when-origin-is-out-of-reach)). The table adds what each step's call is checked for beyond that. "On the agent's word" is what crew can't see for itself, and why.

| Step | Kind | How it runs | crew checks | On the agent's word |
|---|---|---|---|---|
| `Implementing` | changes code | session, a new one at dispatch; role `implementer` | the head the return names is the branch's; for a fix, a test commit before the fix commit; and a pin commit before the change, or why there's none | that the pinned tests passed and the fix's test failed first, and that the project's checks pass: what they are and how to run them is the project's AGENTS.md, which crew doesn't parse. CI checks the PR later. Reading, setup and the plan leave nothing to check |
| `Exhaling` | changes code, with its own small judgment about its own edits | session: `/simplify`, with its agents on Sonnet | `Taken` > 0 means a commit made by one of the exhale's calls, one refused or that asked a question included. crew counts between each call's heads (`called`, `call_ended`), so its own rebases never count | `Raised` and `Kept`: `/simplify`'s changes that were reverted leave no trace |
| `CheckingSize` | crew's own | crew: the branch's insertions plus deletions against `MAX_PR_LINES` | | |
| `ProposingSplit` | changes no code, and judges nothing: it returns a plan | session | there are two pieces or more; each says what the split question gives and carries some of the branch's own commits, and together they carry all of them; two that carry the same commits say which part each takes; a piece builds only on an earlier one | that each piece is one concern, and which part of a shared commit each takes: whoever answers the question judges |
| `SizeQuestion` | waits | crew asks the question (`crew ask --split`'s record), with the branch's size and all the plan says | the choice in the `answered` record on it, never its words | |
| `SplitChosen` | waits | crew asks the lead, or in a goal its goal lead, to open the pieces, with any of the branch's commits they don't hold, and abandon this task, and passes on what was said with the choice | nothing: the lead's abandon ends it | |
| `Observing` | judges | side: role `casual-observer`, model `Light`, with no shell, in a copy of the branch made for the call, which holds the diff; given the base ref and the purpose `Implementing` returned, and not its summary, which can hold the worker's reasoning | no finding is empty. Its commits and edits go with the copy | the findings: they're the observer's reading |
| `AddressingObserver` | changes code | session | each finding is named once, taken in a commit a call of this step made or declined with a reason. The return the `call_ended` keeps holds the counts and the reasons, and `crew show` lists the declined findings from it | that a declined finding's reason is right: the user reads the reasons in the PR |
| `SecurityReviewing` | judges; high risk with no review on record only | side: role `implementer`, `/security-review` | no finding is empty, and the head and the worktree are as they were, as for `GatheringEvidence`. crew records what it found (`security_findings`) before any fix, or a clean `security_review` | its content |
| `AddressingSecurity` | changes code | session | each finding is named once, taken in a commit a call of this step made or declined with a reason. A change to the branch's own work owes a review (`Addressed`), while every finding declined with no change adds none (`AllDeclined`). crew records each finding, with what was done about it, as the `security_review` | that a declined finding's reason is right: the user reads the reasons in the PR |
| `GatheringEvidence` | judges: runs the check of each criterion with no evidence for the branch's work as it is now, and never commits | session, for the checks a side call to Sonnet didn't rule out first ([evidence is gathered in one step](#results-that-crew-records)) | an item for each of those criteria, naming a commit that holds the branch's own work as it is now (`crew hand-over`'s checks, run early), and `Held` for each; a user check only where a `user_check` record allows one; the head hasn't moved: a call whose commit changed the branch's own work enters the step again (`Committed`), and one that returned leaving an uncommitted change waits for the lead's answer about it. crew records an `evidence` record for each item, with the criterion's words, in the commit with the move, and one whose check failed says so | that the output is what the command printed, and that `Held` is true: crew doesn't rerun checks. The PR shows the output for the user to judge |
| `FixingEvidence` | changes code | session, with what each failed check showed | it names the branch's head. When the branch's own work is still what the failed checks ran on (no commit, an empty one or a merge of the base), it needs a `Summary` saying what was done instead (a service restarted, say), and owes no review of its own (`FixedOutsideCode`) | that the fix makes the check hold: `GatheringEvidence` runs it again |
| `OpeningPR` | writes the PR's text, and changes no code | session writes the text; crew fills `templates/pr-body.md` from it and the evidence records, or takes the whole body it wrote where `PR_CONVENTIONS` is `repo`, runs `gh pr create --draft`, and records `pr` and the body | the branch's head hasn't moved; a one-line title GitHub takes; each field the project's PR conventions have, and none of the others; no code block left open above what crew writes, no Risk heading above crew's, nor an Evidence section where crew adds its own; a text that takes no more than a quarter of what GitHub takes, so the Evidence list has the rest | the text: crew assembles the body around it. The task's tier isn't in it: crew writes that sentence, and each hand-over makes it the tier the task has then. A PR never opens with a text written before the work it holds: `WorkChanged` has it written again |
| `ShorteningEvidence` | rewrites what the PR says of its evidence, and changes no code. A task comes here from `OpeningPR` or `HandingOver` when the PR's body has no room for its Evidence list, and goes back there | side: no role, its instructions and the evidence in the prompt, on the task's own model: what it writes is all the PR shows of each check. crew records each shorter text (`evidence_shortened`) beside the evidence, which stays as it is | the list fits; each text is for evidence the list still has, by its record's ID, is shorter than what's on record, and closes its code blocks; it keeps every web address as it's written, in code or not, with each link outside code still outside it, and, for a check left for the reviewer, the steps to try word for word, until the lead has answered a question one of the step's calls asked; the head and the worktree are as they were, as for `GatheringEvidence` | that a shorter text still says what ran and its result, and adds nothing: crew can't compare the two |
| `Reviewing` | judges | side: role `reviewer`; Codex as crew's own process ([how](#a-review-pass)). crew records the `automated_review` and a `finding` for each finding before any code changes | the review read up to the head its call was asked to read, from the fork point or the last review's head; its reviewers are ones crew knows, and whether the Claude reviewer reported; every finding has a severity crew knows and only the labels it can carry (the checks `crew finding` makes today). It changes nothing, so the head hasn't moved | the findings: they're the reviewers' reading |
| `AddressingReview` | changes code, or settles a finding without a change | session; crew records an `outcome` for each finding, and the PR's new body when there is one | every finding of the review has a verdict and an outcome, whose fields fit its kind, one still open from an earlier review names one before its finding's own, and a match names an earlier finding of the review (the `outcome` record's checks); matched findings agree ([how](#a-review-pass)); a finding that's the user's to decide is left for them, until they have; each commit that fixed one is the branch's own, made since the review, and the return names every such commit ([how](#a-review-pass)); a finding fixed in the PR's description comes with a new PR body ([how](#results-that-crew-records)); and it gives a diagnosis where [The diagnosis](#a-review-pass) requires one | that a fix fixes its finding, which the next review reads; and the diagnosis's content |
| `HandingOver` | crew's own | crew runs `crew hand-over`'s checks, writes the PR's whole body from the records (`gh pr edit`), checks again in case they changed meanwhile, tells of each pass that ran a review since the last hand-over ([who hears](#a-review-pass)), and at the first hand-over runs `gh pr ready` when `pr_mode` is ready, unless the pass ended out of budget while still fixing, or incomplete with its last must or should fix unread ([decided](#whats-decided-and-whats-a-sketch)) | after `gh pr ready`, the PR isn't a draft | |
| `WithUser` | waits: pr-open | crew reads GitHub (`crew sync`, `crew feedback`), git and the ledger for its outside moves | | |
| `MergingBase` | crew's own | crew takes any commits only origin's copy of the branch has, merges `origin/<base>`, and commits and pushes a clean merge. What it can't merge itself goes to `Resolving` with why, and nothing published: a conflict, uncommitted changes in the way, a worktree off its branch, a merge left half-made. When origin's copy is ahead then, as it is when something gets in the way only while crew pushes, the call is told to bring that in first. It makes the merge commit outside the worktree, so the repo's commit hooks don't run on it, and moves the branch here to it only once origin has it. When the task gets another base before the push starts, crew drops the merge and starts over with the new one. A commit made here during the push leaves the two branches diverged, for a person | | |
| `FixingCI` | changes code, or settles red CI with a rerun and no change (a flaky job the branch didn't cause) | session diagnoses and fixes; crew reruns the failed jobs once (`gh run rerun --failed`) when the return says the branch didn't cause it, waits until they've finished (`gh run list`, read again by each driver), and posts why on the PR, laid out as `templates/ci-comment.md` | a fix moved the head; after a rerun, the checks' state from GitHub | `BranchCaused`, for each red commit: the diagnosis is judgment. A wrong "not the branch" costs one rerun, and CI fails again, so it can't hide a defect |
| `Answering` | changes code, or settles a comment without a change | session; crew posts the return's replies when `REPLY_TO_THREADS` is yes, each tagged with its comment's kind and ID, and records a `user_decided` for each decision, or for taking one back, on every finding of its defect that wasn't wholly fixed, and an `evidence_overruled` for each criterion whose check a comment asks to run again | a reply for every comment in the rounds it took up, whatever `REPLY_TO_THREADS` says; each decision names a finding that has an outcome and wasn't wholly fixed, as far as its record shows, no two are of one defect, and one taken back was on record when the call returned; a `Split` names the comment that asked, and its pieces are on the branch and cover its commits; a `SplitChosen` names a comment made after the pieces proposed last reached the user, and never comes with a `Split` | that each reply is right; `crew react` 🚀 sent as work started |
| `Restacking` | crew's own | crew, in the worktree once it's clean: the rebase, then crew's push, with a lease and only over commits the branch here has held ([Who pushes](#when-origin-is-out-of-reach)), a retarget and `base` when the restack needs them. A task given another base (`base_given`) comes here too while its branch may hold its old parent's commits. `ResolvingRestack` moves it, and the call goes on record (`base_call`). crew tries the rebase itself first when it loses nobody's work: nobody has moved the branch, the old parent merged, and the new base has its work | `git log <onto>..HEAD` holds only the task's commits; origin has the rebased head | |
| `ResolvingRestack` | changes code | side: role `implementer`, model `Light`, as today's restack session | the head is on the new base; past it, only the task's own commits; no conflict markers in the diff | that the resolution keeps both sides' behaviour, and that the project's checks pass: CI checks them, and `JudgingResolution` judges the resolution when a review has read the branch |
| `JudgingResolution` | judges | side: no role, model `Light`, with its instructions in the prompt: no agent definition fits so narrow a look. It reads only the resolution: how the settled branch differs from what git makes of the task's work on the base by itself ([how](#a-review-pass)). crew posts its verdict on the PR from the return: what conflicted, how it was settled, and review or not, and why | `Conflicts`, `Settled` and `Why` aren't empty, and fit in a comment; the head and the worktree are as they were, as for `GatheringEvidence` | `NeedsReview`: whether the resolution needs a review is the step's judgment. A wrong "no review" is on the PR in the verdict, where the user reads it |
| `Retargeting` | crew's own | crew: `gh pr edit --base`, and `base` | the PR's base is the task's base | |
| `Resolving` | changes code | session | the branch holds the base's commit crew stopped at, or a later one; after a merge it holds every commit it had, and after a move only the task's own commits past the base, with no merge, none of the parent's and no copy of one; no conflict markers in its changes that weren't there before the call | that the resolution keeps both sides' behaviour: the evidence gathered before the hand-over and CI check it, and `JudgingResolution` judges the resolution when a review has read the branch |
| `Blocked` | waits | crew records the question with `crew ask`'s code; the status follows from the step | an `answered` record on the question | |
| `BaseQuestion` | waits | crew asks the lead, or in a goal its goal lead: a step's base check, as it starts, found the task's parent abandoned. The status follows from the step | an `answered` record on the question. The lead sets the base (`crew set <task> base`) before answering: the step checks it again, and asks again when it hasn't changed | |
| `Stopped` | waits: nothing restarts it, and its status is needs-input ("stopped by you") | | | |
| `LostWork` | waits: a person picks the step it goes back to, and its status is needs-input ("lost work with <host>") | | | |
| `Trying` | changes code, thrown away; its conclusion is a report, not a judgment of the branch | session, a new one at dispatch; the time box is in the call's prompt, and crew sets the call no limit (Isaac, 2026-12-11). crew records `concluded` from the return | nothing pushed: origin, as last fetched, has no branch for it; a conclusion | the report and the conclusion: a spike's answer is its judgment |
| `WithReader` | waits: reported | crew tells the report's reader: the goal lead for a goal's spike, through `crew goal followup`, else the user. The worktree and the local branch stay. `crew dismiss`, once its reader is through with the report, moves it to `Delivered` | | |
| `Delivered`, `Abandoned` | ends the task | | | |

### Where implementer.md's steps go

Every step of every workflow in `agents/implementer.md`, as a step above or as work within one.

| implementer.md | In the design |
|---|---|
| First run 1–3: read the task and the code, set up, design and plan | work within `Implementing`. They leave no trace crew could check, and "set up" is the repo's, in AGENTS.md. A spike branches at step 3 today; crew branches at dispatch instead, from `kind` |
| 4: pin behaviour, or prove a fix's defect; implement, commit, push, run the checks | `Implementing`. The worker's pushes are a hedge against losing the machine mid-call; crew pushes ([When origin is out of reach](#when-origin-is-out-of-reach)) |
| 4: check the base | work within each `BaseChecked` step, as it starts: crew checks the branch is on its base (`restackReason`, `refuseOffBase`), as origin's base last fetched ([When origin is out of reach](#when-origin-is-out-of-reach)), and makes a clean rebase and points the PR at the base. It makes the move `Conflicted` when moving the branch needs judgment: the rebase conflicts or would change the branch's own work, the worktree is off its branch or holds uncommitted changes, or someone gave the task a base that takes a call, as in `Restacking`. That call's return is refused while the branch is off the base. When someone moves the branch off it later, the step waits for them to move it back or give another base. It makes `AskedBase` when the task's parent was abandoned. With no move due, a worktree off the task's branch fails the step, and its call doesn't start |
| 4: the exhale; the size check | `Exhaling`; `CheckingSize` |
| Split proposal 1–2; 3 (at the size check, no summary) and 4 (ask); 4, "split as proposed" | `ProposingSplit`; `SizeQuestion`; `SplitChosen` |
| 5: the observer, and acting on its findings | `Observing`, then `AddressingObserver` |
| 5: the repo's own review agents | work within `Implementing`. crew can't know a repo's agents; the return's summary names them |
| 5: the security review, and acting on its findings | `SecurityReviewing`, then `AddressingSecurity` |
| 6: record the evidence; fix a failed gate | `GatheringEvidence`; `FixingEvidence` |
| 7: open the PR | `OpeningPR` |
| 8: record the PR and the proposals | work within `OpeningPR`: crew records the PR. Proposals stay the worker's, in any call, on its word: what's worth keeping is judgment |
| 9: automated review, run the reviewers (the skill's steps 1 to 4) | `Reviewing` |
| 9: automated review, check, settle and act (the skill's steps 5 and 7, and the workflow's step 2, matching included) | `AddressingReview` |
| Automated review 3: clean, again, out of budget, or incomplete | the move out of `AddressingReview` ([A review pass](#a-review-pass)) |
| Automated review 4: the summary | work within the `HandingOver` that the pass's ending moves into, so a pass can end while GitHub doesn't answer: crew renders `templates/review-comment.md` from the records and posts it when `REVIEW_SUMMARY` is yes, or edits the one already there. [Who hears that a pass ended](#a-review-pass) says what it does when the setting is no |
| 10: hand over, mark the PR ready | `HandingOver` |
| 10: the report (and review rounds' 11, restack 7) | the return's summary, which crew writes to the Log |
| Spike 1: try the path, within the time box | `Trying` |
| Spike 2: write the report | work within `Trying`: the report is the task file's context, and crew doesn't read prose |
| Spike 3–4: record the conclusion, hand over | the move `Trying.Concluded`, to `WithReader`; the worktree is clean, as `crew hand-over` checks today |
| Review rounds 1: react 👀 | crew, beside each of `Answering`'s calls, through `crew react`'s code |
| 2: read the rounds and the decisions | work within the round's call |
| 3: a conflict with the base | `MergingBase`; a conflict goes to `Resolving`, then to `JudgingResolution` when a review has read the branch. Evidence from before it counts when the branch's own work is as it was, as after a clean merge, or when `GatheringEvidence`'s judge says the change can't affect it. A stacked task's round waits for its restack |
| 4: red CI | `FixingCI` |
| 5: address each comment | `Answering` |
| 5: react 🚀 as work starts | the worker runs `crew react` mid-call, on its word: it's a courtesy to the reviewer, not a state, and skipped when GitHub doesn't answer |
| 6: commit, push, rerun the evidence | the commits within `Answering` or `FixingCI`; the evidence in `GatheringEvidence` ([Evidence is gathered in one step](#results-that-crew-records)) |
| 7: reply | work within the move out of `Answering`; crew checks each reply is on the PR |
| 8: automated review requested | `WithUser.ReviewAsked`, last of `WithUser`'s moves, so the pass reads what the other rounds changed. It takes up every request made so far; one made while the pass runs waits for it to end. crew reacts 👀 and 🚀 to each comment that asked, beside the calls of the pass's reviews |
| 9: close proposals | work within `Answering`: the worker runs `crew set` on its proposals, on its word, since whether a round did a proposal's work is judgment |
| 10: tick the rounds and hand over | `HandingOver`. The `stepped` record into a round's step names the last round it took up, so it takes up each round once |
| When the user decides a finding | work within `Answering` |
| Split proposal, at the end of a pass | work within `Answering`, then the move `Answering.SplitChosen` ([A review pass](#a-review-pass)) |
| Stacked tasks: the parent moved, before hand-over | each `BaseChecked` step's base check, as for first-run step 4 |
| Restack 1, 4 and 5: rebase, force-push, retarget and record the base | `Restacking`, or `Retargeting` when there's nothing to rebase |
| Restack 2 and 3: resolve conflicts, run the project's checks | `ResolvingRestack`, then `JudgingResolution` when a review has read the branch. Evidence from before it counts when the branch's own work is as it was, as after a clean rebase. A clean rebase by crew runs no checks: CI on the PR runs them, which is a change from today |
| Restack 6: log, hand over | `HandingOver` |
| When you're blocked 1: ask with `crew ask` | the move `Asked` |
| 2: set needs-input | `Blocked` |
| 3: the answer comes back | `Blocked.Answered` |

No section of implementer.md stops a worker: today you stop one in agent view. Here a stop is the user's move, `Stop` ([Watching and steering a call](#watching-and-steering-a-call)).

### A review pass

**The review budget.** A pass is the reviews counted from a start: `OpeningPR.Opened`, `WithUser.ReviewAsked`, `HandingOver.RefusedNoReview` or `JudgingResolution.NeedsReview`. The budget is `AUTO_REVIEWS` less the reviews run since the newest start, which crew counts from the `automated_review` and `stepped` records. A pass the user or the judge asked for (`WithUser.ReviewAsked`, `JudgingResolution.NeedsReview`) runs at least one review, so its budget starts at 1 when `AUTO_REVIEWS` is 0. No move asks whether a pass is open, only what budget it has left ([decided](#whats-decided-and-whats-a-sketch), 2026-12-14).

**A pass ends three ways.** Each ending is a move into `HandingOver`, which tells of it; crew logs the pass as the Log line says today.

1. **Clean**: `Reviewing.Clean` or `AddressingReview.Clean`. `AutomatedReview.Clean()`, which `AddressingReview.Clean` takes, says whether a review is clean, from the findings' and outcomes' records: the Claude reviewer reported, and nothing was fixed at must fix or should fix, except in tests alone, as the author reports it (`in_tests`), or in the PR's description. The pass's summary, in a project that has one, says that no review has read those fixes in tests, and names their commits unless a rebase has replaced them.
2. **Out of budget while still fixing**: `AddressingReview.OutOfBudget`, with the diagnosis below.
3. **Incomplete**: `Reviewing.Incomplete` or `AddressingReview.Incomplete`. The PR says no complete review read the branch.

A pass goes on through `AddressingReview.ReviewAgain`, and through `GatheringEvidence.AllHeldForReview` when the step owes a review.

**An owed review rides on the step** ([decided](#whats-decided-and-whats-a-sketch), 2026-12-16). `GatheringEvidence`, `FixingEvidence`, `SecurityReviewing` and `AddressingSecurity` each carry `ReviewOwed`: the branch holds a change no review has read, and it's owed one. `FixingEvidence.Fixed` sets it, for a fix that changed the branch's own work, and so does `AddressingSecurity.Addressed`, whose step changed that work too; `JudgingResolution.NeedsReview` sets it for the resolution, and `GatheringEvidence.Committed` and `SecurityReviewing.Committed` for a commit that changed the branch's own work while the task was at that step, by a call that may change no code or while a question was open. After a refused hand-over, a commit made since that hand-over began counts too. So does one made while a review ran just before that hand-over: the move out of `Reviewing` records the head the reviewers read. `OpeningPR.WorkChanged` sets it for work that changed while the PR waited to open. `GatheringEvidence.SomeFailed` passes it to `FixingEvidence`, and `FixingEvidence.FixedOutsideCode` (a fix that left that work as it was) passes it back, so a failing gate never drops it. A security review passes on what `GatheringEvidence.SecurityOwed` gave it, through `AddressingSecurity.AllDeclined` too. Every other way into `GatheringEvidence` enters it with nothing owed. Once every check holds, the step's own value and the budget pick the move: `AllHeld` whenever there's no PR yet and `pr_mode` isn't none, since any review that opening the PR leads to reads the whole branch; with the PR open, `AllHeldForReview` when a review is owed and the pass has reviews left; and `AllHeldNoPR` otherwise, which with `pr_mode` none is always, since there's no PR to review. The driver reads no earlier `stepped` record to pick it. Only the budget is counted from the records, as a count across a pass.

**A conflict settled after a review** ([decided](#whats-decided-and-whats-a-sketch), 2026-12-16). `Resolving` and `ResolvingRestack` each have two moves out: `Resolved` goes straight on when no automated review has read the branch, when the step it goes back to is `Reviewing`, which reads the resolution anyway, or when the branch holds only what git makes of the task's work by itself; `ResolvedAfterReview` goes to `JudgingResolution`, carrying the conflict and where the task was going. Its verdict picks the move: `NoReview` goes on there, and `NeedsReview` starts a pass, which runs at least one review ([the budget](#a-review-pass)). It goes through `GatheringEvidence` first, since the resolution changed the branch's own work and a review only reads a head whose gates hold: `AllHeldForReview` enters the review once every check holds. A clean rebase or merge doesn't change the task's own work, so nothing judges it, and no hand-over refuses for it.

One comparison says whether a resolution is judged, and is what the judge reads. crew has git put the task's work, as it was before the conflict, together with the base the branch is on now (`git merge-tree --write-tree`), which leaves markers where the two conflict, and diffs that with the settled branch. So it holds all that the settling calls changed, for a merge and a rebase alike: what they made of each conflict, the changes left in the worktree that they committed, and the fixes they made for the checks. A merge's remerge-diff leaves out the commits after the merge, and a range-diff shows a commit written anew as one dropped and one added.

A task leaves `Resolving` or `ResolvingRestack` only once origin has the resolution, and waits there while origin is out of reach or refuses the push. If it moves to another machine meanwhile, and the commit the conflict was settled at is neither there nor on origin, crew asks the user, and settles the conflict again once they answer.

Once a rebase is pushed, only the machine that made it holds the commits it replaced. So a task that moves to another machine before its resolution is judged can't have it judged there: crew takes `NeedsReview` without a call, and posts no verdict. When the machine lacks the settled branch too, crew first gets it from origin, and waits while origin is out of reach. If origin no longer has it, the branch was rewritten there, and crew takes `NeedsReview` as well.

crew posts the verdict once origin's branch holds the resolution, one comment for each conflict judged, whatever `REVIEW_SUMMARY` and `PR_CONVENTIONS` say. A verdict GitHub will never take, on a PR whose conversation is locked, holds the task at the step until a person unlocks it. When the branch's own work changed while the resolution was judged, by the judge's call or anyone else, the task takes `NeedsReview` whatever the verdict. The comment speaks only of the resolution, so it stays true then.

**The diagnosis.** It's written by the `AddressingReview` call that follows the pass's last review: crew's prompt tells it that this is the last review the pass may run (`diagnosisTold`), and its return has a `Diagnosis` that crew requires when what was fixed at must or should fix needs another review (`checkDiagnosis`). The prompt gives it every finding of the pass's reviews with its outcome, from the records, since its session may not hold them all. It says what the findings have in common, whether a line of the brief or the design steered into it, and a way out. crew passes it on in the PR without deciding from it, and keeps it in the call's `Result`.

**Who hears that a pass ended.** The hand-over tells whoever asked for the pass, once its checks hold and before its move to `WithUser`:

- With `REVIEW_SUMMARY` on, the PR gets one summary comment for each pass.
- With it off, the lead's news says that the pass ended and how. With `REPLY_TO_THREADS` on, each PR comment that asked for the pass also gets one reply: how many reviews ran, how they ended, and what came of the findings.

crew works out the passes from the records (`reviewPasses`): a review belongs to the pass started last before it. So two passes that end before one hand-over are each told of, the first with how the second ended in place of what it left unread, and a review recorded before the driver's first pass is in none. Every later hand-over brings what the PR says of each pass up to date, since a review or a fix made since changes what's true of it. When a pass runs another review after a hand-over, for a gate's fix say, with `REVIEW_SUMMARY` off the lead hears how it now stands.

A driver stopped here leaves the next one to do it again. It finds crew's own comments by their hidden tags and edits them, so the PR holds each once. The lead's news is written just before the move, so a stop between them has the lead hear it twice.

**Where the PR tells the user.** crew writes what no review read from its records and the branch (`unreadIn`), with the diagnosis when the last review's pass ran out of budget. A review that no reviewer finished read nothing, so the one before it counts as the last.

**What a review read is on its record.** `AutomatedReview.Read` holds a `Patch` for each of the branch's own commits in the range: its SHA, and the ID `git patch-id` gives what it changes (a merge's is its SHA, since a rebase drops it). The ID outlives a rebase that leaves the change alone. Two commits can make the same change, as when a fix is undone and then redone. crew tells them apart by SHA, and after a rebase by their order (`counterparts`). So crew can tell whether a review has read any commit on the branch (`patchesRead`, `patchesNotIn`), whichever step made it and whatever moved the branch since. A commit whose change was altered, in settling a conflict say, has another ID and counts as unread. So does a commit made while a review ran, which is on the branch and not on the review's record.

**What the hand-over names.** It names the branch's own commits that no review read, less those made at `FixingCI` or `Answering`, which skip automated review by design. crew works those out by comparing the branch as it was when the step was entered and left (`Stepped.Head`). When this clone lacks one of those heads, the commits are named, since no review read them. A merge is never named: a resolution is on the PR in `JudgingResolution`'s verdict, unless the task moved to a machine that couldn't judge it. When the branch no longer holds the head the last review read, crew says that it's been rebased since, and names the commits by subject, with no SHAs. Each commit is listed with the findings it fixed, from the outcome records.

**A review whose record doesn't say what it read** has no `Read`: `crew automated-review` recorded it, or crew did before it kept that. The commits up to the head it read are then neither read nor unread: crew says that it isn't known, and doesn't list them. After a rebase it can't tell which came later, so that goes for every commit no other review read. Once a later review has read the whole change, nothing is left unknown.

`crew show` says the same as the PR, whatever the settings. By setting (`PR_CONVENTIONS`, `REVIEW_SUMMARY`):

| `PR_CONVENTIONS` | `REVIEW_SUMMARY` | Where |
|---|---|---|
| `crew` | yes or no | a "What automated review may not have read" section in the PR body, written at each hand-over from the records with the Evidence list. It works either way, since crew writes the whole body |
| `repo` | yes | the last pass's summary comment: it ends with the commits and the diagnosis. Each later hand-over edits that comment when the list has changed (a second post in the same pass edits the first, as `crew review-summary` does today), so a fix after the pass ends is on it too. If the comment is gone, or GitHub won't take it, the lead's news names them |
| `repo` | no | the hand-over's notice (the lead's news, which `crew status` shows and the lead reports), with the PR left alone ([decided](#whats-decided-and-whats-a-sketch)): the body is the repo's own, byte for byte, and the project wants no summary comment, so no place on the PR fits |

**Who writes the briefing, and how Codex runs.** crew writes the reviewers' briefing (`reviewBriefing`), as it does the observer's: a template with the headings of the skill's step 3, whose scope names the range and whose stated intent holds, verbatim and no more, the user's quoted request, the user's recorded decisions, the user's review comments, the PR's title and body as crew has them on record, which may differ from what GitHub shows, and the commits' messages. The brief's objective, gates and Context stay out, so a reviewer doesn't inherit the lead's framing; the gates still show in the PR body's Evidence list, where it has one. For how to verify, it points at the repo's AGENTS.md, where the skill quotes the commands: picking them out takes judgment, and no call writes it. It's made from the records, the task file and git, and says so when the request, the PR's title or its body isn't there. The title is only in `OpeningPR`'s return, so a PR opened before the cutover has none. Each reviewer's prompt points it to the rubric, which is the skill's but for how to report, and says what every field of its report means. Later reviews also get the earlier-reviews file the skill describes, read after the reviewer's own findings. crew writes it from the records alone (`earlierReviews`): each finding in its reviewer's words, with where it points, its severity, its outcome and the user's decision. A finding recorded before the cutover has no words there, since only the task file holds them. **crew picks the review's range by the rule in the `pr-review` skill's step 2** (`nextReviewRange`: from the last reviewed head when it is an ancestor of the branch with commits after it and the fork point is the same, otherwise from the fork point). It's deterministic, so no call makes it. `Reviewing` has no worker. Codex, when it's turned on, runs as crew's own process, through `crew codex`'s code, not through the agent interface, as the skill runs it today. Its final message is held to a JSON schema of its own (`CodexReport`). Both reviewers read the branch cold, each in a copy of its own: a clone at the review's head, beside the worktree, with no remote and only what's committed. So nothing a reviewer does there reaches the task's work or the other reviewer. Each run of a reviewer starts from a fresh copy (`freshCopy`), and crew removes the copies once the review is over (`reviewCopies`).

**How often a reviewer runs.** crew runs Codex beside the Claude reviewer's call, and shows neither the other's findings (`runReviewers`). A run that gives no return, because it failed or died, is made once more. After a second one, the review goes on without that reviewer and gives it as failed. A report crew can't record (`checkReport`) goes back to the reviewer that wrote it, with every reason, and the other's is kept. crew asks the Claude reviewer again in the same session, up to the step's retry limit, and then asks its question as at any step. Codex has no session to ask again in, so such a report counts as a run with no return, and its next run is told why. A usage limit on the Claude reviewer ends the review with none returned, and the next driver runs both reviewers again. One on Codex is a run with no return. The Claude reviewer's report is on record as its call's end, so a driver that stops leaves it to the next. The call's record names the range it was asked to read (`Called.Range`). Once the range has moved, no run made for the old one counts, not as a report, nor as a session to resume or a try: both reviewers start again on the new one. Codex's report isn't on record, so the next driver runs Codex again. But crew writes a `codex_started` record before each run of Codex and a `codex_ended` one, with its cost, after it. So the review's `CodexRuns` holds every driver's runs, those of one that stopped or died included.

**Who matches the findings.** No call between the reviewers and `AddressingReview` ([decided](#whats-decided-and-whats-a-sketch), 2026-12-14). crew records every finding with the severity its reviewer gave, and joins no findings that are one defect. `AddressingReview` then does the author's part (the skill's steps 5 and 7): it matches the findings that are one defect, checks each against the code, gives each a verdict and the severity it holds it at, settles `PreExisting` against the fork point, and acts. It records a match on the later finding's outcome, which names an earlier finding of the defect (`same_as`), since the match is the author's judgment and the finding records keep the reviewers'. crew then shows and counts the two as one defect (`recordedReview.defects`). When crew records the review, it points a finding its reviewer marked a repeat at the latest finding of that defect on record. It marks the new one flipped when that finding was settled as not a defect and the new one is held at must fix or should fix (`recordReview`).

**How matched findings agree.** They have the same verdict, severity and outcome, word for word, though the commits may come in another order. crew reads the first's for them all, so a difference would be lost: it refuses such a return, and names the fields. Two things may differ:
- `StillOpenFrom`: when the defect is still open from an earlier review, only the findings that repeat the one left there give it. The others are left for the user with a why.
- Their labels: a finding keeps only those its reviewer gave it. A must fix or should fix is proposed only when it's `PreExisting`, so a defect that only some of its findings call pre-existing is fixed or left for the user.

**Which findings stay with the user.** A disputed or uncertain finding, a repeat of one that an earlier review left for them, and one that an earlier review settled as not a defect and this one holds at must fix or should fix. crew refuses a return that settles one of the last two in another way before the user has decided it.

**How a return accounts for the commits.** A call may have left commits and never returned: it was stopped, hit a usage limit or asked a question. The next call may not know of them. So crew doesn't ask which call made a commit, or how that call ended. A return names each of the branch's own commits since the head the review read: in the outcome of the finding it fixed, or in `OtherCommits`, with why it fixed none. crew refuses one that leaves any out, and lists them.

**Whether the fixing steps check their base.** None of `FixingEvidence`, `AddressingReview` and `AddressingSecurity` is a `BaseChecked` step. Each follows a step that checked its base as it started, and works on the head that step read: a rebase inside it would move the head under the findings or the failed criteria it was given. The next `BaseChecked` step checks it (`Reviewing`, `GatheringEvidence`, `HandingOver` always), and a conflict found there is `Conflicted`, as for any other.

**The bound on a check that keeps failing.** `GatheringEvidence` and `FixingEvidence` can send a task round and round. crew bounds that loop as it does refused hand-overs ([What crew checks](#what-crew-checks-of-a-result)), counting the `SomeFailed` moves, whichever criteria failed: at the third since the last hand-over that passed or the last answered question, it asks the lead before another fix. An `AddressingReview` loop is bounded by the pass's budget. Through `GatheringEvidence.AllHeldForReview`, a gate fix made after a clean pass costs one review more.

**How a split asked for on the PR runs.** With the pass question gone, a split is the user's comment. It's an ordinary round: the comment goes to `Answering`, which has a `Split` in its return: a `SplitPlan` it proposes (the same plan `ProposingSplit` returns) and the comment that asked for it. crew puts the pieces under its reply to that comment, and in `crew show` and the hand-over's news, which are all the user has when `REPLY_TO_THREADS` is off. A later comment, "split as proposed", is another round: `SplitChosen` names that comment, and the round ends in `Answering.SplitChosen`, as the size check's ends in `SizeQuestion.Split`. The choice is of the pieces proposed last. crew refuses it when there are none, or when the comment was made before they reached the user, by the time of crew's reply on GitHub or, with none there, of the hand-over. The branch may have changed since the proposal, so crew's ask gives each piece's commits as the branch has them now, and names the branch's own commits that no piece holds. It quotes every comment of the round, since a change to the pieces may be in another one than the comment that takes them. The pieces are proposed from the branch and its reviews, as `implementer.md`'s "Workflow: split proposal" says. No step is added, and the user's other answers ("review it anyway", "take it as it is") are a `crew review` and a comment that says nothing needs doing.

## The call

### How a call runs

A call is one `claude -p` run, started by crew through [the agent connection](#the-agent-connection) and run to its end. This is what its Claude Code implementation runs, in a sketch that rests on the live checks; nothing outside that implementation sees these flags. Item 2's spike ran them with a scratch `--agent` and `--settings`, and all it tried held. It didn't try `--autocompact`, `--add-dir`, `--effort`, crew's real profile and settings, `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS` or `BASH_MAX_TIMEOUT_MS`:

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
- **Input and output.** The call prints each event on stdout as it happens, one JSON line each: the worker's messages and tool calls, its subagents' (`--forward-subagent-text`, tagged with the `parent_tool_use_id` of the Agent call that started them), each message crew sent, echoed (`--replay-user-messages`), `command_lifecycle` events for each message sent with a `uuid`, tasks as they start and end (`task_started`, `task_notification`, `background_tasks_changed`), and a `result` line at the end of each turn. stdout goes straight to the run file, `runs/<project>/<task>/<call>.jsonl`, so the call writes it whether or not its driver is alive. The run file is in Claude Code's format, and only the implementation's `Read` decodes it, into crew's events. stdin is a pipe the driver holds, to send notes and the interrupt (see [Watching and steering a call](#watching-and-steering-a-call)). For `Read` (L12, L15):
  - A subagent's closing words are a text block of its own, under its `parent_tool_use_id`, so `Read` makes them the subagent's `Said` like the rest of its text. The spike saw them come as its `SubagentHandback` tool call's `message`; Claude Code 2.1.333 keeps that tool behind an opt-in, and in `-p` they came as text in every recording made since. Thinking blocks come through empty.
  - `Call.Send` sets each message's `uuid`, so it knows the ID in advance, and Claude Code then gives `command_lifecycle` `queued`, `started` and `completed` events for it. `Queued` comes at `queued`, and `Taken` at `started`. The echo is no sign of its own: it's printed about when the message is taken in, and its `timestamp` is when the message was written.
  - `Read` holds a `TurnEnded` back while a message has `started` and not yet reached `completed`, so the driver never closes stdin on one still being answered.
  - Foreground commands give a `task_started` too. Only `background_tasks_changed` lists the background work.
  - `rate_limit_event`, `system/thinking_tokens`, `keep_alive`, `tool_progress`, `system/task_progress` and `system/task_updated` lines can be skipped.
- **The schema** is generated from the step's result type (`Return[R]`, below) with [invopop/jsonschema](https://github.com/invopop/jsonschema), so the prompt, the schema and the Go code can't disagree. In this sketch it writes every type out in place rather than by reference, so the agent needn't follow `$ref`s. It also drops the reflected `$schema`, which Claude Code refuses (L2):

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

  `Schema[Exhaled]()` gives, in the scratch module below: `{"properties":{"result":{"properties":{"raised":{"type":"integer","minimum":0},"taken":{"type":"integer","minimum":0},"kept":{"type":"string"}},"additionalProperties":false,"type":"object","required":["raised","taken","kept"]},"question":{"type":"string"}},"additionalProperties":false,"type":"object"}`. That exactly one of `result` and `question` is set stays crew's check, at decode.
- **The session.** crew chooses a fresh session's ID before it starts (`--session-id`, L4), so the `called` record names the session before there is one (review-plan item 13's "a session is on record before it starts"). Whether a worker call resumes the task's worker session or starts it afresh is one function, `sessionFor`, over the `called` and `call_ended` records: afresh when there's none yet, it can't be resumed, the last call ran on another host, the model, effort or fingerprint (`Agent.Fingerprint`) changed, or it's cold (`Agent.Cold`, which for Claude Code is today's `coldResume` rule: [What's Claude Code's](#whats-claude-codes-and-where-it-lives-now)). A side call (the observer, the security review, the reviewers, a restack's conflict) starts a fresh session of its own. Only when crew refuses its return does the step's next call resume that session, by the same rules, so the work it did isn't paid for twice (Isaac, 2026-12-17).
- **The end of a call.** The driver closes the call's stdin (`Call.CloseInput`) once it has a return (a `TurnEnded`), every message it sent has been taken in (`Taken`), and no background task is running (the newest `background_tasks_changed`, L15). It checks again at each later event, since no further result may come. A closed stdin tells a `-p` run that no more input comes: it exits once the background work it started is done ([headless.md, "Background tasks at exit"](https://code.claude.com/docs/en/headless#background-tasks-at-exit)). No step's call has a deadline, a spike's included: it runs as long as its work does (Isaac, 2026-12-11). So the implementation sets `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS` to 0, and the run waits for a background subagent or workflow however long it takes, where its 10-minute idle cap would drop the result. A Monitor watch and a single command keep limits of their own, which [ARCHITECTURE.md's assumptions about a call](../ARCHITECTURE.md#claude-code-a-call-through-the-agent-interface) give. The agent may give a command up to 4 hours (`BASH_MAX_TIMEOUT_MS`), half a workday, past which the worker has to shorten it (Isaac, 2026-12-17); a call may run several such commands, one after another.
- **The return** is the run file's last `result` line that isn't empty. Claude Code ends each turn with one, holding `structured_output` (the result, held to the schema) and the fields L1 lists, which `Read` turns into an `agent.Return`. crew reads it from the run file, not a pipe, so it survives crew stopping first.
  - Background work can start another turn after a result (headless.md), so a later result replaces an earlier one.
  - Some `result` lines are empty: 0 turns, no `terminal_reason`, `structured_output: null` and no `result` text. They come after a background notification that needs no turn, and first in a resume after the group was ended. `Read` skips them, so one never replaces a real return. A hook that blocks a prompt answers with 0 turns too, but with its message in `result`; that one isn't skipped, and is a `Failed` with the message as its `Why`.
  - A turn with `terminal_reason: completed`, `is_error: false` and a null `structured_output` is `ErrNoResult`, since that's what a schema the agent can't meet gives (L2). The agent's reason is in the line's `result` text. With `is_error: true`, the turn reports a failure: a `Failed`, with that text as its `Why` (A21).
  - An error the API returns ends the turn `api_error`, not `completed`, so it's a `Failed` with the line's `result` text as its `Why`. A model Claude Code doesn't know is one: its reason names the model (A21).
  - Usage comes from that same line's `modelUsage`: each model's tokens and its `costUSD`, kept apart by model, which add up to `total_cost_usd` (L1 and L8 say what each field covers). A resumed call starts from what Claude Code saved of the earlier calls' spend, and it saves that only when a process exits normally ([cost tracking](https://code.claude.com/docs/en/agent-sdk/cost-tracking), 2.1.277). So `Return.Usage` holds the session's totals, and the driver records the call's share in `call_ended`: those totals less what the session's earlier calls that exited normally recorded. `usage`'s `iterations[-1]` is the last request, whose input, cache write and cache read are `Usage.Context`.
    - A call cut short before any turn ended records no usage, so any of its spend that Claude Code saved falls to the next call. So does a call that was done only as crew went to end it, since nothing says whether it exited by itself first. What a resume restores after `Group.End` isn't checked.
    - A result whose totals are all zero, as a crash's may be (the same page), says nothing. The driver keeps the totals of the `TurnEnded` before it, and with none the call records no usage.
- **The group.** Every process the call starts runs in the call's group, `crew-call-<task>-<call>`, so crew can end them all ([below](#ending-a-call-and-everything-it-started)).

### Ending a call and everything it started

A stop, a pause, a merge or an abandon ends a call and everything it started: its background commands, its subagents, its MCP servers, a dev server it left running. So does a call's end with no return crew can use: a usage limit, the agent's error, a call that didn't start or one cut short. What a call that returned leaves running is left alone, unless a stop came while the call ran. Each call runs in a group of its own, and ending the group ends them all. The group is one small type in package `cmd/crew/proc`, whose methods `group_linux.go` and `group_darwin.go` each define, as `services_linux.go` and `services_darwin.go` do for services, so callers never branch on the system. A Go interface type would have one implementation in each build, so it would add nothing.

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

**On Linux, a cgroup.** `Command` runs `systemd-run --user --scope --unit <name> --collect --quiet -- <name> <args>`. systemd-run puts itself in a new scope unit and then becomes the command, so the driver's pipes and the pid are the call's own. A cgroup holds every process started in it, whatever that process does: one that calls `setsid`, double-forks or changes directory stays in. `Running` reads the scope's `cgroup.procs` (its path from `systemctl --user show -p ControlGroup`). `End` is `systemctl --user kill --signal SIGTERM`, then `SIGKILL` after the grace. A driver taking over from a dead one finds the group by its name, which the `called` record gives, so it needs no pid. The call also no longer leans on the tick service's `KillMode=process` to outlive the tick: its scope is a unit of its own. crew already needs the user's systemd for its timer. Checked on this machine (systemd 262, cgroup v2), with a shell in place of `claude`:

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

The marker is likely the look that matters. On Linux, Bash commands leave the call's process group (L16), so a Mac's process group will very likely hold `claude` and its MCP servers but no Bash command. If a Mac's `ps -E` doesn't show the marker (L16), a stop finds the Bash commands by their working directory (L11), which misses any that left the worktree, and says what it couldn't find. The marker is kept only for the Mac: on Linux the cgroup finds every process, so the `/proc` scan for the marker goes.

Neither finds work handed to a daemon: a `docker run` container, a `launchctl` job, a `systemd-run` unit the agent started itself. The reply to a stop says that the call and everything it started has ended, or names the processes that still run. It also says that crew can't see work handed to a daemon, a `docker run` container say.

Today's `proc.go`, `proc_linux.go` and `proc_darwin.go` (`stopProcessesIn`, for `pause --force` and `crew cleanup`) move into the same package, and the Mac's group uses their look at working directories.

### Who runs it

`crew tick` stays a one-shot run every 3 minutes, and only runs other crew commands. When a task has a move to make, tick starts `crew drive TASK` as a detached process of its own and goes on. Tick tells that from what `crew sync`, `crew feedback`, the records and git (from `441-work-reaches-origin`, a branch holding work origin lacks too) already hold, and makes no GitHub call of its own. It goes by the function the driver itself goes by (`nextWork`), which only reads, so the rules for a move are in one place, and adds what holds a driver back (`driverDue`). A pause holds a call, and the moves that lead to one or change the branch or the PR (a round, a restack, a retarget); a stop holds the same, and a usage limit only what leads to a call. None of them holds the end of an open call, or the last move of a merged or abandoned task. A driver that finds nothing to do but wait doesn't start, so when a task that's with the user can't move to its base by itself, tick says why, for the leads to hear (`tickBaseWait`). That goes by what's recorded of the branch and its base, which in a pause, with no driver to record it, `crew sync` does. The driver:

1. takes the task's driver lock (`flock` on a file per task outside the ledger, as `takeLock` does, so only one driver runs a task), and writes `drive <pid>` into the lock file. Like every crew lock it's close-on-exec (`lock.go`), so no process the driver starts holds it: a held lock means its driver is alive, and the file names it;
2. reads the task's step from its records, and asks the step what it needs: a check of crew's own, or a call;
3. listens on the task's control socket, `runs/<project>/<task>/drive.sock`, for the commands `crew attach`, `crew followup`, `crew stop` and `crew release` send (see [How commands reach the driver](#how-commands-reach-the-driver)), and writes a line to `runs/<project>/<task>/drive.log` for each thing it does. `runs/` is a new folder in the home, gitignored like `logs/`;
4. for a call: writes the `called` record and commits, then starts the call through `agent.Agent` in the call's group, with no terminal, in the task's worktree, its output to the run file and its input from the driver. It writes the prompt, then waits in one loop over the call's output, the socket and the ledger (at each look at the output, for a pause, an abandon or a merge), so a command is acted on as it comes and never in the middle of a move;
5. reads the return, makes crew's checks, does the step's own work (post the replies, open the PR) and pushes the branch when origin lacks some of it, then makes the move: `call_ended`, the records the step's work wrote and the next `stepped` record, in one commit (item 13's "a transition is one write"). When that work waits on origin, `call_ended` goes first, on its own ([the wait](#when-origin-is-out-of-reach));
6. carries on with the next step until the task waits on someone outside crew (the user, the lead, a parent task, CI), the user stops it, or a step waits on origin ([When origin is out of reach](#when-origin-is-out-of-reach)), then exits.

A driver runs only while its task has a move to make, so an idle crew runs no process for its workers: there's no worker daemon either. Goal leads keep `--bg`, and Claude Code's daemon with it (see [Rules the design changes](#rules-the-design-changes)). systemd's `KillMode=process` and launchd's `AbandonProcessGroup` already let a process a tick started outlive the tick (Assumptions, "systemd and launchd"), and on Linux a call runs in a scope of its own besides. While a driver or its call runs, `crew cleanup` leaves the task's worktree, and says so. If the driver dies, the next tick sees a `called` record with no `call_ended` and a free lock, and starts a driver that ends the call if it still runs, then picks up from the run file (see [Stops partway](#stops-partway)).

### Why `claude -p`, not `--bg`

`claude --bg` returns nothing to crew: today crew learns that a turn ended from `claude agents --json` and the transcript's `turn_duration` entry, and what the worker did from what it wrote with crew commands. Isaac wants the state tracking built in, and with `--bg` it can't be. `claude -p` returns when the call ends, with a result held to a schema, its usage and its cost. crew already runs `-p` for the gardener. `-p` was chosen for those benefits ([decided](#whats-decided-and-whats-a-sketch)).

### What `-p` costs the user

- **Agent view and `claude attach`.** A `-p` run isn't a background job: agent view doesn't list it (L6) and `claude attach` can't reach it. `crew attach` takes their place, below, and `crew status` shows each task's step and the call running, from the records.
- **Typing into the call.** A call has no terminal to type in. You send it a note through crew. Isaac doesn't expect to work in a worker's session himself, so crew offers no take-over ([decided](#whats-decided-and-whats-a-sketch)); `claude --resume` in the worktree still opens a session crew isn't running.
- **SendMessage.** A lead can't reach a `-p` call with SendMessage, and no longer needs to: a note goes through `crew followup`, so crew sees every note.


### Watching and steering a call

`crew attach TASK` is crew's own view of a call rather than a hand-off to Claude Code, and it sends commands to the driver ([decided](#whats-decided-and-whats-a-sketch)). `crew followup`, `crew stop` and `crew release` send the same commands from any terminal.

**Watching.** The view and its keys below are a sketch. `crew attach TASK` opens a live view, built like `crew status`'s (bubbletea). It follows the call's run file as the call writes it, through `Agent.Read`: the worker's text, each tool call on a line (`Bash: go test ./...`), its result cut to a few lines, and each subagent's messages indented under the Agent call that started it, whose line comes again when something else came between. Background commands and subagents show as they start and end. Between the call's lines come crew's own, from `drive.log`: "base: on main", "size: 640 lines, under 1000", "posted 2 replies". The top line holds the step, how long the call has run, its context and its cost so far. The agent gives those two only as a turn ends, so the line says as of when they are, and in a resumed session's first turn it shows the context the session's last call left. When no call runs, the view shows how the last one ended and what the task waits on. Reading needs no driver, any number of views can watch one call, and leaving the view (`q`) changes nothing. Its keys send the commands below: `s` stop (after a yes or no), `n` a note, `N` a note now, `r` release. A note is typed in the view, and may have several lines. `up` in an empty entry brings back the last one sent, in case it has to be sent again. The view sends one command at a time: until the driver answers, it shows what it waits for and reads on. Then it shows what the driver did, or why it did nothing.

**Stop** (`crew stop TASK`, or `s`). The call's turn is interrupted as Ctrl-C interrupts one, so the transcript ends cleanly, and then the call ends with everything it started. The driver:

1. commits the move `Stop`;
2. interrupts the turn (`Call.Interrupt`: Claude Code's interrupt request on stdin, `{"type":"control_request","request_id":"<id>","request":{"subtype":"interrupt"}}`, L14), and waits up to 10 seconds for the turn to end with `ErrInterrupted` (L14). When only background work runs, there's no turn to end, so it doesn't wait. Claude Code answers with a `control_response` holding that `request_id`, and ends the turn with an `error_during_execution` result whose `terminal_reason` is `aborted_tools`; the process stays up until stdin closes. The session's context stays as it was ([streaming input](https://code.claude.com/docs/en/agent-sdk/streaming-vs-single-mode));
3. ends the call's group (`Group.End`, TERM then KILL after 5 seconds): the `claude` process, its subagents and MCP servers, and every command it left running;
4. records `call_ended` `stopped`, replies and exits. When something outlives the KILL, the reply names it, and the call's end isn't recorded: the task stays `Stopped`, and not even a release starts another call until crew can end this one.

A call that was done when the stop came keeps its return: the driver makes the step's move, holds the task at its next call, and ends what the call left running. During a review, the stop also ends Codex's run, and the reply names each thing it ended. Codex's report isn't on record until the review is, so Codex runs again after a release.

If the turn doesn't end in time, crew ends the group anyway: SIGTERM leaves the session resumable (L9). No process is held for a stopped task: one wouldn't survive a reboot, and every table would need a case for it. Nothing restarts a `Stopped` task on its own: only a release changes it. A stop that comes while crew runs a step of its own holds the task at its next call: crew makes the step's move (it takes seconds), then enters `Stopped` instead of starting the call. If the task reaches a wait first (`WithUser`, a question), there's nothing to stop, and the reply says so.

A step whose call comes next is held even while that call waits, for its base check say, and whether or not a driver runs. `Stopped.Then` has to be a step that makes a call, so a stop is refused at a step that makes none, and while crew's work on what a call returned isn't done. It's also refused when the task's worktree isn't on this machine and crew can't make it. The reply says that the task isn't held and that the next driver goes on, and names what the task waits on when crew has just found it out.

**Release** (`crew release TASK [NOTE]`, or `r`). `Stopped.Released`. A note given with it goes on record in the same commit, and waits for the worker's next call as any note does. At a worker's step that's the call the release starts. At a side call's, it's a later one, and the reply says so. The prompt of the call it starts ends by saying that the user stopped a call of this step, when the stop ended one (a reviewer isn't told, since it starts over). For a task in `LostWork`, `LostWork.Released`, to the step `--to` names or the one it was in ([When origin is out of reach](#when-origin-is-out-of-reach)).

**Notes** (`crew followup TASK --note TEXT`, or `n`). `crew followup` hands the note to the driver ([decided](#whats-decided-and-whats-a-sketch)). A note is only ever for the worker, and it goes on record (`followed_up`) before anything else is done with it. If a call of the worker's runs and its input is open, the driver sends the note into the call (`Call.Send`), and Claude Code takes it in (L13). Otherwise the note waits for the worker's next call, whichever step makes it, and the reply says so. Its prompt has the note before the step's own instructions. A prompt that opens with the review rounds to pick up keeps those words first.

The note counts as delivered only once a call takes it in: a `Taken` event for one sent into the call (L13), and a tool call or the end of a turn for one in its prompt. The driver records that as it reads it, in a second `followed_up` that names the note and the call. A note that a call took in is told again only to a fresh session that has the same step to do, until crew takes the step's return. A task in `WithUser` takes a note as a round from the lead (`WithUser.Comments`). The move into `Answering` records a round that names every note that waits, so one call answers them with any comments of the user's that wait too. A note that no call took in before the hand-over starts such a round once the task is handed over. Crew's own work comes first: a move of the base, a conflict or red CI. The worker's words on a note go nowhere on GitHub, and the round counts as no feedback of the user's. `crew send-back` passes on the user's own words, so its note stays a comment in a round, which counts, and it starts a driver at once.

`crew followup --now TASK --note TEXT` (or `N`) is two moves while a call of the worker's runs: `Stop`, then `Stopped.Released` with the note. For a `Stopped` task it's a release with the note. Anywhere else there's nothing to stop, so the note waits as any other does. That includes a side call, which a stop would only have run again.

### How commands reach the driver

A sketch of the mechanics. The driver listens on `runs/<project>/<task>/drive.sock`, a Unix socket (a Mac limits its path to 104 bytes; a home whose path makes it longer uses a short name in `/tmp` instead, never in `$TMPDIR`, which a command and its driver may each have their own of). A command writes its order as one JSON line. The driver answers at once that it has the order, and the command says that it knows. Only then may the driver act. So a command that gives up before that knows its order will never be done, and one whose driver exits after that says it can't tell what was done. Once the driver has acted, it replies with what it did ("267-x is stopped at reviewing, with no call running"; "the note waits for the next call of 267-x's worker"), or why it did nothing. The driver looks for orders in the same loop as the call's output, so it acts at once, not at its next read of the ledger. It answers every order it has before it exits.

| When the command comes | What happens |
|---|---|
| a driver runs the task | the driver acts and replies |
| no driver, and no call is open: the task waits, or is `Stopped` | the command acts itself, holding the driver lock. A release makes the move and starts `crew drive TASK` detached, so the call doesn't wait for the tick. A note waits for the worker's next call and starts none, or is a `WithUser` task's round, which starts a driver the same way. A note now for a `Stopped` task is a release. At a step that makes a call, a stop makes its move, so the next driver starts no call; at any other, it's refused and says so |
| the lock is free but a `called` record is open: the driver died | a stop takes the lock. It makes its move to `Stopped`, ends the call's group, with no input left to interrupt through, and records `call_ended` `stopped`. When the call was done, it takes its return first, as the next driver would (see [Stops partway](#stops-partway)), and holds the call that comes next. A note waits for the worker's next call. A note now stops a call of the worker's in the same way, then releases the task |
| the lock is held but the socket doesn't answer within 5 seconds: a driver that's stuck, or one just starting | the command says so and does nothing behind a live driver's back |
| the call ends while the command is on its way | the driver's loop takes them in order. A stop that comes once the call is done holds the task at its next call, as above. A note after the call's input closed waits for the worker's next call, and so does a note now once the call is done |

`crew pause` and a stand-down use the same socket, so a driver hears of them at once.

## The agent connection

The agent connection sits behind a strict interface in a package of its own ([decided](#whats-decided-and-whats-a-sketch)), and this refactor is the time to make room for another SDK or CLI to take Claude Code's place. The interface is designed and tested against Claude Code and a fake; no second implementation is built.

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
	// Fingerprint changes whenever a fresh call of role would start with
	// other instructions or settings from crew than a session of the role
	// started with, so crew doesn't resume a session that started with
	// others. Obligation A18 says what counts.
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

// A Role is the agent definition a call runs as, by crew's name for it. The
// implementation loads that definition whole: its instructions, its tools and
// its default model. So a call picks a role for its instructions, not for its
// name. "" is none: the call's prompt carries all its instructions.
type Role string

const (
	Implementer Role = "implementer"
	Observer    Role = "casual-observer"
	Reviewer    Role = "reviewer" // an automated review's Claude reviewer, and nothing else: it loads the whole review rubric
)

// Light is the model a call runs on when its step asks for a lighter one
// than the task's: the implementation picks it.
const Light = "light"

// A Spec is everything a call starts from.
type Spec struct {
	Role           Role
	Session        string // the session's ID: one crew chose for a new session, or one to resume
	Resume         bool
	Prompt         string        // the call's first message
	Schema         []byte        // the JSON Schema its result is held to
	Model          string        // the task's model, Light, or "" for the agent's default
	Effort         string        // "" for the agent's default
	Dirs           []string      // other directories it may use besides Group.Dir, where it works: crew's home
	BackgroundWait time.Duration // how long it waits, idle, for background work after its turn: 0, as for every step, waits as long as the work takes
	Output         string        // the file its output goes to: the run file
	Group          proc.Group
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
	TurnBegan  struct{}                        // comes before anything the agent says in the turn
	TurnEmpty  struct{}                        // the turn had nothing to do
	Queued     struct{ ID string }             // a message from Send that the call has yet to take in
	Taken      struct{ ID string }             // a message from Send, taken in
	Background struct{ Running, IDs []string } // what runs in the background now, by description and ID
	Told       struct{ ID string }             // background work the agent knows has ended
	TurnEnded  struct{ Return Return }         // a later turn's replaces an earlier one's
)

func (Said) event()       {}
func (ToolCall) event()   {}
func (ToolDone) event()   {}
func (TurnBegan) event()  {}
func (TurnEmpty) event()  {}
func (Queued) event()     {}
func (Taken) event()      {}
func (Background) event() {}
func (Told) event()       {}
func (TurnEnded) event()  {}

// Return is what a turn gives back.
type Return struct {
	Result  json.RawMessage // held to Spec.Schema; nil when Err is set
	Session string
	Turns   int
	Usage   Usage
	Err     error // nil, ErrInterrupted, ErrNoResult, ErrCannotResume, a UsageLimit or a Failed
}

// Usage is tokens, and what the agent says they cost, kept apart by the model
// that spent them. A Return's are the session's totals so far; a call_ended's
// are that call's share, which crew costs adds up. Context is the last
// request's size in both, never a total.
type Usage struct {
	Models  map[string]Spend `json:"models"`
	Context int              `json:"context"` // tokens the last request sent
}

// Spend is the tokens one model used, and what they cost.
type Spend struct {
	Input      int     `json:"input"`
	CacheWrite int     `json:"cache_write"`
	CacheRead  int     `json:"cache_read"`
	Output     int     `json:"output"`
	Dollars    float64 `json:"dollars"`
}

var (
	ErrInterrupted = errors.New("the turn was interrupted")
	ErrNoResult    = errors.New("the turn ended without a result that meets the schema")
	// ErrCannotResume: resuming the session again won't help, so start a fresh one.
	ErrCannotResume = errors.New("the agent can't resume that session")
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
- **The return** is a `TurnEnded`'s `Return`: the result as JSON, the session, the turns, the usage with its cost in dollars, and an error of one of five kinds. A call that exits with no `TurnEnded` is crew's `died`, whatever the agent.

The records hold only crew's words: `called` holds the role, model and effort crew asked for, the session, and the call's ID, which names the run file and the group; `call_ended` holds the outcome, an `agent.Usage` and the result. None holds a line of Claude Code's output. There's no field naming the implementation until there's a second one.

### What's Claude Code's, and where it lives now

| Claude Code's | Where it lives now | What keeps it out of the machine and the records |
|---|---|---|
| `claude -p`'s flags, stream-json in and out, the interrupt request, `--replay-user-messages`, `command_lifecycle` and the message's `uuid`, `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS`, `BASH_MAX_TIMEOUT_MS` | `claude.Start` and its `Call` | `Spec` in, events out |
| the run file's format (stream-json lines) | `claude.Read`, its only reader | `crew attach` and the driver read events; the `called` record names the file and never reads it |
| `coldResume`'s cache rule (idle past an hour, with 100k tokens of context) | `claude.Cold` | `sessionFor` passes the idle time from `call_ended`'s time, or its `last_active` for a call that another driver left, and the context from its `Usage.Context`, so it no longer reads a transcript |
| the session fingerprint (`fingerprint`, of the launch flags and the agent file) | `claude.Fingerprint` | the `called` record keeps it as a string crew only compares |
| the result line's fields, `is_error` and `subtype`, which result lines are empty, and what a usage limit looks like (L10) | `claude.Read`, into `Return` and the five error kinds | `call_ended`'s outcome is crew's word for the error's kind |
| the prices: `apiRates` and the cache-write multipliers | package `claude`, which fills each model's `Dollars` from its `modelUsage` `costUSD`, Claude Code's own figure at list price; `crew costs` reads the table from there for the sessions it still prices from transcripts | costs per step add `Dollars` from `call_ended` |
| the settings, the MCP config, the permission mode and the lean settings (`lean.go`) | `claude.Config`, built once in `c.agent()` | `Spec` has no field for them |
| agent profiles: `--agent implementer`, `--agent casual-observer`, and the files under `agents/` | `claude.Start` maps `agent.Role` to the profile's name, and passes no `--agent` for no role | steps name a role, or none (`JudgingResolution` and `ShorteningEvidence`), whose instructions are all in the step's prompt: a role loads its profile whole, so a step picks one for its instructions; the profiles stay Claude Code files, which `crew install` installs. Claude-only for now |
| model and effort names (`opus`, `sonnet`, `high`), and which model is light | `claude.Start` maps `agent.Light` to `sonnet`; the task's `model` and `effort` and the ledger's lists of them pass through as strings | steps say "the task's" or `Light`, never a model's name. The lists stay Claude's for now |
| skills the step prompts invoke (`/simplify`, `/security-review`) | the step prompts' text, and `.claude/skills/` | a step names its prompt, never a skill; its result type is the same whoever runs it. Claude-only for now: another agent would need prompts of its own |
| the hooks that stay: the guard (`crew-guard`), the commit hook and the memory hook | the worker's settings file, in `claude.Config` | none of them decides a move. A second implementation must keep what each promises (the guard's above all), or it doesn't meet the contract. Claude-only for now |
| what the guard reads from a hook's input (`CLAUDE_PROJECT_DIR`, the tool's input as JSON) | `crew guard`, unchanged | outside the machine. Claude-only |
| the lead and goal leads: `--bg`, `claude agents`, `claude attach`, `crew lead` | unchanged | they aren't worker calls. Claude-only |
| `crew costs` for the sessions the machine doesn't run, from Claude Code's transcripts | unchanged | outside the machine. Claude-only |
| setup: the trust dialog, `claude plugin validate`, `crew install`'s agents and settings | `crew install` and `crew doctor` | outside the machine. Claude-only |

The `-p` runs crew has today ([Why `claude -p`](#why-claude--p-not---bg)) move onto `agent.Agent` too (item 12), so `cmd/crew` has one place that starts `claude -p`.

### The contract, and crew doctor

```go
// A Check is one promise every implementation keeps. go test runs each against
// agenttest's fake; crew doctor runs each against Claude Code, on Haiku.
type Check struct {
	Obligation string   // its line in contract/agent/README.md
	Name       string   // what it promises, as crew doctor prints it
	Commands   []string // the commands its calls run
	// Each Agent impl.New makes shares nothing in memory with the others, so
	// a check can read a call through an Agent that didn't start it.
	Run func(ctx context.Context, impl Implementation, dir string) error
}

// An Implementation is an agent as the checks run it.
type Implementation struct {
	New      func() Agent                               // makes an agent
	Instruct func(role Role, instructions string) error // gives role the instructions a check chooses
	Model    Model                                      // a model it has besides its default and light ones
}

// Contract is every Check, in the order crew doctor prints them.
var Contract []Check
```

`agent.Contract` is the interface's contract tests. `go test` runs each check against `agenttest.Fake`, so the fake the driver's tests use behaves as the interface says. `crew doctor --with-agents` runs the same checks against the installed Claude Code ([decided](#whats-decided-and-whats-a-sketch)), each in a scratch git repo under a temp directory, so an upgrade of Claude Code that breaks what crew relies on is found by doctor, not by a worker, once plain doctor's reminder has you run them. Package `claude` adds checks of its own, for what only Claude Code has. The live checks L1 to L17 below become these checks:

| Check | Live checks it covers |
|---|---|
| a call returns a result held to its schema, in a fresh session with the ID crew chose, with its usage and cost | L1, L2, L4, L12 |
| a call that can't meet its schema returns `ErrNoResult` | L2 |
| a resumed call carries on its session in place | L3 |
| a call's events come as it runs: each turn starting, its text, tool calls, a subagent's text, background work starting and ending | L12, L15 |
| a message sent into a running call is taken in | L13 |
| an interrupt ends the turn, and what it was running, with `ErrInterrupted`, and a call resuming the session carries on from it | L14 |
| a call whose input closes mid-turn finishes its turn or stops, and says which (Claude Code finishes it) | L17 |
| a call exits only once its background work is done, and starts a turn when that ends between turns | L5 |
| an agent is told of background work that ends during a turn, in that turn or in one that starts after it | none: whether a call's last return is final |
| a call ended after its turn, while background work runs, starts no turn | none: whether a call's last return is final |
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

The checks run at once; what a run costs and how long it takes are in [Measurements](#measurements). `crew doctor` runs them only with `--with-agents` (Isaac, 2026-12-17), within 90 seconds for them all, and prints one line for each check, as it does for its other checks; any that fails makes doctor fail. Plain `crew doctor`, which `crew host up` runs, makes no call: until they've all passed on this machine on the versions of Claude Code and crew installed now, it ends with a reminder to run them, since a crew upgrade can add a check or change one (Isaac, 2026-12-21). The versions they last all passed on are this machine's own, so crew keeps them in a file of its own beside what `crew install` keeps (`~/.local/share/agent-crew`), not in the ledger. They make no move and write no record, so they can ship before the cutover.

## The Go types

The types live in a package of their own, `cmd/crew/worker`, so the compiler holds every caller to them. It imports `agent` for a call's role and model, and nothing of Claude Code's. The code below is quoted from a scratch module, not committed, that `go vet` and `go build` passed before Isaac's decisions of 2026-12-12; the steps and moves they add (the judging and fixing steps, `AddressingReview`, `FixingEvidence`, `AddressingSecurity`) are written the same way and haven't been compiled, so item 4 builds them first; the one file it leaves out gives each step its `Name()`, and each step that makes a call its `Call()`: the role, the session and the model its row in [The steps](#the-steps) names. The comments on the move methods, which say what picks each move, were added here. The Go is a sketch: it shows one way to meet the decisions and invariants ([What's decided](#whats-decided-and-whats-a-sketch)), and where it disagrees with them, they win.

A step named for an action (`Exhaling`, `Answering`) is crew or an agent at work; any other name (`WithUser`, `WithReader`, `SizeQuestion`, `BaseQuestion`, `Blocked`) is the task waiting on someone, or done.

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
	// SideSession is a fresh session of the call's own. Only the step's next
	// call resumes it, and only when crew refused this one's return.
	SideSession
)

// A Call is one agent call a step makes, through agent.Agent, run to its end
// by crew. The driver adds the step's prompt and its result's schema.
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

// A Commit is a commit a result names, in full. crew checks that the task's
// branch here holds each one, so every field that names a commit is a Commit.
type Commit string

// Results: one type for each step that makes a call. crew gives the call the
// type's JSON schema, and decodes the return into it.
type (
	Implemented struct {
		Head Commit `json:"head"` // the branch's head when the worker returned
		// Exactly one of Pinned and NoPin is given.
		Pinned  *Pinned `json:"pinned,omitempty"`
		NoPin   string  `json:"no_pin,omitempty"` // why no commit pins the change's behaviour
		Proven  *Proven `json:"proven,omitempty"` // a fix task's always
		Purpose string  `json:"purpose"`          // what the change is for, in a sentence: all the observer is told of it
		Summary string  `json:"summary"`
	}
	Pinned struct {
		Commit Commit `json:"commit"`
		What   string `json:"what"`
	}
	Proven struct { // the commit whose test fails on the defect, then the one that fixes it
		Test Commit `json:"test"`
		Fix  Commit `json:"fix"`
	}
	Exhaled struct {
		Raised int    `json:"raised" jsonschema:"minimum=0"`
		Taken  int    `json:"taken" jsonschema:"minimum=0"`
		Kept   string `json:"kept"`
	}
	Observed struct {
		Findings []string `json:"findings"` // none: nothing wrong
	}
	Addressed struct { // the observer's findings, or the security review's
		Taken    []Taken    `json:"taken"`
		Declined []Declined `json:"declined"`
	}
	SecurityAddressed struct { // Addressed for the security review, which may run with the PR open
		Addressed
		PRBody string `json:"pr_body,omitempty"` // the open PR's whole new body, when a fix makes something it says untrue
	}
	Taken struct {
		Finding int    `json:"finding"`
		Commit  Commit `json:"commit"` // the one that fixed it
	}
	Declined struct {
		Finding int    `json:"finding"`
		Why     string `json:"why"`
	}
	SecurityReviewed struct {
		Findings []string `json:"findings"` // none: nothing wrong
	}
	Gathered struct {
		Evidence []Evidence `json:"evidence"`          // one for each acceptance criterion whose check was due
		PRBody   string     `json:"pr_body,omitempty"` // the open PR's whole new body, when what it says is no longer true
	}
	Evidence struct {
		Criterion int    `json:"criterion"` // its number, from 1
		Commit    Commit `json:"commit"`    // the commit its check ran on, in full
		Held      bool   `json:"held"`      // its check held; true for a user check that a user_check record allows (Ran false)
		Ran       bool   `json:"ran"`       // false only for a user check
		Shows     string `json:"shows"`     // what ran and what it showed; or why it can't run, and what to try
	}
	Fixed struct { // what FixingEvidence returns
		Head    Commit `json:"head"`
		Summary string `json:"summary"`
	}
	PRText struct { // the parts of crew's body, or, where PR_CONVENTIONS is repo, the whole Body
		Title     string `json:"title"`
		Objective string `json:"objective,omitempty"`
		Risk      string `json:"risk,omitempty"`
		Revert    string `json:"revert,omitempty"`
		Notes     string `json:"notes,omitempty"`
		Body      string `json:"body,omitempty"`
	}
	Report struct { // what a reviewer returns: the fields only it can know
		Findings []ReportedFinding `json:"findings"` // none: nothing wrong
	}
	ReportedFinding struct {
		Title       string `json:"title"`
		Severity    string `json:"severity"` // in the rubric's words
		PreExisting bool   `json:"pre_existing"`
		Repeats     string `json:"repeats"` // the earlier finding it's marked a repeat of, as "<review>.<finding>", or ""
		Place       string `json:"place"`   // where it points: a path and line
		Text        string `json:"text"`
	}
	CodexReport struct { // what Codex returns, which can't ask a question
		Report
		CouldNotReview string `json:"could_not_review"` // what kept it from reviewing, or ""
	}
	Reviewed struct { // what crew makes of Reviewing's reports, and records before any fix: no agent returns it
		From      Commit    `json:"from"` // the commits the reviewers read, in full
		Head      Commit    `json:"head"`
		Fork      Commit    `json:"fork"`
		Reviewers []string   `json:"reviewers"`            // claude, and codex when it ran
		Failed    []string   `json:"failed,omitempty"`     // those that didn't report
		CodexRuns []CodexRun `json:"codex_runs,omitempty"` // each run of Codex the review took, whichever driver made it, in order
		Findings  []Finding  `json:"findings"`             // in the order the review numbers them; none: nothing wrong
	}
	CodexRun struct {
		Cost   string `json:"cost"`             // its tokens, time, model and effort; what crew couldn't read is "not reported", with why
		Failed string `json:"failed,omitempty"` // why its report wasn't taken, or "" when it was
	}
	Finding struct { // a finding as its reviewer wrote it
		Reviewer string `json:"reviewer"` // claude or codex
		ReportedFinding
	}
	// ReviewAddressed is what AddressingReview returns: the author's verdict and
	// the outcome of each finding.
	ReviewAddressed struct {
		Outcomes     []Outcome     `json:"outcomes"`
		OtherCommits []OtherCommit `json:"other_commits,omitempty"`
		PRBody       string        `json:"pr_body,omitempty"`   // the PR's whole new body, when an outcome is in_description or a fix makes something it says untrue
		Diagnosis    string        `json:"diagnosis,omitempty"` // see the review pass: when crew requires it
	}
	// OtherCommit is a commit made since the review that fixes none of its findings.
	OtherCommit struct {
		Commit Commit `json:"commit"`
		Why    string `json:"why"` // what it's for, or that a later commit undid it
	}
	Outcome struct {
		Finding     int    `json:"finding"`           // its number in the review, from 1
		SameAs      int    `json:"same_as,omitempty"` // the number of an earlier finding of its defect, when there's one
		Verdict     string `json:"verdict"`           // agree, disagree or uncertain, as the skill's step 7 has it
		Severity    string `json:"severity"`          // the severity the author holds it at once it has judged it: what every reader of a finding's severity takes
		Flipped     bool   `json:"flipped"`           // whether the author keeps its flipped label; every label is required, so none is dropped by being left out
		PreExisting bool   `json:"pre_existing"`      // whether the author keeps its pre-existing label
		Repeat      bool   `json:"repeat"`            // whether the author keeps its mark as a repeat of an earlier finding

		// Never withdrawn or not a defect, which go with no severity above.
		Kind string `json:"kind" jsonschema:"enum=fixed,enum=proposal,enum=recorded,enum=left for the user"`
		Handling
	}
	// A Handling is what was done about a finding, beside the outcome's kind.
	// The outcome record holds it as it was returned. A field that doesn't apply
	// is left out.
	Handling struct {
		// Of a finding left for the user: the earlier review it's still open from, when
		// it repeats one left for the user there.
		StillOpenFrom int `json:"still_open_from,omitempty"`

		// Of a fixed one.
		Commits       []Commit   `json:"commits,omitempty"`        // every commit that fixed it
		InTests       bool       `json:"in_tests,omitempty"`       // whether fixing it changed tests alone, whatever else those commits hold
		InDescription bool       `json:"in_description,omitempty"` // whether the PR's description was fixed, which no commit holds
		Instances     int        `json:"instances,omitempty"`      // how many instances of it were fixed, when it's more than one
		LeftUndone    LeftUndone `json:"left_undone,omitzero"`     // what the fix left undone

		Proposal string `json:"proposal,omitempty"` // the file name of the proposal it became

		Why      string   `json:"why,omitempty"` // why it's left for the user, when neither its severity nor StillOpenFrom says it, or why a proposal's fix is large
		Approach Approach `json:"approach,omitzero"`
	}
	// LeftUndone is what a fix left undone, and where that went: to a proposal, or
	// to the user when it names none.
	LeftUndone struct {
		Proposal string `json:"proposal,omitempty"` // its file name
		Why      string `json:"why"`                // what's left, or why its fix is large
	}
	// An Approach is what the author decided about a mechanism an earlier fix
	// of the pass added, once a finding was a new hole in it.
	Approach struct {
		Decided string `json:"decided" jsonschema:"enum=kept,enum=changed"`
		Why     string `json:"why"` // why it's kept, or what it changed to
	}
	Answered struct {
		Replies     []Reply        `json:"replies"`
		Decided     []Decided      `json:"decided,omitempty"`      // what a comment decides about findings not wholly fixed
		CheckAgain  []int          `json:"check_again,omitempty"`  // the criteria, from 1, whose checks a comment asks to run again
		Split       *ProposedSplit `json:"split,omitempty"`        // pieces proposed because a comment asked for a split
		SplitChosen string         `json:"split_chosen,omitempty"` // the comment that takes the pieces proposed last, named as a Reply names it
		PRBody      string         `json:"pr_body,omitempty"`      // the PR's whole new body, when a comment asks for a change to it or one made here makes something it says untrue
	}
	// A ProposedSplit is a split plan that answers a comment, which it names as a
	// Reply does.
	ProposedSplit struct {
		Comment string `json:"comment"`
		SplitPlan
	}
	Reply struct {
		Comment string `json:"comment"` // the comment's kind and ID, "review 7" say: a review and a comment can share an ID
		Text    string `json:"text"`
		// Commits are the commits that settled the comment, which crew shows under
		// Text: a commit named in Text alone would go unchecked.
		Commits []Commit `json:"commits,omitempty"`
	}
	Decided struct {
		Finding string `json:"finding"` // N.k
		// Either the decision, or Undone to take back one the user didn't make.
		Decision string `json:"decision,omitempty"`
		Undone   bool   `json:"undone,omitempty"`
	}
	CIExplained struct {
		Commits []RedCommit `json:"commits"`           // each commit CI is red on, once
		PRBody  string      `json:"pr_body,omitempty"` // the PR's whole new body, when the fix makes something it says untrue
	}
	RedCommit struct {
		Commit       string `json:"commit"` // its short SHA
		BranchCaused bool   `json:"branch_caused"`
		BaseFails    bool   `json:"base_fails"` // the base branch is red the same way
		Why          string `json:"why"`
		Done         string `json:"done"`
	}
	Resolved struct {
		Head   Commit `json:"head"`
		PRBody string `json:"pr_body,omitempty"` // the open PR's whole new body, when settling the conflict makes something it says untrue
	}
	// EvidenceShortened is what ShorteningEvidence returns: shorter words for as much
	// of the evidence as it takes for the rest to fit the PR's body.
	EvidenceShortened struct {
		Evidence []ShorterEvidence `json:"evidence"`
	}
	ShorterEvidence struct {
		ID    string `json:"id"`    // the evidence record it was written from
		Shows string `json:"shows"` // what the PR says instead of what's on record
	}
	// ResolutionJudged is JudgingResolution's verdict, which crew posts on the
	// PR. NeedsReview picks the move, unless the branch changed meanwhile.
	ResolutionJudged struct {
		Conflicts   string `json:"conflicts"` // what conflicted: each file, and what each side did there
		Settled     string `json:"settled"`   // how each conflict was settled, and anything added besides
		NeedsReview bool   `json:"needs_review"`
		Why         string `json:"why"`
	}
	SplitPlan struct {
		InTheWay   string      `json:"in_the_way"` // what made the branch too big
		Pieces     []Piece     `json:"pieces"`     // in the order they build on each other
		Recommends SplitChoice `json:"recommends"` // ChoseSplit or ChoseReview
	}
	Piece struct {
		Title    string   `json:"title"`
		Gives    string   `json:"gives"`     // what a person gets from it
		Commits  []Commit `json:"commits"`   // two pieces may each take a part of one
		Takes    string   `json:"takes"`     // the paths, and the parts of its commits, it carries over
		ToWrite  string   `json:"to_write"`  // "" when nothing is
		BuildsOn string   `json:"builds_on"` // an earlier piece's title, or ""
		WhyClean string   `json:"why_clean"` // why its review should come back clean
	}
	Concluded struct {
		Conclusion string `json:"conclusion"`
	}
)
```

### Results that crew records

`GatheringEvidence`, `SecurityReviewing`, `Reviewing` and `AddressingReview` return what goal 002's records hold, and crew writes the records from the return, in the same commit as the move: [The steps](#the-steps) names the records each step's return gives, and `Answering`'s gives a `user_decided` for each of the user's decisions on findings that weren't wholly fixed, and for each one it takes back. The `outcome` record gains what was done as fields (`Handling`), which stand in place of its words, the author's `Verdict` and `Severity`, and the finding it's matched with; the `finding` keeps the reviewers' own severity, so both judgments stay on record, and every reader takes one effective severity, the outcome's when there is one and the finding's otherwise (`recordedFinding.judged` is that rule, applied once, where a finding is read with its outcome, so `Clean()`, `crew show`'s lines, the pass summary and the statistics all take it; the labels the author kept go the same way), with the reviewers' own severity kept beside it, so a should fix the author lowers with evidence doesn't spend another review. The `finding` also gains the reviewer that raised it, its words and where it points, and the `automated_review` what each run of Codex cost. The record kinds are goal 002's, with the new fields above and the `security_review`'s text [below](#results-that-crew-records). The bigger change is who writes them. Goal 002 has the worker write them as it goes, with `crew record-evidence`, `crew record-security-review`, `crew automated-review`, `crew finding`, `crew outcome` and `crew user-decided`. I looked for a reason to keep that, and none holds:

- **"A call that's stopped or cut short keeps what it recorded."** It keeps it anyway. A stopped call is released, and a cut-short one runs again, each resuming the same session, whose transcript holds what the call had done (L9, L14). The work is lost only when `sessionFor` starts the next call afresh: on another host, with another model, or cold. That's rare ([Measurements](#measurements): work lost when a call stops partway). The costly loss would be a review, whose reviewers would run again. This plan once judged a step boundary between a review and its outcomes not worth its cost; Isaac's rule for steps settled it the other way ([decided](#whats-decided-and-whats-a-sketch), 2026-12-12), so crew records a review's findings before any fix ([Stops partway](#stops-partway)). Because the reviewers are side calls, the boundary isn't the worker's.
- **"Evidence builds up criterion by criterion over a long call."** crew decides from the evidence only once it's whole, at the move. Until then it's the call's work in progress, and the transcript holds it.
- **"A finding's outcome is recorded as it's settled."** crew decides `AddressingReview`'s move from all the outcomes together, so recording each one early gains only what the first point gains. The findings themselves are on record before the first outcome.

What returning them gains:

- **A step's records are whole, or not there.** crew checks the whole result before it records any of it, then writes it all in the move's commit. Commands can stop halfway, so goal 002 gave the review record `finding_count` and `replaces`, and `recordedReviews` skips a review whose findings aren't all in. A review written from a return is always whole. Those fields stay, for the records written before the cutover.
- **One refusal names everything wrong.** crew runs the checks the commands run today (each record's `check`) on the whole return. If any fail, the call runs again with all of the reasons ([What crew checks](#what-crew-checks-of-a-result)).
- **No requests spent recording.** The commands would cost a request each, or one for each step when the worker batches them ([Measurements](#measurements): recording evidence and reviews). The return holds the same text, so only the requests are saved.

A worker still runs a crew command for what isn't its step's result: `crew evidence` publishes a file and prints the line the worker places in what a criterion shows; `crew react` 🚀 marks when work on a comment starts; `crew propose`, `crew decide` and `crew set` on its own proposals keep ideas and choices for later. crew decides no move from them, but for the `evidence_committed` record `crew evidence` writes, which a machine that takes over reads ([When origin is out of reach](#when-origin-is-out-of-reach)). `crew ask` is gone, replaced by the return's question.

**Evidence is gathered in one step, and never commits.** A step that moves the head (`AddressingReview`, `FixingEvidence`, `FixingCI` or `Answering`) doesn't rerun the evidence. After a refused hand-over the evidence is gathered again (`HandingOver.RefusedEvidence`, then `GatheringEvidence.AllHeldNoPR`). So a pass whose two reviews each fix something gathers the evidence once, where implementer.md has it rerun after each review. It costs at most one more call boundary for each hand-over whose head moved.

**A step whose work makes the PR's description untrue returns a new one.** The results of `Answering`, `FixingCI`, `AddressingReview`, `AddressingSecurity`, `Resolving`, `ResolvingRestack` and `GatheringEvidence` each take the PR's whole new body (`PRBody`), so a hand-over with no evidence call before it still has one to write. crew checks it the same way whichever step returns it, and records it with the move: the PR is open, the body isn't blank or the one on record, it keeps crew's sentence on the risk tier, it has no Evidence section where crew adds that list, and it takes no more than a quarter of what GitHub takes, so the Evidence list has the rest.

**A change reruns only the checks it could affect** ([decided](#whats-decided-and-whats-a-sketch), 2026-12-16). Before the step's call, crew asks the judge about each criterion whose evidence is from other work than the branch has now. The judge reads the criterion, its evidence and the change to the branch's own work since the commit the check ran on, never since the last time the evidence was kept. crew records every answer in one `evidence_judged` record; `crew hand-over` takes kept evidence as current for the commit judged, and no later one. A check runs without being judged when its criterion has no evidence or other words by now, when it failed, when it didn't run and isn't the user's to make, when the user asked for it (`Answered.CheckAgain`, an `evidence_overruled` record), and when there's no PR to say on that it was kept (`pr_mode` none). A judgement that fails means the check runs. The hand-over posts each judging on the PR, in a comment that's never edited, or tells the lead when the project keeps evidence off its PRs (`PR_CONVENTIONS`).

**A result and its record are declared once.** Where a result holds just what a record stores (`Concluded`, and a `SecurityReviewed` that found something, as a `security_findings` record), the record's payload is declared from the result type. Its fields are declared once, and its JSON is unchanged. `Evidence` isn't one: it says whether the check `Held`, while the `evidence` record says whether it `failed`, so that a record written before the machine, which says neither, counts as held. crew fills the record from the result. The findings in a `security_findings` record are open until a `security_review` comes after them. `AddressingSecurity`'s return writes that one, with what was done about each finding, and a clean review writes it at once. While a finding is open, the task goes neither to its evidence, nor to its PR, nor to the user, whatever its risk is by then. The `security_review` record keeps its one text field, so no migration is needed. Where crew adds to the result (a finding's number and review, the record an outcome's finding has), the record keeps its own type, and crew fills it from the result. The two can still share a part: an outcome's `Handling`, what was done about the finding, is embedded in both. crew never reads a returned outcome's words. Where a person reads the outcome, crew writes the sentence from the fields, in the style of implementer.md's forms. A record `crew outcome` wrote has no verdict, and keeps its words and what crew read from them then.

### Step types

```go
// once is embedded in every step: what can happen to a task wherever it is.
type once struct{}

func (once) Abandon() Abandoned { return Abandoned{} }

// withPR is embedded in every step after the PR is open: only those can merge.
type withPR struct{ once }

func (withPR) Merged() Delivered { return Delivered{} }

// The first run. The steps table says what kind each step is.
type (
	Implementing   struct{ once }
	Exhaling       struct{ once }
	CheckingSize   struct{ once }
	ProposingSplit struct{ once }
	SizeQuestion   struct {
		once
		Question string // the ID of the question, whose text has the plan
	}
	Observing          struct{ once }
	AddressingObserver struct{ once }
	// ReviewOwed on these two is GatheringEvidence's, kept through the review.
	SecurityReviewing struct {
		once
		ReviewOwed bool
	}
	AddressingSecurity struct {
		once
		ReviewOwed bool
	}
	// ReviewOwed: the branch holds a change no review has read, owed one
	// (an owed review rides on the step): a FixingEvidence or
	// AddressingSecurity fix, a resolution JudgingResolution sent for review, or
	// a commit made while evidence was gathered, security reviewed or the PR
	// waited to open.
	GatheringEvidence struct {
		once
		ReviewOwed bool
	}
	FixingEvidence struct { // after a failed gate; a PR may be open
		once
		ReviewOwed bool
	}
	// TextOnly: the PR is open, and the hand-over found no text recorded for it.
	OpeningPR struct {
		once
		TextOnly bool
	}
)

// From the PR on.
type (
	Reviewing struct {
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
	ResolvingRestack struct {
		withPR
		Conflict Conflict `json:"conflict"`
	}
	// JudgingResolution reads how a conflict was settled after a review read
	// the branch, and judges whether the resolution needs a review of its own.
	// Then is where the task goes when it doesn't.
	JudgingResolution struct {
		withPR
		Conflict Conflict // as it was before it was settled
		Then     BaseChecked
	}
	Retargeting struct {
		withPR
		Base string
	}
)

// Steps that more than one part of the run shares.
type (
	// ShorteningEvidence rewrites what the evidence says for the PR. Then is the
	// step that was about to write the PR's body: OpeningPR or HandingOver.
	ShorteningEvidence struct {
		once
		Then WritesBody
	}
	// Resolving settles a conflict in a call, then goes back to the step that
	// found it.
	Resolving struct {
		once
		Conflict Conflict
		Then     BaseChecked
	}
	// A Conflict is what stopped crew from bringing the branch up to its base, for
	// a call to settle. The call's prompt and crew's checks of its return both come
	// from it.
	Conflict struct {
		Was    Commit   `json:"was"`              // the branch's newest commit when crew stopped, here or on origin
		Onto   Commit   `json:"onto"`             // the base's commit the branch has to hold
		Merge  bool     `json:"merge,omitempty"`  // the base is merged in; else the task's own commits move onto Onto
		Leaves []string `json:"leaves,omitempty"` // for a move: they and the commits before them aren't the task's own
	}
	// Blocked waits on an answer to a question asked from a step, by its call or
	// by crew (at a retry limit, or for a refused hand-over that needs the lead),
	// then resumes that step with the answer in its prompt.
	Blocked struct {
		once
		Question string // the question record's ID
		Then     Caller
	}
	// BaseQuestion waits on an answer to a question about the task's base, from
	// the step whose base check asked it, then goes back to that step. It isn't
	// a Blocked, since a step that checks its base may make no call: HandingOver
	// makes none.
	BaseQuestion struct {
		once
		Question string // the question record's ID
		Then     BaseChecked
	}
	// SplitChosen waits on the lead to open the pieces and abandon this task.
	SplitChosen struct{ once }
	// Stopped holds a task the user stopped, until they release it. Nothing
	// restarts it on its own.
	Stopped struct {
		once
		Then Caller
	}
	// LostWork holds a task whose work a lost machine took with it, until a
	// person picks the step it goes back to. Then is the step it was in.
	LostWork struct {
		once
		Host    string       // the machine that was lost
		Missing []LostCommit // the work its remotes lack, a commit for each step that made some
		Then    Step
	}
	// LostCommit is the newest commit of one step's work that a remote lacks.
	// The records name only heads, so the commits under it go unnamed.
	LostCommit struct {
		SHA      string // in full
		Evidence bool   // missing from the evidence repo, not from origin's branch
		Step     string // the Name() of the step that made it, which crew release --to takes
	}
	// Trying is a spike's one call.
	Trying struct{ once }
	// WithReader is a spike that has concluded: its report waits on its reader.
	WithReader struct {
		once
		Reader string // who reads the report, as a question names who answers it: goal-lead or user
	}
	Delivered struct{} // merged, or a spike whose reader is through with its report
	Abandoned struct{}
)

// BaseChecked is a step that checks the branch is on its base as it starts.
// A conflict found there can only send the task back to one of these.
type BaseChecked interface {
	Step
	baseChecked()
}

// Settling is a step whose call settles a conflict that stopped crew.
type Settling interface {
	Caller
	ToSettle() Conflict
}

func (Exhaling) baseChecked()          {}
func (Observing) baseChecked()         {}
func (GatheringEvidence) baseChecked() {}
func (Reviewing) baseChecked()         {}
func (HandingOver) baseChecked()       {}

func (r Resolving) ToSettle() Conflict        { return r.Conflict }
func (r ResolvingRestack) ToSettle() Conflict { return r.Conflict }

// FixingEvidence, AddressingReview and AddressingSecurity aren't BaseChecked: they work
// on the head the judging step before them read (see the review pass).
```

### Move methods

Elsewhere in this plan a move is named, never restated.

```go
// Each move returns the one step it enters. Where a result can lead two ways
// there are two moves, and the driver picks one from the result and the
// records. A move out of a step that makes a call takes the call's result,
// and is made only on a result that passes crew's checks for that step (The
// steps): a comment says what else picks it.

// Two outside moves enter the machine from ready, when crew dispatch's checks
// pass (paused, slots, dependencies, go-ahead, from the ledger):
//   dispatch          → Implementing, a new worker session: kind isn't spike
//   dispatch a spike  → Trying, a new worker session: kind is spike

func (s Implementing) Implemented(Implemented) Exhaling { return Exhaling{} }

func (s Exhaling) Exhaled(Exhaled) CheckingSize { return CheckingSize{} }
func (s Exhaling) Skipped() CheckingSize        { return CheckingSize{} } // PRE_PR_REVIEW is no

func (CheckingSize) Under() Observing                    { return Observing{} }      // the size is within MAX_PR_LINES, or MAX_PR_LINES is 0, or a split question is answered already
func (CheckingSize) Over() ProposingSplit                { return ProposingSplit{} } // the size is past MAX_PR_LINES

func (ProposingSplit) Proposed(_ SplitPlan, question string) SizeQuestion { return SizeQuestion{Question: question} } // crew asked, with the plan in its text
func (SizeQuestion) Split() SplitChosen                                   { return SplitChosen{} }                    // outside: the answer's choice is ChoseSplit
func (SizeQuestion) ReviewAnyway() Observing                              { return Observing{} }                      // outside: the answer's choice is ChoseReview

// The rule (a step judges or changes code) says what picks these.
func (s Observing) Found(Observed) AddressingObserver  { return AddressingObserver{} } // the return holds findings
func (s Observing) Nothing(Observed) SecurityReviewing { return SecurityReviewing{} }  // it holds none
func (s Observing) Skipped() SecurityReviewing         { return SecurityReviewing{} }  // PRE_PR_REVIEW is no

func (AddressingObserver) Addressed(Addressed) SecurityReviewing { return SecurityReviewing{} }

// The risk was raised to high before the first hand-over, with no PR open, and
// the task had skipped the exhale or the observer. Observing, SecurityReviewing,
// GatheringEvidence and OpeningPR have it.
func (raisable) RiskRaised() Exhaling { return Exhaling{} }

// The return holds findings, or the last review's are still open.
func (s SecurityReviewing) Found(SecurityReviewed) AddressingSecurity {
	return AddressingSecurity{ReviewOwed: s.ReviewOwed}
}

// The return holds none.
func (s SecurityReviewing) Nothing(SecurityReviewed) GatheringEvidence {
	return GatheringEvidence{ReviewOwed: s.ReviewOwed}
}

// No finding is open, and the risk isn't high or a review is on record already.
func (s SecurityReviewing) Skipped() GatheringEvidence {
	return GatheringEvidence{ReviewOwed: s.ReviewOwed}
}

// A commit changed the branch's own work, as for GatheringEvidence.Committed.
func (SecurityReviewing) Committed() SecurityReviewing { return SecurityReviewing{ReviewOwed: true} }

// The step changed the branch's own work: the fix is owed a review, as a
// FixingEvidence fix is.
func (AddressingSecurity) Addressed(SecurityAddressed) GatheringEvidence {
	return GatheringEvidence{ReviewOwed: true}
}

// Every finding was declined with no change, so the step owes no review of its own.
func (a AddressingSecurity) AllDeclined(SecurityAddressed) GatheringEvidence {
	return GatheringEvidence{ReviewOwed: a.ReviewOwed}
}

// A finding is still open, or the task is high risk with no security review and
// no PR open. With one open, HandingOver.RefusedSecurity asks for the review.
func (g GatheringEvidence) SecurityOwed() SecurityReviewing {
	return SecurityReviewing{ReviewOwed: g.ReviewOwed}
}
func (OpeningPR) SecurityOwed() SecurityReviewing { return SecurityReviewing{} }

// The branch's own work changed after the call wrote the PR's text, while the PR
// waited to open. Every check runs on the new work, then a new call writes the
// text.
func (OpeningPR) WorkChanged() GatheringEvidence { return GatheringEvidence{ReviewOwed: true} }

// The PR's body has no room for the evidence as the PR shows it. A PR's text may take
// a quarter of the body, and the evidence has the rest, less what crew says there of
// the commits no review read.
func (o OpeningPR) EvidenceTooLong() ShorteningEvidence { return ShorteningEvidence{Then: o} }
func (h HandingOver) EvidenceTooLong(why string) ShorteningEvidence {
	return ShorteningEvidence{Then: h}
}

// It fits once shortened, or, with no call, because its criteria changed meanwhile. A
// question the call asks goes to the lead, with how much too long the evidence is.
func (s ShorteningEvidence) Shortened(EvidenceShortened) WritesBody { return s.Then }
func (s ShorteningEvidence) Fits() WritesBody                       { return s.Then }

// Every criterion's check held, there's no pr yet, and pr_mode isn't none,
// whatever ReviewOwed says: any review that opening the PR leads to reads the
// whole branch.
func (s GatheringEvidence) AllHeld(Gathered) OpeningPR { return OpeningPR{} }

// Every check held, the pr is open, the step owes a review (ReviewOwed), and
// the review budget has room (at least 1 in a pass the user or the judge
// asked for). It isn't a start: the budget goes on being counted from the
// newest start, so a fix after a pass ended clean costs one review more.
func (s GatheringEvidence) AllHeldForReview(_ Gathered, review int) Reviewing {
	return Reviewing{Review: review}
}

// Every check held, and no review runs: pr_mode is none, so there's no pr to
// review, or the pr is open (after a refused hand-over, a round, or for a
// task that joined the machine with its PR open) and the step owes no review
// or the budget has none left.
func (s GatheringEvidence) AllHeldNoPR(Gathered) HandingOver { return HandingOver{} }

// Some criterion's Held is false. A user check that a user_check record allows
// is Held, with its instructions, so it never comes here. The fix keeps any
// review owed.
func (s GatheringEvidence) SomeFailed(Gathered) FixingEvidence {
	return FixingEvidence{ReviewOwed: s.ReviewOwed}
}

// The branch's own work changed while the task was at the step: its call
// committed, though the step changes no code, or someone did while a question was
// open. The checks the new work could affect run on it, and it's owed a review as
// a FixingEvidence fix is.
func (GatheringEvidence) Committed() GatheringEvidence { return GatheringEvidence{ReviewOwed: true} }

// Every fix goes back to have the checks it could affect run again, so a review
// only reads a head whose checks hold. Fixed changed the branch's own work, which
// owes a review; FixedOutsideCode left it as it was (a service restarted, say), so
// it owes no review of its own and keeps any already owed.
func (FixingEvidence) Fixed(Fixed) GatheringEvidence { return GatheringEvidence{ReviewOwed: true} }
func (f FixingEvidence) FixedOutsideCode(Fixed) GatheringEvidence {
	return GatheringEvidence{ReviewOwed: f.ReviewOwed}
}

func (OpeningPR) Opened(PRText) Reviewing     { return Reviewing{Review: 1} } // AUTO_REVIEWS is above 0: a pass starts
func (OpeningPR) NoReview(PRText) HandingOver { return HandingOver{} }        // AUTO_REVIEWS is 0

// With TextOnly, the text was all the hand-over lacked. It starts no pass: only
// the user can ask for a review past the budget.
func (OpeningPR) TextRecorded(PRText) HandingOver { return HandingOver{} }

// The pass's three endings are the moves into HandingOver that name them.
func (s Reviewing) Found(Reviewed) AddressingReview { return AddressingReview{Review: s.Review} } // the review holds findings
func (s Reviewing) Clean(Reviewed) HandingOver      { return HandingOver{} }                      // ending 1: no findings, and the Claude reviewer reported
func (s Reviewing) Incomplete(Reviewed) HandingOver { return HandingOver{} }                      // ending 3: no findings, and the Claude reviewer failed after its rerun

func (s AddressingReview) Clean(ReviewAddressed) HandingOver { return HandingOver{} } // ending 1: the review is clean (AutomatedReview.Clean())

// Not clean, because something was fixed at must or should fix, and the pass
// has reviews left.
func (s AddressingReview) ReviewAgain(ReviewAddressed) Reviewing {
	return Reviewing{Review: s.Review + 1}
}

// Ending 2: not clean, because something was fixed at must or should fix, and
// the pass has no reviews left. Its return holds the diagnosis.
func (s AddressingReview) OutOfBudget(ReviewAddressed) HandingOver { return HandingOver{} }

// Ending 3: the Claude reviewer failed and nothing was fixed at must or should
// fix, whatever budget is left: another review would run the same reviewer on
// the same head. No diagnosis.
func (s AddressingReview) Incomplete(ReviewAddressed) HandingOver { return HandingOver{} }

// crew hand-over's checks pass, once crew has brought the PR body's Evidence
// up to date.
func (s HandingOver) HandedOver() WithUser { return WithUser{} }

// crew hand-over's refusals, by what settles them. The task has no PR, though
// its pr_mode asks for one.
func (s HandingOver) RefusedNoPR(why string) OpeningPR { return OpeningPR{} }

// The PR has no text recorded, as when it was opened by hand.
func (s HandingOver) RefusedNoText(why string) OpeningPR { return OpeningPR{TextOnly: true} }

// The checks refuse the evidence: a criterion has none, it's recorded as not
// run and isn't a user check, or it names an older head than the branch's own
// work, as after any step that moved the head.
func (s HandingOver) RefusedEvidence(why string) GatheringEvidence { return GatheringEvidence{} }

// AUTO_REVIEWS is above 0 and no automated review is recorded at all (today's
// AwaitsAutomatedReview): a pass starts. A review that no longer covers the
// branch refuses nothing: JudgingResolution judges a resolution instead.
func (s HandingOver) RefusedNoReview(why string) Reviewing { return Reviewing{Review: 1} }

// The task is high risk, which the hand-over may have raised it to, and has no
// security review. Or, whatever its risk, a security finding hasn't been dealt with.
func (s HandingOver) RefusedSecurity(why string) SecurityReviewing { return SecurityReviewing{} }

// The brief's Acceptance criteria hold no "- " item to check evidence against.
// Only the lead changes the brief, so crew asks the lead before the step's call,
// as it does at a third refusal.
func (s HandingOver) RefusedCriteria(why string) GatheringEvidence { return GatheringEvidence{} }

// WithUser's moves are all outside moves.
func (WithUser) Conflict() MergingBase            { return MergingBase{} }         // GitHub says the PR conflicts (mergeable), and the task isn't stacked
func (WithUser) CIRed() FixingCI                  { return FixingCI{} }            // GitHub's checks are red (ci_state, then crew ci-fix's read)
func (WithUser) Comments() Answering              { return Answering{} }           // a review round from GitHub, or from the lead (crew review, or a note)
func (WithUser) ReviewAsked() Reviewing           { return Reviewing{Review: 1} }  // the user asks for a review (crew review, or a PR comment): a pass starts, its budget AUTO_REVIEWS and at least 1
func (WithUser) ParentMoved(t string) Restacking  { return Restacking{Target: t} } // the parent's branch moved or merged (restackReason, from git)
func (WithUser) BaseChanged(b string) Retargeting { return Retargeting{Base: b} }  // the task's base differs from the PR's (retargetReason)

func (MergingBase) Clean() HandingOver { return HandingOver{} } // the branch holds its base, here and on origin

// crew couldn't merge the base itself, over a conflict or uncommitted changes in
// its way, say: the stepped record's why says which. What settles it may change
// the branch's own work, so the evidence is gathered again.
func (MergingBase) Conflicted(c Conflict) Resolving {
	return Resolving{Conflict: c, Then: GatheringEvidence{}}
}

// FixingCI and Answering go on to the hand-over with no automated review.
func (FixingCI) Explained(CIExplained) HandingOver { return HandingOver{} }
func (Answering) Answered(Answered) HandingOver    { return HandingOver{} }
func (Answering) SplitChosen(Answered) SplitChosen { return SplitChosen{} } // the return says the user's comment chose the pieces proposed on the PR

// Clean and Retargeted leave no call anything to do here: crew moved the branch or
// the PR, or had nowhere to move it. The hand-over's base check settles the rest.
func (Restacking) Clean() HandingOver       { return HandingOver{} }
func (Retargeting) Retargeted() HandingOver { return HandingOver{} }

// Conflicted is every rebase crew can't make itself, not only one with conflicts.
func (Restacking) Conflicted(c Conflict) ResolvingRestack { return ResolvingRestack{Conflict: c} }

// A resolution goes straight on when no automated review has read the
// branch, when it goes back to Reviewing, which reads it anyway, or when the
// branch holds only what git makes of the task's work by itself. Otherwise
// JudgingResolution judges it first.
func (r Resolving) Resolved(Resolved) BaseChecked { return r.Then }
func (r Resolving) ResolvedAfterReview(Resolved) JudgingResolution {
	return JudgingResolution{Conflict: r.Conflict, Then: r.Then}
}
func (ResolvingRestack) Resolved(Resolved) HandingOver { return HandingOver{} }
func (r ResolvingRestack) ResolvedAfterReview(Resolved) JudgingResolution {
	return JudgingResolution{Conflict: r.Conflict, Then: HandingOver{}}
}

// The verdict picks the move: no review goes on to where the task was going, and
// a review starts a pass (its budget AUTO_REVIEWS and at least 1), which first runs
// the checks the resolution could affect, since it changed the branch's own work.
// There's a review whatever the verdict when the branch's own work changed while the
// resolution was judged, and one with no verdict when this machine lacks the
// commits to judge it by.
func (j JudgingResolution) NoReview(ResolutionJudged) BaseChecked { return j.Then }
func (JudgingResolution) NeedsReview(ResolutionJudged) GatheringEvidence {
	return GatheringEvidence{ReviewOwed: true}
}

// Outside: an answered record on the question. The step's call runs in the
// session sessionFor picks (a side step's is fresh), with the question and the
// answer in its prompt.
func (b Blocked) Answered(string) Caller { return b.Then }

// Outside: an answered record on the question. The step checks the base again
// as it starts, so the lead sets it (crew set <task> base) before answering.
func (b BaseQuestion) Answered() BaseChecked { return b.Then }

// Outside: crew release, crew followup --now, or a key in crew attach. The
// step's call runs again, resuming the session. A note that comes with it is a
// record of its own, for the worker's next call.
func (s Stopped) Released() Caller { return s.Then }

// Outside: crew release, with --to naming one of the steps that made the
// missing commits, or without it for the step the task was in. That step's
// next call starts fresh, with the missing commits and the note on top. This
// move enters a step, so it needs a name of its own when it's built: crew takes
// one named Released to be Stopped's, which enters none (isEntry).
func (LostWork) Released(to Step, note string) Step { return to }

// The return has a conclusion, and origin has no branch for the spike. reader is
// who the report waits on: the goal lead for a goal's spike, else the user.
func (Trying) Concluded(_ Concluded, reader string) WithReader { return WithReader{Reader: reader} }

// The reader is through with the report (crew dismiss).
func (WithReader) Dismissed() Delivered { return Delivered{} }

// Asked stops a step on a question: one its call returned in place of a
// result, or crew's own once too many of its calls were refused or failed, or
// after a refused hand-over the lead has to settle.
// The answer resumes that same step. A step that makes no call can't be passed
// in: the observer's, the security review's and the reviewers' results aren't
// a Return, so they can't ask.
func Asked[S Caller](s S, question string) Blocked { return Blocked{Question: question, Then: s} }

// Conflicted sends a step whose base check, as it starts, found a move of the
// branch that crew can't make itself to Resolving, which comes back to it once
// the head is on the base. The stepped record's why says what stopped crew: a
// rebase that conflicts, say.
// Only a step that checks its base can be passed in.
func Conflicted[S BaseChecked](s S, c Conflict) Resolving { return Resolving{Conflict: c, Then: s} }

// AskedBase stops a step whose base check, as it starts, found the task's
// parent abandoned: only the lead can say what its base is now. question is the
// ID of the question's record. Only a step that checks its base can be passed in.
func AskedBase[S BaseChecked](s S, question string) BaseQuestion {
	return BaseQuestion{Question: question, Then: s}
}

// Stop holds a step at its call, the one running or the next it would start.
// Outside: crew stop, crew followup --now, or a key in crew attach. The
// running call's turn is interrupted as Ctrl-C does, then the call ends with
// everything it started. Only a step that makes a call can be passed in.
func Stop[S Caller](s S) Stopped { return Stopped{Then: s} }

// Lost holds a task whose work a lost machine took with it, from whatever
// step it was in. Outside: crew host up --take finds commits the task made
// that its remotes lack (When origin is out of reach).
func Lost(s Step, host string, missing []LostCommit) LostWork {
	return LostWork{Host: host, Missing: missing, Then: s}
}

// once and withPR (Step types) carry two more outside moves:
//   once.Abandon   → Abandoned: the lead abandons the task
//   withPR.Merged  → Delivered: GitHub says merged (pr_state, from crew sync),
//                    or the lead marks a task with no PR merged (crew set)
```

Outside moves make no call of their own: crew reads the ledger (an answer, an abandon, a merge of a task with no PR, a dispatch), GitHub through `crew sync` (a merge, red CI, a conflict, comments), git (a parent that moved, work a lost machine took with it) or the driver's socket (a stop, a release). A pause makes no move at all: it ends calls, and the step stays as it was. Nor does a note.

No move is started by the worker or by a hook, nor by the crew commands a worker still runs ([Results that crew records](#results-that-crew-records)).

**A step that's turned off is still entered.** `Exhaling.Skipped`, `Observing.Skipped` and `SecurityReviewing.Skipped` make no call. The `stepped` record still shows the step was passed, which is what 081 and 083 want to count.

**With `pr_mode` none there's no PR.** The task goes through `GatheringEvidence.AllHeldNoPR`, and waits in `WithUser` with no PR, as a pr-open task with none does today, until the lead marks it merged with `crew set`. The driver then makes the move `Merged`.

### What the compiler rejects

The compiler rejects a move a step has no method for (`Merged` comes only with `withPR`), a move to another step than the method declares, a question from or an answer to a step that makes no call (`Asked` and `Blocked.Then` take only a `Caller`), a stop of such a step (`Stop` and `Stopped.Then` take only a `Caller`), and a conflict or a question about the base found by, or settled back into, a step that doesn't check its base (`Conflicted`, `AskedBase`, `Resolving.Then` and `BaseQuestion.Then` take only a `BaseChecked`). `Resolving`, `Blocked`, `BaseQuestion` and `Stopped` are the exception to the first: they have no `Merged`, and a merge while a task is in one is handled at run time ([below](#whats-refused-only-at-run-time-and-why)). This scratch file tries eight, and `go build` refuses each:

```go
func moves() {
	_ = worker.Implementing{}.HandedOver()                               // hand over before the PR's steps
	_ = worker.Implementing{}.Merged()                                   // merge before there's a PR
	_ = worker.Blocked{Then: worker.CheckingSize{}}                      // an answer resuming a step that makes no call
	_ = worker.Asked(worker.CheckingSize{}, "q1")                        // a question from a step that makes no call
	var next worker.Exhaling = worker.Asked(worker.Implementing{}, "q1") // a question that doesn't stop the task
	_ = worker.Conflicted(worker.OpeningPR{}, worker.Conflict{})         // a conflict found by a step that doesn't check its base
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

- **Reading a step back from its record.** A `stepped` record stores the step's name and its fields; `load` turns the name into a type with a `switch` and unmarshals the fields into it. A name or a field it doesn't know (a newer crew wrote it, or the step has changed since, say) stops the driver when it's in the task's newest `stepped` record. The records still read, and an older one stops nothing. Writing a `stepped` record refuses a step `load` couldn't read back, and a move the machine doesn't have. Types don't survive a file.
- **Which of a step's moves to make.** The choice rests on values, as each move's comment says ([Move methods](#move-methods)). The driver's `switch` on the result picks the method; the method fixes the target.
- **Outside moves into steps that share both halves of the run.** `Resolving`, `Blocked`, `BaseQuestion`, `SplitChosen`, `Stopped` and `LostWork` come before and after the PR, and so do `SecurityReviewing`, `AddressingSecurity`, `GatheringEvidence`, `FixingEvidence`, `OpeningPR` and `ShorteningEvidence`, which a task comes back to with its PR open after a refused hand-over or a conflict with its base; so they have no `Merged`. A PR merged while its task is in one of them (the user merges while a round's question waits) is seen by the driver at run time: it ends the call if one runs, and records `Delivered` with the merge as its reason. Giving them a `withPR` twin each would double them for a case that happens rarely.
- **Where `LostWork` goes back to.** A task can lose work in any step, and the step a person sends it back to is read from a `stepped` record, so its type is known only at run time.
- **Which call a stop holds.** A stop that comes while crew runs a step of its own holds the next call ([Watching and steering a call](#watching-and-steering-a-call)). Which step makes it depends on the move crew makes, so the driver keeps the stop until it reaches a `Caller` and passes that one to `Stop`. If it comes to a wait or an end before that, it refuses the stop.
- **A call's return.** Its JSON is held to the schema by the agent (`--json-schema`, for Claude Code), then decoded into the result type by crew. A return that fails that check ([The steps](#the-steps)) is refused, and the step's call runs again (see [What crew checks](#what-crew-checks-of-a-result)).
- **The rules around dispatch:** paused, `MAX_WORKERS`, a goal's slots, dependencies and go-aheads stay where they are, in `dispatchChecks`. They decide whether `Implementing` starts at all, from values.
- **Status changes by hand.** `crew set TASK status` stays as it is for a task the machine doesn't hold. For one it holds, `crew set` only abandons the task, takes an abandon back until the driver has made the last move, and marks as merged a task that's with the user and has no PR. It refuses any other status, and says what can be done instead.

### How each move is tested

Each move is tested in Go on the tools seam (item 22), with no real model session. The tests and helpers below are a sketch.

- **The moves themselves** are pure: one table test in `worker/moves_test.go`, a row per move, asserts the step each returns, including what `Then` carries.
- **The driver** is tested a move at a time, with `newTestCrew` on a real git repo and a temp ledger, and `agenttest.Fake` as its agent ([The agent connection](#the-agent-connection)). The fake records every `Spec` it's started with and holds a queue of returns keyed by the step's name, so a test says "the `exhaling` call returns this". The test asserts the call's `Spec` (fresh or resumed, which session, role, model and schema), the `called`, `call_ended` and `stepped` records written, and what crew did on GitHub through `fakeGH` (a reply posted, the PR opened, the PR marked ready). One test starts from a task M1 brought in at `WithUser`, with its PR open and no `opening-pr` record: `GatheringEvidence` goes through `AllHeldNoPR` straight to `HandingOver`.
- **crew's own steps** (`CheckingSize`, `MergingBase`, `Restacking`, `HandingOver`) run on real git: a branch over the limit, a base that merges cleanly, one that conflicts, a third refused hand-over that asks the lead from the step the refusal leads to and starts no call.
- **Steering a call** is tested on the driver, with the fake holding a call open: it takes each `Send` in with a `Taken` event, ends its turn with `ErrInterrupted` on `Interrupt`, and starts a child process (`sleep`) in the call's group. A test sends each command to the socket and asserts what it changed: a note is taken in and recorded once; a stop commits `Stopped` before the interrupt goes, and leaves nothing running in the group; a release starts a new call resuming the session, with the note before the step's instructions; `--now` makes the two moves; a side call is told no note, and `--now` doesn't stop it; a command with no driver acts itself and starts one. `crew attach`'s view is tested on its model, events in and its lines out, as `crew status`'s live view is. `proc.Group` has tests of its own, on real processes: a child that calls `setsid` and one that leaves the worktree are both ended. They need the user's systemd on Linux, so they skip where it's missing (CI's runner, if it has none) and run with `tests/run.sh` locally.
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


## Sessions today, and what each becomes

Every way crew starts, resumes, interrupts or stops a worker session, from the callers of `launchSession`, `relaunch`, `stopJobs`, `stopCrewJobs` and `removeSession`, and from `pauseHook` and `markInterrupted`.

| Today | Where | Becomes |
|---|---|---|
| dispatch, a spike's included: a fresh session with the first-run prompt | `cmdDispatch` → `launchSession` (cmd_dispatch.go) | the move dispatch: `Implementing`'s call, fresh, with an ID crew chose. A spike's: `Trying`'s, where today the worker branches at first-run step 3 |
| followup with a note from the lead | `followup` → `relaunch`; refused while the worker is busy, which tells the lead to SendMessage it instead | not a move. `crew followup` hands the note to the driver over its socket ([Watching and steering a call](#watching-and-steering-a-call)). The `followed_up` record crew writes today gains the note's text. When the task is `Blocked`, an answer comes through `crew answer`, not a note |
| attaching to a worker | `crew attach` → `claude attach <job>` (`syscall.Exec`); agent view | crew's own live view of the call, from its run file and `drive.log`, with keys that send the driver commands: stop, release, a note, a note now (see [Watching and steering a call](#watching-and-steering-a-call)). No take-over |
| stopping a worker by hand | Ctrl-C or stop in agent view, or `claude stop`; crew doesn't know | `crew stop`: the move `Stop`, undone by `crew release` |
| a review round: comments | `forWorker` → `crew followup` | `WithUser.Comments` |
| a review round: red CI | `crew ci-fix`, then followup | `WithUser.CIRed` |
| a review round: a conflict | `crew catch-up`, then followup | `WithUser.Conflict`; a session only on a real conflict |
| a review round from `crew review` | the lead, then followup | `WithUser.Comments`, the comments being the lead's |
| automated review requested | a round line, then followup | `WithUser.ReviewAsked` |
| a nudge: turn ended mid-task | `forWorker`'s `stalled` → `crew nudge` → `followup` | goes. A call always ends with a return; one that fails crew's checks is called again, in the same step, with what was missing (see [What crew checks](#what-crew-checks-of-a-result)) |
| a carry-on after a pause | `interrupted` → followup with `carryOn` | not a move: the step's call ran short, its `call_ended` says so, and the same step's call runs again once the pause ends |
| a task moved here | `movedHere` → `followup --fresh` with a note | not a move: `sessionFor`, by the host ([How a call runs](#how-a-call-runs)) |
| a fresh session for a changed model, effort or settings | `relaunch`'s `changedSince` | not a move: `sessionFor`, by the model, effort or fingerprint |
| a fresh session after a cold resume | `coldResume` | not a move: `sessionFor`, through `Agent.Cold` |
| a resume that fails, started again fresh; a resume that started a copy | `relaunch` (sessions.go) | not a move: the refused resume's `call_ended` says `cannot_resume`, and the step's next call runs fresh with the picking-up prompt, as its `called` record says. A copy shouldn't happen with `-p --resume` (L3) |
| a fresh session after a restack session | `followup`'s `afterRestack` | goes: `ResolvingRestack` runs in a side session, so the next worker call resumes the worker's own |
| a restack | `crew restack` → `startRestack` → `relaunch`, fresh, Sonnet, for a conflict or once git has refused crew's push for 10 ticks | `WithUser.ParentMoved`, crew's; a session only for `Restacking.Conflicted`, a side one. A refused push is a wait on origin ([When origin is out of reach](#when-origin-is-out-of-reach)) |
| a retarget | the same, with the retarget in the note | `WithUser.BaseChanged`, crew's alone |
| a split answer | the answer, then followup | `SizeQuestion`'s moves, by the choice given: `crew answer <task> <question> --split` or `--review`, with any words after it. An answer with no choice records nothing and says how to give one; at the end of a pass there is no question, and the user's comment on the PR is a round for `Answering` ([A review pass](#a-review-pass)) |
| a pause | `pause` → `markPaused` (busy sessions `interrupted`), `waitForTurnsToEnd`, then `stopSessions` → `stopJobs`; with `--force`, no wait, and `endBackgroundWork` | drivers start no call while the mark is there. `crew pause` gives each driver two orders over its socket. The first has it send its running call a message to wrap up (L13), once a `told_to_wrap_up` record says so: if the driver dies, the next one doesn't take what the call returned. `crew pause` then waits up to `WRAP_UP_SECONDS`, and the second has the driver interrupt a call that still runs and end it as a stop does, background work included. `--force` gives only the second. `crew pause` ends a call whose driver died itself, and returns once every call has ended. Its `call_ended` says `cut_short`. |
| the pause hook | `pauseHook`, a PostToolUse hook in worker settings | goes ([Other hooks](#other-hooks)) |
| the `interrupted` key | `pauseHook` sets it through `markInterrupted`; `markPaused` and `stopSessions` set it too | goes: `call_ended` with `cut_short` replaces it |
| stand-down and host down | `standDown`, `hostDown` → `stopCrewJobs` | order every driver on this host to quit, over its socket: it ends its call and exits, which its lock shows. End each call whose driver had died, as the next driver would. A call that won't stop fails the stand-down before the services go off, so the next tick tries again, and keeps the lease here at a host down. Each call's `call_ended` says `cut_short`. The host that takes over sees calls named for another host, and runs them again fresh. Host down still refuses while a task's branch holds commits origin lacks, or the evidence clone does |
| a session refused because it's busy | `closeSession` | the driver lock, which keeps the invariant of one call per task ([What's decided](#whats-decided-and-whats-a-sketch)) |
| the old job removed when a fresh one starts | `launchSession` → `removeSession` | goes: `-p` leaves no job to remove |
| cleanup of a merged or done task | `crew cleanup` → `removeSession`, then the worktree | at `Delivered`: the worktree and the task's run files go; there's no job to stop. A spike in `WithReader` keeps its worktree until `crew dismiss` |
| a goal lead | `cmd_goal.go`: its start, followups, `retireGoal` | out of scope. The same machine could run a goal lead's steps later; until then it keeps `--bg` |

## Facts

Every fact a move is decided from today, built from what `tickTask` (with `movedHere` and `prMayHaveNewComments`), `forWorker`, `followup`, `stalled`, `cmdNudge`, `startRestack`, `cmdDispatch` and `pause` read. No new front-matter key, and crew writes no copy of a recorded fact into the task file. Front-matter keys that aren't the worker's state stay where goal 002 leaves them, read through their accessors, until the proposal "Task files hold only context" retires front matter.

### Statuses

| Status | Today | In the design |
|---|---|---|
| draft, ready | `status` records, the lead's | the same: they come before the machine |
| working | `status` record, from dispatch, followup, restack | worked out from the step: any step at work before the first hand-over |
| needs-input | `status` record, from the worker or tick's "waiting on you" | worked out: `Blocked`, `BaseQuestion`, `SizeQuestion`, `SplitChosen`, `Stopped` ("stopped by you") and `LostWork` ("lost work with <host>") |
| pr-open | `status` record, from `crew hand-over` | worked out: `WithUser` |
| addressing-feedback | `status` record, from followup | worked out: any step at work after the first hand-over |
| reported | none: a spike goes from working to done | worked out: `WithReader`. Neither in flight nor finished: the worker is through, and nothing that follows the spike may go yet. `crew status` lists it as a report to read, as it does a done spike not dismissed yet, until `crew dismiss` or until it's abandoned |
| merged | `status` record, from `crew sync`, or from `crew set` for a task with no PR | the same record, then `Delivered`, by the move `Merged` |
| done | `status` record, from a spike's hand-over | worked out: `Delivered`, by the move `Dismissed` |
| abandoned | `status` record, the lead's | the same record, then `Abandoned`, by the move `Abandon` |

`Status()` works out the status of a task on the machine from its records each time (`statusFromRecords`). A merge or an abandon on record comes first: it counts from when it's recorded, and the driver makes the task's last move only later. Otherwise the newest `stepped` record gives the status. Those two ends are the only `status` records such a task's status goes by. A merge is written by `crew sync`, or by `crew set` for a task with no PR. An abandon is written by `crew set`. A later `status` record that takes the abandon back leaves the task with its step's status again. `crew set` writes that one too, and refuses it once the driver has made the last move.

When a status changed is worked out the same way (`StatusHistory`): the task's `status` records up to its first step, then each step that gave it another status, and then the record of its merge or abandon. A move between two steps of one status is no change, and nor is the driver's last move, which can come many minutes after the merge. Go-aheads, `crew stats`, `crew costs`, the gardener and the "now" line on a task's row all go by this history.

Two of those also need more than the history:

- **`crew stats`** counts a question's wait and not the PR's while a question for the user is open, as today. Today the tick marks such a task `needs-input`; on the machine it stays `pr-open`, or `addressing-feedback` in a round, so the question's own records say when it was put to the user and answered.
- **`crew costs`** takes a spike's finish from when it became `reported`, not from its dismissal. A spike that was `done` before it came onto the machine keeps that finish.

When crew can't load the step, or read the records, the status is `unknown`, and crew shows why. It counts as in flight.

### Keys and other facts

| Fact | Read today by | Record that holds it | Decides |
|---|---|---|---|
| `kind` | dispatch (the spike branch is the worker's) | front matter, the brief's | dispatch or dispatch a spike; a fix's checks in `Implementing` |
| `risk` | the worker, through `crew config` | front matter, the brief's | `SecurityReviewing.Skipped`, `RiskRaised`, `SecurityOwed` |
| `pre_pr_review` | the worker, through `crew config` | front matter, the brief's | `Exhaling.Skipped`, `Observing.Skipped` |
| `pr_mode` | the worker | front matter, the brief's | `GatheringEvidence.AllHeld` or `AllHeldNoPR`; `gh pr ready` at the first hand-over |
| `auto_review` | the worker, through `crew config` | front matter, the lead's | the reviews a pass may run (`AUTO_REVIEWS`): `AddressingReview.ReviewAgain` or `OutOfBudget`, `GatheringEvidence.AllHeldForReview`, `OpeningPR.NoReview` |
| `model` | `launchWorker`, `changedSince` | front matter, the brief's | `sessionFor`, and a worker call's model |
| `effort` | `launchWorker`, `changedSince` | front matter, the brief's | `sessionFor`, and a worker call's effort |
| `worker_model` | `changedSince` | the newest worker `called` record | `sessionFor` |
| `worker_effort` | `changedSince` | the newest worker `called` record | `sessionFor` |
| `worker_fingerprint` | `changedSince`, `afterRestack` | the newest worker `called` record | `sessionFor` |
| `worker_job` | `tickTask`, `forWorker`, `followup`, `startRestack`, `Dispatched`, `movedHere` | retired: `-p` has no job | |
| `worker_session` | `stalled`'s transcript, `coldResume`, `relaunch` | the newest worker `called` record | the session a same-session call resumes |
| `worker_name` | `launchSession` | the `called` record | the session's name |
| `worktree` | everywhere a session starts; `movedHere` | front matter, as today | where calls and crew's git work run; the driver makes it when it isn't on this machine |
| the host a session runs on | `movedHere` (a worktree not here, a job not listed) | the newest `called` record's host | `sessionFor` |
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
| CI rounds the branch caused | `tickTask` (`redCIRounds`, `ciFixes`) and `crew ci-fix`'s limit | the round records goal 002 adds, with the worker's word (`ci_cause`) recorded by `crew ci-summary`'s code, which crew runs from each red commit's `BranchCaused` in the return | `CIRed`, or `crew ci-fix`'s question to the user past the limit, as today |
| `mergeable` | `tickTask` (`crew catch-up`) | front matter, `crew sync`'s read | `Conflict` |
| `merge_state` | `crew ci-fix`, `crew catch-up` | front matter, `crew sync`'s read | `Conflict`, and whether CI is red or only pending |
| `pr_updated` | `prMayHaveNewComments` | front matter, `crew sync`'s read | whether `crew feedback` reads the PR |
| `feedback_since` | `prMayHaveNewComments` | front matter, `crew feedback`'s | the same |
| `review_rounds` | `forWorker`, `followup` | the round records goal 002 adds (177, 179) | `Comments`, `CIRed`, `Conflict`, `ReviewAsked` |
| `last_round_sent` | `forWorker`, `followup` | retired: the `stepped` record into `Answering`, `FixingCI`, `MergingBase` or `Reviewing` that names the round | no round sent twice |
| `interrupted` | `forWorker`, `followup` | retired: `call_ended` with `cut_short` | the step's call runs again after a pause |
| `report_sent` | `cmd_goal.go` (a goal lead's) | as today | out of scope |
| open questions | `tickTask`, `stalled`, `followup` | `question` and `answered` records | `Blocked.Answered`, `BaseQuestion.Answered`, the other question steps |
| nudged without progress | `cmdNudge` (`NudgedWithoutProgress`) | retired with the nudge; `nudged` records stay readable as history | |
| how many times a step's call has run | (nothing today) | the `called` records since the step's `stepped` whose `call_ended` says `refused` or `failed` | the retry limit |
| handed over at least once | `HandedOver` (the status history) | the first `stepped` record into `WithUser`, or the status history for a task handed over before the machine | `BaseChecked`'s rebase-or-merge rule; `gh pr ready` once |
| paused | `refuseIfPaused`, `markPaused` | the mark file `projects/<p>/paused`, as today | no call starts |
| evidence | `crew hand-over` | `evidence` records (goal 002), from `GatheringEvidence`'s return, and the `evidence_judged` and `evidence_overruled` records about them | `GatheringEvidence`'s moves, `HandingOver` |
| user checks | `crew hand-over` | `user_check` records | the same |
| automated reviews, findings, outcomes | `crew hand-over`, the worker | `automated_review` and `finding` records, from `Reviewing`'s return, and `outcome` records, from `AddressingReview`'s | `Reviewing`'s moves, `AddressingReview`'s, and [the review budget](#a-review-pass) |
| security review | `crew hand-over` | `security_findings` records, from `SecurityReviewing`'s return, and `security_review` records, from `AddressingSecurity`'s or a clean review's | `SecurityReviewing`'s moves, `SecurityOwed`, `HandingOver` |

### Liveness

| Fact | Read today | In the design |
|---|---|---|
| a worker is busy (`busy()`: working and mid-turn, or waiting) | `claude agents --json` | a `called` record with no `call_ended`, whose run file has no `TurnEnded` yet and whose driver lock is held |
| its turn ended (`turn_duration`) | the transcript | a `TurnEnded` read from the run file (Claude Code's `result` line, unless it's empty) |
| it waits on origin, or holds work origin lacks | `crew host down`'s check of unpushed commits | git, what the driver kept of its last try, and the record the wait began at ([When origin is out of reach](#when-origin-is-out-of-reach)) |
| it waits on background work (`readBackground`) | the transcript's task notifications | the newest `Background` event read from the run file (Claude Code's `background_tasks_changed`, L15), which [the end of a call](#how-a-call-runs) waits on |
| a task the user stopped | (nothing today) | `Stopped`, with a `call_ended` `stopped`; `crew status` shows "stopped by you" |
| quiet for `stallAfter` | the transcript | goes with the nudge. No step's call has a deadline, so none is ended for running long |
| resume or fresh (`coldResume`) | `claude agents` and the transcript | `Agent.Cold`, given the time since the last `call_ended`, or since its `last_active`, and its `Usage.Context` ([How a call runs](#how-a-call-runs)) |
| workers running, for `MAX_WORKERS` | `runningWorkers(c.agents())` | tasks with a call running, from the records ([Rules the design changes](#rules-the-design-changes)) |

## Where a task is

Four record kinds, written only by crew, in the task's records file like the others:

```go
// Stepped: the task entered a step. Written by the move, in the same commit as
// the records the move's own work wrote. Its time is "since when".
type Stepped struct {
	Step  string `json:"step"`            // the Step's Name()
	Move  string `json:"move"`            // the method that made it ("Implemented"), or "dispatch" for the first
	Round int    `json:"round,omitempty"` // the last round the move took up
	Head  string `json:"head,omitempty"`  // the branch's head when the move was made, in full
	// OriginHead is the commit origin's branch was at, as last fetched or pushed.
	OriginHead string `json:"origin_head,omitempty"`
	Why   string `json:"why,omitempty"`   // what stopped crew, when that's what led here: why it refused a hand-over, say
	// The step's own fields (a review's number, a restack's target, the step a
	// Resolving, Blocked or BaseQuestion goes back to), as the step marshals them.
	// load reads them back through the step's type, a nested step through load
	// again.
	Data json.RawMessage `json:"data,omitempty"`
}

// Called: crew is about to start a call. Written and committed before the
// process starts. The record's own ID is the call's, and the run file's name.
type Called struct {
	Step        string `json:"step"`           // the stepped record's ID
	Role        string `json:"role,omitempty"` // agent.Role; none when the prompt carries all the instructions
	Session     string `json:"session"`
	Fresh       bool   `json:"fresh"`
	Worker      bool   `json:"worker"`          // the task's worker session, which later calls resume
	Model       string `json:"model,omitempty"` // none for the agent's default
	Effort      string `json:"effort,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Host        string `json:"host"`
	Head        string `json:"head,omitempty"` // the branch's head as the call starts, in full
	Range       reviewRange `json:"range,omitzero"` // the commits a reviewer's call was asked to read
}

// CallEnded: how a call ended, and what it cost.
type CallEnded struct {
	Call       string          `json:"call"`    // the called record's ID
	Outcome    string          `json:"outcome"` // returned, refused, died, cut_short, usage_limited, cannot_resume, failed, stopped
	Why        string          `json:"why,omitempty"`
	Until      time.Time       `json:"until,omitzero"` // when the usage limit that ended the call lifts, if the return says
	Turns      int             `json:"turns"`
	Usage      agent.Usage     `json:"usage"`                // its tokens, its last request's context, its cost in dollars
	Exited     bool            `json:"exited,omitempty"`     // its process exited normally, so a resume restores its spend
	LastActive time.Time       `json:"last_active,omitzero"` // when a call that another driver left last wrote anything
	Result     json.RawMessage `json:"result,omitempty"`     // the return, once crew's checks pass
	Head       string          `json:"head,omitempty"`       // the branch's head as the call ended, in full
}

// EvidenceCommitted: crew evidence committed a file to crew's clone of the
// evidence repo. Only a machine that takes over reads it (When origin is out
// of reach).
type EvidenceCommitted struct {
	Commit string `json:"commit"` // the evidence repo's commit, in full
}
```

What each gives:

- **The step a task is in:** its last `stepped` record. Each `stepped`, `called`, `call_ended`, `security_findings`, `security_review` and `automated_review` record names the ones it comes after (`after`), and that orders them, not their times: a clock may be wrong. Times order only what that leaves open. **Since when:** that record's `at`. `crew status` shows both, with the call running if there is one ("reviewing, review 2, call running 6 min") — 220's objective.
- **Every session and call each step made:** the `called` records whose `step` is that step's `stepped` ID. A session is on record before it starts (item 13). Subagents a call runs (`/simplify`'s agents) have their transcripts under the session's `subagents` folder; the `call_ended`'s usage includes theirs (L8, and [How a call runs](#how-a-call-runs) for how crew takes the call's share).
- **Costs per step:** the `Dollars` of the step's `call_ended` records, added up for each model. They come from Claude Code's `modelUsage`, which adds up to its `total_cost_usd` ([How a call runs](#how-a-call-runs)) — 076's objective, and what 075 compares against value.
- **What a step yielded:** the records its work wrote (findings, outcomes, evidence), and the return kept in its `call_ended`. The exhale's and the observer's raised and taken come from `Exhaled` and `Addressed` there, after crew's checks have held them to the commits: 083's objective.

### A worked example

Task `301-example` (risk low, pre-PR review on, `AUTO_REVIEWS` 2, `pr_mode` ready, `REPLY_TO_THREADS` yes), through its first run and one review round. Each line is a record in `301-example.records.jsonl`, shortened: `id` and `by` left out, times in UTC.

```jsonl
{"at":"09:00","status":{"to":"ready"}}
{"at":"09:02","stepped":{"step":"implementing","move":"dispatch"}}                        # s1
{"at":"09:02","called":{"step":"s1","role":"implementer","session":"7f3a…","fresh":true,"worker":true,"model":"opus","host":"tower"}}  # c1
{"at":"09:41","call_ended":{"call":"c1","outcome":"returned","turns":96,"usage":{"context":131000,"models":{"…":{"dollars":4.10, …}}}}}
{"at":"09:41","stepped":{"step":"exhaling","move":"Implemented"}}                         # s2
{"at":"09:41","called":{"step":"s2","role":"implementer","session":"7f3a…","worker":true,"model":"opus","host":"tower"}}  # c2
{"at":"09:48","call_ended":{"call":"c2","outcome":"returned","turns":9,"usage":{"models":{"…":{"dollars":0.61, …}}}}}
{"at":"09:48","stepped":{"step":"checking-size","move":"Exhaled"}}                        # s3
{"at":"09:48","stepped":{"step":"observing","move":"Under"}}                              # s4
{"at":"09:48","called":{"step":"s4","role":"casual-observer","session":"a91c…","fresh":true,"model":"light","host":"tower"}}  # c3
{"at":"09:51","call_ended":{"call":"c3","outcome":"returned","turns":14,"usage":{"models":{"…":{"dollars":0.12, …}}}}}
{"at":"09:51","stepped":{"step":"addressing-observer","move":"Found"}}                    # s5: the observer found something
{"at":"09:51","called":{"step":"s5","session":"7f3a…","worker":true, …}}                  # c4
{"at":"09:58","call_ended":{"call":"c4","outcome":"returned", …}}
{"at":"09:58","stepped":{"step":"security-reviewing","move":"Addressed"}}                 # s6
{"at":"09:58","stepped":{"step":"gathering-evidence","move":"Skipped"}}                   # s7: the risk isn't high
{"at":"09:58","called":{"step":"s7","session":"7f3a…","worker":true, …}}                  # c5
{"at":"10:10","call_ended":{"call":"c5","outcome":"returned", …}}
{"at":"10:10","evidence":{"criterion":1,"commit":"4be21c0", …}}                           # crew's, from the return
{"at":"10:10","evidence":{"criterion":2,"commit":"4be21c0", …}}
{"at":"10:10","stepped":{"step":"opening-pr","move":"AllHeld"}}                           # s8
{"at":"10:10","called":{"step":"s8","session":"7f3a…","worker":true, …}}                  # c6
{"at":"10:11","call_ended":{"call":"c6","outcome":"returned", …}}                         # crew opens the PR, sets pr
{"at":"10:11","stepped":{"step":"reviewing","move":"Opened","data":{"review":1}}}         # s9: a pass starts
{"at":"10:11","called":{"step":"s9","role":"reviewer","session":"d3e1…","fresh":true,"model":"opus","host":"tower"}}  # c7, a side call
{"at":"10:30","call_ended":{"call":"c7","outcome":"returned", …}}
{"at":"10:30","automated_review":{"number":1, …}}                                         # r1: crew's, from the return, before any fix
{"at":"10:30","finding":{"review":"r1","number":1,"severity":"should fix", …}}            # f1
{"at":"10:30","stepped":{"step":"addressing-review","move":"Found","data":{"review":1}}}  # s10
{"at":"10:30","called":{"step":"s10","session":"7f3a…","worker":true, …}}                 # c8
{"at":"10:38","call_ended":{"call":"c8","outcome":"returned", …}}
{"at":"10:38","outcome":{"finding":"f1","kind":"fixed","commits":["9d0e5a1…"],"verdict":"agree","severity":"should fix"}}   # crew's, from the return
{"at":"10:38","stepped":{"step":"reviewing","move":"ReviewAgain","data":{"review":2}}}    # s11
{"at":"10:38","called":{"step":"s11","role":"reviewer","session":"41b8…","fresh":true, …}}  # c9
{"at":"10:53","call_ended":{"call":"c9","outcome":"returned", …}}
{"at":"10:53","automated_review":{"number":2, …}}                                         # no findings: crew posts the summary
{"at":"10:53","stepped":{"step":"handing-over","move":"Clean"}}                           # s12: the pass ends clean
{"at":"10:53","stepped":{"step":"gathering-evidence","move":"RefusedEvidence"}}           # s13: the evidence names 4be21c0, before the fix
{"at":"10:53","called":{"step":"s13","session":"7f3a…","worker":true, …}}                 # c10
{"at":"11:01","call_ended":{"call":"c10","outcome":"returned","usage":{"context":145000, …}}}
{"at":"11:01","evidence":{"criterion":1,"commit":"9d0e5a1", …}}
{"at":"11:01","evidence":{"criterion":2,"commit":"9d0e5a1", …}}
{"at":"11:01","stepped":{"step":"handing-over","move":"AllHeldNoPR"}}                     # s14
{"at":"11:01","stepped":{"step":"with-user","move":"HandedOver"}}                         # s15; crew ran gh pr ready
```

That afternoon the user leaves two comments, and `crew feedback` records round 1.

```jsonl
{"at":"14:20","round":{"number":1,"comments":[{"id":"881", …},{"id":"882", …}], …}}       # goal 002's round record
{"at":"14:21","stepped":{"step":"answering","move":"Comments","round":1}}                 # s16; crew reacts 👀 as the call starts
{"at":"14:21","called":{"step":"s16","session":"b2d4…","fresh":true,"worker":true, …}}    # c11, cold: see below
{"at":"14:33","call_ended":{"call":"c11","outcome":"returned", …}}                        # crew posts the two replies
{"at":"14:33","stepped":{"step":"handing-over","move":"Answered"}}                        # s17
{"at":"14:33","stepped":{"step":"gathering-evidence","move":"RefusedEvidence"}}           # s18: the change moved the head
{"at":"14:33","called":{"step":"s18","session":"b2d4…","worker":true, …}}                 # c12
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

[The steps](#the-steps) says what crew checks of each step's result. This is what happens when a check fails.

A return that fails a check isn't a move, and crew records nothing from it: not the evidence, nor the review or any of its findings. crew records `call_ended` with `refused` and the reasons, all of them at once, and calls again in the same session: "Your last call returned X, but Y. Do Z, then return." The session still holds the step's prompt, so the call isn't told that again, except at `ShorteningEvidence`, whose prompt holds evidence that may have been recorded again since; a call that starts afresh, or resumes after a call that didn't return, gets the step's prompt, then the reasons. A worker call that starts afresh on a task that already holds work gets the picking-up prompt before those. A step crew sent the task to for a refused hand-over or a conflict is told why too, after its own prompt. For a refused hand-over that's only what was wrong: what `crew hand-over` tells its caller to do about it is for today's worker, and the step has instructions of its own. A call that fails or dies is made again too, a side call in a fresh session. After three calls refused, failed or died in a step, counted together since its `stepped` (a `Committed` one, which enters the step again, doesn't restart the count), crew asks what to do instead, and the task is `Blocked` with the step as its `Then`. The question goes to whoever the worker's own would: a goal's lead, or else the user. A call that reached a usage limit, or couldn't resume its session, doesn't count, nor does one `cut_short`, which crew ended on purpose, for a pause say ([Stops partway](#stops-partway)). Each call after one that died or was `cut_short` is told it was cut short, and to look for what that one left and carry on from it, until one returns or an answer runs the step again. A call that works in a copy of the branch, an observer's or a reviewer's, isn't: the copy went with the call before it. An outage at the agent's end counts, as any other error of the agent's does. A loop between steps enters a new step each time round, which restarts that count, so crew counts the loop's moves apart, since the last `HandedOver` or answered question: the `stepped` records out of `HandingOver` with a `Refused…` move, and the `stepped` records into `FixingEvidence` ([A review pass](#a-review-pass)). It leaves out an evidence refusal of a task that went through `AddressingReview` since it last gathered evidence or was last with the user: the review's fixes staled the evidence, so nothing went wrong, and the pass's budget bounds how often it happens. At the third, crew makes the move as usual, then asks the lead from the step it leads to, before that step's call: `Asked(GatheringEvidence{}, q)` for an evidence refusal, `Asked(FixingEvidence{}, q)` with the criteria that failed each time. The answer resumes that step, with what went wrong and the answer in its prompt, and starts the count again. The step has had no call yet, so its own prompt goes with them, even when the call resumes a session. 078 found background workers act well on a refusal ([Claude Code behaviour it relies on](#claude-code-behaviour-it-relies-on)).

## Stops partway

For each kind of move, what happens when the call or crew stops partway (a pause, a crash, a usage limit), and how crew carries on so the move happens once.

The driver commits twice for each call: `called`, before the process starts; then, after the call and the step's own work on GitHub, `call_ended`, the records of that work and the next `stepped`, together. When that work waits on origin, `call_ended` is committed first, on its own, and the rest once origin answers ([the wait](#when-origin-is-out-of-reach)). A tick that finds a task whose newest `called` has no `call_ended` looks at its run file:

| What the tick finds | What it means | What crew does |
|---|---|---|
| a return in the run file (a `TurnEnded`, read with `Agent.Read`), the lock free | the call ended, or still works; crew stopped before it committed the move | a new driver waits for the call's last return ([below](#a-return-that-may-not-be-the-last)), ends what the call left running, then makes the move, work and all |
| no return, the driver lock held | the call is running, and its driver waits for it | nothing |
| no return, the lock free | the driver died, and its call died with it or still runs | a new driver, holding the lock, ends the call's group (`Group.End`): it finds the group by the name the `called` record gives, so it needs no pid. `End` returns what still runs after its SIGKILL, or that it couldn't list the processes. While anything does, the driver records nothing and starts no call: it exits, and the next tick tries again. Once nothing runs there, `call_ended` `died`, since the call was lost with its driver; the step's call runs again, resuming the same session (a side call starts fresh) with the step's prompt, then "A call of this step was cut short. Its work may be there already, committed or not: check git status and git log --oneline -5. Carry on from what it left, then return." An observer's or a reviewer's call isn't told that last part |
| a return with a `UsageLimit` | the call hit a limit | `call_ended` `usage_limited`, with the time the limit lifts if the return says it; no call starts for the project until then. With no time, none starts until the user runs `crew resume --project <p>`, which writes a `limit_lifted` record beside each such limit, in its task's own records. Until then `crew status` says so on the project's line. Neither hold is a pause: what already runs carries on. A driver held back exits |
| a `called` from another host | the task moved here | crew fast-forwards the branch here to origin's, for the commits the call pushed; then `call_ended` `cut_short`, by this host; the next call is fresh |
| the task `Stopped`, its newest `called` with no `call_ended`, the lock free | the driver died after it committed the stop, before the call was ended | a new driver, as for one that died: it ends the call's group and records `call_ended` `stopped`. It makes no move, so the task stays `Stopped` |

A driver that dies mid-call closes the call's stdin with it, which ends the call as L17 found, so its return usually reaches the run file and the first row applies; if it exits without one, the third does. A note the call was given counts as delivered only if the dead driver recorded that by then. The next driver doesn't look for it in the run file: it puts the note in the next call's prompt, and says that an earlier call may have had it already. So a note is never lost, and is told twice only when the records can't say.

What leads hear of a move (a hand-over, a move to the base, a question) is written down before the move's commit, and told after it. A driver that dies between the two leaves the news for the next tick, which tells it if the move is on record and drops it if not: after such a move the task may rest, so no other driver would tell it.

When a call ends with no return crew can use while its driver lives, the driver ends the call's group before it records the end, whatever the call's process did. If it can't, the `called` record stays open, as in the third row.

So only one call runs a task at a time: a new driver starts a call only once the old one is gone. The tick starts that driver even while the project is paused or held for a usage limit, or the task is `Stopped`; it ends the call and starts none. A pause that comes while the driver waits for a call counts too, since the driver looks for one each time it looks at the call. On a paused project, a call that's done still makes its move, unless its return waited on origin or GitHub: that one waits for the resume. One that isn't is `cut_short`, even if it has returned once, and runs again after the pause.

Crew may have died after some of the step's work on GitHub, so the next driver may do it again. Every piece of it is safe to run twice:

| Move's work | Why running it twice is safe |
|---|---|
| reactions | GitHub keeps one reaction of each kind per person |
| replies | crew tags each reply with its comment's kind and ID and looks for the tag on the PR before posting. Today's `crew reply` does neither (one tag for every reply, posted unconditionally), so item 6b adds both |
| the review summary | crew's hand-over finds the pass's comment by its hidden tag, and edits it rather than post another |
| the PR body's Evidence | it's written whole from the records, so a second write changes nothing |
| the CI comment | one per sha: crew looks for its own on that sha first |
| opening the PR | `gh pr list --head <branch>` first; an open PR is recorded, not opened again. crew writes a `pr_opening` record before each request, and one with GitHub's words when GitHub refuses it. A request with no refusal on record and no PR found may still have opened one, so crew asks the lead, and opens another only once that's answered with no PR recorded. While origin lacks the PR's base, crew waits for the task whose branch it is to push it. When that task was abandoned, or the base is no task's, crew asks the lead for another. `crew sync` leaves a driver's task's PR for the driver to find |
| `gh pr ready`, `gh pr edit --base` | the same state twice is no change |
| a crew rebase or merge | it starts from the branch here, and pushes with a lease on origin's branch, only over commits the branch here has held ([Who pushes](#when-origin-is-out-of-reach)); a push refused because origin moved holds up only what needs origin, as [the wait](#when-origin-is-out-of-reach) says |
| rerunning CI | crew reruns a run's failed jobs only while the run is on its first attempt (`gh run list`) and no `ci_rerun` record says crew has asked. It writes that record before it asks, so it asks at most once per run, whatever became of the request. When GitHub still lists no rerun 10 minutes after a later driver first finds none, the comment asks for a person to rerun it |
| the records | a move's records, its `call_ended` and its `stepped` are one commit, written together or not at all. That includes the evidence, the review and its outcomes a call returned. The exception is a wait on origin, whose `call_ended` goes first ([the wait](#when-origin-is-out-of-reach)) |

Per kind of move:

| Moves | Pause | Crash of the call | Crash of crew | Usage limit |
|---|---|---|---|---|
| a worker call (`Implementing`, `Exhaling`, `AddressingObserver`, `AddressingSecurity`, `GatheringEvidence`, `FixingEvidence`, `OpeningPR`, `AddressingReview`, `FixingCI`, `Answering`, `ProposingSplit`, `Resolving`, `Trying`) | the driver asks the call to wrap up; after `WRAP_UP_SECONDS` crew ends it: `cut_short`; after the resume the same step's call runs again in the same session | `died`, then the same | the next tick reads the run file | `usage_limited`, the step waits for the limit, then the same |
| a side call (`Observing`, `SecurityReviewing`, `Reviewing`, `ResolvingRestack`, `JudgingResolution`, `ShorteningEvidence`) | the same, but a cut-short side call simply runs again fresh: the observer, the resolution's judge and the shortening of evidence are cheap, a restack's conflict starts again from the branch here, and a review's reviewers run again before anything is recorded ([Measurements](#measurements): the casual observer, and work lost when a call stops partway) | the same | the same | the same |
| crew's own (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver`) | crew finishes the move it's making: none waits on a model, and each takes seconds | | the next driver makes the move again: each starts from git and the records | |
| outside moves (dispatch, answer, merge, abandon, round) | dispatch waits; the rest are recorded and made after the resume | | the record that triggers them is still there, so the next tick sees it again | |

**A fixing call that dies partway loses no finding and reviews nothing twice.** A judging step's move is made, with its records (the review, its findings, the `security_findings`, the evidence, with each check that failed), before the fixing step's call starts. If `AddressingReview`, `AddressingObserver`, `AddressingSecurity` or `FixingEvidence` is cut short, crashes or hits a usage limit, the findings or failed criteria are on record, and the step's call runs again as for any cut-short call above, with them in its prompt: it carries on from the branch (a commit it made is a fix it can see), and `AddressingReview`'s return has to [account for each commit](#a-review-pass). The reviewers don't run again, and no review is recorded twice. Only a review cut short itself, before its move, starts again: its reviewers run again, as for any side call. A finding crew has recorded and an outcome not yet recorded is the normal state of a task in `AddressingReview`.

A merge or abandon while a call runs: the driver, which reads the ledger while it waits, ends the call (`cut_short`) and makes the move; if the driver had died, the next one does. What the call returned is dropped, since its work, a push say, could bring back a branch GitHub deleted. An abandoned task's call isn't resumed. A merge or abandon of a `Stopped` task runs no call, so it only makes the move.

An abandon the user takes back: the driver asks again, with the ledger lock held, before it makes the last move, so the task stays at its step and the driver carries on there. A call crew ended for the abandon stays `cut_short`, even when the user took the abandon back while the call was ending, so it isn't one of its step's tries.

A stop or a release is a move like the others: one commit, made by whoever holds the driver lock. The driver commits `Stopped` before it interrupts the call, so a crash between the two leaves a task nothing restarts, and the next driver ends the call (the row above). A stop that finds a call a dead driver left does the same, unless that call was done: its return is taken first, as in the first row.

### A return that may not be the last

Background work the agent reports starts another turn when it ends, whose return replaces the one before. So a new driver goes by the call's output, which says whether the call is done: no turn or such work is under way, and no turn is due.

- **While the call isn't done and something of it runs,** the driver waits, however quiet the call is, and says so in `drive.log`.
- **Once the call is done,** its last return counts. When it has written nothing for 10 seconds, the driver ends what it left running, a dev server say.
- **When the call isn't done and nothing of it runs,** it died, and crew makes no move from the return it made. crew records `died`, or the usage limit or agent's error that return holds, as the call's own driver would have. After `died`, the step's call runs again, as in the third row.

An agent that crashed while it worked, and left something running, looks like one that still works. The driver waits until that has ended, or the project is paused.

## Migration plan

The goal's items in dispatch order. It waits on goal 002, whose records (rounds, reviews, evidence, questions) the steps' checks read. Sizes are rough, against `MAX_PR_LINES` (1000).

One release cuts over ([decided](#whats-decided-and-whats-a-sketch)). The driver takes over dispatch and every round, and the old path goes in the same release: there's no period where both run, no marker for a task on the old path, and no code to adopt one. The upgrade is planned instead ([below](#the-upgrade)). Clean restacks ship first, on their own, because they save money now.

**Main stays releasable.** Items 3a to 8 merge to main before the cutover, but nothing a user or a tick runs reaches them: they register no command, hook or setting, and write no record outside their tests. The one exception is `crew doctor`'s live checks (3c), which a user reaches with `--with-agents`: they make no move and write no record, and the version they keep is this machine's, outside the ledger, so they change no decision. A release cut from main meanwhile behaves as the one before it, so crew still decides from what it read before, as project memory asks. Items 9a, 9b, 10a and 10b are the cutover's fact group, the code that writes the new records, its migration and the code that reads them, and go in the next release together. The cost is code that runs only in tests on main for as long as items 3a to 8 take, so they go back to back.

| # | Item | Objective | Size | Migrations |
|---|---|---|---|---|
| 1 | Clean restacks by crew | a clean restack or retarget runs no model session: crew rebases, pushes with the lease, retargets and sets `base`. A conflict still starts today's fresh Sonnet restack session (167, review-plan item 5). Since crew leaves the worker's fingerprint as it was, the next round resumes the worker's session rather than starting fresh (`afterRestack`), so most fresh pick-ups after a restack go too | ~600 | none: `restack_sent` and `retarget_sent` keep their meaning |
| 2 | Spike: `claude -p` for worker calls | run L1 to L5 and L11 to L17 below, one real call each, with the call in a systemd scope; say whether the agent connection and `crew attach` work as designed, and measure one run of the contract's checks on Haiku | no PR | none |
| 3a | The agent connection | package `agent`: the interface, its events, returns and errors, the contract's checks, and `agenttest.Fake`, which passes them | ~600 | none |
| 3b | Process groups | package `proc`: `Group` on Linux (a systemd scope) and on a Mac (a process group, the marker and the worktree), with tests on real processes; today's `proc*.go` move into it | ~500 | none |
| 3c | Claude Code's implementation | package `agent/claude`: the flags, stream-json, `Read`, `Cold`, `Fingerprint`, the prices, the error kinds and `claude.Config`, tested on fixtures of its output; Claude Code's own checks; `crew doctor` runs the contract | ~900 | none |
| 4 | The machine's types | the `worker` package's step types, their names, `load`, their results' schemas (invopop/jsonschema), the `stepped`, `called`, `call_ended` and `evidence_committed` record kinds, and the moves' table test | ~700 | none |
| 5 | The driver | `crew drive`'s loop, unregistered: the driver lock, the socket, the ledger read, stops partway, crew's checks of a result, the retry limit, and crew's own steps (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver` with its refresh of the PR body's Evidence), crew's push, the evidence clone's push, and the waits on origin ([When origin is out of reach](#when-origin-is-out-of-reach)) | ~1,150: it may split at crew's own steps | none |
| 6a | Rounds: conflicts and CI | `WithUser`'s `Conflict` and `CIRed` moves, `FixingCI`, `Resolving`, and `JudgingResolution` with its verdict on the PR, before the hand-over and after it; the hand-over's check of a stale review goes, and `staleReview` stays for `nextReviewRange` | ~600 | none |
| 6b | Rounds: comments and review requests | `Answering` (with a split asked for on the PR), `Reviewing` and `AddressingReview` for a requested pass, `GatheringEvidence.AllHeldNoPR` and `FixingEvidence`; crew posts replies (tagged per comment, so a second run posts none) and summaries, and records the evidence, the review with its findings' outcomes, and the user's decisions from the returns ([Results that crew records](#results-that-crew-records)) | ~1,100: it may split at `Reviewing` | none |
| 7a | The first run, to the PR | `Implementing` to `OpeningPR` as calls and crew's steps: the judging steps (`Observing`, `SecurityReviewing`, `GatheringEvidence`) each with the fixing step that follows (`AddressingObserver`, `AddressingSecurity`, `FixingEvidence`), the `security_findings` recorded from the judging return and the `security_review` from the fixing one (or from a judging return that found nothing), what's said with `--review` told once to each worker session, up to the call that writes the PR's text, and the step prompts as new files: `implementer.md` stays as it is until the cutover (review-plan item 20) | ~1,050: it may split at the observer | none |
| 7b | The first run: automated review and hand-over | `Reviewing`'s pass and `AddressingReview`, the pass's endings and the PR's list of fixes no review read ([A review pass](#a-review-pass)), the first `HandingOver` and `gh pr ready` | ~700 | none |
| 7c | Spikes | `Trying` and its conclusion, and `WithReader`, which `crew dismiss` ends | ~300 | none |
| 8 | Watching and steering | `crew attach`'s live view (its model and keys), the socket's client, and stop, release and notes in the driver | ~600 | none |
| 9a | The cutover | register `crew drive` (done, with tick's start of the drivers and cleanup's wait for them, in `462-tick-starts-drivers`), `crew stop` and `crew release`; `crew answer`'s help and completions gain `--split` and `--review`; `crew attach` and `crew followup` switch to the driver; dispatch and tick start drivers; pause and stand-down go through the socket; `crew status` shows steps and waits on origin, the tick's news a fault that doesn't clear, and `crew doctor` whether origin and `gh` answer; `crew host up --take` makes `Lost` and `crew release --to` takes a task out of `LostWork`, `crew host down` counts the evidence clone's unpushed commits and no spike's, and `crew evidence` merges origin into its clone and writes `evidence_committed` ([When origin is out of reach](#when-origin-is-out-of-reach)); `implementer.md` shrinks to what applies to every step, `agents/reviewer.md` loses its rebuttal-round text, and `lead.md` loses its busy-worker and `SendMessage` advice; the pr-review skill is retired with the recording commands in 10b (its step 6 goes with it, and `AUTO_REVIEW_REBUTTALS` in 10b), since its step 8 records through them and its round text no longer matches the reviewer's profile: a manual review is `crew review`, which runs `Reviewing` through the driver; `crew nudge` goes. After it, nothing starts or resumes a worker with `--bg` | ~1000: it may split at the prompts | M1 ([below](#the-upgrade)) |
| 9b | The rules | ARCHITECTURE.md's principles, Sessions, Main flows and Assumptions, CLAUDE.md, LEDGER.md and SETUP.md say what the machine does. SETUP.md's `crew stats` says that a finding fixed only in part counts as left for you too, when the rest is yours to decide: only an outcome told in fields does. It says that crew reacts to a comment as the call that takes it up starts, so a `crew review` comment gets its 👀 and 🚀 together, once the other rounds are dealt with | docs only | none |
| 10a | Delete the old path | `stalled`, `markInterrupted`, `readBackground`, followup's resume path, the restack note and its `tests/guard.sh` check, the readers of the keys [Keys and other facts](#keys-and-other-facts) marks retired, and the pause hook | ~700, mostly deletion | none |
| 10b | Delete the recording commands | `crew record-evidence`, `crew record-security-review`, `crew automated-review`, `crew finding`, `crew outcome` and `crew user-decided`, with their tests and completions, the `pr-review` skill and `AUTO_REVIEW_REBUTTALS`: after the cutover crew records what they did from the steps' returns | ~1,900, all deletion. It's past `MAX_PR_LINES`, which counts deletions; whole files deleted read quickly, so I'd take it whole when the split question comes | none |
| 11 | Costs per step | `crew costs` and `crew stats` group `call_ended` usage by step (076, 075) | ~400 | none |
| 12 | The other calls | The gardener and the misses agent start their calls through `agent.Agent`, so nothing else in crew runs `claude -p` | ~400, any time after 3c | none |

**What Isaac's four decisions of 2026-12-02 change here.** Not the plan's shape: the same items in the same order, one cutover, one migration. Item 3 splits in three, because the agent connection, the process groups and Claude Code's implementation each stand on their own and together pass `MAX_PR_LINES`; the record kinds move to item 4, beside the types they store. Item 8 shrinks by about 300 lines with no take-over, kill or held call. Item 12 is new. In all, the goal grows from about 9,200 lines in 14 PRs to about 10,800 in 17, 17% more. Most of the growth is the interface's own weight: its contract, its fake and the mapping between crew's types and Claude Code's.

Having crew record the results (Isaac's decision of the same day) adds about 350 lines to 6b and 7a, and item 10b, which deletes the six commands goal 002 gave workers for recording. So the goal writes about 11,150 lines and deletes 1,900, in 18 PRs.

Each item adds the moves it makes, with their rows in the moves' table test, so no type waits unused for a later PR. Each item's docs for what it adds go in its own PR, as CLAUDE.md asks; 9b sweeps what the cutover changes.

### Releases

| Release | Items | Migrations |
|---|---|---|
| R1 | 1 | none |
| any release meanwhile | whichever of 3a to 8 have merged, unused but for `crew doctor --with-agents`; 12, once merged | none |
| R2, the cutover | 9a, 9b, 10a, 10b, and any of 3a to 8 not yet released | M1 |
| any release after | 11, and 12 if it comes later | none |

No release comes between 9a and 10b, and R2 has one migration. Before R2 is tagged, its version bump's worker runs R2's `crew migrate` twice on a copy of `~/crew`, as project memory asks, and the second run must find nothing to do ([What M1 does](#the-upgrade)).

### The upgrade

R2 is the one upgrade that changes how a task in flight runs. Isaac plans it, and fixes anything that breaks badly with plain Claude Code.

**Before.**

1. Pick a quiet time. A task mid-way through its first run is the costly case (below), so stop dispatching a day or so before, and let first runs reach their hand-over. Tasks waiting on you, or on a round, carry over as they are.
2. `crew pause --all`. It waits up to `WRAP_UP_SECONDS` for each worker to end its turn, then stops those still in one. It leaves an idle session open: the task's driver closes that before its first call, and starts nothing beside one in the middle of a turn. Your own pause outlives `crew upgrade`, which lifts only the one it makes, so the crew stays paused until you've looked.
3. `crew upgrade`. It merges R2, installs it and runs `crew migrate`, which is M1.

**What M1 does to each task.** It puts each task in flight on a step, and each done spike whose report still waits on its reader, from its status, its records and `last_round_sent`. It writes all of a task's `stepped` records in one write, then drops the keys [Keys and other facts](#keys-and-other-facts) marks retired from its file. It drops them from the files of the tasks it gives no step too. Goal files keep theirs. A second run changes nothing. A run stopped partway is safe to run again: a task that has steps keeps them, and only loses its keys.

| Status before | `stepped` record M1 writes | What happens next |
|---|---|---|
| draft, ready, merged, abandoned | none | as before: the machine starts at dispatch |
| done, a spike `crew dismiss` has been run on | none | as before: it reads as done |
| done, a spike whose report still waits | `with-reader`, whose reader is the goal lead for a goal's spike, else the user | `crew dismiss` moves it to `Delivered`. `crew tick` may have removed its worktree and local branch already |
| pr-open | `with-user`, whose round is `last_round_sent` | the next round goes through the driver |
| addressing-feedback | `with-user`, whose round is the newest one its worker had been sent when the task was last handed over, or none | the rounds sent since were cut short by the pause, so the driver takes them all up again: `Answering`, `FixingCI`, `MergingBase` or `Reviewing`. Replies posted before the upgrade carry today's one tag, not the comment's, so a comment answered before it may get a second reply. A lead's note sent since the hand-over isn't sent again, and no record says whether there was one. So `crew migrate` names the task, and you send any note again. Its Log has the ones `crew followup` sent |
| working, no PR yet | `implementing` (`trying` for a spike) | its call starts fresh (below) and returns once the implementation is committed, so work already done isn't redone. The pre-PR steps after it run again even if the worker had done them: an exhale, and an observer ([Measurements](#measurements): the casual observer) |
| working, PR open, before the first hand-over | `handing-over` | crew's hand-over checks send it to the step it's missing (`GatheringEvidence` or `Reviewing`), or hand it over |
| working, after a hand-over | `with-user`, as for pr-open. If the task has been addressing-feedback since that hand-over, as for addressing-feedback | the worker was on a restack, which the driver goes on with, or on a lead's note. No record says which it was, so `crew migrate` names the task too |
| needs-input, before the first hand-over | `implementing` (`trying` for a spike), then `blocked` on its question. A task with its PR open goes to `implementing` too: `handing-over` makes no call to hear the answer | the answer resumes that step |
| needs-input, after a hand-over | `with-user`, as for the status it asked in, then the step that takes up its rounds, then `blocked` on its question. The step is the first of `answering`, `fixing-ci` and `merging-base` that has a round to take up. The answer to a merge that conflicts goes to `resolving`, since `merging-base` makes no call. With none of these, it's `answering` with no round | the answer resumes that step, and any other round is taken up after it |
| needs-input, every question answered | as in the two rows above, then the step the answer resumes | the step's first call is told the answers |
| needs-input, marked by the tick while the task was pr-open | `with-user`, as for pr-open. The question stays open | as for pr-open. The answer alone starts no call |

A task that waits on more than one question gets a `blocked` record for each. Its call starts once all of them have their answers, and is told them all.

No record says which rounds a followup sent. So for a task that has been addressing feedback since its last hand-over, M1 reads it from the order the records were written in (`sentBeforeHandOver`). When that can't show that a round was sent before the last hand-over, the round is taken up again.

A migrated task has no review budget: M1 reads nothing of the review pass a worker was in. A fix goes back to `GatheringEvidence` with no review after it. The next review comes when you ask for one, when the judge of a settled conflict says it needs one, or when the hand-over finds no review recorded at all.

A pass's summary takes only outcomes told in fields, and those of the reviews a worker ran before the upgrade are in words. So the driver's first pass on a task starts at the first review the driver runs, and `HandingOver` posts no summary for the reviews before it. The PR may have an earlier summary, which the worker posted, or none, so the driver looks for one: only a summary that follows another opens with "since the last summary". A worker that the pause stopped between its last review and its summary never posts that one: `crew show` still lists its findings and outcomes.

M1 writes no `called` or `call_ended` for a task's old `--bg` session, so the task's next call starts a fresh one, with the picking-up prompt, from its task file and its branch. For a session that wasn't cold, that costs one fresh pick-up, which [Measurements](#measurements) prices under fresh sessions after a restack. Resuming it instead would charge the call the spend Claude Code restores with it (L3), and would keep its old system prompt, the whole of today's `implementer.md`.

A restack session cut short by the pause needs nothing: its own `restack` record says how far it got, and the driver goes on from it. M1 leaves that record alone. Goal leads keep `--bg` and carry on as they are.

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
| Principle 10, small and quiet: "One process stays up while the crew is idle, and it's Claude Code's" | ARCHITECTURE.md | idle, no process of the workers' runs (goal leads keep `--bg`, and Claude Code's daemon with it); while a task has a move to make, its `crew drive` process runs. A task you stopped runs nothing. Plain crew commands still coordinate; agents still don't supervise agents. Isaac accepted relaxing it ([decided](#whats-decided-and-whats-a-sketch)) |
| Principle 3, work has identity, sessions are disposable | ARCHITECTURE.md | kept, and stronger: every step can start fresh from the records and the branch. Its "A task file records how to reach its worker (`worker_session`, `worker_job`, `worker_name`)" changes: the `called` records do |
| Principle 1: "the PRs workers open", what "a worker edits" | ARCHITECTURE.md | crew opens the PR and writes its body; the worker still edits only the task's branch |
| Principle 1's footprints | ARCHITECTURE.md | one more: one comment for each conflict settled after an automated review read the branch, saying what conflicted, how it was settled, and whether it needs another review, and why |
| Principle 2: "Task files hold … the worker's identifiers" | ARCHITECTURE.md | records hold them; the keys are retired (M1) |
| Principle 5: "`MAX_WORKERS` limits concurrent sessions" | ARCHITECTURE.md | it limits tasks with a call running |
| Principle 6: what workers may do on GitHub | ARCHITECTURE.md | the shorter list in the CLAUDE.md row below |
| Principle 1's footprints: "task branches pushed under `BRANCH_PREFIX`, after every commit"; Worker first run: it "pushes after each one, so its work is never only on one machine"; Hosting and failover: "workers push their branch after every commit" | ARCHITECTURE.md | crew pushes a task's branch whenever origin lacks some of it (a spike's never), and the worker may push as it goes. While origin is out of reach, committed work stays on this machine until origin takes pushes, and a lost machine's tasks with work origin lacks wait for a person to pick the step each goes back to ([When origin is out of reach](#when-origin-is-out-of-reach)) |
| Hosting and failover: a task's worktree is made again "from its pushed branch, or from its base if it never pushed", and handing over on purpose "is refused while a task has unpushed commits" | ARCHITECTURE.md | kept, and host down counts the evidence clone's unpushed commits too; a task taken over that held work origin never got waits in `LostWork` for a person to pick where it goes back to |
| Stacked tasks and Stacks: a fresh session once "git has refused the push for 10 ticks" | ARCHITECTURE.md, CLAUDE.md | goes: a refused push is a wait on origin, and past the bound the lead hears of it |
| Sessions, `crew tick`, Pausing, Worker first run, Review feedback, Stacked tasks | ARCHITECTURE.md, How it's built and Main flows | rewritten for the driver and the steps |
| "`crew tick` only runs other `crew` commands" | CLAUDE.md | kept: tick starts `crew drive`, the one command it doesn't wait for |
| "`syscall.Exec` (`crew attach`, `crew lead`)" | CLAUDE.md | `crew lead` keeps `syscall.Exec`. `crew attach` becomes crew's own live view, tested in Go on its model like `crew status`'s; it runs no `claude` |
| Stacks: "`crew restack` only starts a fresh worker on Sonnet…", "The worker pushes, retargets its PR and sets `base` last", "The restack note and … `implementer.md` must say the same" | CLAUDE.md | crew rebases, pushes, retargets and sets `base`; a conflict is a fresh Sonnet call; the restack note goes, and its `tests/guard.sh` check with it |
| "What workers may do on GitHub is spelled out in `implementer.md`" | CLAUDE.md, `config/worker-settings.json` | the list shrinks: crew opens the PR, edits its body, marks it ready, posts summaries and replies, and reruns CI. The worker keeps push (as it goes, unchecked: crew's push is the one that counts), force-push with lease (for its own rebase in `Resolving`), `gh pr view`/`diff`/`checks`, `gh run view`, `crew react` and `crew evidence` |
| `Status` values | LEDGER.md | the same values; for a task in the machine they're worked out from `stepped` records, and LEDGER.md says which step gives which |
| front-matter keys | LEDGER.md, `templates/task.md` | retired: those [Keys and other facts](#keys-and-other-facts) marks so. None added |
| The pause | ARCHITECTURE.md, Pausing | the pause stops calls, not sessions, through each driver's socket; `interrupted` goes |
| "`crew followup` says the worker is busy", and the lead's `SendMessage` advice | SETUP.md, `lead.md` | goes: a note never goes around crew, and followup takes one whatever the call is doing |
| Assumptions about outside tools: agent view, `claude agents --json` and `claude attach` for workers | ARCHITECTURE.md | dropped for workers (goal leads keep them). Added: `-p`'s stream-json input and output, the interrupt control request, and the behaviour L12 to L17 check, each with the contract check that watches it; under "systemd and launchd", that `systemd-run --user --scope` puts a command and all it starts in a cgroup that `systemctl --user kill` ends, and that a Mac's `ps -E` shows a process's environment as it started |
| "Don't add other Go modules", and "one Go binary on the standard library" | CLAUDE.md, Conventions; ARCHITECTURE.md, principle 10 and How it's built | one more module, [invopop/jsonschema](https://github.com/invopop/jsonschema) v0.14.0, for the steps' schemas ([decided](#whats-decided-and-whats-a-sketch)). It brings four indirect ones: `bahlo/generic-list-go`, `buger/jsonparser`, `pb33f/ordered-map/v2`, and `go.yaml.in/yaml/v4` at `v4.0.0-rc.2`, a release candidate. Only `worker.Schema` imports it |
| "One Go package" | ARCHITECTURE.md, How it's built | `main` and five packages beside it: `agent`, `agent/claude`, `agent/agenttest`, `proc` and `worker` ([The agent connection](#the-agent-connection)). Commands stay in `main`, a file each |
| "Code that runs a system's own tools goes in a `_linux.go` file with a `_darwin.go` beside it" | CLAUDE.md, Conventions | kept: `proc.Group`'s methods are defined in `group_linux.go` and `group_darwin.go`, as services' are, so callers never branch on the system. Its tests on real processes skip where the user's systemd is missing, which may be CI's runner |
| MAX_WORKERS is a soft limit | project memory | kept: counted from running calls, at dispatch only |

### Other hooks

| Hook | Stays? | Why |
|---|---|---|
| `crew-guard` (PreToolUse on Edit/Write) | stays | it keeps edits in the worktree; it's safety, not a step |
| `crew commit --hook` (PostToolUse) | stays | it commits ledger edits an agent makes (evidence, outcomes, proposals) so they reach the private remote; it observes no step |
| `crew memory --hook` (SessionStart) | stays | it loads project memory into a session: context, not a step. It fires in `-p` (Assumptions, hooks) |
| the pause hook (PostToolUse) | goes | the driver's wrap-up message at a pause replaces it ([Sessions today](#sessions-today-and-what-each-becomes)), which saves the work a hard stop would lose |
| `crew lead --hook` | out of scope | the lead's |

### Claude Code behaviour it relies on

| Behaviour | Checked |
|---|---|
| `claude -p` prints the final message on stdout; `--agent` works with it | not checked: crew's one `claude -p --agent` run, the gardener's, sends stdout only to a log |
| `--permission-mode auto` works for `claude -p` | checked: Assumptions, "launch options and settings" |
| SessionStart hooks fire in `claude -p` | checked: Assumptions, "hooks" |
| a `-p` reply is written to the transcript with `entrypoint` `sdk-cli`; subagents' transcripts sit under `subagents/` with their `toolUseId` | checked: Assumptions, "transcripts" |
| a resume within an hour reads the cache | checked by 077 (146 resumes within an hour, 145 read the cache); what it costs is under [Measurements](#measurements) |
| a session keeps its system prompt across resumes | checked: Assumptions, "background sessions" (for `--bg`; L3 for `-p`) |
| a background worker acts on a refusal rather than retrying blindly | checked by 078 (about 100 refusals in worker transcripts: none retried as it was, none ended the turn) |
| a process a tick started outlives the tick | checked: Assumptions, "systemd and launchd" |
| L1: a `result` line gives `structured_output`, `session_id`, `is_error`, `subtype`, `num_turns`, `usage` and `total_cost_usd`; is `usage` the last request's or the run's total? | holds. It also gives `modelUsage`, `result_index` and `terminal_reason`. `usage` is the last turn's main thread; `modelUsage` and `total_cost_usd` run over the whole session, resumes included |
| L2: `--json-schema` holds the final result to the schema; what comes back when the agent can't meet it? | holds in part. A `$schema` of draft 2020-12 or 2019-09 is refused before the call starts; none, or draft-07, works. A schema the agent can't meet gives `subtype: success`, `is_error: false` and `structured_output: null` |
| L3: `claude -p --resume <id>` continues that session in place (no fork), keeps its agent and system prompt, and works on a session started with `--bg` | holds, `--bg` included, once its job is stopped: while it runs, the resume is refused, not forked. The agent is kept even without `--agent`. `--settings` isn't kept, so every call passes them. The resume reported a `total_cost_usd` of $0.0146, $0.0043 of it saved under `--bg` |
| L4: `--session-id <uuid>` starts a fresh session with that ID | holds. An ID already in use is refused before any model call: `Session ID … is already in use` |
| L5: a `-p` call exits only once its subagents and background commands are done | holds: a real call stayed up 41 s past its closed stdin and took a turn as each task finished. The docs ([headless.md, "Background tasks at exit"](https://code.claude.com/docs/en/headless#background-tasks-at-exit)) say: once the turn ends and stdin closes, `-p` waits for background commands the main conversation started until each exits or hits its time limit, for background subagents and workflows until each finishes or a 10-minute idle cap passes (`CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS`), and for Monitor watches; background work that starts another turn ends with that turn's result. Two gaps the docs name: a subagent's command that went to the background at its timeout can let `-p` exit first, and `-p` doesn't wait for MCP servers' background work |
| L6: whether `claude agents` lists `-p` sessions | not needed: `crew attach` takes agent view's place for workers, and agent view refuses `--bg` with `-p` |
| L7: PostToolUse hooks fire in `-p` (`crew commit --hook`) | holds (2.1.349): the hook's `additionalContext` reaches the turn |
| L8: skills (`/pr-review`, `/simplify`, `/security-review`) run in `-p`; do `-p`'s `usage` and `total_cost_usd` include subagents? | skills: a project's skill loads and runs (2.1.349). Usage: `usage` doesn't include subagents; `total_cost_usd` and `modelUsage` do |
| L9: SIGTERM to a `-p` run leaves its transcript resumable | checked by the docs ([headless.md, "Stop a run with SIGTERM"](https://code.claude.com/docs/en/headless#stop-a-run-with-sigterm)): it exits 143 with no result, ends the process tree of any Bash command running, runs SessionEnd hooks, and leaves the session resumable with the cut turn as it was. To end the turn first, send SIGINT or the interrupt request, which a stop does |
| L10: what a `-p` run returns at a usage limit | to check live |
| L11, on a Mac: a `claude -p` process keeps the worktree as its own working directory whatever its Bash tool `cd`s to, so the Mac's group finds it by its working directory | still unchecked: it needs a Mac. Linux predicts it holds: the process kept its directory after a Bash `cd /`. On Linux the cgroup holds it wherever it works |
| L12: `claude -p` with `--input-format stream-json`, `--output-format stream-json --verbose` and `--json-schema`, its prompt the first message on stdin, writes each event as a line and ends each turn with a `result` line holding `structured_output`, with no `initialize` control request before the prompt | holds. Some `result` lines are empty (0 turns, `structured_output: null`) |
| L13: a user message written to a running call's stdin is taken in once the tool calls running have finished, or starts a new turn if the turn had ended, and is echoed with `--replay-user-messages` | holds. A message sent with a `uuid` is taken in at its `command_lifecycle` `started`; its echo is printed about then |
| L14: the interrupt control request ends the turn with an `error_during_execution` result, and a later `claude -p --resume` of the session carries on from the interrupted turn | holds: the turn ended within 0.1 s and the running command with it, and a resume carried on knowing the turn was cut |
| L15: forwarded subagent text, `task_started`, `task_notification` and `background_tasks_changed` come in the CLI's stream-json output, not only the SDK's | holds. A subagent's closing words came in its `SubagentHandback` call in the spike, and as its own text in the recordings since (Claude Code 2.1.333); `task_started` fires for foreground commands too |
| L16, on a Mac: processes a call starts (Bash commands, background ones, MCP servers) inherit `CREW_CALL` in their environment, and stay in the call's process group unless they make their own | still unchecked: it needs a Mac. Linux predicts that the marker holds: every process carried it. Bash commands leave the process group: Claude Code starts each in a session and process group of its own ([Ending a call](#ending-a-call-and-everything-it-started)) |
| L17: what a `-p` run does when its stdin closes mid-turn | holds: it finishes the turn, waits for its background work, then exits |

The goal's item 2, a spike, ran the checks answered above on real Haiku calls on Linux (Claude Code 2.1.333, 2026-12-03): every result here is that run's, unless its row names another source. The one decided part changed since is M1, which doesn't resume the old `--bg` sessions ([The upgrade](#the-upgrade)). `crew doctor --with-agents` runs [the contract's checks](#the-contract-and-crew-doctor), and plain `crew doctor` reminds you to run them after a Claude Code upgrade, so an upgrade that breaks one is found there.

## Measurements

Read from this machine's worker transcripts (goal leads left out) and its ledger, 2026-11-02 to 2026-12-01 (30 days, nothing after), with read-only scripts. Tokens are weighted as `crew costs` and 077 weigh them: input 1, cache write 2, cache read 0.1, output 5.

| What | Today | Expected |
|---|---|---|
| fresh worker sessions | 486 for 343 tasks (1.42 a task): 344 dispatches, 98 "picking up", 44 restacks | 344 dispatches and 76 picking up (the 22 after a restack go); 7 restack sessions (only the conflicts) |
| fresh sessions after a restack | 22 (`followup (fresh: its last session only ran a restack)`) | none: a conflict call isn't the worker's session. About 9M weighted saved (22 × 405k, 077's median for a fresh pick-up) |
| restack sessions | 44: 7 hit a conflict, 37 clean. 5.20M weighted, median 98k; the clean ones 3.76M | 7 fresh Sonnet calls; 3.76M saved, 0.2% of worker spend |
| resumes of a worker session by crew | 485: 259 notes, 170 rounds, 50 nudges, 6 carry-ons | notes and rounds the same; the 50 nudges become re-calls after a refused return, which should be rarer: 078 found 4 real refusals in 108 hand-overs |
| calls in a first run | 1 session, resumed by crew only to nudge or carry on | 4 to 11 calls in the worker's session: implement, exhale, evidence and PR text always (4), then a fixing call only for a judging step that found something (the observer, the security review, a review's findings, each a call), two calls for each failed check (`FixingEvidence`, then the evidence again), and the evidence again when a fix moved the head. A high-risk task with a failed check and two reviews with findings reaches 11. Plus side calls (the observer, the security review, each review's reviewers), which add no boundary to the worker's session |
| cost of a same-session call's boundary | first request after a warm resume: median 18.2k weighted, p75 23.6k, context median 136k (386 resumes within an hour; 93 later, cold) | 3 to 10 boundaries in a first run, one before each call after the first: 55k to 182k at the median (3 to 10 × 18.2k), about 2% to 5% of the median task (3.48M weighted, p75 5.98M). Against the plan before these decisions (5 to 7 boundaries, 91k to 127k): a judging step that finds nothing saves its fixing boundary (the observer, the security review, a clean review: -18k each); a security finding or an observer finding nets 0, since the call that fixes it was a session call already; **a failed check adds two boundaries (+36k)**, `FixingEvidence` and the evidence again, where the old design fixed inside the evidence call. So a task with one failed check and no savings passes the 30k Isaac accepted, and each further failed check adds 36k. The rate of failed checks is not measured. Reviewing as side calls avoids the boundary the lead's "nearer 40k" assumed for each review |
| requests that run a deterministic command crew would run itself | 885 requests in 278 tasks, 16.02M weighted, 58k a task: `crew hand-over` 326, `gh pr ready` 143, `crew config` 130, `crew check-base` 129, `crew review-summary` 71, `crew ci-summary` 30, `git diff --shortstat` 25, `crew react` 24, `gh run watch` 7 | up to 58k a task saved. It's an upper bound: some of those requests did other work too |
| recording evidence and reviews | today workers write them into the task file: 25 requests that wrote an evidence entry (25 tasks, 0.79M weighted) and 28 that wrote a finding's Outcome line (20 tasks, 0.91M), 32k each on average. Goal 002 moves them to commands. Over the whole ledger, a median task has 5 criteria (243 tasks), and 2.2 reviews of 2.9 findings each (607 reviews), so about 25 commands, or at least 6 batched by step | none: crew records them from the returns. 0.2M to 0.8M a task saved against goal 002's commands; an estimate, since workers don't run them yet |
| work lost when a call stops partway | 6 worker turns cut short by a pause, in 343 tasks; no usage-limit hit in 346. An automated review's reviewers cost a median 287k weighted, p75 416k (411 reviews' recorded costs, over the whole ledger) | crew records a review before any fix, so a fixing call that dies loses no finding; only a review cut short itself runs again, about 6k a review at 2% of reviews ([Results that crew records](#results-that-crew-records)) |
| the model running steps | main-thread worker requests: 62,713 on Opus, 9,981 on Sonnet (86% Opus) | crew's own steps leave the model entirely; the observer stays on Sonnet; restack conflicts stay on Sonnet |
| the casual observer | 293 runs, all Sonnet, median 58k weighted, first-request context median 13k | the same agent and model, as a fresh `-p` session. Its start may cost more than a subagent's (a session's own system prompt and tools); to measure in item 7a |
| worker turns ending with background work still running | 1,877 of 3,672 (51%) | none should: a call returns when its work is done (L5). The 8-minute stall rule and its nudges go |
| `crew doctor`'s live checks | (none today) | 28 checks, 23 for the contract and 5 of Claude Code's own, run at once, and only with `--with-agents`; each makes one or two short calls on Haiku, sending about 20k tokens of system prompt and tools, but A21's, which asks for a model Claude Code doesn't have and is refused before it spends anything. The 20 checks recorded in `agent/claude`'s testdata cost about 6.4 cents together (the last `total_cost_usd` of each recording, list prices), so a run costs about 8 cents. The spike measured a trivial call held to a schema on 2026-12-03: one took 3.1 s and $0.0014 with the prompt cached; ten at once took 5 s and $0.0041; with nothing cached, $0.003 to $0.004 a call. The checks that wait on a running command take as long as it runs, so a run is expected to take 20 to 30 s, and is held to 90 s |
| total worker spend in the window | 1,599M weighted: dispatched sessions 1,435M (90%), picking up 158M (10%), restacks 5.2M (0.3%) | |

So, from the rows above, the design's call boundaries cost about what it saves in deterministic work, fresh sessions after restacks (26k a task) and clean restacks (11k a task). Against today the net is close to even, within a few percent of a task's cost either way. Against goal 002 as it stands, where workers record evidence and reviews with commands, it also saves what those commands would cost: 5% to 23% of the median task. What it buys is that crew knows where every task is, and checks each step's result before it moves on.

## Open choices

Isaac settled eight on 2026-12-02; [What's decided](#whats-decided-and-whats-a-sketch) holds them among his decisions of that day. One is left: **rounds of mixed kinds.** The design takes one kind of round at a time, each ending in a hand-over, so a task with a conflict and comments goes to `WithUser` and straight out again. 078's brief counted 1 round in 127 that mixed kinds, so I'd keep it simple.
