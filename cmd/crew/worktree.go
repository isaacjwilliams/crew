package main

// Task worktrees are made and removed with plain `git worktree`, or with Worktrunk
// (`wt`) when the project sets WORKTREE_TOOL=worktrunk, so the repo's wt hooks run
// (per-worktree databases, services, dependency installs). crew never passes
// --yes: hooks the user hasn't approved make wt fail rather than run. Hook output
// goes to a log under logs/ instead of the caller's terminal. These are the only
// places task worktrees are made or removed: worktreeCreate makes one,
// worktreeRemove removes one, and removePartial removes one that git can't.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// unknownTool refuses a WORKTREE_TOOL these functions have no case for. A new
// tool needs a case in both, and in crew doctor's check, its value in
// config/defaults.env, and a stub in tests/stubs/.
func unknownTool(tool string) error {
	return fail("unknown WORKTREE_TOOL '%s' (use git or worktrunk)", tool)
}

// worktreeCreate makes a worktree at wt on branch: a new branch from startRef, or
// the existing branch when startRef is empty. It says on out that it's begun when
// that can take a while, and a failure's error holds what the tool said.
func (p *Project) worktreeCreate(wt, branch, startRef, logf string, out io.Writer) error {
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		return err
	}
	p.pruneWorktrees()
	switch tool := p.Settings["WORKTREE_TOOL"]; tool {
	case "git":
		args := []string{"worktree", "add", "--quiet", wt, branch}
		if startRef != "" {
			args = []string{"worktree", "add", "--quiet", "--no-track", "-b", branch, wt, startRef}
		}
		if said, err := gitCombined(p.Repo(), args...); err != nil {
			why := strings.TrimSpace(string(said))
			if errors.As(err, new(timedOut)) {
				// The hooks' output, cut off by the stop, would mislead.
				why = err.Error()
			}
			return fail("git couldn't create the worktree: %s", why)
		}
		return nil
	case "worktrunk":
		if err := p.tools.need("wt"); err != nil {
			return err
		}
		args := []string{"switch", "--no-cd", "--format", "json", "--config-set", "worktree-path=" + jsonString(wt)}
		if startRef != "" {
			args = append(args, "--create", "--base", startRef)
		}
		log, err := openLog(logf)
		if err != nil {
			return err
		}
		defer log.Close()
		fmt.Fprintf(log, "== %s wt %s %s\n", now(), strings.Join(args, " "), branch)
		fmt.Fprintf(out, "Creating %s with Worktrunk (hook output: %s)\n", wt, logf)
		cmd := exec.Command("wt", append(append([]string{"-C", p.Repo()}, args...), branch)...)
		cmd.Stderr = log
		said, err := p.tools.output(cmd, wtLimit)
		if err != nil {
			return fail("wt couldn't create the worktree (full output in %s). If its hooks need approval, run 'wt config approvals add' in %s. It ended:\n%s", logf, p.Repo(), strings.Join(lastLines(logf, 15), "\n"))
		}
		var res struct {
			Path string `json:"path"`
		}
		json.Unmarshal(said, &res)
		got, err1 := canonical(res.Path)
		want, err2 := canonical(wt)
		if res.Path == "" || err1 != nil || err2 != nil || got != want {
			path := res.Path
			if path == "" {
				path = "unknown"
			}
			return fail("wt left %s at '%s' instead of %s; does the branch already have a worktree? (wt list)", branch, path, wt)
		}
		return nil
	default:
		return unknownTool(tool)
	}
}

// worktreeRemove removes a worktree, and its changes too when force is set. It
// reports whether it did; the error is for a worktree tool it can't run at all.
// crew deletes merged branches itself, the same way for both tools.
func (p *Project) worktreeRemove(wt string, force bool, logf string) (bool, error) {
	var flags []string
	if force {
		flags = []string{"--force"}
	}
	switch tool := p.Settings["WORKTREE_TOOL"]; tool {
	case "git":
		return gitDo(p.Repo(), append(append([]string{"worktree", "remove"}, flags...), wt)...) == nil, nil
	case "worktrunk":
		if err := p.tools.need("wt"); err != nil {
			return false, err
		}
		log, err := openLog(logf)
		if err != nil {
			return false, err
		}
		defer log.Close()
		fmt.Fprintf(log, "== %s wt remove %s\n", now(), wt)
		cmd := exec.Command("wt", append(append([]string{"-C", p.Repo(), "remove", "--no-delete-branch", "--foreground"}, flags...), wt)...)
		cmd.Stdout, cmd.Stderr = log, log
		if p.tools.run(cmd, wtLimit) != nil {
			tailTo(os.Stderr, logf, 15)
			warn("full output in %s", logf)
			return false, nil
		}
		return true, nil
	default:
		return false, unknownTool(tool)
	}
}

// removePartial removes a folder at wt that git was killed while it made or
// removed, and so won't remove as a worktree. It's git's when the clone still
// lists it, or when it's empty, as git makes it. Anything else there may be
// someone's, and stays: another folder, a file or a link. When the folder is gone
// already, only git's lock on it is left to undo.
func (p *Project) removePartial(wt string) error {
	if there, err := os.Lstat(wt); err == nil {
		if !there.IsDir() {
			return nil
		}
		if !p.listsWorktree(wt) {
			os.Remove(wt) // fails unless it's empty
			return nil
		}
		if err := os.RemoveAll(wt); err != nil {
			return err
		}
	}
	// While it's locked, git neither forgets it nor makes another there. Unlocked
	// last, so that git still lists it if crew is stopped partway.
	gitOK(p.Repo(), "worktree", "unlock", wt)
	return nil
}

// listsWorktree says whether the project's clone lists a worktree at wt, a folder
// that exists, even one that git can't work in.
func (p *Project) listsWorktree(wt string) bool {
	out, _ := git(p.Repo(), "worktree", "list", "--porcelain")
	return slices.ContainsFunc(strings.Split(out, "\n"), func(l string) bool {
		path, ok := strings.CutPrefix(l, "worktree ")
		return ok && sameFile(path, wt)
	})
}

func openLog(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
}

// tailTo copies the last n lines of a file to w.
func tailTo(w *os.File, path string, n int) {
	for _, l := range lastLines(path, n) {
		fmt.Fprintln(w, l)
	}
}

// lastLines is the last n lines of a file.
func lastLines(path string, n int) []string {
	b, _ := os.ReadFile(path)
	lines := splitLines(string(b))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// How setupWorktree made a missing worktree.
type worktreeFrom string

const (
	fromLocalBranch  worktreeFrom = "local-branch"  // the task's branch here
	fromOriginBranch worktreeFrom = "origin-branch" // the task's branch on origin, pushed from another machine
	fromBase         worktreeFrom = "base"          // a new branch from its base
)

// setupWorktree makes a task's worktree ready for a worker: it creates it unless
// it exists, and copies the WORKTREE_COPY files from the main checkout. It says
// how it made a missing one, and for a new branch, the commit it starts at.
//
// An existing worktree whose path the task file doesn't record yet (dispatch
// records it only after this succeeds) is left from a dispatch that failed while
// creating it, where Worktrunk's setup hooks may not have finished, so it's
// refused. Run it without the ledger lock: Worktrunk hooks can take minutes.
func (p *Project) setupWorktree(t Task, wt, branch, base string, out io.Writer) (from worktreeFrom, startSHA string, err error) {
	repo := p.Repo()
	if isDir(wt) {
		if !gitOK(wt, "rev-parse", "--is-inside-work-tree") {
			return "", "", fail("%s exists but isn't a git worktree", wt)
		}
		if p.Settings["WORKTREE_TOOL"] == "worktrunk" && t.Worktree() == "" {
			return "", "", fail("%s is left over from a dispatch whose Worktrunk setup failed; run 'crew cleanup %s --force' and dispatch again", wt, t.ID())
		}
	} else {
		startRef := ""
		switch {
		case gitOK(repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch):
			from = fromLocalBranch
		case gitOK(repo, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch):
			from, startRef = fromOriginBranch, "origin/"+branch
		default:
			from, startRef = fromBase, "origin/"+base
			if !gitOK(repo, "rev-parse", "--verify", "--quiet", startRef) {
				startRef = base
			}
			startSHA, _ = git(repo, "rev-parse", "--verify", "--quiet", startRef+"^{commit}")
		}
		if err := p.worktreeCreate(wt, branch, startRef, p.worktreeLog(t), out); err != nil {
			return "", "", err
		}
	}
	if err := p.copyIntoWorktree(wt); err != nil {
		return "", "", err
	}
	return from, startSHA, nil
}

// copyIntoWorktree copies the WORKTREE_COPY files that the worktree wt lacks
// from the main checkout.
func (p *Project) copyIntoWorktree(wt string) error {
	repo := p.Repo()
	for _, f := range strings.Fields(p.Settings["WORKTREE_COPY"]) {
		if exists(filepath.Join(repo, f)) && !exists(filepath.Join(wt, f)) {
			os.MkdirAll(filepath.Dir(filepath.Join(wt, f)), 0o755)
			if out, err := exec.Command("cp", "-a", filepath.Join(repo, f), filepath.Join(wt, f)).CombinedOutput(); err != nil {
				return fail("couldn't copy %s into %s: %s", f, wt, strings.TrimSpace(string(out)))
			}
		}
	}
	return nil
}

// taskWorktree is where this machine keeps a task's worktree, whatever path the
// task file records.
func (p *Project) taskWorktree(t Task) string {
	return filepath.Join(p.WorkRoot(), p.Name, t.ID())
}

// worktreeHere: the task's worktree is where this machine keeps it, and the
// task records it there.
func (p *Project) worktreeHere(t Task) bool {
	wt := p.taskWorktree(t)
	return t.Worktree() == wt && isDir(wt)
}

func (p *Project) worktreeLog(t Task) string {
	return filepath.Join(p.Home, "logs", "worktree-"+p.Name+"-"+t.ID()+".log")
}

// worktreeLock takes t's worktree lock, without waiting: one crew command
// works in a task's worktree, or edits its PR, at a time. crew restack, crew
// cleanup and crew nudge work there without the ledger lock, and dispatch and
// followup hold it from making the worktree until the session they start there
// is recorded, so cleanup never removes a worktree a session is starting in,
// or stops one it didn't know of. crew hand-over holds it while it writes the
// PR body, and the driver while it makes the worktree, checks a step's base,
// merges the base or hands the task over. Close the file to let it go.
func (c *Crew) worktreeLock(p *Project, t Task) (*os.File, error) {
	held, err := flock(c.path(".crew-worktree-"+p.Name+"-"+t.ID()+".lock"), 0, time.Sleep)
	if errors.Is(err, errLocked) {
		return nil, notYet("another crew command is working in %s's worktree; this one can run once it's done", t.ID())
	}
	return held, err
}

// makeMissingWorktree makes the task's worktree when it isn't on this
// machine, the task having moved here, say (ensureWorktree). A worktree that's
// here already is left as it is, since a worker may be busy in it.
func (c *Crew) makeMissingWorktree(p *Project, t Task) error {
	if p.worktreeHere(t) {
		return nil
	}
	_, err := c.ensureWorktree(p, t)
	return err
}

// ensureWorktree makes sure a dispatched task's worktree is on this machine, at
// $WORK_ROOT/<p>/<id>. After a failover the task file names another machine's
// path, and the task's branch may be on origin only, or nowhere, if that machine
// never pushed it: then the branch starts over from its base. It records the
// path when it changes, and logs how a missing worktree came back, which it
// returns too ("" when it was here). Run it without the ledger lock.
//
// A worktree it can't make or set up is a worktreeError.
func (c *Crew) ensureWorktree(p *Project, t Task) (string, error) {
	wt := p.taskWorktree(t)
	base := t.Base()
	if base == "" {
		base = p.DefaultBranch()
	}
	if !isDir(wt) {
		// In-process the call runner says nothing of a stop (quietStops), so
		// the timeout is said here.
		switch _, err := git(p.Repo(), "fetch", "--quiet", "origin"); {
		case errors.As(err, new(timedOut)):
			c.warn("git fetch origin %v; using local refs", err)
		case err != nil:
			c.warn("git fetch origin failed; using local refs")
		}
	}
	from, startSHA, err := p.setupWorktree(t, wt, t.Branch(), base, c.out())
	if err != nil {
		return "", worktreeError{err}
	}
	msg := map[worktreeFrom]string{
		fromLocalBranch:  "recreated worktree on the local branch " + t.Branch(),
		fromOriginBranch: "recreated worktree from origin/" + t.Branch(),
	}[from]
	if from == fromBase {
		msg = "started over: " + t.Branch() + " was never pushed from " + c.previousHolder()
	}
	if t.Worktree() == wt && msg == "" {
		return "", nil
	}
	if err := c.lock(); err != nil {
		return "", err
	}
	defer c.unlock()
	t.Set("worktree", wt)
	if startSHA != "" {
		t.Set("base_sha", startSHA)
	}
	if msg != "" {
		t.Log(msg)
	}
	t.Touch()
	c.commit("worktree " + p.Name + "/" + t.ID())
	return msg, nil
}

// worktreeError is ensureWorktree's failure to make a task's worktree on this
// machine, or to set it up, so followup's caller can tell it from a refusal.
// Its message is the failure's own.
type worktreeError struct{ err error }

func (e worktreeError) Error() string { return e.err.Error() }
func (e worktreeError) Unwrap() error { return e.err }
