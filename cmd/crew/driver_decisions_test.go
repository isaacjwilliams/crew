package main

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// leftForUser is a finding the worker left for the user, told in fields.
func leftForUser(title string) testFinding {
	return handled(Finding{Severity: SeverityMustFix, Title: title}, OutcomeLeftForUser, worker.Handling{Why: "its fix would cross criterion 2"})
}

// stillOpen is a later review's finding that repeats the one of that name, "1.1"
// say, and stays with the user.
func stillOpen(repeats string) testFinding {
	review, _, _ := strings.Cut(repeats, ".")
	from, err := strconv.Atoi(review)
	if err != nil {
		panic(err)
	}
	return handled(Finding{Severity: SeverityMustFix, Title: "again", Repeats: repeats}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: from})
}

// partlyFixed is a finding whose fix left something undone: for the user, or for
// the proposal when it names one.
func partlyFixed(proposal string) testFinding {
	h := inCommits("abc1234")
	h.LeftUndone = worker.LeftUndone{Proposal: proposal, Why: "a.go:3 fails at the fork point too"}
	return handled(Finding{Severity: SeverityMustFix, Title: "half a leak"}, OutcomeFixed, h)
}

// inWords is a finding whose outcome crew outcome recorded.
func inWords(outcome string) testFinding {
	return testFinding{Finding: Finding{Severity: SeverityShouldFix, Title: "in words"}, outcome: outcome}
}

// deciding is the same decision on each of the findings.
func deciding(decision string, findings ...string) (decided []worker.Decided) {
	for _, f := range findings {
		decided = append(decided, worker.Decided{Finding: f, Decision: decision})
	}
	return decided
}

// decisionsOn are the decisions on record on each finding, oldest first, by the
// finding's name in ids.
func decisionsOn(t *testing.T, task Task, ids map[string]string) map[string][]string {
	t.Helper()
	on := map[string][]string{}
	for _, r := range recordsAfter(t, task, 0) {
		if d := r.UserDecided(); d != nil {
			for name, id := range ids {
				if id == d.Finding {
					on[name] = append(on[name], d.Decision)
				}
			}
		}
	}
	return on
}

func wantDecisions(t *testing.T, task Task, ids map[string]string, want map[string][]string) {
	t.Helper()
	if got := decisionsOn(t, task, ids); !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("the decisions on record are %q, want %q", got, want)
	}
}

// A decision a round's call returns goes on the finding it names and on the others
// of the same defect, and none of them waits on the user any more. Another defect
// waits as it did. A decision goes on record on one line.
func TestARoundsDecisionSettlesItsDefect(t *testing.T) {
	two := []testFinding{leftForUser("a leak"), leftForUser("a race")}
	raisedAgain := leftForUser("a leak")
	raisedAgain.Repeats, raisedAgain.Outcome.Repeat = "1.1", true
	for name, c := range map[string]struct {
		reviews  [][]testFinding
		decides  []string // the findings the return names
		recorded []string // the findings the decision goes on
		waiting  []int    // on the user after the round, in each review
	}{
		"left for the user": {
			reviews: [][]testFinding{two},
			decides: []string{"1.1"}, recorded: []string{"1.1"}, waiting: []int{1}},
		"partly fixed, the rest left": {
			reviews: [][]testFinding{{partlyFixed("")}},
			decides: []string{"1.1"}, recorded: []string{"1.1"}, waiting: []int{0}},
		"partly fixed, the rest proposed": {
			reviews: [][]testFinding{{partlyFixed("013-h.md")}},
			decides: []string{"1.1"}, recorded: []string{"1.1"}, waiting: []int{0}},
		"partly fixed, told in words": {
			reviews: [][]testFinding{{inWords("fixed in abc1234; left for the user: a.go:3")}},
			decides: []string{"1.1"}, recorded: []string{"1.1"}, waiting: []int{0}},
		"set aside": {
			reviews: [][]testFinding{{inWords("not a defect: `a.go:1` checks it")}},
			decides: []string{"1.1"}, recorded: []string{"1.1"}, waiting: []int{0}},
		"left for later": {
			reviews: [][]testFinding{{handled(Finding{Severity: SeverityFixLater, Title: "a slow path"}, OutcomeProposal, worker.Handling{Proposal: "013-h.md", Why: "large"})}},
			decides: []string{"1.1"}, recorded: []string{"1.1"}, waiting: []int{0}},
		"one of two repeated": {
			reviews: [][]testFinding{two, {stillOpen("1.1"), stillOpen("1.2")}},
			decides: []string{"1.1"}, recorded: []string{"1.1", "2.1"}, waiting: []int{1, 1}},
		"named by its repeat": {
			reviews: [][]testFinding{two, {stillOpen("1.1"), stillOpen("1.2")}},
			decides: []string{"2.2"}, recorded: []string{"1.2", "2.2"}, waiting: []int{1, 1}},
		"repeated over two later reviews": {
			reviews: [][]testFinding{two, {stillOpen("1.1")}, {stillOpen("2.1")}},
			decides: []string{"1.1"}, recorded: []string{"1.1", "2.1", "3.1"}, waiting: []int{1, 0, 0}},
		"matched, named by the first": {
			reviews: [][]testFinding{{leftForUser("a leak"), leftForUser("the leak").sameAs(1)}},
			decides: []string{"1.1"}, recorded: []string{"1.1", "1.2"}, waiting: []int{0}},
		"matched, named by the second": {
			reviews: [][]testFinding{{leftForUser("a leak"), leftForUser("the leak").sameAs(1)}},
			decides: []string{"1.2"}, recorded: []string{"1.1", "1.2"}, waiting: []int{0}},
		"a repeat of one wholly fixed": {
			reviews: [][]testFinding{{fixed(SeverityMustFix, "a crash")}, {raisedAgain}},
			decides: []string{"2.1"}, recorded: []string{"2.1"}, waiting: []int{0, 0}},
		"in words, the only one left": {
			reviews: [][]testFinding{{inWords("left for the user: a cost"), inWords("fixed in abc1234")}, {inWords("left for the user: still open from review 1")}},
			decides: []string{"1.1"}, recorded: []string{"1.1", "2.1"}, waiting: []int{0, 0}},
		"in words, one of two left": {
			reviews: [][]testFinding{{inWords("left for the user: a cost"), inWords("left for the user: a risk")}, {inWords("left for the user: still open from review 1")}},
			decides: []string{"1.1"}, recorded: []string{"1.1"}, waiting: []int{1, 1}},
		"in words, both of them named": {
			reviews: [][]testFinding{{inWords("left for the user: a cost"), inWords("left for the user: a risk")}, {inWords("left for the user: still open from review 1")}},
			decides: []string{"1.1", "2.1"}, recorded: []string{"1.1", "2.1"}, waiting: []int{1, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := withUserTask(t)
			var rs testRecords
			ids := rs.raised(t, c.reviews...)
			if err := task.AddRecords(rs...); err != nil {
				t.Fatal(err)
			}
			commented(t, task, 1, convo("5", "Leave it."))

			f.driveTurns(t, task, takingTurns(t, func() string {
				return returning(worker.Answered{Replies: repliesTo("5"), Decided: deciding("leave it,\n as it is", c.decides...)})
			}))

			wantSteps(t, task, "answering 1", "handing-over", "with-user")
			want := map[string][]string{}
			for _, finding := range c.recorded {
				want[finding] = []string{"leave it, as it is"}
			}
			wantDecisions(t, task, ids, want)
			var waiting []int // the last is what crew merge-check counts
			for _, r := range recordedOf(t, task) {
				waiting = append(waiting, r.AwaitingUser())
			}
			if !slices.Equal(waiting, c.waiting) {
				t.Errorf("the findings waiting on the user in each review are %d, want %d", waiting, c.waiting)
			}
		})
	}
}

// decidedPR is commentedPR's, with a review that left finding 1.1 for the user,
// wholly fixed 1.2 and has no outcome for 1.3. It gives the findings' IDs too.
func decidedPR(t *testing.T) (testCrew, Task, map[string]string) {
	t.Helper()
	f, task, _ := commentedPR(t)
	var rs testRecords
	ids := rs.raised(t, []testFinding{leftForUser("a leak"),
		fixed(SeverityMustFix, "a crash"),
		{Finding: Finding{Severity: SeverityMustFix, Title: "a crash"}}})
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	if err := f.commitLedger("a review"); err != nil {
		t.Fatal(err)
	}
	return f, task, ids
}

// decides is a turn that replies to each of commentedPR's comments and decides the
// finding.
func decides(finding, decision string) func() string {
	return func() string {
		return returning(worker.Answered{Replies: repliesToAll(), Decided: deciding(decision, finding)})
	}
}

// A return with a decision crew can't record leaves nothing on record or on the PR,
// not even its other decision. The next call is told why, and its return is the one
// that counts.
func TestADecisionCrewCantRecordRefusesTheReturn(t *testing.T) {
	for name, c := range map[string]struct{ finding, why string }{
		"no such review":  {"4.1", "it decides a finding crew can't find: " + testTask + " has no automated review 4 recorded"},
		"no such finding": {"1.9", "it decides a finding crew can't find: review 1 of " + testTask + " has no finding 9 recorded: it has 3"},
		"no outcome":      {"1.3", "it decides finding 1.3, which has no outcome recorded"},
		"wholly fixed":    {"1.2", "it decides finding 1.2, which was wholly fixed: fixed in abc1234"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, ids := decidedPR(t)
			calls := f.driveTurns(t, task, takingTurns(t, func() string {
				replies := repliesToAll()
				replyTo(replies, "comment 10").Text = "Refused."
				return returning(worker.Answered{Replies: replies, Decided: append(deciding("take it", "1.1"), deciding("take it", c.finding)...)})
			}, func() string {
				f.wantPosted(t)
				wantDecisions(t, task, ids, nil)
				return decides("1.1", "leave it")()
			}))

			if len(calls) != 2 || !strings.Contains(calls[1].Prompt, c.why) {
				t.Errorf("crew made %d calls, want a second one told %q", len(calls), c.why)
			}
			wantDecisions(t, task, ids, map[string][]string{"1.1": {"leave it"}})
			f.wantPosted(t, allPosted...)
			for _, cm := range f.fakes.gh.Comments {
				if strings.Contains(cm.Body, "Refused.") {
					t.Errorf("the PR holds the refused return's reply:\n%s", cm.Body)
				}
			}
		})
	}
}

// A decision goes on record once, in the commit of the move the round leads to,
// when the driver stops after the call's return and when its replies wait on GitHub.
func TestADecisionIsRecordedOnceWithItsMove(t *testing.T) {
	for name, stop := range map[string]func(testCrew, Task, *watchedAgent){
		"the driver dies before the move": func(f testCrew, task Task, a *watchedAgent) {
			f.diesOncePosted(len(allPosted))
			f.driveUntilDead(task, a)
		},
		"the replies wait on GitHub": func(f testCrew, task Task, a *watchedAgent) {
			f.fakes.gh.Refuses = func(string) string { return "gh: Bad Gateway (HTTP 502)" }
			f.driveTurns(a.t, task, a)
			f.driveTurns(a.t, task, a)
			f.fakes.gh.Refuses = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, ids := decidedPR(t)
			from, err := git(f.Home, "rev-parse", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			a := takingTurns(t, decides("1.1", "leave it"))
			stop(f, task, a)
			wantDecisions(t, task, ids, nil)

			calls := f.driveTurns(t, task, a)

			if len(calls) != 1 {
				t.Errorf("crew made %d calls, want the one", len(calls))
			}
			wantDecisions(t, task, ids, map[string][]string{"1.1": {"leave it"}})
			commits := f.recordCommits(t, task, strings.TrimSpace(from))
			if !slices.ContainsFunc(commits, func(kinds string) bool {
				return strings.Contains(kinds, "user_decided ") && strings.Contains(kinds, "stepped ")
			}) {
				t.Errorf("the ledger's commits add %q, want the decision and the move in one", commits)
			}
		})
	}
}

// A later round's decision stands in place of an earlier one's on every finding of
// the defect, whichever finding each names. The first call is told that the defect
// waits on the user, and the next that nothing does.
func TestALaterRoundsDecisionStands(t *testing.T) {
	f, task, _ := withUserTask(t)
	var rs testRecords
	ids := rs.raised(t, []testFinding{leftForUser("a leak")}, []testFinding{stillOpen("1.1")})
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	round := func(comment, finding, decision string) string {
		calls := f.driveTurns(t, task, takingTurns(t, func() string {
			return returning(worker.Answered{Replies: repliesTo(comment), Decided: deciding(decision, finding)})
		}))
		_, waiting, _ := strings.Cut(calls[0].Prompt, "\n# The findings that wait on the user\n")
		waiting, _, _ = strings.Cut(waiting, "\n# ")
		return waiting
	}
	commented(t, task, 1, convo("5", "Leave it."))
	if told := round("5", "2.1", "leave it"); !strings.Contains(told, "`1.1` a leak") {
		t.Errorf("the first call is told of the findings that wait\n%s\nwant 1.1 there", told)
	}
	commented(t, task, 2, convo("6", "No, fix it."))
	if told := round("6", "1.1", "fix it"); !strings.HasSuffix(told, "\n\nNone.\n") {
		t.Errorf("the next call is told of the findings that wait\n%s\nwant none", told)
	}

	wantDecisions(t, task, ids, map[string][]string{"1.1": {"leave it", "fix it"}, "2.1": {"leave it", "fix it"}})
	for _, r := range reviewRecords(recordsAfter(t, task, 0)) {
		if d := r.findings[0].decided.UserDecided().Decision; d != "fix it" {
			t.Errorf("the decision that stands on %s is %q, want %q", r.findings[0].name(), d, "fix it")
		}
	}
}

// The call is told each finding that waits on the user, with the others of its
// defect that a decision goes on, and of none that's settled.
func TestFindingsWaiting(t *testing.T) {
	task := newTestCrew(t, "git").task(t)
	settled := leftForUser("a typo")
	settled.decision = "leave it"
	sinceFixed := fixed(SeverityMustFix, "a crash")
	sinceFixed.Repeats, sinceFixed.Outcome.Repeat = "1.5", true
	var rs testRecords
	rs.raised(t,
		[]testFinding{leftForUser("a leak"), partlyFixed(""), settled, partlyFixed("013-h.md"), leftForUser("a crash")},
		[]testFinding{sinceFixed, stillOpen("1.1"), leftForUser("a race"), leftForUser("the race").sameAs(3)})
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}

	got, err := findingsWaiting(task)
	if err != nil {
		t.Fatal(err)
	}
	want := "- `1.2` half a leak: fixed in abc1234; left for the user: a.go:3 fails at the fork point too\n" +
		"- `1.1` a leak: left for the user: its fix would cross criterion 2\n" +
		"  - `2.2` again: left for the user: still open from review 1\n" +
		"- `2.3` a race: left for the user: its fix would cross criterion 2\n" +
		"  - `2.4` the race: left for the user: its fix would cross criterion 2"
	if got != want {
		t.Errorf("the call is told\n%s\nwant\n%s", got, want)
	}
}
