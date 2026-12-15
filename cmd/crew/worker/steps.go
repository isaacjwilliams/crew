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
// is crew or an agent at work; any other name (WithUser, SizeQuestion,
// Blocked) is the task waiting on someone, or done.
type Step interface {
	Name() string // as a stepped record stores it
}

// Session says which session a call runs in.
type Session int

const (
	// WorkerSession is the task's worker session. crew resumes it, or starts
	// it afresh when it can't or shouldn't resume it.
	WorkerSession Session = iota
	// SideSession is a fresh session that no later call resumes.
	SideSession
)

// A Call is the agent call a step makes. The driver adds the step's prompt and
// its deadline.
type Call struct {
	Role    agent.Role
	Session Session
	Model   string // "" for the task's own, or agent.Light
	Schema  []byte // the JSON Schema its return is held to: Schema of the step's result
}

// A Caller is a step that makes an agent call.
type Caller interface {
	Step
	Call() Call
}

// BaseChecked is a step that checks the branch is on its base as it starts.
// A conflict found there can only send the task back to one of these.
type BaseChecked interface {
	Step
	baseChecked()
}

// once is embedded in every step a task can still leave: what can happen to a
// task wherever it is.
type once struct{}

// withPR is embedded in every step after the PR is open: only those can merge.
type withPR struct{ once }

// The first run.
type (
	Implementing   struct{ once }
	Exhaling       struct{ once }
	CheckingSize   struct{ once }
	ProposingSplit struct{ once }
	SizeQuestion   struct {
		once
		Plan SplitPlan `json:"plan"`
	}
	Observing          struct{ once }
	AddressingObserver struct{ once }
	SecurityReviewing  struct{ once }
	AddressingSecurity struct{ once }
	GatheringEvidence  struct{ once }
	FixingEvidence     struct{ once } // after a failed gate; a PR may be open
	OpeningPR          struct{ once }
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
	ResolvingRestack struct{ withPR }
	Retargeting      struct {
		withPR
		Base string `json:"base"` // the branch the PR is to target
	}
)

// Steps that come both before the PR and after it. They have no Merged: the
// driver sees a merge while a task is in one of them at run time.
type (
	// Resolving settles a conflict in a call, then goes back to the step that
	// found it.
	Resolving struct {
		once
		Then BaseChecked
	}
	// Blocked waits on an answer to a question asked from a step, by its call or
	// by crew at a retry limit, then resumes that step with the answer in its
	// prompt.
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
func (Reviewing) Name() string          { return "reviewing" }
func (AddressingReview) Name() string   { return "addressing-review" }
func (HandingOver) Name() string        { return "handing-over" }
func (WithUser) Name() string           { return "with-user" }
func (MergingBase) Name() string        { return "merging-base" }
func (FixingCI) Name() string           { return "fixing-ci" }
func (Answering) Name() string          { return "answering" }
func (Restacking) Name() string         { return "restacking" }
func (ResolvingRestack) Name() string   { return "resolving-restack" }
func (Retargeting) Name() string        { return "retargeting" }
func (Resolving) Name() string          { return "resolving" }
func (Blocked) Name() string            { return "blocked" }
func (SplitChosen) Name() string        { return "split-chosen" }
func (Stopped) Name() string            { return "stopped" }
func (Trying) Name() string             { return "trying" }
func (Delivered) Name() string          { return "delivered" }
func (Abandoned) Name() string          { return "abandoned" }

// The calls, as the design's steps table gives them: a worker call is the
// implementer in the task's worker session, on the task's model.
func (Implementing) Call() Call       { return workerCall[Implemented]() }
func (Exhaling) Call() Call           { return workerCall[Exhaled]() }
func (ProposingSplit) Call() Call     { return workerCall[SplitPlan]() }
func (AddressingObserver) Call() Call { return workerCall[Addressed]() }
func (AddressingSecurity) Call() Call { return workerCall[Addressed]() }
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

// Reviewing's call is the Claude reviewer's. Codex, when it's on, runs as
// crew's own process beside it, not through the agent.
func (Reviewing) Call() Call {
	return Call{Role: agent.Reviewer, Session: SideSession, Schema: Schema[Reviewed]()}
}

// ResolvingRestack is today's restack session: a fresh one, on a light model.
func (ResolvingRestack) Call() Call {
	return Call{Role: agent.Implementer, Session: SideSession, Model: agent.Light, Schema: Schema[Resolved]()}
}

func workerCall[R any]() Call {
	return Call{Role: agent.Implementer, Session: WorkerSession, Schema: Schema[R]()}
}

func (Exhaling) baseChecked()          {}
func (Observing) baseChecked()         {}
func (GatheringEvidence) baseChecked() {}
func (Reviewing) baseChecked()         {}
func (HandingOver) baseChecked()       {}

// FixingEvidence, AddressingReview and AddressingSecurity aren't BaseChecked:
// each works on the head the judging step before it read, so a rebase inside
// it would move the head under the findings or failed checks it was given.
