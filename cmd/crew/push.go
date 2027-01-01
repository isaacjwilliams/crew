package main

// The ledger goes to the home's origin, the person's private repo, soon after each
// commit, so a machine that dies loses seconds of decisions. A command never waits
// for that: pushSoon pushes in a process of its own. crew tick ends with a push in
// the foreground, which catches anything a background push missed.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

// commit commits the ledger as commitLedger does, and never fails the command:
// it only warns when it can't.
func (c *Crew) commit(msg string) {
	switch err := c.commitLedger(msg); {
	case errors.Is(err, errHomeRepo):
		c.warn("%s is not its own git repo; not committing", c.Home)
	case err != nil:
		c.warn("ledger commit failed (continuing)")
	}
}

// errHomeRepo is commitLedger's error, with the reason, when ownRepo refuses the
// home. commit has a warning of its own for it.
var errHomeRepo = errors.New("crew can't use the home as a git repo of its own")

// failedAfterCommit is commitLedger's error when git made the commit, then failed: a
// post-commit hook ran too long, say. That commit starts no push of its own, so it
// goes with the next one. commit warns of it as of any other failure; a driver
// takes the commit as made (commitWrite).
type failedAfterCommit struct{ error }

// commitLedger commits the ledger, and nothing else in the home, then starts a
// push in the background. It's for a caller that can't go on without the commit:
// its error says why there's none, unless it's a failedAfterCommit, whose commit
// git made. It commits only when the home is its own repo: in a home inside
// another repo, it would commit to that one. When git refuses the commit, it
// unstages the ledger, so a commit made by hand in the home takes nothing crew
// couldn't commit. Call it with the ledger lock held: no other crew command commits
// meanwhile, so a HEAD that moves is this commit.
//
// Nearly every call has something to commit, and git add names what it stages. So
// commitLedger asks git whether anything changed only when git add names nothing, or
// when the commit fails: a change left staged and then undone is named, yet leaves
// nothing to commit.
func (c *Crew) commitLedger(msg string) error {
	head, err := ownRepoHead(c.Home)
	if err != nil {
		return fmt.Errorf("%w: %w", errHomeRepo, err)
	}
	var paths []string
	for _, p := range statePaths {
		if _, err := os.Stat(c.path(p)); err == nil {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	gitOnLedger := func(command string, options ...string) error {
		args := slices.Concat([]string{command}, options, []string{"--"}, paths)
		if out, err := gitCombined(c.Home, args...); err != nil {
			return fmt.Errorf("git %s: %w: %s", command, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	nothingToCommit := func() bool { return gitOnLedger("diff", "--cached", "--quiet") == nil }
	staged, err := git(c.Home, slices.Concat([]string{"add", "-A", "--verbose", "--"}, paths)...)
	if err != nil {
		return fmt.Errorf("git add: %w: %s", err, strings.TrimSpace(stderrOf(err)))
	}
	// Without this, git commit would run the home's pre-commit hook for nothing.
	if staged == "" && nothingToCommit() {
		return nil
	}
	err = gitOnLedger("commit", "-qm", msg)
	if err == nil {
		c.pushSoon()
		return nil
	}
	// Read again only for HEAD. One that can't be read doesn't show that git committed.
	if now, unread := ownRepoHead(c.Home); unread == nil && now != "" && now != head {
		return failedAfterCommit{err}
	}
	if nothingToCommit() {
		return nil
	}
	return errors.Join(err, gitOnLedger("reset", "-q")) // the ledger's paths alone
}

// ledgerPushed reports whether origin has every ledger commit this machine has.
func (c *Crew) ledgerPushed() bool {
	head, err1 := git(c.Home, "rev-parse", "@")
	up, err2 := git(c.Home, "rev-parse", "@{u}")
	return err1 == nil && err2 == nil && head == up
}

// adoptOriginCommits takes in the commits origin has and this machine hasn't (one
// made on GitHub, or pushed from another clone). It fetches them without the
// ledger lock, then rebases the ledger onto what it fetched under the lock, so no
// crew command commits meanwhile. Call it without the ledger lock. It fails if
// they moved the lease to another machine: that marks the lease lost, and this
// machine must not push over them.
func (c *Crew) adoptOriginCommits(w io.Writer) bool {
	if err := fetchOrigin(c.Home); err != nil {
		fmt.Fprintln(w, err)
		return false
	}
	if holder, ok := c.originHolder(); ok && holder != c.Host {
		os.WriteFile(c.leaseLost(), nil, 0o644)
		fmt.Fprintf(w, "origin says crew runs on %s now; not pushing. The next crew tick stands this machine down.\n", holder)
		return false
	}
	lock, err := flock(c.path(".crew.lock"), 30*time.Second, time.Sleep)
	if err == nil {
		defer lock.Close()
		// Onto the upstream, as git pull --rebase would after its own fetch.
		if gitTo(w, c.Home, "rebase", "-q", "--autostash") {
			return true
		}
		gitOK(c.Home, "rebase", "--abort")
	}
	fmt.Fprintln(w, "couldn't rebase the ledger onto origin; leaving it for crew tick")
	return false
}

// pushLedger pushes until origin has every ledger commit: up to five tries, a
// second apart when the push fails for a reason like the network. A push origin
// rejects for commits it has that this machine lacks takes those in first. An origin
// that doesn't answer gets no push: each would hold crew until its limit.
//
// The push has no -u: crew setup set the upstream once. -u rewrites .git/config on
// every push, and a crew tick that read the upstream at that moment would find
// none.
func (c *Crew) pushLedger(w io.Writer) bool {
	for range 5 {
		if c.ledgerPushed() {
			return true
		}
		if err := asksRemote(c.Home, "origin"); unanswered(err) {
			fmt.Fprintln(w, err)
			return false
		}
		out, err := gitCombined(c.Home, "push", "-q", "origin", "HEAD")
		if err == nil {
			continue
		}
		fmt.Fprintln(w, strings.TrimRight(string(out), "\n"))
		if pushRejected(string(out)) {
			if !c.adoptOriginCommits(w) {
				return false
			}
		} else {
			time.Sleep(time.Second)
		}
	}
	return c.ledgerPushed()
}

// pushRejected: git's output says origin has commits the push lacks.
func pushRejected(out string) bool {
	return strings.Contains(out, "[rejected]") || strings.Contains(out, "fetch first") || strings.Contains(out, "non-fast-forward")
}

// pushNow pushes in the foreground, after any background push that's running.
// Call it without the ledger lock.
func (c *Crew) pushNow(w io.Writer) bool {
	lock, err := flock(c.path(".crew-push.lock"), 60*time.Second, time.Sleep)
	if err != nil {
		return false
	}
	defer lock.Close()
	return c.pushLedger(w)
}

// pushSoon starts `crew push --soon` in a session of its own, logged to
// logs/push.log, and doesn't wait for it. Each Crew asks once whether the home has
// an origin. A driver runs for hours, so it can miss an origin added meanwhile; the
// next crew tick pushes to it.
func (c *Crew) pushSoon() {
	if c.hasOrigin == nil {
		has := gitOK(c.Home, "remote", "get-url", "origin")
		c.hasOrigin = &has
	}
	if !*c.hasOrigin {
		return
	}
	if _, err := startDetached(c.path("logs/push.log"), "push", "--soon"); err != nil {
		c.warn("couldn't start a push, so the ledger isn't pushed until the next crew tick: %v", err)
	}
}

// startDetached starts crew with args in a session of its own, and doesn't wait
// for it. What it prints goes on the end of the file log. exited closes when it
// exits.
func startDetached(log string, args ...string) (exited <-chan struct{}, err error) {
	out, err := openLog(log)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		cmd.Wait() // how it ended is in its log
	}()
	return done, nil
}

func init() {
	addCommand("push", cmdPush)
	addHelp(helpEntry{
		section: helpOther,
		order:   10,
		usage:   `crew push`,
		text: `Push the ledger to origin now (crew pushes it in
the background after every change)`,
	})
}

// crew push [--soon]. With --soon, what each change starts in the background: a
// push that finds another running leaves the work to it. So the running one,
// after it lets go of the lock, checks again whether origin has everything: a
// commit made while it held the lock would otherwise wait for the next commit or
// tick.
func cmdPush(c *Crew, args []string) error {
	switch {
	case len(args) == 1 && args[0] == "--soon":
		for {
			lock, err := flock(c.path(".crew-push.lock"), 0, time.Sleep)
			if err != nil {
				return nil
			}
			pushed := c.pushLedger(os.Stdout)
			lock.Close()
			if !pushed {
				return exitQuietly(1)
			}
			if c.ledgerPushed() {
				return nil
			}
		}
	case len(args) == 0:
		if err := c.requireHost(); err != nil {
			return err
		}
		if !c.pushNow(os.Stderr) {
			return fail("couldn't push the ledger to origin; crew tick tries again")
		}
		return nil
	}
	return usage("crew push")
}

// gitTo runs git in dir with its output going to w, and reports whether it succeeded.
func gitTo(w io.Writer, dir string, args ...string) bool {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stdout, cmd.Stderr = w, w
	return runWithin(cmd, gitLimitOf(args)) == nil
}
