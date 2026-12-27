package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A noteSetting is a project's settings that decide where the fixes no review has read
// are named, and where that is.
type noteSetting struct {
	settings []string
	place    string // body, summary or lead
}

var noteSettings = map[string]noteSetting{
	"crew's conventions, with a summary":     {[]string{"PR_CONVENTIONS=crew", "REVIEW_SUMMARY=yes"}, "body"},
	"crew's conventions, with no summary":    {[]string{"PR_CONVENTIONS=crew", "REVIEW_SUMMARY=no", "REPLY_TO_THREADS=yes"}, "body"},
	"the repo's conventions, with a summary": {[]string{"PR_CONVENTIONS=repo", "REVIEW_SUMMARY=yes"}, "summary"},
	"the repo's conventions, with no summary": {[]string{"PR_CONVENTIONS=repo", "REVIEW_SUMMARY=no", "REPLY_TO_THREADS=yes"},
		"lead"},
}

var (
	noteInBody    = regexp.MustCompile(`(?s)\n\n## No automated review read\n\n(.*?)\n\n## Evidence\n`)
	noteInSummary = regexp.MustCompile(`(?s)\n\n\*\*No automated review read\*\*\n\n(.*?)\n\n<!-- crew review-summary: `)
	commitNamed   = regexp.MustCompile(`<([^>]+)>`)
)

// wantNote checks that the fixes no review has read are named once, in the setting's
// place, by the note want, and that nothing else on the PR or in the lead's news calls
// a fix unread. In want, <Fix 1> stands for the commit with that subject. An empty want
// is no note.
func (s noteSetting) wantNote(t *testing.T, f testCrew, task Task, wt gitRepo, want string) {
	t.Helper()
	want = commitNamed.ReplaceAllStringFunc(want, func(named string) string {
		subject := strings.Trim(named, "<>")
		return wt.shortSHAOf(subject) + " " + subject
	})
	notes := map[string][]string{}
	for _, m := range noteInBody.FindAllStringSubmatch(f.fakes.gh.PRs[0].Body, -1) {
		notes["body"] = append(notes["body"], m[1])
	}
	onPR := f.fakes.gh.PRs[0].Body
	var callingUnread int // the comments that say a fix is unread
	for _, cm := range f.fakes.gh.Comments {
		onPR += "\n" + cm.Body
		if strings.Contains(cm.Body, "been reviewed again") || strings.Contains(cm.Body, "no review has read") {
			callingUnread++
		}
		for _, m := range noteInSummary.FindAllStringSubmatch(cm.Body, -1) {
			notes["summary"] = append(notes["summary"], m[1])
		}
	}
	news := f.leadNews("lead", "p", false, 10000)
	if strings.Contains(news, "No automated review has read") {
		heard := want // the news has the note on one line, with no Markdown
		for _, line := range strings.Split(want, "\n") {
			if !strings.Contains(news, strings.Trim(line, "->* ")) {
				heard = news
			}
		}
		notes["lead"] = append(notes["lead"], heard)
	}
	if shown, err := shownTask(task.Path); err != nil || strings.Contains(shown, "## No automated review read\n"+want+"\n") != (want != "") {
		t.Errorf("crew show prints\n%s (%v)\nwant it to hold the note\n%s", shown, err, want)
	}
	for place, got := range notes {
		if place != s.place || !slices.Equal(got, []string{want}) {
			t.Errorf("the %s has the notes %q, want only the %s to have %q", place, got, s.place, want)
		}
	}
	if len(notes) == 0 && want != "" {
		t.Errorf("no note names the fixes; the PR says\n%s\nwant\n%s", onPR, want)
	}

	if strings.Contains(onPR, "ready yet") {
		t.Errorf("the PR says\n%s\nwant nothing on whether it's ready", onPR)
	}
	if callingUnread > 1 || want == "" && callingUnread > 0 {
		t.Errorf("%d comments on the PR call a fix unread, want only the last pass's to, and none with no note; the PR says\n%s", callingUnread, onPR)
	}
}

// diagnosedBy is how a note gives the diagnosis settlesTheLast returned with the commit
// called subject.
func diagnosedBy(subject string) string {
	return "\n\n**Why review didn't settle**\n\n" + blockquote(whyFor(subject))
}

// The user is told of each fix made after the last review, by a step that works on
// findings or failed checks, and of why review didn't settle. What they're told stays
// true through all that follows.
func TestTheUserIsToldOfTheFixesNoReviewRead(t *testing.T) {
	const (
		theseAfter1 = "No automated review has read this fix, made after the last one (review 1).\n\n"
		fix1        = "- <Fix 1> — [must fix] It crashes"
	)
	type event struct {
		what   string
		before func(f testCrew, task Task, wt gitRepo) // what the user or CI does first, if anything
		turns  func(wt gitRepo) []func() string
		calls  []string
		note   string
	}
	ranOut := event{"a pass runs out of budget", nil, func(wt gitRepo) []func() string {
		return []func() string{reports(mustFix), settlesTheLast(wt, mustFix, "Fix 1"), gathersHere(wt)}
	}, []string{"reviewing", "addressing-review", "gathering-evidence"}, theseAfter1 + fix1 + diagnosedBy("Fix 1")}

	for name, c := range map[string]struct {
		limit  string
		events []event
	}{
		"a pass that ran out, then rounds, a gate's fix and a clean pass": {"1", []event{
			ranOut,
			{"a comment is answered with a commit", func(_ testCrew, task Task, _ gitRepo) {
				commented(t, task, 1, convo("5", "Rename it."))
			}, func(wt gitRepo) []func() string {
				return []func() string{renames(wt), gathersHere(wt)}
			}, []string{"answering", "gathering-evidence"}, ranOut.note},
			{"red CI is fixed", func(f testCrew, task Task, _ gitRepo) {
				f.goesRed(t, task, 7) // round 2
			}, func(wt gitRepo) []func() string {
				return []func() string{func() string {
					turns, _ := fixesRedCI(wt, shortSHA(wt.git("rev-parse", "HEAD")))
					return turns[0]()
				}, gathersHere(wt)}
			}, []string{"fixing-ci", "gathering-evidence"}, ranOut.note},
			{"a gate fails and is fixed, with the budget spent", func(_ testCrew, task Task, _ gitRepo) {
				commented(t, task, 3, convo("9", "Is it sorted?"))
			}, func(wt gitRepo) []func() string {
				return []func() string{func() string {
					wt.commit("Sort by date", "dated.go", "package a\n")
					return replying("9")()
				}, gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)}
			}, []string{"answering", "gathering-evidence", "fixing-evidence", "gathering-evidence"},
				"No automated review has read these fixes, made after the last one (review 1).\n\n" + fix1 +
					"\n- <Sort it> — for a check that failed" + diagnosedBy("Fix 1")},
			{"a pass the user asks for is clean", func(_ testCrew, task Task, _ gitRepo) {
				asked(t, task, 4, "comment 8")
			}, func(gitRepo) []func() string { return []func() string{reports()} }, []string{"reviewing"}, ""},
		}},
		"a pass that ran out, then another that did": {"1", []event{
			ranOut,
			{"a pass the user asks for runs out too", func(_ testCrew, task Task, _ gitRepo) {
				asked(t, task, 1, "comment 8")
			}, func(wt gitRepo) []func() string {
				return []func() string{reports(mustFix), settlesTheLast(wt, mustFix, "Fix 2"), gathersHere(wt)}
			}, []string{"reviewing", "addressing-review", "gathering-evidence"},
				"No automated review has read this fix, made after the last one (review 2).\n\n- <Fix 2> — [must fix] It crashes" + diagnosedBy("Fix 2")},
		}},
		"a clean pass, with a nitpick and a gate fixed after it": {"2", []event{
			{"the second review is clean", nil, func(wt gitRepo) []func() string {
				return []func() string{reports(mustFix), settles(wt, mustFix, "Fix 1"), reports(nitpick), settles(wt, nitpick, "Fix 2"),
					gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)}
			}, []string{"reviewing", "addressing-review", "reviewing", "addressing-review", "gathering-evidence", "fixing-evidence", "gathering-evidence"},
				"No automated review has read these fixes, made after the last one (review 2).\n\n" +
					"- <Fix 2> — [nitpick] A typo\n- <Sort it> — for a check that failed"},
		}},
		"a clean pass with nothing fixed after it": {"1", []event{
			{"the review is clean", nil, func(gitRepo) []func() string { return []func() string{reports()} }, []string{"reviewing"}, ""},
		}},
	} {
		for setting, s := range noteSettings {
			t.Run(name+", "+setting, func(t *testing.T) {
				f, task, wt := unreviewedTask(t, c.limit)
				if err := task.AppendToSection("## Review rounds", ""); err != nil { // crew ci-fix writes its round there
					t.Fatal(err)
				}
				f.tells(t, s.settings)
				f.enter(t, task, worker.OpeningPR{})
				f.moves(t, task, moveOpened, worker.Reviewing{Review: 1})
				var turns []func() string
				for _, e := range c.events {
					turns = append(turns, e.turns(wt)...)
				}
				a := takingTurns(t, turns...)
				for _, e := range c.events {
					t.Log(e.what)
					if e.before != nil {
						e.before(f, task, wt)
					}
					f.drivesToTheUser(t, task, a, e.calls...)
					s.wantNote(t, f, task, wt, e.note)
				}
			})
		}
	}
}

// A project whose summaries are to name the fixes gets none when the only review ran
// before the driver, so the lead hears of them.
func TestTheLeadHearsOfUnreadFixesNoSummaryNames(t *testing.T) {
	f, task, wt := unreviewedTask(t, "1")
	s := noteSettings["the repo's conventions, with a summary"]
	f.tells(t, s.settings)
	ranReviews(t, task, wt, 1)
	f.enter(t, task, worker.GatheringEvidence{})
	f.drivesToTheUser(t, task, takingTurns(t, gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)),
		"gathering-evidence", "fixing-evidence", "gathering-evidence")
	s.place = "lead"
	s.wantNote(t, f, task, wt, "No automated review has read this fix, made after the last one (review 1).\n\n- <Sort it> — for a check that failed")
}

// After a rebase the SHAs crew has on record lead nowhere, so the note says the branch
// was rebased, and names each fix by its subject and what it was for.
func TestARebaseLeavesTheUnreadFixesNamedBySubject(t *testing.T) {
	for setting, s := range noteSettings {
		t.Run(setting, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			nothingLeftRunning(t)
			f.fakes.onSleep = time.Sleep // the reviewer's call waits its turn at the ledger lock
			f.tells(t, s.settings)
			f.setting(t, "CODEX_REVIEW=no")
			f.setting(t, "AUTO_REVIEWS=1")
			wt := gitRepo{t, f.worktree()}
			f.moves(t, task, moveReviewAsked, worker.Reviewing{Review: 1})
			f.drivesToTheUser(t, task, takingTurns(t, reports(mustFix), settlesTheLast(wt, mustFix, "Fix 1"), gathersHere(wt)),
				"reviewing", "addressing-review", "gathering-evidence")
			s.wantNote(t, f, task, wt, "No automated review has read this fix, made after the last one (review 1).\n\n"+
				"- <Fix 1> — [must fix] It crashes"+diagnosedBy("Fix 1"))

			parentGetsCommits(t, f)
			f.followed(t, task, worker.WithUser{}, "ParentMoved", "Clean", moveHandedOver)
			s.wantNote(t, f, task, wt, "No automated review has read this fix, made after the last one (review 1). The branch has been rebased since, so it's listed without a commit ID.\n\n"+
				"- Fix 1 — [must fix] It crashes"+diagnosedBy("Fix 1"))
		})
	}
}

// What's unread is what was committed since the last review a reviewer finished, less
// what a fix that left the branch's own work as it was committed.
func TestUnreadFixes(t *testing.T) {
	type event = func(t *testing.T, rs *testRecords)
	const at = "2026-12-20 16:00"
	review := func(n int, failed []string, commits ...string) event {
		return func(t *testing.T, rs *testRecords) {
			var found []testFinding
			for _, c := range commits {
				found = append(found, handled(Finding{Severity: SeverityMustFix, Title: "It crashes"}, OutcomeFixed, inCommits(c)))
			}
			rs.review(t, at, AutomatedReview{Number: n, Reviewers: []string{reviewerClaude}, Failed: failed}, found...)
		}
	}
	moved := func(move string, to worker.Step, commits ...string) event {
		return func(t *testing.T, rs *testRecords) {
			s := &Stepped{Step: to.Name(), Move: move}
			for _, c := range commits {
				s.Commits = append(s.Commits, SteppedCommit{string(inCommits(c).Commits[0]), "Fix " + c[:1]})
			}
			rs.add(t, at, s)
		}
	}
	const forIt = " — [must fix] It crashes"
	// The task's branch holds none of these commits, so a line has a commit's subject alone.
	for name, c := range map[string]struct {
		history []event
		review  int
		want    []string
	}{
		"nothing before the first review": {[]event{moved("SomeFailed", worker.FixingEvidence{}), moved("Fixed", worker.GatheringEvidence{}, "aaaaaaa"),
			review(1, nil)}, 0, nil},
		"the findings' fixes, and one that fixed no finding": {[]event{review(1, nil, "aaaaaaa"), moved("Found", worker.AddressingReview{}),
			moved("ReviewAgain", worker.Reviewing{}, "aaaaaaa", "bbbbbbb")}, 1, []string{"Fix a" + forIt, "Fix b"}},
		"none once the next review ran": {[]event{review(1, nil, "aaaaaaa"), moved("Found", worker.AddressingReview{}),
			moved("ReviewAgain", worker.Reviewing{}, "aaaaaaa"), review(2, nil)}, 0, nil},
		"still, when no reviewer finished the next review": {[]event{review(1, nil, "aaaaaaa"), moved("Found", worker.AddressingReview{}),
			moved("ReviewAgain", worker.Reviewing{}, "aaaaaaa"), review(2, []string{reviewerClaude})}, 1, []string{"Fix a" + forIt}},
		"a security review's": {[]event{review(1, nil), moved("Found", worker.AddressingSecurity{}),
			moved("Addressed", worker.GatheringEvidence{}, "aaaaaaa")}, 1, []string{"Fix a — for the security review"}},
		"a gate's, but none it undid": {[]event{review(1, nil), moved("SomeFailed", worker.FixingEvidence{}), moved("Fixed", worker.GatheringEvidence{}, "aaaaaaa"),
			moved("SomeFailed", worker.FixingEvidence{}), moved("Asked", worker.Blocked{}, "bbbbbbb"), moved("Answered", worker.FixingEvidence{}),
			moved("FixedOutsideCode", worker.GatheringEvidence{}, "ccccccc")}, 1, []string{"Fix a — for a check that failed"}},
	} {
		t.Run(name, func(t *testing.T) {
			var rs testRecords
			for _, happens := range c.history {
				happens(t, &rs)
			}
			got := unreadIn(newTestCrew(t, "git").task(t), rs)
			if !slices.Equal(got.lines(), c.want) || got.review != c.review {
				t.Errorf("the fixes since review %d are %q, want since review %d %q", got.review, got.lines(), c.review, c.want)
			}
		})
	}
}

// A fixing step's commits are the branch's own: what a merge of the base brought in
// was its own PR's to have read.
func TestAFixingStepsCommitsLeaveOutTheBases(t *testing.T) {
	f, task, wt := unreviewedTask(t, "1")
	f.enter(t, task, worker.FixingEvidence{})
	start := wt.git("rev-parse", "HEAD")
	add(t, task, Record{Payload: &Stepped{Step: worker.FixingEvidence{}.Name(), Move: "SomeFailed", Head: start}})
	fix := wt.commit("Page by cursor", "a.go", "package fixed\n")
	wt.git("checkout", "-q", "--detach", "origin/main")
	bases := wt.commit("Someone else's", "other.go", "package a\n")
	wt.git("update-ref", "refs/remotes/origin/main", bases)
	wt.git("checkout", "-q", testBranch)
	wt.git("merge", "-q", "--no-ff", "-m", "Merge main", "origin/main")
	head := wt.git("rev-parse", "HEAD")

	got, err := driver{Crew: f.Crew, task: task}.committedIn(recordsAfter(t, task, 0), head)
	want := []SteppedCommit{{fix, "Page by cursor"}, {head, "Merge main"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("the step's commits are %+v, %v, want %+v", got, err, want)
	}
}
