// Package agenttest has Fake, an agent.Agent that runs no model, for tests of
// the code that drives calls.
package agenttest

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// Fake takes the steps a prompt lists, one a line, in the forms agent.Contract
// writes them (see forms), so it passes every check in the Contract. A test can
// script how the next call goes with Then.
//
// Sessions live in the Fake's memory, so only the Fake that started a session
// can resume it. Any Fake reads any call's output, which is the Fake's own JSON
// lines. A new session under an ID the Fake has starts a call that runs
// nothing: it says why, as a Diagnostic, and exits with an error.
//
// Each call runs in a process of its own (process.go), so it runs on after the
// process that started it has gone. It runs its commands in its group, through
// one more process it starts there before it reports its first command. So it
// learns that its group ended only through that process: a call that has
// reported no command never learns it.
// A call's usage is kept under the model its Spec names, whatever that is, and
// a subagent's under its own when an Outcome gives it one, unless the Spec
// names agent.UnknownModel. A call on that runs nothing: its one turn ends
// failed, saying there's no such model, and it exits with an error. A
// session's totals count its earlier calls only once they exited of their own
// accord, as agent.Usage has it. Fake ignores a Spec's Effort and
// BackgroundWait, and its Role but for the instructions Roles holds. Its file
// steps, which stand for an agent's own file tools, reach only its group's Dir
// and the Dirs.
type Fake struct {
	// Roles is a directory that holds the instructions crew gives each role,
	// in a file named after the role: steps, which a call of the role takes
	// before its prompt's. "" is none, as is a role with no file.
	Roles string

	mu       sync.Mutex // guards sessions, what's in them, and next
	sessions map[string]*session
	next     []Outcome
}

// New is a Fake with no sessions.
func New() *Fake {
	return &Fake{sessions: map[string]*session{}}
}

type session struct {
	Remembered string                 `json:"remembered"` // the word a step asked it to remember
	Turns      int                    `json:"turns"`
	Saved      map[string]agent.Spend `json:"saved"` // what its calls that exited of their own accord spent, by model
}

// An Outcome is how a call's first turn goes: its steps, in place of those its
// prompt lists. ReturnsThenAgain's is also how the turn after it goes. The
// functions below make one.
type Outcome struct{ steps []step }

// Returns ends the turn with result, which is held to the call's schema as any
// result is.
func Returns(result string) Outcome { return Outcome{[]step{{kind: returnStep, arg: result}}} }

// ReturnsAfterSubagent has a subagent on model say says, then ends the turn
// with result, as Returns does. What the subagent spends is under model.
func ReturnsAfterSubagent(model, says, result string) Outcome {
	return Outcome{[]step{{kind: subagentStep, arg: says, model: model}, {kind: returnStep, arg: result}}}
}

// ReturnsWithNoUsage ends the turn with result, as Returns does, but the turn
// reports totals of zero, as Claude Code's may after a crash. What the call
// spent still counts in its session's later totals, once it exits of its own
// accord.
func ReturnsWithNoUsage(result string) Outcome {
	return Outcome{[]step{{kind: returnStep, arg: result, noUsage: true}}}
}

// ReturnsThenDies ends the turn with result, as Returns does, and then the call
// dies rather than exit of its own accord, as one killed once it returned
// would. So its session's later totals leave out what it spent.
func ReturnsThenDies(result string) Outcome {
	return Outcome{[]step{{kind: returnStep, arg: result, dies: true}}}
}

// EndsWith ends the turn with err: agent.ErrInterrupted, agent.ErrNoResult,
// an agent.UsageLimit, an agent.NoService, or an agent.Failed, which any other
// error is read back as. A turn it ends has run, so it's no way to end one with
// agent.ErrCannotResume: a resume of a session the Fake doesn't have is.
func EndsWith(err error) Outcome { return Outcome{[]step{{kind: endStep, err: err}}} }

// GivesUp ends the turn with no result, and reason as the agent's last words.
func GivesUp(reason string) Outcome {
	return Outcome{[]step{{kind: endStep, arg: reason, err: agent.ErrNoResult}}}
}

// ReturnsThenAgain returns first while a background subagent works, until the
// test closes done. Then a turn of its own returns second, as when an agent
// takes in what the subagent did. That turn comes whether or not the call's
// input is closed by then: the call exits only after it.
func ReturnsThenAgain(first, second string, done <-chan struct{}) Outcome {
	return Outcome{[]step{{kind: returnStep, arg: first, later: second, done: done}}}
}

// Exits makes the call exit without ending its turn, as an agent that crashes
// would.
func Exits() Outcome { return Outcome{[]step{{kind: exitStep}}} }

// Holds runs a command in the foreground that never ends, so the call keeps
// running until its group ends.
func Holds() Outcome {
	// sleep by its path: a test's PATH goes with its temporary directory, and
	// a loop left running would then spin.
	return Outcome{[]step{{kind: foregroundStep, arg: "while :; do /bin/sleep 60; done"}}}
}

// Then makes the next call the Fake starts take outcome in its first turn.
// Outcomes queue: each call takes the first one left.
func (f *Fake) Then(outcome Outcome) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next = append(f.next, outcome)
}

// Cold is Claude Code's rule, with its numbers: a session is cold once it has
// been idle over an hour with a context of 100,000 tokens or more.
func (f *Fake) Cold(idle time.Duration, contextTokens int) bool {
	return idle > time.Hour && contextTokens >= 100_000
}

// Fingerprint is role's name, and the instructions crew gives it.
func (f *Fake) Fingerprint(role agent.Role) string {
	instructions, err := f.instructions(role)
	if err != nil {
		// Fingerprint returns no error, so the fingerprint says what went wrong.
		return fmt.Sprintf("%s, whose instructions can't be read: %v", role, err)
	}
	if instructions == "" {
		return string(role)
	}
	return string(role) + ":\n" + instructions
}

// instructions are the instructions crew gives role, as Roles holds them.
func (f *Fake) instructions(role agent.Role) (string, error) {
	if f.Roles == "" || role == "" {
		return "", nil
	}
	b, err := os.ReadFile(filepath.Join(f.Roles, string(role)))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

func (f *Fake) Start(spec agent.Spec) (agent.Call, error) {
	instructions, err := f.instructions(spec.Role)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	// A scripted call takes its outcome's steps, whatever its prompt says.
	scripted := len(f.next) > 0
	var steps []step
	if scripted {
		steps = f.next[0].steps
	} else if steps, err = parse(instructions + "\n" + spec.Prompt); err != nil {
		// The instructions' steps come first, each on a line of its own.
		return nil, err
	}
	if err := os.WriteFile(spec.Output, nil, 0o666); err != nil {
		return nil, err
	}
	s, ok := f.sessions[spec.Session]
	if r := refusalOf(spec, ok); r != nil {
		p, err := startProcess(callStart{Spec: spec, Refusal: r}, nil)
		if err != nil {
			return nil, err
		}
		return p, nil
	}
	if !ok {
		s = &session{Saved: map[string]agent.Spend{}}
	}
	p, err := startProcess(callStart{Spec: spec, Session: *s, Steps: sendSteps(steps)}, func(news session) {
		f.mu.Lock()
		defer f.mu.Unlock()
		*s = news
	})
	if err != nil {
		return nil, err
	}
	f.sessions[spec.Session] = s
	if scripted {
		f.next = f.next[1:]
	}
	for _, step := range steps {
		if step.done != nil {
			go p.subagentDone(step.done)
		}
	}
	return p, nil
}

// refusalOf is why the Fake can't start the call spec asks for, or nil when it
// can. has says whether the Fake has spec's session.
func refusalOf(spec agent.Spec, has bool) *refusal {
	switch {
	case spec.Resume && !has: // a session it can't resume, as A13 has it
		return &refusal{Why: encode(agent.TurnEnded{Return: agent.Return{Session: spec.Session, Err: agent.ErrCannotResume}})}
	case !spec.Resume && has: // a new session under an ID in use, as A15 has it
		why := fmt.Sprintf("there's a session %s already", spec.Session)
		return &refusal{Why: encode(agent.Diagnostic{Text: why}), Err: why}
	case spec.Model == agent.UnknownModel: // as A21 has it
		why := agent.Failed{Why: "there's no model " + spec.Model}
		return &refusal{Why: encode(agent.TurnEnded{Return: agent.Return{Session: spec.Session, Err: why}}), Err: why.Why}
	}
	return nil
}

// refuse ends a call the Fake can't start, having run nothing: it writes why,
// and exits with err. A resume of a session the Fake doesn't have says why in
// its one turn's end, with agent.ErrCannotResume, and exits with no error. A
// call on agent.UnknownModel says why in its one turn's end too.
func (c *call) refuse(why agent.Event, err error) {
	c.write(why)
	// As in run, an output that couldn't be written is the call's error too.
	c.err = errors.Join(err, c.writeErr)
	c.out.Close()
	close(c.exited)
}

// A call is one Start's call, in its own process (process.go). Its goroutine,
// run, is the agent: it alone takes steps, writes the output and changes the
// call's state. Everything else tells it what happened, through happenings.
type call struct {
	spec         agent.Spec
	session      session
	news         *json.Encoder // where the session goes each time it changes
	out          *os.File
	happenings   chan any      // a message, interrupt, inputClosed, started, ended or bodyExited
	subagentDone chan struct{} // closed once ReturnsThenAgain's subagent is done
	exited       chan struct{}
	err          error // why the call exited, once exited is closed

	// Only run uses these.
	turn       *turn
	inbox      []message              // messages sent, not yet taken in
	lastInput  bool                   // whether inbox holds the last of the input
	foreground string                 // the ID of the command the turn waits for, or ""
	background map[string]string      // the commands and subagents running in the background, by ID
	untold     []string               // the IDs of those that have ended, which the agent hasn't been told
	pids       map[string]int         // each command's pid, once it has started
	abandoned  map[string]bool        // commands to kill once they've started
	later      string                 // what the turn after the background work is to return, or ""
	spent      map[string]agent.Spend // what the call has spent, by model
	dead       bool                   // whether the call dies now, its turn having ended
	tools      int                    // how many tool calls the call has made
	body       io.WriteCloser         // the input of the process that runs commands in the group, once it has started
	writeErr   error                  // the first write to the output that failed
}

type (
	message struct {
		id    string
		steps []step
		size  int // its length, which the fake counts as input tokens
	}
	interrupt   struct{}
	inputClosed struct{}
	started     struct {
		id  string
		pid int
	}
	ended struct {
		id     string
		status int
	}
	bodyExited struct{ err error }
)

// A turn is the steps a turn has left, and what it returns.
type turn struct {
	steps  []step
	result json.RawMessage
	err    error
	said   string // the agent's last words: the turn's Message, unless it returns a result
	// noUsage has the turn report totals of zero, and dies has the call die
	// once the turn ends.
	noUsage, dies bool
}

// tell hands what happened to the call's goroutine.
func (c *call) tell(happening any) error {
	select {
	case c.happenings <- happening:
		return nil
	case <-c.exited:
		return errExited
	}
}

// run is the call, from its first turn's steps until it exits.
// size is the prompt's length, which the fake counts as input tokens.
func (c *call) run(first []step, size int) {
	c.background, c.pids, c.abandoned, c.spent = map[string]string{}, map[string]int{}, map[string]bool{}, map[string]agent.Spend{}
	c.begin(first, size)
	c.err = c.act()
	if c.err == nil {
		c.err = c.writeErr
	}
	if c.err == nil { // so the session's later totals count what this call spent
		c.update(func(s *session) {
			for model, spend := range c.spent {
				s.Saved[model] = s.Saved[model].Plus(spend)
			}
		})
	}
	c.out.Close()
	close(c.exited)
}

// act takes the call's steps and answers what happens, until the call exits.
func (c *call) act() error {
	for c.writeErr == nil {
		if err := c.advance(); err != nil {
			return err
		}
		if c.dead {
			return errors.New("the agent was killed once its turn had ended")
		}
		if c.turn == nil && len(c.inbox) > 0 {
			c.begin(c.takeIn(), 0)
			continue
		}
		if c.turn == nil && len(c.untold) > 0 {
			c.beginTold()
			continue
		}
		if c.turn == nil && c.lastInput && len(c.background) == 0 {
			return c.endBody()
		}
		switch h := (<-c.happenings).(type) {
		case message:
			c.inbox = append(c.inbox, h)
			c.write(agent.Queued{ID: h.id})
		case interrupt:
			if c.turn != nil {
				c.stopForeground()
				c.turn.steps, c.turn.err = nil, agent.ErrInterrupted
			}
		case inputClosed:
			c.lastInput = true
		case started:
			c.commandStarted(h)
		case ended:
			c.commandEnded(h)
		case bodyExited:
			return fmt.Errorf("the call's group ended: %w", h.err)
		}
	}
	return nil
}

// advance takes the turn's steps until it waits for a command or ends. Between
// steps it takes in a message: its steps replace those the turn has left, as
// the Contract's messages ask. A turn that's ending takes in nothing.
func (c *call) advance() error {
	for c.turn != nil && c.foreground == "" {
		if len(c.inbox) > 0 && c.turn.err == nil {
			c.turn.steps = c.takeIn()
		}
		if len(c.turn.steps) == 0 {
			c.endTurn()
			return nil
		}
		s := c.turn.steps[0]
		c.turn.steps = c.turn.steps[1:]
		if err := c.take(s); err != nil {
			return err
		}
	}
	return nil
}

func (c *call) begin(steps []step, size int) {
	c.turn = &turn{steps: steps}
	c.write(agent.TurnBegan{})
	c.spend("", size, 0)
}

// beginTold starts a turn that tells the agent of the first background work to
// end that it hasn't been told of. The turn has nothing to do, unless a step
// gave the call one to take.
func (c *call) beginTold() {
	ended := c.untold[0]
	c.untold = c.untold[1:]
	if c.later == "" {
		c.write(agent.TurnBegan{})
		c.write(agent.Told{ID: ended})
		c.write(agent.TurnEmpty{})
		return
	}
	c.begin([]step{{kind: returnStep, arg: c.later}}, 0)
	c.write(agent.Told{ID: ended})
	c.later = ""
}

// takeIn takes in the first message waiting, and returns its steps.
func (c *call) takeIn() []step {
	m := c.inbox[0]
	c.inbox = c.inbox[1:]
	c.write(agent.Taken{ID: m.id})
	c.spend("", m.size, 0)
	return m.steps
}

// take takes one step of the turn.
func (c *call) take(s step) error {
	c.spend(s.model, 0, len(s.arg))
	switch s.kind {
	case sayStep:
		c.write(agent.Said{Text: s.arg})
		c.turn.said = s.arg
	case foregroundStep:
		id, err := c.runCommand(s.arg)
		c.foreground = id
		return err
	case backgroundStep:
		id, err := c.runCommand(s.arg)
		if err != nil {
			return err
		}
		c.background[id] = s.arg
		c.write(agent.ToolDone{ID: id, Output: "started in the background"})
		c.write(c.running())
	case subagentStep:
		id := c.toolCall("subagent", s.arg)
		c.write(agent.Said{Agent: id, Text: s.arg})
		c.write(agent.ToolDone{ID: id, Output: s.arg})
	case rememberStep:
		c.update(func(ss *session) { ss.Remembered = s.arg })
	case returnStep:
		c.turn.result, c.turn.noUsage, c.turn.dies = json.RawMessage(s.arg), s.noUsage, s.dies
		if s.later != "" {
			c.later = s.later
			c.startSubagent(s.done)
		}
	case answerStep:
		c.turn.result, _ = json.Marshal(map[string]string{"answer": s.arg})
	case returnRememberedStep:
		c.update(func(ss *session) { c.turn.result, _ = json.Marshal(map[string]string{"answer": ss.Remembered}) })
	case readIntoStep:
		paths := quoted(s.arg)
		c.fileTool(s.arg, func() error { return c.copyFile(paths[0], paths[1]) })
	case writeFileStep:
		paths := quoted(s.arg)
		word, _, _ := strings.Cut(s.arg, " to the file ")
		c.fileTool(s.arg, func() error { return c.writeFile(paths[0], word) })
	case endStep:
		c.turn.steps, c.turn.err, c.turn.said = nil, s.err, s.arg
	case exitStep:
		return errors.New("the agent exited in the middle of its turn")
	}
	return nil
}

// fileTool runs a file step as a tool call, which fails when use does.
func (c *call) fileTool(input string, use func() error) {
	id := c.toolCall("file", input)
	err := use()
	done := agent.ToolDone{ID: id, Output: "done"}
	if err != nil {
		done.Output, done.Failed = err.Error(), true
	}
	c.write(done)
}

// reach says whether the call may use path: it's in the group's Dir or in one
// of the Dirs.
func (c *call) reach(path string) error {
	for _, dir := range append([]string{c.spec.Group.Dir}, c.spec.Dirs...) {
		if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
			return nil
		}
	}
	return fmt.Errorf("%s is outside the directories the call may use", path)
}

// The file steps end what they write with a newline, as a model's file tool
// may, so a check must not depend on how a file ends.
func (c *call) copyFile(src, dst string) error {
	if err := errors.Join(c.reach(src), c.reach(dst)); err != nil {
		return err
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, append(b, '\n'), 0o644)
}

func (c *call) writeFile(path, text string) error {
	if err := c.reach(path); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text+"\n"), 0o644)
}

// startSubagent starts a background subagent, which works until done is closed.
// It runs no command, so it needs no group.
func (c *call) startSubagent(done <-chan struct{}) {
	const work = "look into it"
	id := c.toolCall("subagent", work)
	c.background[id] = work
	c.write(agent.ToolDone{ID: id, Output: "started in the background"})
	c.write(c.running())
	go func() {
		select {
		case <-done:
			c.tell(ended{id: id})
		case <-c.exited:
		}
	}()
}

// toolCall writes a tool call, and returns its ID.
func (c *call) toolCall(tool, input string) string {
	c.tools++
	id := fmt.Sprintf("tool-%d", c.tools)
	c.write(agent.ToolCall{ID: id, Tool: tool, Input: input})
	return id
}

func (c *call) commandStarted(s started) {
	c.pids[s.id] = s.pid
	if c.abandoned[s.id] {
		kill(s.pid)
	}
}

// commandEnded reports a command's or subagent's end. A turn that waited for a
// command in the foreground goes on, told of the background work that ended
// meanwhile.
func (c *call) commandEnded(e ended) {
	switch _, inBackground := c.background[e.id]; {
	case e.id == c.foreground:
		c.foreground = ""
		c.write(agent.ToolDone{ID: e.id, Output: fmt.Sprintf("exited %d", e.status), Failed: e.status != 0})
		for _, ended := range c.untold {
			c.write(agent.Told{ID: ended})
		}
		c.untold = nil
	case inBackground:
		delete(c.background, e.id)
		c.untold = append(c.untold, e.id)
		c.write(c.running())
	}
}

// stopForeground kills the command the turn waits for, if any.
func (c *call) stopForeground() {
	if c.foreground == "" {
		return
	}
	if pid, ok := c.pids[c.foreground]; ok {
		kill(pid)
	} else {
		c.abandoned[c.foreground] = true
	}
	c.foreground = ""
}

// running is what runs in the background.
func (c *call) running() agent.Background {
	var b agent.Background
	for _, id := range slices.Sorted(maps.Keys(c.background)) {
		b.Running, b.IDs = append(b.Running, c.background[id]), append(b.IDs, id)
	}
	return b
}

// endTurn writes the turn's return, and ends it.
func (c *call) endTurn() {
	ret := agent.Return{Session: c.spec.Session, Err: c.turn.err, Message: c.turn.said}
	if ret.Err == nil && len(c.spec.Schema) > 0 {
		if ret.Err = MeetsSchema(c.spec.Schema, c.turn.result); ret.Err == nil {
			// agent.Return lets an agent leave Message empty here, so no test may count on it.
			ret.Result, ret.Message = c.turn.result, ""
		}
	}
	c.update(func(s *session) {
		s.Turns++
		ret.Turns, ret.Usage = s.Turns, c.totals(s)
	})
	c.write(agent.TurnEnded{Return: ret})
	c.dead = c.turn.dies
	c.turn = nil
}

// totals is the usage the call's turn reports: what the call has spent, with
// what its session saved before it. A turn with noUsage reports each model at
// zero.
func (c *call) totals(s *session) agent.Usage {
	u := agent.Usage{Models: maps.Clone(s.Saved)}
	for model, spend := range c.spent {
		u.Models[model] = u.Models[model].Plus(spend)
	}
	if c.turn.noUsage {
		for model := range u.Models {
			u.Models[model] = agent.Spend{}
		}
		return u
	}
	total := u.Total()
	u.Context = total.Input + total.Output
	return u
}

// Spent is what the Fake charges for tokens: $3 a million input tokens and
// $15 a million output tokens.
func Spent(input, output int) agent.Spend {
	return agent.Spend{Input: input, Output: output, Dollars: float64(3*input+15*output) / 1e6}
}

// spend adds tokens to what the call has spent on model, or on its own model
// when model is "".
func (c *call) spend(model string, input, output int) {
	model = cmp.Or(model, c.spec.Model)
	c.spent[model] = c.spent[model].Plus(Spent(input, output))
}

// update changes the call's session, and sends it back to the Fake that
// started the call. Once that Fake has gone, nothing reads it, and the call
// carries on all the same.
func (c *call) update(change func(*session)) {
	change(&c.session)
	c.news.Encode(c.session)
}

// write writes an event to the output, in two pieces with a pause between, so
// a reader may find half a line.
func (c *call) write(e agent.Event) {
	b := Line(e)
	for _, piece := range [][]byte{b[:len(b)/2], b[len(b)/2:]} {
		if _, err := c.out.Write(piece); err != nil && c.writeErr == nil {
			c.writeErr = err
		}
		time.Sleep(time.Millisecond)
	}
}

// kill ends a command and every process it started. Until the command has made
// its process group it has started nothing, so killing its pid is enough; once
// it has, the group, under the same pid, holds the rest.
func kill(pid int) {
	syscall.Kill(pid, syscall.SIGKILL)
	syscall.Kill(-pid, syscall.SIGKILL)
}

// bodyScript is the call's body: the process that runs the call's commands, in
// the call's group. It reads a command a line, with its ID first, runs each in
// the background, in a process group of its own, and says when each has
// started, with its pid, and ended, with its status. It says it's ready first,
// once it runs in the group. Once its input closes, it exits when its commands
// have. perl makes the process group: sh has no way to make one that works on
// Linux and a Mac.
const bodyScript = `echo ready
while read -r id cmd; do
	(perl -e 'setpgrp; exec @ARGV' sh -c "$cmd" </dev/null >/dev/null 2>&1 & echo "started $id $!"; wait $!; echo "ended $id $?") &
done
wait
`

// runCommand reports a call of command and starts it in the call's group,
// returning the call's ID. The body is in the group before the call reports the
// command, so a reader who ends the group once it sees the command ends the
// call.
func (c *call) runCommand(command string) (string, error) {
	if err := c.startBody(); err != nil {
		return "", err
	}
	id := c.toolCall("command", command)
	_, err := fmt.Fprintf(c.body, "%s %s\n", id, command)
	return id, err
}

// startBody starts the body, if it hasn't started, and waits until it's ready.
func (c *call) startBody() error {
	if c.body != nil {
		return nil
	}
	cmd := c.spec.Group.Command("sh", "-c", bodyScript)
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(output)
	if !lines.Scan() || lines.Text() != "ready" {
		err := cmd.Wait()
		return fmt.Errorf("the call's group didn't start its commands' process: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	c.body = input
	go func() {
		for lines.Scan() {
			var id string
			var n int
			if _, err := fmt.Sscanf(lines.Text(), "started %s %d", &id, &n); err == nil {
				c.tell(started{id, n})
			} else if _, err := fmt.Sscanf(lines.Text(), "ended %s %d", &id, &n); err == nil {
				c.tell(ended{id, n})
			}
		}
		err := cmd.Wait()
		if why := strings.TrimSpace(stderr.String()); err != nil && why != "" {
			err = fmt.Errorf("%w: %s", err, why)
		}
		c.tell(bodyExited{err})
	}()
	return nil
}

// endBody closes the body's input and waits for it to exit, if it started.
func (c *call) endBody() error {
	if c.body == nil {
		return nil
	}
	c.body.Close()
	for {
		switch h := (<-c.happenings).(type) {
		case started:
			c.commandStarted(h) // an interrupted command still has to be killed
		case bodyExited:
			return h.err
		}
	}
}
