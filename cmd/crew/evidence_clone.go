package main

// crew's clone of a project's evidence repo, and how its commits reach that repo
// (plans/worker-state-machine.md, "When origin is out of reach"). Two locks guard it.
// The remote lock is held by the one command that talks to the repo, which can take
// minutes. The clone's lock is held only while git works in the clone. So crew evidence
// can commit while a driver waits for a repo that doesn't answer. A command that takes
// both takes the remote lock first.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// evidenceClone is where crew keeps its clone of p's evidence repo: beside the
// project's worktrees and outside every one, so no worker writes to it.
func evidenceClone(p *Project) string { return filepath.Join(p.WorkRoot(), p.Name, "_evidence") }

// evidenceLock takes the lock on project's evidence clone, waiting up to 2
// minutes for it: one command uses the clone at a time. Close the file to let
// it go. It waits through the tools, so a test can act while a command waits
// for the lock.
func (c *Crew) evidenceLock(project string) (*os.File, error) {
	lock, err := flock(c.path(".crew-evidence-"+project+".lock"), 2*time.Minute, c.tools.sleep)
	if errors.Is(err, errLocked) {
		return nil, fail("another crew command has held %s's evidence clone for 2 minutes; try again", project)
	}
	return lock, err
}

// evidenceRemoteLock takes the lock on asking project's evidence repo anything, and fails
// with a wait when another command still holds it after within.
func (c *Crew) evidenceRemoteLock(project string, within time.Duration) (*os.File, error) {
	lock, err := flock(c.path(".crew-evidence-"+project+".remote.lock"), within, c.tools.sleep)
	if errors.Is(err, errLocked) {
		return nil, originWait(fmt.Sprintf("another crew command is still waiting for %s's evidence repo", project))
	}
	return lock, err
}

// evidenceToPush says whether the clone holds commits that the evidence repo lacked when
// crew last fetched from it or pushed to it. It asks the repo nothing.
func evidenceToPush(clone string) bool {
	if !isDir(filepath.Join(clone, ".git")) {
		return false // git would look for a repo in the folders above
	}
	lacks, err := git(clone, "rev-list", "-n1", "HEAD", "--not", "--remotes=origin")
	return err == nil && lacks != ""
}

// pushEvidence brings the evidence repo every commit p's clone of it holds, whichever task
// they're of. It waits for the remote lock for up to within. It asks the repo nothing when
// there's nothing to push, and fails with a wait when it can't.
func (c *Crew) pushEvidence(p *Project, within time.Duration) error {
	clone := evidenceClone(p)
	if !evidenceToPush(clone) {
		return nil
	}
	held, err := c.evidenceRemoteLock(p.Name, within)
	if err != nil {
		return err
	}
	defer held.Close()
	if err := fetchEvidence(clone); err != nil {
		return err
	}
	if err := findDefaultBranch(clone); err != nil {
		return originWait(err.Error())
	}
	return c.sendEvidence(p.Name, clone)
}

// sendEvidence pushes the clone's commits to the evidence repo's default branch, until it
// holds them all: the ones made meanwhile too. When someone else's commits got there
// first, it merges them in, and tries up to five times, like pushLedger. The caller holds
// the remote lock, and has just fetched.
func (c *Crew) sendEvidence(project, clone string) error {
	for range 5 {
		if !evidenceToPush(clone) {
			return nil
		}
		commit, err := c.mergeOriginsEvidence(project, clone)
		if err != nil {
			return err
		}
		out, err := gitCombined(clone, "push", "-q", "origin", commit+":refs/heads/"+defaultBranch(clone))
		switch {
		case err == nil:
		case !pushRejected(string(out)):
			return waitOn(out, err)
		default:
			if err := fetchEvidence(clone); err != nil {
				return err
			}
		}
	}
	if evidenceToPush(clone) {
		return originWait(fmt.Sprintf("the evidence repo kept moving, so crew couldn't push from %s", clone))
	}
	return nil
}

// mergeOriginsEvidence merges the evidence repo's default branch, as last fetched, into
// the clone's, and returns the commit that holds both. It never rebases: links that crew
// evidence has printed name the clone's commits. Where both changed one file, which a task
// that moved between machines can do, the clone's stays. Each side's links still open its
// own, since they name commits.
func (c *Crew) mergeOriginsEvidence(project, clone string) (commit string, err error) {
	lock, err := c.evidenceLock(project)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	origins := "refs/remotes/origin/" + defaultBranch(clone)
	if !holds(clone, "HEAD", origins) {
		if err := resetClone(clone, "HEAD"); err != nil {
			return "", err
		}
		out, err := gitCombined(clone, "merge", "-q", "--no-ff", "--no-edit", "--allow-unrelated-histories",
			"-s", "ort", "-X", "ours", "-X", "no-renames", origins)
		// What's left is a file that one side changed and the other deleted, or made a
		// folder: git leaves both sides' in the clone, and both stay.
		if err != nil && !(gitOK(clone, "rev-parse", "-q", "--verify", "MERGE_HEAD") &&
			gitOK(clone, "add", "-f", "-A") && gitOK(clone, "commit", "-q", "--no-edit")) {
			gitOK(clone, "merge", "--abort")
			return "", fail("couldn't merge the evidence repo's commits into %s: %s", clone, whatGitSaid(string(out), err))
		}
	}
	return git(clone, "rev-parse", "HEAD")
}

// fetchEvidence brings the evidence repo's branches into the clone as they are now. It
// fails with a wait. The caller holds the remote lock.
func fetchEvidence(clone string) error {
	if err := fetchOrigin(clone, "--prune"); err != nil {
		return originWait(err.Error())
	}
	return nil
}

// resetClone puts the clone's branch at commit, and its files as they are there: nothing
// stays of what a command cut short left. The caller holds the clone's lock.
func resetClone(clone, commit string) error {
	if !gitOK(clone, "reset", "-q", "--hard", commit) || !gitOK(clone, "clean", "-qfdx") {
		return fail("couldn't reset %s to %s", clone, commit)
	}
	return nil
}

// findDefaultBranch notes in the clone which branch the evidence repo has as its default,
// which may have changed since the clone. An empty repo has none, which commitEvidence
// reports.
func findDefaultBranch(clone string) error {
	if gitOK(clone, "remote", "set-head", "origin", "--auto") {
		return nil
	}
	if branches, _ := git(clone, "for-each-ref", "refs/remotes/origin"); branches == "" {
		return nil
	}
	remote, _ := git(clone, "config", "--get", "remote.origin.url")
	return fail("couldn't find the default branch of the evidence repo %s; try again", remote)
}

// clonesRepo says whether clone is a clone of remote. It compares the URL as written,
// as git clone stored it: get-url would apply any insteadOf.
func clonesRepo(clone, remote string) bool {
	url, _ := git(clone, "config", "--get", "remote.origin.url")
	return url == remote
}

// cloneEvidence puts a new clone of remote at clone, in place of any clone there of a repo
// that EVIDENCE_REPO no longer names, whose branches must never reach this one. The old
// repo first gets what its clone still holds. A clone that fails leaves nothing at clone.
// The caller holds the remote lock.
func (c *Crew) cloneEvidence(project, remote, clone string) error {
	if evidenceToPush(clone) {
		err := fetchEvidence(clone)
		if err == nil {
			err = c.sendEvidence(project, clone)
		}
		if err != nil {
			return fail("%s holds evidence that its own repo doesn't have yet, so crew can't put a clone of %s there: %v", clone, remote, err)
		}
	}
	if err := asksRemote(".", remote); err != nil {
		return fail("couldn't clone the evidence repo %s: %v", remote, err)
	}
	made := clone + ".new"
	defer os.RemoveAll(made)
	if err := errors.Join(os.RemoveAll(made), os.MkdirAll(filepath.Dir(clone), 0o755)); err != nil {
		return err
	}
	if out, err := gitCombined(".", "clone", "-q", remote, made); err != nil {
		return fail("couldn't clone the evidence repo %s: %s", remote, whatGitSaid(string(out), err))
	}
	lock, err := c.evidenceLock(project)
	if err != nil {
		return err
	}
	defer lock.Close()
	if evidenceToPush(clone) {
		return fail("another crew command has just added evidence to %s, a clone of the old evidence repo; try again", clone)
	}
	return errors.Join(os.RemoveAll(clone), os.Rename(made, clone))
}
