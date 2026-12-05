package main

// The lines crew writes into a review round to send the worker red CI or a
// conflict with the base, and how crew migrate reads lines like them back from
// the task files crew wrote before it recorded what they say. crew decides from
// the records alone (round_reports.go): the lines are the worker's to read and
// tick.

import "strings"

// The line that reports red CI on a PR's head commit (its short SHA) in a
// review round, which sends it to the worker: crew ci-fix's round writes it
// from its record, and the worker ticks it, so the code and the prompts must
// agree on its wording. Past MAX_CI_FIXES, red CI is a question for the user
// instead, whose record names the head.
const ciFailedOn = "CI failed on " // - [ ] CI failed on <sha>: <check>, <check>

// The line that reports a PR's conflict with its base branch, at a commit of
// the base (its short SHA), in a review round that sends it to the worker:
// crew catch-up's round writes it from its record, and the worker ticks it
// once it has merged the base in.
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

// ciLineHead is the head commit a line reports red CI on, when it's a
// checklist item of that kind, checked or not.
func ciLineHead(l, kind string) (string, bool) {
	item, ok := checklistItem(l)
	if !ok {
		return "", false
	}
	return ciHead(item, kind)
}

// checklistItem is the text of a checklist item, "- [ ] …" or "- [x] …".
func checklistItem(l string) (string, bool) {
	rest, ok := strings.CutPrefix(l, "- [")
	if !ok || len(rest) < 3 || rest[1:3] != "] " {
		return "", false
	}
	return rest[3:], true
}
