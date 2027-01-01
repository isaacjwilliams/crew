package main

// Pausing a project's work: crew pause stops it without losing any, and crew
// resume lets it go on. While a project is paused, no command starts a session
// for it, and crew tick sends its workers and goal leads nothing.
//
// A paused project has a mark in the ledger, projects/<p>/paused, so the pause is
// committed, pushed, and holds on whichever machine runs the crew. A call that a
// task's driver runs is told to wrap up, and ended when the wait runs out
// (pauseCalls). Its step stays, so its call runs again once the project is resumed.
//
// A goal lead has a background session. One that's mid-turn when the mark is written is
// told to wrap up by its pause hook (crew pause --hook), and stopped if it's still
// mid-turn when the wait runs out. Its goal's file gets an interrupted key, which crew
// goal followup delivers once the project is resumed.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// pausedByUpgrade is the by of the mark crew upgrade writes, and lifts once
// it's done. Any other pause replaces it, so the user's pause outlasts the
// upgrade.
const pausedByUpgrade = "crew upgrade"

// carryOn is what a goal lead is told when it's followed up after a pause cut its
// turn short.
const carryOn = "crew was paused while you were working. Carry on from where your Log says you stopped."

// pauseMark is the file that says the project is paused. It has only front
// matter: by (what paused it), at and host.
func (p *Project) pauseMark() Doc { return Doc{Path: filepath.Join(p.Dir, "paused")} }

// Paused: the project's work is paused, and no session may start for it.
func (p *Project) Paused() bool { return isFile(p.pauseMark().Path) }

// PausedBy is what paused the project: crew pause, crew pause --force or crew
// upgrade. It's empty when the project isn't paused.
func (p *Project) PausedBy() string { return p.pauseMark().Get("by") }

// refuseIfPaused holds back a command that would start a session for p while
// it's paused. Session-starting commands call it before their first side effect,
// and again under the ledger lock. The driver calls it under that lock, before
// it records a call.
func refuseIfPaused(p *Project) error {
	if p.Paused() {
		return notYet("%s is paused; 'crew resume --project %s' lets its work go on", p.Name, p.Name)
	}
	return nil
}

// pauseWait is refuseIfPaused for a driver, whose task waits for the resume.
func pauseWait(p *Project) error {
	if err := refuseIfPaused(p); err != nil {
		return wait{"crew resume", err.Error()}
	}
	return nil
}

func init() {
	addCommand("pause", cmdPause)
	addHelp(helpEntry{
		section: helpTasks,
		order:   350,
		usage:   `crew pause [--project P|--all] [--force]`,
		text: `Stop the project's work without losing any:
nothing new starts, and workers and goal leads
mid-turn are told to wrap up. Any still mid-turn
after WRAP_UP_SECONDS are stopped. It returns once
every call of a worker step has ended. --force
stops them all now`,
	})
	addHelp(helpEntry{
		section: helpTasks,
		order:   360,
		usage:   `crew pause --hook`,
		text: `From a PostToolUse hook: tell a session crew
started to wrap up once its project is paused
(always exits 0)`,
	})
}

// crew pause [--project P|--all] [--force] | crew pause --hook
func cmdPause(c *Crew, args []string) error {
	if len(args) == 1 && args[0] == "--hook" {
		c.pauseHook(os.Stdin)
		return nil
	}
	const use = "crew pause [--project P|--all] [--force]"
	proj, all, force := "", false, false
	for len(args) > 0 {
		switch {
		case args[0] == "--all":
			all, args = true, args[1:]
		case args[0] == "--force":
			force, args = true, args[1:]
		case args[0] == "--project" && len(args) > 1:
			proj, args = args[1], args[2:]
		default:
			return usage(use)
		}
	}
	if err := c.tools.need("claude"); err != nil {
		return err
	}
	scope, err := c.scope(proj, all)
	if err != nil {
		return err
	}
	projects, err := c.ledgerProjects(scope)
	if err != nil {
		return err
	}
	by := "crew pause"
	if force {
		by += " --force"
	}
	if err := c.pause(projects, by, force); err != nil {
		return err
	}
	fmt.Println("'crew resume " + scopeFlag(scope) + "' lets the work go on")
	return nil
}

func init() {
	addCommand("resume", cmdResume)
	addHelp(helpEntry{
		section: helpTasks,
		order:   370,
		usage:   `crew resume [--project P|--all]`,
		text: `Let a project's work go on after a pause, or a usage
limit with no lift time; the next tick follows up
what a pause interrupted`,
	})
}

// crew resume [--project P|--all]
func cmdResume(c *Crew, args []string) error {
	proj, all := "", false
	for len(args) > 0 {
		switch {
		case args[0] == "--all":
			all, args = true, args[1:]
		case args[0] == "--project" && len(args) > 1:
			proj, args = args[1], args[2:]
		default:
			return usage("crew resume [--project P|--all]")
		}
	}
	scope, err := c.scope(proj, all)
	if err != nil {
		return err
	}
	projects, err := c.ledgerProjects(scope)
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	defer c.unlock()
	var liftErr error
	var toResume []*Project
	for _, p := range projects {
		found, err := c.liftLimits(p)
		liftErr = errors.Join(liftErr, err)
		// resume would say of a project that only a usage limit held that it
		// isn't paused.
		if !found || p.Paused() {
			toResume = append(toResume, p)
		}
	}
	return errors.Join(c.resume(toResume), liftErr)
}

// scopeFlag is the flag that names scope on a command line: --project P, or
// --all for every project.
func scopeFlag(scope string) string {
	if scope == "" {
		return "--all"
	}
	return "--project " + scope
}

// ledgerProjects are the projects in scope, cloned on this machine or not: a
// pause needs only their ledger files. It fails before anything changes if one
// can't be read.
func (c *Crew) ledgerProjects(scope string) ([]*Project, error) {
	var ps []*Project
	for _, name := range c.projects(scope) {
		p, err := c.ledgerProject(name)
		if err != nil {
			return nil, err
		}
		ps = append(ps, p)
	}
	return ps, nil
}

// A goalLead is a goal's goal lead that has a background session on record. The goal's
// lead_job is what crew stops and asks claude agents about.
type goalLead struct {
	Goal
	project *Project
}

func (l goalLead) label() string { return "goal " + l.ID() }

// finished: its goal isn't running, so nothing will carry its work on. Its process
// may still be running.
func (l goalLead) finished() bool { return l.Status() != GoalRunning }

// goalLeads are the goal leads of the projects' goals, finished or not.
func (c *Crew) goalLeads(projects []*Project) []goalLead {
	var ls []goalLead
	for _, p := range projects {
		for _, g := range c.goals(p.Name) {
			if g.LeadJob() != "" {
				ls = append(ls, goalLead{g, p})
			}
		}
	}
	return ls
}

// busyGoalLeads are the projects' goal leads that are mid-turn, or holding a
// prompt open (see busy). It fails if claude agents can't say.
func (c *Crew) busyGoalLeads(projects []*Project) ([]goalLead, error) {
	as, err := c.listAgents()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(c.goalLeads(projects), func(l goalLead) bool { return !as.jobBusy(l.LeadJob()) }), nil
}

func labels(leads []goalLead) string {
	var names []string
	for _, l := range leads {
		names = append(names, l.label())
	}
	return strings.Join(names, ", ")
}

// pause marks the projects paused, by by (markPaused). Then it ends the calls their
// tasks' drivers run (pauseCalls), and stops their goal leads (pauseGoalLeads), both
// at once. Each has up to WRAP_UP_SECONDS to end its turn first, or no time with
// force. It fails if a call or a goal lead didn't stop.
func (c *Crew) pause(projects []*Project, by string, force bool) error {
	secs, err := intSetting(c.Settings, "WRAP_UP_SECONDS")
	if err != nil {
		return err
	}
	busy, err := c.markPaused(projects, by)
	if err != nil {
		return err
	}
	wait := time.Duration(secs) * time.Second
	if force {
		wait = 0
	}
	calls, beside := make(chan error), c.withOwnLock()
	go func() { calls <- beside.pauseCalls(projects, wait) }()
	leads := c.pauseGoalLeads(projects, busy, by, wait, force)
	return errors.Join(<-calls, leads)
}

// pauseGoalLeads gives the busy goal leads up to wait to end their turn, and stops the
// ones that haven't. With force, it stops every open goal lead of the projects at
// once instead, busy or idle, and ends what closed ones left running in the
// background. It holds the ledger lock only while it writes, never while it waits,
// so a goal lead can log where it stopped.
func (c *Crew) pauseGoalLeads(projects []*Project, busy []goalLead, by string, wait time.Duration, force bool) error {
	if force {
		as, err := c.listAgents()
		if err != nil {
			return err
		}
		var open, closed []goalLead
		for _, l := range c.goalLeads(projects) {
			if as.jobOpen(l.LeadJob()) {
				open = append(open, l)
			} else {
				closed = append(closed, l)
			}
		}
		if err := c.stopGoalLeads(open, "stopped by "+by); err != nil {
			return err
		}
		return c.endBackgroundWork(closed)
	}
	if len(busy) == 0 {
		return nil
	}
	fmt.Printf("waiting up to %s for %d session(s) to wrap up: %s\n", plainDuration(wait), len(busy), labels(busy))
	left := c.waitForTurnsToEnd(busy, wait)
	return c.stopGoalLeads(left, "stopped by "+by+" before it ended its turn")
}

// markPaused writes the projects' marks and commits them, and returns the
// goal leads mid-turn. It sets interrupted on their goals, unless they're finished,
// before any wait, so a pause cut short still leaves the record. It changes nothing
// if claude agents can't say which goal leads are mid-turn.
func (c *Crew) markPaused(projects []*Project, by string) ([]goalLead, error) {
	if err := c.lock(); err != nil {
		return nil, err
	}
	defer c.unlock()
	// Under the lock, so no goal followup starts a turn between this and the mark.
	busy, err := c.busyGoalLeads(projects)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, p := range projects {
		names = append(names, p.Name)
		// crew upgrade's pause gives way to any other: the upgrade lifts only a
		// mark it wrote, so it won't lift the user's.
		if p.Paused() && p.PausedBy() != pausedByUpgrade {
			fmt.Printf("%s was already paused\n", p.Name)
			continue
		}
		mark := fmt.Sprintf("---\nby: %s\nat: %s\nhost: %s\n---\n", by, now(), c.Host)
		if err := os.WriteFile(p.pauseMark().Path, []byte(mark), 0o644); err != nil {
			return nil, err
		}
		fmt.Printf("paused %s\n", p.Name)
	}
	for _, l := range busy {
		if !l.finished() {
			l.Set("interrupted", now())
			l.Touch()
		}
	}
	c.commit("pause " + strings.Join(names, " "))
	return busy, nil
}

// waitForTurnsToEnd waits up to wait for the goal leads to end their turn, saying
// so as each one does, and returns those still mid-turn. It stops waiting for one
// whose project is resumed meanwhile. A poll claude agents fails counts for
// nothing: those goal leads are still mid-turn as far as it knows.
func (c *Crew) waitForTurnsToEnd(busy []goalLead, wait time.Duration) []goalLead {
	deadline := time.Now().Add(wait)
	for len(busy) > 0 && time.Now().Before(deadline) {
		time.Sleep(min(5*time.Second, time.Until(deadline)))
		as, err := c.listAgents()
		if err != nil {
			continue
		}
		busy = slices.DeleteFunc(busy, func(l goalLead) bool {
			switch {
			case !l.project.Paused():
				fmt.Printf("%s was resumed; %s goes on\n", l.project.Name, l.label())
			case !as.jobBusy(l.LeadJob()):
				fmt.Printf("%s ended its turn\n", l.label())
			default:
				return false
			}
			return true
		})
	}
	return busy
}

// stopGoalLeads stops the goal leads whose project is still paused, and logs why
// on each goal, with interrupted set unless it's finished. It holds the ledger lock
// throughout, so no resume or goal followup comes between the check and the stop.
// Their conversations and checkouts are kept, but what they left running in the
// background there (a dev server, say) is ended, as crew cleanup does: a stopped
// session's background shells would otherwise run on. It fails if any of them
// didn't stop.
func (c *Crew) stopGoalLeads(leads []goalLead, why string) error {
	if err := c.lock(); err != nil {
		return err
	}
	defer c.unlock()
	leads = slices.DeleteFunc(leads, func(l goalLead) bool { return !l.project.Paused() })
	if len(leads) == 0 {
		return nil
	}
	var jobs []string
	for _, l := range leads {
		jobs = append(jobs, l.LeadJob())
	}
	open := c.stopJobs(jobs)
	var stopped, failed []goalLead
	var checkouts []string
	for _, l := range leads {
		if slices.Contains(open, l.LeadJob()) {
			failed = append(failed, l)
			continue
		}
		stopped = append(stopped, l)
		checkouts = append(checkouts, l.Get("checkout"))
		// An idle one too: it may have been waiting on background work, which the
		// stop ends.
		if !l.finished() && l.Get("interrupted") == "" {
			l.Set("interrupted", now())
		}
		l.Log(why)
		l.Touch()
	}
	stopProcessesIn(checkouts...)
	if len(stopped) > 0 {
		c.commit("pause: stopped " + labels(stopped))
		fmt.Printf("stopped %d session(s): %s\n", len(stopped), labels(stopped))
	}
	if len(failed) > 0 {
		return fail("%d session(s) didn't stop: %s; stop them in claude agents", len(failed), labels(failed))
	}
	return nil
}

// endBackgroundWork ends what the goal leads, already closed, left running in the
// background in their checkouts, if their project is still paused: a session's
// background shells outlive its process.
func (c *Crew) endBackgroundWork(closed []goalLead) error {
	if err := c.lock(); err != nil {
		return err
	}
	defer c.unlock()
	var checkouts []string
	for _, l := range closed {
		if l.project.Paused() {
			checkouts = append(checkouts, l.Get("checkout"))
		}
	}
	stopProcessesIn(checkouts...)
	return nil
}

// plainDuration is d, in whole seconds, as a person says it: "3 minutes", or
// "45 seconds" when it isn't whole minutes.
func plainDuration(d time.Duration) string {
	secs := int(d.Seconds())
	n, unit := secs, "second"
	if secs >= 60 && secs%60 == 0 {
		n, unit = secs/60, "minute"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// resume removes the projects' pause marks. It starts no session: crew tick
// follows up the work a pause interrupted. It lifts no usage limit, since crew
// upgrade calls it too, and only the user's own crew resume may (cmdResume). The
// caller holds the ledger lock.
func (c *Crew) resume(projects []*Project) error {
	var resumed []string
	for _, p := range projects {
		if !p.Paused() {
			fmt.Printf("%s isn't paused\n", p.Name)
			continue
		}
		if err := os.Remove(p.pauseMark().Path); err != nil {
			return err
		}
		resumed = append(resumed, p.Name)
		fmt.Printf("resumed %s\n", p.Name)
	}
	if len(resumed) == 0 {
		return nil
	}
	c.commit("resume " + strings.Join(resumed, " "))
	fmt.Println("the next crew tick follows up the work the pause interrupted")
	return nil
}

// crew pause --hook, the PostToolUse hook of every goal lead (added by
// addPauseHook, and in no settings file): once the session's project is
// paused, Claude Code hands the session the text it prints, telling it to wrap
// up, and the hook marks its goal interrupted (markInterrupted). Until
// then it reads only the environment and the mark, as it runs after every tool
// call.
func (c *Crew) pauseHook(in io.Reader) {
	name := os.Getenv("CREW_PROJECT")
	if name == "" || name == allProjects {
		return
	}
	p, err := c.ledgerProject(name)
	if err != nil || !p.Paused() {
		return
	}
	var input struct {
		SessionID string `json:"session_id"`
	}
	json.NewDecoder(in).Decode(&input)
	c.markInterrupted(p, input.SessionID)
	type output struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	}
	b, _ := json.Marshal(map[string]output{"hookSpecificOutput": {"PostToolUse", fmt.Sprintf(
		"crew is pausing project %s. Stop at the next safe point. Write in the goal file's Log where you are and what comes next, "+
			"so a fresh session can pick up from there. Start nothing new, and end your turn now.", name)}})
	fmt.Println(string(b))
}

// markInterrupted sets interrupted on the goal of the goal lead the pause hook
// tells to stop, once, unless it's finished. session is the goal lead's. The pause
// marks the goal leads mid-turn when it starts, but one that was idle then can start
// a turn later, when background work it waited on reports back.
func (c *Crew) markInterrupted(p *Project, session string) {
	if session == "" {
		return
	}
	for _, l := range c.goalLeads([]*Project{p}) {
		if l.Get("lead_session") != session || l.finished() || l.Get("interrupted") != "" {
			continue
		}
		if c.lock() != nil {
			return
		}
		defer c.unlock()
		l.Set("interrupted", now())
		l.Touch()
		c.commit("pause: " + l.label() + " interrupted")
		return
	}
}
