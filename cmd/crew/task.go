package main

// A task's file, read through Task: its front-matter keys, and the facts its
// records hold about what it has learned and concluded.

import (
	"fmt"
	"path/filepath"
	"strconv"
)

// models are the models a task's worker can run on, by Claude Code's aliases. A
// task without one runs on the session's default.
var models = []string{"opus", "sonnet", "haiku"}

// efforts are Claude Code's effort levels, which a task's worker can run at. A
// task without one runs at the user's own setting.
var efforts = []string{"low", "medium", "high", "xhigh", "max"}

type Task struct{ Doc }

func (t Task) Status() Status    { return Status(t.Get("status")) }
func (t Task) Project() string   { return t.Get("project") }
func (t Task) Branch() string    { return t.Get("branch") }
func (t Task) Base() string      { return t.Get("base") }
func (t Task) PR() string        { return t.Get("pr") }
func (t Task) Worktree() string  { return t.Get("worktree") }
func (t Task) WorkerJob() string { return t.Get("worker_job") }
func (t Task) Goal() string      { return t.Get("goal") }
func (t Task) Risk() Risk        { return Risk(t.Get("risk")) }
func (t Task) Model() string     { return t.Get("model") }
func (t Task) Effort() string    { return t.Get("effort") }

// autoReviewOff, as a task's auto_review, turns its automated review off, while
// the task isn't high risk: a high-risk PR is always reviewed. It's the only
// value, since a task without one gets the project's AUTO_REVIEWS.
const autoReviewOff = "no"

// AutomatedReviewOff: the lead turned the task's automated review off, and the
// task isn't high risk.
func (t Task) AutomatedReviewOff() bool {
	return t.Get("auto_review") == autoReviewOff && t.Risk() != RiskHigh
}

// AutoReviews is how many automated reviews a pass on the task may run, given
// the project's AUTO_REVIEWS.
func (t Task) AutoReviews(project string) string {
	if t.AutomatedReviewOff() {
		return "0"
	}
	return project
}

// prePRReviewOff, as a task's pre_pr_review, turns its pre-PR passes off, while
// the task isn't high risk.
const prePRReviewOff = "no"

// PrePRReviewOff: the lead turned the task's pre-PR passes (the worker's
// /simplify and casual observer) off, and the task isn't high risk.
func (t Task) PrePRReviewOff() bool {
	return t.Get("pre_pr_review") == prePRReviewOff && t.Risk() != RiskHigh
}

// PrePRReview is whether the worker runs its pre-PR passes: "yes" or "no".
func (t Task) PrePRReview() string {
	if t.PrePRReviewOff() {
		return prePRReviewOff
	}
	return "yes"
}

// StillToLearn are the task's still-to-learn items, from its records alone, in
// the order they were added: each to_learn record with the learned records that
// answer it. crew ready refuses a draft while one is open.
func (t Task) StillToLearn() ([]Item, error) {
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	return learnItems(records), nil
}

// learnItems are the still-to-learn items records add, with their answers.
func learnItems(records []Record) []Item {
	return items(records, kindToLearn)
}

// Answers is the item still to learn, of the draft a spike informs, that the
// spike was opened to answer, and false when it answers none: it informs no
// draft, or crew opened it before it kept that tie.
func (t Task) Answers() (Item, bool, error) {
	d := t.Get("informs")
	if d == "" {
		return Item{}, false, nil
	}
	draft := Task{Doc{filepath.Join(filepath.Dir(t.Path), d+".md")}}
	items, err := draft.StillToLearn()
	if err != nil {
		return Item{}, false, fmt.Errorf("can't read which of %s's items %s answers: %w", d, t.ID(), err)
	}
	i, ok := answeredBy(items, t)
	return i, ok, nil
}

// Conclusion is a spike's conclusion, from its records alone: the last one
// crew conclude recorded, or "" before it records one.
func (t Task) Conclusion() (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", fmt.Errorf("can't read %s's conclusion: %w", t.ID(), err)
	}
	if r, ok := newest(records, concluded); ok {
		return r.Concluded().Conclusion, nil
	}
	return "", nil
}

func concluded(r Record) bool { return r.Concluded() != nil }

// newest is the last record made of those is picks, if there is one: where a
// later record replaces an earlier one, it's the one that stands. A merge of
// two clones' records may put a later one first, so it goes by when each was
// made. That's to the second, and on a tie the later line wins. The driver's
// records don't go by their times: lastDriverRecord finds the last of those.
func newest(records []Record, is func(Record) bool) (last Record, ok bool) {
	for _, r := range records {
		if is(r) && !r.At.Before(last.At) {
			last, ok = r, true
		}
	}
	return last, ok
}

// Priority orders crew tick's dispatch of the ready tasks it dispatches (a
// running goal's, and those whose go-ahead is met): higher goes first. A task
// without one has priority 0.
func (t Task) Priority() (int, error) {
	v := t.Get("priority")
	n, ok := parsePriority(v)
	if !ok {
		return 0, fmt.Errorf("%s: priority '%s' isn't a whole number", t.ID(), v)
	}
	return n, nil
}

// parsePriority reads a task's priority: a whole number, negative to push a task
// back, or empty for 0.
func parsePriority(s string) (int, bool) {
	if s == "" {
		return 0, true
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// PRNumber is the number at the end of the task's PR URL.
func (t Task) PRNumber() string {
	_, n := splitLast(t.PR())
	return n
}

// Dispatched: crew records a worker or a worktree for it.
func (t Task) Dispatched() bool { return t.WorkerJob() != "" || t.Worktree() != "" }

// HasOpenPR: the task is in flight and has a PR that wasn't closed unmerged.
// crew sync leaves the status of a task whose PR was closed as it was.
func (t Task) HasOpenPR() bool {
	return t.PR() != "" && t.Status().InFlight() && t.Get("pr_state") != "closed"
}
