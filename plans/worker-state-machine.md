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
- **You can watch and steer a running call.** `crew attach` shows the call live and sends its driver commands: stop it as Ctrl-C does, kill it with everything it started, release it, send it a note, or take the session over yourself. `crew followup` hands a note to the driver too, never around it.

One release cuts over from today's prompt-driven workflow to the machine, with a planned upgrade (see [the migration plan](#migration-plan)).

## The call

### How a call runs

A call is one `claude -p` run, started by crew and run to its end:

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

- **The prompt** carries the step's procedure, so the implementer's profile keeps only what applies to every step (item 20 of the review plan, `plans/review-findings.md`). It names the task file and what the step must return. It's the first message crew writes to the call's stdin, as a stream-json user message (`{"type":"user","message":{"role":"user","content":"…"}}`), not an argument.
- **Input and output.** The call prints each event on stdout as it happens, one JSON line each: the worker's messages and tool calls, its subagents' (`--forward-subagent-text`, tagged with the `parent_tool_use_id` of the Agent call that started them), each message crew sent (`--replay-user-messages`), background tasks as they start and end (`task_started`, `task_notification`, `background_tasks_changed`), and a `result` line at the end of each turn. stdout goes straight to the run file, `runs/<task>/<call>.jsonl`, so the call writes it whether or not its driver is alive. stdin is a pipe the driver holds, to send notes and the interrupt (see [Watching and steering a call](#watching-and-steering-a-call)).
- **The schema** is generated from the step's result type (`Return[R]`, below) with the standard library's `reflect`, so the prompt, the schema and the Go code can't disagree.
- **The session.** crew chooses a fresh session's ID before it starts (`--session-id`), so the `called` record names the session before there is one (review-plan item 13's "a session is on record before it starts"). Whether a worker call resumes the task's worker session or starts it afresh is one function, `sessionFor`, over the `called` and `call_ended` records: afresh when there's none yet, it can't be resumed, the last call ran on another host, the model, effort or fingerprint changed, or it's cold (`coldResume`'s rule). A side session (the observer, a restack's conflict) is always fresh, and no later call resumes it.
- **The end of a call.** The driver closes the call's stdin at a `result` when every message it sent has been echoed back and no background task is running (the newest `background_tasks_changed`, L15). A closed stdin tells a `-p` run that no more input comes: it exits once the background work it started is done ([headless.md, "Background tasks at exit"](https://code.claude.com/docs/en/headless#background-tasks-at-exit)). crew sets `CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS` to the step's deadline, so the run's 10-minute idle cap doesn't drop a background subagent's result.
- **The return** is the run file's last `result` line: `structured_output` (the result, held to the schema), `session_id`, `is_error`, `subtype`, `num_turns`, `usage` and `total_cost_usd` (L1, L12). Background work can start another turn after a result (headless.md), so a later result replaces an earlier one. crew reads it from the run file, not a pipe, so it survives crew stopping first.
- **The marker.** crew sets `CREW_CALL=<task>/<call>` in the call's environment. The processes the call starts inherit it (L16), so a kill can find them.

### Who runs it

`crew tick` stays a one-shot run every 3 minutes, and only runs other crew commands. When a task has a move to make, tick starts `crew drive TASK` as a detached process of its own and goes on. Tick tells that from what `crew sync`, `crew feedback` and the records already hold, and makes no GitHub call of its own. The driver:

1. takes the task's driver lock (`flock` on a file per task outside the ledger, as `takeLock` does, so only one driver runs a task), and writes `drive <pid>` into the lock file. Like every crew lock it's close-on-exec (`lock.go`), so no process the driver starts holds it: a held lock means its holder is alive, and the file names it, `drive <pid>` for a driver or `attach <pid>` for `crew attach`;
2. reads the task's step from its records, and asks the step what it needs: a check of crew's own, or a call;
3. listens on the task's control socket, `runs/<task>/drive.sock`, for the commands `crew attach`, `crew followup`, `crew stop`, `crew kill` and `crew release` send (see [How commands reach the driver](#how-commands-reach-the-driver)), and writes a line to `runs/<task>/drive.log` for each thing it does. `runs/` is a new folder in the home, gitignored like `logs/`;
4. for a call: writes the `called` record and commits, starts `claude -p` in a session of its own (`Setsid`, as `crew push --soon` starts itself), so the call is its own process group and has no terminal, in the task's worktree, with stdout to the run file and stdin from the driver. It writes the prompt, then waits in one loop over the call's output, the socket and the ledger (every 30 seconds, for a pause, an abandon or a merge), so a command is acted on as it comes and never in the middle of a move;
5. reads the return, makes crew's checks, does the step's own work (post the replies, open the PR), then makes the move: `call_ended`, the records the step's work wrote and the next `stepped` record, in one commit (item 13's "a transition is one write");
6. carries on with the next step until the task waits on someone outside crew (the user, the lead, a parent task, CI), then exits. A driver holding a stopped call stays up until it's released, killed or taken over.

A driver runs only while its task has a move to make or holds a stopped call, so an idle crew runs no process for its workers: there's no worker daemon either. Goal leads keep `--bg`, and Claude Code's daemon with it (see [Rules the design changes](#rules-the-design-changes)). systemd's `KillMode=process` and launchd's `AbandonProcessGroup` already let a process a tick started outlive the tick (Assumptions, "systemd and launchd"). If the driver dies, the next tick sees a `called` record with no `call_ended` and a free lock, and starts a driver that ends the call if it still runs, then picks up from the run file (see [Stops partway](#stops-partway)).

### Why `claude -p`, not `--bg`

`claude --bg` returns nothing to crew: today crew learns that a turn ended from `claude agents --json` and the transcript's `turn_duration` entry, and what the worker did from what it wrote with crew commands. Isaac wants the state tracking built in, and with `--bg` it can't be. `claude -p` returns when the call ends, with a result held to a schema, its usage and its cost. crew already runs `-p` for `crew observe`, the gardener and the review eval. Isaac chose `-p` for those benefits (2026-12-02).

### What `-p` costs the user

- **Agent view and `claude attach`.** A `-p` run isn't a background job: agent view doesn't list it (L6) and `claude attach` can't reach it. `crew attach` takes their place, below, and `crew status` shows each task's step and the call running, from the records.
- **Typing into the call.** A call has no terminal to type in. You send it a note through crew, or take its session over.
- **SendMessage.** A lead can't reach a `-p` call with SendMessage, and no longer needs to: a note goes through `crew followup`, so crew sees every note (Isaac, 2026-12-02).

The live checks named L1 to L18 are listed in [Claude Code behaviour it relies on](#claude-code-behaviour-it-relies-on).

### Watching and steering a call

Isaac asked (2026-12-02) to stop a worker the way Ctrl-C does in Claude Code, leaving its context intact; to kill it, background processes and all; and for an attach that watches the call and sends commands to the driver. So `crew attach TASK` becomes crew's own view rather than a hand-off to Claude Code, and `crew followup`, `crew stop`, `crew kill` and `crew release` send the same commands from any terminal.

**Watching.** `crew attach TASK` opens a live view, built like `crew status`'s (bubbletea). It follows the call's run file as the call writes it: the worker's text, each tool call on a line (`Bash  go test ./...`), its result cut to a few lines, and each subagent's messages indented under the Agent call that started it. Background commands and subagents show as they start and end. Between the call's lines come crew's own, from `drive.log`: "base: on main", "size: 640 lines, under 1000", "posted 2 replies". The top line holds the step, since when, how long the call has run, its context and its cost so far. When no call runs, the view shows how the last one ended and what the task waits on. Reading needs no driver, any number of views can watch one call, and leaving the view (`q`) changes nothing. Its keys send the commands below: `s` stop, `k` kill (after a yes or no), `n` a note, `N` a note now, `r` release, `t` take over.

**Stop** (`crew stop TASK`, or `s`). The call ends its turn as Ctrl-C ends one. The driver commits the move `Stop` to `Stopped` first, whose `Then` is the step the call is in, then writes Claude Code's interrupt request to the call's stdin (`{"type":"control_request","request_id":"…","request":{"subtype":"interrupt"}}`, L14). The turn ends with an `error_during_execution` result, and the session's context stays as it was ([streaming input](https://code.claude.com/docs/en/agent-sdk/streaming-vs-single-mode)). Background commands keep running, as after Ctrl-C. The driver records `call_ended` `stopped` and holds the process with its stdin open, as a session stopped with Ctrl-C stays open in its terminal. Nothing restarts a `Stopped` task on its own: tick starts no driver for it, and only a release, a kill or a take-over changes it. A stop that comes while crew runs a step of its own holds the task at its next call: crew makes the step's move (it takes seconds), then enters `Stopped` instead of starting the call. If the task reaches a wait first (`WithUser`, a question), there's nothing to stop, and the reply says so.

**Release** (`crew release TASK [NOTE]`, or `r`). `Stopped.Released` moves back to the step. If the stopped call is still held, the driver writes a `called` record for the same session and sends the next message into the same process: the note, or "carry on" when there's none. Otherwise the step's call runs again, resuming the session, with "the user stopped your last call" and the note at the top of its prompt.

**Kill** (`crew kill TASK`, or `k`). The call and everything it started end. The driver commits the move `Kill` to `Stopped` first, then sends SIGTERM to the `claude` process: Claude Code ends the process tree of any Bash command still running, runs its SessionEnd hooks and exits, and the session stays resumable ([headless.md, "Stop a run with SIGTERM"](https://code.claude.com/docs/en/headless#stop-a-run-with-sigterm)). After 10 seconds it sends SIGKILL. Then it ends what's left, TERM then KILL after 10 seconds: every process in the call's process group (the call runs with `Setsid`, so the group is its own), every process whose environment holds the call's `CREW_CALL` marker (read from `/proc/<pid>/environ` on Linux and `ps -E` on a Mac, L16), and every process still running in the worktree (`stopProcessesIn`, L11). Subagents run inside the `claude` process and end with it; MCP servers are its children. Work handed to a daemon (a `docker run` container, `systemd-run`) isn't found: the reply lists what crew ended and says what it can't see. `call_ended` says `killed`. A kill of a task that's already `Stopped` ends its held call and anything left with the marker, and makes no move.

**Notes** (`crew followup TASK --note TEXT`, or `n`). A note never goes around crew, and `crew followup` no longer refuses because the worker is busy (Isaac, 2026-12-02). It hands the note to the driver. If a call runs and its stdin is open, the driver sends the note into the call as a user message: Claude Code takes it in once the tool calls running have finished, or starts a new turn for it if the turn had ended (streaming input). The note counts as delivered when the call echoes it back (`--replay-user-messages`, L13), and the `followed_up` record names the call it reached. Otherwise the note waits, at the top of the step's next call's prompt, and `followed_up` says so. A task in `WithUser` takes a note as a round from the lead (`WithUser.Comments`), as `crew review` is.

`crew followup --now TASK --note TEXT` (or `N`) stops the call as `crew stop` does, but makes no move: it sends the note, then the step's prompt, as the stopped call's next message, so the step starts again with the note on top. If the stopped call can't take a message (L14's fallback), the step's call runs again, resuming the session, with the note at the top of its prompt.

**Taking over** (`t`, or `crew attach --take TASK`). You work in the worker's session yourself, in Claude Code. A running call is stopped first. The driver then ends the held process: it closes stdin, and the call exits once its background work is done; if background commands keep it up, the view says which and offers to kill them, since two processes mustn't share a session. Then `crew attach` holds the task (the driver lock, with `attach <pid>` in its file), writes a `called` record marked `interactive`, and runs `claude --resume <session>` with the call's launch options but `-p` and the stream flags, as a child that has the terminal (L18). When you leave Claude Code, it records `call_ended` `left`, with the usage and the last request's context from the transcript, so costs count your turns and `sessionFor` knows the session's state, then frees the lock. The task stays `Stopped` until you release it, and the release's prompt says you worked in the session. A task that waits on someone (`WithUser`, `Blocked`) can be taken over too: attach holds the lock, so no round starts meanwhile, and the step doesn't change.

### How commands reach the driver

The driver listens on `runs/<task>/drive.sock`, a Unix socket (a Mac limits its path to 104 bytes; a home whose path makes it longer uses a short name under `$TMPDIR` instead). A command writes one JSON line and reads one back, saying what the driver did ("stopped call c7, reviewing"; "the note waits for the next call"). The driver reads the socket in the same loop as the call's output, so it acts at once, not at its next read of the ledger.

| When the command comes | What happens |
|---|---|
| a driver runs the task | the driver acts and replies |
| no driver, and no call is open: the task waits, or is `Stopped` with no held call | the command acts itself, holding the driver lock. A release makes the move and starts `crew drive TASK` detached, so the call doesn't wait for the tick. A note waits for the next call, or is a `WithUser` task's round, and starts a driver the same way. A stop says nothing runs. A kill ends what's left with the marker |
| the lock is free but a `called` record is open: the driver died | a stop or kill does what the next driver would (see [Stops partway](#stops-partway)), then makes its move to `Stopped`, so nothing runs the step again. With no stdin to interrupt through, a stop ends the call's process: `call_ended` says `cut_short`. A note waits for the next call |
| the lock is held but the socket doesn't answer within 5 seconds: a driver that's stuck, or one just starting | the command says so and does nothing behind a live driver's back |
| the call ends while the command is on its way | the driver's loop takes them in order. A stop after the call's return holds the task at the step's next call, as above. A note after stdin closed waits for the next call. A kill ends what's left |

`crew pause` and a stand-down use the same socket, so a driver hears of them at once.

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

// A Call is one agent call a step makes: `claude -p` with stream-json in and
// out and `--json-schema <its result's schema>`, run to its end by crew. The
// driver adds the step's prompt and its deadline (a spike's is its time box).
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
	// Stopped holds a task the user stopped, until they release it. Nothing
	// restarts it on its own.
	Stopped struct {
		once
		Then   Caller
		Killed bool // its call's processes were ended too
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
func (s Stopped) Released(note string) Caller          { return s.Then }
func (Trying) Concluded(Concluded) Delivered           { return Delivered{} }

// Asked stops a step on a question: one its call asked, or crew's own to the
// lead at a retry limit, before the step's call. The answer resumes that same
// step. A step that makes no call can't be passed in.
func Asked[S Caller](s S, question string) Blocked { return Blocked{Question: question, Then: s} }

// Conflicted sends a step whose base check found a conflict to Resolving, which
// comes back to it. Only a step that checks its base can be passed in.
func Conflicted[S BaseChecked](s S) Resolving { return Resolving{Then: s} }

// Stop holds a step at its call, the one running or the next it would start,
// as Ctrl-C does. Kill does the same and ends every process the call started.
// Only a step that makes a call can be passed in.
func Stop[S Caller](s S) Stopped { return Stopped{Then: s} }
func Kill[S Caller](s S) Stopped { return Stopped{Then: s, Killed: true} }
```

**A step that's turned off is still entered.** `Exhaling.Skipped`, `Observing.Skipped` and `SecurityReviewing.Skipped` move on at once when `PRE_PR_REVIEW` or the risk says so. The `stepped` record still shows the step was passed, which is what 081 and 083 want to count.

**With `pr_mode` none there's no PR.** `RecordingEvidence.NoPRToOpen` goes straight to `HandingOver`, so `OpeningPR` and its call never run, and the task waits in `WithUser` with no PR, as a pr-open task with none does today, until the lead moves it on. Its `withPR` moves never fire, since GitHub has no PR to report on.

### What the compiler rejects

The compiler rejects a move a step has no method for (`Merged` comes only with `withPR`), a move to another step than the method declares, a question from or an answer to a step that makes no call (`Asked` and `Blocked.Then` take only a `Caller`), a stop of such a step (`Stop`, `Kill` and `Stopped.Then` take only a `Caller`), and a conflict found by, or resolved back into, a step that doesn't check its base (`Conflicted` and `Resolving.Then` take only a `BaseChecked`). `Resolving`, `Blocked` and `Stopped` are the exception to the first: they have no `Merged`, and a merge while a task is in one is handled at run time ([below](#whats-refused-only-at-run-time-and-why)). This scratch file tries eight, and `go build` refuses each:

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
- **Outside moves into steps that share both halves of the run.** `Resolving`, `Blocked` and `Stopped` come before and after the PR, so they have no `Merged`. A PR merged while its task is in one of them (the user merges while a round's question waits) is seen by the driver at run time: it ends the call if one runs, or a stopped call it holds, and records `Delivered` with the merge as its reason. Giving them a `withPR` twin each would double them for a case that happens rarely.
- **Which call a stop holds.** A stop can come while crew runs a step of its own; it then holds the next step that makes a call. Which step that is depends on the move crew makes, so the driver keeps the stop until it reaches a `Caller` and passes that one to `Stop`. A stop that reaches a wait first lapses.
- **A call's return.** Its JSON is held to the schema by Claude Code, then decoded into the result type by crew. A return that doesn't decode, or holds both a result and a question, is refused, and the step's call runs again (see [What crew checks](#what-crew-checks-of-a-result)).
- **The rules around dispatch:** paused, `MAX_WORKERS`, a goal's slots, dependencies and go-aheads stay where they are, in `dispatchChecks`. They decide whether `Implementing` starts at all, from values.
- **Status changes by hand.** `crew set TASK status` stays for the lead's own statuses (draft, ready, abandoned). For a task the machine holds, it's refused with the move to use instead.

### How each move is tested

Each move is tested in Go on the tools seam (item 22), with no real model session.

- **The moves themselves** are pure: one table test in `worker/moves_test.go`, a row per move, asserts the step each returns, including what `Then` carries.
- **The driver** is tested a move at a time, with `newTestCrew` on a real git repo and a temp ledger. `fakeClaude` already records every `-p` run in `Prints`; it grows a queue of returns keyed by the step's name, so a test says "the `exhaling` call returns this". The test asserts the call's arguments (fresh or resumed, which session, which model and schema), the `called`, `call_ended` and `stepped` records written, and what crew did on GitHub through `fakeGH` (a reply posted, the PR opened, the PR marked ready). One test starts from a task M1 brought in at `WithUser`, with its PR open and no `opening-pr` record: an evidence rerun goes straight to `HandingOver`.
- **crew's own steps** (`CheckingSize`, `MergingBase`, `Restacking`, `HandingOver`) run on real git: a branch over the limit, a base that merges cleanly, one that conflicts, a third refused hand-over that asks the lead from the step the refusal leads to and starts no call.
- **Steering a call** is tested on the driver, with `fakeClaude` grown to hold a call open: it reads its stdin, echoes each message, answers the interrupt with an `error_during_execution` result, and starts a child process (`sleep`) with the call's marker in its environment. A test sends each command to the socket and asserts what it changed: a note is echoed and recorded once; a stop commits `Stopped` before the interrupt goes and leaves the call held; a release sends the next message into the held call; a kill leaves no marked process; `--now` makes no move; a command with no driver acts itself and starts one. `crew attach`'s view is tested on its model, a run file in and its lines out, as `crew status`'s live view is; the take-over is tested on `fakeClaude`'s interactive run, asserting the lock is held while it runs and the `called` and `call_ended` it writes.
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

### When you stop it

No section of implementer.md has this: today you stop a worker in agent view. Here it's a move of the user's (see [Watching and steering a call](#watching-and-steering-a-call)).

| You | State | How it runs | What crew checks |
|---|---|---|---|
| `crew stop`, or `s` in `crew attach` | the move `Stop(step)`, from any `Caller` step | the driver commits the move, then interrupts the call and holds it | nothing: it's the user's |
| `crew kill`, or `k` | the move `Kill(step)` | the driver commits the move, then ends the call and every process it started | which processes are left, for the reply |
| (nothing) | `Stopped` | nothing restarts it: no driver starts for it, and its status is needs-input ("stopped by you") | nothing more |
| `crew release`, or `r` | `Stopped.Released` | crew runs the step again: a new message into the held call, or a new call resuming the session, with the note on top | nothing |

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
| `Stop` | any `Caller` step → `Stopped` | none: crew interrupts the running call and holds it | | outside: `crew stop`, or a key in `crew attach` |
| `Kill` | any `Caller` step → `Stopped` | none: crew ends the call and every process it started | | outside: `crew kill`, or a key in `crew attach` |
| `Stopped.Released` | → its `Then` | that step's call: the next message in the held call, or a new call resuming the session, with the note on top | that step's return | outside: `crew release`, or a key in `crew attach` |
| `Trying.Concluded` | → `Delivered` | none | | the return has a conclusion; nothing pushed |

Outside moves make no call of their own: crew reads the ledger (an answer, an abandon, a dispatch), GitHub through `crew sync` (a merge, red CI, a conflict, comments), git (a parent that moved) or the driver's socket (a stop, a kill, a release). A pause makes no move at all: it stops calls, and the step stays as it was. Nor does a note, even `crew followup --now`: the step starts again with the note on top, and stays the step it was.

No move is started by the worker or by a hook. The worker's crew commands that remain (`crew ask` is gone, replaced by the return; `crew propose`, `crew evidence`, `crew outcome`, `crew react`, `crew decide`) write records a step's checks read, but none of them moves the task.

## Sessions today, and what each becomes

Every way crew starts, resumes, interrupts or stops a worker session, from the callers of `launchSession`, `relaunch`, `stopJobs`, `stopCrewJobs` and `removeSession`, and from `pauseHook` and `markInterrupted`.

| Today | Where | Becomes |
|---|---|---|
| dispatch, a spike's included: a fresh session with the first-run prompt | `cmdDispatch` → `launchSession` (cmd_dispatch.go) | the move dispatch: `Implementing`'s call, fresh, with an ID crew chose. A spike's: `Trying`'s, where today the worker branches at first-run step 3 |
| followup with a note from the lead | `followup` → `relaunch`; refused while the worker is busy, which tells the lead to SendMessage it instead | not a move, and never refused for a busy worker. `crew followup` hands the note to the driver over its socket. While a call runs, the driver sends the note into it and records that it did, once the call echoes it back (L13); with `--now`, it stops the call and runs the step again with the note on top. Otherwise the note waits for the step's next call, at the top of its prompt. The `followed_up` record crew writes today gains the note's text and the call it reached, or says it waits. When the task is in `WithUser` the note is a round from the lead: `WithUser.Comments`, as `crew review` is. When it's `Blocked`, an answer comes through `crew answer`, not a note |
| attaching to a worker | `crew attach` → `claude attach <job>` (`syscall.Exec`); agent view | crew's own live view of the call, from its run file and `drive.log`, with keys that send the driver commands: stop, kill, release, a note, take over. Taking over runs `claude --resume` as a child, holding the driver lock (see [Watching and steering a call](#watching-and-steering-a-call)) |
| stopping a worker by hand | Ctrl-C or stop in agent view, or `claude stop`; crew doesn't know | `crew stop` and `crew kill`: the moves `Stop` and `Kill`, which nothing undoes but `crew release` |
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
| a pause | `pause` → `markPaused` (busy sessions `interrupted`), `waitForTurnsToEnd`, then `stopSessions` → `stopJobs`; with `--force`, no wait, and `endBackgroundWork` | drivers start no call while the mark is there. `crew pause` tells each driver over its socket, so it doesn't wait for its next read of the ledger. The driver sends its running call a message to wrap up (L13), gives it `WRAP_UP_SECONDS` (none with `--force`), then interrupts it and ends it as a kill does, background work included. A call whose driver died is ended by the next driver, which a pause doesn't stop from doing that (see [Stops partway](#stops-partway)). Its `call_ended` says `cut_short`. A held stopped call is ended the same way, and its task stays `Stopped` |
| the pause hook | `pauseHook`, a PostToolUse hook in worker settings | goes if L13 passes: the driver's wrap-up message replaces it. If not, it stays, only to tell a running call to wrap up, and marks nothing: see [Other hooks](#other-hooks) |
| the `interrupted` key | `pauseHook` sets it through `markInterrupted`; `markPaused` and `stopSessions` set it too | goes: `call_ended` with `cut_short` replaces it |
| stand-down and host down | `standDown`, `hostDown` → `stopCrewJobs` | stop every driver on this host (over its socket, or SIGTERM to the pid in each held lock's file that says `drive`), and each driver ends its call first, a held stopped call included; then end each call whose driver had died, as the next driver would. A call that won't stop fails the stand-down before the services go off, so the next tick tries again, as `standDown` does today. A lock `crew attach` holds is the user's, at their terminal: stand-down leaves it, as `stopProcessesIn` leaves a process with a terminal, and says so. Each call's `call_ended` says `cut_short`. The host that takes over sees calls named for another host, and runs them again fresh |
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
| needs-input | `status` record, from the worker or tick's "waiting on you" | worked out: `Blocked`, `SizeQuestion`, `PassQuestion`, `SplitChosen`, and `Stopped` ("stopped by you") |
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
| its turn ended (`turn_duration`) | the transcript | a `result` line in the run file |
| it waits on background work (`readBackground`) | the transcript's task notifications | the run file's newest `background_tasks_changed` (L15). The driver closes the call's stdin only once nothing runs, and `-p` waits for its background work before it exits (L5) |
| a call stopped and held | (nothing today) | `Stopped`, with a `call_ended` `stopped` and the driver lock held; `crew status` shows "stopped by you" |
| the user has the session | agent view | a `called` record marked `interactive` with no `call_ended`, and the lock's file saying `attach`; `crew status` shows "taken over" |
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
	// Interactive: the user took the session over in crew attach. No return
	// is read from it.
	Interactive bool `json:"interactive,omitempty"`
}

// CallEnded: how a call ended, and what it cost.
type CallEnded struct {
	Call    string          `json:"call"`
	Outcome string          `json:"outcome"` // returned, refused, cut_short, failed, timed_out, stopped, killed, left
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
| no call: crew's own (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver`) and the waits (`WithUser`, `SizeQuestion`, `PassQuestion`, `Blocked`, `Stopped`, `SplitChosen`); `Delivered` and `Abandoned` end the task | no agent's result: crew reads what its own git and GitHub work did, and a wait reads the record that ends it | nothing |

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
| the task `Stopped`, its call `stopped`, the lock free | the driver that held the stopped call died | nothing: the call's stdin closed with its driver, so it exits once its background work is done. The task stays `Stopped`. A release waits until nothing runs in the worktree, and says so; `crew kill` ends what's left |
| an `interactive` `called` with no `call_ended`, the lock free | `crew attach` died while the user had the session | the same as a driver that died: what still runs is ended, and `call_ended` says `left`. The task stays `Stopped` |

A driver that dies mid-call closes the call's stdin with it. If the call goes on to finish its turn (L17), its `result` reaches the run file and the first row applies; if it exits without one, the third does. A note the driver sent counts as delivered only if the run file holds its echo; otherwise the next driver puts it in the next call's prompt, so a note is never lost and never sent twice.

So only one call runs a task at a time: a new driver starts a call only once the old one is gone. The tick starts that driver even while the project is paused; it ends the call and starts none.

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
| a worker call (`Implementing`, `Exhaling`, `AddressingObserver`, `SecurityReviewing`, `RecordingEvidence`, `OpeningPR`, `Reviewing`, `FixingCI`, `Answering`, `ProposingSplit`, `Resolving`, `Trying`) | the driver asks the call to wrap up (or the pause hook does, if L13 fails); after `WRAP_UP_SECONDS` crew ends it: `cut_short`; after the resume the same step's call runs again in the same session | `cut_short`, then the same | the next tick reads the run file | `failed`, the step waits for the limit, then the same |
| a side call (`Observing`, `ResolvingRestack`) | the same, but a cut-short side call simply runs again fresh: the observer is cheap (58k weighted median), and a restack's conflict starts again from origin | the same | the same | the same |
| crew's own (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver`) | crew finishes the move it's making: none waits on a model, and each takes seconds | | the next driver makes the move again: each starts from origin and the records | |
| outside moves (dispatch, answer, merge, abandon, round) | dispatch waits; the rest are recorded and made after the resume | | the record that triggers them is still there, so the next tick sees it again | |

A merge or abandon while a call runs: the driver, which reads the ledger while it waits, ends the call (`cut_short`) and makes the move; if the driver had died, the next one does. An abandoned task's call isn't resumed. A merge or abandon of a `Stopped` task ends its held call the same way.

A stop, a kill or a release is a move like the others: one commit, made by whoever holds the driver lock. The driver commits `Stopped` before it interrupts or kills, so a crash between the two leaves a task nothing restarts, and a release or a kill finishes the job.

## Migration plan

The goal's items in dispatch order. It waits on goal 002, whose records (rounds, reviews, evidence, questions) the steps' checks read. Sizes are rough, against `MAX_PR_LINES` (1000).

One release cuts over (Isaac, 2026-12-02: "Move fast, break things!"). The driver takes over dispatch and every round, and the old path goes in the same release: there's no period where both run, no marker for a task on the old path, and no code to adopt one. The upgrade is planned instead ([below](#the-upgrade)). Clean restacks ship first, on their own, because they save money now.

**Main stays releasable.** Items 3 to 8 merge to main before the cutover, but nothing a user or a tick runs reaches them: they register no command, hook or setting, and write no record outside their tests. A release cut from main meanwhile behaves as the one before it, so crew still decides from what it read before, as project memory asks. Items 9a, 9b and 10 are the cutover's fact group, the code that writes the new records, its migration and the code that reads them, and go in the next release together. The cost is code that runs only in tests on main for as long as items 3 to 8 take, so they go back to back.

| # | Item | Objective | Size | Migrations |
|---|---|---|---|---|
| 1 | Clean restacks by crew | a clean restack or retarget runs no model session: crew rebases, pushes with the lease, retargets and sets `base`. A conflict still starts today's fresh Sonnet restack session (167, review-plan item 5). Since crew leaves the worker's fingerprint as it was, the next round resumes the worker's session rather than starting fresh (`afterRestack`), so most fresh pick-ups after a restack go too | ~600 | none: `restack_sent` and `retarget_sent` keep their meaning |
| 2 | Spike: `claude -p` for worker calls | run L1 to L5 and L11 to L18 below, one real call each, and say whether the call runner and `crew attach` work as designed | no PR | none |
| 3 | The call runner | run an agent call with `claude -p`: the stream-json flags, the prompt on stdin, a schema made from a Go type, the run file, the `CREW_CALL` marker, closing stdin at the end, and the `stepped`, `called` and `call_ended` record kinds | ~700 | none |
| 4 | The machine's types | the `worker` package's step types, their names, `load`, and the moves' table test | ~500 | none |
| 5 | The driver | `crew drive`'s loop, unregistered: the driver lock, the socket, the ledger read, stops partway, crew's checks of a result, the retry limit, and crew's own steps (`CheckingSize`, `MergingBase`, `Restacking`, `Retargeting`, `HandingOver` with its refresh of the PR body's Evidence) | ~1000 | none |
| 6a | Rounds: conflicts and CI | `WithUser`'s `Conflict` and `CIRed` moves, `FixingCI`, `Resolving` | ~600 | none |
| 6b | Rounds: comments and review requests | `Answering`, `Reviewing` for a requested pass, `RecordingEvidence.NoPRToOpen`; crew posts replies (tagged per comment, so a second run posts none) and summaries | ~800 | none |
| 7a | The first run, to the PR | `Implementing` to `OpeningPR` as calls and crew's steps, and the step prompts as new files: `implementer.md` stays as it is until the cutover (review-plan item 20) | ~1000: it may split at the observer | none |
| 7b | The first run: automated review and hand-over | `Reviewing`'s pass, `PassQuestion`, the first `HandingOver` and `gh pr ready` | ~700 | none |
| 7c | Spikes | `Trying` and its conclusion | ~300 | none |
| 8 | Watching and steering | `crew attach`'s live view (its model and keys), the socket's client, and stop, kill, release, notes and take-over in the driver | ~900 | none |
| 9a | The cutover | register `crew drive`, `crew stop`, `crew kill` and `crew release`; `crew attach` and `crew followup` switch to the driver; dispatch and tick start drivers; pause and stand-down go through the socket; `crew status` shows steps; `implementer.md` shrinks to what applies to every step, and `lead.md` loses its busy-worker and `SendMessage` advice; `crew nudge` goes. After it, nothing starts or resumes a worker with `--bg` | ~1000: it may split at the prompts | M1 ([below](#the-upgrade)) |
| 9b | The rules | ARCHITECTURE.md's principles, Sessions, Main flows and Assumptions, CLAUDE.md, LEDGER.md and SETUP.md say what the machine does | docs only | none |
| 10 | Delete the old path | `stalled`, `markInterrupted`, `readBackground`, followup's resume path, the restack note and its `tests/guard.sh` check, the readers of the keys [Keys and other facts](#keys-and-other-facts) marks retired, and the pause hook if L13 passed | ~700, mostly deletion | none |
| 11 | Costs per step | `crew costs` and `crew stats` group `call_ended` usage by step (076, 075) | ~400 | none |

Each item adds the moves it makes, with their rows in the moves' table test, so no type waits unused for a later PR. Each item's docs for what it adds go in its own PR, as CLAUDE.md asks; 9b sweeps what the cutover changes.

### Releases

| Release | Items | Migrations |
|---|---|---|
| R1 | 1 | none |
| any release meanwhile | whichever of 3 to 8 have merged, unused | none |
| R2, the cutover | 9a, 9b, 10, and any of 3 to 8 not yet released | M1 |
| any release after | 11 | none |

No release comes between 9a and 10, and R2 has one migration. Before R2 is tagged, its version bump's worker runs R2's `crew migrate` twice on a copy of `~/crew`: the second run finds nothing to do (project memory).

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
| working, no PR yet | `implementing` (`trying` for a spike) | its call resumes the worker's session (L3), and returns once the implementation is pushed, so work already done isn't redone. The pre-PR steps after it run again even if the worker had done them: an exhale, and an observer (58k weighted, its median) |
| working, PR open, before the first hand-over | `handing-over` | crew's hand-over checks send it to the step it's missing (`RecordingEvidence` or `Reviewing`), or hand it over |
| needs-input | `blocked`, on its open question. Its `Then` is the step a working row gives it before its first hand-over, or its round's step after | the answer resumes that step |

If L3 passes, M1 also writes a `called` and a `call_ended` `cut_short` for each task's old `--bg` session, from `worker_session` and its transcript (its time and last request's context, as `coldResume` reads them), so `sessionFor` resumes it. The old session keeps its old system prompt, the whole of today's `implementer.md`, so the first call's prompt says that crew now runs the steps, and that the step ends with its return, not with `crew hand-over`. If L3 fails, M1 writes none, and each task's next call starts fresh with the picking-up prompt: about 405k weighted a task (077's median).

A restack session cut short by the pause needs nothing: `restackReason` is worked out from git, so the driver restacks again. Goal leads keep `--bg` and carry on as they are.

**After.**

1. `crew status`: each task shows its step. Check they're what you expect.
2. `crew resume --all`.
3. Watch the first drives with `crew attach`: a round, and the first dispatch.

### Parked drafts

| Draft | Its objective | In the design |
|---|---|---|
| 082 task session records | record every session and subagent as it starts | taken in by item 3: `called` is written before a session starts. Subagents aren't seen as they start without hooks; crew reads them from the transcript when the call ends and adds them to `call_ended` |
| 079 worker step records | the step of each session, from hooks and commands | dropped: it rests on hooks. `stepped` records replace it (item 3) |
| 080 brief review records | brief reviews recorded per task | left: brief reviews are the lead's, outside the worker machine. When the lead's brief review runs as a call, it can use the runner's records |
| 081 worker step order | hold the review steps to their order, with a size check crew runs | taken in: the order is the moves' types, and `CheckingSize` is crew's (items 4 and 5) |
| 083 review count records | raised and taken counts in records, not wording | taken in: `Exhaled` and `Addressed` carry them, checked against commits; reviews' counts come from goal 002's finding and outcome records |
| 076 step cost records | per-step cost per finished task | taken in by item 11, from `call_ended` grouped by `stepped` |
| 075 step cost table | `crew stats` per-step cost against value, before and after a date | taken in by item 11, for the steps that run as calls, from the cutover (R2). Before it there are no `call_ended` records; the "before" side is dropped, or estimated from transcripts as 077 and 078 did |
| 220 status shows worker step | `crew status` shows the step | taken in by item 9a, from `stepped` |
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
| review-plan 20: the implementer loads each procedure when its phase begins | taken in by items 7a and 9a: each call's prompt carries its step's procedure, and `implementer.md` keeps what applies to every step |

## Rules and assumptions

### Rules the design changes

| Rule | Where | Change |
|---|---|---|
| Principle 10, small and quiet: "One process stays up while the crew is idle, and it's Claude Code's" | ARCHITECTURE.md | idle, no process of the workers' runs (goal leads keep `--bg`, and Claude Code's daemon with it); while a task has a move to make, or holds a call you stopped, its `crew drive` process runs. Plain crew commands still coordinate; agents still don't supervise agents. Isaac accepted relaxing it (2026-12-02) |
| Principle 3, work has identity, sessions are disposable | ARCHITECTURE.md | kept, and stronger: every step can start fresh from the records and the branch. Its "A task file records how to reach its worker (`worker_session`, `worker_job`, `worker_name`)" changes: the `called` records do |
| Principle 1: "the PRs workers open", what "a worker edits" | ARCHITECTURE.md | crew opens the PR and writes its body; the worker still edits only the task's branch |
| Principle 2: "Task files hold … the worker's identifiers" | ARCHITECTURE.md | records hold them; the keys are retired (M1) |
| Principle 5: "`MAX_WORKERS` limits concurrent sessions" | ARCHITECTURE.md | it limits tasks with a call running |
| Principle 6: what workers may do on GitHub | ARCHITECTURE.md | the shorter list in the CLAUDE.md row below |
| Sessions, `crew tick`, Pausing, Worker first run, Review feedback, Stacked tasks | ARCHITECTURE.md, How it's built and Main flows | rewritten for the driver and the steps |
| "`crew tick` only runs other `crew` commands" | CLAUDE.md | kept: tick starts `crew drive` |
| "`syscall.Exec` (`crew attach`, `crew lead`)" | CLAUDE.md | `crew lead` keeps `syscall.Exec`. `crew attach` becomes crew's own live view, tested in Go on its model like `crew status`'s, and runs `claude --resume` as a child only to take a session over, so it can hold the driver lock and record the call's end |
| Stacks: "`crew restack` only starts a fresh worker on Sonnet…", "The worker pushes, retargets its PR and sets `base` last", "The restack note and … `implementer.md` must say the same" | CLAUDE.md | crew rebases, pushes, retargets and sets `base`; a conflict is a fresh Sonnet call; the restack note goes, and its `tests/guard.sh` check with it |
| "What workers may do on GitHub is spelled out in `implementer.md`" | CLAUDE.md, `config/worker-settings.json` | the list shrinks: crew opens the PR, edits its body, marks it ready, posts summaries and replies, and reruns CI. The worker keeps push, force-push with lease (for its own rebase in `Resolving`), `gh pr view`/`diff`/`checks`, `gh run view`, `crew react` and `crew evidence` |
| `Status` values | LEDGER.md | the same values; for a task in the machine they're worked out from `stepped` records, and LEDGER.md says which step gives which |
| front-matter keys | LEDGER.md, `templates/task.md` | retired: those [Keys and other facts](#keys-and-other-facts) marks so. None added |
| The pause | ARCHITECTURE.md, Pausing | the pause stops calls, not sessions, through each driver's socket; `interrupted` goes |
| "`crew followup` says the worker is busy", and the lead's `SendMessage` advice | SETUP.md, `lead.md` | goes: a note never goes around crew, and followup takes one whatever the call is doing |
| Assumptions about outside tools: agent view, `claude agents --json` and `claude attach` for workers | ARCHITECTURE.md | dropped for workers (goal leads keep them). Added: `-p`'s stream-json input and output, the interrupt control request, and the behaviour L12 to L18 check |
| MAX_WORKERS is a soft limit | project memory | kept: counted from running calls, at dispatch only |

### Other hooks

| Hook | Stays? | Why |
|---|---|---|
| `crew-guard` (PreToolUse on Edit/Write) | stays | it keeps edits in the worktree; it's safety, not a step |
| `crew commit --hook` (PostToolUse) | stays | it commits ledger edits an agent makes (evidence, outcomes, proposals) so they reach the private remote; it observes no step |
| `crew memory --hook` (SessionStart) | stays | it loads project memory into a session: context, not a step. It fires in `-p` (Assumptions, hooks) |
| the pause hook (PostToolUse) | goes if L13 passes | the driver sends the running call a message to wrap up, which saves the work a hard stop would lose. If L13 fails, the hook stays to do that, and no longer marks `interrupted`: `call_ended` says the call was cut short |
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
| L1: a `result` line gives `structured_output`, `session_id`, `is_error`, `subtype`, `num_turns`, `usage`, `total_cost_usd`, and whether `usage` is the last request's or the run's total | to check live |
| L2: `--json-schema` holds the final result to the schema, and what comes back when the agent can't meet it | to check live |
| L3: `claude -p --resume <id>` continues that session in place (no fork), keeps its agent, settings and system prompt, and works on a session started with `--bg` | to check live |
| L4: `--session-id <uuid>` starts a fresh session with that ID | to check live |
| L5: a `-p` call exits only once its subagents and background commands are done (51% of worker turns today end with background work running) | checked by the docs ([headless.md, "Background tasks at exit"](https://code.claude.com/docs/en/headless#background-tasks-at-exit)): once the turn ends and stdin closes, `-p` waits for background commands the main conversation started until each exits or hits its time limit, for background subagents and workflows until each finishes or a 10-minute idle cap passes (`CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS`; crew sets it to the step's deadline), and for Monitor watches; background work that starts another turn ends with that turn's result. Two gaps the docs name: a subagent's command that went to the background at its timeout can let `-p` exit first, and `-p` doesn't wait for MCP servers' background work. The spike sees it on one call |
| L6: whether `claude agents` lists `-p` sessions | not needed: `crew attach` takes agent view's place for workers, and agent view refuses `--bg` with `-p` |
| L7: PostToolUse hooks fire in `-p` (the pause hook, `crew commit --hook`) | to check live |
| L8: skills (`/pr-review`, `/simplify`, `/security-review`) run in `-p`, and whether `-p`'s `usage` and `total_cost_usd` include subagents | to check live |
| L9: SIGTERM to a `-p` run leaves its transcript resumable | checked by the docs ([headless.md, "Stop a run with SIGTERM"](https://code.claude.com/docs/en/headless#stop-a-run-with-sigterm)): it exits 143 with no result, ends the process tree of any Bash command running, runs SessionEnd hooks, and leaves the session resumable with the cut turn as it was. To end the turn first, send SIGINT or the interrupt request, which a stop does |
| L10: what a `-p` run returns at a usage limit | to check live |
| L11: a `claude -p` process keeps the worktree as its own working directory whatever its Bash tool `cd`s to, so `stopProcessesIn` finds it | to check live |
| L12: `claude -p` with `--input-format stream-json`, `--output-format stream-json --verbose` and `--json-schema`, its prompt the first message on stdin, writes each event as a line and ends each turn with a `result` line holding `structured_output`; and whether an `initialize` control request must come before the prompt | to check live. If it fails: each call is today's one-shot `-p --output-format json` with the prompt as an argument; `crew attach` follows the session's transcript instead of the run file; a note waits for the next call; a stop is SIGINT |
| L13: a user message written to a running call's stdin is taken in once the tool calls running have finished, or starts a new turn if the turn had ended, and is echoed with `--replay-user-messages` | to check live. If it fails: a note waits for the step's next call, `--now` stops the call and runs the step again, and the pause hook stays |
| L14: the interrupt control request ends the turn with an `error_during_execution` result and keeps the process, its session and its background commands; the next message on stdin starts a turn in the same session | to check live. If it fails: a stop sends SIGINT; if that ends the process, no call is held, and a release resumes the session in a new call |
| L15: forwarded subagent text, `task_started`, `task_notification` and `background_tasks_changed` come in the CLI's stream-json output, not only the SDK's | to check live. If it fails: `crew attach` reads subagents from the session's `subagents/` transcripts, and the driver closes stdin at the first `result`, leaving background work to `-p`'s wait at exit (L5) |
| L16: processes a call starts (Bash commands, background ones, MCP servers) inherit `CREW_CALL` in their environment, and stay in the call's process group unless they make their own | to check live. If it fails: a kill finds what's left by its working directory (L11), and says what it couldn't find |
| L17: what a `-p` run does when its stdin closes mid-turn: finishes the turn, then exits after its background work, or stops | to check live. Both are handled ([Stops partway](#stops-partway)); it says which row a dead driver usually leads to |
| L18: `claude --resume <id>` opens a session `-p` started, interactively, with its agent and settings; and a later `claude -p --resume <id>` carries on after the turns typed there | to check live. If it fails: a take-over opens a fork (`--fork-session`), and the next call after it starts fresh with the picking-up prompt |

L1 to L5, L11, L12 and L14 decide whether the design works as written; the goal's item 2 is a spike that runs L1 to L5 and L11 to L18, one real call each. L13 and L15 to L18 change how notes, `crew attach` and a kill work, each with a fallback above. L7, L8 and L10 change details (the hooks, costs, retries).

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

Isaac settled four on 2026-12-02: calls run with `claude -p`, not `--bg`; `crew attach` is crew's own view of a running call, with commands to the driver; the migration is one cutover with a planned upgrade; and a note from the lead goes through the driver, into the running call when it can. One is left:

1. **Rounds of mixed kinds.** The design takes one kind of round at a time, each ending in a hand-over, so a task with a conflict and comments goes to `WithUser` and straight out again. 078's brief counted 1 round in 127 that mixed kinds, so I'd keep it simple.
