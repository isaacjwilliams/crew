package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// atABaseCheck is handedOverOnAParent's task as it enters step, with its PR
// open or with none opened yet.
func atABaseCheck(t *testing.T, step worker.BaseChecked, withPR bool) (testCrew, Task) {
	t.Helper()
	f, task, _ := handedOverOnAParent(t)
	if !withPR {
		f.fakes.gh.PRs = nil
		for _, key := range []string{"pr", "pr_base", "pr_state"} {
			if err := task.Set(key, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f, f.enter(t, task, step)
}

// eachWay runs test with the task's PR open and with none, each with origin and
// GitHub answering and with neither.
func eachWay(t *testing.T, test func(t *testing.T, withPR, answering bool)) {
	for name, way := range map[string]struct{ withPR, answering bool }{
		"with a PR":                  {true, true},
		"with a PR, origin away":     {true, false},
		"before its PR":              {false, true},
		"before its PR, origin away": {false, false},
	} {
		t.Run(name, func(t *testing.T) { test(t, way.withPR, way.answering) })
	}
}

// goAway takes origin and GitHub out of reach, once crew has fetched origin as
// it is now. comeBack puts them back.
func (f testCrew) goAway(t *testing.T) (comeBack func()) {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	wt.git("fetch", "-q", "--prune", "origin")
	cutOff(wt)
	f.fakes.gh.Down = true
	return func() {
		f.reconnect(wt)
		f.fakes.gh.Down = false
	}
}

// driveToACall drives the task until a call is about to start, which doesn't,
// or the driver stops before one. It gives back how many calls it came to.
func (f testCrew) driveToACall(t *testing.T, task Task) (calls int, err error) {
	t.Helper()
	nothingLeftRunning(t)
	a := watched(t)
	a.starting = func(agent.Spec) error {
		calls++
		return errors.New("no call starts here")
	}
	err = f.driveWith(task, a)
	return calls, err
}

// wantGoesOn drives the task, and checks that its step came to its own call.
func (f testCrew) wantGoesOn(t *testing.T, task Task) {
	t.Helper()
	calls, err := f.driveToACall(t, task)
	if step := lastStep(t, task); step != "observing" || calls != 1 {
		t.Fatalf("the driver came to %d call(s) at %s (%v), want one, at observing", calls, step, err)
	}
	if n := len(f.fakes.claude.Launches); n != 0 {
		t.Errorf("the base check started %d session(s), want none", n)
	}
}

// rebases is how many rebases the task's records say crew began. It fails the
// test when one of them has no end.
func rebases(t *testing.T, task Task) (n int) {
	t.Helper()
	records := recordsAfter(t, task, 0)
	if _, open := openRestack(records); open {
		t.Error("the task has a rebase with no end on record")
	}
	for _, r := range records {
		if r.Restack() != nil {
			n++
		}
	}
	return n
}

// wantRebased checks that the branch here holds the task's own commits, and no
// others, on onto, and that its records say so, as crew restack leaves them.
func (f testCrew) wantRebased(t *testing.T, task Task, onto, base, oldBaseSHA string) {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	if on := wt.git("symbolic-ref", "HEAD"); on != "refs/heads/"+testBranch {
		t.Errorf("the worktree is on %s, want the task's branch", on)
	}
	if st := wt.git("status", "--porcelain"); st != "" {
		t.Errorf("the worktree isn't clean:\n%s", st)
	}
	if own := wt.git("log", "--format=%s", onto+".."+testBranch); own != "sort\npage" {
		t.Errorf("the branch has\n%s\nover %s; want the task's own commits, sort and page", own, onto)
	}
	if !gitOK(wt.repo, "merge-base", "--is-ancestor", onto, testBranch) {
		t.Errorf("the branch isn't on %s", onto)
	}
	if task.Base() != base || task.Get("base_sha") != onto || task.Get("earlier_base_shas") != oldBaseSHA {
		t.Errorf("base %s, base_sha %s, earlier_base_shas %q; want %s, %s and %s", task.Base(), task.Get("base_sha"), task.Get("earlier_base_shas"), base, onto, oldBaseSHA)
	}
	if n := rebases(t, task); n != 1 {
		t.Errorf("crew began %d rebases, want one", n)
	}
}

// wantOnOrigin checks that origin's branch is the branch here, and that the
// task's PR, if it has one, targets base.
func (f testCrew) wantOnOrigin(t *testing.T, base string) {
	t.Helper()
	if here := (gitRepo{t, f.repo}).git("rev-parse", testBranch); f.originsBranch(t) != here {
		t.Errorf("origin's branch is at %s, want it at %s, as here", f.originsBranch(t), here)
	}
	for _, pr := range f.fakes.gh.PRs {
		if pr.Base != base {
			t.Errorf("the PR targets %s, want %s", pr.Base, base)
		}
	}
}

// A step whose parent moved goes on with its branch rebased here, whether or
// not origin answers. Origin gets the rebase, and the PR its base, once they
// answer, with no second rebase.
func TestBaseCheckRebasesTheBranch(t *testing.T) {
	for _, m := range parentMoves {
		t.Run(m.name, func(t *testing.T) {
			eachWay(t, func(t *testing.T, withPR, answering bool) {
				f, task := atABaseCheck(t, worker.Observing{}, withPR)
				old, pushed := task.Get("base_sha"), f.originsBranch(t)
				onto, base := m.move(t, f)
				if !answering {
					comeBack := f.goAway(t)
					f.wantGoesOn(t, task)
					f.wantRebased(t, task, onto, base, old)
					if f.originsBranch(t) != pushed {
						t.Errorf("origin's branch moved to %s while it was away", f.originsBranch(t))
					}
					comeBack()
				}
				f.wantGoesOn(t, task)
				f.wantRebased(t, task, onto, base, old)
				f.wantOnOrigin(t, base)
			})
		})
	}
}

// While origin refuses the push of a rebase, the step goes on, the records say
// where the branch is here, and the PR stays where it is: retargeted now, it
// would show commits that aren't the task's. Once origin takes the push, the
// PR moves.
func TestBaseCheckGoesOnWhileOriginRefusesTheRebase(t *testing.T) {
	for _, m := range parentMoves[:2] {
		t.Run(m.name, func(t *testing.T) {
			f, task := atABaseCheck(t, worker.Observing{}, true)
			old, pushed := task.Get("base_sha"), f.originsBranch(t)
			onto, base := m.move(t, f)
			hook := filepath.Join(f.origin, "hooks", "pre-receive")
			if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'pushes are paused'\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				f.wantGoesOn(t, task)
				f.wantRebased(t, task, onto, base, old)
				if at, target := f.originsBranch(t), f.fakes.gh.PRs[0].Base; at != pushed || target != parentBranch {
					t.Errorf("origin's branch is at %s, and the PR targets %s; want both as they were, %s and %s", at, target, pushed, parentBranch)
				}
			}
			if log := f.driveLog(t); !strings.Contains(log, "pushes are paused") {
				t.Errorf("drive.log doesn't say why the push waits:\n%s", log)
			}
			if err := os.Remove(hook); err != nil {
				t.Fatal(err)
			}
			f.wantGoesOn(t, task)
			f.wantRebased(t, task, onto, base, old)
			f.wantOnOrigin(t, base)
		})
	}
}

// A step whose branch and PR are on its base goes on as it is. A branch that
// isn't stacked is on its base even when that base has moved on.
func TestBaseCheckLeavesABranchOnItsBase(t *testing.T) {
	for name, unstacked := range map[string]bool{"on its parent": false, "on a base that moved on": true} {
		t.Run(name, func(t *testing.T) {
			eachWay(t, func(t *testing.T, withPR, answering bool) {
				f, task := atABaseCheck(t, worker.Observing{}, withPR)
				if unstacked {
					f.unstack(t, task)
					f.pushFromElsewhere(t, "main", "main.go", "package a // main moved on\n")
				}
				if !answering {
					f.goAway(t)
				}
				before, base, baseSHA := f.branchState(t), task.Base(), task.Get("base_sha")
				f.wantGoesOn(t, task)
				if after := f.branchState(t); after != before {
					t.Errorf("the base check changed the branch or worktree to\n%s\nfrom\n%s", after, before)
				}
				if n := rebases(t, task); n != 0 || task.Get("base_sha") != baseSHA {
					t.Errorf("crew began %d rebase(s), and base_sha is %s; want none, and %s", n, task.Get("base_sha"), baseSHA)
				}
				f.wantOnOrigin(t, base)
			})
		})
	}
}

// unstack puts the task's branch on main, with its own commits, and its PR.
func (f testCrew) unstack(t *testing.T, task Task) {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	wt.git("rebase", "-q", "--onto", "origin/main", task.Get("base_sha"))
	wt.git("push", "-q", "--force", "origin", "HEAD:"+testBranch)
	for key, value := range map[string]string{"base": "main", "base_sha": wt.git("rev-parse", "origin/main")} {
		if err := task.Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	for i := range f.fakes.gh.PRs {
		f.fakes.gh.PRs[i].Base = "main"
		if err := task.Set("pr_base", "main"); err != nil {
			t.Fatal(err)
		}
	}
}

// A PR on another branch than the task's base is moved there with nothing else
// changed. A step goes on when GitHub doesn't answer, and the next base check
// moves the PR.
func TestBaseCheckRetargetsThePR(t *testing.T) {
	for name, answering := range map[string]bool{"GitHub answers": true, "GitHub is away": false} {
		t.Run(name, func(t *testing.T) {
			f, task := atABaseCheck(t, worker.Observing{}, true)
			f.prTargets(t, task, "agent/old")
			before := f.branchState(t)
			if !answering {
				comeBack := f.goAway(t)
				f.wantGoesOn(t, task)
				if on := f.fakes.gh.PRs[0].Base; on != "agent/old" {
					t.Errorf("the PR targets %s while GitHub is away, want agent/old", on)
				}
				comeBack()
			}
			f.wantGoesOn(t, task)
			f.wantOnOrigin(t, parentBranch)
			if after := f.branchState(t); after != before || rebases(t, task) != 0 {
				t.Errorf("the retarget changed the branch or worktree to\n%s\nfrom\n%s", after, before)
			}
			if on := task.Get("pr_base"); on != parentBranch {
				t.Errorf("pr_base is %s, want %s", on, parentBranch)
			}
		})
	}
}

// prTargets has the task's PR target base, on GitHub and in the ledger.
func (f testCrew) prTargets(t *testing.T, task Task, base string) {
	t.Helper()
	f.fakes.gh.PRs[0].Base = base
	if err := task.Set("pr_base", base); err != nil {
		t.Fatal(err)
	}
}

// A hand-over puts the PR before the user, so it alone waits until the PR
// targets the task's base.
func TestHandingOverWaitsForItsPRsBase(t *testing.T) {
	f, task := atABaseCheck(t, worker.HandingOver{}, true)
	f.prTargets(t, task, "agent/old")
	comeBack := f.goAway(t)
	if _, err := f.driveToACall(t, task); err != nil {
		t.Fatalf("while GitHub is away, the driver says %v, want it to wait", err)
	}
	if log := f.driveLog(t); !strings.Contains(log, "handing-over waits on origin or GitHub: ") {
		t.Errorf("drive.log doesn't say the hand-over waits:\n%s", log)
	}
	comeBack()
	// Past its base check, the hand-over's own work is still to come.
	if _, err := f.driveToACall(t, task); err == nil || !strings.Contains(err.Error(), "step handing-over yet") {
		t.Errorf("once GitHub answers, the driver says %v, want it past the base check", err)
	}
	f.wantOnOrigin(t, parentBranch)
}

// The rebases crew can't make on its own: each readies the worktree and moves
// the parent, and says what the step that settles it is told.
var hardRebases = map[string]struct {
	ready func(t *testing.T, f testCrew)
	faces string
}{
	"a conflict": {conflictingParent, "crew tried this restack itself, and it stopped on conflicts in page.go."},
	"uncommitted changes": {func(t *testing.T, f testCrew) {
		gitRepo{t, f.worktree()}.write("page.go", "package a // half done\n")
		parentMoves[0].move(t, f)
	}, uncommittedChanges},
	"a worktree off its branch": {func(t *testing.T, f testCrew) {
		gitRepo{t, f.worktree()}.git("switch", "-q", "-c", "elsewhere")
		parentMoves[0].move(t, f)
	}, "Your worktree doesn't have your branch " + testBranch + " checked out"},
	"a change made in a merge": {func(t *testing.T, f testCrew) {
		f.changeInAMerge(t)
		parentMoves[0].move(t, f)
	}, "crew tried this restack itself, and the rebase changed your branch's work"},
}

// A rebase that needs judgment goes to the step that settles it, told what it
// faces, with the branch, the worktree and the PR as they were.
func TestBaseCheckSendsAHardRebaseToBeSettled(t *testing.T) {
	for name, c := range hardRebases {
		t.Run(name, func(t *testing.T) {
			eachWay(t, func(t *testing.T, withPR, answering bool) {
				f, task := atABaseCheck(t, worker.Observing{}, withPR)
				c.ready(t, f)
				if !answering {
					f.goAway(t)
				}
				before, base := f.branchState(t), task.Base()
				on := gitRepo{t, f.worktree()}.git("symbolic-ref", "HEAD")
				calls, _ := f.driveToACall(t, task)
				if at := lastStep(t, task); at != "resolving" || calls != 0 {
					t.Fatalf("the task is at %s after %d call(s), want resolving after none", at, calls)
				}
				moved, _ := newest(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() != nil })
				if s := moved.Stepped(); s.Move != "Conflicted" || !strings.Contains(s.Why, c.faces) {
					t.Errorf("the move is %s, told %q; want Conflicted, told %q", s.Move, s.Why, c.faces)
				}
				if after := f.branchState(t); after != before {
					t.Errorf("the base check changed the branch or worktree to\n%s\nfrom\n%s", after, before)
				}
				if now := (gitRepo{t, f.worktree()}).git("symbolic-ref", "HEAD"); now != on {
					t.Errorf("the worktree is on %s, want %s", now, on)
				}
				if task.Base() != base {
					t.Errorf("the task's base is %s, want %s still", task.Base(), base)
				}
				rebases(t, task) // none left open
				for _, pr := range f.fakes.gh.PRs {
					if pr.Base != base {
						t.Errorf("the PR targets %s, want %s still", pr.Base, base)
					}
				}
			})
		})
	}
}

// Once the conflict is settled, the task comes back to the step it left, whose
// base check finds the branch on its base and records it, with no rebase of
// crew's own.
func TestAStepGoesOnOnceItsConflictIsSettled(t *testing.T) {
	for name, move := range map[string]func(t *testing.T, f testCrew) (onto, base string){
		"with a parent that moved": func(t *testing.T, f testCrew) (string, string) {
			conflictingParent(t, f)
			return gitRepo{t, f.origin}.git("rev-parse", parentBranch), parentBranch
		},
		"with a parent that merged": func(t *testing.T, f testCrew) (string, string) {
			f.pushFromElsewhere(t, "main", "page.go", "package a // main pages its own way\n")
			return parentMoves[1].move(t, f)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := atABaseCheck(t, worker.Observing{}, true)
			old := task.Get("base_sha")
			onto, base := move(t, f)
			f.driveToACall(t, task)

			wt := gitRepo{t, f.worktree()}
			gitOK(wt.repo, "rebase", "--onto", onto, old) // stops on page.go
			wt.commit("page", "page.go", "package a // pages both ways\n")
			wt.git("rebase", "--continue")
			_, at, _, err := driver{Crew: f.Crew, task: task}.current()
			if err != nil {
				t.Fatal(err)
			}
			resolving, ok := at.(worker.Resolving)
			if !ok {
				t.Fatalf("the task is at %s, want resolving", at.Name())
			}
			f.enter(t, task, resolving.Resolved(worker.Resolved{}))

			f.wantGoesOn(t, task)
			f.wantRebased(t, task, onto, base, old) // its one rebase is the one that conflicted
			f.wantOnOrigin(t, base)
		})
	}
}

// A task whose base only the lead can say goes to a question for the lead, and
// its branch and PR stay where they are.
func TestBaseCheckAsksWhatTheBaseIs(t *testing.T) {
	abandon := func(t *testing.T, f testCrew, _ Task) {
		if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		ready func(t *testing.T, f testCrew, task Task)
		prs   bool // only a task with a PR can be here
		asks  string
	}{
		"an abandoned parent": {abandon, false, parentTask + ", the task this branch is stacked on, was abandoned"},
		"a base the branch doesn't start on": {func(t *testing.T, f testCrew, task Task) {
			abandon(t, f, task)
			if err := task.Set("base", "main"); err != nil {
				t.Fatal(err)
			}
		}, true, "the branch doesn't start on main"},
	} {
		t.Run(name, func(t *testing.T) {
			eachWay(t, func(t *testing.T, withPR, answering bool) {
				if c.prs && !withPR {
					t.Skip("it has no PR to be on another base")
				}
				f, task := atABaseCheck(t, worker.Observing{}, withPR)
				c.ready(t, f, task)
				if !answering {
					f.goAway(t)
				}
				before := f.branchState(t)
				if calls, err := f.driveToACall(t, task); calls != 0 || err != nil {
					t.Errorf("the driver came to %d call(s) and says %v, want neither", calls, err)
				}
				f.wantAsked(t, task, c.asks)
				if after := f.branchState(t); after != before || rebases(t, task) != 0 {
					t.Errorf("the base check changed the branch or worktree to\n%s\nfrom\n%s", after, before)
				}
				for _, pr := range f.fakes.gh.PRs {
					if pr.Base != parentBranch {
						t.Errorf("the PR targets %s, want %s still", pr.Base, parentBranch)
					}
				}
			})
		})
	}
}

// wantAsked checks that the task waits at its base check's one question, which
// says asks, on its records and in its file.
func (f testCrew) wantAsked(t *testing.T, task Task, asks string) {
	t.Helper()
	_, at, _, err := driver{Crew: f.Crew, task: task}.current()
	if err != nil {
		t.Fatal(err)
	}
	waiting, ok := at.(worker.BaseQuestion)
	if !ok || waiting.Then.Name() != "observing" {
		t.Fatalf("the task is at %s (%+v), want base-question, to go back to observing", at.Name(), at)
	}
	var asked []Record
	for _, r := range recordsAfter(t, task, 0) {
		if r.Question() != nil {
			asked = append(asked, r)
		}
	}
	if len(asked) != 1 || asked[0].ID != waiting.Question || asked[0].Question().For != "lead" || !strings.Contains(asked[0].Question().Text, asks) {
		t.Errorf("the task asked %+v, want one question for the lead, %s, that says %q", asked, waiting.Question, asks)
	}
	section := task.Section(questionsHeading)
	if strings.Count(section, "- [ ] ") != 1 || !strings.Contains(section, asks) {
		t.Errorf("the task file doesn't list the question once:\n%s", section)
	}
}

// A rebase loses no commit: one that only origin's branch has comes here
// first, and one that only the branch here has reaches origin with it.
func TestBaseCheckRebasesCommitsFromBothSides(t *testing.T) {
	for name, unsettle := range map[string]func(t *testing.T, f testCrew){
		"only origin has it": func(t *testing.T, f testCrew) { f.pushFromElsewhere(t, testBranch, "more.go", "package a // more\n") },
		"only the branch here has it": func(t *testing.T, f testCrew) {
			gitRepo{t, f.worktree()}.commit("more", "more.go", "package a // more\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := atABaseCheck(t, worker.Observing{}, true)
			unsettle(t, f)
			onto, base := parentMoves[1].move(t, f)
			f.wantGoesOn(t, task)
			if files := (gitRepo{t, f.worktree()}).git("diff", "--name-only", onto, testBranch); files != "more.go\npage.go\nsort.go" {
				t.Errorf("over %s the branch changes\n%s\nwant more.go, page.go and sort.go", onto, files)
			}
			f.wantOnOrigin(t, base)
		})
	}
}

// When someone else's commits on origin aren't in the branch here, and the
// branch here has its own, crew rebases here, and leaves origin's branch and
// the PR alone.
func TestBaseCheckNeverPushesOverSomeoneElsesCommits(t *testing.T) {
	f, task := atABaseCheck(t, worker.Observing{}, true)
	f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // theirs\n")
	gitRepo{t, f.worktree()}.commit("ours", "ours.go", "package a // ours\n")
	theirs := f.originsBranch(t)
	onto, base := parentMoves[1].move(t, f)
	f.wantGoesOn(t, task)
	if files := (gitRepo{t, f.worktree()}).git("diff", "--name-only", onto, testBranch); files != "ours.go\npage.go\nsort.go" || task.Base() != base {
		t.Errorf("on %s, over %s the branch changes\n%s\nwant ours.go, page.go and sort.go, on %s", task.Base(), onto, files, base)
	}
	if at, target := f.originsBranch(t), f.fakes.gh.PRs[0].Base; at != theirs || target != parentBranch {
		t.Errorf("origin's branch is at %s, and the PR targets %s; want both left at %s and %s", at, target, theirs, parentBranch)
	}
	if log := f.driveLog(t); !strings.Contains(log, "a commit the branch here never held") {
		t.Errorf("drive.log doesn't say why the push waits:\n%s", log)
	}
}

// A step entered again, after a round say, gets its base check again.
func TestBaseCheckRunsEachTimeAStepIsEntered(t *testing.T) {
	f, task := atABaseCheck(t, worker.Observing{}, true)
	f.wantGoesOn(t, task)
	onto, _ := parentMoves[0].move(t, f)
	f.enter(t, task, worker.Observing{})
	f.wantGoesOn(t, task)
	if on := task.Get("base_sha"); on != onto {
		t.Errorf("base_sha is %s, want %s", on, onto)
	}
	f.wantOnOrigin(t, parentBranch)
}

// A return whose work waited was made on the branch as it is: the driver makes
// its move first, and rebases for no step until the next one starts.
func TestAKeptReturnMovesBeforeAnyBaseCheck(t *testing.T) {
	f, task := atABaseCheck(t, worker.Observing{}, true)
	read := readingOf
	t.Cleanup(func() { readingOf = read })
	readingOf = func(step worker.Step) reading {
		if step.Name() != "observing" {
			return nil
		}
		return func(b json.RawMessage) (returned, error) {
			got, err := read(step)(b)
			got.work = listsPRs
			return got, err
		}
	}
	f.fakes.gh.Down = true
	if err := f.driveWith(task, watched(t, agenttest.Returns(foundNone))); err != nil {
		t.Fatalf("the driver says %v, want it to wait", err)
	}
	f.fakes.gh.Down = false
	parentMoves[0].move(t, f)
	calls, _ := f.driveToACall(t, task)
	if at := lastStep(t, task); at != "security-reviewing" || calls != 0 {
		t.Errorf("the task is at %s after %d call(s), want security-reviewing after none", at, calls)
	}
	if n := rebases(t, task); n != 0 {
		t.Errorf("crew began %d rebase(s) under the return, want none", n)
	}
}

// stopAt has the next ledger write that would put text in a file fail, as if
// crew had been stopped just before it.
func stopAt(t *testing.T, text string) {
	t.Cleanup(func() { rename = os.Rename })
	rename = func(old, new string) error {
		if b, err := os.ReadFile(old); err == nil && strings.Contains(string(b), text) {
			rename = os.Rename
			return errors.New("crew was stopped")
		}
		return os.Rename(old, new)
	}
}

// wantStopped drives the task, and checks that it stopped before any call and
// any move.
func (f testCrew) wantStopped(t *testing.T, task Task) {
	t.Helper()
	calls, err := f.driveToACall(t, task)
	if step := lastStep(t, task); err == nil || !strings.Contains(err.Error(), "crew was stopped") || calls != 0 || step != "observing" {
		t.Fatalf("the driver says %v, at %s after %d call(s); want it stopped at observing before any", err, step, calls)
	}
}

// A rebase crew was stopped in is finished by the next base check, wherever it
// was stopped, with no second rebase of a branch already moved.
func TestBaseCheckFinishesARebaseItWasStoppedIn(t *testing.T) {
	for _, m := range parentMoves {
		for name, writes := range map[string]string{
			"before it recorded the base": "\nbase_sha: ONTO\n",
			"before it recorded the end":  `"restack_ended"`,
		} {
			t.Run(m.name+", "+name, func(t *testing.T) {
				f, task := atABaseCheck(t, worker.Observing{}, true)
				old := task.Get("base_sha")
				onto, base := m.move(t, f)
				stopAt(t, strings.Replace(writes, "ONTO", onto, 1))
				f.wantStopped(t, task)
				moved := gitRepo{t, f.repo}.git("rev-parse", testBranch)
				f.wantGoesOn(t, task)
				if at := (gitRepo{t, f.repo}).git("rev-parse", testBranch); at != moved {
					t.Errorf("the branch moved again, to %s from %s", at, moved)
				}
				f.wantRebased(t, task, onto, base, old)
				f.wantOnOrigin(t, base)
			})
		}
	}
}

// Stopped in the middle of git's rebase, before the branch moved, crew left
// the worktree off the branch: the next base check puts it back, and makes the
// rebase.
func TestBaseCheckMakesARebaseItWasStoppedInTheMiddleOf(t *testing.T) {
	f, task := atABaseCheck(t, worker.Observing{}, true)
	wt := gitRepo{t, f.worktree()}
	onto, base := parentMoves[0].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[0].stop)
	f.wantGoesOn(t, task)
	if on := wt.git("symbolic-ref", "HEAD"); on != "refs/heads/"+testBranch || task.Get("base_sha") != onto {
		t.Errorf("the worktree is on %s, and base_sha is %s; want the task's branch, and %s", on, task.Get("base_sha"), onto)
	}
	if n := rebases(t, task); n != 2 {
		t.Errorf("crew began %d rebases, want the one stopped and one more", n)
	}
	f.wantOnOrigin(t, base)
}

// crew restack records no base until origin has its rebase. Stopped just after
// the push, it left the rebase on origin alone: the next base check takes it
// from there, and makes no other.
func TestBaseCheckTakesARebaseOnlyOriginHas(t *testing.T) {
	for _, m := range parentMoves[:2] {
		t.Run(m.name, func(t *testing.T) {
			f, task := atABaseCheck(t, worker.Observing{}, true)
			old := task.Get("base_sha")
			onto, base := m.move(t, f)
			f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
			pushed := f.originsBranch(t)
			f.wantGoesOn(t, task)
			f.wantRebased(t, task, onto, base, old)
			f.wantOnOrigin(t, base)
			if at := f.originsBranch(t); at != pushed {
				t.Errorf("origin's branch moved to %s, want it left at %s", at, pushed)
			}
		})
	}
}

// Stopped before the commit of a move that stops its step, the next base check
// makes the move once.
func TestBaseCheckMovesOnceAfterItWasStopped(t *testing.T) {
	for name, c := range hardRebases {
		t.Run(name, func(t *testing.T) {
			f, task := atABaseCheck(t, worker.Observing{}, true)
			c.ready(t, f)
			before := f.branchState(t)
			stopAt(t, `"Conflicted"`)
			f.wantStopped(t, task)
			f.driveToACall(t, task)
			var moves int
			for _, r := range recordsAfter(t, task, 0) {
				if s := r.Stepped(); s != nil && s.Move == "Conflicted" {
					moves++
				}
			}
			if at := lastStep(t, task); at != "resolving" || moves != 1 {
				t.Errorf("the task is at %s after %d such move(s), want resolving after one", at, moves)
			}
			if after := f.branchState(t); after != before {
				t.Errorf("the base check changed the branch or worktree to\n%s\nfrom\n%s", after, before)
			}
			rebases(t, task) // none left open
		})
	}
	t.Run("a question about the base", func(t *testing.T) {
		f, task := atABaseCheck(t, worker.Observing{}, true)
		if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
			t.Fatal(err)
		}
		stopAt(t, `"AskedBase"`)
		f.wantStopped(t, task)
		f.driveToACall(t, task)
		f.wantAsked(t, task, parentTask)
	})
}

// GitHub has the retarget before crew records it, and origin has the rebase
// before either: a base check stopped between them is finished by the next.
func TestBaseCheckFinishesARetargetItWasStoppedIn(t *testing.T) {
	f, task := atABaseCheck(t, worker.Observing{}, true)
	old := task.Get("base_sha")
	onto, base := parentMoves[1].move(t, f)
	f.fakes.gh.NoEdits = true
	f.wantGoesOn(t, task)
	if at := f.fakes.gh.PRs[0].Base; at != parentBranch || task.Get("pr_base") != parentBranch {
		t.Fatalf("the PR targets %s, want it left at %s by a GitHub that refuses", at, parentBranch)
	}
	f.fakes.gh.PRs[0].Base = base // and still refusing edits: crew needs none
	f.wantGoesOn(t, task)
	f.wantRebased(t, task, onto, base, old)
	f.wantOnOrigin(t, base)
	if on := task.Get("pr_base"); on != base {
		t.Errorf("pr_base is %s, want %s", on, base)
	}
}

// A driver runs for as long as its calls do, and origin moves meanwhile: each
// base check reads the parent, and the task's own branch, as origin has them
// when it starts, not as the driver found them.
func TestBaseCheckReadsOriginAsItIsNow(t *testing.T) {
	f, task := atABaseCheck(t, worker.Observing{}, true)
	f.pushFromElsewhere(t, testBranch, "more.go", "package a // more\n")
	onto, base := parentMoves[0].move(t, f)
	if moved, err := (driver{Crew: f.Crew, task: task}).checkBase(worker.Observing{}); moved || err != nil {
		t.Fatalf("the base check moved the task (%v), and says %v; want neither", moved, err)
	}
	if files := (gitRepo{t, f.worktree()}).git("diff", "--name-only", onto, testBranch); files != "more.go\npage.go\nsort.go" {
		t.Errorf("over %s the branch changes\n%s\nwant more.go, page.go and sort.go", onto, files)
	}
	f.wantOnOrigin(t, base)
}

// GitHub can say the parent merged while origin doesn't answer. The base here
// may not hold the merge yet, so the branch stays on the parent until it does:
// rebased now, it would lose the parent's work.
func TestBaseCheckLeavesAMergeItCantFetch(t *testing.T) {
	f, task := atABaseCheck(t, worker.Observing{}, true)
	old, wt := task.Get("base_sha"), gitRepo{t, f.worktree()}
	cutOff(wt)
	onto, base := parentMoves[1].move(t, f)
	if err := f.parent().Set("status", "pr-open"); err != nil {
		t.Fatal(err)
	}
	const parentPR = "https://github.com/o/r/pull/11"
	if err := f.parent().Set("pr", parentPR); err != nil {
		t.Fatal(err)
	}
	f.fakes.gh.PRs = append(f.fakes.gh.PRs, fakePR{URL: parentPR, Branch: parentBranch, State: "MERGED", Base: "main"})
	before := wt.git("rev-parse", testBranch)
	f.wantGoesOn(t, task)
	if at := wt.git("rev-parse", testBranch); at != before || f.parent().Status() == Merged {
		t.Errorf("the branch is at %s, and its parent %s; want it left at %s, its parent's merge unrecorded", at, f.parent().Status(), before)
	}
	f.reconnect(wt)
	f.wantGoesOn(t, task)
	f.wantRebased(t, task, onto, base, old)
	f.wantOnOrigin(t, base)
}
