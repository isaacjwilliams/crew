package main

// Every call crew makes to an outside tool (claude, gh, wt, codex, git) runs
// with a time limit fit to what it does, so no call can hang a command. A call
// that runs past its limit is stopped, with what it started, and crew says
// which call it stopped. The caller then gets an error, timedOut, and goes on
// as it does when that call fails.
//
// A call is stopped by its process tree: TERM to the call and what it started,
// then KILL to what's left after a grace. The calls that may start the
// background-session daemon, and crew's own tick steps, are stopped alone
// (leaveChildren): the daemon must outlive the call that started it, and a
// step stops its own calls when it gets TERM, by their own rules.
//
// While a call runs, crew catches SIGTERM: it stops the calls in flight, then
// dies by the signal as it would have. crew tick's watchdog stops them the same
// way when the tick runs past its limit (endCalls).

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// limit is how long a call may run, and how it's stopped.
type limit struct {
	after time.Duration
	// leaveChildren stops only the call's own process.
	leaveChildren bool
	// grace is how long the call has to exit after TERM, before KILL:
	// stopGrace unless it says otherwise.
	grace time.Duration
}

// The limits, by what the call does.
var (
	// gh: one request, or a few.
	ghLimit = limit{after: time.Minute}
	// gh api --paginate: a request a page, on a PR with hundreds of comments.
	ghPagesLimit = limit{after: 5 * time.Minute}
	// crew status's reads of GitHub, and its pull of the ledger: it answers
	// within 5 seconds, from the last sync, when GitHub doesn't.
	statusReadLimit = limit{after: 4 * time.Second}
	// claude agents, stop and rm, which talk to the background-session daemon.
	agentsLimit = limit{after: 30 * time.Second, leaveChildren: true}
	// claude --bg, which starts a session, and the daemon if it isn't running.
	launchLimit = limit{after: time.Minute, leaveChildren: true}
	// A headless claude -p that does a whole job: the gardener's, an eval's.
	sessionLimit = limit{after: time.Hour}
	// A headless claude -p that reads a diff: the casual observer's.
	observeLimit = limit{after: 30 * time.Minute}
	// claude in the terminal, for the user to answer its trust prompt.
	trustLimit = limit{after: 30 * time.Minute}
	// A one-line summary from Haiku, for crew status.
	summaryLimit = limit{after: 30 * time.Second}
	// Worktrunk making or removing a worktree, with the repo's hooks.
	wtLimit = limit{after: 15 * time.Minute}
	// A Codex review. It's also stopped when it goes quiet (codexStallLimit).
	codexLimit = limit{after: time.Hour}
	// A question a tool answers from what it has: its version, whether it's
	// signed in.
	askLimit = limit{after: 30 * time.Second}
	// git clone, a repo in full.
	gitCloneLimit = limit{after: 30 * time.Minute}
	// git fetch, pull and ls-remote, which read a remote.
	gitReadLimit = limit{after: 5 * time.Minute}
	// Any other git: local work, and push. Hooks run in both (a worktree's
	// post-checkout, a pre-push).
	gitLimit = limit{after: 15 * time.Minute}
	// crew tick, and each of its steps. A step stops its own calls when it
	// gets TERM, which takes them up to stopGrace, so it gets longer.
	tickLimit = limit{after: 30 * time.Minute, leaveChildren: true, grace: 2 * stopGrace}
)

// gitLimitOf is the limit of the git call args, by its subcommand: a clone, a
// read of a remote, or any other.
func gitLimitOf(args []string) limit {
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "-C", "-c":
			i++
		case "clone":
			return gitCloneLimit
		case "fetch", "pull", "ls-remote":
			return gitReadLimit
		default:
			return gitLimit
		}
	}
	return gitLimit
}

// stopGrace is how long a stopped call has to exit after TERM, before KILL.
const stopGrace = 5 * time.Second

func (l limit) String() string {
	switch d := l.after; {
	case d < time.Second:
		return d.String()
	case d < time.Minute:
		return fmt.Sprintf("%ds", d/time.Second)
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	default:
		return fmt.Sprintf("%dh", d/time.Hour)
	}
}

// timedOut is the error of a call stopped at its limit. It doesn't name the
// call: the caller's own error does, and crew has said which call it stopped.
type timedOut struct{ limit limit }

func (e timedOut) Error() string { return "timed out after " + e.limit.String() }

// stopReports is where crew says it stopped a call: stderr when w is nil, or
// nothing while crew status's live view has the terminal.
var stopReports struct {
	sync.Mutex
	w io.Writer
}

// reportStopsTo sends the reports of stopped calls to w until restore runs.
func reportStopsTo(w io.Writer) (restore func()) {
	stopReports.Lock()
	defer stopReports.Unlock()
	was := stopReports.w
	stopReports.w = w
	return func() {
		stopReports.Lock()
		defer stopReports.Unlock()
		stopReports.w = was
	}
}

// stopped says crew stopped the call args at its limit, and returns the error
// the call gives its caller.
func stopped(args []string, l limit) error {
	stopReports.Lock()
	defer stopReports.Unlock()
	w := stopReports.w
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintf(w, "crew: stopped %s: it ran past its %s limit\n", callName(args), l)
	return timedOut{l}
}

// callName is a call as a person needs it: the tool and its first words, on
// one line, without the directory -C gives or the settings git's -c does.
func callName(args []string) string {
	words := []string{filepath.Base(args[0])}
	for i := 1; i < len(args); i++ {
		if args[i] == "-C" || (args[i] == "-c" && words[0] == "git") {
			i++
			continue
		}
		words = append(words, strings.Fields(args[i])...)
	}
	name := strings.Join(words, " ")
	if r := []rune(name); len(r) > 60 {
		name = string(r[:59]) + "…"
	}
	return "'" + name + "'"
}

// call is an outside tool's process, started with a limit.
type call struct {
	cmd   *exec.Cmd
	limit limit
	timer *time.Timer
	// stopOnce runs the one stop, and done is closed once it has finished.
	stopOnce sync.Once
	done     chan struct{}
	// mu guards timedOut and exited. Once exited is set, Wait has reaped the
	// process, and its pid may be another's: nothing stops it from then on.
	mu       sync.Mutex
	timedOut bool
	exited   bool
}

// startWithin starts cmd with limit l, and returns at once.
func startWithin(cmd *exec.Cmd, l limit) (*call, error) {
	if cmd.WaitDelay == 0 {
		// How long Wait waits for the output of what cmd started, once cmd
		// has exited.
		cmd.WaitDelay = stopGrace
	}
	c := &call{cmd: cmd, limit: l, done: make(chan struct{})}
	calls.Lock()
	if calls.ending {
		calls.Unlock()
		select {} // crew is ending, and starts nothing more
	}
	defer calls.Unlock()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	calls.catchTerm.Do(stopCallsOnTerm)
	calls.inFlight[c] = true
	c.timer = time.AfterFunc(l.after, c.timeOut)
	return c, nil
}

// timeOut stops c at its limit, unless it has just exited.
func (c *call) timeOut() {
	c.mu.Lock()
	exited := c.exited
	c.timedOut = !exited
	c.mu.Unlock()
	if !exited {
		c.stop()
	}
}

// stop ends c's process, and what it started unless c leaves its children:
// TERM, then KILL to what's still there after stopGrace. A second stop waits
// for the first, and a call that has exited is left alone.
func (c *call) stop() {
	c.stopOnce.Do(func() {
		defer close(c.done)
		c.mu.Lock()
		exited := c.exited
		c.mu.Unlock()
		if exited {
			return
		}
		pids := []int{c.cmd.Process.Pid}
		if !c.limit.leaveChildren {
			// Listed before TERM, while each still has the parent that started
			// it. When the listing fails, the call itself is still stopped.
			if tree, err := proc.Tree(c.cmd.Process.Pid); err == nil {
				pids = tree
			}
		}
		proc.Kill(proc.Term(pids, cmp.Or(c.limit.grace, stopGrace)))
	})
	<-c.done
}

// wait waits for c to exit, and for a stop to finish. A call that timed out
// gives timedOut, said once. A call that succeeded gives no error even when
// something it started still held its output (exec.ErrWaitDelay).
func (c *call) wait() error {
	err := c.cmd.Wait()
	c.timer.Stop()
	calls.Lock()
	delete(calls.inFlight, c)
	calls.Unlock()
	c.mu.Lock()
	c.exited = true
	timedOut := c.timedOut
	c.mu.Unlock()
	if ending() {
		select {} // crew ends before its caller acts on the stop
	}
	if timedOut {
		<-c.done // what it started may outlive it by a moment
		return stopped(c.cmd.Args, c.limit)
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

// kill stops c now, by its rules.
func (c *call) kill() { c.stop() }

// runWithin runs cmd with limit l, as exec.Cmd.Run does.
func runWithin(cmd *exec.Cmd, l limit) error {
	c, err := startWithin(cmd, l)
	if err != nil {
		return err
	}
	return c.wait()
}

// outputWithin is cmd's stdout, as exec.Cmd.Output gives it, run with limit l.
// A failure's *exec.ExitError holds its stderr, unless cmd sends that
// elsewhere.
func outputWithin(cmd *exec.Cmd, l limit) ([]byte, error) {
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	captured := cmd.Stderr == nil
	if captured {
		cmd.Stderr = &stderr
	}
	err := runWithin(cmd, l)
	if x, ok := err.(*exec.ExitError); ok && captured {
		x.Stderr = stderr.Bytes()
	}
	return out.Bytes(), err
}

// combinedOutputWithin is cmd's stdout and stderr, as exec.Cmd.CombinedOutput
// gives them, run with limit l.
func combinedOutputWithin(cmd *exec.Cmd, l limit) ([]byte, error) {
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := runWithin(cmd, l)
	return out.Bytes(), err
}

// calls is the calls in flight.
var calls = struct {
	sync.Mutex
	inFlight  map[*call]bool
	catchTerm sync.Once
	// ending: crew is stopping its calls before it ends (endCalls).
	ending bool
}{inFlight: map[*call]bool{}}

func ending() bool {
	calls.Lock()
	defer calls.Unlock()
	return calls.ending
}

// endCalls stops every call in flight, each by its rules, for crew to end: it
// returns once they've all been stopped, and they never return to their
// callers, nor does a call start from then on. It gives the names of the calls
// it stopped, sorted.
func endCalls() []string {
	calls.Lock()
	calls.ending = true
	var running []*call
	var names []string
	for c := range calls.inFlight {
		running = append(running, c)
		names = append(names, callName(c.cmd.Args))
	}
	calls.Unlock()
	var wg sync.WaitGroup
	for _, c := range running {
		wg.Go(c.stop)
	}
	wg.Wait()
	slices.Sort(names)
	return names
}

// stopCallsOnTerm has crew stop the calls in flight when it gets SIGTERM, then
// take the signal as it would have without this: crew dies by it, unless
// something else catches it too (the live view of crew status does).
func stopCallsOnTerm() {
	terms := make(chan os.Signal, 1)
	signal.Notify(terms, syscall.SIGTERM)
	go func() {
		<-terms
		endCalls()
		signal.Stop(terms)
		syscall.Kill(os.Getpid(), syscall.SIGTERM)
	}()
}
