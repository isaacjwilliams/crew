package main

// A call crew makes to an outside tool runs with a time limit fit to what it
// does, so no call can hang a command. A call that runs past its limit is
// stopped, with what it started, and crew says which call it stopped. The
// caller then gets an error, timedOut, and goes on as it does when that call
// fails. A call in a group (startInGroup) has the limit its starter gives it,
// or none.
//
// A call runs in a session of its own, so in a process group of its own, with
// no terminal. At its limit that group is ended: TERM, then KILL after a grace
// to what's left. What leaves the group on purpose (git's gc --auto, an ssh
// master connection) starts a session of its own, sends its output elsewhere
// and is meant to outlive the call. A call that may start what must outlive it
// in its group, the background-session daemon or a browser, is stopped alone:
// only its own process is ended (stopAlone). A call in a group, as Claude
// Code's calls run, is stopped with every process in its group (proc.Group),
// what left its session included: all it starts is its work.
//
// With no terminal and no program to ask with, a call never stops to ask for
// a password, a passphrase or a new host key: it fails at once, with its own
// error. Nor does it get Ctrl-C or a hangup from the terminal: crew ends its
// calls in flight as it exits, whether its command is done or a signal ends it
// (main). A call in a group is one of them only when its limit says so
// (endsWithCrew).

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

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// limit is how long a call may run, and how it's stopped. The zero limit is
// none: the call runs until it ends, however long that is.
type limit struct {
	after time.Duration
	// stopAlone: a stop ends only the call's own process, and leaves what it
	// started.
	stopAlone bool
	// grace is how long the call has after TERM, before KILL: stopGrace
	// unless it says otherwise.
	grace time.Duration
	// endsWithCrew: a call in a group ends as crew does, as every other call
	// always does. Without it, a call in a group outlives crew (startInGroup).
	endsWithCrew bool
	// leavesNothing: once the call's own process has exited, whatever is left in its
	// process group ends too.
	leavesNothing bool
	// endsIfCrewIsKilled: the system ends the call's own process when crew is killed
	// outright (KILL), which gives crew no time to. Only Linux can (endWithParent).
	endsIfCrewIsKilled bool
}

// The limits of crew's calls to claude, gh, wt, codex, rex and tmux, by what
// each does. A call at the terminal has no limit, for a person to answer it
// (tools.runAtTerminal, tools.execClaude), and a call in a group has the one
// its starter gives it, or none (startInGroup).
var (
	// claude agents, stop and rm, which ask the background-session daemon.
	// claude starts the daemon when it isn't running, in the call's group, and
	// ending the group would end the daemon and every session under it, so
	// these and a launch are stopped alone. Leaving the daemon running costs
	// nothing: crew assumes an idle one makes no model requests (principle
	// 10), which Claude Code's docs don't say.
	daemonLimit = limit{after: 30 * time.Second, stopAlone: true}
	// claude --bg, which starts a session, and the daemon if it isn't running.
	launchLimit = limit{after: time.Minute, stopAlone: true}
	// An agent's call that does a whole job: the gardener's or the misses agent's.
	sessionLimit = limit{after: time.Hour}
	// A few words from Haiku on what a command does, for crew status.
	summaryLimit = limit{after: 30 * time.Second}
	// Whether one criterion's evidence still holds after a change: a few seconds
	// from Sonnet, or more on a long diff.
	evidenceJudgeLimit = limit{after: 2 * time.Minute}
	// gh: one request, or a few.
	ghLimit = limit{after: time.Minute}
	// gh api user, one small request, which also tells crew tick whether GitHub answers.
	ghLoginLimit = limit{after: 20 * time.Second, grace: time.Second}
	// gh pr ready, which crew runs with the ledger lock held. Even with the
	// stopGrace, it ends within ledgerLockWait.
	readyLimit = limit{after: 20 * time.Second}
	// gh api --paginate: a request a page, on a PR with hundreds of comments.
	ghPagesLimit = limit{after: 5 * time.Minute}
	// gh pr view --web, which opens a PR in the browser. It may start the
	// browser, in the call's group.
	browseLimit = limit{after: 30 * time.Second, stopAlone: true}
	// rex open, which asks the Rex server to open a URL on its client's
	// computer: 5 seconds more than the 10 Rex gives each connection.
	rexOpenLimit = limit{after: 15 * time.Second}
	// Worktrunk making or removing a worktree, with the repo's hooks.
	wtLimit = limit{after: 15 * time.Minute}
	// A Codex review. It's also stopped when it goes quiet (codexStallLimit).
	codexLimit = limit{after: time.Hour}
	// A question a tool answers from what it has: its version, whether it's
	// signed in, a setting.
	askLimit = limit{after: 30 * time.Second}
)

// git's limits, by what the call does (gitLimitOf).
var (
	// git clone, a repo in full.
	gitCloneLimit = limit{after: 30 * time.Minute}
	// git fetch, which a lot to bring can keep busy for a while. A fetch that
	// is stopped while it makes progress drops what it has, so one that always
	// needs longer would never finish.
	gitFetchLimit = limit{after: 5 * time.Minute}
	// git ls-remote, which reads a remote's refs and nothing more: a second or so. It
	// also tells crew whether the remote answers at all (asksRemote), several times in
	// a tick or a driver's step, so it's short.
	gitLsRemoteLimit = limit{after: 15 * time.Second, grace: time.Second}
	// A git call that can run one of the repo's hooks (githooks(5)) or the
	// file system monitor: gitLimitOf lists them. A hook is the user's own
	// code and may take long.
	gitHookLimit = limit{after: 15 * time.Minute}
	// Any other git: local work that runs no hook, which takes moments.
	gitLocalLimit = limit{after: time.Minute, endsIfCrewIsKilled: true}
)

// statusReadLimit is crew status's limit on what it reads while someone waits:
// the PRs, and the ledger another machine pushes, from GitHub; and how the
// tick's service is doing, from systemd or launchd. A read that ignores the
// TERM gets the KILL half a second later, which leaves half a second for the
// rest. So status answers within 5 seconds when GitHub or the
// service manager doesn't, from what the last sync recorded.
var statusReadLimit = limit{after: 4 * time.Second, grace: 500 * time.Millisecond}

// gitLimitOf is the limit of a git call by what it does: a clone, a read of a
// remote, a call that can run a hook, or local work that runs none. crew's git helpers take it
// from their arguments, which start with the subcommand: none passes git an
// option before it. The reference-transaction hook runs on every ref update, a
// fetch's included, and doesn't count here: no repo crew serves uses it.
func gitLimitOf(args []string) limit {
	var second string
	if len(args) > 1 {
		second = args[1]
	}
	switch args[0] {
	case "clone":
		return gitCloneLimit
	case "fetch":
		return gitFetchLimit
	case "ls-remote":
		return gitLsRemoteLimit
	// A call that may run a hook, judged by its subcommand alone: rebase
	// --abort runs none, and counts all the same. status, diff, ls-files and
	// clean may run the filesystem monitor, and add, reset and read-tree
	// write the index, which runs post-index-change; write-tree may too, as it
	// updates the index's cache of trees.
	case "commit", "push", "pull", "merge", "rebase", "checkout", "switch",
		"status", "diff", "ls-files", "clean", "add", "reset", "read-tree",
		"write-tree":
		return gitHookLimit
	case "worktree":
		// add checks out, which runs post-checkout, and remove asks the file
		// system monitor whether the worktree is clean.
		if second == "add" || second == "remove" {
			return gitHookLimit
		}
		return gitLocalLimit
	case "remote":
		// set-head --auto asks the remote which branch it has as its HEAD.
		if second == "set-head" {
			return gitLsRemoteLimit
		}
		return gitLocalLimit
	}
	return gitLocalLimit
}

// stopGrace is how long a stopped call has to exit after TERM, before KILL.
var stopGrace = 5 * time.Second

// String is the limit as a person reads it, rounded: readTickService gives
// each of its calls the time left of statusReadLimit, which is rarely a round
// number.
func (l limit) String() string {
	switch d := l.after; {
	case d < time.Second:
		return d.Round(time.Millisecond).String()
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
// one line, without the directory -C gives or the settings git's -c does, and
// without what puts a call in its group (proc.Unwrap).
func callName(args []string) string {
	args = proc.Unwrap(args)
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
	// group is the group the call runs in, when it runs in one
	// (startInGroup): a stop ends every process in it.
	group *proc.Group
}

// startWithin starts cmd with limit l, and returns at once, for a call crew
// watches while it runs.
func startWithin(cmd *exec.Cmd, l limit) (*call, error) {
	return begin(cmd, l, nil)
}

// startInGroup starts cmd, which g.Command made, with limit l, and returns at
// once. The zero limit is none. A stop, at the limit or by a kill, ends every
// process in g, so l's stopAlone makes no difference.
//
// Unless l says the call ends with crew, it isn't a call in flight, so it
// outlives crew's exit and signals. Three things end it: its input closing, g
// ending, or its limit. The crew process that started it keeps the limit, so
// if that process exits first, the call has no limit.
//
// To write to the call as it runs, take cmd.StdinPipe() before this: the pipe
// closes when this crew process exits. For output that must outlive this
// process, point cmd.Stdout at a file rather than at a writer crew copies to.
func startInGroup(cmd *exec.Cmd, g proc.Group, l limit) (*call, error) {
	return begin(cmd, l, &g)
}

// begin starts cmd with limit l, in a session of its own with no terminal and
// its output copied, and arms its limit. group is the call's group, or nil.
func begin(cmd *exec.Cmd, l limit, group *proc.Group) (*call, error) {
	c := &call{cmd: cmd, limit: l, group: group}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if l.endsIfCrewIsKilled {
		endWithParent(cmd.SysProcAttr)
	}
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	// No terminal, and no program that asks either: credentials come from a
	// credential helper or an ssh-agent, or the call fails at once. With
	// GIT_TERMINAL_PROMPT=0, git says so plainly, rather than that it can't
	// find a terminal. An empty GIT_ASKPASS overrides core.askPass and
	// SSH_ASKPASS for git; SSH_ASKPASS_REQUIRE=never is OpenSSH 8.4's and up.
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS_REQUIRE=never")
	out, err := copyOutput(cmd)
	if err != nil {
		return nil, err
	}
	c.out, c.exited, c.stopped = out, make(chan struct{}), make(chan struct{})
	if c.group != nil && !l.endsWithCrew {
		// Not a call in flight: crew's exit doesn't end it (startInGroup).
		err = cmd.Start()
	} else {
		err = calls.start(c)
	}
	out.closeWriteEnds()
	if err != nil {
		out.wait()
		return nil, err
	}
	if c.limit.after > 0 {
		c.timer = time.AfterFunc(c.limit.after, func() { c.stop(true) })
	}
	return c, nil
}

// wait waits for the call to exit, as exec.Cmd.Wait does. The limit ends when
// cmd exits, even while something it started still holds its output.
func (c *call) wait() error {
	err := c.cmd.Wait()
	close(c.exited)
	if c.timer != nil {
		c.timer.Stop()
	}
	stoppedFirst := !c.decided.CompareAndSwap(false, true)
	if stoppedFirst {
		<-c.stopped // so no stop outlives the call
	} else if c.limit.leavesNothing {
		endGroup(c.cmd.Process.Pid, cmp.Or(c.limit.grace, stopGrace))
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

// end ends every process in the call's group when it runs in one, its own
// process when it's stopped alone, and its process group otherwise. begin
// starts each call in a session of its own, so its pid is its process group's
// number too.
func (c *call) end() {
	grace := cmp.Or(c.limit.grace, stopGrace)
	switch {
	case c.group != nil:
		c.endEverything(grace)
	case c.limit.stopAlone:
		c.endAlone(grace)
	default:
		endGroup(c.cmd.Process.Pid, grace)
	}
}

// endEverything ends the call's process group and every process in its
// group at once, so each process gets one grace. The group catches what left
// the process group; the process group catches the call before systemd-run
// has put it in its group's scope. When the group can't be listed, it says so.
func (c *call) endEverything(grace time.Duration) {
	processGroupEnded := make(chan struct{})
	go func() {
		endGroup(c.cmd.Process.Pid, grace)
		close(processGroupEnded)
	}()
	left, err := c.group.End(grace)
	<-processGroupEnded
	if quietReports.Load() > 0 {
		return
	}
	if err != nil {
		warn("couldn't end all that %s started, only its process group: %v", callName(c.cmd.Args), err)
	} else if len(left) > 0 {
		warn("%s left processes %v running after its stop", callName(c.cmd.Args), left)
	}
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

// inFlight is what crew clears up on its way out (end): the calls running, all
// but those in a group that outlive crew (startInGroup), and the directories
// that hold the files of calls still being made or read (scratchDir).
type inFlight struct {
	mu      sync.Mutex
	calls   map[*call]bool
	scratch map[string]bool
}

var calls = newInFlight()

func newInFlight() *inFlight {
	return &inFlight{calls: map[*call]bool{}, scratch: map[string]bool{}}
}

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

// scratchDir makes a temporary directory for the files of a call that ends
// with crew, and gives back what removes it. A signal that ends crew runs no
// deferred remove, so end removes the directories left.
func (f *inFlight) scratchDir() (dir string, remove func(), err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	dir, err = os.MkdirTemp("", "crew-call-")
	if err != nil {
		return "", nil, err
	}
	f.scratch[dir] = true
	return dir, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		os.RemoveAll(dir)
		delete(f.scratch, dir)
	}, nil
}

// end ends the calls in flight, for crew on its way out, then removes the
// scratch directories left, and returns with the calls' names, sorted. It never
// unlocks f, on purpose: from then on start, done and scratchDir block until
// crew exits, so no call starts, no caller goes on from a call end ended, and a
// second end blocks too.
func (f *inFlight) end() (names []string) {
	f.mu.Lock() // never unlocked
	var ended sync.WaitGroup
	for c := range f.calls {
		names = append(names, callName(c.cmd.Args))
		ended.Go(c.end)
	}
	ended.Wait()
	for dir := range f.scratch {
		os.RemoveAll(dir)
	}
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
func outputWithin(cmd *exec.Cmd, l limit) ([]byte, error) {
	return outputOf(cmd, func() error { return runWithin(cmd, l) })
}

// combinedOutputWithin is cmd's stdout and stderr, as exec.Cmd.CombinedOutput
// gives them, run with limit l.
func combinedOutputWithin(cmd *exec.Cmd, l limit) ([]byte, error) {
	return combinedOutputOf(cmd, func() error { return runWithin(cmd, l) })
}

// outputOf is cmd's stdout, as exec.Cmd.Output gives it, once run has run it.
// A failure's *exec.ExitError holds its stderr, unless cmd sends that
// elsewhere.
func outputOf(cmd *exec.Cmd, run func() error) ([]byte, error) {
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	captured := cmd.Stderr == nil
	if captured {
		cmd.Stderr = &stderr
	}
	err := run()
	if x, ok := err.(*exec.ExitError); ok && captured {
		x.Stderr = stderr.Bytes()
	}
	return out.Bytes(), err
}

// combinedOutputOf is cmd's stdout and stderr, as exec.Cmd.CombinedOutput
// gives them, once run has run it.
func combinedOutputOf(cmd *exec.Cmd, run func() error) ([]byte, error) {
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := run()
	return out.Bytes(), err
}
