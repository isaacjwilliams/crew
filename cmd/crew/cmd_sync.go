package main

import (
	"fmt"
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
// project or all of them. A project it can't load, with no clone here say, holds
// up no other: sync names it, skips it, and exits 1 once it has synced the rest.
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
	skipped := false
	for _, name := range c.projects(scope) {
		p, err := c.loadProject(name)
		if err != nil {
			report(err)
			warn("%s: skipped", name)
			skipped = true
			continue
		}
		whole, err := c.syncProject(p, say)
		if err != nil {
			return err
		}
		skipped = skipped || !whole
	}
	// Each project it skipped is named already; exit 1 tells the caller the sync wasn't whole.
	if skipped {
		return exitQuietly(1)
	}
	say("sync done")
	return nil
}

// syncProject syncs one project's tasks, and reports false when it couldn't
// record all it found. It asks GitHub and origin without the ledger lock, so a
// slow network holds up no other crew command, and takes the lock only to
// record what they said.
func (c *Crew) syncProject(p *Project, say func(string, ...any)) (whole bool, err error) {
	reads := readTaskPRs(p, c.tasks(p.Name))
	if err := c.lock(); err != nil {
		return false, err
	}
	changed, prsWhole := notePRs(reads, say)
	if changed {
		c.commit("sync")
	}
	c.unlock()
	// Whether sync needs origin's branches depends on what GitHub said, a
	// PR's base say, so it fetches once that's recorded.
	if c.readsOrigin(p) && !gitOK(p.Repo(), "fetch", "--quiet", "origin") {
		warn("%s: git fetch failed; using the refs as last fetched", p.Name)
	}
	if err := c.lock(); err != nil {
		return false, err
	}
	defer c.unlock()
	changed, inFlightWhole := c.noteTasksInFlight(p, say)
	if changed {
		c.commit("sync")
	}
	return prsWhole && inFlightWhole, nil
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

// readTaskPRs asks GitHub for the PR of each task that has one, or may have:
// a task past ready and not finished, whose kind makes a PR. A task with no PR
// recorded has its PR looked for by its branch.
func readTaskPRs(p *Project, tasks []Task) []taskPR {
	var reads []taskPR
	for _, t := range tasks {
		if !syncsPR(t) {
			continue
		}
		r := taskPR{task: t, asked: syncedPR(t), url: t.PR()}
		if branch := t.Branch(); r.url == "" && branch != "" {
			if r.url = p.prOfBranch(branch); r.url != "" {
				r.foundBy = branch
			}
		}
		if r.url == "" {
			continue
		}
		r.pr, r.err = p.readPR(r.url)
		reads = append(reads, r)
	}
	return reads
}

// syncsPR: crew sync asks GitHub about the task's PR. A kind that makes no PR
// has none to find: one under its branch's name is an old one, from a branch
// since deleted.
func syncsPR(t Task) bool {
	if st := t.Status(); st == Draft || st == Ready || st.Finished() {
		return false
	}
	rules, err := t.rules()
	return err != nil || rules.pr
}

// notePRs records what GitHub said of each PR, and says whether that changed
// the ledger and whether it recorded all it should. The ledger may have
// changed while crew asked: what GitHub said goes only into a task that sync
// still asks about, and whose PR, with all crew recorded of it, is as it was
// when crew asked. Anything else, a retarget or a newer sync's answer say, is
// left as it is for the next sync. Call it with the lock held.
func notePRs(reads []taskPR, say func(string, ...any)) (changed, whole bool) {
	whole = true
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
			whole = false
		} else if merged {
			changed = true
			fmt.Printf("%s: merged (run 'crew cleanup %s')\n", t.ID(), t.ID())
		} else if st := t.Status(); r.pr.State == "CLOSED" && st != Abandoned {
			say("%s: PR closed without merging (status left as '%s')", t.ID(), st)
		}
	}
	return changed, whole
}

// readsOrigin says whether noteTasksInFlight will read origin's branches for
// any of the project's tasks in flight, so sync fetches them first. It reads
// them for a task's risk, when the project has sensitive paths; for a stacked
// task's place on its parent; and for a PR on another branch than its task's,
// which may be new. Keep it in step with noteTasksInFlight.
func (c *Crew) readsOrigin(p *Project) bool {
	idx, sensitive := c.branches(p.Name), strings.TrimSpace(p.Settings["SENSITIVE_PATHS"]) != ""
	for _, t := range c.tasks(p.Name) {
		if !t.Status().InFlight() {
			continue
		}
		if rules, err := t.rules(); sensitive && err == nil && rules.pr {
			return true
		}
		if _, stacked := idx.parentOf(t); stacked || idx.prOffBase(t) {
			return true
		}
	}
	return false
}

// noteTasksInFlight checks the project's tasks in flight, now that the merges
// GitHub reported are known: it raises the risk of those whose branch touches
// a sensitive path, and says which need a restack: a rebase, for a stacked
// task, or a retarget, for any task with a PR. It reads origin's branches as
// last fetched, and says whether it changed the ledger and whether it recorded
// all it should. Call it with the lock held.
func (c *Crew) noteTasksInFlight(p *Project, say func(string, ...any)) (changed, whole bool) {
	whole = true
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
		if parent, ok := idx.parentOf(t); ok {
			// A restack crew is making, or was stopped in, records base_sha
			// itself once origin has it, and only while base_sha is the one
			// it started from (finishRestack).
			if !t.restacking() {
				if moved, err := noteBaseSHA(t, parent, p.Repo()); err != nil {
					warn("%s: can't record base_sha: %v", t.ID(), err)
					whole = false
				} else if moved {
					changed = true
				}
			}
			if reason := idx.restackReason(t, p.Repo()); reason != "" {
				say("%s: needs a restack, %s (%s)", t.ID(), reason, mover(t))
			}
		}
		if reason := idx.retargetReason(t, p.Repo()); reason != "" {
			say("%s: %s (%s)", t.ID(), reason, mover(t))
		}
	}
	return changed, whole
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
