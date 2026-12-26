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

// A decision goes on the finding a return names and on the others of its defect that
// weren't wholly fixed, on one line. Taking one back leaves none of them with one.
// Another defect stands as it did.
func TestUserDecisions(t *testing.T) {
	decided := leftForUser("a leak")
	decided.decision = "take it"
	decidedAgain := stillOpen("1.1")
	decidedAgain.decision = "take it"
	raisedAgain := leftForUser("a crash")
	raisedAgain.Repeats, raisedAgain.Outcome.Repeat = "1.1", true
	for name, c := range map[string]struct {
		reviews [][]testFinding
		decides []worker.Decided
		stands  map[string]string // the decision on each finding that then has one
	}{
		"named by its repeat": {
			[][]testFinding{{leftForUser("a leak"), leftForUser("a race")}, {stillOpen("1.1"), stillOpen("1.2")}},
			deciding("leave it,\n as it is", "2.2"), map[string]string{"1.2": "leave it, as it is", "2.2": "leave it, as it is"}},
		"matched": {
			[][]testFinding{{leftForUser("a leak"), leftForUser("the leak").sameAs(1)}},
			deciding("leave it", "1.2"), map[string]string{"1.1": "leave it", "1.2": "leave it"}},
		"a repeat of one wholly fixed": {
			[][]testFinding{{fixed(SeverityMustFix, "a crash")}, {raisedAgain}},
			deciding("leave it", "2.1"), map[string]string{"2.1": "leave it"}},
		"taken back": {
			[][]testFinding{{decided, leftForUser("a race")}, {decidedAgain}},
			[]worker.Decided{{Finding: "1.1", Undone: true}}, map[string]string{}},
		"moved to another defect": {
			[][]testFinding{{decided, leftForUser("a race")}, {decidedAgain}},
			[]worker.Decided{{Finding: "2.1", Undone: true}, {Finding: "1.2", Decision: "take it"}}, map[string]string{"1.2": "take it"}},
	} {
		t.Run(name, func(t *testing.T) {
			var rs testRecords
			rs.raised(t, c.reviews...)
			payloads, err := userDecisions(Task{}, rs, c.decides)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range payloads {
				rs.add(t, "2026-11-20 11:00", p)
			}
			stands := map[string]string{}
			for _, review := range reviewRecords(rs) {
				for _, f := range review.findings {
					if f.decided != nil {
						stands[f.name()] = f.decided.UserDecided().Decision
					}
				}
			}
			if !maps.Equal(stands, c.stands) {
				t.Errorf("the decisions that stand are %q, want %q", stands, c.stands)
			}
		})
	}
}

func TestUserDecisionsRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		decides []worker.Decided
		why     string
	}{
		"no such review":        {deciding("take it", "4.1"), "it decides a finding crew can't find: " + testTask + " has no automated review 4 recorded"},
		"no such finding":       {deciding("take it", "1.9"), "it decides a finding crew can't find: review 1 of " + testTask + " has no finding 9 recorded: it has 3"},
		"no outcome":            {deciding("take it", "1.3"), "it decides finding 1.3, which has no outcome recorded"},
		"wholly fixed":          {deciding("take it", "1.2"), "it decides finding 1.2, which was wholly fixed: fixed in abc1234"},
		"empty":                 {deciding(" ", "1.1"), "its decision on finding 1.1 is empty (decision)"},
		"two on one defect":     {deciding("take it", "1.1", "2.1"), "it decides one defect twice, as finding 1.1 and as finding 2.1"},
		"taken back with a new": {[]worker.Decided{{Finding: "1.1", Decision: "take it", Undone: true}}, "it both decides finding 1.1 and takes its decision back (undone)"},
		"none to take back":     {[]worker.Decided{{Finding: "1.1", Undone: true}}, "it takes back the decision on finding 1.1, which has none"},
	} {
		t.Run(name, func(t *testing.T) {
			task := newTestCrew(t, "git").task(t)
			var rs testRecords
			rs.raised(t, []testFinding{leftForUser("a leak"), fixed(SeverityMustFix, "a crash"), {Finding: Finding{Severity: SeverityMustFix, Title: "a race"}}},
				[]testFinding{stillOpen("1.1")})
			_, err := userDecisions(task, rs, c.decides)
			wantRefusal(t, err, c.why)
		})
	}
}

// After a round whose call returned a decision, neither the finding nor its repeat
// waits on the user any more, and another defect of the same reviews still does.
func TestARoundsDecisionSettlesItsDefect(t *testing.T) {
	f, task, _ := withUserTask(t)
	var rs testRecords
	ids := rs.raised(t, []testFinding{leftForUser("a leak"), leftForUser("a race")}, []testFinding{stillOpen("1.1"), stillOpen("1.2")})
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	commented(t, task, 1, convo("5", "Leave it."))

	f.driveTurns(t, task, takingTurns(t, func() string {
		return returning(worker.Answered{Replies: repliesTo("5"), Decided: deciding("leave it", "1.1")})
	}))

	wantSteps(t, task, "answering 1", "handing-over", "with-user")
	wantDecisions(t, task, ids, map[string][]string{"1.1": {"leave it"}, "2.1": {"leave it"}})
	var waiting []int // the last is what crew merge-check counts
	for _, r := range recordedOf(t, task) {
		waiting = append(waiting, r.AwaitingUser())
	}
	if want := []int{1, 1}; !slices.Equal(waiting, want) {
		t.Errorf("the findings waiting on the user in each review are %d, want %d", waiting, want)
	}
}

// decidedPR is commentedPR's, with a review that left finding 1.1 for the user,
// and wholly fixed 1.2. It gives the findings' IDs too.
func decidedPR(t *testing.T) (testCrew, Task, map[string]string) {
	t.Helper()
	f, task, _ := commentedPR(t)
	var rs testRecords
	ids := rs.raised(t, []testFinding{leftForUser("a leak"), fixed(SeverityMustFix, "a crash")})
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
	f, task, ids := decidedPR(t)
	calls := f.driveTurns(t, task, takingTurns(t, func() string {
		replies := repliesToAll()
		replyTo(replies, "comment 10").Text = "Refused."
		return returning(worker.Answered{Replies: replies, Decided: deciding("take it", "1.1", "1.2")})
	}, func() string {
		f.wantPosted(t)
		wantDecisions(t, task, ids, nil)
		return decides("1.1", "leave it")()
	}))

	why := "it decides finding 1.2, which was wholly fixed: fixed in abc1234"
	if len(calls) != 2 || !strings.Contains(calls[1].Prompt, why) {
		t.Errorf("crew made %d calls, want a second one told %q", len(calls), why)
	}
	wantDecisions(t, task, ids, map[string][]string{"1.1": {"leave it"}})
	f.wantPosted(t, allPosted...)
	for _, cm := range f.fakes.gh.Comments {
		if strings.Contains(cm.Body, "Refused.") {
			t.Errorf("the PR holds the refused return's reply:\n%s", cm.Body)
		}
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
