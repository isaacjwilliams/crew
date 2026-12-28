package main

import (
	"fmt"
	"slices"
	"strings"
)

func init() {
	addCommand("sync", cmdSync)
	addHelp(helpEntry{
		section: helpTasks,
		order:   330,
		usage:   `crew sync [--quiet] [--all|--project P]`,
		text: `Pull PR URLs/states from GitHub; mark merged tasks;
raise to high the risk of tasks whose branch
touches SENSITIVE_PATHS; report tasks that need a
restack or a retarget`,
	})
}

// crew sync [--quiet] [--all]: finds missing PR URLs, records each PR's state, its
// base and when it last changed, marks merged tasks, raises the risk of tasks that
// touch a sensitive path, and reports tasks that need a restack, in the current
// project or all of them. A project it can't sync, one with no clone here or
// whose fetch fails, holds up no other: sync goes on with the rest, then fails,
// naming each and why in its last line. crew tick fails with that line. A task
// it can't record something for fails nothing: sync warns, and the next sync
// tries again.
func cmdSync(c *Crew, args []string) error {
	if err := c.tools.need("gh"); err != nil {
		return err
	}
	quiet, all, proj := false, false, ""
	for len(args) > 0 {
		switch {
		case args[0] == "--quiet":
			quiet = true
		case args[0] == "--all":
			all = true
		case args[0] == "--project" && len(args) > 1:
			proj, args = args[1], args[1:]
		default:
			return usage("crew sync [--quiet] [--all|--project P]")
		}
		args = args[1:]
	}
	say := func(format string, a ...any) {
		if !quiet {
			fmt.Printf(format+"\n", a...)
		}
	}
	scope, err := c.scope(proj, all)
	if err != nil {
		return err
	}
	var unsynced []string // each project it couldn't sync, and why
	var reader prReader
	for _, name := range c.projects(scope) {
		p, err := c.loadProject(name)
		if err != nil {
			unsynced = append(unsynced, name+": "+err.Error())
			continue
		}
		fetched, err := c.syncProject(p, &reader, say)
		if err != nil {
			return err
		}
		if !fetched {
			unsynced = append(unsynced, name+": git fetch failed")
		}
	}
	if len(unsynced) > 0 {
		return fail("couldn't sync %s", strings.Join(unsynced, "; "))
	}
	say("sync done")
	return nil
}

// syncProject syncs one project's tasks, and reports false when it couldn't
// fetch origin's branches, so it went by them as last fetched instead. It asks
// GitHub and origin without the ledger lock, so a slow network holds up no
// other crew command, and takes the lock only to record what they said.
func (c *Crew) syncProject(p *Project, reader *prReader, say func(string, ...any)) (fetched bool, err error) {
	reads := reader.read(p, c.tasks(p.Name))
	if err := c.lock(); err != nil {
		return false, err
	}
	if notePRs(reads, say) {
		c.commit("sync " + p.Name)
	}
	c.unlock()
	// noteTasksInFlight reads origin's branches: a branch's paths, a parent's
	// tip, a PR's new base.
	inFlight := slices.ContainsFunc(c.tasks(p.Name), func(t Task) bool { return t.Status().InFlight() })
	fetched = !inFlight || fetchOrigin(p.Repo()) == nil
	if err := c.lock(); err != nil {
		return false, err
	}
	defer c.unlock()
	if c.noteTasksInFlight(p, say) {
		c.commit("sync " + p.Name)
	}
	return fetched, nil
}

// taskPR is what GitHub said of a task's PR, for crew sync to record once it
// has the ledger lock.
type taskPR struct {
	// task reads its file afresh, like every Task: under the lock it says
	// what the task is now, which may not be what it was when crew asked.
	task Task
	// asked is the task's PR as recorded when crew asked GitHub about it.
	asked gitHubPR
	url   string // the PR crew asked for
	// foundBy is the branch crew found the PR by, when the task had none.
	foundBy string
	prRead
}

// A prReader asks GitHub for tasks' PRs, for one crew sync. Once GitHub lets a read time
// out, it asks nothing more: each PR would hold sync for as long.
type prReader struct{ gaveUp bool }

// read asks GitHub for the PR of each task that has one, or may have:
// a task past ready and not finished, whose kind makes a PR. A task with no PR
// recorded has its PR looked for by its branch, unless crew's driver runs it: the
// driver opens that one's PR, and looks for it itself. A closed PR from the branch
// is an old one then, and recording it would keep the driver from opening its own.
func (r *prReader) read(p *Project, tasks []Task) []taskPR {
	var reads []taskPR
	for _, t := range tasks {
		if r.gaveUp {
			break
		}
		if !syncsPR(t) {
			continue
		}
		read := readTaskPR(p, t)
		if unanswered(read.err) {
			warn("GitHub didn't answer within %s, so crew asks it for no more PRs until the next sync", ghLimit)
			r.gaveUp = true
		}
		if read.url != "" {
			reads = append(reads, read)
		}
	}
	return reads
}

// readTaskPR asks GitHub for t's PR. Its url is empty when crew found none, and its err
// then says whether GitHub failed to answer.
func readTaskPR(p *Project, t Task) taskPR {
	r := taskPR{task: t, asked: syncedPR(t), url: t.PR()}
	if branch := t.Branch(); r.url == "" && branch != "" && !t.stepStatus().driven {
		if r.url, r.err = p.prOfBranch(branch); r.url != "" {
			r.foundBy = branch
		}
	}
	if r.url != "" {
		r.pr, r.err = p.readPR(r.url, ghLimit)
	}
	return r
}

// syncsPR: crew sync asks GitHub about the task's PR. A kind that makes no PR
// has none to find: one under its branch's name is an old one, from a branch
// since deleted.
func syncsPR(t Task) bool {
	if st := t.Status(); st.BeforeDispatch() || st.Finished() {
		return false
	}
	rules, err := t.rules()
	return err != nil || rules.pr
}

// notePRs records what GitHub said of each PR, and says whether that changed
// the ledger. The ledger may have changed while crew asked: what GitHub said
// goes only into a task that sync still asks about, and whose PR, with all
// crew recorded of it, is as it was when crew asked. Anything else, a retarget
// or a newer sync's answer say, is left as it is for the next sync. Call it
// with the lock held.
func notePRs(reads []taskPR, say func(string, ...any)) (changed bool) {
	for _, r := range reads {
		t := r.task
		if !syncsPR(t) || syncedPR(t) != r.asked {
			continue
		}
		if r.foundBy != "" {
			if t.Branch() != r.foundBy {
				continue
			}
			t.Set("pr", r.url)
			changed = true
			say("%s: found PR %s", t.ID(), r.url)
		}
		if r.err != nil {
			warn("%s: couldn't read %s", t.ID(), r.url)
			continue
		}
		if r.pr.record(t) {
			changed = true
		}
		if merged, err := r.pr.noteMerge(t, "crew sync"); err != nil {
			warn("%s: merged, but crew can't record it: %v", t.ID(), err)
		} else if merged {
			changed = true
			fmt.Printf("%s: merged (run 'crew cleanup %s')\n", t.ID(), t.ID())
		} else if st := t.Status(); r.pr.State == "CLOSED" && st != Abandoned {
			say("%s: PR closed without merging (status left as '%s')", t.ID(), st)
		}
	}
	return changed
}

// noteTasksInFlight checks the project's tasks in flight, now that the merges
// GitHub reported are known: it raises the risk of those whose branch touches
// a sensitive path, and says which need a restack: a rebase, for a stacked
// task, or a retarget, for any task with a PR. It reads origin's branches as
// last fetched, and says whether it changed the ledger. Call it with the lock
// held.
func (c *Crew) noteTasksInFlight(p *Project, say func(string, ...any)) (changed bool) {
	idx := c.branches(p.Name)
	for _, t := range c.tasks(p.Name) {
		if !t.Status().InFlight() {
			continue
		}
		// A kind that makes no PR, a spike say, has no risk tier to raise.
		if rules, err := t.rules(); err == nil && rules.pr {
			if raised, err := raiseRisk(t, p, false); err != nil {
				warn("%s: %v", t.ID(), err)
			} else if raised != "" {
				changed = true
				fmt.Printf("%s: %s\n", t.ID(), raised)
			}
		}
		if moved, err := idx.noteStart(t, p.Repo()); err != nil {
			warn("%s: can't record base_sha: %v", t.ID(), err)
		} else if moved {
			changed = true
		}
		// A driver records this itself, but a pause starts none.
		if p.Paused() && t.stepStatus().driven {
			if err := c.noteDrivenBase(p, idx, t); err != nil {
				warn("%s: can't record its base: %v", t.ID(), err)
			}
		}
		if reason := idx.restackReason(t, p.Repo()); reason != "" {
			say("%s: needs a restack, %s (%s)", t.ID(), reason, mover(t))
		}
		if reason := idx.retargetReason(t, p.Repo()); reason != "" {
			say("%s: %s (%s)", t.ID(), reason, mover(t))
		}
	}
	return changed
}

// mover says who moves a task whose branch or PR is off its base: crew restack,
// or, before its first hand-over, the task's own worker.
func mover(t Task) string {
	switch handedOver, err := t.HandedOver(); {
	case err != nil:
		return "crew can't tell who moves it: " + err.Error()
	case !handedOver:
		return movesBeforeHandOver
	}
	return fmt.Sprintf("run 'crew restack %s'", t.ID())
}
