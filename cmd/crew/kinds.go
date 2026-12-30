package main

// A task's kind (build, spike, fix or refine), and what each kind asks of its
// brief and its hand-over.

import (
	"fmt"
	"strings"
)

// A task's kind: what it makes, which decides what its brief needs and what its
// hand-over checks. A build makes a PR; a spike tries a path on a branch nobody
// merges, and makes a report. A fix is a build that mends a defect live in
// production, and names the task that caused it and the check that missed it. A
// refine is any other change to existing work, with a build's rules, so that a
// fix means only a defect in production.
type Kind string

const (
	KindBuild  Kind = "build"
	KindSpike  Kind = "spike"
	KindFix    Kind = "fix"
	KindRefine Kind = "refine"
)

// kindRules is what a kind asks of its task. Commands ask the task's rules and
// never the kind's name.
type kindRules struct {
	kind  Kind
	means string // what crew help says of it
	// brief is the sections crew ready needs filled in, and design the ones it
	// needs empty, since how to meet the objective is the worker's call. keys are
	// the front-matter keys it needs set besides a risk tier, each to a value
	// crew set takes.
	brief  []string
	design []string
	keys   []string
	// pr: the kind makes a PR, so its branch is pushed for the user to review,
	// and it needs a risk tier (the look its PR needs). Only such a kind takes
	// part in stacks: a restack pushes the branch, and a task stacked on
	// another needs that branch on origin. A kind that makes no PR keeps its
	// branch local and throws it away.
	pr bool
	// link is the front-matter key that ties the task to another, or nothing when
	// the kind takes none; crew new sets it from the flag of the same name
	// (--informs, --fixes). linkTo is the status that other task must have, and
	// linkUnknown lets the link be "unknown" instead, for a task that can't be
	// traced.
	link        string
	linkTo      Status
	linkUnknown bool
	// handOver is what crew hand-over checks (handOverPR, handOverReport, in
	// cmd_new.go): it reads what the checks need from outside the ledger, before
	// crew takes the lock, and returns the checks to make with the lock held.
	// handedOver is the status it moves the task to.
	handOver   func(*Crew, Task) (func() error, error)
	handedOver Status
}

// buildBrief is the sections a build's brief needs, and a fix's and a refine's:
// the objective, the gates that show it's met, and the lead's size estimate.
var buildBrief = []string{"## Goal", "## Acceptance criteria", "## Size"}

// buildDesign is the sections a build's brief leaves empty, and a fix's and a
// refine's: how to meet the objective is the worker's call. The template keeps
// a Plan only because a spike's brief needs one.
var buildDesign = []string{"## Structure", "## Plan", "## Constraints and conventions"}

// kinds are the kinds of task, build first.
var kinds = []kindRules{
	{
		kind:       KindBuild,
		means:      "a PR for new work",
		brief:      buildBrief,
		design:     buildDesign,
		pr:         true,
		handOver:   handOverPR,
		handedOver: PROpen,
	},
	{
		kind:       KindSpike,
		means:      "a report on a path tried on a branch nobody\nmerges",
		brief:      []string{"## Goal", "## Plan", "## Acceptance criteria"},
		link:       "informs",
		linkTo:     Draft,
		handOver:   handOverReport,
		handedOver: Done,
	},
	{
		// A spike needn't inform a draft, but a fix is ready only once it names
		// the task it fixes, so fixes is one of its keys as well as its link.
		kind:        KindFix,
		means:       "a PR mending a defect live in production;\nneeds fixes and missed_by",
		brief:       buildBrief,
		design:      buildDesign,
		pr:          true,
		keys:        []string{"fixes", "missed_by"},
		link:        "fixes",
		linkTo:      Merged,
		linkUnknown: true,
		handOver:    handOverPR,
		handedOver:  PROpen,
	},
	{
		kind:       KindRefine,
		means:      "a PR changing existing work any other way",
		brief:      buildBrief,
		design:     buildDesign,
		pr:         true,
		handOver:   handOverPR,
		handedOver: PROpen,
	},
}

// Valid: crew knows the kind.
func (k Kind) Valid() bool {
	_, ok := k.rules()
	return ok
}

// rules are what the kind asks, and whether crew knows it.
func (k Kind) rules() (kindRules, bool) {
	for _, r := range kinds {
		if r.kind == k {
			return r, true
		}
	}
	return kindRules{}, false
}

// linkRules is the kind whose link key is key, and whether there is one.
func linkRules(key string) (kindRules, bool) {
	for _, r := range kinds {
		if r.link != "" && r.link == key {
			return r, true
		}
	}
	return kindRules{}, false
}

// kindNames lists the kinds as a sentence does: "build, spike, fix or refine".
func kindNames() string {
	names := make([]string, len(kinds))
	for i, r := range kinds {
		names[i] = string(r.kind)
	}
	return orList(names)
}

// missedBy are the checks a fix's missed_by can name, the one that should have
// caught the defect, in the order work passes them.
var missedBy = []string{"brief-review", "tests", "pre-pr-review", "security-review", "automated-review", "ci", "user-review"}

// missedByMeans is what crew help says of each.
var missedByMeans = map[string]string{
	"brief-review":     "the review of the brief",
	"tests":            "the tests the task added or ran",
	"pre-pr-review":    "the casual observer, before the PR",
	"security-review":  "the security review of a high-risk task",
	"automated-review": "the automated reviews of the PR",
	"ci":               "the PR's checks",
	"user-review":      "your own review before merging",
}

// Kind is the task's kind. A task without one, made before kinds, is a build.
func (t Task) Kind() Kind {
	if k := Kind(t.Get("kind")); k != "" {
		return k
	}
	return KindBuild
}

// Fixes is the ID of the merged task a fix mends, or "unknown" when nobody
// could trace it.
func (t Task) Fixes() string { return t.Get("fixes") }

// MissedBy is the check that should have caught the defect a fix mends, one of
// missedBy.
func (t Task) MissedBy() string { return t.Get("missed_by") }

// rules are what the task's kind asks, or an error for a kind crew doesn't know.
func (t Task) rules() (kindRules, error) {
	r, ok := t.Kind().rules()
	if !ok {
		return r, fmt.Errorf("%s: kind '%s' isn't %s; fix it with crew set %s kind <kind>", t.ID(), t.Kind(), kindNames(), t.ID())
	}
	return r, nil
}

// DesignInBrief is an error when the brief says how to meet its objective, in
// a section its kind leaves empty. crew ready and crew dispatch both refuse it.
func (t Task) DesignInBrief() error {
	r, err := t.rules()
	if err != nil {
		return err
	}
	var filled []string
	for _, h := range r.design {
		if t.Section(h) != "" {
			filled = append(filled, strings.TrimPrefix(h, "## "))
		}
	}
	if len(filled) == 0 {
		return nil
	}
	return fmt.Errorf("%s's brief still says how to meet its objective, under %s, and that's the worker's call. "+
		"Turn what they're for into gates under Acceptance criteria, facts under Context or lines under Out of scope, "+
		"delete those sections, then run crew ready %s",
		t.ID(), andList(filled), t.ID())
}
