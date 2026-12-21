package main

import (
	"slices"
	"strconv"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// checkSize is CheckingSize's move, which crew picks with no call: Skipped
// when the project's MAX_PR_LINES is 0, Under once a split question on the
// task is answered, and otherwise Under or Over, as the branch's size is
// within MAX_PR_LINES or past it.
func (d driver) checkSize(s worker.CheckingSize) (stepMove, error) {
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return stepMove{}, err
	}
	limit, err := intSetting(p.Settings, "MAX_PR_LINES")
	if err != nil {
		return stepMove{}, fail("%s stays at %s: %v", d.task.ID(), s.Name(), err)
	}
	if limit < 0 {
		return stepMove{}, fail("%s stays at %s: MAX_PR_LINES must be 0 or more, not %d", d.task.ID(), s.Name(), limit)
	}
	if limit == 0 {
		return stepMove{"Skipped", s.Skipped()}, nil
	}
	questions, err := d.task.Questions()
	if err != nil {
		return stepMove{}, fail("%v", err)
	}
	// The answer chose to go on at this size, so the check doesn't ask again.
	// It's checked first: once it's answered, the size decides nothing.
	if slices.ContainsFunc(ofKind(questions, QuestionSplit), func(q Item) bool { return !q.Open() }) {
		return stepMove{"Under", s.Under()}, nil
	}
	size, err := branchSize(d.task)
	if err != nil {
		return stepMove{}, fail("%s stays at %s: crew can't count the lines its branch changes: %v", d.task.ID(), s.Name(), err)
	}
	if size > limit {
		return stepMove{"Over", s.Over()}, nil
	}
	return stepMove{"Under", s.Under()}, nil
}

// branchSize is the lines t's branch changes: the insertions plus deletions
// in one diff, from its fork point on its base, as origin had the base when
// crew last fetched, to the worktree's head. Its commits count whether they're
// pushed or not, the base's commits after the fork never do, and it needs no
// origin to count them. It reads --numstat, not the --shortstat the worker
// reads, since git translates --shortstat's words. A binary file counts no
// lines in either.
func branchSize(t Task) (int, error) {
	out, err := git(t.Worktree(), "diff", "--numstat", "refs/remotes/origin/"+t.Base()+"...HEAD")
	if err != nil {
		return 0, err
	}
	size := 0
	for line := range strings.Lines(out) {
		added, rest, _ := strings.Cut(line, "\t")
		deleted, _, _ := strings.Cut(rest, "\t")
		for _, n := range []string{added, deleted} {
			lines, _ := strconv.Atoi(n) // a binary file's are "-"
			size += lines
		}
	}
	return size, nil
}
