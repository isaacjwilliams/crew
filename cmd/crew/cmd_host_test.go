package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// When claude agents can't list the sessions, crew host down can't stop crew's
// sessions here, which would carry on beside the next host's, so it doesn't
// hand over: the services and the lease stay as they are.
func TestHostDownRefusesWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.services.enabled = slices.Clone(crewServices)
			f.fakes.claude.Jobs = []fakeJob{{ID: "w1", Name: "crew-p-001-task", State: "working", Status: "busy", Open: true, SessionID: "w1-session"}}
			b.breaks(f.fakes)

			said := watchTerminal(t)
			err := f.hostDown(true)
			out := said()
			if want := "not handing over, since crew can't stop its sessions here: " + b.says; err == nil || err.Error() != want {
				t.Errorf("host down said %v, want %q", err, want)
			}
			if out != "" {
				t.Errorf("host down said %q before it refused, want nothing", out)
			}
			if !slices.Equal(f.fakes.services.enabled, crewServices) {
				t.Errorf("host down left the services %q on, want %q", f.fakes.services.enabled, crewServices)
			}
			f.sessionsLeftAlone(t)
			if host, err := os.ReadFile(f.path("host")); err != nil || string(host) != "here\n" {
				t.Errorf("host down left the host file %q (%v), want here", host, err)
			}
		})
	}
}

// A goal lead that another command starts while crew host down waits for the drivers is
// stopped too.
func TestHostDownStopsASessionThatStartedMeanwhile(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, worker.AddressingObserver{}, drivenTask)
	f.homeOrigin(t)
	a := watched(t, agenttest.Exits())
	f.leaveACall(t, task, a, func() { <-a.exited })
	ends := endCallGroup // testCrewIn puts it back
	endCallGroup = func(g proc.Group, grace time.Duration) ([]int, error) {
		f.fakes.change(func() {
			f.fakes.claude.Jobs = []fakeJob{{ID: "g1", Name: "crew-p-goal-001", State: "working", Status: "idle", Open: true, SessionID: "g1-session"}}
		})
		return ends(g, grace)
	}
	if err := f.hostDown(true); err != nil {
		t.Fatal(err)
	}
	if jobs := f.fakes.claude.Jobs; len(jobs) != 1 || jobs[0].Open {
		t.Errorf("the sessions are %+v, want the goal lead's stopped", jobs)
	}
}

// When claude agents stops listing the sessions while crew host down waits for the drivers,
// the lease stays: what still runs here can't be stopped.
func TestHostDownKeepsTheLeaseWhenTheSessionsCantBeListedAnyMore(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, worker.AddressingObserver{}, drivenTask)
	f.homeOrigin(t)
	a := watched(t, agenttest.Exits())
	f.leaveACall(t, task, a, func() { <-a.exited })
	broken := brokenListings[0]
	ends := endCallGroup // testCrewIn puts it back
	endCallGroup = func(g proc.Group, grace time.Duration) ([]int, error) {
		broken.breaks(f.fakes)
		return ends(g, grace)
	}
	want := "crew can't stop its sessions here: " + broken.says + "\ncrew still runs here, with its services off: run crew host down again, or crew host up to go on here"
	if err := f.hostDown(true); err == nil || err.Error() != want {
		t.Errorf("host down = %v, want %q", err, want)
	}
	if f.holder() != f.Host {
		t.Errorf("the home's host file names %q, want %q", f.holder(), f.Host)
	}
}

// A crew host down that fails once it has turned the services off says so, and what to run.
func TestHostDownSaysTheServicesAreOffWhenItFails(t *testing.T) {
	for _, c := range []struct {
		name string
		// prePush is a hook the home's pushes run first.
		prePush string
		want    string
	}{
		{"another command holds the ledger lock", ": > .git/pushing; until [ -e .git/locked ]; do /bin/sleep 0.01; done",
			"ledger is locked by another crew command\ncrew still runs here, with its services off: run crew host down again, or crew host up to go on here"},
		{"origin refuses the handover", "[ -s host ]", // the host file is empty once crew has stepped down
			"couldn't push the handover to origin\ncrew still runs here as far as origin knows, with its services off: run crew host up to go on here"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.homeOrigin(t)
			gitRepo{t, f.Home}.git("commit", "-q", "--allow-empty", "-m", "To push before the handover")
			gitHook(t, f.Home, "pre-push", c.prePush)
			go func() { // takes the ledger lock during the push, if the hook waits for that
				for !isFile(f.path(".git/pushing")) {
					if t.Context().Err() != nil {
						return
					}
					time.Sleep(time.Millisecond)
				}
				if held, err := flock(f.path(".crew.lock"), 0, nil); err == nil {
					context.AfterFunc(t.Context(), func() { held.Close() })
				}
				os.WriteFile(f.path(".git/locked"), nil, 0o644)
			}()
			if err := f.hostDown(true); err == nil || err.Error() != c.want {
				t.Errorf("host down = %v, want %q", err, c.want)
			}
		})
	}
}

// crew host down hands over only once origin has all the work here, and says what lacks.
func TestHostDownRefusesForWorkOriginNeverGot(t *testing.T) {
	const nothing = ""
	// handedOver is a task that crew moved to the user, with what origin's branch held then.
	handedOver := func(t *testing.T) (testCrew, Task) {
		f, task := withUser(t)
		d := driver{Crew: f.Crew, task: task}
		if err := d.ownMove(worker.HandingOver{}, stepMove{moveHandedOver, worker.WithUser{}}, ""); err != nil {
			t.Fatal(err)
		}
		return f, task
	}
	deleted := func(made makesTask) makesTask {
		return func(t *testing.T) (testCrew, Task) {
			f, task := made(t)
			f.deleteBranch(t)
			return f, task
		}
	}
	notFromAnUpstream := func(t *testing.T) (testCrew, Task) {
		f, task := withUser(t)
		gitRepo{t, task.Worktree()}.git("branch", "--unset-upstream")
		return f, task
	}
	// onABackup is a task whose worktree's commit only origin's branch "backup" holds.
	onABackup := func(made makesTask) makesTask {
		return func(t *testing.T) (testCrew, Task) {
			f, task := withACommit(made)(t)
			gitRepo{t, task.Worktree()}.git("push", "-q", "origin", "HEAD:refs/heads/backup")
			gitRepo{t, f.repo}.git("fetch", "-q", "origin")
			return f, task
		}
	}
	detached := func(t *testing.T) (testCrew, Task) {
		f, task := withUser(t)
		gitRepo{t, task.Worktree()}.git("checkout", "-q", "--detach")
		return f, task
	}
	// onlyItsBases is a task whose branch origin never had, and holds nothing but commits of
	// its base, origin's branch "backup".
	onlyItsBases := func(t *testing.T) (testCrew, Task) {
		f, task := onABackup(deleted(atStep(worker.Observing{})))(t)
		f.set(t, task, "base", "backup")
		return f, task
	}
	// moved gives origin's branch a new commit from elsewhere, and moves the task's worktree
	// to it with the git command given.
	moved := func(makes makesTask, branch string, move ...string) makesTask {
		return func(t *testing.T) (testCrew, Task) {
			f, task := makes(t)
			f.pushFromElsewhere(t, branch, "new.go", "package a\n")
			wt := gitRepo{t, task.Worktree()}
			wt.git("fetch", "-q", "origin")
			wt.git(append(move, "origin/"+branch)...)
			return f, task
		}
	}
	// parentMerged is a task whose base is still down as its parent's branch, though the
	// parent merged into main.
	parentMerged := func(makes makesTask) makesTask {
		return func(t *testing.T) (testCrew, Task) {
			f, task := makes(t)
			reportTask(t, f.Crew, "p", "000-parent", false, "project: p", "status: merged", "base: main", "branch: agent/parent")
			f.set(t, task, "base", "agent/parent")
			return f, task
		}
	}
	for name, c := range map[string]struct {
		task makesTask
		want string // why host down refuses for the task, or nothing
	}{
		"all pushed, with no upstream": {notFromAnUpstream, nothing},
		"a commit not pushed":          {withACommit(notFromAnUpstream), "1 commit(s) not pushed"},
		"a commit not pushed, whose worktree isn't here": {func(t *testing.T) (testCrew, Task) {
			f, task := withACommit(withUser)(t)
			f.losesItsFolder(t)
			return f, task
		}, "1 commit(s) not pushed"},
		"a commit that only another branch of origin's holds": {onABackup(withUser), "1 commit(s) not pushed"},
		"a detached commit": {withACommit(detached), "1 commit(s) in its worktree that aren't on its branch"},
		"a detached commit that only another branch of origin's holds":          {onABackup(detached), "1 commit(s) in its worktree that aren't on its branch"},
		"a detached worktree, with nothing of its own":                          {detached, nothing},
		"a detached worktree, on the base its parent merged into":               {moved(parentMerged(withUser), "main", "checkout", "-q", "--detach"), nothing},
		"a detached worktree, on a newer commit of its branch on origin":        {moved(withUser, testBranch, "checkout", "-q", "--detach"), nothing},
		"a branch never pushed":                                                 {deleted(withACommit(atStep(worker.Observing{}))), "its branch was never pushed"},
		"a branch never pushed, whose commits another branch of origin's holds": {onABackup(deleted(atStep(worker.Observing{}))), "its branch was never pushed"},
		"a branch never pushed, with nothing of its own":                        {deleted(atStep(worker.Observing{})), nothing},
		"a branch never pushed, that holds only its base's commits":             {onlyItsBases, nothing},
		"a branch never pushed, moved onto the base its parent merged into":     {moved(parentMerged(deleted(atStep(worker.Observing{}))), "main", "reset", "-q", "--hard"), nothing},
		"a spike's commit": {func(t *testing.T) (testCrew, Task) {
			f, task := withACommit(atStep(worker.Trying{}))(t)
			f.set(t, task, "kind", "spike")
			return f, task
		}, nothing},
		"a commit of a task that was abandoned": {endedAs(Abandoned, withACommit(withUser)), nothing},
		"a branch gone after its PR opened": {deleted(withUser),
			"its branch is gone from origin, and nothing on record shows that origin held it at HEAD"},
		"a branch gone after its PR opened, once origin held it on record": {deleted(handedOver), nothing},
		"a commit made since, on a branch that's gone": {withACommit(deleted(handedOver)),
			"its branch is gone from origin, and nothing on record shows that origin held it at HEAD"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := c.task(t)
			said := watchTerminal(t)
			refusal := ""
			if err := f.refuseUnpushed(false); err != nil {
				refusal = err.Error()
			}
			head := shortSHA(gitRepo{t, f.repo}.git("rev-parse", testBranch))
			wantOut, wantRefusal := "", ""
			if c.want != nothing {
				wantOut = "  " + task.ID() + ": " + strings.Replace(c.want, "HEAD", head, 1) + "\n"
				wantRefusal = "this machine has work origin doesn't; push it, or use --force to leave it behind"
			}
			if out := said(); out != wantOut || refusal != wantRefusal {
				t.Errorf("host down says %q and refuses with %q, want %q and %q", out, refusal, wantOut, wantRefusal)
			}
			if err := f.refuseUnpushed(true); err != nil {
				t.Errorf("host down --force = %v, want it to go on", err)
			}
		})
	}
}
