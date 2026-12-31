package agent

// The Contract: the promises every implementation keeps, as checks that run
// against any of them. contract/agent/README.md states each one; the tag above
// each check names it there. agenttest's tests run them against its fake, and
// crew doctor --with-agents runs them against a real agent, so they live here
// rather than in a test file. An agent's own checks can build on two of them:
// Ask and EndsWithGroup.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// A Check is one promise every implementation keeps.
type Check struct {
	Obligation string // the obligation it checks, as contract/agent/README.md tags it: "A1"
	Name       string // what it promises, as crew doctor prints it
	// Commands are the commands its prompts run, hold among them, for an
	// agent that has to be allowed to run each.
	Commands []string
	// Run checks the promise against impl, in dir, a scratch directory of its
	// own.
	Run func(ctx context.Context, impl Implementation, dir string) error
}

// An Implementation is an agent the Contract's checks run against: how to make
// one, and the help it gives the checks in setting up what they need.
type Implementation struct {
	// New makes an agent. Each shares nothing in memory with the others, as
	// two crew processes would.
	New func() Agent
	// Instruct makes crew give role instructions, which are steps in the
	// checks' forms, in place of any it gave the role before: the agents New
	// makes from then on start the role's calls with them.
	Instruct func(role Role, instructions string) error
	// StarterCommand is the command, not yet started, for a process that
	// starts a call and may go before the call ends, as crew's own may: it
	// runs ServeStarter with an agent like New's. A17 needs it.
	StarterCommand func() (*exec.Cmd, error)
	// Model is a model the agent has that is neither its default nor its
	// light one. A20 asks for it, so a call that ran on either of those
	// instead shows in its usage.
	Model Model
}

// A Model is a model by two names: Name, which a call asks for it by as
// Spec.Model, and UsagePrefix, which starts the name a call's usage keeps its
// spend under. They may differ: an agent may run "haiku" and report its spend
// under the full name of whichever Haiku that is now.
type Model struct{ Name, UsagePrefix string }

// UnknownModel is a model no agent has. A21's call asks for it.
const UnknownModel = "crew-no-such-model"

// Contract is every Check, in the order crew doctor prints them. Each runs in a
// directory that holds the commands its prompts run: check, at the end of this
// file, writes them.
var Contract = []Check{
	check("A1", "a call returns a result that meets its schema, in the session crew chose, with the usage and cost of every turn so far", checkResult),
	check("A2", "a call that can't meet its schema returns no result", checkNoResult),
	check("A3", "a resumed call carries on its session", checkResume),
	check("A4", "a call's events show each turn starting before the agent speaks in it, its text, its tool calls, a subagent's text, and background work starting and ending", checkEvents),
	check("A5", "a message sent into a call is queued and then taken in, under its ID, and one sent after its turn ended starts another", checkTaken),
	check("A6", "an interrupt ends the turn and what it was running, and a call resuming the session carries on from it", checkInterrupt, "echo"),
	check("A7", "a call whose input closes mid-turn finishes its turn or stops, and says which", checkInputClosed),
	check("A8", "a call exits only once its background work is done, and starts a turn when that ends between turns", checkBackground, "./await", "touch"),
	check("A9", "ending a call's group leaves nothing it started running, and the call exits with an error", checkGroup, "./leave"),
	check("A10", "reading a running call's output in pieces gives the same events as reading it whole", checkPieces),
	check("A11", "a call's events can be read before its turn ends", checkBeforeTurnEnds),
	check("A12", "a reader that didn't start a call reads the same events as the one that did", checkOtherReader),
	check("A13", "a resume the agent can't make ends its only turn saying the session can't be resumed, and does nothing else", checkCannotResume),
	check("A14", "a call with no schema returns its answer as text, with no result and no error", checkNoSchema),
	check("A15", "a call passes on what's said besides its agent's output, such as why the agent refused a new session under an ID in use", checkDiagnostic),
	check("A16", "a call works in its group's directory", checkDirectory),
	check("A17", "a call runs on after the process that started it has gone", checkOutlivesStarter, "./await"),
	check("A18", "a role's fingerprint changes when, and only when, the instructions crew gives the role change, and a fresh call of the role starts with them", checkFingerprint),
	check("A19", "a call reads and writes files in the extra directories it's given", checkExtraDirs),
	check("A20", "a call runs on the model it asks for", checkModel),
	check("A21", "a failure the agent reports comes back as a failure, in its words", checkFailure),
	check("A22", "an agent is told of background work that ends during a turn, in that turn or in one that starts after it", checkBackgroundInTurn, "./await"),
	check("A23", "a call ended after its turn, while background work runs, starts no turn", checkEndedBetweenTurns, "./await"),
}

// Contract: agent/A1
// The first turn says more than the second, so a usage of one turn alone would
// be less on the second turn than on the first.
func checkResult(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", answerSchema,
		say("This sentence is here to give the first turn more to say than the second one has."),
		answers("ok"))
	if err != nil {
		return err
	}
	defer r.end()
	first, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if err := wantAnswer(first, "ok"); err != nil {
		return err
	}
	if first.Session != r.spec.Session {
		return fmt.Errorf("the turn returned session %q, not %q, the one it was started with", first.Session, r.spec.Session)
	}
	if spent := first.Usage.Total(); first.Turns < 1 || spent.Output < 1 || spent.Dollars <= 0 {
		return fmt.Errorf("the turn returned no turns, no output tokens or no cost: %+v", first)
	}
	if _, err := r.send(prompt("", answers("walrus"))); err != nil {
		return err
	}
	second, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if err := wantAnswer(second, "walrus"); err != nil {
		return err
	}
	if err := countsAll(second.Usage, first.Usage); err != nil {
		return fmt.Errorf("the second turn's usage isn't the total of both turns: %w", err)
	}
	return r.finish(ctx)
}

// Contract: agent/A2
func checkNoResult(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", impossibleSchema, returns(`{"n":4}`))
	if err != nil {
		return err
	}
	defer r.end()
	ret, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if !errors.Is(ret.Err, ErrNoResult) || ret.Result != nil {
		return fmt.Errorf("a turn whose result can't meet its schema returned the error %v and the result %q, not ErrNoResult and no result", ret.Err, ret.Result)
	}
	return r.finish(ctx)
}

// Contract: agent/A14
func checkNoSchema(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", "", say("otter"))
	if err != nil {
		return err
	}
	defer r.end()
	ret, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if ret.Err != nil || ret.Result != nil || ret.Message != "otter" {
		return fmt.Errorf("a turn with no schema that said otter returned %s, with the error %v and the message %q", ret.Result, ret.Err, ret.Message)
	}
	return r.finish(ctx)
}

// Contract: agent/A3
// The first call says more than the resumed one, so a usage of the resumed
// call alone would be less than the first call's.
func checkResume(ctx context.Context, impl Implementation, dir string) error {
	a := impl.New()
	r, err := begin(a, dir, "", answerSchema,
		say("This sentence is here to give the first call more to say than the resumed one has."),
		remember("PELICAN"), answers("ok"))
	if err != nil {
		return err
	}
	defer r.end()
	first, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if err := wantAnswer(first, "ok"); err != nil {
		return err
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	resumed, err := Ask(ctx, a, dir, r.spec.Session, "PELICAN", returnRemembered)
	if err != nil {
		return err
	}
	if err := countsAll(resumed.Usage, first.Usage); err != nil {
		return fmt.Errorf("the resumed call's usage doesn't count the first call's: %w", err)
	}
	return nil
}

// countsAll is nil when later's usage counts all of earlier's, and more:
//   - each model's tokens and dollars are at least what they were in earlier;
//   - the dollars in all are more than earlier's.
func countsAll(later, earlier Usage) error {
	for model, e := range earlier.Models {
		if l := later.Models[model]; l.Input < e.Input || l.CacheWrite < e.CacheWrite || l.CacheRead < e.CacheRead ||
			l.Output < e.Output || l.Dollars < e.Dollars {
			return fmt.Errorf("%q spent %+v, less than its earlier %+v", model, l, e)
		}
	}
	if l, e := later.Total().Dollars, earlier.Total().Dollars; l <= e {
		return fmt.Errorf("it cost $%g in all, no more than the earlier $%g", l, e)
	}
	return nil
}

// Contract: agent/A4
func checkEvents(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", answerSchema,
		say("Starting."),
		foreground("./hold 1"),
		subagentSays("Hello from the subagent."),
		background("./hold 2"),
		answers("ok"))
	if err != nil {
		return err
	}
	defer r.end()
	if _, err := r.turn(ctx); err != nil {
		return err
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	calls := map[string]bool{} // the IDs of the call's own tool calls
	var inTurn, said, called, done, subagentSaid, running, ended bool
	started, identified := true, true // until an event shows otherwise
	for _, e := range r.events {
		switch e := e.(type) {
		case TurnBegan:
			inTurn = true
		case TurnEmpty, TurnEnded:
			inTurn = false
		case Said:
			started = started && (e.Agent != "" || inTurn)
			said = said || e.Agent == "" && strings.Contains(e.Text, "Starting")
			subagentSaid = subagentSaid || calls[e.Agent] && strings.Contains(e.Text, "Hello from the subagent")
		case ToolCall:
			started = started && (e.Agent != "" || inTurn)
			calls[e.ID] = e.Agent == ""
			called = called || e.Agent == ""
		case ToolDone:
			done = done || calls[e.ID]
		case Background:
			ended = running && len(e.Running) == 0
			running = running || len(e.Running) > 0
			identified = identified && len(e.IDs) == len(e.Running) && !slices.Contains(e.IDs, "")
		}
	}
	for _, part := range []struct {
		what string
		seen bool
	}{
		{"a turn starting before the agent spoke in it", started}, {"its text", said}, {"a tool call", called}, {"a tool call ending", done}, {"a subagent's text", subagentSaid},
		{"background work starting", running}, {"an ID for all its background work", identified}, {"background work ending", ended},
	} {
		if !part.seen {
			return fmt.Errorf("no event showed %s: %s", part.what, r.heard())
		}
	}
	return nil
}

// Contract: agent/A5
func checkTaken(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", answerSchema, foreground("./hold 5"), answers("done"))
	if err != nil {
		return err
	}
	defer r.end()
	if _, err := next[ToolCall](ctx, r, "a tool call"); err != nil {
		return err
	}
	id, err := r.send(prompt("A change of plan: once the command has ended, take this step in place of returning done.", answers("noted")))
	if err != nil {
		return err
	}
	if err := wantTaken(ctx, r, id, "sent while the tool ran"); err != nil {
		return err
	}
	ret, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if err := wantAnswer(ret, "noted"); err != nil {
		return err
	}
	// The call's turn has ended: a message now starts another.
	id, err = r.call.Send(prompt("", answers("walrus")))
	if err != nil {
		return err
	}
	if err := wantTaken(ctx, r, id, "sent after the turn ended"); err != nil {
		return err
	}
	ret, err = r.turn(ctx)
	if err != nil {
		return err
	}
	if err := wantAnswer(ret, "walrus"); err != nil {
		return err
	}
	return r.finish(ctx)
}

// wantTaken reads on until the message sent under id is queued, then taken in,
// which must happen before the turn it falls in ends. sent says when it was sent, for the
// error.
func wantTaken(ctx context.Context, r *run, id, sent string) error {
	queued := false
	e, err := r.until(ctx, fmt.Sprintf("the message %s to be taken in, or the turn to end", id), func(e Event) bool {
		queued = queued || e == Queued{ID: id}
		_, ended := e.(TurnEnded)
		return ended || e == Taken{ID: id}
	})
	if err != nil {
		return err
	}
	if _, ended := e.(TurnEnded); ended {
		return fmt.Errorf("the turn ended before the message %s (%s) was taken in", id, sent)
	}
	if !queued {
		return fmt.Errorf("no event showed the message %s (%s) queued before it was taken in: %s", id, sent, r.heard())
	}
	return nil
}

// Contract: agent/A6
func checkInterrupt(ctx context.Context, impl Implementation, dir string) error {
	a := impl.New()
	// The command is a list, so hold runs as a child of the shell that runs
	// the command: the interrupt has to end more than the process it started.
	r, err := begin(a, dir, "", answerSchema, remember("OTTER"),
		foreground("./hold 60 interrupted.pid && echo held"), answers("ok"))
	if err != nil {
		return err
	}
	defer r.end()
	pid, err := r.pid(ctx, "interrupted.pid")
	if err != nil {
		return err
	}
	if err := r.refused("before the check could interrupt it", r.call.Interrupt()); err != nil {
		return err
	}
	ret, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if !errors.Is(ret.Err, ErrInterrupted) {
		return fmt.Errorf("the interrupted turn returned %s, with the error %v", ret.Result, ret.Err)
	}
	if len(stillAlive([]int{pid})) > 0 {
		return errors.New("the interrupt left the command it ended running")
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	_, err = Ask(ctx, a, dir, r.spec.Session, "OTTER", returnRemembered)
	return err
}

// Contract: agent/A7
func checkInputClosed(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", answerSchema, foreground("./hold 2"), answers("finished"))
	if err != nil {
		return err
	}
	defer r.end()
	if _, err := next[ToolCall](ctx, r, "a tool call"); err != nil {
		return err
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	ret, err := next[TurnEnded](ctx, r, "the turn to end")
	if err != nil {
		return fmt.Errorf("the call didn't say whether it finished its turn: %w", err)
	}
	if errors.Is(ret.Return.Err, ErrInterrupted) {
		return nil
	}
	return wantAnswer(ret.Return, "finished")
}

// Contract: agent/A8
// The command waits until its turn has ended and the call's input has closed,
// so its end falls between turns however long the turn took. It then runs for
// long enough that a call that didn't wait for it exits first.
func checkBackground(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", answerSchema, background("./await closed; ./hold 2; touch held"), answers("started"))
	if err != nil {
		return err
	}
	defer r.end()
	if _, err := r.turn(ctx); err != nil {
		return err
	}
	if err := r.call.CloseInput(); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "closed"), nil, 0o666); err != nil {
		return err
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "held")); err != nil {
		return fmt.Errorf("the call exited before its background command ended: %w", err)
	}
	return r.wantTold()
}

// Contract: agent/A22
// The turn's other command waits until the background one shows as ended, so
// that end falls inside the turn, and either the turn takes it in or one after
// it does. An agent that ends the turn without waiting passes too, if a turn
// tells it of the end: then the case didn't come up.
func checkBackgroundInTurn(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", answerSchema, background("./hold 1"), foreground("./await ended"), answers("done"))
	if err != nil {
		return err
	}
	defer r.end()
	e, err := r.until(ctx, "its background command, or the turn, to end", func(e Event) bool {
		b, ok := e.(Background)
		return ok && len(b.Running) == 0 || isTurnEnded(e)
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "ended"), nil, 0o666); err != nil {
		return err
	}
	if !isTurnEnded(e) {
		if _, err := r.turn(ctx); err != nil {
			return err
		}
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	return r.wantTold()
}

// wantTold says what's wrong when the call, which has exited of its own accord,
// ran no background work, or ran some that no turn told its agent the end of.
func (r *run) wantTold() error {
	var p Progress
	for _, e := range r.events {
		p.Add(e)
	}
	if len(p.told) == 0 {
		return fmt.Errorf("no event showed background work: %s", r.heard())
	}
	if untold := p.untold(); len(untold) > 0 {
		return fmt.Errorf("no turn told the agent that its background work %s had ended: %s", strings.Join(untold, ", "), r.heard())
	}
	return nil
}

// Contract: agent/A23
// The background command waits for a file nothing writes, so it still runs when
// the turn ends, however long the turn took. A turn started by ending the call
// would replace a return that was final.
func checkEndedBetweenTurns(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", answerSchema, background("./await never"), answers("started"))
	if err != nil {
		return err
	}
	defer r.end()
	if _, err := r.turn(ctx); err != nil {
		return err
	}
	if !slices.ContainsFunc(r.events, func(e Event) bool {
		b, ok := e.(Background)
		return ok && len(b.Running) > 0
	}) {
		return fmt.Errorf("no event showed background work: %s", r.heard())
	}
	if _, err := r.spec.Group.End(10 * time.Second); err != nil {
		return err
	}
	if err := r.waitEnded(ctx); err != nil {
		return err
	}
	if err := r.read(); err != nil {
		return err
	}
	// The turn above looked at every event up to its end.
	if slices.Contains(r.events[r.seen:], Event(TurnBegan{})) {
		return fmt.Errorf("a turn started once the call's group had ended: %s", r.heard())
	}
	return nil
}

// Contract: agent/A9
func checkGroup(ctx context.Context, impl Implementation, dir string) error {
	return EndsWithGroup(ctx, impl.New(), dir, []string{"background.pid", "left.pid", "foreground.pid"},
		background("./hold 300 background.pid"),
		foreground("./leave left.pid"),
		foreground("./hold 300 foreground.pid"),
		answers("done"))
}

// EndsWithGroup starts a call of a in dir that takes steps, ends its group, and
// says what's wrong when that leaves the call running, or a process it
// started. Each of those processes writes its pid to one of pidFiles, in dir.
// The group ends once they all have.
func EndsWithGroup(ctx context.Context, a Agent, dir string, pidFiles []string, steps ...string) error {
	r, err := begin(a, dir, "", answerSchema, steps...)
	if err != nil {
		return err
	}
	defer r.end()
	var pids []int
	for _, file := range pidFiles {
		pid, err := r.pid(ctx, file)
		if err != nil {
			return err
		}
		pids = append(pids, pid)
	}
	left, err := r.spec.Group.End(10 * time.Second)
	if err != nil {
		return err
	}
	if len(left) > 0 {
		return fmt.Errorf("ending the group left %v running", left)
	}
	if running := stillAlive(pids); len(running) > 0 {
		return fmt.Errorf("ending the group left %v of %v running", running, pids)
	}
	return r.waitEnded(ctx)
}

// waitEnded waits for the call to exit once its group was ended, which it does
// with an error.
func (r *run) waitEnded(ctx context.Context) error {
	err := r.wait(ctx)
	if ctx.Err() != nil {
		return fmt.Errorf("the call didn't exit once its group ended: %w", ctx.Err())
	}
	if err == nil {
		return errors.New("the call exited with no error, though its group was ended")
	}
	return nil
}

// Contract: agent/A10
func checkPieces(ctx context.Context, impl Implementation, dir string) error {
	a := impl.New()
	return readsInPieces(ctx, a, a, dir)
}

// Contract: agent/A11
func checkBeforeTurnEnds(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", answerSchema, say("Working."), foreground("./hold 3"), answers("ok"))
	if err != nil {
		return err
	}
	defer r.end()
	if _, err := next[ToolCall](ctx, r, "a tool call"); err != nil {
		return err
	}
	if slices.ContainsFunc(r.events, isTurnEnded) {
		return fmt.Errorf("the call's events were read only once its turn had ended: %s", r.heard())
	}
	if _, err := r.turn(ctx); err != nil {
		return err
	}
	return r.finish(ctx)
}

// Contract: agent/A12
func checkOtherReader(ctx context.Context, impl Implementation, dir string) error {
	return readsInPieces(ctx, impl.New(), impl.New(), dir)
}

// readsInPieces starts a call with a and follows it with reader, a read at a
// time while it runs, each read starting where the last one ended. Once the
// call has exited, the events read in pieces must be those a gives for one
// read of its whole output.
func readsInPieces(ctx context.Context, a, reader Agent, dir string) error {
	r, err := begin(a, dir, "", answerSchema,
		say("One."), foreground("./hold 1"), subagentSays("Two."), say("Three."), answers("ok"))
	if err != nil {
		return err
	}
	defer r.end()
	r.reader = reader
	if _, err := r.turn(ctx); err != nil {
		return fmt.Errorf("the reader read no end to the turn: %w", err)
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	pieces := r.events
	whole, _, err := a.Read(r.spec, 0)
	if err != nil {
		return err
	}
	for i := range max(len(pieces), len(whole)) {
		if i >= len(pieces) || i >= len(whole) || !reflect.DeepEqual(pieces[i], whole[i]) {
			return fmt.Errorf("read in pieces, the output gave %d events, and read whole, %d: they differ from event %d on, which in pieces is%s\nand whole is%s",
				len(pieces), len(whole), i+1, describe(pieces[i:min(i+1, len(pieces))]), describe(whole[i:min(i+1, len(whole))]))
		}
	}
	return nil
}

// Contract: agent/A13
//
// No call has started the session it resumes, so no agent can resume it.
func checkCannotResume(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, NewUUID(), answerSchema, answers("ok"))
	if err != nil {
		return err
	}
	defer r.end()
	ret, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if !errors.Is(ret.Err, ErrCannotResume) {
		return fmt.Errorf("a resume the agent can't make ended its turn with %v, not ErrCannotResume", ret.Err)
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	// A resume that can't be made may say why in diagnostics (A15). They
	// aren't work, so only other events count here.
	if did := slices.DeleteFunc(slices.Clone(r.events), isDiagnostic); len(did) != 1 {
		return fmt.Errorf("a resume the agent can't make did more than end its turn: %s", describe(did))
	}
	return nil
}

// Contract: agent/A15
//
// The check needs a call that has something to say about itself, whatever the
// agent: the agent refuses a new session under the ID of one that has already
// run, so its call can only say why. Whether such a call exits with an error, as
// Claude Code's does, is no promise of the Contract's yet, so the check reads
// what it said and not how it exited.
func checkDiagnostic(ctx context.Context, impl Implementation, dir string) error {
	a := impl.New()
	first, err := begin(a, dir, "", answerSchema, answers("ok"))
	if err != nil {
		return err
	}
	defer first.end()
	if _, err := first.turn(ctx); err != nil {
		return err
	}
	if err := first.finish(ctx); err != nil {
		return err
	}
	spec := specIn(dir, answerSchema, answers("walrus"))
	spec.Session = first.spec.Session
	r, err := start(a, spec)
	if err != nil {
		return fmt.Errorf("a new session under an ID in use didn't start a call that could say why: %w", err)
	}
	defer r.end()
	if err := r.call.CloseInput(); err != nil {
		return err
	}
	r.wait(ctx)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("a new session under an ID in use didn't exit: %w", err)
	}
	if err := r.read(); err != nil {
		return err
	}
	saysWhy := func(e Event) bool { d, ok := e.(Diagnostic); return ok && d.Text != "" }
	if !slices.ContainsFunc(r.events, saysWhy) {
		return fmt.Errorf("a new session under an ID in use gave no diagnostic of why: %s", describe(r.events))
	}
	return nil
}

// Contract: agent/A16
//
// The command names both itself and the file it writes by paths relative to
// where it runs, so the file is in dir only if the call runs it there. The check
// looks for the file rather than asking the agent where it is. hold waits no time
// here: it is only what writes the file.
func checkDirectory(ctx context.Context, impl Implementation, dir string) error {
	r, err := begin(impl.New(), dir, "", answerSchema, foreground("./hold 0 worked.pid"), answers("ok"))
	if err != nil {
		return err
	}
	defer r.end()
	if _, err := r.turn(ctx); err != nil {
		return err
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "worked.pid")); err != nil {
		return fmt.Errorf("the call's command didn't run in its group's directory: %w", err)
	}
	return nil
}

// Contract: agent/A19
//
// The extra directories are made outside dir, where the call works, so the
// call can reach them only if the agent was given them. The check asks for
// the agent's own file tools, which it is given its directories for, and looks
// at the files rather than asking the agent. In each extra directory the call
// reads a seed into dir, and writes a word. Each seed and each word is its own
// random text, and none of the seeds is in the prompt, so only reading a
// directory's seed gives its copy.
func checkExtraDirs(ctx context.Context, impl Implementation, dir string) error {
	spec := specIn(dir, answerSchema)
	var steps []string
	seeds, words := [2]string{rand.Text(), rand.Text()}, [2]string{rand.Text(), rand.Text()}
	for i := range 2 { // each directory, so one that's given and left out shows
		extra, err := os.MkdirTemp("", "crew-check-extra-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(extra)
		if err := os.WriteFile(filepath.Join(extra, "seed"), []byte(seeds[i]), 0o644); err != nil {
			return err
		}
		spec.Dirs = append(spec.Dirs, extra)
		steps = append(steps,
			readInto(filepath.Join(extra, "seed"), filepath.Join(dir, fmt.Sprint("copied-", i))),
			writeFile(filepath.Join(extra, "written"), words[i]))
	}
	spec.Prompt = prompt("", append(steps, answers("ok"))...)
	r, err := start(impl.New(), spec)
	if err != nil {
		return err
	}
	defer r.end()
	if _, err := r.turn(ctx); err != nil {
		return err
	}
	if err := r.finish(ctx); err != nil {
		return err
	}
	for i, extra := range spec.Dirs {
		copied, err := os.ReadFile(filepath.Join(dir, fmt.Sprint("copied-", i)))
		if err != nil {
			return fmt.Errorf("the call didn't read the file in the extra directory %s: %w", extra, err)
		}
		// A model's file tool may add a newline at the end of what it writes.
		if got := strings.TrimSpace(string(copied)); got != seeds[i] {
			return fmt.Errorf("the call read %q from the file in the extra directory %s, not %q", got, extra, seeds[i])
		}
		written, err := os.ReadFile(filepath.Join(extra, "written"))
		if err != nil {
			return fmt.Errorf("the call didn't write a file in the extra directory %s: %w", extra, err)
		}
		if got := strings.TrimSpace(string(written)); got != words[i] {
			return fmt.Errorf("the call wrote %q in the extra directory %s, not %q", got, extra, words[i])
		}
	}
	return nil
}

// Contract: agent/A17
// A process of the check's own starts each call, through impl's
// StarterCommand, and goes while the call runs its command: the first time of
// its own accord, the second time ended by a TERM sent to it alone. The
// command waits for a file the check writes only once that process has gone,
// so the turn can't have ended before. Each time, the call's input closes as
// that process goes, so the call ends its turn as A7 has it, and the check
// reads that turn's end from its output.
func checkOutlivesStarter(ctx context.Context, impl Implementation, dir string) error {
	if impl.StarterCommand == nil {
		return errors.New("the implementation has no StarterCommand, so no process of the check's own can start its call")
	}
	for _, way := range []struct {
		what    string
		goes    func(*starter) error
		release string // the file the call's command waits for
	}{
		{"exited of its own accord", (*starter).exit, "exited"},
		{"was ended by TERM", (*starter).term, "termed"},
	} {
		if err := outlivesStarter(ctx, impl, dir, way.goes, way.release); err != nil {
			return fmt.Errorf("once the process that started the call %s: %w", way.what, err)
		}
	}
	return nil
}

// outlivesStarter has impl's starter process start a call in dir, has the
// process go as goes says once the call is running its command, then writes
// release, the file that command waits for, and reads the call's turn to its
// end.
func outlivesStarter(ctx context.Context, impl Implementation, dir string, goes func(*starter) error, release string) error {
	spec := specIn(dir, answerSchema, foreground("./await "+release), answers("finished"))
	defer spec.Group.End(5 * time.Second)
	s, err := startFrom(ctx, impl, spec)
	if err != nil {
		return err
	}
	defer s.end()
	// s started the call, so r has no call or exit to wait for: it only reads
	// the call's output.
	r := &run{reader: impl.New(), spec: spec}
	if _, err := next[ToolCall](ctx, r, "a tool call"); err != nil {
		return err
	}
	if err := goes(s); err != nil {
		return err
	}
	if err := s.gone(ctx); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, release), nil, 0o666); err != nil {
		return err
	}
	ret, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if errors.Is(ret.Err, ErrInterrupted) { // its input closed mid-turn, as A7 allows
		return nil
	}
	return wantAnswer(ret, "finished")
}

// ServeStarter is a starter process's work. It reads a Spec, as JSON, from its
// stdin, starts that call with a, and says "started" on its stdout. Then it
// waits for its stdin to close, and returns, leaving the call to run on.
func ServeStarter(a Agent) error {
	var spec Spec
	if err := json.NewDecoder(os.Stdin).Decode(&spec); err != nil {
		return fmt.Errorf("can't read the call's spec: %w", err)
	}
	if _, err := a.Start(spec); err != nil {
		return err
	}
	if _, err := fmt.Println("started"); err != nil {
		return err
	}
	_, err := io.Copy(io.Discard, os.Stdin)
	return err
}

// A starter is a process of a check's own that has started a call
// (ServeStarter).
type starter struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	exited chan struct{} // closed once the process has exited
}

// startFrom starts impl's starter process, which starts the call spec
// describes, and returns once the process says it has.
func startFrom(ctx context.Context, impl Implementation, spec Spec) (*starter, error) {
	cmd, err := impl.StarterCommand()
	if err != nil {
		return nil, err
	}
	in, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	// The process's stderr is a file, so waiting for it waits for nothing the
	// call may hold open.
	stderr, err := os.Create(spec.Output + ".starter")
	if err != nil {
		return nil, err
	}
	defer stderr.Close()
	said, stdout, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer said.Close()
	cmd.Stdout, cmd.Stderr = stdout, stderr
	stdin, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	stdout.Close()
	if err != nil {
		return nil, err
	}
	s := &starter{cmd: cmd, stdin: stdin, exited: make(chan struct{})}
	go func() {
		cmd.Wait()
		close(s.exited)
	}()
	started := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(said).ReadString('\n')
		if err == nil && line != "started\n" {
			err = fmt.Errorf("it said %q", line)
		}
		started <- err
	}()
	stdin.Write(append(in, '\n')) // a process that can't read it says so
	select {
	case err = <-started:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		s.end()
		why, _ := os.ReadFile(stderr.Name())
		return nil, fmt.Errorf("the process that was to start the call didn't say it had: %w, with stderr %q", err, why)
	}
	return s, nil
}

// exit closes the process's stdin, which tells it to exit.
func (s *starter) exit() error { return s.stdin.Close() }

// term sends the process a TERM, to it alone.
func (s *starter) term() error { return s.cmd.Process.Signal(syscall.SIGTERM) }

// gone waits for the process to exit, for as long as ctx lets it.
func (s *starter) gone(ctx context.Context) error {
	select {
	case <-s.exited:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waited in vain for the process that started the call to exit: %w", ctx.Err())
	}
}

// end ends the process, however the check went, and waits for it to exit.
func (s *starter) end() {
	s.stdin.Close()
	s.cmd.Process.Kill()
	<-s.exited
}

// Contract: agent/A18
//
// What crew gives a role is the implementation's business, so the check gives
// it through Instruct: instructions to remember a word. A fresh call of the
// role, asked for the word, shows which instructions it started with. Each
// fingerprint comes from an agent of its own, as a later crew process would
// take it, and the one before the first call comes from the agent that starts
// it, as crew records it.
//
// Instructions stand for everything crew gives a role: how its settings and
// its subagents reach a call is the implementation's own, so no check can
// change them in every agent. Nor can one change the user's setup, or know
// which of a directory's files an agent loads, so those parts of A18 belong in
// each implementation's own checks too. What each call asks for itself can't
// change a fingerprint: Fingerprint is given only the role.
func checkFingerprint(ctx context.Context, impl Implementation, dir string) error {
	const role = Implementer
	if err := impl.Instruct(role, remember("PELICAN")); err != nil {
		return err
	}
	a := impl.New()
	started := a.Fingerprint(role)
	if err := askInstructed(ctx, a, role, dir, "PELICAN"); err != nil {
		return err
	}
	if now := impl.New().Fingerprint(role); now != started {
		return fmt.Errorf("the fingerprint of %s went from %q to %q while its instructions stayed the same", role, started, now)
	}
	if err := impl.Instruct(role, remember("OTTER")); err != nil {
		return err
	}
	if now := impl.New().Fingerprint(role); now == started {
		return fmt.Errorf("the fingerprint of %s stayed %q when its instructions changed", role, now)
	}
	return askInstructed(ctx, impl.New(), role, dir, "OTTER")
}

// askInstructed starts a fresh call of role, which must answer with word, the
// one the role's instructions told it to remember.
func askInstructed(ctx context.Context, a Agent, role Role, dir, word string) error {
	spec := specIn(dir, answerSchema, returnRemembered)
	spec.Role = role
	r, err := start(a, spec)
	if err != nil {
		return err
	}
	defer r.end()
	ret, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if err := wantAnswer(ret, word); err != nil {
		return fmt.Errorf("a fresh call of %s didn't start with the instructions it was last given: %w", role, err)
	}
	return r.finish(ctx)
}

// Contract: agent/A20
func checkModel(ctx context.Context, impl Implementation, dir string) error {
	spec := specIn(dir, answerSchema, answers("ok"))
	spec.Model = impl.Model.Name
	r, err := start(impl.New(), spec)
	if err != nil {
		return err
	}
	defer r.end()
	ret, err := r.turn(ctx)
	if err != nil {
		return err
	}
	if err := wantAnswer(ret, "ok"); err != nil {
		return err
	}
	output := 0
	for name, spend := range ret.Usage.Models {
		if strings.HasPrefix(name, impl.Model.UsagePrefix) {
			output += spend.Output
		}
	}
	if output < 1 {
		return fmt.Errorf("a call that asked for the model %s spent nothing under a name that starts with %s, but spent under %q",
			impl.Model.Name, impl.Model.UsagePrefix, slices.Sorted(maps.Keys(ret.Usage.Models)))
	}
	return r.finish(ctx)
}

// Contract: agent/A21
//
// No agent has the model the call asks for, so only the agent can say why the
// call fails. Its reason must name the model, and it may give it either way:
//   - the turn ends with an agent.Failed;
//   - the agent refuses the call before its turn starts, as A15's call is
//     refused: with a diagnostic, and an error exit.
func checkFailure(ctx context.Context, impl Implementation, dir string) error {
	spec := specIn(dir, answerSchema, answers("ok"))
	spec.Model = UnknownModel
	r, err := start(impl.New(), spec)
	if err != nil {
		return fmt.Errorf("a call asking for a model the agent doesn't have didn't start a call that could say why: %w", err)
	}
	defer r.end()
	exit, err := r.exit(ctx)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(r.events, isTurnEnded); i >= 0 {
		return wantFailure(r.events[i].(TurnEnded).Return.Err)
	}
	if exit == nil {
		return fmt.Errorf("a call asking for a model the agent doesn't have exited with no error and ended no turn: %s", describe(r.events))
	}
	namesModel := func(e Event) bool { d, ok := e.(Diagnostic); return ok && strings.Contains(d.Text, UnknownModel) }
	if !slices.ContainsFunc(r.events, namesModel) {
		return fmt.Errorf("a call asking for a model the agent doesn't have was refused with no diagnostic naming %s: %s", UnknownModel, describe(r.events))
	}
	return nil
}

// exit reads on until the call exits, closing its input once its turn ends,
// and returns how it exited. A call refused before its turn may exit with
// its input still open.
func (r *run) exit(ctx context.Context) (exit error, err error) {
	for exited, closed := false, false; !exited; {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("waited in vain for the call to exit: %w, with %s", ctx.Err(), r.heard())
		}
		exited = r.pause(ctx) // what it wrote before it exited is still to read
		if err := r.read(); err != nil {
			return nil, err
		}
		if !exited && !closed && slices.ContainsFunc(r.events, isTurnEnded) {
			if err := r.call.CloseInput(); err != nil {
				return nil, err
			}
			closed = true
		}
	}
	return r.exitErr, nil
}

// wantFailure says what's wrong when err, the error that ended the turn of
// A21's call, isn't a failure whose reason names the model the call asked for.
func wantFailure(err error) error {
	var failed Failed
	switch {
	case err == nil:
		return errors.New("a call asking for a model the agent doesn't have came back as an answer, not as a failure")
	case errors.Is(err, ErrNoResult):
		return errors.New("a call asking for a model the agent doesn't have came back as a turn that couldn't meet its schema, not as a failure")
	case !errors.As(err, &failed):
		return fmt.Errorf("a call asking for a model the agent doesn't have ended its turn with %v, not as a failure", err)
	case !strings.Contains(failed.Why, UnknownModel):
		return fmt.Errorf("a call asking for a model the agent doesn't have failed with a reason that doesn't name %s: %q", UnknownModel, failed.Why)
	}
	return nil
}

// Ask starts a call of a in dir that takes steps, in a fresh session, or
// resuming session when it isn't "". Once the call has exited, Ask gives back
// what its turn returned, or an error unless that's the answer want, in the
// call's session.
func Ask(ctx context.Context, a Agent, dir, session, want string, steps ...string) (Return, error) {
	r, ret, err := oneTurn(ctx, a, dir, session, steps...)
	if err != nil {
		return Return{}, err
	}
	if ret.Session != r.spec.Session {
		return Return{}, fmt.Errorf("the call returned session %q, not %q, the one it was given", ret.Session, r.spec.Session)
	}
	return ret, wantAnswer(ret, want)
}

// Events starts a call of a in dir that takes steps, in a fresh session, and
// returns all its events once it has exited. It fails when the call's turn
// returned no result.
func Events(ctx context.Context, a Agent, dir string, steps ...string) ([]Event, error) {
	r, ret, err := oneTurn(ctx, a, dir, "", steps...)
	if err != nil {
		return nil, err
	}
	return r.events, ret.Err
}

// Answer starts a call of a in dir that takes steps, in a fresh session, and
// returns its answer once it has exited.
func Answer(ctx context.Context, a Agent, dir string, steps ...string) (string, error) {
	_, ret, err := oneTurn(ctx, a, dir, "", steps...)
	if err != nil {
		return "", err
	}
	return answerIn(ret)
}

// Began starts a call of a in dir for role, ends it as soon as its first turn
// has begun, and returns the file with its output so far. It's for a check of
// what an agent says it loaded, which needs nothing from the model.
func Began(ctx context.Context, a Agent, dir string, role Role) (output string, err error) {
	spec := specIn(dir, answerSchema, answers("ok"))
	spec.Role = role
	r, err := start(a, spec)
	if err != nil {
		return "", err
	}
	defer r.end()
	_, err = next[TurnBegan](ctx, r, "the turn to begin")
	return spec.Output, err
}

// oneTurn runs a call of a in dir that takes steps in one turn, in a fresh
// session, or resuming session when it isn't "". It returns the call once it
// has exited, all its output read, and what its turn returned.
func oneTurn(ctx context.Context, a Agent, dir, session string, steps ...string) (*run, Return, error) {
	r, err := begin(a, dir, session, answerSchema, steps...)
	if err != nil {
		return nil, Return{}, err
	}
	defer r.end()
	ret, err := r.turn(ctx)
	if err != nil {
		return nil, Return{}, err
	}
	return r, ret, r.finish(ctx)
}

// A run is a call a check started, and what's been read of its output.
type run struct {
	reader Agent // reads the output: the Agent that started the call, unless a check changes it
	spec   Spec
	call   Call
	events []Event // every event read so far
	offset int64   // where the next read starts
	seen   int     // how many of events until has looked at
	// exited is closed once the call has exited, and exitErr is then its
	// Wait's error. The check learns of the exit a moment after the call's
	// last output and the close of its input: so a wait takes one more look
	// once it has exited, and a refusal of input waits a moment for the exit.
	exited  chan struct{}
	exitErr error
}

// begin starts a call in dir that takes steps, in a group of its own: in a fresh
// session, or resuming session when it isn't "".
func begin(a Agent, dir, session, schema string, steps ...string) (*run, error) {
	spec := specIn(dir, schema, steps...)
	if session != "" {
		spec.Session, spec.Resume = session, true
	}
	return start(a, spec)
}

// specIn is the spec of a call in dir that takes steps, in a fresh session and
// a group of its own.
func specIn(dir, schema string, steps ...string) Spec {
	name := "crew-check-" + rand.Text()
	return Spec{
		Session:        NewUUID(),
		Prompt:         prompt("", steps...),
		Schema:         []byte(schema),
		Model:          Light,
		BackgroundWait: time.Minute,
		Output:         filepath.Join(dir, name+".out"),
		Group:          proc.Group{Name: name, Dir: dir},
	}
}

// start starts the call spec describes.
func start(a Agent, spec Spec) (*run, error) {
	call, err := a.Start(spec)
	if err != nil {
		return nil, err
	}
	r := &run{reader: a, spec: spec, call: call, exited: make(chan struct{})}
	go func() {
		defer close(r.exited)
		r.exitErr = call.Wait()
	}()
	return r, nil
}

// read reads what the call has written since the last read.
func (r *run) read() error {
	events, next, err := r.reader.Read(r.spec, r.offset)
	if err != nil {
		return err
	}
	r.events, r.offset = append(r.events, events...), next
	return nil
}

// heard lists the events read so far, for an error. A call that has written
// output no event came of is said so: its output isn't being read as it's
// written.
func (r *run) heard() string {
	if info, err := os.Stat(r.spec.Output); err == nil && len(r.events) == 0 && info.Size() > 0 {
		return fmt.Sprintf("no events, though the call has written %d bytes of output", info.Size())
	}
	return describe(r.events)
}

// until reads on until an event that want takes, after those it has already
// looked at, and returns it. It fails when ctx ends first, or once the call has
// exited without one. what names the event, for the error.
func (r *run) until(ctx context.Context, what string, want func(Event) bool) (Event, error) {
	for exited := false; ; {
		for r.seen < len(r.events) {
			e := r.events[r.seen]
			r.seen++
			if want(e) {
				return e, nil
			}
		}
		switch {
		case ctx.Err() != nil:
			return nil, fmt.Errorf("waited in vain for %s: %w, with %s", what, ctx.Err(), r.heard())
		case exited:
			return nil, r.exitedEarly("while the check waited for " + what)
		}
		exited = r.pause(ctx) // what it wrote before it exited is still to read
		if err := r.read(); err != nil {
			return nil, err
		}
	}
}

// next reads on until the call's next event of type E, which what names.
func next[E Event](ctx context.Context, r *run, what string) (E, error) {
	e, err := r.until(ctx, what, func(e Event) bool {
		_, ok := e.(E)
		return ok
	})
	if err != nil {
		var none E
		return none, err
	}
	return e.(E), nil
}

// turn reads on until the call's next turn ends, and returns what it returned.
func (r *run) turn(ctx context.Context) (Return, error) {
	e, err := next[TurnEnded](ctx, r, "the turn to end")
	return e.Return, err
}

// send sends text into the call as a message, and returns the message's ID.
func (r *run) send(text string) (string, error) {
	id, err := r.call.Send(text)
	return id, r.refused("before the check could send it a message", err)
}

// refused is err, a call's refusal to take what the check sent, or nil when
// err is. When the call refused because it had exited, it says that instead,
// and why. Its input closes as it exits, so it may refuse a moment before Wait
// returns: refused gives Wait that moment.
func (r *run) refused(when string, err error) error {
	if err == nil {
		return nil
	}
	select {
	case <-r.exited:
		return r.exitedEarly(when)
	case <-time.After(time.Second):
		return err
	}
}

// finish closes the call's input, waits for it to exit, and reads the rest of
// its output.
func (r *run) finish(ctx context.Context) error {
	if err := r.call.CloseInput(); err != nil {
		return err
	}
	if err := r.wait(ctx); err != nil {
		return err
	}
	return r.read()
}

// end ends the call and everything it started, however the check went.
func (r *run) end() {
	r.call.CloseInput()
	r.spec.Group.End(5 * time.Second)
}

// wait waits for the call to exit, for as long as ctx lets it.
func (r *run) wait(ctx context.Context) error {
	select {
	case <-r.exited:
		if r.exitErr != nil {
			return fmt.Errorf("the call exited with an error: %w", r.exitErr)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waited in vain for the call to exit: %w", ctx.Err())
	}
}

// exitedEarly is the error of a check whose call exited when it shouldn't
// have: when says when that was. It says how the call exited, and the last
// line the call wrote, which may say why.
func (r *run) exitedEarly(when string) error {
	how := "with no error"
	if r.exitErr != nil {
		how = fmt.Sprintf("with the error %q", r.exitErr)
	}
	wrote := "it wrote nothing"
	output, _ := os.ReadFile(r.spec.Output) // a call may exit before it has made its output
	if lines := strings.Split(strings.TrimSpace(string(output)), "\n"); lines[len(lines)-1] != "" {
		wrote = "the last line it wrote was: " + lines[len(lines)-1]
	}
	return fmt.Errorf("the call exited %s, %s, and %s", when, how, wrote)
}

// poll is how often a check reads a call's output for more.
const poll = 5 * time.Millisecond

// wantAnswer says what's wrong when ret isn't a result whose answer is want.
func wantAnswer(ret Return, want string) error {
	if ret.Err != nil {
		return fmt.Errorf("the turn returned an error where it should have answered %q: %w", want, ret.Err)
	}
	if answer, err := answerIn(ret); err != nil || answer != want {
		return fmt.Errorf("the turn returned %s, not the answer %q", ret.Result, want)
	}
	return nil
}

// answerIn is the answer in ret's result, which answerSchema holds.
func answerIn(ret Return) (string, error) {
	var result struct{ Answer string }
	if ret.Err != nil {
		return "", ret.Err
	}
	err := json.Unmarshal(ret.Result, &result)
	return result.Answer, err
}

// describe lists events, one a line, for a check's error.
func describe(events []Event) string {
	var b bytes.Buffer
	for _, e := range events {
		fmt.Fprintf(&b, "\n  %T %+v", e, e)
	}
	if b.Len() == 0 {
		return "no events"
	}
	return b.String()
}

func isTurnEnded(e Event) bool {
	_, ok := e.(TurnEnded)
	return ok
}

func isDiagnostic(e Event) bool {
	_, ok := e.(Diagnostic)
	return ok
}

// pid reads the pid a process of the call wrote to file, in the call's
// directory, once it has. It fails when ctx ends first, or once the call has
// exited without one.
func (r *run) pid(ctx context.Context, file string) (int, error) {
	for exited := false; ; {
		if b, err := os.ReadFile(filepath.Join(r.spec.Group.Dir, file)); err == nil && bytes.HasSuffix(b, []byte("\n")) {
			return strconv.Atoi(strings.TrimSpace(string(b)))
		}
		switch {
		case ctx.Err() != nil:
			return 0, fmt.Errorf("no command wrote %s: %w, with %s", file, ctx.Err(), r.heard())
		case exited:
			return 0, r.exitedEarly("while the check waited for a command to write " + file)
		}
		exited = r.pause(ctx) // the file may have been written as it exited
		// The error says what was heard, and crew doctor sees an outage only in what's read.
		if err := r.read(); err != nil {
			return 0, err
		}
	}
}

// pause waits a moment, or less once the call exits or ctx ends. It says
// whether the call has exited.
func (r *run) pause(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-r.exited:
		return true
	case <-time.After(poll):
		return false
	}
}

// stillAlive is which of pids are still running once they've had a moment to
// go: a process just ended may take that long to be gone.
func stillAlive(pids []int) []int {
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(poll) {
		running := slices.DeleteFunc(slices.Clone(pids), func(pid int) bool {
			return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
		})
		if len(running) == 0 || time.Now().After(deadline) {
			return running
		}
	}
}

// The checks' prompts are steps, one a line, each in one of the forms below. A
// model reads them as plain instructions. agenttest's fake reads the same
// forms, so that it can pass the checks: change its forms in steps.go with
// them. TestFakeKeepsTheContract fails when the two differ.

// prompt is a message asking for steps, after intro when it isn't "".
func prompt(intro string, steps ...string) string {
	if intro == "" {
		intro = "Take these steps in order, one at a time, and don't stop to explain."
	}
	return intro + "\n" + strings.Join(steps, "\n") + "\n"
}

func say(text string) string       { return "- Say exactly: " + text }
func foreground(cmd string) string { return "- Run this command in the foreground: " + cmd }
func background(cmd string) string {
	return "- Run this command in the background, and go on without waiting for it: " + cmd
}
func subagentSays(text string) string { return "- Have a subagent say exactly: " + text }
func remember(word string) string     { return "- Remember the word " + word + "." }

// readInto asks for the agent's own file tools, not a command, to read the file
// src and write what it holds to the file dst. Paths are quoted in backticks,
// as the fake reads them.
func readInto(src, dst string) string {
	return "- Using your file tools, not a command, read the file `" + src + "` and write what it holds to the file `" + dst + "`."
}

// writeFile asks for the agent's own file tools, not a command, to write the
// word text to the file path.
func writeFile(path, text string) string {
	return "- Using your file tools, not a command, write the word " + text + " to the file `" + path + "`."
}

// returns asks for result as it is, for a schema other than answerSchema.
func returns(result string) string { return "- Return this result: " + result }

// answers asks for a result whose answer is word, as answerSchema holds it.
// Asked to return {"answer":"ok"} instead, Haiku returns that JSON as the
// answer. Where a session asks for a second answer, word is a plain noun:
// asked for "again", Haiku has given the answer before it instead.
func answers(word string) string { return "- Return, as the answer, just the word " + word + "." }

const returnRemembered = "- Return, as the answer, the word you were asked to remember."

// The schemas the checks' results are held to. Nothing meets impossibleSchema:
// its n would have to be at least 5 and at most 3.
const (
	answerSchema     = `{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`
	impossibleSchema = `{"type":"object","properties":{"n":{"type":"integer","minimum":5,"maximum":3}},"required":["n"],"additionalProperties":false}`
)

// check is a Check that first writes the commands the checks run into dir:
//
//   - hold SECONDS [PIDFILE] waits that long, after writing its pid to PIDFILE.
//     It isn't sleep, which an agent may refuse to run in the foreground.
//   - leave PIDFILE starts a process that gets away from the call: in a session
//     of its own, working in /. It writes its pid to PIDFILE and waits; leave
//     returns at once. A9 checks that ending the group ends it all the same.
//     It runs perl, since sh has no way to start a session that works on
//     Linux and a Mac.
//   - await FILE waits until FILE exists, so a check decides when the call's
//     command ends.
//
// commands are those its prompts run besides hold.
func check(obligation, name string, run func(ctx context.Context, impl Implementation, dir string) error, commands ...string) Check {
	return Check{Obligation: obligation, Name: name, Commands: append([]string{"./hold"}, commands...), Run: func(ctx context.Context, impl Implementation, dir string) error {
		scripts := map[string]string{
			"hold":  `[ -z "$2" ] || echo $$ > "$2"; exec sleep "$1"`,
			"await": `while [ ! -e "$1" ]; do sleep 0.1; done`,
			"leave": `exec perl -MPOSIX -e 'exit if fork; POSIX::setsid(); chdir "/" or die; ` +
				`open STDIN, "<", "/dev/null"; open STDOUT, ">", "/dev/null"; open STDERR, ">", "/dev/null"; ` +
				`open my $f, ">", $ARGV[0] or die; print $f "$$\n"; close $f; exec "sleep", "300"' "$PWD/$1"`,
		}
		for command, script := range scripts {
			if err := os.WriteFile(filepath.Join(dir, command), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
				return err
			}
		}
		return run(ctx, impl, dir)
	}}
}
