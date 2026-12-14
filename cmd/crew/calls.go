package main

// A call crew makes to an outside tool runs with a time limit fit to what it
// does, so no call can hang a command. A call that runs past its limit is
// stopped, with what it started, and crew says which call it stopped. The
// caller then gets an error, timedOut, and goes on as it does when that call
// fails.
//
// A call runs in a session of its own, so in a process group of its own, with
// no terminal. At its limit that group is ended: TERM, then KILL after a grace
// to what's left. What leaves the group on purpose (git's gc --auto, an ssh
// master connection) starts a session of its own, sends its output elsewhere
// and is meant to outlive the call. A call that may start what must outlive it
// in its group, the background-session daemon or a browser, is stopped alone:
// only its own process is ended (stopAlone).
//
// With no terminal and no program to ask with, a call never stops to ask for
// a password, a passphrase or a new host key: it fails at once, with its own
// error. Nor does it get Ctrl-C or a hangup from the terminal: crew ends its
// calls in flight as it exits, whether its command is done or a signal ends it
// (main).

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// limit is how long a call may run, and how it's stopped.
type limit struct {
	after time.Duration
	// stopAlone: a stop ends only the call's own process, and leaves what it
	// started.
	stopAlone bool
	// grace is how long the call has after TERM, before KILL: stopGrace
	// unless it says otherwise.
	grace time.Duration
}

// The limits of crew's calls to claude, gh, wt and codex, by what each does.
// A call with no limit has the terminal, for a person to answer
// (tools.runAtTerminal, tools.execClaude).
var (
	// claude agents, stop and rm, which ask the background-session daemon.
	// claude starts the daemon when it isn't running, in the call's group, and
	// ending the group would end the daemon and every session under it, so
	// these and a launch are stopped alone.
	daemonLimit = limit{after: 30 * time.Second, stopAlone: true}
	// claude --bg, which starts a session, and the daemon if it isn't running.
	launchLimit = limit{after: time.Minute, stopAlone: true}
	// A headless claude -p that does a whole job: the gardener's, an eval's.
	sessionLimit = limit{after: time.Hour}
	// A few words from Haiku on what a command does, for crew status.
	summaryLimit = limit{after: 30 * time.Second}
	// gh: one request, or a few.
	ghLimit = limit{after: time.Minute}
	// gh api --paginate: a request a page, on a PR with hundreds of comments.
	ghPagesLimit = limit{after: 5 * time.Minute}
	// gh pr view --web, which opens a PR in the browser. It may start the
	// browser, in the call's group.
	browseLimit = limit{after: 30 * time.Second, stopAlone: true}
	// Worktrunk making or removing a worktree, with the repo's hooks.
	wtLimit = limit{after: 15 * time.Minute}
	// A Codex review. It's also stopped when it goes quiet (codexStallLimit).
	codexLimit = limit{after: time.Hour}
	// A question a tool answers from what it has: its version, whether it's
	// signed in.
	askLimit = limit{after: 30 * time.Second}
)

// git's limits, by what the call does (gitLimitOf).
var (
	// git clone, a repo in full.
	gitCloneLimit = limit{after: 30 * time.Minute}
	// git fetch, pull and ls-remote, which read a remote.
	gitReadLimit = limit{after: 5 * time.Minute}
	// Any other git: local work, and push. Hooks run in both (a worktree's
	// post-checkout, a pre-push).
	gitLimit = limit{after: 15 * time.Minute}
)

// statusReadLimit is crew status's limit on what it reads while someone waits:
// the PRs, and the ledger another machine pushes, from GitHub; and how the
// tick's service is doing, from systemd or launchd. A read that ignores the
// TERM gets the KILL half a second later, which leaves half a second for the
// rest. So status answers within 5 seconds when GitHub or the
// service manager doesn't, from what the last sync recorded.
var statusReadLimit = limit{after: 4 * time.Second, grace: 500 * time.Millisecond}

// gitLimitOf is the limit of a git call by its subcommand: a clone, a read of
// a remote, or any other. crew's git helpers take it from their first argument:
// none passes git an option before the subcommand.
func gitLimitOf(subcommand string) limit {
	switch subcommand {
	case "clone":
		return gitCloneLimit
	case "fetch", "pull", "ls-remote":
		return gitReadLimit
	}
	return gitLimit
}

// stopGrace is how long a stopped call has to exit after TERM, before KILL.
var stopGrace = 5 * time.Second

// String is the limit as a person reads it, with seconds rounded:
// readTickService gives each of its calls the time left of statusReadLimit,
// which is a whisker short of a whole second.
func (l limit) String() string {
	switch d := l.after; {
	case d < time.Second:
		return d.String()
	case d < time.Minute:
		return fmt.Sprintf("%ds", d.Round(time.Second)/time.Second)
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

// quietReports counts what keeps the reports of stopped calls off stderr: crew
// status's live view, which has the terminal, and an operation run in-process,
// which reports through its Crew.
var quietReports atomic.Int32

// quietStops keeps the reports of stopped calls off stderr until restore runs:
// every call's in the process, not only the caller's. Whoever calls it says a
// timedOut itself, where the user needs to know.
func quietStops() (restore func()) {
	quietReports.Add(1)
	return func() { quietReports.Add(-1) }
}

// stopped says crew stopped the call args at its limit l, unless the reports
// are quiet, and returns timedOut for the call to give its caller. Most callers
// of git drop its error, so this is where a person learns which call it was.
func stopped(args []string, l limit) error {
	if quietReports.Load() == 0 {
		warn("stopped %s: it ran past its %s limit", callName(args), l)
	}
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

// runWithin runs cmd with limit l, as exec.Cmd.Run does. Past its limit, cmd
// is stopped with what it started, and gives timedOut.
func runWithin(cmd *exec.Cmd, l limit) error {
	c, err := startWithin(cmd, l)
	if err != nil {
		return err
	}
	return c.wait()
}

// call is a call in flight, started with its limit.
type call struct {
	cmd   *exec.Cmd
	limit limit
	out   *output
	timer *time.Timer
	// exited is closed once wait has reaped cmd, so a stop alone stops
	// waiting for it to exit (endAlone).
	exited chan struct{}
	// The first of cmd's exit, its limit and a kill claims decided, and
	// decides the call: a stop never begins once cmd has exited.
	decided atomic.Bool
	// stopped is closed once a stop that claimed the call has finished, and
	// atLimit says whether the limit made it. The stop sets atLimit before it
	// closes stopped, so wait reads it only after stopped is closed.
	stopped chan struct{}
	atLimit bool
}

// startWithin starts cmd with limit l, and returns at once, for a call crew
// watches while it runs.
func startWithin(cmd *exec.Cmd, l limit) (*call, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	// No terminal, and no program that asks either: credentials come from a
	// credential helper or an ssh-agent, or the call fails at once. With
	// GIT_TERMINAL_PROMPT=0, git says so plainly, rather than that it can't
	// find a terminal. An empty GIT_ASKPASS overrides core.askPass and
	// SSH_ASKPASS for git; SSH_ASKPASS_REQUIRE=never is ssh's own.
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS_REQUIRE=never")
	out, err := copyOutput(cmd)
	if err != nil {
		return nil, err
	}
	c := &call{cmd: cmd, limit: l, out: out, exited: make(chan struct{}), stopped: make(chan struct{})}
	if cmd.Cancel != nil {
		// A call made with a context (exec.CommandContext) is stopped as a
		// kill stops it once the context is done. exec's own Cancel would kill
		// cmd's process alone, and leave what it started running.
		cmd.Cancel = func() error { c.kill(); return nil }
	}
	err = calls.start(c)
	out.closeWriteEnds()
	if err != nil {
		out.wait()
		return nil, err
	}
	c.timer = time.AfterFunc(l.after, func() { c.stop(true) })
	return c, nil
}

// wait waits for the call to exit, as exec.Cmd.Wait does. The limit ends when
// cmd exits, even while something it started still holds its output.
func (c *call) wait() error {
	err := c.cmd.Wait()
	close(c.exited)
	c.timer.Stop()
	stoppedFirst := !c.decided.CompareAndSwap(false, true)
	if stoppedFirst {
		<-c.stopped // so no stop outlives the call
	}
	c.out.wait()
	calls.done(c)
	// The limit claimed the call first, and cmd ended from its stop.
	if stoppedFirst && c.atLimit && err != nil {
		return stopped(c.cmd.Args, c.limit)
	}
	return err
}

// kill stops the call now, unless it has exited, as crew codex stops a Codex
// that has stalled. wait then gives what cmd exited with.
func (c *call) kill() { c.stop(false) }

// stop ends the call, unless it has exited or another stop has claimed it.
func (c *call) stop(atLimit bool) {
	if !c.decided.CompareAndSwap(false, true) {
		return
	}
	defer close(c.stopped)
	c.atLimit = atLimit
	c.end()
}

// end ends the call's process group, or its own process when it's stopped
// alone. startWithin starts each call in a session of its own, so its pid is
// its group's number too.
func (c *call) end() {
	grace := cmp.Or(c.limit.grace, stopGrace)
	if c.limit.stopAlone {
		c.endAlone(grace)
		return
	}
	endGroup(c.cmd.Process.Pid, grace)
}

// endAlone ends the call's own process: TERM, then KILL if it hasn't exited
// after grace. What it started, in its group or not, is left running. Its
// os.Process signals it only until wait reaps it, so no signal reaches a
// process that took its pid since.
func (c *call) endAlone(grace time.Duration) {
	c.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-c.exited:
	case <-time.After(grace):
		c.cmd.Process.Kill()
	}
}

// endGroup ends the process group pgid, a call's: TERM, then KILL if anything
// is still in it after grace. No process takes a group's number while any
// process is in it, so the signals reach only what the call started. A group
// can't be waited on, so endGroup checks every 50ms whether any process is
// left in it (signal 0 sends nothing, and fails once the group is empty).
func endGroup(pgid int, grace time.Duration) {
	syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(grace)
	for syscall.Kill(-pgid, 0) == nil {
		if time.Now().After(deadline) {
			syscall.Kill(-pgid, syscall.SIGKILL)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// inFlight is the calls running, so crew can end them on its way out (end).
type inFlight struct {
	mu    sync.Mutex
	calls map[*call]bool
}

var calls = newInFlight()

func newInFlight() *inFlight { return &inFlight{calls: map[*call]bool{}} }

// start starts c's command as a call in flight.
func (f *inFlight) start(c *call) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := c.cmd.Start(); err != nil {
		return err
	}
	f.calls[c] = true
	return nil
}

// done takes c out of the calls in flight.
func (f *inFlight) done(c *call) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.calls, c)
}

// end ends the calls in flight, for crew on its way out, and returns once all
// of them are over, with their names, sorted. It never unlocks f, on purpose:
// from then on start and done block until crew exits, so no call starts, no
// caller goes on from a call end ended, and a second end blocks too.
func (f *inFlight) end() (names []string) {
	f.mu.Lock() // never unlocked
	var ended sync.WaitGroup
	for c := range f.calls {
		names = append(names, callName(c.cmd.Args))
		ended.Go(c.end)
	}
	ended.Wait()
	slices.Sort(names)
	return names
}

// output is the output of a call that crew copies itself, through pipes of
// its own. exec's Wait waits for the output it copies, which something the
// call started can hold open long after the call has exited.
type output struct {
	writeEnds, readEnds []*os.File
	copied              sync.WaitGroup
}

// copyOutput gives cmd's stdout and stderr a pipe each, or one pipe when both
// are the same writer, unless they're files, which exec doesn't copy.
func copyOutput(cmd *exec.Cmd) (*output, error) {
	o := &output{}
	stdout, err := o.pipe(cmd.Stdout)
	stderr := stdout
	if err == nil && cmd.Stderr != cmd.Stdout {
		stderr, err = o.pipe(cmd.Stderr)
	}
	if err != nil {
		o.closeWriteEnds()
		o.wait()
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return o, nil
}

func (o *output) pipe(w io.Writer) (io.Writer, error) {
	if _, isFile := w.(*os.File); isFile || w == nil {
		return w, nil
	}
	r, end, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	o.writeEnds, o.readEnds = append(o.writeEnds, end), append(o.readEnds, r)
	o.copied.Go(func() { io.Copy(w, r) })
	return end, nil
}

// closeWriteEnds closes crew's copies of the ends the call writes to, once it
// has its own, so a read ends when the call and what it started have closed
// theirs.
func (o *output) closeWriteEnds() {
	for _, end := range o.writeEnds {
		end.Close()
	}
}

// wait waits for the output to be copied, once the call has exited: for at
// most stopGrace while something it started holds the output open.
func (o *output) wait() {
	copied := make(chan struct{})
	go func() { o.copied.Wait(); close(copied) }()
	select {
	case <-copied:
	case <-time.After(stopGrace):
	}
	for _, r := range o.readEnds {
		r.Close()
	}
	<-copied // a closed read end ends its copy at once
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
