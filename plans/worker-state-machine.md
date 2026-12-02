# The worker state machine

A design for Isaac to read before any of it is built. It becomes a goal that waits on goal 002 (moving crew's text-read facts onto records), and the drafts parked on it (082, 079, 080, 081, 083, 076, 075, 220, 227) are settled by it in [Parked drafts](#parked-drafts).

> "I wonder if we need a 'real boy' state machine that orchestrates worker calls. Those calls can be on the same session, but they are calls nonetheless -- crew defines the state machine, and when a step executes, it executes with an agent." (Isaac, 2026-12-01)
>
> "I want a state machine, in Go, type-checked and tested, that executes its steps on agents." (Isaac, 2026-12-02)

## In short

- **crew holds each task's step.** A step is a Go type, and a move is a method on the step it leaves that returns the step it enters. A move that isn't written doesn't compile.
- **A step that needs judgment is a call.** crew runs `claude -p` with the step's prompt and a JSON schema for its result, in the worker's session or in a fresh one, and waits for it to end. What the call returns, and what crew then checks for itself, picks the next move.
- **A step with no judgment is crew's own code:** checking and moving the base, the size check, opening the PR and keeping its evidence current, the review summary, reactions, replies, rerunning CI, the hand-over, marking the PR ready.
- **crew makes every move.** No hook drives or observes a step, and no step waits on the worker running a crew command to say it's done.
- **Three new record kinds** say where a task is: `stepped` (it entered a step), `called` (a call is about to start) and `call_ended` (it ended, and how). The status a person sees is worked out from the step.

Today's prompt-driven workflow stays until each part is replaced, in the order of [the migration plan](#migration-plan).

## The call

### How a call runs

A call is one `claude -p` run, started by crew and run to its end:

```
claude -p --output-format json --json-schema '<the result type's schema>' \
  --session-id <uuid crew chose>           # a fresh session, or
  --resume <the worker's session>          # the worker's own session
  --agent implementer --permission-mode auto --autocompact <window> \
  --settings '<worker settings>' --add-dir <home> --mcp-config <file> \
  [--model <m>] [--effort <e>] '<the step's prompt>'
```

- **The prompt** carries the step's procedure, so the implementer's profile keeps only what applies to every step (item 20 of the review plan, `plans/review-findings.md`). It names the task file and what the step must return.
- **The schema** is generated from the step's result type (`Return[R]`, below) with the standard library's `reflect`, so the prompt, the schema and the Go code can't disagree.
- **The session.** crew chooses a fresh session's ID before it starts (`--session-id`), so the `called` record names the session before there is one (review-plan item 13's "a session is on record before it starts"). Whether a worker call resumes the task's worker session or starts it afresh is one function, `sessionFor`, over the `called` and `call_ended` records: afresh when there's none yet, it can't be resumed, the last call ran on another host, the model, effort or fingerprint changed, or it's cold (`coldResume`'s rule). A side session (the observer, a restack's conflict) is always fresh, and no later call resumes it.
- **The return.** `--output-format json` prints one JSON object when the run ends: `structured_output` (the result, held to the schema), `session_id`, `is_error`, `subtype`, `num_turns`, `usage` and `total_cost_usd`. crew reads it from a run file, not a pipe, so it survives crew stopping first.

### Who runs it

`crew tick` stays a one-shot run every 3 minutes, and only runs other crew commands. When a task has a move to make, tick starts `crew drive TASK` as a detached process of its own and goes on. Tick tells that from what `crew sync`, `crew feedback` and the records already hold, and makes no GitHub call of its own. The driver:

1. takes the task's driver lock (`flock` on a file per task outside the ledger, as `takeLock` does, so only one driver runs a task), and writes `drive <pid>` into the lock file. Like every crew lock it's close-on-exec (`lock.go`), so no process the driver starts holds it: a held lock means its holder is alive, and the file names it, `drive <pid>` for a driver or `attach <pid>` for `crew attach`;
2. reads the task's step from its records, and asks the step what it needs: a check of crew's own, or a call;
3. for a call: writes the `called` record and commits, starts `claude -p` in a session of its own (`Setsid`, as `crew push --soon` starts itself), so the call is its own process group and has no terminal, with stdout to `runs/<task>/<call>.json` in a new `runs/` folder in the home, gitignored like `logs/`, in the task's worktree, and waits for it, reading the ledger every 30 seconds for a pause, an abandon or a merge;
4. reads the return, makes crew's checks, does the step's own work (post the replies, open the PR), then makes the move: `call_ended`, the records the step's work wrote and the next `stepped` record, in one commit (item 13's "a transition is one write");
5. carries on with the next step until the task waits on someone outside crew (the user, the lead, a parent task, CI), then exits.

A driver runs only while its task has a move to make, so an idle crew runs no process for its workers: there's no worker daemon either. Goal leads keep `--bg`, and Claude Code's daemon with it (see [Rules the design changes](#rules-the-design-changes)). systemd's `KillMode=process` and launchd's `AbandonProcessGroup` already let a process a tick started outlive the tick (Assumptions, "systemd and launchd"). If the driver dies, the next tick sees a `called` record with no `call_ended` and a free lock, and starts a driver that ends the call if it still runs, then picks up from the run file (see [Stops partway](#stops-partway)).

### Why `claude -p`, not `--bg`

`claude --bg` returns nothing to crew: today crew learns that a turn ended from `claude agents --json` and the transcript's `turn_duration` entry, and what the worker did from what it wrote with crew commands. Isaac wants the state tracking built in, and with `--bg` it can't be. `claude -p` returns when the call ends, with a result held to a schema, its usage and its cost. crew already runs `-p` for `crew observe`, the gardener and the review eval. The other way, keeping `--bg`, is the first of the [Open choices](#open-choices).

### What `-p` costs the user

- **Agent view.** A `-p` session may not show in `claude agents` (to check live, L6: the live checks are listed in [Claude Code behaviour it relies on](#claude-code-behaviour-it-relies-on)). `crew status` shows each task's step and the call running instead, from the records.
- **Attaching.** You can't attach to a `-p` run mid-call. `crew attach TASK` becomes: if no call runs, hold the task (the driver lock, with `attach <pid>` in its file) and open the worker's session with `claude --resume <session>`; when you leave, the driver carries on. If a call runs, it says which step and since when, and offers to wait for it to end. This changes CLAUDE.md's `syscall.Exec` line: attach would run `claude` as a child so it can release the lock.

## The Go types

The types live in a package of their own, `cmd/crew/worker` (crew's first package beside `main`), so the compiler holds every caller to them. The code below is quoted from a scratch module, not committed, that `go vet` and `go build` pass; the one file it leaves out gives each step its `Name()`, and each step that makes a call its `Call()`: the agent, the session and the model its row in [the moves](#the-moves) names. The Go is the design: [The steps](#the-steps) and [The moves](#the-moves) below say the same in words, workflow by workflow and move by move, and where they disagree the Go wins.

A step named for an action (`Exhaling`, `Answering`) is crew or an agent at work; any other name (`WithUser`, `PassQuestion`, `Blocked`) is the task waiting on someone, or done.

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

// A Call is one agent call a step makes: `claude -p --output-format json
// --json-schema <its result's schema>`, run to its end by crew. The driver
// adds the step's prompt and its deadline (a spike's is its time box).
type Call struct {
	Agent   string // "implementer", "casual-observer"
	Session Session
	Model   string // "" for the task's own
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
		Findings []string `json:"findings"`
	}
	Addressed struct {
		Taken    []int      `json:"taken"`
		Declined []Declined `json:"declined"`
	}
	Declined struct {
		Finding int    `json:"finding"`
		Why     string `json:"why"`
	}
	Recorded struct{} // crew reads the records the step wrote, not the return
	PRText   struct {
		Title     string `json:"title"`
		Objective string `json:"objective"`
		Risk      string `json:"risk"`
		Revert    string `json:"revert"`
		Notes     string `json:"notes"`
	}
	Answered struct {
		Replies []Reply `json:"replies"`
	}
	Reply struct {
		Comment string `json:"comment"` // the comment's ID
		Text    string `json:"text"`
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

### Step types

```go
// once is embedded in every step: what can happen to a task wherever it is.
type once struct{}

func (once) Abandon() Abandoned { return Abandoned{} }

// withPR is embedded in every step after the PR is open: only those can merge.
type withPR struct{ once }

func (withPR) Merged() Delivered { return Delivered{} }

// The first run.
type (
	Implementing   struct{ once }
	Exhaling       struct{ once }
	CheckingSize   struct{ once }
	ProposingSplit struct{ once }
	SizeQuestion   struct {
		once
		Plan SplitPlan
	}
	Observing          struct{ once }
	AddressingObserver struct{ once }
	SecurityReviewing  struct{ once }
	RecordingEvidence  struct{ once }
	OpeningPR          struct{ once }
)

// From the PR on.
type (
	Reviewing struct {
		withPR
		Review int // in this pass, from 1
	}
	PassQuestion struct{ withPR }
	HandingOver  struct{ withPR }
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
func (RecordingEvidence) baseChecked() {}
func (Reviewing) baseChecked()         {}
func (HandingOver) baseChecked()       {}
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

func (s Observing) Observed(Observed) AddressingObserver { return AddressingObserver{} }
func (s Observing) Skipped() SecurityReviewing           { return SecurityReviewing{} } // PRE_PR_REVIEW is no

func (AddressingObserver) Addressed(Addressed) SecurityReviewing { return SecurityReviewing{} }
func (SecurityReviewing) Reviewed(Recorded) RecordingEvidence    { return RecordingEvidence{} }
func (SecurityReviewing) Skipped() RecordingEvidence             { return RecordingEvidence{} } // risk isn't high

func (s RecordingEvidence) Recorded(Recorded) OpeningPR     { return OpeningPR{} }
func (s RecordingEvidence) NoPRToOpen(Recorded) HandingOver { return HandingOver{} } // a PR is open already, or pr_mode none

func (OpeningPR) Opened(PRText) Reviewing     { return Reviewing{Review: 1} }
func (OpeningPR) NoReview(PRText) HandingOver { return HandingOver{} } // AUTO_REVIEWS 0

func (s Reviewing) Clean(Recorded) HandingOver         { return HandingOver{} }
func (s Reviewing) Again(Recorded) Reviewing           { return Reviewing{Review: s.Review + 1} }
func (s Reviewing) NotConverged(Recorded) PassQuestion { return PassQuestion{} }
func (PassQuestion) ReviewAnyway() Reviewing           { return Reviewing{Review: 1} }
func (PassQuestion) TakeIt() HandingOver               { return HandingOver{} }
func (PassQuestion) Split() SplitChosen                { return SplitChosen{} }

// crew hand-over's refusals, by what settles them.
func (s HandingOver) RefusedEvidence(why string) RecordingEvidence { return RecordingEvidence{} }
func (s HandingOver) RefusedReview(why string) Reviewing           { return Reviewing{Review: 1} }
func (s HandingOver) RefusedSecurity(why string) SecurityReviewing { return SecurityReviewing{} }
func (s HandingOver) HandedOver() WithUser                         { return WithUser{} }

func (WithUser) Conflict() MergingBase            { return MergingBase{} }
func (WithUser) CIRed() FixingCI                  { return FixingCI{} }
func (WithUser) Comments() Answering              { return Answering{} }
func (WithUser) ReviewAsked() Reviewing           { return Reviewing{Review: 1} }
func (WithUser) ParentMoved(t string) Restacking  { return Restacking{Target: t} }
func (WithUser) BaseChanged(b string) Retargeting { return Retargeting{Base: b} }

func (MergingBase) Clean() HandingOver { return HandingOver{} }

// A resolved merge changed the branch's own work, so the evidence is run again.
func (MergingBase) Conflicted() Resolving          { return Resolving{Then: RecordingEvidence{}} }
func (FixingCI) Explained(CIExplained) HandingOver { return HandingOver{} }
func (Answering) Answered(Answered) HandingOver    { return HandingOver{} }
func (Restacking) Clean() HandingOver              { return HandingOver{} }
func (Restacking) Conflicted() ResolvingRestack    { return ResolvingRestack{} }
func (Retargeting) Retargeted() HandingOver        { return HandingOver{} }

func (r Resolving) Resolved(Resolved) BaseChecked      { return r.Then }
func (ResolvingRestack) Resolved(Resolved) HandingOver { return HandingOver{} }
func (b Blocked) Answered(string) Caller               { return b.Then }
func (Trying) Concluded(Concluded) Delivered           { return Delivered{} }

// Asked stops a step on a question: one its call asked, or crew's own to the
// lead at a retry limit, before the step's call. The answer resumes that same
// step. A step that makes no call can't be passed in.
func Asked[S Caller](s S, question string) Blocked { return Blocked{Question: question, Then: s} }

// Conflicted sends a step whose base check found a conflict to Resolving, which
// comes back to it. Only a step that checks its base can be passed in.
func Conflicted[S BaseChecked](s S) Resolving { return Resolving{Then: s} }
```

**A step that's turned off is still entered.** `Exhaling.Skipped`, `Observing.Skipped` and `SecurityReviewing.Skipped` move on at once when `PRE_PR_REVIEW` or the risk says so. The `stepped` record still shows the step was passed, which is what 081 and 083 want to count.

**With `pr_mode` none there's no PR.** `RecordingEvidence.NoPRToOpen` goes straight to `HandingOver`, so `OpeningPR` and its call never run, and the task waits in `WithUser` with no PR, as a pr-open task with none does today, until the lead moves it on. Its `withPR` moves never fire, since GitHub has no PR to report on.

### What the compiler rejects

The compiler rejects a move a step has no method for (`Merged` comes only with `withPR`), a move to another step than the method declares, a question from or an answer to a step that makes no call (`Asked` and `Blocked.Then` take only a `Caller`), and a conflict found by, or resolved back into, a step that doesn't check its base (`Conflicted` and `Resolving.Then` take only a `BaseChecked`). `Resolving` and `Blocked` are the exception to the first: they have no `Merged`, and a merge while a task is in one is handled at run time ([below](#whats-refused-only-at-run-time-and-why)). This scratch file tries seven, and `go build` refuses each:

```go
func moves() {
	_ = worker.Implementing{}.HandedOver()                               // hand over before the PR's steps
	_ = worker.Implementing{}.Merged()                                   // merge before there's a PR
	_ = worker.Blocked{Then: worker.CheckingSize{}}                      // an answer resuming a step that makes no call
	_ = worker.Asked(worker.CheckingSize{}, "q1")                        // a question from a step that makes no call
	var next worker.Exhaling = worker.Asked(worker.Implementing{}, "q1") // a question that doesn't stop the task
	_ = worker.Conflicted(worker.OpeningPR{})                            // a conflict found by a step that doesn't check its base
	_ = worker.Resolving{Then: worker.OpeningPR{}}                       // a conflict resolved back into such a step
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
exit 1
```

### What's refused only at run time, and why

- **Reading a step back from its record.** A `stepped` record stores the step's name and its fields; `load` turns the name into a type with a `switch` and unmarshals the fields into it. A name it doesn't know (a newer crew wrote it, say) is refused, as records are today. Types don't survive a file.
- **Which of a step's moves to make.** The choice rests on values: the size against `MAX_PR_LINES`, the number of reviews against `AUTO_REVIEWS`, whether `crew hand-over`'s checks pass, whether the base merges cleanly. The driver's `switch` on the result picks the method; the method fixes the target.
- **Outside moves into steps that share both halves of the run.** `Resolving` and `Blocked` come before and after the PR, so they have no `Merged`. A PR merged while its task is in one of them (the user merges while a round's question waits) is seen by the driver at run time: it stops the call if one runs and records `Delivered` with the merge as its reason. Giving them a `withPR` twin each would double them for a case that happens rarely.
- **A call's return.** Its JSON is held to the schema by Claude Code, then decoded into the result type by crew. A return that doesn't decode, or holds both a result and a question, is refused, and the step's call runs again (see [What crew checks](#what-crew-checks-of-a-result)).
- **The rules around dispatch:** paused, `MAX_WORKERS`, a goal's slots, dependencies and go-aheads stay where they are, in `dispatchChecks`. They decide whether `Implementing` starts at all, from values.
- **Status changes by hand.** `crew set TASK status` stays for the lead's own statuses (draft, ready, abandoned). For a task the machine holds, it's refused with the move to use instead.

### How each move is tested

Each move is tested in Go on the tools seam (item 22), with no real model session.

- **The moves themselves** are pure: one table test in `worker/moves_test.go`, a row per move, asserts the step each returns, including what `Then` carries.
- **The driver** is tested a move at a time, with `newTestCrew` on a real git repo and a temp ledger. `fakeClaude` already records every `-p` run in `Prints`; it grows a queue of returns keyed by the step's name, so a test says "the `exhaling` call returns this". The test asserts the call's arguments (fresh or resumed, which session, which model and schema), the `called`, `call_ended` and `stepped` records written, and what crew did on GitHub through `fakeGH` (a reply posted, the PR opened, the PR marked ready). One test starts from a task M1 brought in at `WithUser`, with its PR open and no `opening-pr` record: an evidence rerun goes straight to `HandingOver`. Another adopts a task whose `--bg` session is still busy after its hand-over: the driver makes no call and writes nothing until the session is idle, then stops its job.
- **crew's own steps** (`CheckingSize`, `MergingBase`, `Restacking`, `HandingOver`) run on real git: a branch over the limit, a base that merges cleanly, one that conflicts, a third refused hand-over that asks the lead from the step the refusal leads to and starts no call.
- **Stops partway** have a test each: a run file with no return (the call died); no return and a free lock, with the call still running in the worktree (its driver died), including while the project is paused, and with a call that won't stop, which starts no second call; and a return but no `call_ended`, before and after the step's work on GitHub (crew died). Each asserts the move is made once, and no second call starts while the first is alive.

A driver test would read like this; `taskAt`, `Returns`, `drive` and the two asserts are helpers the machine's first item adds:

```go
func TestExhalingMovesToCheckingSize(t *testing.T) {
	tc := newTestCrew(t, "claude")
	task := tc.taskAt(t, worker.Exhaling{})
	tc.claude.Returns("exhaling", `{"result":{"raised":3,"taken":2,"kept":"…"}}`)
	tc.drive(t, task)
	tc.assertCall(t, task, "exhaling", worker.WorkerSession, "")
	tc.assertStep(t, task, "checking-size")
}
```

## The steps

Every step of every workflow in `agents/implementer.md`, as a state or as work within one. "Session" is the worker's session (resumed, or started afresh by `sessionFor`); "side" is a fresh session no later call resumes; "crew" is crew's own code, with no model. A call runs on the task's `model` unless its row names another (Opus for 86% of worker requests in the last 30 days; see [Measurements](#measurements)).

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
| 5. Pre-PR review: the observer | `Observing` | side: `claude -p --agent casual-observer --model sonnet`, given the base ref and the summary `Implementing` returned | the return decodes; it starts the base check first |
| 5. Act on the observer's findings | `AddressingObserver` | session | every finding is taken or declined with a reason; a taken one has a commit. crew logs "Pre-PR review: raised, taken" itself |
| 5. The repo's own review agents | work within `Implementing` | session | nothing: crew can't know a repo's agents; the return's summary names them for the Log |
| 5. Security review | `SecurityReviewing` | session: `/security-review` | a `security_review` record for the task. Skipped unless the risk is high |
| 6. Record the evidence | `RecordingEvidence` | session | an `evidence` record for every criterion, each naming a commit the branch holds (`crew hand-over`'s checks, run early) |
| 7. Open the PR | `OpeningPR` | session writes the text; crew opens it | the return decodes. crew fills `templates/pr-body.md` from it and the evidence records, and runs `gh pr create --draft` |
| 8. Record the PR and the proposals | work within `OpeningPR` | crew records the PR; proposals stay the worker's, in any call | that `crew propose` records exist is the agent's word: what's worth keeping is judgment |
| 9. Automated review (each review) | `Reviewing` | session: `/pr-review <task>`, then the outcomes, and the evidence rerun when it fixed something | a new `automated_review` record whose findings each have an `outcome`; after a fix, evidence on the new head |
| Automated review 3: clean, again, or not converged | the move out of `Reviewing` | crew | from the review, finding and outcome records: clean is `AutomatedReview.Clean()`, the Claude reviewer reported and nothing was fixed at must or should fix. The number of reviews in the pass against `AUTO_REVIEWS` |
| Automated review 3: the question | `PassQuestion` | crew asks | an `answered` record |
| Automated review 4: the summary | work within the move out of `Reviewing` | crew renders `templates/review-comment.md` from the records and posts it | the comment is on the PR (`crew review-summary` already edits one rather than post twice) |
| 10. Hand over | `HandingOver` | crew rewrites the PR body's Evidence from the `evidence` records when they've changed (`gh pr edit`), then runs `crew hand-over`'s checks | they pass, or the refusal goes to the step that settles it, with its reason: evidence to `RecordingEvidence`, a missing or stale review to `Reviewing`, a raised risk to `SecurityReviewing` |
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
| 4. Red CI | `FixingCI` | session diagnoses and fixes; crew reruns failed jobs once (`gh run rerun --failed`, `gh run watch`) when the return says the branch didn't cause it | a fix has a pushed commit and evidence on it; crew posts `templates/ci-comment.md`, filled from the return, with `crew ci-summary`'s code |
| 5. Address each comment | `Answering` | session | every comment the round lists has a reply in the return, or none has when `REPLY_TO_THREADS` is off (the prompt says which); each change has a pushed commit |
| 5. React 🚀 as work starts | work within `Answering` | the worker runs `crew react` mid-call | the agent's word: it's a courtesy to the reviewer, not a state |
| 6. Commit, push, rerun the evidence | work within `Answering` or `FixingCI`, when the head moved | session | an `evidence` record for every criterion, naming the new head |
| 7. Reply | work within the move out of `Answering` | crew posts the return's replies when `REPLY_TO_THREADS` is yes, each tagged with its comment's ID | each reply is on the PR |
| 8. Automated review requested | `Reviewing` | as in the first run | as in the first run |
| 9. Close proposals | work within `Answering` | session runs `crew set` on its proposals | the agent's word: whether a round did a proposal's work is judgment |
| 10. Tick the rounds and hand over | `HandingOver` | crew | the round is recorded as addressed by the `stepped` record that left it |
| When the user decides a finding | work within `Answering` | session runs `crew user-decided` | a `user_decided` record for each finding the return names |

### Restack and stacked tasks

| implementer.md | State | How it runs | What crew checks |
|---|---|---|---|
| Stacked tasks: the parent moved, before hand-over | work within each `BaseChecked` step | crew | as "Check the base" above |
| Restack 1: run the rebase | `Restacking` | crew, in the worktree, after checking it's clean | the rebase applies; `git log <onto>..HEAD` holds only the task's commits |
| Restack 2: resolve conflicts | `ResolvingRestack` | side session, Sonnet (as today's restack session) | the return's head is pushed and on the new base |
| Restack 3: run the project's checks | work within `ResolvingRestack` only | the conflict's call | the agent's word. A clean rebase by crew runs no checks: CI on the PR runs them, which is a change from today |
| Restack 4: force-push with the lease | work within `Restacking` | crew, with the lease it recorded | origin has the rebased head |
| Restack 5: retarget, record the base, "Stacked on #" | `Retargeting`, or work within `Restacking` | crew: `gh pr edit --base`, the body's first line, `base` | the PR's base is the task's base |
| Restack 6: log, hand over | `HandingOver` | crew | as above |

### When you're blocked

| implementer.md | State | How it runs | What crew checks |
|---|---|---|---|
| 1. Ask with `crew ask` | the move `Asked(step, question)`, from any `Caller` step | the call returns a question; crew records it with `crew ask`'s code | the return has the question and no result |
| 2. Set needs-input | `Blocked` | crew: the status follows from the step | nothing more |
| 3. The answer comes back | `Blocked.Answered` | crew resumes the step the question stopped, with the answer in its prompt | an `answered` record on the question |

## The moves

One row per move, with the call the step it enters makes, if any. "Decides" is what picks this move over the step's others.

| Move | From → to | Call the entered step makes | It returns | Decides |
|---|---|---|---|---|
| dispatch | ready → `Implementing` | implementer, session (a new one), the task's model | `Return[Implemented]` | outside: `crew dispatch`'s checks (paused, slots, dependencies, go-ahead), from the ledger |
| dispatch a spike | ready → `Trying` | implementer, session (a new one), the task's model, with a deadline | `Return[Concluded]` | `kind` is spike |
| `Implementing.Implemented` | → `Exhaling` | implementer, session, `/simplify` | `Return[Exhaled]` | a result that passes crew's checks |
| `Asked` | any `Caller` step → `Blocked` | none: crew records the question | | a question in the return, not a result; or crew's own question to the lead at a retry limit. The observer's result isn't a `Return`, so it can't ask |
| `Exhaling.Skipped` | → `CheckingSize` | none | | `PRE_PR_REVIEW` is no |
| `Exhaling.Exhaled` | → `CheckingSize` | none | | a result that passes crew's checks |
| `Conflicted` | any `BaseChecked` step → `Resolving` | implementer, session | `Return[Resolved]` | crew's base check, as the step starts, finds a conflict |
| `CheckingSize.Under` | → `Observing` | casual-observer, side, Sonnet | `Observed` | size within `MAX_PR_LINES`, or 0, or a split answered already |
| `CheckingSize.Over` | → `ProposingSplit` | implementer, session | `Return[SplitPlan]` | size past `MAX_PR_LINES` |
| `ProposingSplit.Proposed` | → `SizeQuestion` | none: crew asks | | a plan that passes crew's checks |
| `SizeQuestion.Split` | → `SplitChosen` | none | | outside: the answer "split as proposed" |
| `SizeQuestion.ReviewAnyway` | → `Observing` | casual-observer, side, Sonnet | `Observed` | outside: either other answer |
| `Observing.Observed` | → `AddressingObserver` | implementer, session | `Return[Addressed]` | the observer's return decodes |
| `Observing.Skipped` | → `SecurityReviewing` | implementer, session, `/security-review`, when the risk is high | `Return[Recorded]` | `PRE_PR_REVIEW` is no |
| `AddressingObserver.Addressed` | → `SecurityReviewing` | implementer, session, `/security-review` | `Return[Recorded]` | every finding taken or declined |
| `SecurityReviewing.Skipped` | → `RecordingEvidence` | implementer, session | `Return[Recorded]` | the risk isn't high |
| `SecurityReviewing.Reviewed` | → `RecordingEvidence` | implementer, session | `Return[Recorded]` | a `security_review` record |
| `RecordingEvidence.Recorded` | → `OpeningPR` | implementer, session | `Return[PRText]` | evidence for every criterion; no `pr` yet, and `pr_mode` isn't none |
| `RecordingEvidence.NoPRToOpen` | → `HandingOver` | none | | evidence for every criterion; a `pr` already (a refused hand-over, a round, or a task that joined the machine with its PR open), or `pr_mode` none |
| `OpeningPR.Opened` | → `Reviewing` | implementer, session, `/pr-review` | `Return[Recorded]` | `AUTO_REVIEWS` above 0 and a PR to review |
| `OpeningPR.NoReview` | → `HandingOver` | none | | `AUTO_REVIEWS` is 0 |
| `Reviewing.Clean` | → `HandingOver` | none | | the review is clean (`AutomatedReview.Clean()`: the Claude reviewer reported, nothing fixed at must or should fix) |
| `Reviewing.Again` | → `Reviewing` | implementer, session | `Return[Recorded]` | not clean, and the pass has reviews left |
| `Reviewing.NotConverged` | → `PassQuestion` | none: crew posts the summary and asks | | not clean, and the pass has none left |
| `PassQuestion.ReviewAnyway` | → `Reviewing` | implementer, session | `Return[Recorded]` | outside: the answer |
| `PassQuestion.TakeIt` | → `HandingOver` | none | | outside: the answer |
| `PassQuestion.Split` | → `SplitChosen` | none | | outside: the answer |
| `HandingOver.HandedOver` | → `WithUser` | none | | `crew hand-over`'s checks pass, after crew has brought the PR body's Evidence up to date |
| `HandingOver.RefusedEvidence` | → `RecordingEvidence` | implementer, session, with the refusal | `Return[Recorded]` | they refuse the evidence |
| `HandingOver.RefusedReview` | → `Reviewing` | implementer, session, `/pr-review`, with the refusal | `Return[Recorded]` | automated review hasn't run, or no longer covers the branch |
| `HandingOver.RefusedSecurity` | → `SecurityReviewing` | implementer, session, `/security-review`, with the refusal | `Return[Recorded]` | the hand-over raised the risk to high |
| `WithUser.Conflict` | → `MergingBase` | none: crew merges | | outside: GitHub says the PR conflicts (`mergeable`), the task isn't stacked |
| `WithUser.CIRed` | → `FixingCI` | implementer, session | `Return[CIExplained]` | outside: GitHub's checks are red (`ci_state`, then `crew ci-fix`'s read) |
| `WithUser.Comments` | → `Answering` | implementer, session | `Return[Answered]` | outside: a review round from GitHub or the lead (`crew review`) |
| `WithUser.ReviewAsked` | → `Reviewing` | implementer, session | `Return[Recorded]` | outside: the user's comment asking for one |
| `WithUser.ParentMoved` | → `Restacking` | none: crew rebases | | outside: the parent's branch moved or merged (`restackReason`, from git) |
| `WithUser.BaseChanged` | → `Retargeting` | none: crew retargets | | outside: the task's base differs from the PR's (`retargetReason`) |
| `withPR.Merged` | → `Delivered` | none | | outside: GitHub says merged (`pr_state`, from `crew sync`) |
| `once.Abandon` | → `Abandoned` | none | | outside: the lead abandons the task |
| `MergingBase.Clean` | → `HandingOver` | none | | the merge has no conflict |
| `MergingBase.Conflicted` | → `Resolving` | implementer, session | `Return[Resolved]` | it has one |
| `FixingCI.Explained` | → `HandingOver` | none: crew posts the CI comment, and reruns the failed jobs once when the branch didn't cause it | | a return that passes crew's checks |
| `Answering.Answered` | → `HandingOver` | none: crew posts the replies when `REPLY_TO_THREADS` is yes | | a return that passes crew's checks |
| `Restacking.Clean` | → `HandingOver` | none | | the rebase applied |
| `Restacking.Conflicted` | → `ResolvingRestack` | implementer, side session, Sonnet | `Return[Resolved]` | it didn't |
| `ResolvingRestack.Resolved` | → `HandingOver` | none | | the head is pushed and on the new base |
| `Retargeting.Retargeted` | → `HandingOver` | none | | `gh pr edit --base` succeeded |
| `Resolving.Resolved` | → its `Then` | that step's call | that step's return | the head is pushed and on the base |
| `Blocked.Answered` | → its `Then` | that step's call, in the session `sessionFor` picks (a side step's is fresh), with the question and the answer in its prompt | that step's return | outside: an `answered` record |
| `Trying.Concluded` | → `Delivered` | none | | the return has a conclusion; nothing pushed |

Outside moves make no call of their own: crew reads the ledger (an answer, an abandon, a dispatch), GitHub through `crew sync` (a merge, red CI, a conflict, comments) or git (a parent that moved). A pause makes no move at all: it stops calls, and the step stays as it was.

No move is started by the worker or by a hook. The worker's crew commands that remain (`crew ask` is gone, replaced by the return; `crew propose`, `crew evidence`, `crew outcome`, `crew react`, `crew decide`) write records a step's checks read, but none of them moves the task.

## Sessions today, and what each becomes

Every way crew starts, resumes, interrupts or stops a worker session, from the callers of `launchSession`, `relaunch`, `stopJobs`, `stopCrewJobs` and `removeSession`, and from `pauseHook` and `markInterrupted`.

| Today | Where | Becomes |
|---|---|---|
| dispatch, a spike's included: a fresh session with the first-run prompt | `cmdDispatch` → `launchSession` (cmd_dispatch.go) | the move dispatch: `Implementing`'s call, fresh, with an ID crew chose. A spike's: `Trying`'s, where today the worker branches at first-run step 3 |
| followup with a note from the lead | `followup` → `relaunch` | not a move. The note goes into the prompt of the step's next call, and the `followed_up` record crew writes today gains the note's text. When the task is in `WithUser` the note is a round from the lead: `WithUser.Comments`, as `crew review` is. When it's `Blocked`, an answer comes through `crew answer`, not a note |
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
| a split answer | the answer, then followup | `SizeQuestion` and `PassQuestion`'s moves |
| a pause | `pause` → `markPaused` (busy sessions `interrupted`), `waitForTurnsToEnd`, then `stopSessions` → `stopJobs`; with `--force`, no wait, and `endBackgroundWork` | drivers start no call while the mark is there; a running call gets `WRAP_UP_SECONDS` (none with `--force`), then its driver, which reads the pause mark while it waits, ends it (SIGTERM to the call's process group). A call whose driver died is ended by the next driver, which a pause doesn't stop from doing that (see [Stops partway](#stops-partway)). Its `call_ended` says `cut_short` |
| the pause hook | `pauseHook`, a PostToolUse hook in worker settings | stays, only to tell a running call to wrap up. It no longer marks anything: see [Other hooks](#other-hooks) |
| the `interrupted` key | `pauseHook` sets it through `markInterrupted`; `markPaused` and `stopSessions` set it too | goes: `call_ended` with `cut_short` replaces it |
| stand-down and host down | `standDown`, `hostDown` → `stopCrewJobs` | stop every driver on this host (SIGTERM to the pid in each held lock's file that says `drive`), and each driver ends its call first; then end each call whose driver had died, as the next driver would. A call that won't stop fails the stand-down before the services go off, so the next tick tries again, as `standDown` does today. A lock `crew attach` holds is the user's, at their terminal: stand-down leaves it, as `stopProcessesIn` leaves a process with a terminal, and says so. Each call's `call_ended` says `cut_short`. The host that takes over sees calls named for another host, and runs them again fresh |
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
| needs-input | `status` record, from the worker or tick's "waiting on you" | worked out: `Blocked`, `SizeQuestion`, `PassQuestion`, `SplitChosen` |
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
| `pr_mode` | the worker | front matter, the brief's | `RecordingEvidence.NoPRToOpen` when none, so `OpeningPR` never runs; `gh pr ready` at the first hand-over |
| `auto_review` | the worker, through `crew config` | front matter, the lead's | the reviews a pass may run (`AUTO_REVIEWS`): `Reviewing.Again` or `NotConverged`, `OpeningPR.NoReview` |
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
| `pr` | everything after the PR | front matter, written by crew at `OpeningPR` (today the worker sets it) | the `withPR` steps; which move leaves `RecordingEvidence` |
| `pr_state` | `tickTask`, `crew sync` | front matter, `crew sync`'s read of GitHub | `Merged` |
| `pr_base` | `retargetReason` | front matter, `crew sync`'s read | `BaseChanged` |
| `ci_state` | `tickTask` (`crew ci-fix`) | front matter, `crew sync`'s read | `CIRed` |
| CI rounds the branch caused | `tickTask` (`CIFailures`, `CIFixes`) and `crew ci-fix`'s limit | the round records goal 002 adds, marked not-the-branch by `crew ci-summary`'s code, which crew runs from the return's `BranchCaused` | `CIRed`, or `crew ci-fix`'s question to the user past the limit, as today |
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
| evidence | `crew hand-over` | `evidence` records (goal 002) | `RecordingEvidence`'s moves, `HandingOver` |
| user checks | `crew hand-over` | `user_check` records | the same |
| automated reviews, findings, outcomes | `crew hand-over`, the worker | `automated_review`, `finding`, `outcome` records | `Reviewing`'s moves |
| security review | `crew hand-over` | `security_review` records | `SecurityReviewing.Reviewed`, `HandingOver` |

### Liveness

| Fact | Read today | In the design |
|---|---|---|
| a worker is busy (`busy()`: working and mid-turn, or waiting) | `claude agents --json` | a `called` record with no `call_ended`, whose run file has no return yet and whose driver lock is held |
| its turn ended (`turn_duration`) | the transcript | the return in the run file |
| it waits on background work (`readBackground`) | the transcript's task notifications | not read: a call returns only when its work is done (L5) |
| quiet for `stallAfter` | the transcript | goes with the nudge. A call past its step's deadline is ended and run again once |
| resume or fresh (`coldResume`: idle past `cacheLife` with 100k+ of context) | `claude agents` and the transcript | the last `call_ended`'s time and its `Context`: the last request's, read from the transcript as `coldResume` does, since `-p`'s `usage` may be the run's total (L1) |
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
	Why   string `json:"why,omitempty"`   // a refusal's reason, for the step it sends back to
	// OldPath: written by today's commands for a task still on the old path. No
	// driver makes a call for a task whose newest record has it: a with-user one
	// is adopted first (Migration plan, R3).
	// The machine's own records leave it out.
	OldPath bool `json:"old_path,omitempty"`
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
	Agent       string `json:"agent"`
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
	Outcome string          `json:"outcome"` // returned, refused, cut_short, failed, timed_out
	Why     string          `json:"why,omitempty"`
	Turns   int             `json:"turns"`
	Context int             `json:"context"` // input tokens of its last request, from the transcript
	Usage   claudeUsage     `json:"usage"`   // crew costs' own type, and its weights
	CostUSD float64         `json:"cost_usd"`
	Result  json.RawMessage `json:"result,omitempty"` // the return, once crew's checks pass
}
```

What each gives:

- **The step a task is in:** its newest `stepped` record. **Since when:** that record's `at`. `crew status` shows both, with the call running if there is one ("reviewing, review 2, call running 6 min") — 220's objective.
- **Every session and call each step made:** the `called` records whose `step` is that step's `stepped` ID. A session is on record before it starts (item 13). Subagents a call runs (the reviewer inside `/pr-review`, `/simplify`'s agents) have their transcripts under the session's `subagents` folder; if L8 finds `-p`'s own `usage` leaves them out, crew reads them after the call ends and adds their usage to the `call_ended`'s, by the `toolUseId` the `.meta.json` names.
- **Costs per step:** the `call_ended` records of the step's calls, with the same weights `crew costs` uses — 076's objective, and what 075 compares against value.
- **What a step yielded:** the records its work wrote (findings, outcomes, evidence), and the return kept in its `call_ended`. The exhale's and the observer's raised and taken come from `Exhaled` and `Addressed` there, after crew's checks have held them to the commits: 083's objective.

### A worked example

Task `301-example` (risk low, pre-PR review on, `AUTO_REVIEWS` 2, `pr_mode` ready, `REPLY_TO_THREADS` yes), through its first run and one review round. Each line is a record in `301-example.records.jsonl`, shortened: `id` and `by` left out, times in UTC.

```jsonl
{"at":"09:00","status":{"to":"ready"}}
{"at":"09:02","stepped":{"step":"implementing","move":"dispatch"}}                        # s1
{"at":"09:02","called":{"call":"c1","step":"s1","agent":"implementer","session":"7f3a…","fresh":true,"worker":true,"model":"opus","host":"tower"}}
{"at":"09:41","call_ended":{"call":"c1","outcome":"returned","turns":96,"context":131000,"cost_usd":4.10}}
{"at":"09:41","stepped":{"step":"exhaling","move":"Implemented"}}                         # s2
{"at":"09:41","called":{"call":"c2","step":"s2","agent":"implementer","session":"7f3a…","worker":true,"model":"opus","host":"tower"}}
{"at":"09:48","call_ended":{"call":"c2","outcome":"returned","turns":9,"cost_usd":0.61}}
{"at":"09:48","stepped":{"step":"checking-size","move":"Exhaled"}}                        # s3
{"at":"09:48","stepped":{"step":"observing","move":"Under"}}                              # s4
{"at":"09:48","called":{"call":"c3","step":"s4","agent":"casual-observer","session":"a91c…","fresh":true,"model":"sonnet","host":"tower"}}
{"at":"09:51","call_ended":{"call":"c3","outcome":"returned","turns":14,"cost_usd":0.12}}
{"at":"09:51","stepped":{"step":"addressing-observer","move":"Observed"}}                 # s5
{"at":"09:51","called":{"call":"c4","step":"s5","session":"7f3a…","worker":true, …}}
{"at":"09:58","call_ended":{"call":"c4","outcome":"returned", …}}
{"at":"09:58","stepped":{"step":"security-reviewing","move":"Addressed"}}                 # s6
{"at":"09:58","stepped":{"step":"recording-evidence","move":"Skipped"}}                   # s7
{"at":"09:58","called":{"call":"c5","step":"s7","session":"7f3a…","worker":true, …}}
{"at":"10:09","evidence":{"criterion":1,"commit":"4be21c0", …}}                           # the worker's, through crew evidence
{"at":"10:09","evidence":{"criterion":2,"commit":"4be21c0", …}}
{"at":"10:10","call_ended":{"call":"c5","outcome":"returned", …}}
{"at":"10:10","stepped":{"step":"opening-pr","move":"Recorded"}}                          # s8
{"at":"10:10","called":{"call":"c6","step":"s8","session":"7f3a…","worker":true, …}}
{"at":"10:11","call_ended":{"call":"c6","outcome":"returned", …}}                         # crew opens the PR, sets pr
{"at":"10:11","stepped":{"step":"reviewing","move":"Opened","data":{"Review":1}}}         # s9
{"at":"10:11","called":{"call":"c7","step":"s9","session":"7f3a…","worker":true, …}}
{"at":"10:30","automated_review":{"number":1, …}}                                         # the pr-review skill's
{"at":"10:30","finding":{"review":1,"n":1,"severity":"should fix", …}}
{"at":"10:36","outcome":{"finding":"1.1","outcome":"fixed in 9d0e5a1"}}
{"at":"10:37","evidence":{"criterion":1,"commit":"9d0e5a1", …}}                           # rerun after the fix
{"at":"10:37","evidence":{"criterion":2,"commit":"9d0e5a1", …}}
{"at":"10:38","call_ended":{"call":"c7","outcome":"returned", …}}
{"at":"10:38","stepped":{"step":"reviewing","move":"Again","data":{"Review":2}}}          # s10
{"at":"10:38","called":{"call":"c8","step":"s10","session":"7f3a…","worker":true, …}}
{"at":"10:52","automated_review":{"number":2, …}}                                         # no findings fixed
{"at":"10:53","call_ended":{"call":"c8","outcome":"returned","context":142000, …}}        # crew posts the summary
{"at":"10:53","stepped":{"step":"handing-over","move":"Clean"}}                           # s11
{"at":"10:53","stepped":{"step":"with-user","move":"HandedOver"}}                         # s12; crew ran gh pr ready
```

That afternoon the user leaves two comments, and `crew feedback` records round 1.

```jsonl
{"at":"14:20","round":{"n":1,"comments":["c-881","c-882"], …}}                            # goal 002's round record
{"at":"14:21","stepped":{"step":"answering","move":"Comments","round":1}}                 # s13; crew reacted 👀
{"at":"14:21","called":{"call":"c9","step":"s13","session":"b2d4…","fresh":true,"worker":true, …}}  # cold: see below
{"at":"14:31","evidence":{"criterion":1,"commit":"e27f9b3", …}}                           # the change moved the head
{"at":"14:31","evidence":{"criterion":2,"commit":"e27f9b3", …}}
{"at":"14:33","call_ended":{"call":"c9","outcome":"returned", …}}                         # crew posts the two replies
{"at":"14:33","stepped":{"step":"handing-over","move":"Answered","round":1}}              # s14
{"at":"14:33","stepped":{"step":"with-user","move":"HandedOver"}}                         # s15
```

From these records alone:

- At 10:20 the task was "reviewing, review 1, since 10:11, call c7 running".
- Its first run made 8 calls in 2 sessions, 7 of them in the worker's. The two reviews cost c7 and c8.
- Round 1 was sent at 14:21 (the `stepped` record that names it) and done at 14:33.
- c9 started a fresh worker session, by `sessionFor`'s cold rule: the last call ended 3 h 28 min earlier, past `cacheLife`, with 142k of context at its last request.

## What crew checks of a result

One row per step that makes a call, and one for the rest. "Checks" is what crew sees for itself; "on the agent's word" is what it can't, and why.

| Step | crew checks | On the agent's word, and why |
|---|---|---|
| every call | the return decodes into its type; exactly one of result and question; the worktree is clean; every commit it names is on origin | |
| `Implementing` | the head the return names is origin's; for a fix, a test commit before the fix commit | that the pinned tests passed and the fix's test failed first, and that the project's checks pass: what they are and how to run them is the project's AGENTS.md, which crew doesn't parse. CI checks the PR later. Reading, setup and the plan leave nothing to check |
| `Exhaling` | clean and pushed; `Taken` > 0 means a new commit | `Raised` and `Kept`: `/simplify`'s changes that were reverted leave no trace |
| `ProposingSplit` | each piece's commits are on the branch; the pieces cover the branch's commits | that each piece is one concern: judgment |
| `Observing` | the return decodes | the findings: they're the observer's reading |
| `AddressingObserver` | each finding is taken or declined; a taken one moved the head | that a declined finding's reason is right: the user reads the reasons in the PR |
| `SecurityReviewing` | a `security_review` record | its content |
| `RecordingEvidence` | an `evidence` record per criterion, naming a commit on the branch; a user check only where a `user_check` record allows one | that the output is what the command printed: crew doesn't rerun checks. The PR shows the output for the user to judge |
| `OpeningPR` | each field present | the text: crew assembles the body around it |
| `Reviewing` | a new `automated_review` for this pass, and whether the Claude reviewer reported; every finding has an `outcome`; a "fixed in" commit is on the branch, and the evidence names the new head | that a fix fixes its finding; the next review reads it |
| `FixingCI` | a fix moved the head, and the evidence names it; after a rerun, the checks' state from GitHub | `BranchCaused`: the diagnosis is judgment. A wrong "not the branch" costs one rerun, and CI fails again, so it can't hide a defect |
| `Answering` | a reply for every comment in the round, or none when `REPLY_TO_THREADS` is off; if the head moved, the evidence names it | that each reply is right; `crew react` 🚀 sent as work started |
| `Resolving`, `ResolvingRestack` | the head is on the base and pushed; no conflict markers in the diff | that the resolution keeps both sides' behaviour: the evidence rerun and CI check it |
| `Trying` | nothing pushed; the worktree clean; a conclusion | the report and the conclusion: a spike's answer is its judgment |
| no call: crew's own (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver`) and the waits (`WithUser`, `SizeQuestion`, `PassQuestion`, `Blocked`, `SplitChosen`); `Delivered` and `Abandoned` end the task | no agent's result: crew reads what its own git and GitHub work did, and a wait reads the record that ends it | nothing |

A return that fails a check isn't a move. crew records `call_ended` with `refused` and the reason, and calls again in the same session: "Your last call returned X, but Y. Do Z, then return." After three refused returns in a step (`called` records since its `stepped`), crew asks the lead instead, and the task is `Blocked` with the step as its `Then`. Each refused hand-over enters a new step and so restarts that count, so crew counts them apart: the `stepped` records out of `HandingOver` with a `Refused…` move since the last `HandedOver` or answered question. At the third, crew makes the refusal's move as usual, then asks the lead from the step it leads to, before that step's call: `Asked(RecordingEvidence{}, q)` for an evidence refusal. The answer resumes that step, with the refusal and the answer in its prompt, and starts the count again. 078 found background workers act well on a refusal: none of about 100 refused calls was retried as it was, and none ended the turn.

## Stops partway

For each kind of move, what happens when the call or crew stops partway (a pause, a crash, a usage limit), and how crew carries on so the move happens once.

The driver commits twice for each call: `called`, before the process starts; then, after the call and the step's own work on GitHub, `call_ended`, the records of that work and the next `stepped`, together. A tick that finds a task whose newest `called` has no `call_ended` looks at its run file:

| What the tick finds | What it means | What crew does |
|---|---|---|
| a return in the run file | the call ended; crew stopped before it committed the move | reads it and makes the move, work and all |
| no return, the driver lock held | the call is running, and its driver waits for it | nothing |
| no return, the lock free | the driver died, and its call died with it or still runs | a new driver, holding the lock, ends what still runs in the task's worktree with `stopProcessesIn`, as `pause --force` and `crew cleanup` do: it finds the call by its working directory (L11), so it needs no pid, and the call has no terminal for it to skip. `stopProcessesIn` grows a result: what still runs after its SIGKILL, or that it couldn't list the processes. While anything does, the driver records nothing and starts no call: it exits, and the next tick tries again. Once nothing runs there, `call_ended` `cut_short`; the step's call runs again, resuming the same session with "your last call was cut short; carry on from the branch and the task file" |
| `is_error` with a usage limit | the call hit a limit | `call_ended` `failed`, with the time the limit lifts if the return says it; no call starts for the project until then |
| a `called` from another host | the task moved here | `call_ended` `cut_short`, by this host; the next call is fresh |

So a call outlives its driver by one tick at most, and only one call runs a task at a time: a new driver ends the old call before it starts another. The tick starts that driver even while the project is paused; it ends the call and starts none.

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
| the records | a move's records, its `call_ended` and its `stepped` are one commit, written together or not at all |

Per kind of move:

| Moves | Pause | Crash of the call | Crash of crew | Usage limit |
|---|---|---|---|---|
| a worker call (`Implementing`, `Exhaling`, `AddressingObserver`, `SecurityReviewing`, `RecordingEvidence`, `OpeningPR`, `Reviewing`, `FixingCI`, `Answering`, `ProposingSplit`, `Resolving`, `Trying`) | the pause hook asks the call to wrap up; after `WRAP_UP_SECONDS` crew ends it: `cut_short`; after the resume the same step's call runs again in the same session | `cut_short`, then the same | the next tick reads the run file | `failed`, the step waits for the limit, then the same |
| a side call (`Observing`, `ResolvingRestack`) | the same, but a cut-short side call simply runs again fresh: the observer is cheap (58k weighted median), and a restack's conflict starts again from origin | the same | the same | the same |
| crew's own (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver`) | crew finishes the move it's making: none waits on a model, and each takes seconds | | the next driver makes the move again: each starts from origin and the records | |
| outside moves (dispatch, answer, merge, abandon, round) | dispatch waits; the rest are recorded and made after the resume | | the record that triggers them is still there, so the next tick sees it again | |

A merge or abandon while a call runs: the driver, which reads the ledger while it waits, ends the call (`cut_short`) and makes the move; if the driver had died, the next one does. An abandoned task's call isn't resumed.

## Migration plan

The goal's items in dispatch order. It waits on goal 002, whose records (rounds, reviews, evidence, questions) the steps' checks read. Sizes are rough, against `MAX_PR_LINES` (1000). Every merge leaves main releasable: each item is used by crew the moment it merges, or writes records crew already reads in every case.

| # | Item | Objective | Size | Migrations |
|---|---|---|---|---|
| 1 | Clean restacks by crew | a clean restack or retarget runs no model session: crew rebases, pushes with the lease, retargets and sets `base`. A conflict still starts today's fresh Sonnet restack session (167, review-plan item 5) | ~600 | none: `restack_sent` and `retarget_sent` keep their meaning |
| 2 | Spike: `claude -p` for worker calls | run L1 to L5 and L11 below, one real call each, and say whether the call runner works as designed | no PR | none |
| 3 | The call runner | crew runs an agent call with `claude -p`, a schema made from a Go type, a run file, and `called` and `call_ended` records. A restack's conflict is its first call, a fresh Sonnet call that isn't the worker's session, so the fresh pick-up after a restack goes | ~700 | none: new records, written and read by the same code |
| 4 | Steps on record | the `worker` package's step types, their names and `load`; today's commands write a `stepped` record where they already know the step (dispatch, ask, hand-over, followup, restack), and `crew status` shows the step and since when (220) | ~900 | M1: give each task in flight a `stepped` record from its status history |
| 5 | Costs per step | `crew costs` and `crew stats` group `call_ended` usage by step (076, 075) | ~400 | none |
| 6a | Rounds through the machine: conflicts and CI | `crew drive`, and its adoption of a task on the old path; `WithUser`'s `Conflict` and `CIRed` moves, `MergingBase`, `FixingCI`, `HandingOver` with its refresh of the PR body's Evidence, the retry limit, stops partway | ~900 | none |
| 6b | Rounds through the machine: comments and review requests | `Answering`, `Reviewing` for a requested pass, `RecordingEvidence.NoPRToOpen`; crew posts replies (tagged per comment, so a second run posts none) and summaries | ~800 | none |
| 7a | The first run through the machine, to the PR | `Implementing` to `OpeningPR` as calls and crew's steps; `crew dispatch` starts a driver; the implementer's profile splits into per-step prompts (review-plan item 20) | ~1000: it may split at the observer | none |
| 7b | The first run: automated review and hand-over | `Reviewing`'s pass, `PassQuestion`, the first `HandingOver` and `gh pr ready` | ~700 | none |
| 7c | Spikes through the machine | `Trying` and its conclusion | ~300 | none |
| 8 | Retire the old path | `crew nudge`, `stalled`, followup's resume path, `markInterrupted`, and the keys [Keys and other facts](#keys-and-other-facts) marks retired go | ~700, mostly deletion | M2: drop the retired keys from every task |
| 9 | The rules | ARCHITECTURE.md's principles, Sessions, Main flows and Assumptions, CLAUDE.md and LEDGER.md say what the machine does, where earlier items left them | docs only | none |

Each item adds the moves it makes, with their rows in the moves' table test, so no type waits unused for a later PR.

### Releases

| Release | Items | Migrations |
|---|---|---|
| R1 | 1 | none |
| R2 | 3, 4 | M1 |
| R3 | 5, 6a, 6b | none |
| R4 | 7a, 7b, 7c | none |
| R5 | 8, 9 | M2 |

Each item's docs go in its own PR, as CLAUDE.md asks; item 9 sweeps what's left. A cost saving goes out as soon as it's ready (project memory): R1 is clean restacks alone, and R2 carries the end of the fresh pick-ups after a restack.

### Tasks in flight at each release

- **R1:** nothing changes for a task in flight. A restack due after the upgrade runs the new way; one already sent finishes its old session.
- **R2:** M1 writes one `stepped` record per task in flight, from its newest status: working → `implementing`, needs-input → `blocked`, pr-open → `with-user`, addressing-feedback → `answering`. M1's records, and those today's commands write (item 4), carry `old_path`. No driver makes a call for a task whose newest `stepped` record has it: a task on the old path is shown, never driven, until it's adopted (R3). Run twice, the second run finds every task has one. A restack conflict already running finishes as today's `--bg` session.
- **R3:** rounds start through the driver, no longer through followup. The driver adopts each task whose newest record is `with-user` with `old_path`. Its worker has handed over, but its `--bg` turn may still be going on (`gh pr ready`, then its report), so the tick starts a driver for it, which waits while the session is busy (today's `busy()`, from `claude agents --json`), then stops its job and writes `with-user` again without `old_path`. The task's next round then resumes that session with `claude -p --resume` (L3). A task mid-round finishes the round the old way; its hand-over writes `with-user` with `old_path`, like every record of a task on the old path, and is adopted the same way.
- **R4:** a task dispatched before R4 runs its first run the old way to its hand-over, then is adopted at `WithUser`. Dispatch now writes `implementing` without `old_path`, so one dispatched after runs the machine's first run.
- **R5:** M2 refuses while any task is still on the old path (its newest `stepped` record has `old_path`), naming each, so nothing is lost: the lead lets it reach its hand-over, where the driver adopts it, or restarts it. Once none is, it drops the retired keys. Run twice, the second run finds none.

So the old path lives for two releases, R3 and R4, with an end date: R5's migration, which can't run while anything still needs it.

### Parked drafts

| Draft | Its objective | In the design |
|---|---|---|
| 082 task session records | record every session and subagent as it starts | taken in by item 3: `called` is written before a session starts. Subagents aren't seen as they start without hooks; crew reads them from the transcript when the call ends and adds them to `call_ended` |
| 079 worker step records | the step of each session, from hooks and commands | dropped: it rests on hooks. `stepped` records replace it (item 4) |
| 080 brief review records | brief reviews recorded per task | left: brief reviews are the lead's, outside the worker machine. When the lead's brief review runs as a call, it can use the runner's records |
| 081 worker step order | hold the review steps to their order, with a size check crew runs | taken in: the order is the moves' types, and `CheckingSize` is crew's (items 4 and 7a) |
| 083 review count records | raised and taken counts in records, not wording | taken in: `Exhaled` and `Addressed` carry them, checked against commits; reviews' counts come from goal 002's finding and outcome records |
| 076 step cost records | per-step cost per finished task | taken in by item 5, from `call_ended` grouped by `stepped` |
| 075 step cost table | `crew stats` per-step cost against value, before and after a date | taken in by item 5, for the steps that run as calls: rounds from R3, the first run from R4. Before that there are no `call_ended` records; the "before" side is dropped, or estimated from transcripts as 077 and 078 did |
| 220 status shows worker step | `crew status` shows the step | taken in by item 4, from `stepped` |
| 227 round step records | steps of rounds, restacks and fresh sessions, by kind | taken in: the round steps are their own types (`MergingBase`, `FixingCI`, `Answering`, `Restacking`), and `called` says fresh or resumed |

### 167 and the review plan

| Item | In the design |
|---|---|
| 167 crew does clean restacks | taken in as item 1. It needs no runner, since a clean restack makes no call, so it doesn't wait on the rest |
| review-plan 5: a clean restack starts no model session | the same: item 1 |
| review-plan 12: the multi-machine crew | left: it needs its own intake. The design doesn't stand in its way: a call records its host, and nothing assumes a step runs where the last one did |
| review-plan 13: one write per transition; a session on record before it starts | taken in: a move's records and its `stepped` go in one commit, and `called` comes before the process. Item 13's other half, every other command's writes, stays its own |
| review-plan 14: the legal status transitions in one place | replaced for tasks the machine holds: the moves are those transitions, and the compiler holds them. Item 14 still covers the lead's statuses (draft, ready, abandoned) |
| review-plan 15: roles and authority | left: it needs its own intake. The machine already keeps a worker from clearing its own gates, since crew checks results and makes the moves |
| review-plan 16: the tick calls its steps and hears what they did | replaced for workers: the driver calls each step in-process and reads its result. Tick still starts drivers as processes, as CLAUDE.md asks; item 16 still covers the tick's other steps |
| review-plan 20: the implementer loads each procedure when its phase begins | taken in by item 7a: each call's prompt carries its step's procedure |

## Rules and assumptions

### Rules the design changes

| Rule | Where | Change |
|---|---|---|
| Principle 10, small and quiet: "One process stays up while the crew is idle, and it's Claude Code's" | ARCHITECTURE.md | idle, no process of the workers' runs (goal leads keep `--bg`, and Claude Code's daemon with it); while a task has a move to make, its `crew drive` process runs. Plain crew commands still coordinate; agents still don't supervise agents. Isaac accepted relaxing it (2026-12-02) |
| Principle 3, work has identity, sessions are disposable | ARCHITECTURE.md | kept, and stronger: every step can start fresh from the records and the branch. Its "A task file records how to reach its worker (`worker_session`, `worker_job`, `worker_name`)" changes: the `called` records do |
| Principle 1: "the PRs workers open", what "a worker edits" | ARCHITECTURE.md | crew opens the PR and writes its body; the worker still edits only the task's branch |
| Principle 2: "Task files hold … the worker's identifiers" | ARCHITECTURE.md | records hold them; the keys are retired (M2) |
| Principle 5: "`MAX_WORKERS` limits concurrent sessions" | ARCHITECTURE.md | it limits tasks with a call running |
| Principle 6: what workers may do on GitHub | ARCHITECTURE.md | the shorter list in the CLAUDE.md row below |
| Sessions, `crew tick`, Pausing, Worker first run, Review feedback, Stacked tasks | ARCHITECTURE.md, How it's built and Main flows | rewritten for the driver and the steps |
| "`crew tick` only runs other `crew` commands" | CLAUDE.md | kept: tick starts `crew drive` |
| "`syscall.Exec` (`crew attach`, `crew lead`)" | CLAUDE.md | `crew attach` runs `claude` as a child, to hold and release the task |
| Stacks: "`crew restack` only starts a fresh worker on Sonnet…", "The worker pushes, retargets its PR and sets `base` last", "The restack note and … `implementer.md` must say the same" | CLAUDE.md | crew rebases, pushes, retargets and sets `base`; a conflict is a fresh Sonnet call; the restack note goes, and its `tests/guard.sh` check with it |
| "What workers may do on GitHub is spelled out in `implementer.md`" | CLAUDE.md, `config/worker-settings.json` | the list shrinks: crew opens the PR, edits its body, marks it ready, posts summaries and replies, and reruns CI. The worker keeps push, force-push with lease (for its own rebase in `Resolving`), `gh pr view`/`diff`/`checks`, `gh run view`, `crew react` and `crew evidence` |
| `Status` values | LEDGER.md | the same values; for a task in the machine they're worked out from `stepped` records, and LEDGER.md says which step gives which |
| front-matter keys | LEDGER.md, `templates/task.md` | retired: those [Keys and other facts](#keys-and-other-facts) marks so. None added |
| The pause | ARCHITECTURE.md, Pausing | the pause stops calls, not sessions; `interrupted` goes |
| MAX_WORKERS is a soft limit | project memory | kept: counted from running calls, at dispatch only |

### Other hooks

| Hook | Stays? | Why |
|---|---|---|
| `crew-guard` (PreToolUse on Edit/Write) | stays | it keeps edits in the worktree; it's safety, not a step |
| `crew commit --hook` (PostToolUse) | stays | it commits ledger edits an agent makes (evidence, outcomes, proposals) so they reach the private remote; it observes no step |
| `crew memory --hook` (SessionStart) | stays | it loads project memory into a session: context, not a step. It fires in `-p` (Assumptions, hooks) |
| the pause hook (PostToolUse) | stays, smaller | it tells a running call to wrap up, which saves the work a hard stop would lose. It no longer marks `interrupted`: `call_ended` says the call was cut short |
| `crew lead --hook` | out of scope | the lead's |

### Claude Code behaviour it relies on

| Behaviour | Checked |
|---|---|
| `claude -p` prints the final message on stdout; `--agent` works with it | checked: Assumptions, "launch options and settings" (`claude -p --agent reviewer`) |
| `--permission-mode auto` works for `claude -p` | checked: Assumptions, "launch options and settings" |
| SessionStart hooks fire in `claude -p` | checked: Assumptions, "hooks" |
| a `-p` reply is written to the transcript with `entrypoint` `sdk-cli`; subagents' transcripts sit under `subagents/` with their `toolUseId` | checked: Assumptions, "transcripts" |
| a resume within an hour reads the cache, so a same-session call costs about 18k weighted | checked by 077 (146 resumes within an hour, 145 read the cache), and measured again below |
| a session keeps its system prompt across resumes | checked: Assumptions, "background sessions" (for `--bg`; L3 checks `-p`) |
| a background worker acts on a refusal rather than retrying blindly | checked by 078 (about 100 refusals in worker transcripts: none retried as it was, none ended the turn) |
| a process a tick started outlives the tick | checked: Assumptions, "systemd and launchd" |
| L1: `--output-format json` gives `structured_output`, `session_id`, `is_error`, `subtype`, `num_turns`, `usage`, `total_cost_usd`, and whether `usage` is the last request's or the run's total | to check live |
| L2: `--json-schema` holds the final result to the schema, and what comes back when the agent can't meet it | to check live |
| L3: `claude -p --resume <id>` continues that session in place (no fork), keeps its agent, settings and system prompt, and works on a session started with `--bg` | to check live |
| L4: `--session-id <uuid>` starts a fresh session with that ID | to check live |
| L5: a `-p` call returns only once its subagents and background commands are done, or what it returns if they're still running (51% of worker turns today end with background work running) | to check live; 131 answered it only for `--bg` |
| L6: whether `claude agents` lists `-p` sessions | to check live |
| L7: PostToolUse hooks fire in `-p` (the pause hook, `crew commit --hook`) | to check live |
| L8: skills (`/pr-review`, `/simplify`, `/security-review`) run in `-p`, and whether `-p`'s `usage` and `total_cost_usd` include subagents | to check live |
| L9: SIGTERM to a `-p` run leaves its transcript resumable | to check live |
| L10: what a `-p` run returns at a usage limit | to check live |
| L11: a `claude -p` process keeps the worktree as its own working directory whatever its Bash tool `cd`s to, so `stopProcessesIn` finds it | to check live |

L1 to L5 and L11 decide whether the design works as written; the goal's item 2 is a spike that runs them, one real call each. L6 to L10 change details (attach, the pause, retries).

## Measurements

Read from this machine's worker transcripts (goal leads left out) and its ledger, 2026-11-02 to 2026-12-01 (30 days, nothing after), with read-only scripts. Tokens are weighted as `crew costs` and 077 weigh them: input 1, cache write 2, cache read 0.1, output 5.

| What | Today | Expected |
|---|---|---|
| fresh worker sessions | 486 for 343 tasks (1.42 a task): 344 dispatches, 98 "picking up", 44 restacks | 344 dispatches and 76 picking up (the 22 after a restack go); 7 restack sessions (only the conflicts) |
| fresh sessions after a restack | 22 (`followup (fresh: its last session only ran a restack)`) | none: a conflict call isn't the worker's session. About 9M weighted saved (22 × 405k, 077's median for a fresh pick-up) |
| restack sessions | 44: 7 hit a conflict, 37 clean. 5.20M weighted, median 98k; the clean ones 3.76M | 7 fresh Sonnet calls; 3.76M saved, 0.2% of worker spend |
| resumes of a worker session by crew | 485: 259 notes, 170 rounds, 50 nudges, 6 carry-ons | notes and rounds the same; the 50 nudges become re-calls after a refused return, which should be rarer: 078 found 4 real refusals in 108 hand-overs |
| calls in a first run | 1 session, resumed by crew only to nudge or carry on | 6 to 7 calls in the worker's session (implement, exhale, observer findings, evidence, PR text, 1 to 2 reviews), plus a side call for the observer |
| cost of a same-session call's boundary | first request after a warm resume: median 18.2k weighted, p75 23.6k, context median 136k (386 resumes within an hour; 93 later, cold) | 5 to 6 boundaries in a first run, one before each call after the first: 91k to 109k, about 3% of the median task (3.48M weighted, p75 5.98M) |
| requests that run a deterministic command crew would run itself | 885 requests in 278 tasks, 16.02M weighted, 58k a task: `crew hand-over` 326, `gh pr ready` 143, `crew config` 130, `crew check-base` 129, `crew review-summary` 71, `crew ci-summary` 30, `git diff --shortstat` 25, `crew react` 24, `gh run watch` 7 | up to 58k a task saved. It's an upper bound: some of those requests did other work too |
| the model running steps | main-thread worker requests: 62,713 on Opus, 9,981 on Sonnet (86% Opus) | crew's own steps leave the model entirely; the observer stays on Sonnet; restack conflicts stay on Sonnet |
| the casual observer | 293 runs, all Sonnet, median 58k weighted, first-request context median 13k | the same agent and model, as a fresh `-p` session. Its start may cost more than a subagent's (a session's own system prompt and tools); to measure in item 7a |
| worker turns ending with background work still running | 1,877 of 3,672 (51%) | none should: a call returns when its work is done (L5). The 8-minute stall rule and its nudges go |
| total worker spend in the window | 1,599M weighted: dispatched sessions 1,435M (90%), picking up 158M (10%), restacks 5.2M (0.3%) | |

So the design costs about 100k weighted a task in call boundaries, and saves about 58k at most in deterministic work, 26k a task in fresh sessions after restacks (9M over 343 tasks) and 11k a task in clean restacks (3.76M). The net is close to even, within a few percent of a task's cost either way. What it buys is that crew knows where every task is, and checks each step's result before it moves on.

## Open choices

1. **`claude -p` or `--bg` for calls.** I recommend `-p`: the return is the call's own, with its cost. `--bg` keeps agent view and attach as they are, but the return rests on the agent running `crew step done`, and the turn's end on `claude agents`. L1 to L5 settle whether `-p` can carry it.
2. **Attach.** Between calls only, holding the task, as above; or a read-only `crew watch TASK` that follows the running call's transcript. I recommend both: attach between calls, watch during one.
3. **Rounds of mixed kinds.** The design takes one kind of round at a time, each ending in a hand-over, so a task with a conflict and comments goes to `WithUser` and straight out again. 078's brief counted 1 round in 127 that mixed kinds, so I'd keep it simple.
