package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// briefedReviewers briefs both reviewers of f's task on the commits since its
// base, with earlier as the file of its earlier reviews, and makes their copies.
func briefedReviewers(t *testing.T, f testCrew, earlier string) (claude, codex reviewerBrief) {
	t.Helper()
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	task := f.task(t)
	r, err := nextReviewRange(task)
	if err != nil {
		t.Fatal(err)
	}
	brief := func(reviewer string) reviewerBrief {
		b, err := briefReviewer(p, task, reviewer, r, filepath.Join(t.TempDir(), reviewer), earlier)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.freshCopy(); err != nil {
			t.Fatal(err)
		}
		return b
	}
	return brief(reviewerClaude), brief(reviewerCodex)
}

// A reviewer is sent to its own copy, by its prompt and its briefing alike, and
// the files its prompt names are there.
func TestReviewersAreSentToTheirOwnCopies(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	wt := gitRepo{t, f.worktree()}
	fork := wt.git("rev-parse", "HEAD")
	wt.commit("Add a cache")
	claude, codex := briefedReviewers(t, f, "")
	if claude.root() == codex.root() {
		t.Fatalf("both reviewers read %s", claude.root())
	}
	for _, b := range []reviewerBrief{claude, codex} {
		briefing, rubric := filepath.Join(b.dir, "briefing.md"), filepath.Join(b.dir, "rubric.md")
		for _, says := range []string{"review `" + fork + "..HEAD` in `" + b.root() + "`", "the rubric at `" + rubric + "`", "the briefing at `" + briefing + "`"} {
			if !strings.Contains(b.prompt, says) {
				t.Errorf("%s's prompt doesn't say %q:\n%s", b.reviewer, says, b.prompt)
			}
		}
		if !exists(rubric) {
			t.Errorf("%s's rubric isn't there", b.reviewer)
		}
		given, err := os.ReadFile(briefing)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(given), "- The review root: `"+b.root()+"`\n") {
			t.Errorf("%s's briefing names another root:\n%s", b.reviewer, given)
		}
		if strings.Contains(b.prompt+string(given), "`"+f.worktree()+"`") {
			t.Errorf("%s is told of the task's worktree", b.reviewer)
		}
		if strings.Contains(b.prompt, "{{") {
			t.Errorf("%s's prompt has a gap:\n%s", b.reviewer, b.prompt)
		}
	}
}

func TestReviewersAreToldOfEarlierReviewsOnlyWhenThereAreSome(t *testing.T) {
	const paragraph = "\nEarlier reviews of this PR are in `/r/earlier.md`. Don't read it until you have written your findings. " +
		"Then mark each finding as the rubric's `Earlier reviews` section says.\n"
	for _, reviewer := range reviewers {
		with, err := reviewerPrompt(reviewer, nil, "/r/earlier.md")
		if err != nil {
			t.Fatal(err)
		}
		without, err := reviewerPrompt(reviewer, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if with == without || strings.Replace(with, paragraph, "", 1) != without {
			t.Errorf("%s's prompt with earlier reviews:\n%s\nand without:\n%s", reviewer, with, without)
		}
	}
}

// What a reviewer does in its copy reaches neither the task's work nor the other
// reviewer. It's gone from its next copy, which holds the review's head even once
// the branch has moved on.
func TestAReviewersCopyIsItsOwn(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	wt := gitRepo{t, f.worktree()}
	head := wt.commit("Add a cache", "cache.go", "package cache\n")
	claude, codex := briefedReviewers(t, f, "")
	mine, others := gitRepo{t, claude.root()}, gitRepo{t, codex.root()}
	holds := func(g gitRepo) string {
		return g.git("rev-parse", "HEAD") + "\n" + g.git("status", "--porcelain") + g.git("diff", "HEAD")
	}
	state := func() map[string]string {
		return map[string]string{
			"the task's worktree":       holds(wt),
			"the repo's refs":           wt.git("show-ref"),
			"origin's refs":             gitRepo{t, f.origin}.git("show-ref"),
			"the other reviewer's copy": holds(others) + others.git("show-ref"),
		}
	}
	before := state()

	mine.commit("Break the cache", "cache.go", "package broken\n")
	if err := gitDo(mine.repo, "push", "origin", "HEAD:refs/heads/reviewed"); err == nil {
		t.Error("a push from a reviewer's copy went through")
	}
	mine.write("cache.go", "package edited\n")
	addFiles(t, mine.repo, map[string]string{"notes.md": "Mine.\n"})
	for what, now := range state() {
		if now != before[what] {
			t.Errorf("%s was\n%s\nand once the reviewer had worked is\n%s", what, before[what], now)
		}
	}

	wt.commit("Cache per team", "cache.go", "package teams\n")
	if err := claude.freshCopy(); err != nil {
		t.Fatal(err)
	}
	if got, want := holds(mine), head+"\n"; got != want {
		t.Errorf("the reviewer's next copy holds\n%s\nwant the review's head alone, %s", got, want)
	}
}
