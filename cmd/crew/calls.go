package main

// A call crew makes to an outside tool runs with a time limit fit to what it
// does, so no call can hang a command. A call that runs past its limit is
// stopped, with what it started, and crew says which call it stopped. The
// caller then gets an error, timedOut, and goes on as it does when that call
// fails.
//
// A call is stopped by its process tree, found from the process table: TERM to
// the call and what it started, then KILL to what's left after a grace. It
// isn't given a process group of its own, so Ctrl-C, SIGHUP and a terminal
// prompt (an ssh passphrase) reach it as they reach crew.

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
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

// quietStops keeps the reports of stopped calls off stderr until restore runs.
// Whoever calls it says a timedOut itself, where the user needs to know.
func quietStops() (restore func()) {
	quietReports.Add(1)
	return func() { quietReports.Add(-1) }
}

// stopped says crew stopped the call args, and why, unless the reports are
// quiet, and returns err for the call to give its caller. Most callers of git
// drop its error, so this is where a person learns which call it was.
func stopped(args []string, why string, err error) error {
	if quietReports.Load() == 0 {
		warn("stopped %s: %s", callName(args), why)
	}
	return err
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
// is stopped with what it started (stopTree), and gives timedOut. A call that
// succeeded gives no error even when something it started still held its
// output (exec.ErrWaitDelay).
func runWithin(cmd *exec.Cmd, l limit) error {
	if cmd.WaitDelay == 0 {
		// How long Wait waits for the output of what cmd started, once cmd
		// has exited.
		cmd.WaitDelay = stopGrace
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// mu is held through a stop. Once cmd has exited, no stop starts: Wait
	// reaps it, and from then on its pid may be another process's.
	pid := cmd.Process.Pid
	var mu sync.Mutex
	exited, late := false, false
	timer := time.AfterFunc(time.Duration(l), func() {
		mu.Lock()
		defer mu.Unlock()
		if !exited {
			late = stopTree(pid)
		}
	})
	defer timer.Stop()
	// awaitExit sees cmd exit before Wait reaps it. Wait may then wait a while
	// longer, for what cmd started to let go of its output.
	watch := awaitExit(pid)
	mu.Lock() // so a stop under way finishes first
	exited = true
	if watch != nil && !late {
		// With no watch, nothing would keep a stop from coming after Wait
		// reaped cmd, when its pid may be another process's. So cmd is
		// stopped now, while its pid is its own, and fails even if it had
		// exited.
		stopTree(pid)
	}
	mu.Unlock()
	err := cmd.Wait()
	switch {
	case late:
		return stopped(cmd.Args, "it ran past its "+l.String()+" limit", timedOut{l})
	case watch != nil:
		unwatched := fmt.Errorf("crew couldn't watch for it to exit: %w", watch)
		return stopped(cmd.Args, unwatched.Error(), unwatched)
	case errors.Is(err, exec.ErrWaitDelay):
		return nil
	}
	return err
}

// awaitExit is proc.AwaitExit. Tests stand in for the system failing it.
var awaitExit = proc.AwaitExit

// stopTree ends pid and what it started: TERM, then KILL after stopGrace to
// what's still there and what that started meanwhile. It reports whether pid
// still ran: one that has exited, and waits to be reaped, isn't stopped.
func stopTree(pid int) bool {
	// Listed before TERM, while each still has the parent that started it.
	// When the listing fails, the call itself is still stopped.
	pids, err := proc.Tree(pid)
	if err != nil {
		pids = []int{pid}
	}
	if len(pids) == 0 {
		return false
	}
	left := proc.Term(pids, stopGrace)
	// A hook's TERM handler, say, may have started more.
	if more, err := proc.Tree(left...); err == nil {
		left = more
	}
	proc.Kill(left)
	return true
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
