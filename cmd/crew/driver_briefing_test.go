package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// briefedTask is a task file with every section a brief has. Only the lines its
// Goal quotes are the user's.
const briefedTask = `# Make search fast

## Goal
> "Search takes four seconds.
>
> Make it <!-- much --> faster."
(Isaac, 2026-12-18)

He added later:

> "And keep the filters."

Objective: search answers in under 50ms.

## Context
- The lead's context.

## Acceptance criteria
- The lead's gate.

## Decisions
- 2026-12-19 — Typed by hand (user)

## Log
- 2026-12-19 10:00 the worker's log
`

// withText puts text in the task file, under its front matter.
func withText(t *testing.T, task Task, text string) {
	t.Helper()
	front, _, _ := strings.Cut(strings.Join(task.lines(), "\n"), "\n---\n")
	if err := task.writeLines(strings.Split(front+"\n---\n"+text, "\n")); err != nil {
		t.Fatal(err)
	}
}

// returnedCall records a call of step that returned result, with the step.
func returnedCall(t *testing.T, task Task, step worker.Step, result any) {
	t.Helper()
	b, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	stepped := add(t, task, Record{Payload: &Stepped{Step: step.Name(), Move: "dispatch"}})
	called := add(t, task, Record{Payload: &Called{Step: stepped.ID, Session: "s", Host: "here"}})
	add(t, task, Record{Payload: &CallEnded{Call: called.ID, Outcome: callReturned, Result: b}})
}

// The whole briefing of a first review, and of a later one that starts from the
// last reviewed head, with GitHub out of reach.
func TestReviewBriefing(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.gh.Down = true
	f.setting(t, "PR_CONVENTIONS=repo") // the PR's body has no Evidence list
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	task, wt := f.task(t), gitRepo{t, f.worktree()}
	withText(t, task, briefedTask)
	decide := func(at, call, text string) {
		add(t, task, Record{At: localTime(t, at), Payload: &Decided{Text: text, Call: call}})
	}
	decide("2026-12-19 09:00", "user", "Cache per user")
	decide("2026-12-19 09:00", "lead", "Use Redis")
	decide("2026-12-19 09:00", "worker", "Split the reader out")
	returnedCall(t, task, worker.OpeningPR{}, worker.Return[worker.PRText]{Result: &worker.PRText{Title: "Cache search results"}})
	add(t, task, Record{Payload: &PRBody{Text: "Search is slow.\n\n## Risk\n\nMedium."}})
	fork := wt.git("rev-parse", "HEAD")
	first := wt.commit("Add a cache\n\n# Why\n\nIt was slow.")

	briefing := func() string {
		t.Helper()
		r, err := nextReviewRange(task)
		if err != nil {
			t.Fatal(err)
		}
		got, err := reviewBriefing(p, task, r, task.Worktree())
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// Both reviews' briefings, but for the lines that differ.
	want := func(change, newCommits, said, commits string) string {
		return "Code review\n\n" +
			"## Scope\n\n" +
			"- The review root: `" + f.worktree() + "`\n" +
			"- The change: " + change + "\n" +
			"- The new commits: " + newCommits + "\n" +
			"- The working tree is clean, so only the commits are in scope.\n\n" +
			"## How to verify\n\n" +
			"Look in the repo's AGENTS.md (or CLAUDE.md), at the review root, for the test, lint and run commands.\n\n" +
			"## Hard constraints\n\nNone recorded.\n\n" +
			"## Stated intent\n\n" +
			"### The user's request\n\n" +
			"> \"Search takes four seconds.\n>\n> Make it <!-- much --> faster.\"\n\n> \"And keep the filters.\"\n\n" +
			"### The user's decisions\n\n" + said + "\n\n" +
			"### Pull request\n\nFrom crew's records, which may differ from what GitHub shows.\n\nTitle: Cache search results\n\n" + attribution + "\n\nSearch is slow.\n\n#### Risk\n\nMedium.\n\n" +
			"### Commits\n\n" + commits + "\n"
	}
	check := func(want string) {
		t.Helper()
		if got := briefing(); got != want {
			t.Errorf("briefing:\n%s\nwant:\n%s", got, want)
		}
	}

	check(want(
		fmt.Sprintf("`%s..HEAD`, 1 commit from the fork point `%s` on `main` to HEAD, `%s`.", fork, fork, first),
		"this review reads the whole change, so they are the change.",
		"- 2026-12-19 — Cache per user (user)",
		"----- "+first+"\nAdd a cache\n\n#### Why\n\nIt was slow."))

	add(t, task, Record{At: localTime(t, "2026-12-20 12:00"), Payload: &AutomatedReview{Number: 1, Fork: fork, From: fork, Head: first, Reviewers: []string{reviewerClaude}}})
	decide("2026-12-20 15:00", "user", "Cache per team\n## Why\nPeople share.") // on the day of the review
	note := add(t, task, Record{Payload: &FollowedUp{Note: testNote}})
	recordRounds(t, task,
		testRound{"2026-12-20 16:00", Round{Number: 1, Comments: []UserComment{
			{Kind: reviewSummary, ID: "5", State: "changes_requested"},
			{Kind: inlineComment, ID: "6", Path: "a.go", Line: 3, Text: "Why?\n\n## Really"},
			convo("7", "Name it Results.")}}},
		testRound{"2026-12-20 17:00", Round{Number: 2, ReviewRequests: []string{"comment 8"}}},
		testRound{"2026-12-20 18:00", Round{Number: 3, Comments: []UserComment{{Kind: leadNote, ID: "1", Text: "Ship it soon."}}}},
		testRound{"2026-12-20 19:00", Round{Number: 4, Notes: []string{note.ID}}})
	second := wt.commit("Cache per team")
	third := wt.commit("Name it Results\n\n## Note\n\nAsked for in review.")

	check(want(
		fmt.Sprintf("`%s..HEAD`, 3 commits from the fork point `%s` on `main` to HEAD, `%s`.", fork, fork, third),
		fmt.Sprintf("`%s..HEAD`, 2 commits since the head of review 1.", first),
		"- 2026-12-19 — Cache per user (user)\n- 2026-12-20 — Cache per team\n  #### Why\n  People share. (user)\n\n"+
			"### The user's review comments\n\n"+
			"#### Round 1\n\n> Why?\n> \n> ## Really\n\n> Name it Results.\n\n"+
			"#### Round 3\n\n> Ship it soon.",
		"----- "+third+"\nName it Results\n\n#### Note\n\nAsked for in review.\n\n----- "+second+"\nCache per team"))
}

// A part crew has no record of is said to be missing, and the lead's objective
// never stands in for the user's words.
func TestReviewBriefingSaysWhatIsNotRecorded(t *testing.T) {
	f := newTestCrew(t, "git")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	task := f.task(t)
	withText(t, task, "## Goal\nObjective: search answers in under 50ms.\n\n## Log\n")
	head := gitRepo{t, f.worktree()}.commit("Add a cache")
	r, err := nextReviewRange(task)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reviewBriefing(p, task, r, task.Worktree())
	if err != nil {
		t.Fatal(err)
	}
	_, intent, _ := strings.Cut(got, "## Stated intent\n\n")
	want := "### The user's request\n\nNot recorded: the task quotes no words of the user's.\n\n" +
		"### Pull request\n\nFrom crew's records, which may differ from what GitHub shows.\n\nThe PR's title isn't recorded.\n\nThe PR's body isn't recorded.\n\n" +
		"### Commits\n\n----- " + head + "\nAdd a cache\n"
	if intent != want {
		t.Errorf("stated intent:\n%s\nwant:\n%s", intent, want)
	}
}

func TestPRTitle(t *testing.T) {
	titled := func(title string) worker.Return[worker.PRText] {
		return worker.Return[worker.PRText]{Result: &worker.PRText{Title: title}}
	}
	asked := worker.Return[worker.PRText]{Question: "Which title?"}
	for name, c := range map[string]struct {
		calls func(t *testing.T, task Task)
		title string
		ok    bool
	}{
		"the call that opened the PR": {
			calls: func(t *testing.T, task Task) {
				returnedCall(t, task, worker.OpeningPR{}, titled("Cache search"))
				returnedCall(t, task, worker.Observing{}, worker.Return[worker.Observed]{Result: &worker.Observed{}})
			},
			title: "Cache search", ok: true,
		},
		"one that asked a question first": {
			calls: func(t *testing.T, task Task) {
				returnedCall(t, task, worker.OpeningPR{}, asked)
				returnedCall(t, task, worker.OpeningPR{}, titled("Cache search"))
			},
			title: "Cache search", ok: true,
		},
		"one timed ahead that asked, before it": {
			calls: func(t *testing.T, task Task) {
				returnedCall(t, task, worker.OpeningPR{}, asked)
				dateAhead(t, task, time.Hour, endedCall)
				returnedCall(t, task, worker.OpeningPR{}, titled("Cache search"))
			},
			title: "Cache search", ok: true,
		},
		"one that has only asked": {
			calls: func(t *testing.T, task Task) { returnedCall(t, task, worker.OpeningPR{}, asked) },
		},
		"a PR no call opened": {calls: func(*testing.T, Task) {}},
	} {
		t.Run(name, func(t *testing.T) {
			task := learnTask(t, "")
			c.calls(t, task)
			records, err := task.Records()
			if err != nil {
				t.Fatal(err)
			}
			if title, ok := prTitle(records); title != c.title || ok != c.ok {
				t.Errorf("title %q, %v; want %q, %v", title, ok, c.title, c.ok)
			}
		})
	}
}

func TestDemoteHeadings(t *testing.T) {
	text := "# One\n## Two\n  ## Indented\n##\n### Three\n#4 is an issue\nnot # one\n```\n# a comment\n```"
	want := "#### One\n#### Two\n  #### Indented\n####\n### Three\n#4 is an issue\nnot # one\n```\n#### a comment\n```"
	if got := demoteHeadings(text); got != want {
		t.Errorf("demoted to:\n%s\nwant:\n%s", got, want)
	}
}
