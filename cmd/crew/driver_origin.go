package main

// What the driver does about origin (plans/worker-state-machine.md, "When
// origin is out of reach"): it keeps the task's work on origin whenever it can,
// and what it can't do there waits, as nobody's failure.

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// A wait is work that needs origin or GitHub, which crew couldn't do: what git
// or gh said when it failed. It's nobody's failure: the task stays where it
// is, and the next driver tries again.
type wait struct{ said string }

func (w wait) Error() string { return w.said }

// waitOn is the wait for a git or gh command that failed, from its output.
func waitOn(out []byte, err error) wait { return wait{whatGitSaid(string(out), err)} }

// syncWithOrigin brings the task's branch and crew's clone of the evidence
// repo level with origin, as far as it can: the driver does this before its
// first step and whenever it exits. A spike's branch stays off origin. What
// it can't do it writes in drive.log, and the next driver tries again.
func (d driver) syncWithOrigin() {
	if d.task.Kind() != KindSpike {
		d.noteWait("the branch", d.branchOnOrigin())
	}
	d.noteWait("the evidence clone", d.evidenceOnOrigin())
}

// branchOnOrigin brings the task's branch here and origin's to the same
// commit, after a fetch. When origin's holds every commit the branch here has
// (pushed from elsewhere, say), crew fast-forwards the branch here to it.
// Otherwise crew pushes the branch here, with a lease on origin's branch as
// the fetch found it, so a push made since is never lost. It pushes over
// origin's commit only when the branch here once held it, as after a rebase
// here. A commit the branch here never held is someone else's push, which crew
// never pushes past: it waits until a person brings that commit into the
// branch here, or takes it off origin. Any git command that fails is a wait.
func (d driver) branchOnOrigin() error {
	wt, branch := d.task.Worktree(), d.task.Branch()
	if out, err := gitCombined(wt, "fetch", "--quiet", "--prune", "origin"); err != nil {
		return waitOn(out, err)
	}
	here, err := git(wt, "rev-parse", "--verify", "refs/heads/"+branch)
	if err != nil {
		return fmt.Errorf("crew can't find the branch %s here: %w", branch, err)
	}
	// Empty when origin has no such branch yet.
	there, _ := git(wt, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch)
	switch {
	case there == here:
		return nil
	case there != "" && gitOK(wt, "merge-base", "--is-ancestor", here, there):
		return fastForward(wt, branch, there)
	case there != "" && !gitOK(wt, "merge-base", "--is-ancestor", there, here) && !held(wt, branch, there):
		return wait{fmt.Sprintf("origin's %s is at %s, a commit the branch here never held: someone else pushed it", branch, there)}
	}
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	var said bytes.Buffer
	if err := d.forcePush(p, d.task, wt, branch, "", there, &said); err != nil {
		return waitOn(said.Bytes(), err)
	}
	return nil
}

// fastForward moves the branch checked out in the worktree wt on to commit,
// which holds every commit the branch has, and the worktree with it.
func fastForward(wt, branch, commit string) error {
	if err := onBranch(wt, branch); err != nil {
		return fmt.Errorf("crew can't fast-forward %s to origin's: %w", branch, err)
	}
	if out, err := gitCombined(wt, "merge", "--ff-only", "--quiet", commit); err != nil {
		return fmt.Errorf("crew couldn't fast-forward %s to origin's: %s", branch, whatGitSaid(string(out), err))
	}
	return nil
}

// held says whether the branch, in the worktree wt's repo, has ever held
// commit: whether any commit its reflog names reaches it.
func held(wt, branch, commit string) bool {
	heads, err := git(wt, "log", "--walk-reflogs", "--format=%H", "refs/heads/"+branch)
	if err != nil || heads == "" {
		return false
	}
	// The commits commit reaches that no head reaches: none when one reaches it.
	unreached, err := git(wt, append([]string{"rev-list", "-n1", commit, "--not"}, strings.Fields(heads)...)...)
	return err == nil && unreached == ""
}

// evidenceOnOrigin pushes crew's clone of the evidence repo when it holds
// commits origin's default branch lacks. A project with no clone has nothing
// to push. A push that's refused because origin moved waits too: bringing
// origin's commits into the clone is crew evidence's to do.
func (d driver) evidenceOnOrigin() error {
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return err
	}
	clone := evidenceClone(p)
	if !isDir(filepath.Join(clone, ".git")) {
		return nil
	}
	lock, err := d.evidenceLock(p.Name)
	if err != nil {
		return err
	}
	defer lock.Close()
	if out, err := gitCombined(clone, "fetch", "--quiet", "origin"); err != nil {
		return waitOn(out, err)
	}
	branch := defaultBranch(clone)
	if lacks, _ := git(clone, "rev-list", "-n1", "refs/remotes/origin/"+branch+"..HEAD"); lacks == "" {
		return nil
	}
	if out, err := gitCombined(clone, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return waitOn(out, err)
	}
	return nil
}

// gh runs gh in the project's clone, for a step's work that needs GitHub, and
// returns what it printed. A gh that fails is a wait, with what gh said.
func (d driver) gh(args ...string) (string, error) {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return "", err
	}
	var said bytes.Buffer
	cmd := p.gh(args...)
	cmd.Stderr = &said
	out, err := p.tools.output(cmd, ghLimitOf(args))
	if err != nil {
		return "", waitOn(said.Bytes(), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// noteWait writes in drive.log why crew couldn't bring what to origin, and says
// where it wrote it. err is nil when it could.
func (d driver) noteWait(what string, err error) {
	if err == nil {
		return
	}
	log := d.note("%s isn't on origin: %v", what, err)
	d.printf("%s: %s isn't on origin; %s says why\n", d.task.ID(), what, log)
}

// note adds a line to the task's drive.log, which is for people: crew decides
// nothing from it. It returns the log's path.
func (d driver) note(format string, a ...any) string {
	log := d.path("runs", d.task.Project(), d.task.ID(), "drive.log")
	f, err := openLog(log)
	if err == nil {
		_, err = fmt.Fprintf(f, "%s %s\n", time.Now().Format(logTime), strings.TrimRight(fmt.Sprintf(format, a...), "\n"))
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		d.warn("crew couldn't write to %s: %v", log, err)
	}
	return log
}
