package main

// What crew reads back from its own reports in a task's review rounds: the red
// CI it sent and the worker's word on its cause, the conflicts it sent, and the
// rounds that hold the user's feedback instead.

import (
	"slices"
	"strings"
)

// ciNotTheBranch ends a round's CI line once the worker has found that its
// branch didn't cause the red CI (crew ci-summary --not-the-branch). Such a
// round doesn't count toward MAX_CI_FIXES. lead.md quotes it, for the lead
// reading a task file.
const ciNotTheBranch = " (the branch didn't cause it)"

// crewReports are the kinds of line crew writes into a review round of its own,
// to report what it found on the PR rather than pass on the user's feedback.
var crewReports = []string{ciFailedOn, conflictsWith}

// ciLineHead is the head commit an item reports red CI on, when it's a line of
// that kind, checked or not.
func ciLineHead(l, kind string) (string, bool) {
	item, ok := checklistItem(l)
	if !ok {
		return "", false
	}
	return ciHead(item, kind)
}

// CIFailures is the head commits the task's review rounds reported red CI on,
// oldest first: one for each time its worker was sent a red build to fix.
func (t Task) CIFailures() []string {
	var heads []string
	for _, l := range strings.Split(t.Section("## Review rounds"), "\n") {
		if head, ok := ciLineHead(l, ciFailedOn); ok {
			heads = append(heads, head)
		}
	}
	return heads
}

// CIFixes counts the CI rounds that count toward MAX_CI_FIXES: every one but
// those the worker found its branch didn't cause (ciNotTheBranch).
func (t Task) CIFixes() int {
	n := 0
	for _, l := range strings.Split(t.Section("## Review rounds"), "\n") {
		if _, ok := ciLineHead(l, ciFailedOn); ok && !strings.HasSuffix(l, ciNotTheBranch) {
			n++
		}
	}
	return n
}

// RecordCICause marks the review round's CI line for head as not caused by the
// branch, or takes the mark off when the branch caused it, so the worker's
// latest account of that red CI is the one MAX_CI_FIXES counts. It reports
// whether it changed the file: a head only an open question reports (past
// MAX_CI_FIXES) has no round line to mark.
func (t Task) RecordCICause(head string, branchCaused bool) (bool, error) {
	ls, err := t.read()
	if err != nil {
		return false, err
	}
	changed, inRounds := false, false
	for i, l := range ls {
		if strings.HasPrefix(l, "## ") {
			inRounds = l == "## Review rounds"
		}
		if h, ok := ciLineHead(l, ciFailedOn); !inRounds || !ok || h != head {
			continue
		}
		// The line may carry the mark already, from an earlier account.
		marked := strings.TrimSuffix(l, ciNotTheBranch)
		if !branchCaused {
			marked += ciNotTheBranch
		}
		changed = changed || marked != l
		ls[i] = marked
	}
	if !changed {
		return false, nil
	}
	return true, t.writeLines(ls)
}

// ConflictReported: a review round sent the worker the PR's conflict with
// its base at the base commit sha.
func (t Task) ConflictReported(sha string) bool {
	for _, l := range strings.Split(t.Section("## Review rounds"), "\n") {
		item, _ := checklistItem(l)
		rest, ok := strings.CutPrefix(item, conflictsWith)
		if _, at, _ := strings.Cut(rest, " at "); ok && at == sha {
			return true
		}
	}
	return false
}

// FeedbackRounds counts the review rounds that hold the user's feedback: every
// round but those that only hold crew's own reports (crewReports), of red CI
// or a conflict with the base. MAX_REVIEW_ROUNDS limits these.
func (t Task) FeedbackRounds() int {
	n := 0
	hasFeedback := true // nothing before the first round counts
	for _, l := range strings.Split(t.Section("## Review rounds"), "\n") {
		item, _ := checklistItem(l)
		report := slices.ContainsFunc(crewReports, func(kind string) bool { return strings.HasPrefix(item, kind) })
		switch {
		case strings.HasPrefix(l, "### Round "):
			hasFeedback = false
		case !report && !hasFeedback:
			n++
			hasFeedback = true
		}
	}
	return n
}
