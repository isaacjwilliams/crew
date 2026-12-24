package main

import (
	"os"
	"path/filepath"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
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
// files in dir, but for its copy of the branch (freshCopy). earlier is the file
// of the PR's earlier reviews, or "" for none.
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
	paths := map[string]string{"FROM": r.From, "ROOT": given.root(),
		"BRIEFING": filepath.Join(dir, "briefing.md"), "RUBRIC": filepath.Join(dir, "rubric.md")}
	if err := os.WriteFile(paths["BRIEFING"], []byte(briefing), 0o644); err != nil {
		return given, err
	}
	if err := os.WriteFile(paths["RUBRIC"], rubric, 0o644); err != nil {
		return given, err
	}
	given.prompt, err = reviewerPrompt(reviewer, paths, earlier)
	return given, err
}

// reviewerPrompt is what reviewer is asked to do, with the scope and the files in
// paths. Both reviewers get the same but for how to return. It says what the
// prompts in the pr-review skill's step 4 do: change both. earlier is as
// briefReviewer has it.
func reviewerPrompt(reviewer string, paths map[string]string, earlier string) (string, error) {
	var parts [3]string
	for i, name := range []string{worker.Reviewing{}.Name(), "review-return-" + reviewer, "review-findings"} {
		b, err := prompts.ReadFile("prompts/" + name + ".md")
		if err != nil {
			return "", err
		}
		parts[i] = fillIn(string(b), paths)
	}
	if earlier != "" {
		earlier = "\nEarlier reviews of this PR are in `" + earlier + "`. Don't read it until you have written your findings. " +
			"Then mark each finding as the rubric's `Earlier reviews` section says.\n"
	}
	returns := fillIn(parts[1], map[string]string{"FINDINGS": parts[2]})
	return fillIn(parts[0], map[string]string{"EARLIER": earlier, "RETURN": returns}), nil
}

// root is the copy of the branch the reviewer reads.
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
// worktree. They're thrown away once the review is over.
func reviewCopies(t Task) string { return t.Worktree() + ".review" }

// reviewCopy is reviewer's own. Its path is the same each time, since a session of
// the agent's resumes only where it started.
func reviewCopy(t Task, reviewer string) string { return filepath.Join(reviewCopies(t), reviewer) }

// copyForReview makes dir a clone of the repo the worktree wt is in, at head and
// off any branch, in place of what's there. The clone has no remote, so what a
// reviewer edits, commits or pushes in it stays in it.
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
