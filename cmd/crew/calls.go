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
// and is meant to outlive the call.
//
// With no terminal and no program to ask with, a call never stops to ask for
// a password, a passphrase or a new host key: it fails at once, with its own
// error. Nor does it get Ctrl-C or a hangup: while calls are in flight, crew
// does, and ends them before it dies of that signal, or of TERM. crew ends any
// call still in flight when it exits.

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// limit is how long a call may run.
type limit time.Duration

// git's limits, by what the call does (gitLimitOf).
var (
	// git clone, a repo in full.
	gitCloneLimit = limit(30 * time.Minute)
	// git fetch, pull and ls-remote, which read a remote.
	gitReadLimit = limit(5 * time.Minute)
	// Any other git: local work, and push. Hooks run in both (a worktree's
	// post-checkout, a pre-push).
	gitLimit = limit(15 * time.Minute)
)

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

func (l limit) String() string {
	switch d := time.Duration(l); {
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
// is stopped with what it started, and gives timedOut. The limit ends when cmd
// exits, even while something it started still holds its output.
func runWithin(cmd *exec.Cmd, l limit) error {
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
		return err
	}
	err = calls.start(cmd)
	out.closeWriteEnds()
	if err != nil {
		out.wait()
		return err
	}
	// Whichever comes first, cmd's exit or its limit, claims decided, and
	// decides the call: a stop never begins once cmd has exited.
	var decided atomic.Bool
	stopping := make(chan struct{})
	timer := time.AfterFunc(time.Duration(l), func() {
		defer close(stopping)
		if decided.CompareAndSwap(false, true) {
			endGroup(cmd.Process.Pid)
		}
	})
	err = cmd.Wait()
	exitedFirst := decided.CompareAndSwap(false, true)
	// When the timer has fired, wait for its stop to finish, so none outlives
	// the call.
	if !timer.Stop() {
		<-stopping
	}
	out.wait()
	calls.done(cmd)
	// The limit claimed the call first, and cmd ended from its stop.
	if !exitedFirst && err != nil {
		return stopped(cmd.Args, l)
	}
	return err
}

// endGroup ends the process group pgid, a call's: TERM, then KILL if anything
// is still in it after stopGrace. No process takes a group's number while any
// process is in it, so the signals reach only what the call started. A group
// can't be waited on, so endGroup checks every 50ms whether any process is
// left in it (signal 0 sends nothing, and fails once the group is empty).
func endGroup(pgid int) {
	syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(stopGrace)
	for syscall.Kill(-pgid, 0) == nil {
		if time.Now().After(deadline) {
			syscall.Kill(-pgid, syscall.SIGKILL)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// inFlight is the calls running, each by its process group. A call has no
// terminal, so Ctrl-C and a hangup reach crew and not its calls. While a call
// is in flight, crew catches them, and TERM, ends its calls in flight, then
// takes the signal as it would have without catching it. While none is, the
// signals go where they would without crew's calls: to crew's other handlers,
// or to Go, which ends crew.
type inFlight struct {
	mu      sync.Mutex
	pgids   map[int]bool
	ending  bool // a signal is ending the calls
	exiting bool // crew is on its way out (endAll)
	ends    int  // endGroups under way
	changed *sync.Cond
	caught  chan os.Signal
}

var calls = newInFlight()

func newInFlight() *inFlight {
	f := &inFlight{pgids: map[int]bool{}, caught: make(chan os.Signal, 1)}
	f.changed = sync.NewCond(&f.mu)
	go func() {
		for sig := range f.caught {
			f.end(sig.(syscall.Signal))
		}
	}()
	return f
}

// signalTaken is how long end gives the signal it sends crew to end it. The
// signal can reach another of crew's threads after Kill returns; a second is
// long past that, and short beside a person waiting on Ctrl-C.
const signalTaken = time.Second

// endingSignals are the signals a person or the system sends to end crew. crew
// catches each, unless it was started ignoring it (under nohup, say): then it
// goes on ignoring it.
var endingSignals = []os.Signal{syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM}

// start starts cmd as a call in flight. While the calls are held (hold), it
// waits, so that no call starts that a stop would miss.
func (f *inFlight) start(cmd *exec.Cmd) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hold()
	// From before cmd starts, so no signal falls between.
	f.catch(true)
	if err := cmd.Start(); err != nil {
		f.catch(len(f.pgids) > 0)
		return err
	}
	f.pgids[cmd.Process.Pid] = true
	return nil
}

// done takes cmd out of the calls in flight. While the calls are held, it
// waits, so no caller goes on from a call a signal stopped: crew dies first.
func (f *inFlight) done(cmd *exec.Cmd) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.pgids, cmd.Process.Pid)
	// While a signal ends the calls, end decides what crew catches.
	if !f.ending {
		f.catch(len(f.pgids) > 0)
	}
	f.hold()
}

// hold waits while a signal ends the calls, and for good once crew is on its
// way out. Call it with f.mu held.
func (f *inFlight) hold() {
	for f.ending || f.exiting {
		f.changed.Wait()
	}
}

// catch has crew catch the ending signals, or stop catching them. Call it with
// f.mu held.
func (f *inFlight) catch(on bool) {
	if !on {
		signal.Stop(f.caught)
		return
	}
	for _, sig := range endingSignals {
		if !signal.Ignored(sig) {
			signal.Notify(f.caught, sig)
		}
	}
}

// end, for a signal crew caught:
//  1. ends the calls in flight, holding back new calls and the callers of the
//     ended ones (start, done);
//  2. stops catching the signals and sends crew sig again, so Go takes it as
//     it does a signal nothing catches: crew dies of it, as it would have;
//  3. if crew is still running after a while, something else catches sig too,
//     as crew status's live view does. Then end lets calls go on: the ones it
//     ended fail as any call can, and new ones start.
func (f *inFlight) end(sig syscall.Signal) {
	f.mu.Lock()
	f.ending = true
	f.mu.Unlock()
	f.endGroups()

	f.mu.Lock()
	f.catch(false)
	f.mu.Unlock()
	syscall.Kill(os.Getpid(), sig)
	time.Sleep(signalTaken)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.catch(len(f.pgids) > 0)
	f.ending = false
	f.changed.Broadcast()
}

// endAll ends the calls in flight, for crew on its way out, and waits for
// every end under way, a signal's included. A call still running when crew
// exits would run on with no limit: one started by a job of crew status's live
// view, say, which doesn't wait for its jobs. endAll holds back every call
// after them, and the callers of the ended ones, for good.
func (f *inFlight) endAll() {
	f.mu.Lock()
	f.exiting = true
	f.mu.Unlock()
	f.endGroups()
	f.mu.Lock()
	defer f.mu.Unlock()
	for f.ends > 0 {
		f.changed.Wait()
	}
}

// endGroups ends the calls in flight, and returns once all of them are over.
func (f *inFlight) endGroups() {
	f.mu.Lock()
	pgids := slices.Collect(maps.Keys(f.pgids))
	f.ends++
	f.mu.Unlock()
	var ended sync.WaitGroup
	for _, pgid := range pgids {
		ended.Go(func() { endGroup(pgid) })
	}
	ended.Wait()
	f.mu.Lock()
	f.ends--
	f.changed.Broadcast()
	f.mu.Unlock()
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
