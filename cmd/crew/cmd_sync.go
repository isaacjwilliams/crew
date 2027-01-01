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
	run := syncRun{Crew: c}
	all, proj := false, ""
	for len(args) > 0 {
		switch {
		case args[0] == "--quiet":
			run.quiet = true
		case args[0] == "--all":
			all = true
		case args[0] == "--project" && len(args) > 1:
			proj, args = args[1], args[1:]
		default:
			return usage("crew sync [--quiet] [--all|--project P]")
		}
		args = args[1:]
	}
	scope, err := c.scope(proj, all)
	if err != nil {
		return err
	}
	return run.sync(scope)
}

// A syncRun is one run of crew sync.
type syncRun struct {
	*Crew
	// quiet: it prints only what changed on a task, a merge or a raised risk.
	quiet bool
	// gaveUp: GitHub let a read time out, so this run asks it nothing more. Each
	// PR would hold sync for as long.
	gaveUp bool
}

// say prints a line, unless the run is quiet.
func (s *syncRun) say(format string, a ...any) {
	if !s.quiet {
		s.printf(format+"\n", a...)
	}
}

// sync syncs the projects in scope, "" for every one.
func (s *syncRun) sync(scope string) error {
	var unsynced []string // each project it couldn't sync, and why
	for _, name := range s.projects(scope) {
		p, err := s.loadProject(name)
		if err != nil {
			unsynced = append(unsynced, name+": "+err.Error())
			continue
		}
		fetched, err := s.syncProject(p)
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
	s.say("sync done")
	return nil
}

// syncProject syncs one project's tasks, and reports false when it couldn't
// fetch origin's branches, so it went by them as last fetched instead. It asks
// GitHub and origin without the ledger lock, so a slow network holds up no
// other crew command, and takes the lock only to record what they said.
func (s *syncRun) syncProject(p *Project) (fetched bool, err error) {
	reads := s.readPRs(p)
	if err := s.lock(); err != nil {
		return false, err
	}
	if s.notePRs(reads) {
		s.commit("sync " + p.Name)
	}
	s.unlock()
	// noteTasksInFlight reads origin's branches: a branch's paths, a parent's
	// tip, a PR's new base.
	inFlight := slices.ContainsFunc(s.tasks(p.Name), func(t Task) bool { return t.Status().InFlight() })
	fetched = !inFlight || fetchOrigin(p.Repo()) == nil
	if err := s.lock(); err != nil {
		return false, err
	}
	defer s.unlock()
	if s.noteTasksInFlight(p) {
		s.commit("sync " + p.Name)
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

// readPRs asks GitHub for the PR of each of p's tasks that has one, or may have:
// a task past ready and not finished, whose kind makes a PR. A task with no PR
// recorded has its PR looked for by its branch, unless crew's driver runs it: the
// driver opens that one's PR, and looks for it itself. A closed PR from the branch
// is an old one then, and recording it would keep the driver from opening its own.
func (s *syncRun) readPRs(p *Project) []taskPR {
	var reads []taskPR
	for _, t := range s.tasks(p.Name) {
		if s.gaveUp {
			break
		}
		if !syncsPR(t) {
			continue
		}
		read := readTaskPR(p, t)
		if unanswered(read.err) {
			s.warn("GitHub didn't answer within %s, so crew asks it for no more PRs until the next sync", ghLimit)
			s.gaveUp = true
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
func (s *syncRun) notePRs(reads []taskPR) (changed bool) {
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
			s.say("%s: found PR %s", t.ID(), r.url)
		}
		if r.err != nil {
			s.warn("%s: couldn't read %s", t.ID(), r.url)
			continue
		}
		if r.pr.record(t) {
			changed = true
		}
		if merged, err := r.pr.noteMerge(t, "crew sync"); err != nil {
			s.warn("%s: merged, but crew can't record it: %v", t.ID(), err)
		} else if merged {
			changed = true
			s.printf("%s: merged (run 'crew cleanup %s')\n", t.ID(), t.ID())
		} else if st := t.Status(); r.pr.State == "CLOSED" && st != Abandoned {
			s.say("%s: PR closed without merging (status left as '%s')", t.ID(), st)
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
func (s *syncRun) noteTasksInFlight(p *Project) (changed bool) {
	idx := s.branches(p.Name)
	for _, t := range s.tasks(p.Name) {
		if !t.Status().InFlight() {
			continue
		}
		// A kind that makes no PR, a spike say, has no risk tier to raise.
		if rules, err := t.rules(); err == nil && rules.pr {
			if raised, err := raiseRisk(t, p, false); err != nil {
				s.warn("%s: %v", t.ID(), err)
			} else if raised != "" {
				changed = true
				s.printf("%s: %s\n", t.ID(), raised)
			}
		}
		if moved, err := idx.noteStart(t, p.Repo()); err != nil {
			s.warn("%s: can't record base_sha: %v", t.ID(), err)
		} else if moved {
			changed = true
		}
		// A driver records this itself, but a pause starts none.
		if p.Paused() && t.stepStatus().driven {
			if err := s.noteDrivenBase(p, idx, t); err != nil {
				s.warn("%s: can't record its base: %v", t.ID(), err)
			}
		}
		if reason := idx.restackReason(t, p.Repo()); reason != "" {
			s.say("%s: needs a restack, %s (%s)", t.ID(), reason, mover(t))
		}
		if reason := idx.retargetReason(t, p.Repo()); reason != "" {
			s.say("%s: %s (%s)", t.ID(), reason, mover(t))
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
