package main

import "testing"

// recordReview records the task's automated review n, which read from..head since
// fork and found nothing.
func recordReview(t *testing.T, task Task, n int, fork, from, head string) {
	t.Helper()
	add(t, task, Record{Payload: &AutomatedReview{Number: n, Fork: fork, From: from, Head: head, Reviewers: []string{reviewerClaude}}})
}

// The task's branch starts with one commit, "first", on the fork point. Each
// case adds to it, and gives the commit the next review starts from and the
// review that read up to there, 0 for a review of the whole change.
func TestNextReviewRange(t *testing.T) {
	t.Parallel()
	type branch struct {
		f           testCrew
		task        Task
		wt          gitRepo
		fork, first string
	}
	for name, setUp := range map[string]func(t *testing.T, b branch) (from string, since int){
		"a first review reads the whole change": func(_ *testing.T, b branch) (string, int) {
			return b.fork, 0
		},
		"a later one starts from the last reviewed head": func(t *testing.T, b branch) (string, int) {
			recordReview(t, b.task, 1, b.fork, b.fork, b.first)
			second := b.wt.commit("second")
			recordReview(t, b.task, 2, b.fork, b.first, second)
			b.wt.commit("third")
			return second, 2
		},
		"no commits after the last reviewed head": func(t *testing.T, b branch) (string, int) {
			recordReview(t, b.task, 1, b.fork, b.fork, b.first)
			return b.fork, 0
		},
		"a review the Claude reviewer failed in is passed over": func(t *testing.T, b branch) (string, int) {
			recordReview(t, b.task, 1, b.fork, b.fork, b.first)
			second := b.wt.commit("second")
			add(t, b.task, Record{Payload: &AutomatedReview{Number: 2, Fork: b.fork, From: b.first, Head: second,
				Reviewers: []string{reviewerClaude, reviewerCodex}, Failed: []string{reviewerClaude}}})
			b.wt.commit("third")
			return b.first, 1
		},
		"a review whose findings aren't all recorded is passed over": func(t *testing.T, b branch) (string, int) {
			recordReview(t, b.task, 1, b.fork, b.fork, b.first)
			second := b.wt.commit("second")
			add(t, b.task, Record{Payload: &AutomatedReview{Number: 2, Fork: b.fork, From: b.first, Head: second,
				Reviewers: []string{reviewerClaude}, FindingCount: 1}})
			b.wt.commit("third")
			return b.first, 1
		},
		"a migrated review with no range": func(t *testing.T, b branch) (string, int) {
			recordReview(t, b.task, 1, "", "", "")
			b.wt.commit("second")
			return b.fork, 0
		},
		"a migrated review with short SHAs": func(t *testing.T, b branch) (string, int) {
			recordReview(t, b.task, 1, b.fork[:9], b.fork[:9], b.first[:7])
			b.wt.commit("second")
			return b.first, 1
		},
		"after a rebase": func(t *testing.T, b branch) (string, int) {
			recordReview(t, b.task, 1, b.fork, b.fork, b.first)
			b.f.pushFromElsewhere(t, "main", "main.txt", "moved\n")
			b.wt.git("fetch", "-q", "origin")
			b.wt.git("rebase", "-q", "origin/main")
			b.wt.commit("second")
			return b.wt.git("rev-parse", "origin/main"), 0
		},
		// The new base holds the branch's first commit, so the change is less.
		"after a retarget with no rebase": func(t *testing.T, b branch) (string, int) {
			second := b.wt.commit("second")
			recordReview(t, b.task, 1, b.fork, b.fork, second)
			b.wt.commit("third")
			b.wt.git("push", "-q", "origin", b.first+":refs/heads/agent/parent")
			b.wt.git("fetch", "-q", "origin")
			if err := b.task.Set("base", "agent/parent"); err != nil {
				t.Fatal(err)
			}
			return b.first, 0
		},
		"after the last reviewed head was rewritten on the same fork point": func(t *testing.T, b branch) (string, int) {
			recordReview(t, b.task, 1, b.fork, b.fork, b.first)
			b.wt.amend("a.txt", "rewritten\n")
			b.wt.commit("second")
			return b.fork, 0
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			b := branch{f: f, task: f.task(t), wt: gitRepo{t, f.worktree()}}
			b.fork = b.wt.git("rev-parse", "origin/main")
			b.first = b.wt.commit("first", "a.txt", "first\n")
			from, since := setUp(t, b)
			want := reviewRange{Fork: b.wt.git("merge-base", "origin/"+b.task.Base(), "HEAD"), From: from, Head: b.wt.git("rev-parse", "HEAD"), SinceReview: since}
			if got, err := nextReviewRange(b.task); err != nil || got != want {
				t.Errorf("range %+v, %v; want %+v", got, err, want)
			}
		})
	}
}

func TestNextReviewRangeRefusesABranchWithNoCommits(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	want := "001-task's branch has no commits to review since origin/main"
	if got, err := nextReviewRange(task); err == nil || err.Error() != want {
		t.Errorf("range %+v, %v; want the error %q", got, err, want)
	}
}
