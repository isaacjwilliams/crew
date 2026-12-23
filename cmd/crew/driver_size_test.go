package main

import (
	"cmp"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// linesOf is n lines of text, each one different.
func linesOf(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("line " + strconv.Itoa(i) + "\n")
	}
	return b.String()
}

// workersMeasure is the branch's size as implementer.md has the worker count
// it: the insertions plus deletions git diff --shortstat gives, since git
// merge-base origin/<base> HEAD.
func workersMeasure(t *testing.T, wt gitRepo) int {
	t.Helper()
	fork := wt.git("merge-base", "origin/main", "HEAD")
	size := 0
	for _, m := range regexp.MustCompile(`(\d+) (insertion|deletion)`).FindAllStringSubmatch(wt.git("diff", "--shortstat", fork+"..HEAD"), -1) {
		n, _ := strconv.Atoi(m[1])
		size += n
	}
	return size
}

// basedOn has the task's branch fork from main after main gets the files
// named, each with its text, as if it were made from that main.
func (f testCrew) basedOn(t *testing.T, wt gitRepo, files ...string) {
	t.Helper()
	f.pushFromElsewhere(t, "main", files...)
	wt.git("fetch", "-q", "origin")
	wt.git("reset", "-q", "--hard", "origin/main")
}

// questionOn records a question of kind on the task, answered if answer isn't "".
func questionOn(t *testing.T, task Task, kind QuestionKind, answer string) {
	t.Helper()
	asked, err := task.ask("test", Question{Kind: kind, Asker: "worker", For: "user", Text: "Split it?"})
	if err != nil {
		t.Fatal(err)
	}
	if answer != "" {
		add(t, task, Record{Payload: &Answered{Question: asked[0].ID, Text: answer}})
	}
}

// The branches whose size branchSize counts, each with that size. Every
// commit is one origin's branch lacks, but where it says otherwise.
var branchSizes = map[string]struct {
	branch func(t *testing.T, f testCrew, wt gitRepo)
	size   int
}{
	"insertions": {
		branch: func(t *testing.T, _ testCrew, wt gitRepo) { wt.commit("three", "a.txt", linesOf(3)) },
		size:   3,
	},
	"deletions too": {
		branch: func(t *testing.T, f testCrew, wt gitRepo) {
			f.basedOn(t, wt, "a.txt", linesOf(6))
			wt.commit("two for two", "a.txt", "new 1\nnew 2\n"+strings.Join(strings.SplitAfter(linesOf(6), "\n")[2:], ""))
		},
		size: 4,
	},
	"commits origin has and commits it lacks": {
		branch: func(t *testing.T, _ testCrew, wt gitRepo) {
			wt.commit("two", "a.txt", linesOf(2))
			wt.git("push", "-q", "origin", "HEAD:"+testBranch)
			wt.commit("three more", "b.txt", linesOf(3))
		},
		size: 5,
	},
	"a base that moved after the fork": {
		branch: func(t *testing.T, f testCrew, wt gitRepo) {
			wt.commit("three", "a.txt", linesOf(3))
			f.pushFromElsewhere(t, "main", "base.txt", linesOf(10))
			wt.git("fetch", "-q", "origin")
		},
		size: 3,
	},
	"origin out of reach, as last fetched": {
		branch: func(t *testing.T, f testCrew, wt gitRepo) {
			wt.commit("three", "a.txt", linesOf(3))
			f.pushFromElsewhere(t, "main", "base.txt", linesOf(10))
			wt.git("remote", "set-url", "origin", f.origin+"-gone")
		},
		size: 3,
	},
}

// branchSize counts what the worker counts, for a task that isn't stacked.
func TestBranchSizeIsTheWorkersMeasure(t *testing.T) {
	for name, c := range branchSizes {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			wt := gitRepo{t, task.Worktree()}
			c.branch(t, f, wt)
			got, err := branchSize(task)
			if worker := workersMeasure(t, wt); err != nil || got != c.size || worker != c.size {
				t.Errorf("crew counts %d lines (%v) and the worker %d, want %d", got, err, worker, c.size)
			}
		})
	}
}

// checkSize's moves, each for a branch of so many lines, and the questions on
// its task, under a MAX_PR_LINES of 4 unless it says otherwise.
var sizeMoves = map[string]struct {
	limit     string
	lines     int
	questions func(t *testing.T, task Task)
	move, to  string
}{
	"within the limit":  {lines: 3, move: "Under", to: "observing"},
	"at the limit":      {lines: 4, move: "Under", to: "observing"},
	"past the limit":    {lines: 5, move: "Over", to: "proposing-split"},
	"MAX_PR_LINES of 0": {limit: "0", lines: 5, move: "Skipped", to: "observing"},
	"past the limit, with a split question answered": {
		lines:     5,
		questions: func(t *testing.T, task Task) { questionOn(t, task, QuestionSplit, "Review it anyway.") },
		move:      "Under", to: "observing",
	},
	"past the limit, with the split question open and another answered": {
		lines: 5,
		questions: func(t *testing.T, task Task) {
			questionOn(t, task, QuestionWorker, "Yes.")
			questionOn(t, task, QuestionSplit, "")
		},
		move: "Over", to: "proposing-split",
	},
}

func TestCheckSizeMoves(t *testing.T) {
	for name, c := range sizeMoves {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.setting(t, "MAX_PR_LINES="+cmp.Or(c.limit, "4"))
			task := f.task(t)
			gitRepo{t, task.Worktree()}.commit("lines", "a.txt", linesOf(c.lines))
			if c.questions != nil {
				c.questions(t, task)
			}
			next, err := driver{Crew: f.Crew, task: task}.checkSize(worker.CheckingSize{})
			if err != nil || next.name != c.move || next.to.Name() != c.to {
				t.Errorf("the size check moves %+v (%v), want %s to %s", next, err, c.move, c.to)
			}
		})
	}
}

// The driver makes the size check's move with no call, and commits it before
// it goes on to the next step's call.
func TestDriverCommitsTheSizeChecksMoveFirst(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.CheckingSize{})
	at := recordsAfter(t, task, 0)
	checking := at[len(at)-1]
	from, _ := git(f.Home, "rev-parse", "HEAD")

	if err := f.driveWith(task, watched(t, agenttest.Returns(asks))); err != nil {
		t.Fatal(err)
	}
	after := recordsAfter(t, task, len(at))
	if len(after) == 0 || after[0].Stepped() == nil || after[0].Stepped().Move != "Under" {
		t.Fatalf("the first record after the size check is %+v, want the move Under", after)
	}
	for _, r := range after {
		if r.Called() != nil && r.Called().Step == checking.ID {
			t.Errorf("call %s names the size check's step, %s", r.ID, checking.ID)
		}
	}
	if commits := f.recordCommits(t, task, from); len(commits) < 2 || commits[0] != "stepped " {
		t.Errorf("the ledger commits added %q, want the move first, on its own, then the next step's", commits)
	}
}

// A driver stopped before its move out of CheckingSize is committed has moved
// nothing, and the next one makes the move once.
func TestDriverStartedAgainChecksTheSizeOnce(t *testing.T) {
	for failure, breakIt := range driverWriteFailures {
		t.Run("at "+failure, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.CheckingSize{})
			why := breakIt(t, f, task)
			err := f.driveWith(task, watched(t))
			if want := testTask + " goes no further: crew couldn't record its move from checking-size: "; err == nil || !strings.HasPrefix(err.Error(), want) || !strings.Contains(err.Error(), why) {
				t.Errorf("the driver says %v, want %s and %s", err, want, why)
			}
			os.Remove(f.path(".git", "hooks", "pre-commit"))

			if err := f.driveWith(task, watched(t, agenttest.Returns(asks))); err != nil {
				t.Fatal(err)
			}
			var moves []string
			for _, r := range recordsAfter(t, task, 0) {
				if s := r.Stepped(); s != nil {
					moves = append(moves, s.Move+" to "+s.Step)
				}
			}
			if want := []string{"dispatch to checking-size", "Under to observing", "Asked to blocked"}; !slices.Equal(moves, want) {
				t.Errorf("the moves are %q, want %q", moves, want)
			}
		})
	}
}

// A MAX_PR_LINES that isn't a number of lines holds the task where it is.
func TestDriverRefusesAMaxPRLinesItCantRead(t *testing.T) {
	for setting, want := range map[string]string{
		"lots": "MAX_PR_LINES must be a whole number, not 'lots'",
		"-1":   "MAX_PR_LINES must be 0 or more, not -1",
	} {
		t.Run(setting, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.setting(t, "MAX_PR_LINES="+setting)
			task := f.taskAt(t, worker.CheckingSize{})
			before := ledgerFiles(t, task)
			err := f.driveWith(task, watched(t))
			if want := testTask + " stays at checking-size: " + want; err == nil || err.Error() != want {
				t.Errorf("the driver says %v, want %s", err, want)
			}
			if ledgerFiles(t, task) != before {
				t.Error("the driver changed the ledger")
			}
		})
	}
}

// wantOwnSize checks that crew counts handedOverOnAParent's task as the two
// lines of its own commits, page.go's and sort.go's, and none of the parent's.
func wantOwnSize(t *testing.T, task Task) {
	t.Helper()
	if got, err := branchSize(task); err != nil || got != 2 {
		t.Errorf("crew counts %d lines (%v), want 2", got, err)
	}
}

// The ways a stacked task's parent can merge, its branch deleted from origin.
var parentMerges = map[string][]func(t *testing.T, f testCrew){
	"by a merge commit":         {parentMergeCommitted},
	"squashed":                  {parentSquashMerged},
	"rebased and then squashed": {parentRebased, parentSquashMerged},
}

// A stacked task's size is its own commits' with its parent's branch there, and
// once origin has deleted it, whichever driver's fetch drops it from the clone
// the tasks share. The driver leaves the size check by the move that size calls
// for: counted with the parent's lines it would be past the limit of 2.
func TestAStackedTasksSizeIsItsOwnCommits(t *testing.T) {
	for name, merge := range parentMerges {
		for fetcher, fetch := range map[string]func(t *testing.T, f testCrew){
			"its own driver's fetch": func(*testing.T, testCrew) {},
			"another task's fetch": func(t *testing.T, f testCrew) {
				other := reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: working", "base: main", "branch: agent/other", "worktree: "+f.repo)
				f.enter(t, other, worker.WithUser{})
				if err := f.driveWith(other, watched(t)); err != nil {
					t.Fatal(err)
				}
			},
		} {
			t.Run(name+", "+fetcher, func(t *testing.T) {
				nothingLeftRunning(t)
				f, task, _ := handedOverOnAParent(t)
				f.setting(t, "MAX_PR_LINES=2")
				wantOwnSize(t, task)
				for _, step := range merge {
					step(t, f)
					// The parent's branch is still there after its rebase.
					if gitOK(f.origin, "rev-parse", "--verify", "--quiet", "refs/heads/"+parentBranch) {
						gitRepo{t, f.repo}.git("fetch", "-q", "origin")
						wantOwnSize(t, task)
					}
				}
				fetch(t, f)
				// After another task's fetch, the parent's branch is already gone here. The
				// drive below moves this branch onto main, so the size is counted first.
				wantOwnSize(t, task)
				at := len(recordsAfter(t, f.enter(t, task, worker.CheckingSize{}), 0))
				// A usage limit ends the next step's call, which is as far as the driver goes.
				if err := f.driveWith(task, watched(t, agenttest.EndsWith(agent.UsageLimit{}))); err == nil || !strings.Contains(err.Error(), "usage limit") {
					t.Fatal(err)
				}
				after := recordsAfter(t, task, at)
				if len(after) == 0 || after[0].Stepped() == nil || after[0].Stepped().Move != "Under" {
					t.Errorf("the size check's records are %+v, want the move Under first", after)
				}
				if gitOK(f.repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+parentBranch) {
					t.Error("the clone still has the parent's branch")
				}
			})
		}
	}
}

// With the parent's branch gone and no base_sha, nothing says where the task's
// own work starts.
func TestDriverCountsNoSizeWithNothingToSayWhereTheWorkStarts(t *testing.T) {
	nothingLeftRunning(t)
	f, task, _ := handedOverOnAParent(t)
	parentSquashMerged(t, f)
	gitRepo{t, f.repo}.git("fetch", "-q", "--prune", "origin")
	f.set(t, task, "base_sha", "")
	err := f.driveWith(f.enter(t, task, worker.CheckingSize{}), watched(t))
	want := testTask + " stays at checking-size: crew can't count the lines its branch changes: origin/" + parentBranch + " is gone, and no base_sha says where HEAD starts"
	if err == nil || err.Error() != want {
		t.Errorf("the driver says %v, want %s", err, want)
	}
}
