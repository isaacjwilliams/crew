package main

// crew's locks are files in the home, taken with flock(2), the same lock
// util-linux flock takes:
//
//	.crew.lock       every change to the ledger (lock)
//	.crew-tick.lock  one crew tick at a time
//	.crew-push.lock  one ledger push at a time
//	.crew-upgrade.lock  one crew upgrade at a time
//	.crew-evidence-<p>.lock  one crew command at work in the clone of project p's evidence repo at a time (evidenceLock)
//	.crew-evidence-<p>.remote.lock  one crew command talking to that repo at a time (talkToEvidenceRepo)
//	.crew-news.lock  writing a line of news, or reading it for a lead (lockNews)
//	.crew-worktree-<p>-<task>.lock  one crew command in a task's worktree, or editing its PR, at a time (worktreeLock)
//	.crew-drive-<p>-<task>.lock  one driver running a task at a time (driverLock)
//
// A lock is held by its open file. Go opens files close-on-exec, so the sessions
// and processes crew starts never hold one.
//
// Every other crew command waits for .crew.lock, so it's held only while crew
// reads and writes the ledger: never while crew waits on GitHub, on a git call
// that reaches a remote, on a session or process to stop, or on a worktree's
// hooks. A command makes such a call without it, then takes it and checks the
// ledger again before it records what it decided. crew upgrade, crew host,
// crew pause and crew project add hold it across them on purpose. So do
// launchSession, to close the process of a session it resumes or replaces, the
// driver's first hand-over, to mark the PR ready (handOver), and a stand-down, so
// no session starts between its listing them and its reset (standDown).

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
	"time"
)

var errLocked = errors.New("locked")

// heldLock is a lock flock took, held until Close.
type heldLock struct{ file *os.File }

// Close lets go of the lock.
func (l *heldLock) Close() error { return unlockAndClose(l.file) }

// unlockAndClose lets go of any lock f holds, and closes it. Closing it alone
// wouldn't let go: a process another goroutine is starting has a copy of f until it
// execs, and the lock lasts as long as any copy.
func unlockAndClose(f *os.File) error {
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return f.Close()
}

// flock opens path and takes an exclusive lock on it, trying for up to wait (or
// once, when wait is 0) with sleep between tries. It returns errLocked when
// another process holds it. It adds up the time it slept rather than reading
// the clock, so a test's sleep that only counts the wait counts all of it.
func flock(path string, wait time.Duration, sleep func(time.Duration)) (*heldLock, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	const step = 100 * time.Millisecond
	for waited := time.Duration(0); ; waited += step {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &heldLock{f}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || waited >= wait {
			f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, errLocked
			}
			return nil, err
		}
		sleep(step)
	}
}

// flocked says whether a process holds the lock at path. It only looks: it leaves no
// file where there was none, and two looks at once don't take each other for a holder.
func flocked(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer unlockAndClose(f)
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

// ledgerLockWait is how long a command waits for the ledger lock another holds.
const ledgerLockWait = 30 * time.Second

// takeLock takes the ledger lock until unlock or the end of the process. Every
// change to the ledger takes it through lock, which also checks that this machine
// runs the crew; takeLock alone is for the commands that move the lease, and for a
// driver recording the end of what it ran (writeEnd). It waits through the tools, so a
// test can act while a command waits for the lock.
func (c *Crew) takeLock() error {
	if c.ledgerLock != nil {
		return nil
	}
	f, err := flock(c.path(".crew.lock"), ledgerLockWait, c.tools.sleep)
	if err != nil {
		return fail("ledger is locked by another crew command")
	}
	c.ledgerLock = f
	return nil
}

// withOwnLock is c for work that writes the ledger beside c's own, in the same
// process: the two take turns at the ledger lock, as two crew commands do.
func (c *Crew) withOwnLock() *Crew {
	beside := *c
	beside.ledgerLock = nil
	return &beside
}

func (c *Crew) lock() error {
	if err := c.takeLock(); err != nil {
		return err
	}
	return c.requireHost()
}

func (c *Crew) unlock() {
	if c.ledgerLock != nil {
		c.ledgerLock.Close()
		c.ledgerLock = nil
	}
}
