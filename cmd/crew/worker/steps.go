// Package worker is the worker's state machine: every step a task can be in,
// as a type of its own, and every move between steps, as a method on the step
// it leaves that returns the step it enters. A move the machine doesn't allow
// has no method, so it doesn't compile. plans/worker-state-machine.md is the
// design.
//
// The package holds the machine's shape and nothing that runs it: the driver
// picks each move, from a step's result and the records.
package worker

import "github.com/isaacjwilliams/crew/cmd/crew/agent"

// A Step is where a task is. A step named for an action (Exhaling, Answering)
// is crew or an agent at work; any other name (WithUser, WithReader,
// SizeQuestion, BaseQuestion, Blocked) is the task waiting on someone, or done.
type Step interface {
	Name() string // as a stepped record stores it
}

// Session says which session a call runs in.
type Session int

const (
	// WorkerSession is the task's worker session. crew resumes it, or starts
	// it afresh when it can't or shouldn't resume it.
	WorkerSession Session = iota
	// SideSession is a fresh session of the call's own. Only the step's next
	// call resumes it, and only when crew refused this one's return.
	SideSession
)

// A Call is the agent call a step makes. The driver adds the step's prompt.
type Call struct {
	Role    agent.Role
	Session Session
	Model   string // "" for the task's own, or agent.Light
	Schema  []byte // what the call returns is held to: Schema of the step's result
}

// A Caller is a step that makes an agent call.
type Caller interface {
	Step
	Call() Call
}

// BaseChecked is a step that checks the branch is on its base as it starts.
// A conflict found there can only send the task back to one of these.
// Reading a whole branch is costly, so the check comes first: a rebase after
// the reading replaces the commits, and reading them again is paid for twice.
type BaseChecked interface {
	Step
	baseChecked()
}

// Settling is a step whose call settles a conflict that stopped crew.
type Settling interface {
	Caller
	ToSettle() Conflict
}

// Resting is a step in which crew has nothing to run: the task waits on someone
// outside crew, or has ended.
type Resting interface {
	Step
	resting()
}

// ongoing is embedded in every step but the two that end a task, Delivered
// and Abandoned. It gives each the move a task can make wherever it is:
// Abandon.
type ongoing struct{}

// Ongoing is a step the task hasn't ended in: every step but Delivered and
// Abandoned.
type Ongoing interface {
	Step
	Abandon() Abandoned
}

// withPR is embedded in every step a task's PR can merge from, and gives each
// Merged. A task with pr_mode none has no PR, and still reaches some of them.
type withPR struct{ ongoing }

// raisable is embedded in the steps where the driver can still send a task back
// to the exhale and the observer it skipped, and gives each RiskRaised. The steps
// between them, where findings or a fix are in hand, go on to one that has it.
type raisable struct{ ongoing }

// Raisable is a step a task goes back to Exhaling from, when its risk was raised
// to high after it skipped the exhale or the observer.
type Raisable interface {
	Step
	RiskRaised() Exhaling
}

// ChangesNoCode is a step whose call works in the task's worktree and must leave
// the branch's head where it found it: its result is about that head.
type ChangesNoCode interface {
	Caller
	changesNoCode()
}

// WritesBody is a step that puts the PR's whole body on GitHub, evidence included:
// OpeningPR with a new PR, HandingOver with one that's open.
type WritesBody interface {
	Step
	writesBody()
}

// The first run.
type (
	Implementing   struct{ ongoing }
	Exhaling       struct{ ongoing }
	CheckingSize   struct{ ongoing }
	ProposingSplit struct{ ongoing }
	SizeQuestion   struct {
		ongoing
		Question string `json:"question"` // the split question's ID
	}
	Observing          struct{ raisable }
	AddressingObserver struct{ ongoing }
)

// From the PR on.
type (
	Reviewing struct {
		withPR
		Review int `json:"review"` // in this pass, from 1
	}
	AddressingReview struct {
		withPR
		Review int `json:"review"` // the review whose findings it addresses
	}
	HandingOver struct{ withPR }
	WithUser    struct{ withPR } // pr-open: the task waits on the user
	MergingBase struct{ withPR } // crew merges the base for a conflict
	FixingCI    struct{ withPR }
	Answering   struct{ withPR }
	Restacking  struct {
		withPR
		Target string `json:"target"` // the commit it rebases onto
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
		Base string `json:"base"` // the branch the PR is to target
	}
)

// Steps that come both before the PR and after it. They have no Merged: the
// driver sees a merge while a task is in one of them at run time.
type (
	// A task comes back to these five with its PR open after a refused
	// hand-over or a conflict with its base.
	//
	// SecurityReviewing judges the change's security. ReviewOwed is
	// GatheringEvidence's, kept through the security review and its fixes.
	SecurityReviewing struct {
		raisable
		ReviewOwed bool `json:"review_owed,omitempty"`
	}
	AddressingSecurity struct {
		ongoing
		ReviewOwed bool `json:"review_owed,omitempty"`
	}
	// GatheringEvidence runs the check of each criterion with no evidence for the
	// branch's work as it is now. ReviewOwed says the branch holds a change that
	// no review has read and that is owed one: a FixingEvidence or
	// AddressingSecurity fix, a resolution JudgingResolution sent for review, or
	// a commit made at a step that changes no code (Committed) or while the PR
	// waited to open (WorkChanged).
	GatheringEvidence struct {
		raisable
		ReviewOwed bool `json:"review_owed,omitempty"`
	}
	// FixingEvidence fixes a failed gate, and keeps the review owed through
	// the fix.
	FixingEvidence struct {
		ongoing
		ReviewOwed bool `json:"review_owed,omitempty"`
	}
	// OpeningPR writes the PR's text, and crew opens the PR with it. TextOnly
	// says the PR is open, and the hand-over found no text recorded for it.
	OpeningPR struct {
		raisable
		TextOnly bool `json:"text_only,omitempty"`
	}
	// ShorteningEvidence rewrites what the evidence says for the PR, when the
	// PR's body has no room for it as recorded. The evidence on record stays as it
	// is. Then is the step that was about to write the body.
	ShorteningEvidence struct {
		ongoing
		Then WritesBody
	}
	// Resolving settles a conflict in a call, then goes back to the step that
	// found it.
	Resolving struct {
		ongoing
		Conflict Conflict
		Then     BaseChecked
	}
	// A Conflict is what stopped crew from bringing the branch up to its base, for
	// a call to settle: a merge or a rebase that conflicts, or one that uncommitted
	// changes are in the way of, say.
	Conflict struct {
		Was   Commit `json:"was"`             // the branch's newest commit when crew stopped, here or on origin
		Onto  Commit `json:"onto"`            // the base's commit the branch has to hold
		Merge bool   `json:"merge,omitempty"` // the base is merged in, and the branch keeps every commit; else its own commits move onto Onto
		// Leaves are for a move: they and the commits before them aren't the
		// task's own, so the branch leaves behind those that Onto lacks.
		Leaves []string `json:"leaves,omitempty"`
	}
	// Blocked waits on an answer to a question asked from a step, by its call or
	// by crew (at a retry limit, or for a refused hand-over or failed checks that
	// need the lead), then resumes that step with the answer in its prompt.
	Blocked struct {
		ongoing
		Question string // the question record's ID
		Then     Caller
	}
	// BaseQuestion waits on an answer to a question about the task's base, from
	// the step whose base check asked it, then goes back to that step. It isn't
	// a Blocked, since a step that checks its base may make no call: HandingOver
	// makes none.
	BaseQuestion struct {
		ongoing
		Question string // the question record's ID
		Then     BaseChecked
	}
	// SplitChosen waits on the lead to open the pieces and abandon this task.
	SplitChosen struct{ ongoing }
	// Stopped holds a task the user stopped, until they release it. Nothing
	// restarts it on its own.
	Stopped struct {
		ongoing
		Then Caller
	}
	// Trying is a spike's one call.
	Trying struct{ ongoing }
	// WithReader is a spike that has concluded: its report waits on its reader.
	WithReader struct {
		ongoing
		// Reader is who reads the report, as a question names who answers it:
		// goal-lead or user. It's on record for people: crew decides nothing from it.
		Reader string `json:"reader"`
	}
	Delivered struct{} // merged, or a spike whose reader is through with its report
	Abandoned struct{}
)

func (Implementing) Name() string       { return "implementing" }
func (Exhaling) Name() string           { return "exhaling" }
func (CheckingSize) Name() string       { return "checking-size" }
func (ProposingSplit) Name() string     { return "proposing-split" }
func (SizeQuestion) Name() string       { return "size-question" }
func (Observing) Name() string          { return "observing" }
func (AddressingObserver) Name() string { return "addressing-observer" }
func (SecurityReviewing) Name() string  { return "security-reviewing" }
func (AddressingSecurity) Name() string { return "addressing-security" }
func (GatheringEvidence) Name() string  { return "gathering-evidence" }
func (FixingEvidence) Name() string     { return "fixing-evidence" }
func (OpeningPR) Name() string          { return "opening-pr" }
func (ShorteningEvidence) Name() string { return "shortening-evidence" }
func (Reviewing) Name() string          { return "reviewing" }
func (AddressingReview) Name() string   { return "addressing-review" }
func (HandingOver) Name() string        { return "handing-over" }
func (WithUser) Name() string           { return "with-user" }
func (MergingBase) Name() string        { return "merging-base" }
func (FixingCI) Name() string           { return "fixing-ci" }
func (Answering) Name() string          { return "answering" }
func (Restacking) Name() string         { return "restacking" }
func (ResolvingRestack) Name() string   { return "resolving-restack" }
func (JudgingResolution) Name() string  { return "judging-resolution" }
func (Retargeting) Name() string        { return "retargeting" }
func (Resolving) Name() string          { return "resolving" }
func (Blocked) Name() string            { return "blocked" }
func (BaseQuestion) Name() string       { return "base-question" }
func (SplitChosen) Name() string        { return "split-chosen" }
func (Stopped) Name() string            { return "stopped" }
func (Trying) Name() string             { return "trying" }
func (WithReader) Name() string         { return "with-reader" }
func (Delivered) Name() string          { return "delivered" }
func (Abandoned) Name() string          { return "abandoned" }

// The calls, as the design's steps table gives them: a worker call is the
// implementer in the task's worker session, on the task's model.
func (Implementing) Call() Call       { return workerCall[Implemented]() }
func (Exhaling) Call() Call           { return workerCall[Exhaled]() }
func (ProposingSplit) Call() Call     { return workerCall[SplitPlan]() }
func (AddressingObserver) Call() Call { return workerCall[Addressed]() }
func (AddressingSecurity) Call() Call { return workerCall[SecurityAddressed]() }
func (GatheringEvidence) Call() Call  { return workerCall[Gathered]() }
func (FixingEvidence) Call() Call     { return workerCall[Fixed]() }
func (OpeningPR) Call() Call          { return workerCall[PRText]() }
func (AddressingReview) Call() Call   { return workerCall[ReviewAddressed]() }
func (FixingCI) Call() Call           { return workerCall[CIExplained]() }
func (Answering) Call() Call          { return workerCall[Answered]() }
func (Resolving) Call() Call          { return workerCall[Resolved]() }
func (Trying) Call() Call             { return workerCall[Concluded]() }

func (Observing) Call() Call {
	return Call{Role: agent.Observer, Session: SideSession, Model: agent.Light, Schema: Schema[Observed]()}
}

// SecurityReviewing runs /security-review, which needs no profile of its own.
func (SecurityReviewing) Call() Call {
	return Call{Role: agent.Implementer, Session: SideSession, Schema: Schema[SecurityReviewed]()}
}

// Reviewing's call is the Claude reviewer's, which returns its own report. Codex,
// when it's on, runs as crew's own process beside it, not through the agent. crew
// makes the Reviewed that the step's moves take from the two reports.
func (Reviewing) Call() Call {
	return Call{Role: agent.Reviewer, Session: SideSession, Schema: Schema[Report]()}
}

// ResolvingRestack is today's restack session: a fresh one, on a light model.
// It never resumes the worker's session, which costs far more, mostly to reread
// its long conversation. It assumes Sonnet can settle a restack from its prompt
// alone.
func (ResolvingRestack) Call() Call {
	return Call{Role: agent.Implementer, Session: SideSession, Model: agent.Light, Schema: Schema[Resolved]()}
}

// JudgingResolution reads only the resolution, so a light model is enough:
// the heavy judgment is the review it may ask for. It has no role, since no
// agent definition's instructions fit so narrow a look: its prompt carries
// them.
func (JudgingResolution) Call() Call {
	return Call{Session: SideSession, Model: agent.Light, Schema: Schema[ResolutionJudged]()}
}

// ShorteningEvidence reads only the evidence, which its prompt carries, so the
// worker's long conversation would be a cost and no help. It has no role, for
// JudgingResolution's reason. It runs on the task's own model: what it writes is all
// the PR shows of each check, and crew can't tell whether it still says what ran.
func (ShorteningEvidence) Call() Call {
	return Call{Session: SideSession, Schema: Schema[EvidenceShortened]()}
}

func workerCall[R any]() Call {
	return Call{Role: agent.Implementer, Session: WorkerSession, Schema: Schema[R]()}
}

func (Exhaling) baseChecked()          {}
func (Observing) baseChecked()         {}
func (GatheringEvidence) baseChecked() {}
func (Reviewing) baseChecked()         {}
func (HandingOver) baseChecked()       {}

func (OpeningPR) writesBody()   {}
func (HandingOver) writesBody() {}

func (r Resolving) ToSettle() Conflict        { return r.Conflict }
func (r ResolvingRestack) ToSettle() Conflict { return r.Conflict }

// FixingEvidence, AddressingObserver, AddressingReview and AddressingSecurity
// aren't BaseChecked: each works on the head the judging step before it read, so
// a rebase inside it would move the head under the findings or failed checks it
// was given.

func (SecurityReviewing) changesNoCode()  {}
func (GatheringEvidence) changesNoCode()  {}
func (OpeningPR) changesNoCode()          {}
func (ShorteningEvidence) changesNoCode() {}
func (JudgingResolution) changesNoCode()  {}

// The steps that wait on someone, then the two that end a task.

func (SizeQuestion) resting() {}
func (Blocked) resting()      {}
func (BaseQuestion) resting() {}
func (SplitChosen) resting()  {}
func (Stopped) resting()      {}
func (WithUser) resting()     {}
func (WithReader) resting()   {}
func (Delivered) resting()    {}
func (Abandoned) resting()    {}
