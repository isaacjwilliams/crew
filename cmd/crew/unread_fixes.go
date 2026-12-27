package main

// The fixes no automated review has read, which a hand-over names to the user: those
// made after the last review of the PR, for its findings or for a check that failed.

import (
	"fmt"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// fixesUnread says whether step can make fixes after the PR's last automated review.
// The steps that work on what the user or CI says aren't among them: whoever reads
// the PR asked for those. None of these three starts with a base check, so all that's
// committed while the task is at one is its own.
func fixesUnread(step worker.Step) bool {
	switch step.(type) {
	case worker.FixingEvidence, worker.AddressingReview, worker.AddressingSecurity:
		return true
	}
	return false
}

// committedIn are the commits made in the step the task is in, up to head, the
// branch's now: those past the head the step was entered at, oldest first. There are
// none to list when this clone lacks that head, as it can on another host.
func (d driver) committedIn(records []Record, head string) ([]SteppedCommit, error) {
	entered, _ := lastDriverRecord(records, func(r Record) bool { return r.Stepped() != nil })
	since := entered.Stepped().Head
	wt := d.task.Worktree()
	if !gitOK(wt, "cat-file", "-e", since+"^{commit}") {
		d.warn("crew can't list the commits made in %s: this clone lacks %s, where it started", entered.Stepped().Step, shortSHA(since))
		return nil, nil
	}
	out, err := git(wt, "log", "--reverse", "--format=%H%x00%s", since+".."+head)
	if err != nil {
		return nil, fmt.Errorf("crew couldn't list the commits made since %s: %w", since, err)
	}
	var commits []SteppedCommit
	for line := range strings.Lines(out) {
		sha, subject, _ := strings.Cut(strings.TrimRight(line, "\n"), "\x00")
		if !heldByBase(d.task, wt, sha) {
			commits = append(commits, SteppedCommit{sha, subject})
		}
	}
	return commits, nil
}
