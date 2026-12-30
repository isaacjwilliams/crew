package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/invopop/jsonschema"
)

// Return is what every call gives back: its step's result, or a question that
// stops the task until someone answers it. Exactly one is to be set. The
// schema can't say so, so ParseReturn checks it.
type Return[R any] struct {
	Result   *R     `json:"result,omitempty"`
	Question string `json:"question,omitempty"` // with its options and a recommendation
}

// ParseReturn reads what a call returned. A return it refuses still comes with
// the error, read as far as it goes, so the caller can check the rest of it and
// give every reason at once.
func ParseReturn[R any](b []byte) (Return[R], error) {
	var r Return[R]
	if err := decode(b, &r); err != nil {
		return r, fmt.Errorf("it isn't what the step asks for: %w", err)
	}
	switch asked := strings.TrimSpace(r.Question) != ""; {
	case r.Result != nil && asked:
		return r, errors.New("it holds both a result and a question")
	case r.Result == nil && !asked:
		return r, errors.New("it holds neither a result nor a question")
	}
	return r, nil
}

// ParseCodexReport reads Codex's final message. No one else checks that Codex
// kept to CodexSchema, so a field that's missing or null is refused, not read as
// empty: a broken report could pass for a review that found nothing. Whether
// crew knows each severity is for its caller to check.
func ParseCodexReport(b []byte) (CodexReport, error) {
	var r CodexReport
	if err := decode(b, &r); err != nil {
		return r, err
	}
	if r.Findings == nil {
		return r, errors.New("it has no list of findings")
	}
	// Written out again, r holds every field, so one that differs from the message
	// is one the message left out or gave as null.
	var gave, holds any
	again, err := json.Marshal(r)
	if err := errors.Join(err, json.Unmarshal(b, &gave), json.Unmarshal(again, &holds)); err != nil {
		return r, err
	}
	if !reflect.DeepEqual(gave, holds) {
		return r, errors.New("it leaves out a field, or gives one as null")
	}
	return r, nil
}

// A Commit is a commit a result names, which the agent must give in full.
// crew checks that it is, and that the task's branch here holds it. Commits finds a result's
// commits by this type, so every field that names a commit is a Commit: one
// typed as a plain string would go unchecked.
type Commit string

// Commits are the commits the result names, in any of its fields, however
// deep: each value of type Commit that commitsIn finds.
func (r Return[R]) Commits() []Commit {
	if r.Result == nil {
		return nil
	}
	return commitsIn(reflect.ValueOf(*r.Result))
}

func commitsIn(v reflect.Value) []Commit {
	if c, ok := v.Interface().(Commit); ok {
		return []Commit{c}
	}
	var commits []Commit
	switch v.Kind() {
	case reflect.Struct:
		for _, field := range v.Fields() {
			commits = append(commits, commitsIn(field)...)
		}
	case reflect.Slice:
		for i := range v.Len() {
			commits = append(commits, commitsIn(v.Index(i))...)
		}
	case reflect.Pointer:
		if !v.IsNil() {
			commits = commitsIn(v.Elem())
		}
	}
	return commits
}

// Schema is the JSON Schema a call whose result is an R is held to: its
// Return[R], in the shape agent.Spec.Schema asks for.
//
// The fields of R without omitempty are required, and no object may have a
// field its type doesn't, so a result can't leave out what crew decides from.
// A field with an enum takes only its words: the agent is told of any other
// within its turn.
// It's made afresh for each call, which is cheap beside the call itself.
func Schema[R any]() []byte { return schemaOf(new(Return[R])) }

// CodexSchema is the JSON Schema Codex's final message is held to. Codex takes
// none that leaves a field of an object out of its required ones, so the
// message is a bare CodexReport: Return's fields are each left out at times.
func CodexSchema() []byte { return schemaOf(new(CodexReport)) }

// JudgementSchema is the JSON Schema the evidence judge's answer is held to: a bare
// Judgement, since the judge can't ask a question.
func JudgementSchema() []byte { return schemaOf(new(Judgement)) }

func schemaOf(v any) []byte {
	r := jsonschema.Reflector{DoNotReference: true, Anonymous: true}
	s := r.Reflect(v)
	s.Version = ""
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) // the result types are crew's own, and all marshal
	}
	return b
}

// Results: one type for each step that makes a call, held to its schema. The
// words in a field's enum are those crew records there (automated_reviews.go in
// package main, whose TestWorkerSchemasTakeCrewsWords fails when the two differ).
type (
	Implemented struct {
		Head Commit `json:"head"` // the branch's head when the worker returned
		// Exactly one of Pinned and NoPin is given.
		Pinned  *Pinned `json:"pinned,omitempty"`
		NoPin   string  `json:"no_pin,omitempty"` // why no commit pins the change's behaviour
		Proven  *Proven `json:"proven,omitempty"` // a fix task's always
		Purpose string  `json:"purpose"`          // what the change is for, in a sentence: all the observer is told of it
		Summary string  `json:"summary"`          // what changed, for whoever reads the branch next
	}
	// Pinned is the commit whose tests pin the behaviour a change touches,
	// before the change.
	Pinned struct {
		Commit Commit `json:"commit"`
		What   string `json:"what"`
	}
	// Proven is a defect's proof: the commit whose test fails on it, then the
	// one that fixes it.
	Proven struct {
		Test Commit `json:"test"`
		Fix  Commit `json:"fix"`
	}
	Exhaled struct {
		Raised int    `json:"raised" jsonschema:"minimum=0"` // the changes /simplify made, each a finding
		Taken  int    `json:"taken" jsonschema:"minimum=0"`  // how many of them the worker kept
		Kept   string `json:"kept"`                          // what it kept and what it reverted
	}
	Observed struct {
		Findings []string `json:"findings"` // none: nothing wrong
	}
	// Addressed is what was done about the observer's findings, or the security
	// review's. It names each finding once, by its number in the list its prompt
	// gives, from 1.
	Addressed struct {
		Taken    []Taken    `json:"taken"`
		Declined []Declined `json:"declined"`
	}
	// SecurityAddressed is Addressed for the security review, which may run with the
	// PR open.
	SecurityAddressed struct {
		Addressed
		PRBody string `json:"pr_body,omitempty"` // the open PR's whole new body, when a fix makes something it says untrue
	}
	Taken struct {
		Finding int    `json:"finding"`
		Commit  Commit `json:"commit"` // the one that fixed it, in full
	}
	Declined struct {
		Finding int    `json:"finding"`
		Why     string `json:"why"`
	}
	SecurityReviewed struct {
		Findings []string `json:"findings"` // none: nothing wrong
	}
	Gathered struct {
		Evidence []Evidence `json:"evidence"`          // one for each acceptance criterion whose check was due
		PRBody   string     `json:"pr_body,omitempty"` // the open PR's whole new body, when what it says is no longer true
	}
	Evidence struct {
		Criterion int    `json:"criterion"` // its number, from 1
		Commit    Commit `json:"commit"`    // the commit its check ran on, in full
		Held      bool   `json:"held"`      // its check held, or it's a user check that a user_check record allows
		Ran       bool   `json:"ran"`       // false only for a user check
		Shows     string `json:"shows"`     // what ran and what it showed; or why it can't run, and what to try
	}
	Fixed struct { // what FixingEvidence returns
		Head    Commit `json:"head"`
		Summary string `json:"summary"`
	}
	// PRText is what OpeningPR returns: the PR's title, and what its body is made
	// from. Under crew's own PR conventions, that's the parts crew sets under the
	// template's headings; under the repo's, it's the whole Body.
	PRText struct {
		Title     string `json:"title"`
		Objective string `json:"objective,omitempty"`
		Risk      string `json:"risk,omitempty"`
		Revert    string `json:"revert,omitempty"`
		Notes     string `json:"notes,omitempty"`
		Body      string `json:"body,omitempty"`
	}
	// Report is what a reviewer returns: the findings it wrote, none when it
	// found nothing wrong. crew adds the rest of what Reviewed holds itself.
	Report struct {
		Findings []ReportedFinding `json:"findings"`
	}
	// ReportedFinding is a finding as its reviewer wrote it. Every field is required, so
	// one the reviewer left out isn't read as its zero value.
	ReportedFinding struct {
		Title       string `json:"title"`
		Severity    string `json:"severity" jsonschema:"enum=must fix,enum=should fix,enum=fix later,enum=nitpick"`
		PreExisting bool   `json:"pre_existing"`
		Repeats     string `json:"repeats"` // the earlier finding it's marked a repeat of, as "<review>.<finding>", or ""
		Place       string `json:"place"`   // where it points: a path and line
		Text        string `json:"text"`
	}
	// CodexReport is what Codex returns. Codex can't ask a question, so it says
	// here what kept it from reviewing.
	CodexReport struct {
		Report
		CouldNotReview string `json:"could_not_review"` // "" when it reviewed
	}
	// Judgement is the evidence judge's answer: whether a check has to run again
	// after a change to the branch. The reason comes first, since the judge writes
	// the fields in order and decides best from a reason it has worked out.
	Judgement struct {
		Reason   string `json:"reason"`
		Decision string `json:"decision" jsonschema:"enum=SKIP,enum=RERUN"`
	}
	// Reviewed is what Reviewing's reviewers return between them, which crew
	// records before any fix. crew puts it together: no agent returns it.
	Reviewed struct {
		From Commit `json:"from"` // the commits the reviewers read, in full
		Head Commit `json:"head"`
		Fork Commit `json:"fork"`
		// Reviewers are those that ran, and Failed those of them that didn't report.
		Reviewers []string   `json:"reviewers"`
		Failed    []string   `json:"failed,omitempty"`
		CodexRuns []CodexRun `json:"codex_runs,omitempty"` // each run of Codex the review took, whichever driver made it, in order
		Findings  []Finding  `json:"findings"`             // in the order the review numbers them; none: nothing wrong
	}
	// CodexRun is one run of Codex. It's no agent call, so no call_ended record
	// says what it cost.
	CodexRun struct {
		Cost   string `json:"cost"`             // its tokens, time, model and effort; what crew couldn't read is "not reported", with why
		Failed string `json:"failed,omitempty"` // why its report wasn't taken, or "" when it was
	}
	// Finding is a finding, with the reviewer that raised it.
	Finding struct {
		Reviewer string `json:"reviewer"`
		ReportedFinding
	}
	// ReviewAddressed is what AddressingReview returns: the author's verdict and
	// the outcome of each finding. Between them, Outcomes and OtherCommits name every
	// commit made since the review.
	ReviewAddressed struct {
		Outcomes     []Outcome     `json:"outcomes"`
		OtherCommits []OtherCommit `json:"other_commits,omitempty"`
		PRBody       string        `json:"pr_body,omitempty"`   // the PR's whole new body, when an outcome is in_description or a fix makes something it says untrue
		Diagnosis    string        `json:"diagnosis,omitempty"` // why review didn't settle, when the pass ends out of budget
	}
	// OtherCommit is a commit made since the review that fixes none of its findings.
	OtherCommit struct {
		Commit Commit `json:"commit"`
		Why    string `json:"why"` // what it's for, or that a later commit undid it
	}
	Outcome struct {
		Finding int `json:"finding"` // its number in the review, from 1
		// SameAs is the number of an earlier finding of the review that this one is one
		// defect with, or 0. "How matched findings agree" in
		// plans/worker-state-machine.md says what the two must then share.
		SameAs int `json:"same_as,omitempty"`

		Verdict string `json:"verdict" jsonschema:"enum=agree,enum=disagree,enum=uncertain"`
		// Severity is what the author holds the finding at, once it has judged it.
		Severity string `json:"severity" jsonschema:"enum=must fix,enum=should fix,enum=fix later,enum=nitpick,enum=disputed,enum=uncertain"`

		Flipped     bool `json:"flipped"`      // whether the author keeps its flipped label; every label is required, so none is dropped by being left out
		PreExisting bool `json:"pre_existing"` // whether the author keeps its pre-existing label
		Repeat      bool `json:"repeat"`       // whether the author keeps its mark as a repeat of an earlier finding

		// Never withdrawn or not a defect, which go with no severity above.
		Kind string `json:"kind" jsonschema:"enum=fixed,enum=proposal,enum=recorded,enum=left for the user"`
		Handling
	}
	// A Handling is what was done about a finding, beside the outcome's kind.
	// The outcome record holds it as it was returned. A field that doesn't apply
	// is left out.
	Handling struct {
		// Of a finding left for the user: the earlier review it's still open from, when
		// it repeats one left for the user there.
		StillOpenFrom int `json:"still_open_from,omitempty"`

		// Of a fixed one.
		Commits       []Commit   `json:"commits,omitempty"`        // every commit that fixed it
		InTests       bool       `json:"in_tests,omitempty"`       // whether fixing it changed tests alone, whatever else those commits hold
		InDescription bool       `json:"in_description,omitempty"` // whether the PR's description was fixed, which no commit holds
		Instances     int        `json:"instances,omitempty"`      // how many instances of it were fixed, when it's more than one
		LeftUndone    LeftUndone `json:"left_undone,omitzero"`     // what the fix left undone

		Proposal string `json:"proposal,omitempty"` // the file name of the proposal it became

		Why      string   `json:"why,omitempty"` // why it's left for the user, when neither its severity nor StillOpenFrom says it, or why a proposal's fix is large
		Approach Approach `json:"approach,omitzero"`
	}
	// LeftUndone is what a fix left undone, and where that went: to a proposal, or
	// to the user when it names none.
	LeftUndone struct {
		Proposal string `json:"proposal,omitempty"` // its file name
		Why      string `json:"why"`                // what's left, or why its fix is large
	}
	// An Approach is what the author decided about a mechanism an earlier fix
	// of the pass added, once a finding was a new hole in it.
	Approach struct {
		Decided string `json:"decided" jsonschema:"enum=kept,enum=changed"`
		Why     string `json:"why"` // why it's kept, or what it changed to
	}
	Answered struct {
		Replies     []Reply        `json:"replies"`
		Decided     []Decided      `json:"decided,omitempty"`      // what a comment decides about findings not wholly fixed
		CheckAgain  []int          `json:"check_again,omitempty"`  // the criteria, from 1, whose checks a comment asks to run again
		Split       *ProposedSplit `json:"split,omitempty"`        // pieces proposed because a comment asked for a split
		SplitChosen string         `json:"split_chosen,omitempty"` // the comment that takes the pieces proposed last, named as a Reply names it
		PRBody      string         `json:"pr_body,omitempty"`      // the PR's whole new body, when a comment asks for a change to it or one made here makes something it says untrue
	}
	// A ProposedSplit is a split plan that answers a comment, which it names as a
	// Reply does.
	ProposedSplit struct {
		Comment string `json:"comment"`
		SplitPlan
	}
	Reply struct {
		Comment string `json:"comment"` // the comment's kind and ID, "review 7" say: a review and a comment can share an ID
		Text    string `json:"text"`
		// Commits are the commits that settled the comment, which crew shows under
		// Text. It checks that the branch holds each, as it does every Commit in a
		// return. It wouldn't check one named in Text.
		Commits []Commit `json:"commits,omitempty"`
	}
	Decided struct {
		Finding string `json:"finding"` // N.k
		// Either the decision, or Undone to take back one the user didn't make.
		Decision string `json:"decision,omitempty"`
		Undone   bool   `json:"undone,omitempty"`
	}
	CIExplained struct {
		Commits []RedCommit `json:"commits"`           // each commit CI is red on, once
		PRBody  string      `json:"pr_body,omitempty"` // the PR's whole new body, when the fix makes something it says untrue
	}
	RedCommit struct {
		Commit       string `json:"commit"` // its short SHA
		BranchCaused bool   `json:"branch_caused"`
		BaseFails    bool   `json:"base_fails"` // the base branch is red the same way
		Why          string `json:"why"`
		Done         string `json:"done"`
	}
	Resolved struct {
		Head   Commit `json:"head"`
		PRBody string `json:"pr_body,omitempty"` // the open PR's whole new body, when settling the conflict makes something it says untrue
	}
	// ResolutionJudged is what JudgingResolution returns, which crew posts on
	// the PR. NeedsReview picks the move, unless the branch changed meanwhile.
	ResolutionJudged struct {
		Conflicts   string `json:"conflicts"` // what conflicted: each file, and what each side did there
		Settled     string `json:"settled"`   // how each conflict was settled, and anything added besides
		NeedsReview bool   `json:"needs_review"`
		Why         string `json:"why"`
	}
	// EvidenceShortened is what ShorteningEvidence returns: shorter words for as much of
	// the evidence as it takes for the rest to fit the PR's body.
	EvidenceShortened struct {
		Evidence []ShorterEvidence `json:"evidence"`
	}
	ShorterEvidence struct {
		Criterion int    `json:"criterion"` // its place in the brief, from 1
		Shows     string `json:"shows"`     // what the PR says instead of what's on record
	}
	// SplitChoice answers whether to split a branch past MAX_PR_LINES.
	SplitChoice string

	// SplitPlan proposes smaller pieces for a branch, with what someone needs to
	// decide on them without opening it.
	SplitPlan struct {
		InTheWay   string      `json:"in_the_way"` // what made the branch too big
		Pieces     []Piece     `json:"pieces"`     // in the order they build on each other
		Recommends SplitChoice `json:"recommends" jsonschema:"enum=split,enum=review"`
	}
	Piece struct {
		Title    string   `json:"title"`
		Gives    string   `json:"gives"`     // what a person gets from it
		Commits  []Commit `json:"commits"`   // two pieces may each take a part of one
		Takes    string   `json:"takes"`     // the paths, and the parts of its commits, it carries over
		ToWrite  string   `json:"to_write"`  // "" when nothing is
		BuildsOn string   `json:"builds_on"` // an earlier piece's title, or ""
		WhyClean string   `json:"why_clean"` // why its review should come back clean
	}
	Concluded struct {
		Conclusion string `json:"conclusion"`
	}
)

const (
	ChoseSplit  SplitChoice = "split"  // split it into the pieces proposed
	ChoseReview SplitChoice = "review" // review it as it is
)
