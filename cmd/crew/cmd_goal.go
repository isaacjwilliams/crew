package main

// A goal is a batch of items the user hands the crew to work through without
// them. Its goal lead, a background session, writes a brief for each item, has
// it reviewed and marks it ready, answers its workers' questions, and parks what
// it shouldn't decide alone: a draft task with open questions for the user. crew
// tick dispatches the ready tasks and resumes the goal lead when there's input
// for it.

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func init() {
	addCommand("goal", cmdGoal)
	addHelp(helpEntry{
		section: helpGoals,
		order:   10,
		usage:   `crew goal new "<title>" [--max-in-flight N] [--project P]`,
		text: `Create a draft goal; prints its path. N is how many
of its tasks may be in flight at once (default
GOAL_MAX_IN_FLIGHT)`,
	})
	addHelp(helpEntry{
		section: helpGoals,
		order:   20,
		usage:   `crew goal start GOAL`,
		text:    `Start its goal lead, which plans every item`,
	})
	addHelp(helpEntry{
		section: helpGoals,
		order:   30,
		usage:   `crew goal note GOAL TEXT [--project P]`,
		text: `Record your words under the goal's Decisions and
pass them to its goal lead`,
	})
	addHelp(helpEntry{
		section: helpGoals,
		order:   40,
		usage:   `crew goal cap GOAL N`,
		text:    `Let N of the goal's tasks be in flight at once`,
	})
	addHelp(helpEntry{
		section: helpGoals,
		order:   50,
		usage:   `crew goal followup GOAL`,
		text: `Resume the goal lead with your unsent notes, its
workers' new questions and its spikes' reports
(run by crew tick)`,
	})
	addHelp(helpEntry{
		section: helpGoals,
		order:   60,
		usage:   `crew goal done GOAL`,
		text: `Close a goal whose tasks are all finished
(run by crew tick)`,
	})
	addHelp(helpEntry{
		section: helpGoals,
		order:   70,
		usage:   `crew goal abandon GOAL`,
		text:    `Stop the goal lead; its tasks stay as they are`,
	})
	addHelp(helpEntry{
		section: helpGoals,
		order:   80,
		usage:   `crew goal path GOAL`,
		text:    `Print the goal file's path`,
	})
}

func cmdGoal(c *Crew, args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "new":
		return c.goalNew(args)
	case "note": // its own case: it takes --project, which picks where the goal is looked up
		return c.goalNote(args)
	case "start", "cap", "followup", "done", "abandon", "path":
		if len(args) == 0 {
			return usage(map[string]string{"start": "crew goal start GOAL", "cap": "crew goal cap GOAL N",
				"followup": "crew goal followup GOAL", "done": "crew goal done GOAL", "abandon": "crew goal abandon GOAL", "path": "crew goal path GOAL"}[sub])
		}
		g, err := c.resolveGoal(args[0])
		if err != nil {
			return err
		}
		switch sub {
		case "start":
			return c.goalStart(g)
		case "cap":
			return c.goalCap(g, args[1:])
		case "followup":
			return c.goalFollowup(g)
		case "done":
			return c.goalDone(g)
		case "abandon":
			return c.goalAbandon(g)
		}
		fmt.Println(g.Path)
		return nil
	}
	return usage("crew goal new|start|note|cap|followup|done|abandon|path … (see 'crew help')")
}

// crew goal new "<title>" [--max-in-flight N] [--project P]
func (c *Crew) goalNew(args []string) error {
	const use = `crew goal new "<title>" [--max-in-flight N] [--project P]`
	var proj, maxInFlight string
	title, err := parseText(args, map[string]*string{"--project": &proj, "--max-in-flight": &maxInFlight}, use)
	if err != nil {
		return err
	}
	if title == "" {
		return usage(use)
	}
	if _, ok := parseMaxInFlight(maxInFlight); maxInFlight != "" && !ok {
		return fail("--max-in-flight must be a whole number, not '%s'", maxInFlight)
	}
	if proj, err = c.oneProject(proj); err != nil {
		return err
	}
	p, err := c.loadProject(proj)
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	n := c.nextNumber("goals", proj)
	s := strings.TrimSuffix(cut(slugify(title), 40), "-")
	if s == "" {
		s = fmt.Sprintf("goal-%d", n)
	}
	id := fmt.Sprintf("%03d-%s", n, s)
	g := Goal{Doc{Path: filepath.Join(p.Dir, "goals", id+".md")}}
	if err := c.fromTemplate("goal.md", g.Path, map[string]string{
		"ID": id, "TITLE": strings.ReplaceAll(title, `"`, "'"), "PROJECT": proj, "NOW": now(),
	}); err != nil {
		return err
	}
	if maxInFlight != "" {
		g.Set("max_in_flight", maxInFlight)
	}
	g.Log("created")
	c.commit("new goal " + proj + "/" + id)
	fmt.Println(g.Path)
	return nil
}

// goalCheckout is the goal lead's working directory: a detached checkout of
// origin/DEFAULT_BRANCH, which crew refreshes before each of its turns.
func goalCheckout(p *Project, g Goal) string {
	return filepath.Join(p.WorkRoot(), p.Name, "_goal-"+g.ID())
}

// launchGoalLead is the launcher of project p's goal leads.
func (c *Crew) launchGoalLead(p *Project) (launcher, error) {
	settings, err := c.goalLeadSettings(p)
	if err != nil {
		return launcher{}, err
	}
	flags, fingerprint := settings.flagsAndFingerprint(
		[]string{"--agent", "goal-lead", "--permission-mode", p.Settings["LEAD_PERMISSION_MODE"]}, c.agentFiles("goal-lead"))
	return launcher{p: p, flags: flags, fingerprint: fingerprint}, nil
}

// crew goal start GOAL: starts its goal lead, which plans every item.
func (c *Crew) goalStart(g Goal) error {
	for _, tool := range []string{"git", "claude"} {
		if err := c.tools.need(tool); err != nil {
			return err
		}
	}
	p, err := c.loadProject(g.Project())
	if err != nil {
		return err
	}
	if st := g.Status(); st != GoalDraft {
		return fail("goal %s is '%s'; give a running goal input with 'crew goal note'", g.ID(), st)
	}
	if g.Section("## Goal") == "" {
		return fail("goal %s has no Goal yet: write the user's own words into its ## Goal section", g.ID())
	}
	if err := refuseIfPaused(p); err != nil {
		return err
	}
	start, err := c.launchGoalLead(p)
	if err != nil {
		return err
	}
	co := goalCheckout(p, g)
	if err := p.detachedCheckout(co); err != nil {
		return err
	}
	name := cut("crew-"+p.Name+"-goal-"+g.ID(), 80)
	if err := c.lock(); err != nil {
		return err
	}
	// Again under the lock: a pause written while the checkout was made holds.
	if err := refuseIfPaused(p); err != nil {
		return err
	}
	g.Set("checkout", co)
	g.Set("lead_name", name)
	l, err := c.launchSession(start, g, co, fmt.Sprintf("You are the goal lead for goal %s in project %s.\nGoal file: %s\nYour working directory is a checkout of origin/%s; read the code there.\nRead the goal file completely, then follow your workflow for a new goal.",
		g.ID(), p.Name, g.Path, p.DefaultBranch()), false)
	if errors.As(err, new(notStarted)) {
		return fail("could not start the goal lead; %v", err)
	} else if err != nil {
		return err
	}
	l.record(g)
	g.Set("status", string(GoalRunning))
	g.Touch()
	g.Log(fmt.Sprintf("started: goal lead %s (session %s) in %s", l.job, orUnknown(l.session), co))
	c.commit("start goal " + p.Name + "/" + g.ID())
	fmt.Printf("started goal %s → goal lead %s (%s)\n", g.ID(), l.job, name)
	fmt.Printf("  watch: claude attach %s   |   claude agents\n", l.job)
	return nil
}

// crew goal note GOAL TEXT [--project P]: records the user's words under the
// goal's Decisions and passes them to the goal lead, now if it's free, or
// through crew tick once it is. A note to a done goal reopens it, for work the
// user adds later ("pick up the new cards").
func (c *Crew) goalNote(args []string) error {
	const use = "crew goal note GOAL TEXT [--project P]"
	project, args, err := takeProject(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return usage(use)
	}
	g, err := c.resolveGoalIn(args[0], project)
	if err != nil {
		return err
	}
	text := strings.Join(args[1:], " ")
	if text == "" {
		return usage(use)
	}
	st := g.Status()
	if st == GoalAbandoned {
		return fail("goal %s is abandoned", g.ID())
	}
	if err := c.lock(); err != nil {
		return err
	}
	g.AppendToSection("## Decisions", "- "+time.Now().Format("2006-01-02 15:04")+" — from the user: "+text+"\n")
	if st == GoalDraft {
		g.Touch()
		g.Log("note recorded")
		c.commit("note goal " + g.ID())
		fmt.Println("recorded under Decisions; the goal lead reads it when the goal starts")
		return nil
	}
	if st == GoalDone {
		g.Set("status", string(GoalRunning))
		g.Log("reopened by a note")
	}
	g.Set("unsent_notes", fmt.Sprint(atoiOr0(g.Get("unsent_notes"))+1))
	g.Touch()
	g.Log("note recorded")
	c.commit("note goal " + g.ID())
	c.unlock()
	if err := c.goalFollowup(g); err != nil {
		report(err)
		fmt.Println("recorded under Decisions; crew tick passes it to the goal lead once it's free")
	}
	return nil
}

// crew goal cap GOAL N: sets how many of the goal's tasks may be in flight at
// once. Raising it lets crew tick dispatch more of its ready tasks; lowering it
// stops nothing already dispatched.
func (c *Crew) goalCap(g Goal, args []string) error {
	if len(args) != 1 {
		return usage("crew goal cap GOAL N")
	}
	if _, ok := parseMaxInFlight(args[0]); !ok {
		return fail("N must be a whole number, not '%s'", args[0])
	}
	if err := c.lock(); err != nil {
		return err
	}
	g.Set("max_in_flight", args[0])
	g.Touch()
	g.Log("max_in_flight → " + args[0])
	c.commit("cap goal " + g.ID())
	fmt.Printf("goal %s: up to %s task(s) in flight\n", g.ID(), args[0])
	return nil
}

// parseMaxInFlight reads a goal's max_in_flight: a whole number, 0 or more.
func parseMaxInFlight(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0
}

// goalMaxInFlight is how many of the goal's tasks may be in flight at once: its
// max_in_flight, or the GOAL_MAX_IN_FLIGHT setting when it has none.
func goalMaxInFlight(s Settings, g Goal) (int, error) {
	v := g.Get("max_in_flight")
	if v == "" {
		return intSetting(s, "GOAL_MAX_IN_FLIGHT")
	}
	n, ok := parseMaxInFlight(v)
	if !ok {
		return 0, fail("goal %s: max_in_flight must be a whole number, not '%s' (set it with 'crew goal cap')", g.ID(), v)
	}
	return n, nil
}

// goalInFlight counts the goal's tasks in flight. Every task of a stack counts.
func (c *Crew) goalInFlight(g Goal) int {
	n := 0
	for _, t := range c.goalTasks(g) {
		if t.Status().InFlight() {
			n++
		}
	}
	return n
}

// unroutedQuestions are the IDs of a goal task's open questions its goal lead
// hasn't been sent yet, while the task is in flight: those that wait on a lead,
// its worker's and the driver's, with no routed record. One the goal lead
// handed on waits on the user, and isn't sent again.
func unroutedQuestions(t Task) ([]string, error) {
	if !t.Status().InFlight() {
		return nil, nil
	}
	open, err := t.OpenQuestions()
	var ids []string
	for _, q := range open {
		if q.WaitsOn() != "user" && !q.Routed() {
			ids = append(ids, q.ID)
		}
	}
	return ids, err
}

// unsentReport: a spike of the goal has concluded, and the goal lead hasn't been
// sent its report. It's reported while the report waits in the step WithReader,
// and done from its hand-over or once dismissed from there. report_sent records
// that it was sent.
func unsentReport(t Task) bool {
	return t.Get("report_sent") != "yes" && t.Status().Concluded()
}

// reportLine is what the goal lead is told of a spike that has concluded: its
// recorded conclusion, and the draft it informs. Neither a hand-over nor the
// driver goes on without one, so such a spike has one unless its ledger was
// edited by hand: its records since, or its report before crew migrate. Then
// it's reported without one, never with an empty one. It fails when crew can't
// read the conclusion.
func reportLine(t Task) (string, error) {
	conclusion, err := t.Conclusion()
	if err != nil {
		return "", err
	}
	line := fmt.Sprintf("%s reported: %s", t.ID(), conclusion)
	if conclusion == "" {
		line = t.ID() + " reported, with no conclusion recorded: read its report"
	}
	if d := t.Get("informs"); d != "" {
		line += "; it informs " + d
	}
	item, ok, err := t.Answers()
	if err != nil {
		return "", err
	}
	// In full, with its ID, unlike crew status: the goal lead settles the item
	// with crew learned, from the spikes' conclusions.
	if ok {
		line += fmt.Sprintf(" on item %s, %q", item.ID, item.ToLearn().Text)
	}
	return line + " (task file: " + t.Path + ")", nil
}

// crew goal followup GOAL: resumes the goal lead with what's waiting for it: the
// user's unsent notes, questions its tasks' workers have asked, its spikes'
// reports, and word that a pause cut its last turn short (interrupted). Exits 3
// if there's nothing.
func (c *Crew) goalFollowup(g Goal) error {
	for _, tool := range []string{"git", "claude"} {
		if err := c.tools.need(tool); err != nil {
			return err
		}
	}
	p, err := c.loadProject(g.Project())
	if err != nil {
		return err
	}
	if st := g.Status(); st != GoalRunning {
		return fail("goal %s is '%s', not running", g.ID(), st)
	}
	if err := refuseIfPaused(p); err != nil {
		return err
	}
	input := ""
	if g.Get("interrupted") != "" {
		input += "\n- " + carryOn
	}
	if n := atoiOr0(g.Get("unsent_notes")); n != 0 {
		input += fmt.Sprintf("\n- %d new note(s) from the user under Decisions in the goal file", n)
	}
	type asked struct {
		task Task
		ids  []string // the questions sent
	}
	var routed []asked
	var reported []Task
	for _, t := range c.goalTasks(g) {
		// Sent once crew can read them, and so record them as sent: before crew
		// migrate, they wait.
		if ids, err := unroutedQuestions(t); err != nil {
			warn("goal %s: %v; its questions are sent once crew can read them", g.ID(), err)
		} else if len(ids) > 0 {
			input += fmt.Sprintf("\n- %s: its worker has asked something (task file: %s)", t.ID(), t.Path)
			routed = append(routed, asked{t, ids})
		}
		if unsentReport(t) {
			// Sent with its conclusion or not at all: before crew migrate, it waits.
			if line, err := reportLine(t); err != nil {
				warn("goal %s: %v; its report is sent once crew can read it", g.ID(), err)
			} else {
				input += "\n- " + line
				reported = append(reported, t)
			}
		}
	}
	if input == "" {
		fmt.Printf("nothing new for goal %s\n", g.ID())
		return exitQuietly(3)
	}
	as, err := c.listAgents()
	if err != nil {
		return fail("not sending goal %s's lead anything, since crew can't tell whether it's busy: %v", g.ID(), err)
	}
	if job := g.LeadJob(); as.jobBusy(job) {
		return fail("goal lead %s is busy (%s); crew tick passes this on once it's free", job, as.jobState(job))
	}
	start, err := c.launchGoalLead(p)
	if err != nil {
		return err
	}
	co := goalCheckout(p, g)
	if err := p.detachedCheckout(co); err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	// Again under the lock: a pause written while the checkout was made holds.
	if err := refuseIfPaused(p); err != nil {
		return err
	}
	g.Set("checkout", co)
	l, err := c.relaunch(start, g, co,
		fmt.Sprintf("New input for goal %s (goal file: %s):%s\nFollow your workflow for new input.", g.ID(), g.Path, input),
		fmt.Sprintf("You are the goal lead for goal %s in project %s, which is already under way.\nGoal file: %s\nYour working directory is a checkout of origin/%s; read the code there.\nRead the goal file completely, and the files of the tasks under its Items, before acting.",
			g.ID(), p.Name, g.Path, p.DefaultBranch()))
	if err != nil {
		return err
	}
	l.record(g)
	g.Set("unsent_notes", "0")
	g.Set("interrupted", "")
	g.Touch()
	g.Log(fmt.Sprintf("followup (%s): goal lead %s", l.mode, l.job))
	for _, r := range routed {
		// Unrecorded, they're sent again next time, which loses nothing.
		if err := r.task.recordRouted(r.ids); err != nil {
			warn("%s: can't record that its questions were sent to the goal lead, so they go again: %v", r.task.ID(), err)
		}
		r.task.Log("open questions sent to the goal lead")
	}
	for _, t := range reported {
		t.Set("report_sent", "yes")
		t.Log("report sent to the goal lead")
	}
	c.commit("followup goal " + p.Name + "/" + g.ID())
	fmt.Printf("goal %s: input sent to its goal lead (%s)\n", g.ID(), l.mode)
	return nil
}

// goalFinished: the goal has tasks, and every one of them is finished: merged,
// done or abandoned.
func (c *Crew) goalFinished(g Goal) bool {
	ts := c.goalTasks(g)
	for _, t := range ts {
		if !t.Status().Finished() {
			return false
		}
	}
	return len(ts) > 0
}

// crew goal done GOAL: closes a goal whose tasks are all finished.
func (c *Crew) goalDone(g Goal) error {
	p, err := c.loadProject(g.Project())
	if err != nil {
		return err
	}
	if st := g.Status(); st != GoalRunning {
		return fail("goal %s is '%s', not running", g.ID(), st)
	}
	if !c.goalFinished(g) {
		return fail("goal %s has tasks that aren't finished yet", g.ID())
	}
	return c.retireGoal(p, g, GoalDone)
}

// crew goal abandon GOAL: stops the goal lead; its tasks stay as they are.
func (c *Crew) goalAbandon(g Goal) error {
	p, err := c.loadProject(g.Project())
	if err != nil {
		return err
	}
	if g.Status() == GoalAbandoned {
		return fail("goal %s is already abandoned", g.ID())
	}
	return c.retireGoal(p, g, GoalAbandoned)
}

// retireGoal stops and removes the goal lead, what it left running in its
// checkout, and the checkout. The goal's tasks stay as they are.
func (c *Crew) retireGoal(p *Project, g Goal, st GoalStatus) error {
	job, co := g.LeadJob(), g.Get("checkout")
	if job != "" {
		as, err := c.listAgents()
		if err != nil {
			return fail("left goal %s as it is, since crew can't tell whether goal lead %s is still running: %v", g.ID(), job, err)
		}
		if !c.removeSession(as, job) {
			return fail("goal lead %s is still running; stop it in claude agents, then try again", job)
		}
	}
	if co != "" && isDir(co) {
		stopProcessesIn(co)
		if gitDo(p.Repo(), "worktree", "remove", "--force", co) != nil {
			warn("couldn't remove %s", co)
		}
	}
	if err := c.lock(); err != nil {
		return err
	}
	g.Set("checkout", "")
	g.Set("status", string(st))
	g.Touch()
	g.Log(fmt.Sprintf("status → %s; goal lead and its checkout removed", st))
	c.commit(fmt.Sprintf("%s goal %s/%s", st, p.Name, g.ID()))
	fmt.Printf("goal %s: %s\n", g.ID(), st)
	return nil
}
