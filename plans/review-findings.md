# Plan: the 2026-11-27 code review's twelve findings, and one addition

On 2026-11-27 five independent reviewers read crew, each through one lens: state and concurrency, outside tools and failure, security and trust, structure and tests, and system design. They found twelve problems worth acting on. This file says what each one is, where it shows in the code, what it costs and which rule crew should hold instead. It also gives the order the work is done in, and how far it has got.

One item doesn't come from the reviewers or their reports: the user took up a suggestion from Codex on 2026-11-27, that the implementer's profile loads its procedures before it knows it needs them. It is [the addition](#addition-the-implementer-loads-every-procedure-at-start) after the twelve findings, and item 20. Codex's second suggestion, about `ARCHITECTURE.md`, is not an addition: it sharpens finding 12 and item 19.

The reviewers read commit `aa8782a`. Everything below was checked against `main` at `f5b790d`, after the typed task records (#119) merged; the addition and the "Measured" paragraph of finding 12 were measured at `f7ab9b4`. Where `main` has moved since, the entry says so. Counts are given only where they were measured on `main`; a figure the review gave and nobody has re-measured is marked "not measured".

Read this file, then `CLAUDE.md` and `ARCHITECTURE.md`, before taking an item. Keep [Progress](#progress) true: see [Keeping the list true](#keeping-the-list-true).

## Progress

The twelve findings, described in full [below](#the-findings), and one addition, item 20: 1 a failed lookup reads as "nothing there"; 2 ledger writes aren't safe; 3 nothing times out; 4 crew has no notion of who is calling; 5 the host lease; 6 the status machine isn't written down; 7 the tick infers what its steps did; 8 no seam for claude, gh, wt and codex; 9 prompts have no behavioural test; 10 model sessions do deterministic work; 11 proposals have no triage; 12 `ARCHITECTURE.md` has drifted; the addition is that the implementer loads every procedure at start. Below, "the Contract" is the IMP-style list of numbered obligations for each component, each tied to the tests that prove it; "the seam" is the `tools` value that stands in for `claude`, `gh`, `wt` and `codex` in a Go test, which item 11 chose and item 22 builds (`git` stays real, on temp repos).

This section gives the order of all of crew's planned work that is left: the records migration (goal 002, which moves crew's text-read facts onto the record store in `records.go`, begun in #119), the review items, and the worker state machine goal. The records migration's own pieces are ordered in its goal, not here. The user approved the order on 2026-12-02.

The worker state machine goal comes from [its own plan](worker-state-machine.md), and this plan takes it in as a group. Its items and their own order are listed only in [its migration plan](worker-state-machine.md#migration-plan). Here **SM** and a number names one of them, and **the cutover** is the one release, [SM 9a, 9b, 10a and 10b](worker-state-machine.md#migration-plan), that moves workers onto the machine.

The work is in three phases, and two intakes that can happen at any time. Within a phase, rows are in the order they are done, unless the phase says a row runs beside the others. Items keep their numbers, so the numbers don't give the order; an item added later takes the next number. A state is `to do`, `done`, or, for a spike, `answered`. Items marked **(needs intake)** have an objective that is itself a design question, so the user takes each through a high-effort intake session before any work on it starts: 12 (the multi-machine crew) and 15 (roles and authority). Items 2, 11 and 12 and [SM 2](worker-state-machine.md#migration-plan) are spikes: they open no PR, so see [Keeping the list true](#keeping-the-list-true). The "Settles" column names the findings an item answers; items 1 to 4 and 21 settle none, because they build what the rest relies on, item 20 settles the addition, not a finding, and the SM rows settle none by themselves.

### Phase A: now, beside the records migration

This phase waits on nothing. The records migration finishes beside it, with its last three releases, v0.34.0 to v0.36.0. Items 8, 23, 6 and 10 are done one at a time, in that order.

| # | Item | Settles (finding) | Waits on (item) | State |
|---|------|---------|----------|-------|
| 23 | The rest of the Go tests are off shell stubs: no Go test writes a `#!/bin/sh` stub or reads `tests/stubs`, `go test ./...` passes with only `git` on PATH, and the Claude config directory moves onto the seam so tests can run with `t.Parallel`. Its first half is done: no Go test writes a stub, and `go test` passes with no `claude`, `gh`, `wt`, `codex`, `bash` or `jq` on PATH. Running in parallel is left | 8 (first half) | 22 | to do |
| 6 | A failed lookup is never read as "nothing there". Its listing half is done: no command reads a failed `claude agents` as nothing running, `crew tick` holds back the steps that go by it and says so, and `crew status` shows the goal leads as unknown. The launch half is left | 1 | nothing | to do |

### Phase B: once the records migration has finished

This phase waits on the records migration's last release, v0.36.0. Item 20 is no step of its own: it is done when the cutover is.

| # | Item | Settles (finding) | Waits on (item) | State |
|---|------|---------|----------|-------|
| 5 | A clean restack or retarget starts no model session. [The state machine does all of it](worker-state-machine.md#167-and-the-review-plan), as [SM 1](worker-state-machine.md#migration-plan). crew retargets a PR with nothing to rebase itself, and rebases and pushes a clean restack itself; a session starts only for a conflict, a merge commit's change the rebase would drop, uncommitted changes, a worktree off its branch or branches that disagree | 10 | the migration, 22 | done (#215, #218, #225, #226) |
| [SM 3a to 8](worker-state-machine.md#migration-plan) | The machine, built but not yet in use | none | the migration, [SM 2](worker-state-machine.md#migration-plan); for [SM 5](worker-state-machine.md#migration-plan), also 7 | to do |
| [SM 9a, 9b, 10a and 10b](worker-state-machine.md#migration-plan) | The cutover | none | [SM 3a to 8](worker-state-machine.md#migration-plan) | to do |
| 20 | The implementer's profile holds what applies to every task, and loads each procedure when its phase begins. [The state machine does all of it](worker-state-machine.md#167-and-the-review-plan), at [SM 7a and 9a](worker-state-machine.md#migration-plan) | the addition (from Codex, not a finding) | [SM 7a and 9a](worker-state-machine.md#migration-plan) | to do |

### Phase C: after the cutover

This phase waits on the cutover.

| # | Item | Settles (finding) | Waits on (item) | State |
|---|------|---------|----------|-------|
| 16 | The tick calls its steps directly and hears from each what it did. [The state machine replaces it for workers](worker-state-machine.md#167-and-the-review-plan), at the cutover. Left: the tick's other steps (sync, feedback, cleanup, goal dispatch) | 7 | the cutover, 22 | to do |
| 17 | Every shell suite (`crew-e2e.sh`, `guard.sh`, `host.sh`, `lint.sh` and `contract.sh`) is cut down to what genuinely can't be tested with Go, each check saying why Go can't show it. Needing crew as a process isn't by itself a reason: a Go test can start one. A redundant check is deleted, not moved. Any other check that Go can test moves to Go, at the narrowest layer that covers it. What remains is split into cases that run alone, each tied to the obligation it proves | 8 (second half) | the cutover, 4, 22, 23, 16 (for the tick's cases) | to do |
| 18 | Prompt rules that matter have a behavioural check. The two judges' are done. Each rule of the evidence judge's prompt has a case, decided by the model crew asks (`evidence_judge_rules_test.go`), though not each clause of a rule has one (which don't: the comment on `judgeCases`). Sonnet decides eight of the ten the same way with the rule taken out of the prompt, so their cases don't show the rule at work and can't tell when it's lost (how that was tried: the comment on `judgeCases`): a named test changed, a read file changed, a read file that plainly can't matter, something new the criterion covers, a quoted output made wrong, a user's check made wrong, can't tell, and nothing touched. Each rule the resolution judge decides by has a case too (`resolution_judge_rules_test.go`), but for a resolution that's cut off, and every case fails when the judge read anything but the resolution. Its first recordings got two of the seven wrong: the judge called an empty resolution one that needs no review, and read files it's told not to. Step 2 of the prompt now rules out both. With its own rule cut from the prompt, each of five of the seven cases still gets the same verdict, so those can't tell when their rule is lost (which: the comment on `resolutionCases`). Left: the working steps' prompts, if the user wants them now the judges' checks have shown what they cost and catch. `guard.sh`'s checks of prompt sentences are item 17's | 9 | the cutover, 4 | to do |
| [SM 11](worker-state-machine.md#migration-plan) | Costs per step | none | the cutover | to do |
| 13 | A task's transition is one write that either lands whole or not at all, and a session is on record before it starts. [The state machine takes in](worker-state-machine.md#167-and-the-review-plan) a move's records and a session on record before it starts, at the cutover. Left: every other command's writes | 2 | the cutover | to do |
| 14 | The legal status transitions are stated in one place and every command goes through it. [The state machine replaces it for the tasks it holds](worker-state-machine.md#167-and-the-review-plan), at the cutover. Left: the lead's statuses (draft, ready, abandoned) | 6 | the cutover | to do |

### At any time: two intakes

These wait on nothing. The build work each calls for is added to this list.

| # | Item | Settles (finding) | Waits on (item) | State |
|---|------|---------|----------|-------|
| 12 | A multi-machine crew, where some tasks or steps run on one machine and some on another. It replaces the host lease **(needs intake)** | 5 | nothing | to do |
| 15 | crew knows which role is calling, and a role can't clear its own gates **(needs intake)** | 4 (authority half) | nothing | to do |

### Done

| # | Item | Settles (finding) | Waits on (item) | State |
|---|------|---------|----------|-------|
| 1 | This document | none | nothing | done (#125) |
| 2 | The Contract convention, settled by drafting the guard's Contract (a spike) | none | nothing | answered ([below](#the-contract-convention-item-2s-answer)) |
| 3 | CI runs the suites on every PR | none | nothing | done (#124) |
| 4 | CI fails a PR that breaks the Contract, and lands the guard's Contract | none | 2, 3, 21 | done (#138) |
| 7 | Every call to an outside tool has a time limit, no lock is held across the network, and a tick that didn't run shows in `crew status`. No crew command holds the ledger lock across a `gh` call, a git call that reaches a remote, a wait for a session or process to stop, or a worktree's hooks (#238, #240, #246). `crew upgrade`, `crew host`, `crew pause` and `crew project add` keep their holds on purpose, and so do `launchSession`'s session stops, which [SM 5](worker-state-machine.md#migration-plan)'s driver replaces. git's calls have their limits (#249), and so do claude's, gh's, wt's and codex's (#257) and the tick itself (#258). `crew status` says when the tick the service runs is failing or stopped, from what systemd or launchd says of it (#265) | 3 | the migration | done (#238, #240, #246, #249, #257, #258, #265) |
| 8 | The guard and the allow rules close the gaps the security review names: `project.env`, `worker-settings.json`, force-push to any ref, `crew evidence` taking any file | 4 (configuration half) | nothing | done (#194) |
| 9 | `crew serve` and the phone lead are removed | 5 (in part) | nothing | done (#131) |
| 10 | Proposals get triage: each week the gardener closes the open proposals that are done or superseded, names the pairs that repeat each other for the lead, and groups the open nits of one area and kind into cleanup proposals, and promoting a cleanup takes up its nits | 11 | nothing | done (#202, #204) |
| 11 | A seam for claude, gh, wt and codex, so a command's behaviour can be tested in Go | 8 (first half) | nothing | answered ([below](#the-tool-seam-item-11s-answer)) |
| 21 | `crew contract` checks that a repo keeps its Contract, for any project | none | nothing | done (#134) |
| 22 | The tools seam and the Go fakes: every `claude`, `gh`, `wt` and `codex` command goes through a `tools` value, so the followup and new sync tests need nothing on PATH but `git` (see [item 11's answer](#the-tool-seam-item-11s-answer)) | 8 (first half) | nothing | done (#146) |
| [SM 2](worker-state-machine.md#migration-plan) | Spike: `claude -p` for worker calls | none | nothing | answered ([below](#what-claude--p-does-sm-2s-answer)) |
| [SM 12](worker-state-machine.md#migration-plan) | The other calls | none | [SM 3c](worker-state-machine.md#migration-plan) | done (#309) |
| 19 | `ARCHITECTURE.md` keeps what code can't say and drops the narration | 12 | the cutover, 4 | done (#429): it went further, and only what crew is and its principles are left |

### Why this order

- **8, 23, 6 and 10 run beside the records migration** because each is small or edits few of the files the migration edits: the guard and the allow rules, tests and the config directory's lookup, how a failed lookup is read, and proposals.
- **The state machine's spike ([SM 2](worker-state-machine.md#migration-plan)) ran early** because it changes no code, and it checked the Claude Code behaviour the design rests on before anything is built on it.
- **The state machine goal, item 5 included, waits for the records migration:** its plan puts the goal after it, because the steps' checks read the records the migration writes.
- **Item 5 is [SM 1](worker-state-machine.md#migration-plan), at the head of Phase B,** and no longer waits on item 13: crew can rebase, push and retarget with no agent call, so it needs none of the rest of the machine, and it saves money as soon as it ships. crew runs no checks after a clean rebase; CI on the PR runs them. The draft task `167-crew-does-clean-restacks` holds the brief.
- **Item 7 now runs beside the machine's building, not beside the records migration, and comes before the driver ([SM 5](worker-state-machine.md#migration-plan)),** so the driver is built on its rules: every outside call has a time limit, and no lock is held across the network.
- **[SM 3a to 8](worker-state-machine.md#migration-plan) go back to back** because until the cutover their code on `main` runs only in tests.
- **Item 20 is taken in by [SM 7a and 9a](worker-state-machine.md#migration-plan):** each call's prompt carries its step's procedure, and the implementer's profile keeps what applies to every step.
- **Items 13, 14 and 16 are each split.** The machine takes in or replaces their worker half, which is built in [SM 4 and 5](worker-state-machine.md#migration-plan) and settled at the cutover. What's left of each waits until after it, so it is done once, on the code the cutover leaves.
- **What's left of item 16 comes first in Phase C, then item 17.** The cutover deletes much of the old worker path the e2e checks cover, so cutting the suite down earlier would port tests for code about to go. Item 17 still waits on item 16, so it can move every tick case in one pass, to Go tests of a tick that calls its steps in-process.
- **Items 19 and 18 come after the cutover:** 19 so that it trims `ARCHITECTURE.md` after [SM 9b](worker-state-machine.md#migration-plan) has rewritten it, and 18 so that its checks run on the new step prompts. Both rest on the Contract (item 4, done).
- **[SM 11](worker-state-machine.md#migration-plan) comes after the cutover** because it groups costs from records that only the machine's calls write.
- **The intakes for items 12 and 15 can happen at any time,** because an intake changes no code. The state machine covers much of item 15 for workers, so item 15 may shrink.

### The Contract convention (item 2's answer)

Item 2 was a spike: it drafted the guard's Contract to find a convention. Its answer is exhale's convention, which IMP's tools read too:

- **The Contract of a component** is the file `contract/<component>/README.md`. An obligation is a list line, `- **G7** <a plain sentence about behaviour>`, and is named `guard/G7`, the component and the number.
- **A test says which obligation it proves** with a whole-line comment naming exactly one obligation: `// Contract: guard/G7` in Go, `# Contract: guard/G7` in a shell test.
- **The check counts tags.** An obligation counts as covered when a test is tagged with it, so it can say an obligation has no test, but not that a tagged test proves it. Item 21's `crew contract`, which checks that a repo keeps its Contract, is that check, and item 4 runs it in CI.
- **It does not build on flinch's layout.** flinch, one of IMP's tools, wants black-box tests in `contract/<component>/`, and crew's guard is `package main`, so its tests can't live there. Tags let the tests stay beside the code they test.
- **Two uses of the word.** "The Contract", with a capital C and the `contract/` directory, is IMP's: obligations about behaviour. The lowercase word in `ARCHITECTURE.md` meant a dependency between two files, one that has to change when the other does. Item 4 renamed that file's table of them to "Agreements between files", so only IMP's Contract keeps the word.

### The tool seam (item 11's answer)

Item 11 was a spike: it tried four seams on `crew followup` and `crew sync`, and ported 22 cases (the 12 followup tests, and 10 checks from `tests/crew-e2e.sh`) to the baseline, P1 and P2, and 13 of them to P3. Its answer is a `tools` value on `Crew` and `Project` that runs every `claude`, `gh`, `wt` and `codex` command line. A test swaps it for Go fakes that answer those command lines the way the real tools do. Fake `claude` writes claude's transcript files to a directory for each test, so crew's own parsing of the tools' output and its reads of claude's files stay under test. `git` stays real, on temp repos and a bare origin. Items 22 and 23 build it.

The four options: the baseline puts the test binary on PATH as the fake tools, with no production change; P1 is the `tools` value; P2 is interfaces named for what crew asks (`GitHub`, `Sessions`, `Worktrunk`); P3 has no tool seam, and has each command read its facts first, decide as a plain function, and return what it did as a value for the caller to apply. How each measured, in wall clock for the compiled test binary:

| | Baseline | P1, the `tools` value | P2, domain interfaces | P3, reads first |
|---|---|---|---|---|
| Ported cases that can be written | 22 | 22 | 22 | 13 |
| Each alone, and shuffled five times | pass | pass | pass | pass |
| With only `git` on PATH | pass | pass | pass | pass |
| The 22 cases | 1255 ms | 982 ms | 992 ms | 551 ms (the 13) |
| Production diff | none | +73/−24 | +163/−54 | +214/−117 |

Today's tests fail with only `git` on PATH, because the followup harness needs bash. Its 12 tests take 1303 to 1370 ms; P1's 16 followup tests took 761 ms (the 12, and 4 of the e2e checks that are about followup).

- **P1, the `tools` value, is the one chosen.** It is the smallest production change, about 22% faster than the baseline, and it keeps every line of crew's own parsing of claude's and gh's output under test, because the fakes answer the real command lines. Setup is a field (`f.tools.claude.FailResume = true`). Most of its diff is turning package functions that run `gh` (`readPR`, `prOfBranch`, `ghQuiet`) into methods, and it has to reach `Project` too, since `worktreeCreate` and `worktreeRemove` run `wt`.
- **The baseline wasn't chosen.** It needs no production change and is the only one that would cover crew running as a process. But its fakes keep their state in JSON files, so setup and assertions go through callbacks, and it sets PATH, HOME and `CLAUDE_CONFIG_DIR` with `t.Setenv`, which rules out `t.Parallel`. Item 16 removes most of crew running itself.
- **P2 wasn't chosen.** Interfaces named for what crew asks (`GitHub`, `Sessions`, `Worktrunk`) read well at the call site, but cost twice P1's diff. They also move the parsing of `claude agents --json` and `gh pr view --json` into the real implementations, out of the command tests' reach, so those would need tests of their own with a command-line fake. `Worktrunk` ends up as "run this command line", which is P1.
- **P3 isn't a seam.** Reads first and effects as values gives the fastest tests, but 9 of the 22 cases test what launching did (the fallback to a fresh session, a session that never reports, `wt` refusing), and those need a fake `claude` or `wt`. It is a style to use where a command decides a lot, on top of P1; item 16 is where it applies, since a step that returns what it did is that item's objective. `prSync` (in the spike's prototype) is that value for sync.
- **No package split is needed.** All four worked inside `package main`. A split would touch most of its 66 files and 22,308 non-test lines, so it is a design of its own, well past `MAX_PR_LINES`. Its one gain here is that mutation testing could run on the packages it makes; it can be proposed on its own if that becomes the goal.
- **What the seam doesn't reach:** the `syscall.Exec` in `execClaude` (for `crew attach` and `crew lead`: a test can check the command line, nothing after); crew running itself, which item 16 removes; and `systemctl` and `launchctl`, which fit the runner but whose launchd side can't run on Linux, where `services_test.go` already checks that units and plists agree.

Two traps for items 22 and 23, and any seam. `readPRs` reads PRs concurrently (`merge_check.go`), so in-memory fakes need a lock. Settings come from `projects/<p>/project.env`, not a `crew.env`, so a harness helper that writes them has to write there.

The report's two build items are items 22 and 23. Item 22 is built in two stacked tasks: `193-tool-seam` (the seam, with followup and sync tested on it) and `194-tool-seam-everywhere` (every other call site); the PR of 194 marks it done. It is about 800 lines: around 300 in production (the rest of the `gh` sites in `cmd_feedback.go`, `cmd_ci.go`, `cmd_catchup.go` and `cmd_new.go`, the `-p` claude sessions, `codex`, and the `need` calls) and around 500 in tests (the fakes, and the followup and sync harness). The user added that the waits in the launch polls (`time.Sleep` in `sessions.go`) are faked in it, so a test of a session that never reports doesn't wait 30 seconds. Item 23 is about 500 lines: 6 test files besides followup's write sh stubs today (`cmd_codex_test`, `cmd_status_test`, `ledger_test`, `sessions_test`, `status_live_test`, `status_report_test`).

### What `claude -p` does (SM 2's answer)

SM 2 was a spike that ran the state machine's live checks on real Haiku calls (Linux, Claude Code 2.1.333, 2026-12-03). The design holds: its sketch changes, which SM 3a to 3c build, and M1 no longer resumes the old `--bg` sessions, so it calls for no new item. Of the checks it was to run, only the two that need a Mac, L11 and L16, are still open. [The state machine plan](worker-state-machine.md#claude-code-behaviour-it-relies-on) has each check's verdict.

### Keeping the list true

An item's state changes in the same PR that does the item's work, so this file on `main` never runs ahead of the code. A done or answered item's row moves to [Done](#done). A row that names several SM items is done when the last one is. A spike has no PR of its own, so its state is changed by the lead, in a small PR of its own, once the spike's report is in; that PR also adds the build items the report calls for. `CLAUDE.md` says the same under "When behaviour changes".

## The findings

Each entry says what is wrong, where in the code it shows, what it costs, the rule crew should hold that it doesn't, and the items that settle it. Paths are in `cmd/crew/` unless they say otherwise. Where an item changes a convention in `CLAUDE.md` or a design principle in `ARCHITECTURE.md`, the entry quotes it.

### 1. A failed lookup reads as "nothing there"

**What is wrong.** When `claude agents --json --all` fails, `agents()` returns an empty list, and code that starts or stops sessions takes the empty list to mean nothing is running. When `claude --bg` prints something other than a `backgrounded` line, the launch counts as "not started", which is the path that starts another session.

**Where.**

- `sessions.go`: `agents()` is `as, _ := c.listAgents(); return as`. `listAgents`, beside it, returns an error, and its comment says it is for "the callers that mustn't take a failure for nothing running". Only pause (and so upgrade), `stopJobs` and status use it.
- The callers that take the empty list as the answer: the tick's snapshot (`cmd_tick.go`, `as := c.agents()`), `followupRefusal`'s busy check and `startRestack` (`cmd_followup.go`), the same check in `cmd_feedback.go` and `cmd_goal.go`, the worker count in `dispatchChecks` (`cmd_dispatch.go`), `closeSession` and `removeSession` (`sessions.go`), and `waitForLaunch` (`sessions.go`).
- `launchSession` (`sessions.go`) discards `claude --bg`'s exit code and looks for a line that starts with `backgrounded`, taking its third field as the job. No such line returns `notStarted`. `relaunch` answers `notStarted` from a resume by starting a fresh session, and `crew dispatch` answers it by leaving the task `ready`, so the tick tries it again.
- `ARCHITECTURE.md` says "A failed `claude agents` is never read as nothing running" and names `listAgents`. That holds for the pause flow and `stopJobs`, not for the `agents()` callers below.

**What it costs.** A failed listing during a tick makes a worker that is mid-turn look idle. `crew followup` then resumes its session, which Claude Code answers by starting a copy beside it (`closeSession`'s own comment says so), or `crew cleanup` removes the worktree under a worker still running. A reworded `backgrounded` line would have every dispatch and followup start a session, report failure and start another. `runningWorkers` counts only recorded jobs, so `MAX_WORKERS` would not see them.

**The rule.** A lookup that fails is an error the caller sees, never an empty answer, and a launch that might have started a session is never retried as if it had not.

**Settled by** item 6.

### 2. Ledger writes aren't safe

**What is wrong.** One status transition is about ten separate rewrites of one task file, nearly all with their errors dropped, and a worker's session is started before anything records it.

**Where.**

- `cmd_dispatch.go`: `launchSession` runs first. Only afterwards come `l.record(t.Doc)`, `t.SetStatus(Working)`, `t.Touch()`, `t.Log(...)` and the commit. None of their errors is checked. `t.Set("worker_name", name)` before the launch isn't either.
- `launch.record` (`sessions.go`) makes up to five `Set` calls, each a full read and rewrite of the file, and drops every error. `cmd_followup.go` has the same shape after a launch: `record`, two `Set`s, `SetStatus`, `Touch` and `Log`.
- `commit` (`push.go`) "never fails the command": when it can't commit it warns and carries on, so the command still prints "dispatched".
- `SetStatus` (`ledger.go`) also clears `go_ahead` with its own `Set` and `Log` before setting the status.
- What has changed on `main`: the review also found each rewrite truncating the file in place, so a full disk could empty a task file. #119 fixed that. `Doc.writeLines` now calls `replaceFile` (`ledger.go`), which writes a temporary file and renames it over the original, so a write that fails leaves the old file. The failure left is between the writes, not within one.
- Not measured on `main`: the review counted 127 calls in statement position that ignore the error and 11 that check it. That count came from a regex on `aa8782a`.

**What it costs.** A kill, a crash or a failed write between the launch and the records leaves a worker running that the ledger doesn't know about. The task is still `ready`, so the next dispatch starts a second worker in the same worktree. `unrecordedSession` was built to make this state impossible, and covers only the case where `claude` printed a job ID that doesn't parse. A kill between two of the `Set`s leaves a half-applied transition, such as a new `worker_job` beside the old `worker_session`.

**The rule.** A task's transition is applied once, so it either lands whole or not at all, and a session is on record before it starts.

**Settled by** item 13. The records migration alone doesn't settle it: the problem is that there is no "apply these changes to the task once" operation, whatever the storage.

### 3. Nothing times out and nothing says the tick is dead

**What is wrong.** No `gh`, `git` or `claude` call has a time limit, `crew sync` holds the ledger lock across GitHub reads, and the unit that runs the tick has no start timeout.

**Where.**

- A search of the non-test Go code for `context.`, `WaitDelay` and `Timeout` finds one use: `WaitDelay` on the Codex call in `cmd_codex.go`. `gh()` (`cmd_feedback.go`) and `git()` (`home.go`) are bare `exec.Command` calls.
- `crew sync` no longer holds the lock across its `gh` calls and `git fetch`: `syncProject` (`cmd_sync.go`) asks GitHub and origin first and takes the lock only to record what they said. The ledger's push (`push.go`) holds only its own push lock.
- `flock` waiters give up after 30 seconds (`lock.go`: "ledger is locked by another crew command"). The tick takes `.crew-tick.lock` without waiting, so a second tick prints "another crew tick is running" and returns.
- `systemd/crew-tick.service` is `Type=oneshot` with no `TimeoutStartSec`. The launchd twin has no timeout either. Systemd doesn't start a oneshot unit that is still running, so a hung tick stops all later ones.
- `crew cleanup` no longer holds the lock across a session stop (which waits up to 10 seconds) or the worktree removal's hooks: while it waits it holds only the task's worktree lock (`cmd_cleanup.go`), and it takes the ledger lock to record what it did. Dispatch lets go of the lock for the same hooks.
- `crew hand-over`, `crew restack` and `crew nudge` no longer hold the lock while hand-over writes the PR body, restack retargets the PR or closes an idle worker's process, or nudge makes a worktree that's kept at another path (`cmd_new.go`, `cmd_followup.go`, `clean_restack.go`). Each takes the lock again to check the task before it records anything.

**What it costs.** When a `gh pr view` or `git fetch` inside sync blocks on a dead connection, the lock stays held, so every worker's `crew log`, `crew set` and `crew hand-over` fails after 30 seconds. The tick never ends, so nothing is routed, dispatched or pushed. Nothing says so: `crew status` shows the last sync, and no news line is written for a step that failed. Even without a hang, a sync over enough PRs holds the lock past 30 seconds. How long a real sync takes on this ledger has not been measured.

**The rule.** Every call to an outside tool has a time limit, no lock is held across a network call, and a tick that didn't run shows in `crew status`.

**Settled by** item 7.

### 4. crew has no notion of who is calling

**What is wrong.** Workers and goal leads are pre-approved to run any `crew` command, and the checks in the CLI and the guard work on text the caller writes about itself. The allow lists admit more than the docs say they do.

**Where.**

- `config/worker-settings.json` and `lead/.claude/settings.json` (which goal leads share) allow `Bash(crew *)`. The binary has one role check, `inWorkerOrGoalLead()` (`sessions.go`), and it decides only whether to record news.
- `checkTaskSet` (`cmd_ledger.go`) refuses `status done` and `status pr-open` and nothing else a caller shouldn't set. A worker can run `crew set <task> auto_review no` or `risk low`, `crew ready`, or `crew dispatch` on any task. Automated review's gate reads the `### Automated review N` headings the worker writes (`ledger.go`).
- The guard (`guard.go`) special-cases only `memory.md`, `mcp.json`, `mcp.local.json`, `ledger-format` and `*.records.jsonl` under `projects/`. #119 added the last two. Every other file there, `project.env` and `worker-settings.json` among them, is open to every role. `worker-settings.json` is merged into every later worker's settings, and `WORKER_PERMISSION_MODE` from `project.env` is passed to `--permission-mode`. Not measured: whether any later value is validated; none was found.
- `config/worker-settings.json` allows `git push --force-with-lease *` and `--force-with-lease=*`, so it applies to any ref. Only `git push --force *` and `-f *` are denied. `implementer.md` and SETUP.md say the lease must name the commit it expects, and allow rules skip the classifier that would check that.
- `crew evidence` (`cmd_evidence.go`) checks only that each file is a file. Any readable path goes into the evidence repo under any task, and that repo's file header says nothing in it is ever deleted or rewritten.
- `config/gardener-settings.json` allows `sort *`, `uniq *`, `git diff *`, `git log *`, `git show *`, `git grep *` and `WebFetch(domain:*)`. Not measured: whether Claude Code lets `sort -o`, `git diff --output` or `git grep -O` through these patterns; the review read the rules and did not run them.
- Not measured: the reviewers also found that every worker can read the whole home, other projects' tasks and `local.env` included, because the home is added with `--add-dir`.

**What it costs.** A worker led astray by what it reads can clear a gate the docs say only the user or lead can clear, or can publish a file from the machine it runs on. A commit with injected instructions, read by the unattended gardener, can edit `worker-settings.json` and have every later worker run a hook. How likely any of this is depends on how a model behaves; the review found no case of a worker taking it.

**The rule.** crew knows which role is calling, and a role can't clear its own gates; the guard and allow lists admit only what the docs say each role may do.

**Settled by** two items. Item 8 is the configuration half and needs no role: the two files, the force-push rules and `crew evidence`'s inputs. Item 15 is the authority half: it needs crew to know the role, which touches `checkTaskSet`.

### 5. The host lease is to be replaced, not repaired

**What is wrong.** `crew host up` runs `git reset --hard @{u}` after any failed push without saving what is unpushed, and a host that can't fetch origin never learns it lost the lease. The user means to replace the lease design with a multi-machine one, not to fix these.

**Where.**

- `claimLease` (`cmd_host.go`) loops up to five times: `pull --ff-only`, write `host`, `commitHost`, and on failure `gitOK(c.Home, "reset", "-q", "--hard", "@{u}")`. `commitHost` returns whether `git push -q origin HEAD` worked, so any failure of the push, not only another machine moving first, reaches the reset. The pull succeeds when the home is merely ahead of origin.
- `standDown` (`cmd_tick.go`) calls `saveLostWork` before its own reset. `claimLease` saves nothing.
- `leaseTakenElsewhere` (`cmd_tick.go`) returns "not taken" when `git fetch -q origin` fails. `requireHost` (`lease.go`) reads only the local `host` file and the local lease-lost marker. The marker is written only when a push is rejected, which needs a push that reaches origin.
- The machine's identity is its short hostname (`machineName`), so two machines with the same name both pass `requireHost`.

**What it costs.** When pushes have been failing and someone reruns `crew host up` "to fix it", the reset throws away every unpushed ledger commit and every uncommitted tracked change in the home, a lead's draft included. Separately, when machine A can't reach origin, `crew host up --take` on machine B doesn't stop A: both dispatch, resume and force-push against the same tasks and PR branches. Design principle 8 says "two machines can't both believe they hold it", which is stronger than what the code enforces.

**The rule.** The user's direction, 2026-11-27: "I want to change the host system (#5) -- we need a multi-machine set-up, so some tasks/task steps run on host A and some run on host B. That changes the entire concept of host takeover." The lease, and the failover that stands on it, are to be replaced by a design in which machines share the work. No part of the lease is to be mended first.

**Settled by** item 12, a spike that designs the multi-machine crew; the build work it calls for is added to this list when its report is in. Item 9 removes `crew serve` first, since the phone lead is going whatever that design is. Item 12 goes against a design principle; see [What changes a stated rule](#what-changes-a-stated-rule).

### 6. The status machine isn't written down

**What is wrong.** `SetStatus` takes any status from any status, and each command decides what is legal for itself.

**Where.**

- `Task.SetStatus` (`ledger.go`) sets what it is given, and clears `go_ahead` when the new status isn't `ready`.
- Nine call sites in five files: `cmd_followup.go` (four), `cmd_ledger.go`, `github_pr.go`, `cmd_new.go` (two) and `cmd_dispatch.go`. `checkTaskSet` refuses only `done` and `pr-open` as the target of `crew set TASK status`, so `merged` to `working` or `draft` to `merged` both pass.
- "Which status does `needs-input` return to" is found by reading the Log backwards (`statusBeforeNeedsInput`, `cmd_followup.go`).
- Proposal statuses (`open`, `accepted`, `deferred`) are string literals in `cmd_proposal.go` and elsewhere; there is no type.
- Not measured on `main`: the review counted 65 comparisons of a status in 18 files.

**What it costs.** The legal transitions can be learned only by reading every command. A stray `crew set ... status ...` can leave a task in a state no command expects, and a new status needs every call site found by hand.

**The rule.** The legal status transitions are stated once, in one place, and every command changes a status through it.

**Settled by** item 14. It must fit two conventions in `CLAUDE.md`: "A status is a value of `Status` in `task_status.go` or `GoalStatus` in `goal.go`" and "Front matter stays flat `key: value`". Neither is expected to change; if the design needs one to, that goes to the user first.

### 7. The tick runs crew's own commands as child processes and infers what they did

**What is wrong.** `crew tick` starts each of its steps as a separate process, and learns what a step did from its exit code, from reading the ledger before and after, and from the last line it printed. Because the tick has to predict what a step will decide, the rules are written twice.

**Where.**

- `step` (`cmd_tick.go`) runs `os.Executable()` with the step's arguments, throws away its output and returns the exit code. It is called at 13 sites in `cmd_tick.go`.
- Results come back three ways: exit codes 0, 3 and 4 (as `notYet` and `exitNotYet`); a before-and-after comparison of `review_rounds` and the open questions; and the last line of stderr with `crew: ` trimmed off (`splitRefusal`).
- `forWorker`'s restack branch (`cmd_tick.go`) restates the rules of `cmdRestack`, `sendRetarget` and `sendRebase` (`cmd_followup.go`). Its own comment says "As in crew restack". Since then, `sendRetarget` is gone: crew makes a retarget with nothing to rebase itself, and tick asks for it in a step of its own (`tickRetarget`).
- "Rounds unsent" (`review_rounds` above `last_round_sent`) is computed in the tick and in `cmd_followup.go`.
- `operation.go` is the abstraction meant to replace this: a command an in-process caller can run, reporting through `c.warn` and `c.printf`. It covers `followup` and no other command.
- `cmd_tick_test.go` is 20 lines and has one test. A step's decisions can be tested only through `tests/crew-e2e.sh`.

**What it costs.** The scheduler, the part with the most decisions, cannot be tested in Go. Every rule a step applies has to be kept in line with the tick's prediction of it by hand. A tick over N tasks forks several processes for each.

**The rule.** The tick calls its steps in-process and hears from each what it did, so that each rule is stated once.

**Against a stated convention.** `CLAUDE.md` says: "**`crew tick`** only runs other `crew` commands, each as a process of its own (`step`), so a refusal skips one step and not the rest. Give it new duties as `crew` commands first." That convention is to change. What it is for, one step's refusal not stopping the rest, has to be kept some other way, such as each step returning an error the tick records and carries on from. `ARCHITECTURE.md`'s `crew tick` section and its "Operations" part change with it.

**Settled by** item 16. Two open proposals overlap: that the tick should hear from each step and not re-read the ledger, and that each ledger file should be read once per command.

### 8. There is no seam for claude, gh, wt or codex

**What is wrong.** Commands call `git`, `gh` and `claude` through package functions (the rule below keeps `git` real, so it is the other tools that need the seam), so nearly all command behaviour can be tested only through the bash suite, which is one linear script that shares one world.

**Where.**

- `git`, `gitOK` and `gitRun` (`home.go`), `gitDo` (`cmd_project.go`), `gitTo` (`push.go`) and `gh` (`cmd_feedback.go`) are package functions. 17 non-test files call `exec.Command`.
- No Go test file exists for `cmd_dispatch`, `cmd_feedback`, `cmd_new`, `cmd_sync`, `cmd_cleanup`, `cmd_pause`, `cmd_catchup`, `cmd_proposal`, `push.go` or `worktree.go`.
- `followup`, the one command tested in Go, needs a harness of its own in `cmd_followup_test.go` that builds real git repos and puts the bash stubs from `tests/stubs/` on `PATH`. A Go test of it depends on bash and jq.
- `buildReport` takes a `statusReads` value and runs nothing, and its tests are fast. It is the model for the rest.
- `tests/crew-e2e.sh` is 3,360 lines with 871 `check` lines and 160 mentions of `crew tick`. It cannot run one case alone: state made early is asserted on late. Not measured: its run time, and the review's counts of long lines, `sed -i` setups and sleeps.
- The Go code in `cmd/crew/` is 28,697 lines, of which 7,951 are tests, in 32 test files.

**What it costs.** A failure early in the suite can cascade, and one late needs the whole run to reproduce. Every command that follows `followup` into Go tests needs the same harness or stays in bash. The shell suites run on Linux only, so macOS gets `go test` and nothing else.

**The rule.** A command's behaviour can be tested in Go without a real `claude`, `gh`, `wt` or `codex`, on real `git` in temp repos, and a test of one command doesn't depend on another's.

**Settled by** four items. Item 11, a spike, chose the seam; item 22 builds it and item 23 takes the rest of the Go tests off shell stubs. Item 17 cuts down the shell checks.

The user widened item 17 from the e2e suite to every shell suite on 2026-12-30: "I want to get the shell checks as minimized as possible, as well. I feel that most of them are probably redundant or at the wrong level (they test things that could be tested by Go). Shell checks should be limited to things that genuinely cannot be tested with Go, like system tests."

[Item 17's row](#phase-c-after-the-cutover) says which checks stay, move or are deleted. `guard.sh`'s checks of prompt sentences (finding 9) are among them. Item 17 waits for the seam (items 22 and 23), the tick's direct calls (item 16) and the Contract. Until then `CLAUDE.md`, "Verify every change", says what to do with new tests and existing shell checks. The seam is to be built on the standard library: `CLAUDE.md` says "Don't add other Go modules", and a design that needs one goes to the user first.

### 9. Prompts have no behavioural test

**What is wrong.** The agents' prompts change faster than anything else in the repo, and the only check on them is that sentences are present.

**Where.**

- `tests/guard.sh` is 534 lines; 184 contain `grep -q`, most of them a sentence searched for in a prompt, such as the check for "Push after every commit". Such a check fails when wording changes and passes whatever the agent does.
- `crew review-eval`, the one behavioural eval, was removed unused on 2026-12-17: the maintainer evaluates review through leads instead.
- `ARCHITECTURE.md` says of itself, under "Live verification": "the lead, implementer, gardener and misses agent haven't been run end to end against a real model. Do a smoke test with a tiny task after any significant change."
- `lead.md` quotes the implementer's step numbers (first-run step 5 for the security review and step 9 for automated review), so renumbering one file breaks another's instructions. `tests/guard.sh` covers some of these by regex.

**What it costs.** Regressions in what an agent does show up in real work, noticed by the user. Not measured: how often.

**The rule.** A prompt rule that matters is checked by what the agent does.

**Settled by** item 18, which waits for the Contract: the Contract says which rules matter. Item 17, not 18, takes `guard.sh`'s checks of prompt sentences, and treats them like any other shell check.

### 10. Model sessions do deterministic work

**What is wrong.** A restack with no conflict, and a retarget of a PR, are fully worked out by crew, and crew then starts a model session to type the commands.

**Where.**

- A retarget is one `gh pr edit --base`. `sendRetarget` (`cmd_followup.go`) had a fresh worker do it. Since then, crew makes it itself, with no session (`retarget`, `cmd_followup.go`).
- A restack is `git rebase --onto <sha> <sha>`, a leased push, and when needed `gh pr edit --base` and `crew set base`. `rebaseFor` computes all of it, and `sendRebase` and `startRestack` then start a worker on `restackModel`, which is `"sonnet"` (`cmd_followup.go`), with the commands in a note. The session loads `implementer.md`. Since then, crew does a clean restack itself, with no session (`cleanRestack`, `clean_restack.go`), and starts one only for a conflict, a merge commit's change the rebase would drop, uncommitted changes, a worktree off its branch or branches that disagree.
- crew already calls `gh` itself for replies, reactions and summaries.
- A stack k deep restacks one level at a time, each level waiting for the one below to push and for the next 3-minute tick.
- Measured on this machine, 2026-11-27: the 29 restack sessions in its Claude Code transcripts (`~/.claude/projects/**/*.jsonl`), those whose first user message starts "You are restacking task". All fall between 2026-11-22 and 2026-11-27. Each assistant message's usage is priced at `crew costs`' Sonnet rates: $2 per million input tokens, $10 output, $0.10 cache read, and cache writes at 1.25 times the input rate for five minutes or 2 times for an hour. They cost $5.40 in all: a median of $0.17 and a maximum of $0.52 for one, with 4 to 29 model calls each. `crew costs` puts the week's total spend, 2026-11-21 to 2026-11-27, at $1,885, so restack sessions are about 0.3% of it.
- Not measured: the cost of the fresh worker that a later review round starts after a restack session, the review's counts of nudges, and latency.

**What it costs.** About 0.3% of spend (see the figures above), and latency, for a step with no judgment in it when the rebase is clean. Each session is also another chance to stall or improvise. A model is needed only when the rebase conflicts or the checks fail afterwards.

**The rule.** A clean restack or retarget is done by crew, and a model session is started only when the rebase conflicts or the checks fail afterwards.

**Against a stated convention.** `CLAUDE.md` says: "`crew restack` only starts a fresh worker on Sonnet with the rebase or retarget to run; it never resumes the worker's conversation." That is to change: the command does the clean case itself and starts a session when the rebase conflicts or the checks fail afterwards, and `ARCHITECTURE.md`'s "Stacked tasks" flow and the "Stacked tasks" and "Workflow: restack" sections of `implementer.md`, which `tests/guard.sh` checks agree with the restack note, change with it.

**Settled by** item 5. An open proposal, "crew does clean restacks itself, and only conflicts start a session", is the same work. crew runs no checks after a clean rebase: CI on the PR runs them.

### 11. Proposals have no triage

**What is wrong.** Prompts tell workers to file a proposal for work outside their PR, and nothing sorts, ages out or caps what is filed, while every intake rereads the list.

**Where.**

- The inflow is the implementer's rule that a large finding the change didn't cause becomes `proposal <its file name>: its fix would <why it's large>`, and that follow-ups worth keeping are filed with `crew propose` (`implementer.md`, first-run step 8 and "Workflow: automated review" step 2).
- `cmdProposals` (`cmd_proposal.go`) prints a flat list with `--any-status`, `--all` and `--project` and no filter by source, age or size. `crew status` shows a count.
- The lead reads the list at every intake, and the gardener and misses agent are told to read every existing proposal first.
- Not measured here: how many are open now, how fast they are filed, and how few are settled. The review gave figures from the ledger, and the ledger is private.

**What it costs.** The pile only grows, and what reads it grows with it: intake's duplicate check is a model comparing titles across a longer list each week. A proposal that matters is no easier to find than one that doesn't.

**The rule.** Every proposal is sorted soon after it is filed, so that the open list stays short enough to read.

**Settled by** item 10, by a grouping and a sweep. The gardener groups the nits into cleanups, and each week closes the proposals that are done or superseded, with the evidence in their Logs. It names the pairs that repeat each other for the lead to settle.

### 12. `ARCHITECTURE.md` narrates the code function by function and has drifted

**What is wrong.** `ARCHITECTURE.md` restates what the code and its doc comments say, at length, and parts of it are no longer true.

**Where.**

- It is 1,122 lines and 40,709 words (`wc`). Its `crew` internals section is followed by a table of agreements between files, about 115 rows (as of `f5b790d`).
- Drift that can be checked now:
  - `MAX_WORKERS` is described in `config/defaults.env` as workers "running or waiting on you", in SETUP.md as "Your review capacity isn't exceeded", and counted by `runningWorkers` (`sessions.go`) as busy jobs only.
  - The Assumptions section says "the lead, implementer, gardener and misses agent haven't been run end to end against a real model", and carries many "not confirmed" and "None has run yet" notes. Nothing says which are still true. A search for `not confirmed`, `haven't been` and `None has` finds 12 lines.
  - `ARCHITECTURE.md` says "crew can't tell a lead from a worker", while `inWorkerOrGoalLead()` exists.
- Not measured: the review's finding that every Go identifier `ARCHITECTURE.md` names resolves, and its counts of how many recent commits also edit the file.

**What it costs.** A standing tax on every change, and a file too long to read before "any structural change", as `CLAUDE.md` asks. Once it holds claims that are false, a reader can't tell which.

**The rule.** `ARCHITECTURE.md` holds what code can't say (the principles, the flows, the assumptions about Claude Code, the agreements between files) and leaves the rest to the code. A change starts from a short required read, the design principles, and has a way to find the flows and agreements it touches, so it doesn't have to read the whole file. This is Codex's second suggestion, which the user took up on 2026-11-27.

**Measured at `f7ab9b4`.** `ARCHITECTURE.md` is 262,781 bytes (Codex's review said 261,801). Its `## Design principles` section, lines 20 to 70, is 8,245 bytes, about 3% of the file. Its `## Main flows` section, lines 184 to 717, is 88,933 bytes. What a change would find in the file by number or by area, and what a mandatory read should hold, is not measured.

**Settled by** item 19, after the Contract exists: the Contract is where the part of the narration that says what each component must do goes. Item 19 trims and rewrites; this document only says it is to. It also changes `CLAUDE.md`'s "Read `ARCHITECTURE.md` before any structural change"; see [What changes a stated rule](#what-changes-a-stated-rule).

## Addition: the implementer loads every procedure at start

Not one of the twelve findings: Codex raised it on 2026-11-27, and the user took it up the same day. The five reviewers and their reports don't mention it.

**What is wrong.** A crew worker's profile, `agents/implementer.md`, is its system prompt. It holds every procedure the worker might need, whichever phase the task is in, so a worker fixing a small bug carries the restack procedure when it makes its first edit.

**Where.** `agents/implementer.md` is 47,543 bytes at `f7ab9b4`. By `##` section, in bytes:

| Section | Bytes |
|---------|------:|
| Frontmatter and intro | 2,226 |
| Your voice | 492 |
| On GitHub, you may do exactly this | 2,861 |
| Ground rules | 4,635 |
| Workflow: first run | 11,752 |
| Workflow: spike | 1,576 |
| Workflow: automated review | 9,194 |
| Workflow: split proposal | 2,364 |
| Workflow: review rounds | 7,127 |
| Stacked tasks | 1,507 |
| Workflow: restack | 2,372 |
| When you're blocked | 1,437 |

Five sections are procedures that apply only once a task reaches their phase, and most tasks reach some of them late or never: spike, automated review, split proposal, review rounds and restack. Together they are 22,633 bytes, 48% of the profile. (Which of the others could also wait is part of the work.)

**What it costs.** Codex's estimate is "several thousand tokens" for each worker. Not measured: tokens (these are bytes), and what loading less does to cost. A worker's system prompt is cached after its first call, so the saving would be in cache reads on each call and in what the model has to attend to, and neither has been measured.

**The rule.** The profile every worker starts with holds what applies to every task: permissions, stop conditions and requirements that affect the design. Each procedure is loaded when its phase begins. No rule the implementer follows is dropped: a rule moves to where it is loaded, it doesn't go. Codex's wording: "Loading procedures when their phase begins could recover several thousand tokens without asking the model to follow fewer rules."

**Things the work has to keep true.**

- `CLAUDE.md`'s Stacks rule says the restack note and the "Stacked tasks" and "Workflow: restack" sections of `implementer.md` are one agreement, and `tests/guard.sh` checks they agree. Item 5 rewrites them first.
- `lead.md` quotes the implementer's step numbers (finding 9), and `tests/guard.sh` greps its sentences. Moving text moves what they find.
- `ARCHITECTURE.md`'s Assumptions section assumes a resumed worker keeps the system prompt it started with. A procedure loaded later is part of the conversation instead, and whether it survives a compaction is not measured. If it doesn't, a resumed worker may no longer have the procedure it was told to follow.

**Settled by** item 20. How the procedures are loaded is open: a file the worker reads, or a skill, say. Item 20 changes no rule in `CLAUDE.md` or `ARCHITECTURE.md` (item 19 is the one that changes a rule), but it moves the text two of their agreements are about.

## What changes a stated rule

The items below are against a rule that `CLAUDE.md` or `ARCHITECTURE.md` states today. The owner of the item changes the rule in the same PR as the code, and the user's say comes first (`CLAUDE.md`: "A change that weakens any of the design principles needs the user's say first").

| Item | The rule | What changes |
|------|----------|--------------|
| 5 (finding 10) | `CLAUDE.md`, Stacks: "`crew restack` only starts a fresh worker on Sonnet with the rebase or retarget to run; it never resumes the worker's conversation." | A clean restack or retarget starts no session. |
| 16 (finding 7) | `CLAUDE.md`, Conventions: "`crew tick` only runs other `crew` commands, each as a process of its own (`step`)". | The tick calls its steps in-process. |
| 12 (finding 5) | `ARCHITECTURE.md`, design principle 8: "One machine runs the crew at a time. The home's `host` file names it, and a git push claims it, so two machines can't both believe they hold it." `CLAUDE.md` lists it among the principles the README's pitch rests on. | Some tasks or steps run on one machine and some on another. The user asked for this, in their own words: "we need a multi-machine set-up". |
| 9 (finding 5) | `README.md`: "You talk to a **lead**, at a terminal or from the Claude app on your phone." | The phone lead (`crew serve`, `cmd_host.go`) goes, and the README, SETUP.md and the Agreements rows for it change. |
| 19 (finding 12) | `CLAUDE.md`: "Read `ARCHITECTURE.md` before any structural change." This file's opening says the same. | A change reads a short part, the design principles, and finds the flows and agreements it touches without reading the rest. |

The seam (item 22) and the status table (item 14) have to fit "Don't add other Go modules" and "Front matter stays flat `key: value`". They don't need to change them.

## Open proposals that overlap

Each was filed by the lead or a worker and is still open. Taking an item is also taking its proposal.

- Item 5: "crew does clean restacks itself, and only conflicts start a session".
- Item 6: "Refuse a resume when claude agents fails, instead of resuming blind" and "Say the worker count is unknown when claude agents fails".
- Item 7: "Bound how long crew status waits for GitHub".
- Item 13: "Read each ledger file once per crew command", which also bears on item 14.
- Item 14: "crew set refuses statuses that have their own command".
- Item 16: "crew tick hears what each step did from the step, not by re-reading the ledger".
- Items 2, 4 and 21: "Make crew an out-of-the-box IMP project", which concerns the Contract. The Contract is the one IMP states (impatientprogramming.org/rules): numbered, plain-sentence obligations for each component, each tied to the tests that prove it.

## What the user has said

- On the review: "All 12 of those need to be addressed, particularly the design-level problems ('Model sessions do deterministic work' is really wasteful)." and "The E2E tests (touched on by the lack of tool seams called out by #8) particularly bother me."
- On CI and the Contract: "We also need CI, and I want the contract enforced in CI. Both of those are separate tasks that we need ASAP." CI exists today only for releases: `.github/workflows/release.yml` runs when a `v*` tag is pushed and runs nothing on a PR.
- On the multi-machine crew and the phone lead: "I want to drop the `crew serve` remote lead, and I want to change the host system (#5) -- we need a multi-machine set-up, so some tasks/task steps run on host A and some run on host B."
- On this document: it is published as it is, security findings included.
