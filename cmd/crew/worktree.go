package main

// Task worktrees are made and removed with plain `git worktree`, or with Worktrunk
// (`wt`) when the project sets WORKTREE_TOOL=worktrunk, so the repo's wt hooks run
// (per-worktree databases, services, dependency installs). crew never passes
// --yes: hooks the user hasn't approved make wt fail rather than run. Hook output
// goes to a log under logs/ instead of the caller's terminal. These are the only
// places task worktrees are made or removed.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
			return fail("git couldn't create the worktree: %s", whyRefused(whatGitSaid(string(said), err), err))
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
			return fail("wt couldn't create the worktree (full output in %s). If its hooks need approval, run 'wt config approvals add' in %s. It ended:\n%s", logf, p.Repo(), whyRefused(strings.Join(lastLines(logf, 15), "\n"), err))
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

// whyRefused is why a worktree tool failed with err: said, its own words, unless crew
// stopped it at its limit. What a hook said before that would mislead.
func whyRefused(said string, err error) string {
	if errors.As(err, new(timedOut)) {
		return err.Error()
	}
	return said
}

// worktreeRemove removes a worktree, and its changes too when force is set. It gives
// back why the worktree tool wouldn't, or "" when it did; the error is for a tool it
// can't run at all. crew deletes merged branches itself, the same way for both tools.
func (p *Project) worktreeRemove(wt string, force bool, logf string) (why string, err error) {
	var flags []string
	if force {
		flags = []string{"--force"}
	}
	switch tool := p.Settings["WORKTREE_TOOL"]; tool {
	case "git":
		said, err := gitCombined(p.Repo(), append(append([]string{"worktree", "remove"}, flags...), wt)...)
		if err != nil {
			return whyRefused(whatGitSaid(string(said), err), err), nil
		}
		return "", nil
	case "worktrunk":
		if err := p.tools.need("wt"); err != nil {
			return "", err
		}
		log, err := openLog(logf)
		if err != nil {
			return "", err
		}
		defer log.Close()
		fmt.Fprintf(log, "== %s wt remove %s\n", now(), wt)
		cmd := exec.Command("wt", append(append([]string{"-C", p.Repo(), "remove", "--no-delete-branch", "--foreground"}, flags...), wt)...)
		cmd.Stdout, cmd.Stderr = log, log
		if err := p.tools.run(cmd, wtLimit); err != nil {
			why := whyRefused(strings.Join(lastLines(logf, 15), "\n"), err)
			return fmt.Sprintf("%s\n(full output in %s)", why, logf), nil
		}
		return "", nil
	default:
		return "", unknownTool(tool)
	}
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
// records it only after this succeeds) is left from a dispatch that failed or was
// stopped while creating it. Its checkout or Worktrunk's setup hooks may not have
// finished, so it's refused. Run it without the ledger lock: Worktrunk hooks can take minutes.
func (p *Project) setupWorktree(t Task, wt, branch, base string, out io.Writer) (from worktreeFrom, startSHA string, err error) {
	repo := p.Repo()
	if isDir(wt) {
		if !gitOK(wt, "rev-parse", "--is-inside-work-tree") {
			return "", "", fail("%s exists but isn't a git worktree", wt)
		}
		if t.Worktree() == "" {
			unfinished := "that didn't finish"
			if p.Settings["WORKTREE_TOOL"] == "worktrunk" {
				unfinished = "whose Worktrunk setup failed"
			}
			return "", "", fail("%s is left over from a dispatch %s; run 'crew cleanup %s --force' and dispatch again", wt, unfinished, t.ID())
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
// works in a task's worktree, or edits its PR, at a time. crew restack and crew
// cleanup work there without the ledger lock. Dispatch holds it from making the
// worktree until the task's first step is on record, and followup until the session
// it starts there is, so cleanup never removes a worktree that work is starting in,
// or stops a session it didn't know of. crew hand-over holds it while it writes the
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
