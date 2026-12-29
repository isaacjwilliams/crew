package main

// crew's clone of a project's evidence repo, and how its commits reach that repo
// (plans/worker-state-machine.md, "When origin is out of reach"). Two locks guard it:
//   - The remote lock is held by the one command that talks to the repo (evidenceTalk),
//     which can take minutes.
//   - The clone's lock is held only while git works in the clone (evidenceLock).
//
// So crew evidence can commit while another command waits for a repo that doesn't answer.
// A command that takes both takes the remote lock first.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// evidenceClone is where crew keeps its clone of p's evidence repo: beside the
// project's worktrees and outside every one, so no worker writes to it.
func evidenceClone(p *Project) string { return filepath.Join(p.WorkRoot(), p.Name, "_evidence") }

// evidenceLock takes the lock on project's evidence clone, waiting up to 2
// minutes for it. Close the file to let it go. Never hold it while git talks to
// the evidence repo. It waits through the tools, so a test can act while a
// command waits for the lock.
func (c *Crew) evidenceLock(project string) (*os.File, error) {
	lock, err := flock(c.path(".crew-evidence-"+project+".lock"), 2*time.Minute, c.tools.sleep)
	if errors.Is(err, errLocked) {
		return nil, fail("another crew command has held %s's evidence clone for 2 minutes; try again", project)
	}
	return lock, err
}

// sentRef is the clone's own ref to the last commit of its branch that the evidence repo is
// known to have had, with all before it (markSent).
const sentRef = "refs/crew/sent"

// unsentEvidence says whether clone holds commits that the evidence repo hasn't had, as far
// as crew saw when it last fetched from the repo or pushed to it. It asks the repo nothing.
// There are none when there's no clone.
func unsentEvidence(clone string) (bool, error) {
	if !isDir(filepath.Join(clone, ".git")) {
		return false, nil // git would look for a repo in the folders above
	}
	// A glob, since git takes one that matches no ref: there's none before the first fetch.
	unsent, err := git(clone, "rev-list", "-n1", "--branches", "--not", "--remotes=origin", "--glob="+sentRef+"*")
	if err != nil {
		return false, fail("crew can't tell whether %s holds evidence that its repo doesn't have: %v", clone, err)
	}
	return unsent != "", nil
}

// clonesRepo says whether clone is a clone of remote. It compares the URL as written,
// as git clone stored it: get-url would apply any insteadOf.
func clonesRepo(clone, remote string) bool { return clonedFrom(clone) == remote }

func clonedFrom(clone string) string {
	url, _ := git(clone, "config", "--get", "remote.origin.url")
	return url
}

// evidencePushTime is how long crew waits for the evidence repo when no worker waits for
// crew: for another command to stop talking to it, and then for the repo itself. A push
// that always needs longer never gets through, and one that hangs keeps every other away
// from the repo this long. The next one waits that out, so the push a tick starts once the
// repo is back gets through, whatever hung before it.
const evidencePushTime = 5 * time.Minute

// pushEvidence brings the evidence repo every unsent commit in p's clone of it, whichever
// task they're of. That's the repo the clone came from: after EVIDENCE_REPO changes it's
// the old one, until crew evidence puts a clone of the new one there. It asks the repo
// nothing when there's nothing to push. It lets another command go on talking to the repo
// for up to lockWait, and then talks to it for about as long as within. It fails with a
// wait when the repo is out of reach, busy or refuses the push.
func (c *Crew) pushEvidence(p *Project, lockWait, within time.Duration) error {
	clone := evidenceClone(p)
	if unsent, err := unsentEvidence(clone); err != nil || !unsent {
		return err
	}
	talk, err := c.talkToEvidenceRepo(p, lockWait, within)
	if err != nil {
		return err
	}
	defer talk.end()
	err = talk.fetchAndSend()
	if _, waits := onlyWaits(err); waits && !clonesRepo(clone, p.EvidenceRepo()) {
		return evidenceRepoWait(fmt.Sprintf("%v\n%s", err, pastOldRepo(clone)))
	}
	return err
}

// pastOldRepo says what a person does about a clone whose repo EVIDENCE_REPO no longer
// names, when that repo will never take the commits the clone still holds.
func pastOldRepo(clone string) string {
	return fmt.Sprintf("crew tick keeps trying to send %s what its clone holds. If that repo is gone for good, move the clone out of the way (mv %s %s-old), and publish the evidence it holds again", clonedFrom(clone), clone, clone)
}

// evidenceTalk is one command's talk with a project's evidence repo, through crew's clone
// of it. The command holds the remote lock until it ends the talk.
type evidenceTalk struct {
	*Crew
	project, clone string
	lock           *os.File
	until          time.Time // when the talk stops waiting for the repo
}

// talkToEvidenceRepo starts a talk with p's evidence repo that lasts for about as long as
// within. It fails with a wait when another command still talks to the repo after lockWait.
func (c *Crew) talkToEvidenceRepo(p *Project, lockWait, within time.Duration) (*evidenceTalk, error) {
	lock, err := flock(c.path(".crew-evidence-"+p.Name+".remote.lock"), lockWait, c.tools.sleep)
	if errors.Is(err, errLocked) {
		return nil, evidenceRepoWait(fmt.Sprintf("another crew command is still waiting for %s's evidence repo", p.Name))
	} else if err != nil {
		return nil, err
	}
	return &evidenceTalk{c, p.Name, evidenceClone(p), lock, time.Now().Add(within)}, nil
}

func (t *evidenceTalk) end() { t.lock.Close() }

// ask runs a git command that talks to the evidence repo, in the clone, for what's left of
// the talk's time at most. It gets a second even when none is left, so git still runs and
// says what's wrong. asksRemote and a clone have limits of their own, which is why a talk
// can last a little longer than it was given.
func (t *evidenceTalk) ask(args ...string) (out []byte, err error) {
	l := gitLimitOf(args)
	left := max(time.Until(t.until), time.Second)
	l.after = min(l.after, left)
	return combinedOutputWithin(exec.Command("git", append([]string{"-C", t.clone}, args...)...), l)
}

// fetch brings the clone the evidence repo's branches as they are now, and which of them is
// the default one, which may have changed since the clone. An empty repo has none, which
// commitEvidence reports. It fails with a wait when the repo is out of reach.
func (t *evidenceTalk) fetch() error {
	if err := asksRemote(t.clone, "origin"); err != nil {
		return evidenceRepoWait(err.Error())
	}
	if err := markSent(t.clone); err != nil {
		return err
	}
	if out, err := t.ask("fetch", "--quiet", "--prune", "origin"); err != nil {
		return evidenceRepoWait(whatGitSaid(string(out), err))
	}
	if out, err := t.ask("remote", "set-head", "origin", "--auto"); err == nil {
		return nil
	} else if unanswered(err) {
		return evidenceRepoWait(whatGitSaid(string(out), err))
	}
	if branches, _ := git(t.clone, "for-each-ref", "refs/remotes/origin"); branches == "" {
		return nil
	}
	if err := asksRemote(t.clone, "origin"); err != nil {
		return evidenceRepoWait(err.Error()) // it went out of reach since the fetch
	}
	return fail("couldn't find the default branch of the evidence repo %s; try again", clonedFrom(t.clone))
}

// markSent keeps a ref at the commit clone's branch is at, unless the clone has unsent
// commits. crew runs it before each fetch, since what a fetch finds gone from the repo was
// taken out of it, to remove a secret say. With the ref, that never counts as unsent, so
// crew doesn't push it back. It reads the commit first: one that crew evidence adds
// meanwhile stays unsent.
func markSent(clone string) error {
	at, _ := git(clone, "rev-parse", "-q", "--verify", "HEAD")
	if unsent, err := unsentEvidence(clone); err != nil || unsent || at == "" {
		return err
	}
	if !gitOK(clone, "update-ref", sentRef, at) {
		return fail("couldn't note in %s which commits its repo has", clone)
	}
	return nil
}

// fetchAndSend brings the evidence repo every unsent commit in the clone, starting from the
// repo's branches as they are now.
func (t *evidenceTalk) fetchAndSend() error {
	if err := t.fetch(); err != nil {
		return err
	}
	return t.send()
}

// send pushes the clone's unsent commits to the evidence repo's default branch, until none
// is left: the ones made meanwhile too. When someone else's commits got there first, it
// merges them in, and tries up to five times, like pushLedger. Call it after fetch.
func (t *evidenceTalk) send() error {
	for tries := 0; ; tries++ {
		if unsent, err := unsentEvidence(t.clone); err != nil || !unsent {
			return err
		}
		if tries == 5 {
			return evidenceRepoWait(fmt.Sprintf("the evidence repo kept moving, so crew couldn't push from %s", t.clone))
		}
		commit, err := t.mergeFetched()
		if err != nil {
			return err
		}
		out, err := t.ask("push", "--quiet", "origin", commit+":refs/heads/"+defaultBranch(t.clone))
		switch {
		case err == nil:
		case !pushRejected(string(out)):
			return evidenceRepoWait(whatGitSaid(string(out), err))
		default:
			if err := t.fetch(); err != nil {
				return err
			}
		}
	}
}

// mergeFetched merges the evidence repo's default branch, as last fetched, into the
// clone's, and returns the commit that holds both. It never rebases: links that crew
// evidence has printed name the clone's commits. Where both changed one file, which a task
// that moved between machines can do, the clone's stays. Each side's links still open its
// own, since they name commits. If someone took commits out of the repo while the clone had
// some to send, the merge brings theirs back: the unsent ones are built on them.
func (t *evidenceTalk) mergeFetched() (commit string, err error) {
	lock, err := t.evidenceLock(t.project)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	origins := "refs/remotes/origin/" + defaultBranch(t.clone)
	if holds(t.clone, "HEAD", origins) {
		return git(t.clone, "rev-parse", "HEAD")
	}
	if err := resetClone(t.clone, "HEAD"); err != nil {
		return "", err
	}
	// Unrelated histories, since someone may have started the repo's branch afresh. No
	// renames, since two tasks' screenshots can be alike, and git would take one for the
	// other, moved.
	out, err := gitCombined(t.clone, "merge", "-q", "--no-ff", "--no-edit", "--allow-unrelated-histories",
		"-s", "ort", "-X", "ours", "-X", "no-renames", origins)
	if err != nil && !commitBothSides(t.clone) {
		gitOK(t.clone, "merge", "--abort")
		return "", fail("couldn't merge the evidence repo's commits into %s: %s", t.clone, whatGitSaid(string(out), err))
	}
	return git(t.clone, "rev-parse", "HEAD")
}

// commitBothSides finishes a merge that stopped on a file one side changed and the other
// deleted, or made a folder. git leaves both sides' files in the clone, and both stay. It
// reports whether it could.
func commitBothSides(clone string) bool {
	return gitOK(clone, "rev-parse", "-q", "--verify", "MERGE_HEAD") &&
		gitOK(clone, "add", "-f", "-A") && gitOK(clone, "commit", "-q", "--no-edit")
}

// makeClone puts a new clone of remote in place of the one here, if any: a clone of a repo
// that EVIDENCE_REPO no longer names, whose branches must never reach this one. The old
// repo first gets what its clone still holds. A clone that fails, or is cut short, leaves
// nothing in the way of the next.
func (t *evidenceTalk) makeClone(remote string) error {
	unsent, err := unsentEvidence(t.clone)
	if unsent {
		err = t.fetchAndSend()
	}
	if err != nil {
		return fail("crew can't put a clone of %s at %s: the clone there may hold evidence that its own repo, %s, doesn't have yet: %v\n%s", remote, t.clone, clonedFrom(t.clone), err, pastOldRepo(t.clone))
	}
	if err := asksRemote(".", remote); err != nil {
		return fail("couldn't clone the evidence repo %s: %v", remote, err)
	}
	made, old := t.clone+".new", t.clone+".old"
	defer os.RemoveAll(made)
	if err := errors.Join(os.RemoveAll(made), os.RemoveAll(old), os.MkdirAll(filepath.Dir(t.clone), 0o755)); err != nil {
		return err
	}
	if out, err := gitCombined(".", "clone", "-q", remote, made); err != nil {
		return fail("couldn't clone the evidence repo %s: %s", remote, whatGitSaid(string(out), err))
	}
	lock, err := t.evidenceLock(t.project)
	if err != nil {
		return err
	}
	defer lock.Close()
	if unsent, err := unsentEvidence(t.clone); err != nil {
		return err
	} else if unsent {
		return fail("another crew command has just added evidence to %s, a clone of the old evidence repo; try again", t.clone)
	}
	if err := os.Rename(t.clone, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(made, t.clone); err != nil {
		return err
	}
	return os.RemoveAll(old) // last, so a stop partway never leaves half a clone in use
}

// resetClone puts the clone's branch at commit, and its files as they are there: nothing
// stays of what a command cut short left. The caller holds the clone's lock.
func resetClone(clone, commit string) error {
	if !gitOK(clone, "reset", "-q", "--hard", commit) || !gitOK(clone, "clean", "-qfdx") {
		return fail("couldn't reset %s to %s", clone, commit)
	}
	return nil
}
