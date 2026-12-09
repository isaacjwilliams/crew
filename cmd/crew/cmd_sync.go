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
	projects := c.projects(scope)
	if err := c.lock(); err != nil {
		return err
	}
	changed, skipped := false, false
	for _, name := range projects {
		p, err := c.loadProject(name)
		if err != nil {
			report(err)
			warn("%s: skipped", name)
			skipped = true
			continue
		}
		for _, t := range c.tasks(name) {
			st := t.Status()
			if st == Draft || st == Ready || st.Finished() {
				continue
			}
			// A kind that makes no PR has none to find: one under its branch's
			// name is an old one, from a branch since deleted.
			if rules, err := t.rules(); err == nil && !rules.pr {
				continue
			}
			pr := t.PR()
			if pr == "" && t.Branch() != "" {
				if pr = p.prOfBranch(t.Branch()); pr != "" {
					t.Set("pr", pr)
					changed = true
					say("%s: found PR %s", t.ID(), pr)
				}
			}
			if pr == "" {
				continue
			}
			onGitHub, err := p.readPR(pr)
			if err != nil {
				warn("%s: couldn't read %s", t.ID(), pr)
				continue
			}
			if onGitHub.record(t) {
				changed = true
			}
			if merged, err := onGitHub.noteMerge(t, "crew sync"); err != nil {
				warn("%s: merged, but crew can't record it: %v", t.ID(), err)
				skipped = true
			} else if merged {
				changed = true
				fmt.Printf("%s: merged (run 'crew cleanup %s')\n", t.ID(), t.ID())
			} else if onGitHub.State == "CLOSED" && st != Abandoned {
				say("%s: PR closed without merging (status left as '%s')", t.ID(), st)
			}
		}
		// Tasks in flight, now that the merges above are known: raise the risk of
		// those whose branch touches a sensitive path, and say which need a restack:
		// a rebase, for a stacked task, or a retarget, for any task with a PR.
		// All of these read origin's branches, so the project's clone is fetched
		// first, once, when there's a sensitive path, a stacked task or a PR on
		// another branch to check.
		idx, fetched := c.branches(name), false
		fetch := func() {
			if !fetched {
				if !gitOK(p.Repo(), "fetch", "--quiet", "origin") {
					warn("%s: git fetch failed; using the refs as last fetched", name)
				}
				fetched = true
			}
		}
		sensitive := strings.TrimSpace(p.Settings["SENSITIVE_PATHS"]) != ""
		for _, t := range c.tasks(name) {
			if !t.Status().InFlight() {
				continue
			}
			// A kind that makes no PR, a spike say, has no risk tier to raise.
			if rules, err := t.rules(); err == nil && rules.pr {
				if sensitive {
					fetch()
				}
				if raised, err := raiseRisk(t, p, false); err != nil {
					warn("%s: %v", t.ID(), err)
				} else if raised != "" {
					changed = true
					fmt.Printf("%s: %s\n", t.ID(), raised)
				}
			}
			if parent, ok := idx.parentOf(t); ok {
				fetch()
				// A restack crew is making, or was stopped in, records base_sha
				// itself once origin has it, and only while base_sha is the one
				// it started from.
				records, _ := t.Records()
				if _, restacking := openRestack(records); !restacking {
					if moved, err := noteBaseSHA(t, parent, p.Repo()); err != nil {
						warn("%s: can't record base_sha: %v", t.ID(), err)
						skipped = true
					} else if moved {
						changed = true
					}
				}
				if reason := idx.restackReason(t, p.Repo()); reason != "" {
					say("%s: needs a restack, %s (%s)", t.ID(), reason, mover(t))
				}
			}
			// The branch it should target may be new, and not fetched yet.
			if idx.prOffBase(t) {
				fetch()
			}
			if reason := idx.retargetReason(t, p.Repo()); reason != "" {
				say("%s: %s (%s)", t.ID(), reason, mover(t))
			}
		}
	}
	if changed {
		c.commit("sync")
	}
	// Each project it skipped is named already; exit 1 tells the caller the sync wasn't whole.
	if skipped {
		return exitQuietly(1)
	}
	say("sync done")
	return nil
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
