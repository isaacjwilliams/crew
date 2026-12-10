package main

// A call crew makes to an outside tool runs with a time limit fit to what it
// does, so no call can hang a command. A call that runs past its limit is
// stopped, with what it started, and crew says which call it stopped. The
// caller then gets an error, timedOut, and goes on as it does when that call
// fails.
//
// A call runs in a group of its own (proc.Group.Contain): a systemd scope on
// Linux, which holds every process the call starts, and on a Mac the marker
// those processes inherit. At its limit the group is ended: TERM, then KILL
// after a grace. The call keeps crew's terminal and process group, so Ctrl-C,
// SIGHUP and a terminal prompt (an ssh passphrase) reach it as they reach crew.
//
// Where groups can't be made (no user systemd, as on a CI runner), a call runs
// in no group, and a stop reaches the call alone.

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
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
// is stopped with what it started, and gives timedOut. A call that succeeded
// gives no error even when something it started still held its output
// (exec.ErrWaitDelay).
func runWithin(cmd *exec.Cmd, l limit) error {
	if cmd.WaitDelay == 0 {
		// How long Wait waits for the output of what cmd started, once cmd
		// has exited.
		cmd.WaitDelay = stopGrace
	}
	args := cmd.Args // Contain changes them on Linux
	group := proc.Group{Name: "crew-limit-" + rand.Text()}
	contained := checkGroups() == nil
	if contained {
		group.Contain(cmd)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var late atomic.Bool
	waited, stopping := make(chan struct{}), make(chan struct{})
	timer := time.AfterFunc(time.Duration(l), func() {
		defer close(stopping)
		late.Store(true)
		if contained {
			if _, err := group.End(stopGrace); err == nil {
				return
			}
		}
		stopAlone(cmd.Process, waited)
	})
	err := cmd.Wait()
	// Only a stop that began while cmd ran is what ended it. One that begins
	// after Wait returns finds nothing left to stop, but runWithin still waits
	// for it to finish, so no stop outlives its call.
	stoppedIt := late.Load()
	close(waited)
	if !timer.Stop() {
		<-stopping
	}
	switch {
	case errors.Is(err, exec.ErrWaitDelay):
		return nil
	case stoppedIt && err != nil:
		return stopped(args, l)
	}
	return err
}

// checkGroups is proc.CheckGroups. Tests stand in for a machine where groups
// can't be made.
var checkGroups = proc.CheckGroups

// stopAlone stops a call in no group: TERM, then KILL if it hasn't exited
// after stopGrace. waited closes once Wait has seen it exit. Go's own handle
// on the process never signals another process that took its number.
func stopAlone(p *os.Process, waited <-chan struct{}) {
	p.Signal(syscall.SIGTERM)
	select {
	case <-waited:
	case <-time.After(stopGrace):
		p.Kill()
	}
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
