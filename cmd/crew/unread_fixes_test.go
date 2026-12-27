package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A noteSetting is a project's settings that decide where the fixes no review has read
// are named, and where that is.
type noteSetting struct {
	settings []string
	place    string // body, summary or lead
}

const (
	crewsWithSummary = "crew's conventions, with a summary"
	reposWithSummary = "the repo's conventions, with a summary"
)

var noteSettings = map[string]noteSetting{
	crewsWithSummary:                      {[]string{"PR_CONVENTIONS=crew", "REVIEW_SUMMARY=yes"}, "body"},
	"crew's conventions, with no summary": {[]string{"PR_CONVENTIONS=crew", "REVIEW_SUMMARY=no", "REPLY_TO_THREADS=yes"}, "body"},
	reposWithSummary:                      {[]string{"PR_CONVENTIONS=repo", "REVIEW_SUMMARY=yes"}, "summary"},
	"the repo's conventions, with no summary": {[]string{"PR_CONVENTIONS=repo", "REVIEW_SUMMARY=no", "REPLY_TO_THREADS=yes"},
		"lead"},
}

// only is one of the noteSettings, for a case that turns out the same in each.
func only(setting string) map[string]noteSetting {
	return map[string]noteSetting{setting: noteSettings[setting]}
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

// A project's settings give the fixes one place: the PR's body when it follows crew's
// conventions, else the summary, else the lead's news.
func TestWhereTheUnreadFixesAreNamed(t *testing.T) {
	for _, c := range []struct {
		conventions, summary string
		want                 unreadPlace
	}{
		{"crew", "yes", inPRBody},
		{"crew", "no", inPRBody},
		{"repo", "yes", inSummary},
		{"repo", "no", inLeadsNews},
	} {
		p := &Project{Settings: Settings{"PR_CONVENTIONS": c.conventions, "REVIEW_SUMMARY": c.summary}}
		if got := unreadPlaceFor(p); got != c.want {
			t.Errorf("with PR_CONVENTIONS=%s and REVIEW_SUMMARY=%s the place is %d, want %d", c.conventions, c.summary, got, c.want)
		}
	}
}

// The user is told of each fix made after the last review, by a step that works on
// findings or failed checks, and of why review didn't settle. What they're told stays
// true through all that follows, wherever the project's settings have crew tell them.
func TestTheUserIsToldOfTheFixesNoReviewRead(t *testing.T) {
	const (
		theseAfter1 = "No automated review has read this fix, made after review 1, the last one to finish.\n\n"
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
		limit    string
		settings map[string]noteSetting
		events   []event
	}{
		"a pass that ran out, then rounds, a gate's fix and a clean pass": {"1", noteSettings, []event{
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
				"No automated review has read these fixes, made after review 1, the last one to finish.\n\n" + fix1 +
					"\n- <Sort it> — for a check that failed" + diagnosedBy("Fix 1")},
			{"a pass the user asks for is clean", func(_ testCrew, task Task, _ gitRepo) {
				asked(t, task, 4, "comment 8")
			}, func(gitRepo) []func() string { return []func() string{reports()} }, []string{"reviewing"}, ""},
		}},
		"a pass that ran out, then another that did": {"1", only(reposWithSummary), []event{ // each pass has a summary
			ranOut,
			{"a pass the user asks for runs out too", func(_ testCrew, task Task, _ gitRepo) {
				asked(t, task, 1, "comment 8")
			}, func(wt gitRepo) []func() string {
				return []func() string{reports(mustFix), settlesTheLast(wt, mustFix, "Fix 2"), gathersHere(wt)}
			}, []string{"reviewing", "addressing-review", "gathering-evidence"},
				"No automated review has read this fix, made after review 2, the last one to finish.\n\n- <Fix 2> — [must fix] It crashes" + diagnosedBy("Fix 2")},
		}},
		"a clean pass, with a nitpick and a gate fixed after it": {"2", only(crewsWithSummary), []event{
			{"the second review is clean", nil, func(wt gitRepo) []func() string {
				return []func() string{reports(mustFix), settles(wt, mustFix, "Fix 1"), reports(nitpick), settles(wt, nitpick, "Fix 2"),
					gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)}
			}, []string{"reviewing", "addressing-review", "reviewing", "addressing-review", "gathering-evidence", "fixing-evidence", "gathering-evidence"},
				"No automated review has read these fixes, made after review 2, the last one to finish.\n\n" +
					"- <Fix 2> — [nitpick] A typo\n- <Sort it> — for a check that failed"},
		}},
		"a clean pass with nothing fixed after it": {"1", only(crewsWithSummary), []event{
			{"the review is clean", nil, func(gitRepo) []func() string { return []func() string{reports()} }, []string{"reviewing"}, ""},
		}},
	} {
		for setting, s := range c.settings {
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

// A commit no review has read is named wherever the task was when it was made: at a
// step that only checks the work, while the review it missed was running, while the task
// waits for an answer, or as a stop ends the call that makes it. The last three could be
// a finding's fix, so the call that settles the finding names it, and says why review
// didn't settle.
func TestCommitsMadeOutsideAFixingCallAreNamed(t *testing.T) {
	const fix1, fix2 = "- <Fix 1> — [must fix] It crashes", "- <Fix 2>"
	fixIt := func(wt gitRepo) { wt.commit("Fix 1", "fix-1.go", "package a\n") }
	settlesWithFix1 := func(wt gitRepo) func() string {
		return func() string {
			settled := withOutcomes(agrees(SeverityMustFix, OutcomeFixed, inCommits(wt.git("rev-parse", "HEAD"))))
			return returning(diagnosed(settled, whyFor("Fix 1")))
		}
	}
	commitsFix1 := func(wt gitRepo, then func() string) func() string {
		return func() string { fixIt(wt); return then() }
	}
	commitsFix2 := func(wt gitRepo, then func() string) func() string {
		return func() string { wt.commit("Fix 2", "fix-2.go", "package a\n"); return then() }
	}
	for name, c := range map[string]struct {
		risk  string
		turns func(wt gitRepo) []func() string
		// partway has the task wait at the review's findings, with Fix 1 committed there.
		partway func(t *testing.T, f testCrew, task Task, wt gitRepo, a *watchedAgent)
		calls   []string // after partway
		listed  string
	}{
		"while a stopped call ends": {"medium", func(wt gitRepo) []func() string {
			return []func() string{reports(mustFix), nil, settlesWithFix1(wt), gathersHere(wt)}
		}, func(t *testing.T, f testCrew, task Task, wt gitRepo, a *watchedAgent) {
			allowGroups(t)
			takeTurn := a.starting
			a.starting = func(spec agent.Spec) error {
				if len(a.started) != 1 {
					return takeTurn(spec)
				}
				a.Then(agenttest.Holds())
				a.during = func() { f.orders(t, task, doStop) }
				a.interrupt = func() error { fixIt(wt); return a.call.Interrupt() }
				return nil
			}
			if err := f.drive(task, a, stepPrompt); err != nil {
				t.Fatal(err)
			}
			f.steerNow(task, a, doRelease)
		}, []string{"addressing-review", "gathering-evidence"}, fix1},
		"while a question waits": {"medium", func(wt gitRepo) []func() string {
			return []func() string{reports(mustFix), replies(asks), settlesWithFix1(wt), gathersHere(wt)}
		}, func(t *testing.T, f testCrew, task Task, wt gitRepo, a *watchedAgent) {
			if err := f.drive(task, a, stepPrompt); err != nil {
				t.Fatal(err)
			}
			fixIt(wt)
			answerOpen(t, task, "I fixed it.")
		}, []string{"addressing-review", "gathering-evidence"}, fix1},
		"while the review runs": {"medium", func(wt gitRepo) []func() string {
			return []func() string{commitsFix1(wt, reports(mustFix)), settlesWithFix1(wt), gathersHere(wt)}
		}, nil, []string{"reviewing", "addressing-review", "gathering-evidence"}, fix1},
		"while the evidence is gathered": {"medium", func(wt gitRepo) []func() string {
			return []func() string{reports(mustFix), settlesTheLast(wt, mustFix, "Fix 1"), commitsFix2(wt, gathersHere(wt)), gathersHere(wt)}
		}, nil, []string{"reviewing", "addressing-review", "gathering-evidence", "gathering-evidence"}, fix1 + "\n" + fix2},
		"while security is reviewed": {"high", func(wt gitRepo) []func() string {
			return []func() string{reports(mustFix), settlesTheLast(wt, mustFix, "Fix 1"), gathersHere(wt),
				commitsFix2(wt, replies(foundNone)), replies(foundNone), gathersHere(wt)}
		}, nil, []string{"reviewing", "addressing-review", "gathering-evidence", "security-reviewing", "security-reviewing", "gathering-evidence"}, fix1 + "\n" + fix2},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := unreviewedTask(t, "1")
			f.set(t, task, "risk", c.risk)
			f.enter(t, task, worker.OpeningPR{})
			f.moves(t, task, moveOpened, worker.Reviewing{Review: 1})
			a := takingTurns(t, c.turns(wt)...)
			if c.partway != nil {
				c.partway(t, f, task, wt, a)
			}
			f.drivesToTheUser(t, task, a, c.calls...)
			these := "this fix"
			if strings.Contains(c.listed, "\n") {
				these = "these fixes"
			}
			noteSettings[crewsWithSummary].wantNote(t, f, task, wt,
				"No automated review has read "+these+", made after review 1, the last one to finish.\n\n"+c.listed+diagnosedBy("Fix 1"))
		})
	}
}

// The move out of a review carries the commits the review didn't read: those made after
// the head it read, or all of the step's when no reviewer finished.
func TestAReviewsMoveCarriesWhatNoReviewerRead(t *testing.T) {
	for name, c := range map[string]struct {
		failed []string
		ahead  time.Duration // how fast the clock was where the step was entered
		want   []string
	}{
		"a review that finished":               {nil, 0, []string{"After it"}},
		"one that finished, on a slower clock": {nil, time.Hour, []string{"After it"}},
		"one no reviewer did":                  {[]string{reviewerClaude}, 0, []string{"Before it", "After it"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := unreviewedTask(t, "2")
			ranReviews(t, task, wt, 1)
			reviewing := worker.Reviewing{Review: 2}
			f.enter(t, task, reviewing)
			dateAhead(t, task, c.ahead, currentStep)
			fork, from := wt.git("rev-parse", "origin/main"), wt.git("rev-parse", "HEAD")
			read := wt.commit("Before it", "before.go", "package a\n")
			wt.commit("After it", "after.go", "package a\n")

			err := driver{Crew: f.Crew, task: task}.recordReview(reviewing, worker.Reviewed{From: worker.Commit(from),
				Fork: worker.Commit(fork), Head: worker.Commit(read), Reviewers: []string{reviewerClaude}, Failed: c.failed})
			if err != nil {
				t.Fatal(err)
			}
			wantCommitsCarried(t, task, c.want...)
		})
	}
}

// A commit made while the lead is asked about the base is carried too, for a step that
// makes no commit of its own.
func TestABaseQuestionsMoveCarriesWhatWasCommittedMeanwhile(t *testing.T) {
	f, task, wt := unreviewedTask(t, "1")
	ranReviews(t, task, wt, 1)
	waiting := worker.BaseQuestion{Question: "q", Then: worker.HandingOver{}}
	f.enter(t, task, waiting)
	wt.commit("Fix 1", "fix-1.go", "package a\n")
	if err := (driver{Crew: f.Crew, task: task}).ownMove(waiting, stepMove{"Answered", waiting.Answered()}, ""); err != nil {
		t.Fatal(err)
	}
	wantCommitsCarried(t, task, "Fix 1")
}

// The move out of a step whose commits the user hears of another way carries none.
func TestCommitsTheUserHearsOfAnotherWayAreNotCarried(t *testing.T) {
	over := worker.HandingOver{}
	for _, c := range []struct {
		step worker.Step
		next stepMove
	}{
		{worker.WithUser{}, stepMove{"CIRed", worker.FixingCI{}}},
		{worker.MergingBase{}, stepMove{"Clean", over}},
		{worker.Restacking{}, stepMove{"Clean", over}},
		{worker.Retargeting{}, stepMove{"Retargeted", over}},
		{worker.Resolving{Then: over}, stepMove{moveResolved, over}},
		{worker.ResolvingRestack{}, stepMove{moveResolved, over}},
	} {
		t.Run(c.step.Name(), func(t *testing.T) {
			f, task, wt := unreviewedTask(t, "1")
			ranReviews(t, task, wt, 1)
			f.enter(t, task, c.step)
			wt.commit("Settle it", "settled.go", "package a\n")
			if err := (driver{Crew: f.Crew, task: task}).ownMove(c.step, c.next, ""); err != nil {
				t.Fatal(err)
			}
			wantCommitsCarried(t, task)
		})
	}
}

// wantCommitsCarried checks the subjects of the commits the task's last move carries.
func wantCommitsCarried(t *testing.T, task Task, want ...string) {
	t.Helper()
	last, _, err := stepIn(recordsAfter(t, task, 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := subjects(last.Stepped().Commits); !slices.Equal(got, want) {
		t.Errorf("the move %s carries %q, want %q", last.Stepped().Move, got, want)
	}
}

func subjects(commits []SteppedCommit) []string {
	var out []string
	for _, c := range commits {
		out = append(out, c.Subject)
	}
	return out
}

// The user still hears why review didn't settle when crew couldn't list the fixes, as on
// a clone that lacks the commit their step started at.
func TestTheDiagnosisIsToldWhenNoFixIsListed(t *testing.T) {
	f, task, wt := unreviewedTask(t, "1")
	ranReviews(t, task, wt, 1)
	f.enter(t, task, worker.AddressingReview{})
	returnedCall(t, task, worker.AddressingReview{}, worker.Return[worker.ReviewAddressed]{Result: &worker.ReviewAddressed{Diagnosis: whyFor("Fix 1")}})
	f.moves(t, task, moveOutOfBudget, worker.GatheringEvidence{})
	want := "No automated review has read what was done after review 1, the last one to finish." + diagnosedBy("Fix 1")
	if got := unreadIn(task, recordsAfter(t, task, 0)); !got.any() || got.markdown() != want {
		t.Errorf("the user is told\n%s\nwant\n%s", got.markdown(), want)
	}
}

// crew's rebases during a step rewrite the commits from before it, which aren't the
// step's. The step's own are kept, whichever rebases they were made between.
func TestAStepsCommitsAreFollowedThroughItsRebases(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	nothingLeftRunning(t)
	wt := gitRepo{t, f.worktree()}
	d, place := f.driverAt(t, task, worker.GatheringEvidence{})
	rebased := func() {
		t.Helper()
		before := wt.git("rev-parse", "HEAD")
		if left, err := d.checkBase(place, worker.GatheringEvidence{}); left || err != nil {
			t.Fatalf("the base check left the step (%v), and says %v; want neither", left, err)
		}
		if isAncestor(f.worktree(), before, "HEAD") {
			t.Fatal("the branch wasn't rebased")
		}
	}
	wt.commit("Fix 1", "fix-1.go", "package a\n")
	parentGetsCommits(t, f)
	rebased()
	f.pushFromElsewhere(t, parentBranch, "parent3.go", "package a // the parent's third\n")
	rebased()
	wt.commit("Fix 2", "fix-2.go", "package a\n")

	made, err := d.committedIn(recordsAfter(t, task, 0), wt.git("rev-parse", "HEAD"))
	if got, want := subjects(made), []string{"Fix 1", "Fix 2"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("the step's commits are %q, %v, want %q", got, err, want)
	}
}

// A rebase from before the step isn't gone back through, even when the step rewrote a
// commit it started from.
func TestAStepsCommitsStopAtTheRebasesBeforeIt(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	nothingLeftRunning(t)
	wt := gitRepo{t, f.worktree()}
	d, place := f.driverAt(t, task, worker.GatheringEvidence{})
	parentGetsCommits(t, f)
	if left, err := d.checkBase(place, worker.GatheringEvidence{}); left || err != nil {
		t.Fatalf("the base check left the step (%v), and says %v; want neither", left, err)
	}
	wt.commit("Before the step", "fix.go", "package a\n")
	f.enter(t, task, worker.FixingEvidence{})
	head := wt.amend("fix.go", "package a // fixed\n")

	made, err := d.committedIn(recordsAfter(t, task, 0), head)
	if got, want := subjects(made), []string{"Before the step"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("the step's commits are %q, %v, want %q", got, err, want)
	}
}

// A project whose summaries are to name the fixes gets none when the only review ran
// before the driver, so the lead hears of them.
func TestTheLeadHearsOfUnreadFixesNoSummaryNames(t *testing.T) {
	f, task, wt := unreviewedTask(t, "1")
	s := noteSettings[reposWithSummary]
	f.tells(t, s.settings)
	ranReviews(t, task, wt, 1)
	f.enter(t, task, worker.GatheringEvidence{})
	f.drivesToTheUser(t, task, takingTurns(t, gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)),
		"gathering-evidence", "fixing-evidence", "gathering-evidence")
	s.place = "lead"
	s.wantNote(t, f, task, wt, "No automated review has read this fix, made after review 1, the last one to finish.\n\n- <Sort it> — for a check that failed")
}

// After a rebase the SHAs crew has on record lead nowhere, so the note says the branch
// was rebased, and names each fix by its subject and what it was for. The SHAs stay out
// of crew show once crew cleanup has removed the branch that showed they were replaced.
func TestARebaseLeavesTheUnreadFixesNamedBySubject(t *testing.T) {
	s := noteSettings[crewsWithSummary]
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
	s.wantNote(t, f, task, wt, "No automated review has read this fix, made after review 1, the last one to finish.\n\n"+
		"- <Fix 1> — [must fix] It crashes"+diagnosedBy("Fix 1"))

	parentGetsCommits(t, f)
	f.followed(t, task, worker.WithUser{}, "ParentMoved", "Clean", moveHandedOver)
	s.wantNote(t, f, task, wt, "No automated review has read this fix, made after review 1, the last one to finish. The branch has been rebased since, so it's listed without a commit ID.\n\n"+
		"- Fix 1 — [must fix] It crashes"+diagnosedBy("Fix 1"))

	f.cleanupWith(t, "--force", task.ID())
	want := "This machine no longer has the branch, so it's listed without a commit ID.\n\n- Fix 1 — [must fix] It crashes\n"
	if shown, err := shownTask(task.Path); err != nil || !strings.Contains(shown, want) {
		t.Errorf("after crew cleanup, crew show prints\n%s (%v)\nwant it to hold\n%s", shown, err, want)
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
		"a gate's, committed while its fix waited for an answer": {[]event{review(1, nil), moved("SomeFailed", worker.FixingEvidence{}), moved("Asked", worker.Blocked{}),
			moved("Answered", worker.FixingEvidence{}, "aaaaaaa"), moved("Fixed", worker.GatheringEvidence{})}, 1, []string{"Fix a — for a check that failed"}},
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
// was its own PR's to have read. A clean merge alone changes none of the branch's work,
// so it leaves nothing to name.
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

	wt.git("reset", "-q", "--hard", start)
	wt.git("merge", "-q", "--no-ff", "-m", "Merge main", "origin/main")
	if got, err := (driver{Crew: f.Crew, task: task}).committedIn(recordsAfter(t, task, 0), wt.git("rev-parse", "HEAD")); err != nil || len(got) > 0 {
		t.Errorf("the commits of a step that only merged main are %+v, %v, want none", got, err)
	}
}
