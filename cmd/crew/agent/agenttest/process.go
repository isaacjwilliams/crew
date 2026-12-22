package agenttest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// A Fake's call runs in a process of its own, as a real agent's does, so it
// runs on after the process that started it has gone (the Contract's A17).
// That process is the program the Fake runs in, run again with callEnv set:
// this package's init makes it the call before the program's own main runs.
// The process StarterCommand starts is the program run again too, with
// starterEnv set.
//
// The process that started the call sends it a callStart, then an order a
// line, as JSON. The call sends back its session each time it changes, so the
// Fake that started it can resume it. When the process that started it goes,
// the call's input closes, and a subagent ReturnsThenAgain started is done,
// since nothing is left to say so.

const (
	callEnv    = "AGENTTEST_CALL"
	starterEnv = "AGENTTEST_STARTER"
)

// init runs before the program's own main or TestMain, so any program that
// imports this package can be run again as a call or a starter. Nothing but
// this package sets callEnv or starterEnv.
func init() {
	switch {
	case os.Getenv(callEnv) != "":
		os.Unsetenv(callEnv) // the call's commands are no calls
		os.Exit(serveCall())
	case os.Getenv(starterEnv) != "":
		os.Unsetenv(starterEnv)
		if err := agent.ServeStarter(New()); err != nil {
			fmt.Fprint(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// StarterCommand is the command for a process that starts a call with a Fake of
// its own (agent.Implementation.StarterCommand).
func StarterCommand() (*exec.Cmd, error) {
	return Again(starterEnv, "1")
}

// Again is the command that runs this program again, with env set to value.
// A test's TestMain, or a package's init, reads env to make that run serve a
// process other than the tests: one that starts a call, say.
func Again(env, value string) (*exec.Cmd, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), env+"="+value)
	return cmd, nil
}

// callStart is what a call's process needs to start.
type callStart struct {
	Spec    agent.Spec `json:"spec"`
	Session session    `json:"session"`           // the session as the call finds it
	Steps   []sentStep `json:"steps,omitempty"`   // its first turn's: the role's instructions' and the prompt's, or an Outcome's
	Refusal *refusal   `json:"refusal,omitempty"` // why the call runs nothing, when it runs nothing
}

// sentStep is a step of a call's first turn, as its process gets it. A step can't
// cross as it is: its err is an error, and its done a channel the test closes.
type sentStep struct {
	Kind    kind          `json:"kind"`
	Arg     string        `json:"arg,omitempty"`
	Err     *failure      `json:"err,omitempty"`
	Later   string        `json:"later,omitempty"` // the subagent's done is its own order
	Silence time.Duration `json:"silence,omitempty"`
	Model   string        `json:"model,omitempty"`
	NoUsage bool          `json:"no_usage,omitempty"`
	Dies    bool          `json:"dies,omitempty"`
}

// sendSteps is a call's first steps, as they cross to its process.
func sendSteps(steps []step) []sentStep {
	sent := make([]sentStep, len(steps))
	for i, s := range steps {
		sent[i] = sentStep{Kind: s.kind, Arg: s.arg, Err: encodeErr(s.err), Later: s.later, Silence: s.silence,
			Model: s.model, NoUsage: s.noUsage, Dies: s.dies}
	}
	return sent
}

// step is the step s was sent for, with done in place of the channel the test
// closes.
func (s sentStep) step(done <-chan struct{}) step {
	err, _ := s.Err.decode()
	return step{kind: s.Kind, arg: s.Arg, err: err, later: s.Later, silence: s.Silence, done: done,
		model: s.Model, noUsage: s.NoUsage, dies: s.Dies}
}

// refusal is how a call the Fake can't start ends, having run nothing: it
// writes why, and exits with the error Err holds, if any.
type refusal struct {
	Why line   `json:"why"`
	Err string `json:"err,omitempty"`
}

// An order is one thing the process that started a call tells it.
type order struct {
	Send         *sentMessage `json:"send,omitempty"`
	Interrupt    bool         `json:"interrupt,omitempty"`
	CloseInput   bool         `json:"close_input,omitempty"`
	SubagentDone bool         `json:"subagent_done,omitempty"` // the test closed ReturnsThenAgain's done
}

type sentMessage struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// callProcess is a call, as the process that started it holds it.
type callProcess struct {
	// mu guards inputClosed, sent and the call's input. Send and CloseInput
	// hold it while they tell the call, so the call hears of each message Send
	// accepts before it hears that the input closed.
	mu          sync.Mutex
	inputClosed bool
	sent        int // how many messages were sent
	orders      *json.Encoder

	exited chan struct{}
	err    error // why the call exited, once exited is closed
}

var errExited = errors.New("the call has exited")

// startProcess starts the process that runs the call start describes, and
// passes each change to its session to keep. A refused call changes no
// session, so it needs no keep.
func startProcess(start callStart, keep func(session)) (*callProcess, error) {
	cmd, err := Again(callEnv, "1")
	if err != nil {
		return nil, err
	}
	news, newsWriter, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.ExtraFiles = []*os.File{newsWriter} // the call's fd 3
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	input, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	newsWriter.Close()
	if err != nil {
		news.Close()
		return nil, err
	}
	p := &callProcess{orders: json.NewEncoder(input), exited: make(chan struct{})}
	p.orders.Encode(start) // a call that couldn't read it says so as it exits
	go func() {
		sessions := json.NewDecoder(news)
		for {
			var s session
			if sessions.Decode(&s) != nil {
				break
			}
			keep(s)
		}
		news.Close()
		p.err = cmd.Wait()
		if why := strings.TrimSpace(stderr.String()); p.err != nil && why != "" {
			p.err = errors.New(why)
		}
		close(p.exited)
	}()
	return p, nil
}

func (p *callProcess) Send(text string) (string, error) {
	if _, err := parse(text); err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inputClosed {
		return "", errors.New("the call's input is closed")
	}
	p.sent++
	id := fmt.Sprintf("message-%d", p.sent)
	return id, p.order(order{Send: &sentMessage{ID: id, Text: text}})
}

func (p *callProcess) Interrupt() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.order(order{Interrupt: true})
}

func (p *callProcess) CloseInput() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inputClosed {
		return nil
	}
	p.inputClosed = true
	if err := p.order(order{CloseInput: true}); err != errExited { // an exited call's input is closed already
		return err
	}
	return nil
}

func (p *callProcess) Wait() error {
	<-p.exited
	return p.err
}

// subagentDone tells the call its subagent is done once done is closed.
func (p *callProcess) subagentDone(done <-chan struct{}) {
	select {
	case <-done:
		p.mu.Lock()
		defer p.mu.Unlock()
		p.order(order{SubagentDone: true})
	case <-p.exited:
	}
}

// order sends the call an order, with mu held. It can't reach a call that has
// exited.
func (p *callProcess) order(o order) error {
	select {
	case <-p.exited:
		return errExited
	default:
	}
	if p.orders.Encode(o) != nil {
		return errExited
	}
	return nil
}

// serveCall is the call's process: it runs the call it's sent, and returns the
// status it exits with. Why the call exited, if with an error, is all it
// writes to its stderr.
func serveCall() int {
	syscall.CloseOnExec(3) // the call's commands don't hold its news open
	orders := json.NewDecoder(os.Stdin)
	var start callStart
	if err := orders.Decode(&start); err != nil {
		fmt.Fprintf(os.Stderr, "the call's process was sent no start: %v", err)
		return 1
	}
	out, err := os.OpenFile(start.Spec.Output, os.O_WRONLY, 0)
	if err != nil {
		fmt.Fprint(os.Stderr, err)
		return 1
	}
	c := &call{spec: start.Spec, session: start.Session, news: json.NewEncoder(os.NewFile(3, "news")), out: out,
		happenings: make(chan any), subagentDone: make(chan struct{}), exited: make(chan struct{})}
	if r := start.Refusal; r != nil {
		why, _ := decode(r.Why)
		var err error
		if r.Err != "" {
			err = errors.New(r.Err)
		}
		c.refuse(why, err)
	} else {
		steps := make([]step, len(start.Steps))
		for i, s := range start.Steps {
			steps[i] = s.step(c.subagentDone)
		}
		go c.listen(orders)
		c.run(steps, len(start.Spec.Prompt))
	}
	if c.err != nil {
		fmt.Fprint(os.Stderr, c.err)
		return 1
	}
	return 0
}

// listen tells the call each order it's sent, until the process that started
// it has gone.
func (c *call) listen(orders *json.Decoder) {
	var once sync.Once
	subagentIsDone := func() { once.Do(func() { close(c.subagentDone) }) }
	for {
		var o order
		if orders.Decode(&o) != nil {
			break
		}
		switch {
		case o.Send != nil:
			steps, _ := parse(o.Send.Text) // Send read them already
			c.tell(message{id: o.Send.ID, steps: steps, size: len(o.Send.Text)})
		case o.Interrupt:
			c.tell(interrupt{})
		case o.CloseInput:
			c.tell(inputClosed{})
		case o.SubagentDone:
			subagentIsDone()
		}
	}
	c.tell(inputClosed{})
	subagentIsDone()
}
