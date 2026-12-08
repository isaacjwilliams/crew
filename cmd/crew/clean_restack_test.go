package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// The parent of handedOverOnAParent's task, and its branch.
const (
	parentTask   = "000-parent"
	parentBranch = "agent/parent"
)

// handedOverOnAParent is a task handed over while stacked on parentTask: its
// branch holds the parent's two commits and two of its own, all pushed, with
// evidence recorded on its own work, and its open PR targets the parent's
// branch with the body the hand-over wrote.
func handedOverOnAParent(t *testing.T) (testCrew, Task) {
	t.Helper()
	f := newTestCrew(t, "git")
	g := gitRepo{t, f.repo}
	g.git("push", "-q", "origin", "main:refs/heads/"+parentBranch)
	f.pushFromElsewhere(t, parentBranch, "parent.go", "package a // the parent's first\n")
	f.pushFromElsewhere(t, parentBranch, "parent2.go", "package a // the parent's second\n")
	g.git("fetch", "-q", "origin")
	parentTip := g.git("rev-parse", "origin/"+parentBranch)
	reportTask(t, f.Crew, "p", parentTask, false, "project: p", "status: pr-open", "base: main", "branch: "+parentBranch)

	task := f.task(t, "risk: medium", "auto_review: no", "pr: "+testPR, "base: "+parentBranch, "base_sha: "+parentTip, "pr_base: "+parentBranch, "pr_state: open")
	body := strings.Replace(contents(t, task.Doc), "## Log\n", "## Acceptance criteria\n- It pages.\n- It sorts.\n- User check: it looks right.\n\n## Log\n", 1)
	if err := os.WriteFile(task.Path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeLedgerFormat(task.projectDir()); err != nil {
		t.Fatal(err)
	}
	runIn(t, f.Home, "git", "add", "-A")
	runIn(t, f.Home, "git", "commit", "-qm", "task")

	wt := gitRepo{t, f.worktree()}
	wt.git("merge", "-q", "--ff-only", parentTip)
	wt.commit("page", "page.go", "package a // pages\n")
	sha := wt.commit("sort", "sort.go", "package a // sorts\n")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	pr := prOpen()
	pr.Base = parentBranch
	f.fakes.gh.PRs = []fakePR{pr}

	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, "Stacked on #11.\n\nAdds paging.\n")}); err != nil {
		t.Fatal(err)
	}
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over: %v", err)
	}
	f.unlock()
	return f, task
}

// A restack of a handed-over task whose parent got new commits starts a
// restack session on Sonnet with the rebase to run, and leaves the branch for
// it.
func TestRestackOfAParentThatMovedStartsASession(t *testing.T) {
	f, task := handedOverOnAParent(t)
	f.workers("done", false)
	f.pushFromElsewhere(t, parentBranch, "parent3.go", "package a // the parent's third\n")
	before := f.branchState(t)

	if err := cmdRestack(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("restack: %v", err)
	}
	f.unlock()
	if n := len(f.fakes.claude.Launches); n != 1 {
		t.Fatalf("restack started %d session(s), want one", n)
	}
	if l := f.lastLaunch(t); !strings.Contains(strings.Join(l, " "), "--model sonnet") {
		t.Errorf("the restack session started with %q, want it on Sonnet", l)
	}
	if prompt := f.lastPrompt(t); !strings.Contains(prompt, "Restack ("+parentTask+" moved): rebase your branch with") {
		t.Errorf("the restack session's prompt is\n%s\nwant the rebase note", prompt)
	}
	if task.Status() != Working {
		t.Errorf("the task is %s, want working", task.Status())
	}
	if after := f.branchState(t); after != before {
		t.Errorf("restack changed the branch or worktree to\n%s\nfrom\n%s", after, before)
	}
}

// While crew restack waits for the ledger lock, the command that holds it can
// change what the restack was planned on. Once it has the lock, the restack
// looks again, and changes nothing when the plan no longer holds: no session,
// no move of the branch here or on origin, no change to the PR, and nothing
// recorded.
func TestRestackRechecksItsPlanUnderTheLock(t *testing.T) {
	for _, c := range []struct {
		name string
		// change is what the command holding the lock does.
		change func(t *testing.T, f testCrew, task Task)
		want   string
	}{
		{"a task that moved on", func(t *testing.T, f testCrew, task Task) {
			if err := task.SetStatus(AddressingFeedback, "crew followup"); err != nil {
				t.Fatal(err)
			}
		}, testTask + " is addressing-feedback now; not restacking it"},
		{"a project that paused", func(t *testing.T, f testCrew, task Task) {
			writeFile(t, f.Crew, "by: crew pause\n", "projects", "p", "paused")
		}, "p is paused; 'crew resume --project p' lets its work go on"},
		{"a task moved to another base", func(t *testing.T, f testCrew, task Task) {
			if err := task.Set("base", "main"); err != nil {
				t.Fatal(err)
			}
		}, testTask + "'s restack onto "},
		{"a task moved to another branch", func(t *testing.T, f testCrew, task Task) {
			if err := task.Set("branch", "agent/renamed"); err != nil {
				t.Fatal(err)
			}
		}, testTask + "'s restack onto "},
		{"a parent moved to another branch", func(t *testing.T, f testCrew, task Task) {
			repo := gitRepo{t, f.repo}
			repo.git("push", "-q", "origin", "refs/remotes/origin/"+parentBranch+":refs/heads/agent/parent-renamed")
			repo.git("fetch", "-q", "origin")
			if err := (Task{Doc{f.path("projects", "p", "tasks", parentTask+".md")}}).Set("branch", "agent/parent-renamed"); err != nil {
				t.Fatal(err)
			}
		}, testTask + "'s restack onto "},
		{"a parent that merged", func(t *testing.T, f testCrew, task Task) {
			if err := (Task{Doc{f.path("projects", "p", "tasks", parentTask+".md")}}).SetStatus(Merged, "crew sync"); err != nil {
				t.Fatal(err)
			}
		}, testTask + "'s restack onto "},
		{"a restack sent meanwhile", func(t *testing.T, f testCrew, task Task) {
			if err := task.Set("restack_sent", gitRepo{t, f.repo}.git("rev-parse", "origin/"+parentBranch)); err != nil {
				t.Fatal(err)
			}
		}, testTask + "'s worker was already asked to restack onto "},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task := handedOverOnAParent(t)
			f.workers("done", false)
			f.pushFromElsewhere(t, parentBranch, "parent3.go", "package a // the parent's third\n")
			gitRepo{t, f.repo}.git("fetch", "-q", "origin")
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			pr, state := f.fakes.gh.PRs[0], f.branchState(t)
			other, err := flock(f.path(".crew.lock"), 0, time.Sleep)
			if err != nil {
				t.Fatal(err)
			}
			var changed string
			f.fakes.onSleep = func(time.Duration) {
				if changed == "" {
					c.change(t, f, task)
					changed = contents(t, task.Doc)
					other.Close()
				}
			}

			err = f.sendRebase(p, f.branches("p"), task, Task{Doc{f.path("projects", "p", "tasks", parentTask+".md")}}, "", false)
			f.unlock()
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("the restack = %v, want it to start %q", err, c.want)
			}
			if n := len(f.fakes.claude.Launches); n != 0 {
				t.Errorf("the restack started %d session(s), want none", n)
			}
			if after := f.branchState(t); after != state {
				t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, state)
			}
			if after := f.fakes.gh.PRs[0]; after.Base != pr.Base || after.Body != pr.Body {
				t.Errorf("the PR targets %s with the body\n%s\nwant %s and\n%s", after.Base, after.Body, pr.Base, pr.Body)
			}
			if after := contents(t, task.Doc); after != changed {
				t.Errorf("the restack changed the task file to\n%s\nfrom\n%s", after, changed)
			}
		})
	}
}
