package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// reviewerBrief is what crew gives one reviewer.
type reviewerBrief struct {
	reviewer string
	task     Task
	head     string // the commit it reads up to
	dir      string // holds the briefing and the rubric its prompt names
	prompt   string
}

// briefReviewer makes what reviewer needs to read the commits r names, with its
// files in dir. It doesn't make the reviewer's copy of the branch: each run of the
// reviewer needs a fresh one (freshCopy), while one brief does for them all.
// earlier is the file of the PR's earlier reviews, or "" for none.
func briefReviewer(p *Project, t Task, reviewer string, r reviewRange, dir, earlier string) (reviewerBrief, error) {
	given := reviewerBrief{reviewer: reviewer, task: t, head: r.Head, dir: dir}
	briefing, err := reviewBriefing(p, t, r, given.root())
	if err != nil {
		return given, err
	}
	rubric, err := prompts.ReadFile("prompts/review-rubric.md")
	if err != nil {
		return given, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return given, err
	}
	scope := map[string]string{"FROM": r.From, "ROOT": given.root(),
		"BRIEFING": filepath.Join(dir, "briefing.md"), "RUBRIC": filepath.Join(dir, "rubric.md")}
	if err := os.WriteFile(scope["BRIEFING"], []byte(briefing), 0o644); err != nil {
		return given, err
	}
	if err := os.WriteFile(scope["RUBRIC"], rubric, 0o644); err != nil {
		return given, err
	}
	given.prompt, err = reviewerPrompt(reviewer, scope, earlier)
	return given, err
}

// reviewerPrompt is what reviewer is asked to do. scope holds the commit it reads
// from, where it reads, and its briefing and rubric. Both reviewers get the same
// but for how to return. It says what the prompts in the pr-review skill's step 4
// do: change both. earlier is as briefReviewer has it.
func reviewerPrompt(reviewer string, scope map[string]string, earlier string) (string, error) {
	change, err1 := prompts.ReadFile("prompts/review-change.md")
	returns, err2 := prompts.ReadFile("prompts/review-return-" + reviewer + ".md")
	findings, err3 := prompts.ReadFile("prompts/review-findings.md")
	if err := errors.Join(err1, err2, err3); err != nil {
		return "", err
	}
	var earlierNote string
	if earlier != "" {
		earlierNote = "\nEarlier reviews of this PR are in `" + earlier + "`. Don't read it until you have written your findings. " +
			"Then mark each finding as the rubric's `Earlier reviews` section says.\n"
	}
	howToReturn := fillIn(string(returns), map[string]string{"FINDINGS": strings.TrimRight(string(findings), "\n")})
	return fillIn(fillIn(string(change), scope), map[string]string{"EARLIER": earlierNote, "RETURN": howToReturn}), nil
}

// root is the copy of the branch the reviewer reads. Its path is the same each
// time, since a session of the agent's resumes only where it started.
func (b reviewerBrief) root() string { return reviewCopy(b.task, b.reviewer) }

// freshCopy makes the reviewer's copy, in place of one that a run before it may
// have changed.
func (b reviewerBrief) freshCopy() error {
	if err := copyForReview(b.task.Worktree(), b.root(), b.head); err != nil {
		return fail("crew can't make %s's copy of %s's branch to review: %v", b.reviewer, b.task.ID(), err)
	}
	return nil
}

// reviewCopies holds the copies of t's branch that its reviewers read, beside its
// worktree. Whoever runs the reviewers removes it once the review is over.
func reviewCopies(t Task) string { return t.Worktree() + ".review" }

func reviewCopy(t Task, reviewer string) string { return filepath.Join(reviewCopies(t), reviewer) }

// copyForReview makes dir a clone of the repo the worktree wt is in, at head and
// off any branch, in place of what's there. The clone has no remote, so a plain
// push from it goes nowhere. --shared borrows the repo's objects, which keeps
// a copy cheap.
func copyForReview(wt, dir, head string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	// --origin, since a user's clone.defaultRemoteName could name the remote otherwise.
	if _, err := git(wt, "clone", "--quiet", "--shared", "--no-checkout", "--origin", "origin", wt, dir); err != nil {
		return err
	}
	if _, err := git(dir, "remote", "remove", "origin"); err != nil {
		return err
	}
	_, err := git(dir, "checkout", "--quiet", "--detach", head)
	return err
}
