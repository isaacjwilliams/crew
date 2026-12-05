package main

// The lines crew writes into a review round to send the worker red CI or a
// conflict with the base, and whether red CI on a commit has been reported.

import (
	"slices"
	"strings"
)

// The line that reports red CI on a PR's head commit (its short SHA) in a
// review round, which sends it to the worker. crew ci-fix writes it beside the
// round's record, crew ci-summary marks it (ciNotTheBranch) as it records the
// worker's word, the Task methods below read it back, and the worker ticks it,
// so the code and the prompts must agree on its wording. Past MAX_CI_FIXES,
// red CI is a question for the user instead, whose record names the head.
const ciFailedOn = "CI failed on " // - [ ] CI failed on <sha>: <check>, <check>

// The line that reports a PR's conflict with its base branch, at a commit of
// the base (its short SHA), in a review round that sends it to the worker. crew
// catch-up writes it beside the round's record, ConflictReported reads it back,
// and the worker ticks it once it has merged the base in.
const conflictsWith = "Conflicts with " // - [ ] Conflicts with <base> at <sha>

// ciHead is the head commit an item's text reports red CI on, when it's of
// that kind.
func ciHead(item, kind string) (string, bool) {
	rest, ok := strings.CutPrefix(item, kind)
	if !ok {
		return "", false
	}
	head, _, _ := strings.Cut(rest, " ")
	return strings.TrimSuffix(head, ":"), true
}

// checklistItem is the text of a checklist item, "- [ ] …" or "- [x] …".
func checklistItem(l string) (string, bool) {
	rest, ok := strings.CutPrefix(l, "- [")
	if !ok || len(rest) < 3 || rest[1:3] != "] " {
		return "", false
	}
	return rest[3:], true
}

// CIReported: red CI on head was sent to the worker in a review round, or put
// to the user as a question, whether it's open or settled.
func (t Task) CIReported(head string) (bool, error) {
	if slices.Contains(t.CIFailures(), head) {
		return true, nil
	}
	questions, err := t.Questions()
	return slices.ContainsFunc(ofKind(questions, QuestionRedCI), func(q Item) bool { return q.Question().Head == head }), err
}
