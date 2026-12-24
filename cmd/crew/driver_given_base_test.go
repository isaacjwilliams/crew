package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// giveBase gives the task another base, as a lead does.
func (f testCrew) giveBase(t *testing.T, task Task, base string) {
	t.Helper()
	err := cmdSet(f.Crew, []string{task.ID(), "base", base})
	f.unlock()
	if err != nil {
		t.Fatalf("crew set %s base %s: %v", task.ID(), base, err)
	}
}

// tipOf is the commit origin's branch is at.
func (f testCrew) tipOf(t *testing.T, branch string) string {
	t.Helper()
	return gitRepo{t, f.origin}.git("rev-parse", branch)
}

// otherGetsCommits adds a commit to otherBranch, the branch of otherTask's task.
func otherGetsCommits(t *testing.T, f testCrew) {
	f.pushFromElsewhere(t, otherBranch, "other2.go", "package a // more of the other's\n")
}

// moveBranch rebases the task's own commits onto commit, here and on origin, as
// a worker does.
func (f testCrew) moveBranch(t *testing.T, task Task, commit string) {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	wt.git("fetch", "-q", "origin")
	wt.git("rebase", "-q", "--onto", commit, task.Get("base_sha"))
	wt.git("push", "-q", "--force", "origin", testBranch)
}

// A base someone gave the task needs no call when the branch holds none of its
// old parent's work that the base lacks: crew follows the base as it follows any
// parent.
func TestAGivenBaseIsFollowedAlone(t *testing.T) {
	onOther := func(move func(t *testing.T, f testCrew, task Task)) func(t *testing.T, f testCrew, task Task) string {
		return func(t *testing.T, f testCrew, task Task) string {
			f.otherTask(t, otherBranch)
			move(t, f, task)
			otherGetsCommits(t, f)
			return otherBranch
		}
	}
	holdsTheParent := func(t *testing.T, f testCrew) Task {
		gitRepo{t, f.origin}.git("branch", otherBranch, parentBranch)
		return reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: pr-open", "base: main", "branch: "+otherBranch)
	}
	for name, given := range map[string]func(t *testing.T, f testCrew, task Task) (base string){
		"when it was set back since": func(t *testing.T, f testCrew, task Task) string {
			f.otherTask(t, otherBranch)
			f.giveBase(t, task, otherBranch)
			f.giveBase(t, task, parentBranch)
			parentGetsCommits(t, f)
			return parentBranch
		},
		"when the branch had moved there already": onOther(func(t *testing.T, f testCrew, task Task) {
			f.moveBranch(t, task, f.tipOf(t, otherBranch))
			f.giveBase(t, task, otherBranch)
		}),
		"when the branch was moved there since": onOther(func(t *testing.T, f testCrew, task Task) {
			f.giveBase(t, task, otherBranch)
			f.moveBranch(t, task, f.tipOf(t, otherBranch))
		}),
		"when it was given before the branch was made": onOther(func(t *testing.T, f testCrew, task Task) {
			cut := task.Get("base_sha")
			f.set(t, task, "base_sha", "")
			f.giveBase(t, task, otherBranch)
			f.set(t, task, "base_sha", cut)
			f.moveBranch(t, task, f.tipOf(t, otherBranch))
			f.set(t, task, "base_sha", f.tipOf(t, otherBranch), "earlier_base_shas", cut) // the evidence ran there
		}),
		"when the branch starts there": func(t *testing.T, f testCrew, task Task) string {
			holdsTheParent(t, f)
			f.giveBase(t, task, otherBranch)
			otherGetsCommits(t, f)
			return otherBranch
		},
		"when the branch started there before that parent was squash-merged": func(t *testing.T, f testCrew, task Task) string {
			other := holdsTheParent(t, f)
			f.giveBase(t, task, otherBranch)
			f.followed(t, task, worker.WithUser{}, "BaseChanged", "Retargeted", moveHandedOver)
			f.pushFromElsewhere(t, "main", "parent.go", "package a // the parent's first\n", "parent2.go", "package a // the parent's second\n")
			gitRepo{t, f.origin}.git("branch", "-D", otherBranch)
			f.set(t, other, "status", string(Merged))
			return "main"
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			base := given(t, f, task)
			f.followed(t, task, worker.WithUser{}, "ParentMoved", "Clean", moveHandedOver)
			f.wantAlone(t, task, base)
		})
	}
}

// wantAlone checks that the branch, here and on origin, holds the task's own
// commits alone on base's tip, and that its PR and its file say so too.
func (f testCrew) wantAlone(t *testing.T, task Task, base string) {
	t.Helper()
	onto := f.tipOf(t, base)
	if own := (gitRepo{t, f.worktree()}).git("log", "--format=%s", onto+".."+testBranch); own != "sort\npage" {
		t.Errorf("the branch has\n%s\nover %s; want the task's own commits, sort and page", own, base)
	}
	if task.Base() != base || task.Get("base_sha") != onto {
		t.Errorf("base %s, base_sha %s; want %s, %s", task.Base(), task.Get("base_sha"), base, onto)
	}
	f.wantOnOrigin(t, base)
}

// When someone gives a task with no PR another live task's branch, crew drops the
// commits of the parent it was built on, with no call.
func TestAGivenBaseDropsTheParentsWork(t *testing.T) {
	f, task := baseCheckedTask(t, false)
	f.set(t, task, "pr_mode", "none")
	f.otherTask(t, otherBranch)
	f.giveBase(t, task, otherBranch)
	f.followed(t, task, worker.WithUser{}, "ParentMoved", "Clean", moveHandedOver)
	f.wantAlone(t, task, otherBranch)
}
