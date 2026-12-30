// Package agent is the one interface between crew and the agent that does a
// step's work: crew starts a call through it, steers the call, follows what it
// does and reads back what each turn returned. Nothing here names an agent:
// each implementation is a package of its own, and Contract is the promises
// every one of them keeps.
package agent

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// An Agent starts calls and reads back what they did.
type Agent interface {
	// Start starts a call and sends it spec.Prompt. The call runs on after
	// whatever started it has gone (the Contract's A17): only its input
	// closing, or its group ending, ends it. A resume the agent can't make is
	// no error here: the call's turn ends with ErrCannotResume. Nor is a new
	// session under an ID already in use: the agent refuses it once the call
	// has started, and the call says why in a Diagnostic.
	Start(spec Spec) (Call, error)
	// Read decodes the output of the call spec started, from offset on, into
	// events, and says where the next read starts. It reads only spec and the
	// call's Output file, so it works whoever started the call, while the call
	// runs or after it has ended. A line the call is still writing is left for
	// the next read. Whatever the call says besides the agent's own output
	// comes back as Diagnostic events, in order among the rest.
	Read(spec Spec, offset int64) (events []Event, next int64, err error)
	// Cold says whether resuming a session idle that long, whose last request
	// sent contextTokens, would cost more than starting a fresh one.
	Cold(idle time.Duration, contextTokens int) bool
	// Fingerprint changes whenever a fresh call of role would start with
	// other instructions or settings from crew than a session of the role
	// started with, so crew doesn't resume a session that started with
	// others. Obligation A18 says what counts.
	Fingerprint(role Role) string
}

// A Call is a running call. Only what started it holds it: anyone else follows
// the call through Agent.Read, and ends it through its group.
type Call interface {
	// Send writes a message into the call and returns the ID it gave the
	// message. A Taken event with that ID comes once the agent has taken the
	// message in: once the tools running have finished, or at once when the
	// turn had ended, as the start of a new turn.
	Send(text string) (id string, err error)
	// Interrupt ends the call's turn, and whatever it was running, as Ctrl-C
	// ends one. The turn's TurnEnded holds ErrInterrupted, the call stays up,
	// and the session keeps the turn as far as it got.
	Interrupt() error
	// CloseInput says no more messages come. The call finishes the turn it's
	// in, or stops it and says so, then exits once its background work is
	// done. Closing the input of a call that has exited does nothing.
	CloseInput() error
	// Wait waits for the call to exit. It returns an error when the call
	// didn't exit of its own accord: it crashed, or its group was ended.
	Wait() error
}

// A Role is who runs a call, by crew's name for it. The implementation
// chooses what a role's calls load and what they may do. Most roles load an
// agent definition whole: its instructions, its tools and its default model.
// So a call picks a role for its instructions, not for its name. "" is none:
// the call's prompt carries all its instructions.
type Role string

const (
	Implementer Role = "implementer"
	Observer    Role = "casual-observer"
	// Gardener proposes refactors of recently merged changes, and Misses
	// proposes fixes for what the user's reviews found after automated review.
	Gardener Role = "gardener"
	Misses   Role = "misses"
	// Reviewer is an automated review's reviewer, and nothing else: it loads
	// the whole review rubric.
	Reviewer Role = "reviewer"
	// Summarizer says in a few words what a background command does, for the
	// live view. It loads no agent definition: the call's prompt carries its
	// instructions, and the role chooses only what it may do.
	Summarizer Role = "summarizer"
	// EvidenceJudge says whether an acceptance criterion's evidence still holds
	// after a change. Like Summarizer, it loads no agent definition.
	EvidenceJudge Role = "evidence-judge"
)

// Light is the model a call runs on when its step asks for a lighter one than
// the task's: the implementation picks it.
const Light = "light"

// A Spec is everything a call starts from.
type Spec struct {
	Role    Role
	Session string // the session's ID: one crew chose for a new session, or one to resume
	Resume  bool
	Prompt  string // the call's first message
	// Schema is the JSON Schema each turn's result is held to. A call with
	// none returns no result: the agent's answer is each turn's Message. A
	// schema has no "$" keyword, so it writes nested objects out in place:
	// Claude Code refuses a draft 2020-12 $schema, and no schema with a $ref
	// has been sent to it.
	Schema []byte
	Model  string // the task's model, Light, or "" for the agent's default
	Effort string // "" for the agent's default
	// Dirs are the directories the call may use besides its group's Dir, where
	// it works: crew's home, say.
	Dirs []string
	// BackgroundWait is how long the call waits, idle, for background work
	// once a turn has ended: with none, it waits as long as the work takes,
	// as a step's call does. A call that must end soon, such as the agent
	// contract's checks, sets one.
	BackgroundWait time.Duration
	// Output is the file the call writes what it does to, as it does it, in the
	// agent's own format. Only Read decodes it.
	Output string
	// Group holds every process the call starts, the agent's own included, so
	// ending the group ends them all. The call works in its Dir, such as
	// the task's worktree.
	Group proc.Group
}

// An Event is one thing a call did, as Read decodes it from the call's output.
// Agent is "" for the call's own agent; for a subagent, it's the ID of the
// ToolCall that started it.
type Event interface{ event() }

type (
	Said     struct{ Agent, Text string }
	ToolCall struct{ Agent, ID, Tool, Input string }
	ToolDone struct {
		Agent, ID, Output string
		Failed            bool
	}
	// TurnBegan comes before anything the call's agent says in a turn.
	TurnBegan struct{}
	// TurnEmpty ends a turn that had nothing to do, and returned nothing.
	TurnEmpty struct{}
	// Queued is a message from Call.Send that waits in the call to be taken in.
	Queued struct{ ID string }
	// Taken is a message from Call.Send, taken in.
	Taken struct{ ID string }
	// Background is what runs in the background now, each by its description:
	// none once it has all ended. IDs are the same work's, in the same order.
	Background struct{ Running, IDs []string }
	// Told is background work the agent now knows has ended, by its ID in
	// Background: it was told in the turn under way, or stopped the work itself.
	// Work that ends untold starts a turn that tells it. Told comes before the
	// event that ends its turn. One that comes between turns told no agent: a
	// call that's being ended may write it.
	Told struct{ ID string }
	// Diagnostic is something said about the call rather than by its agent:
	// a warning beside its answer, or why the agent, or what starts it,
	// couldn't run.
	Diagnostic struct{ Text string }
	// Retrying is a request to the agent's service that failed, and that the
	// agent is about to send again. It may go on for longer than a caller waits.
	Retrying struct{}
	// TurnEnded ends each turn that isn't empty. A later turn's return replaces
	// an earlier one's.
	TurnEnded struct{ Return Return }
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
func (Diagnostic) event() {}
func (Retrying) event()   {}
func (TurnEnded) event()  {}

// Return is what a turn gives back.
type Return struct {
	Result  json.RawMessage // meets Spec.Schema; nil when Err is set, and when there's no Schema
	Session string
	Turns   int
	Usage   Usage
	Err     error // nil, ErrInterrupted, ErrNoResult, ErrCannotResume, a UsageLimit, a NoService or a Failed
	// Message is the agent's last words in the turn, as far as the agent
	// reports them: in a call with no Schema, its answer. An agent may leave
	// it empty beside a Result, which is then the answer.
	Message string
}

// Usage is tokens, and what the agent says they cost, kept apart by the model
// that spent them, by the agent's name for it. A Return's are the session's
// totals so far: every turn and subagent of this call, and of the session's
// earlier calls that exited of their own accord. So a later Return's are never
// less, for any model. Context is the last request's size, never a total.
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

// Total is every model's spend together.
func (u Usage) Total() Spend {
	var t Spend
	for _, s := range u.Models {
		t = t.Plus(s)
	}
	return t
}

// Plus is s and o together.
func (s Spend) Plus(o Spend) Spend {
	return Spend{Input: s.Input + o.Input, CacheWrite: s.CacheWrite + o.CacheWrite, CacheRead: s.CacheRead + o.CacheRead,
		Output: s.Output + o.Output, Dollars: s.Dollars + o.Dollars}
}

// Tokens is how many tokens s counts, of every kind.
func (s Spend) Tokens() int { return s.Input + s.CacheWrite + s.CacheRead + s.Output }

// Minus is s without o.
func (s Spend) Minus(o Spend) Spend {
	return Spend{Input: s.Input - o.Input, CacheWrite: s.CacheWrite - o.CacheWrite, CacheRead: s.CacheRead - o.CacheRead,
		Output: s.Output - o.Output, Dollars: s.Dollars - o.Dollars}
}

var (
	ErrInterrupted = errors.New("the turn was interrupted")
	ErrNoResult    = errors.New("the turn ended without a result that meets the schema")
	// ErrCannotResume: the agent can't resume the session the call was to
	// resume, so resuming it again won't help: start a fresh session. An
	// implementation returns it only when that holds. A refusal that a retry
	// might get past is another kind.
	ErrCannotResume = errors.New("the agent can't resume that session")
)

// UsageLimit: the account behind the agent reached a limit. No call can start
// until Until, which is zero when the agent didn't say.
type UsageLimit struct{ Until time.Time }

func (UsageLimit) Error() string { return "usage limit reached" }

// NoService: the agent couldn't use its service, for a reason that has nothing to
// do with what it was asked: it was offline, signed out or turned away for now.
// Why is in the agent's words.
type NoService struct{ Why string }

func (n NoService) Error() string { return n.Why }

// Failed is any other error the agent reported, in its words.
type Failed struct{ Why string }

func (f Failed) Error() string { return f.Why }
