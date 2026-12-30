package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A noteSetting is a project's settings that decide where the commits no review has read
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
	noteInBody    = regexp.MustCompile(`(?s)\n\n## What automated review may not have read\n\n(.*?)\n\n## Evidence\n`)
	noteInSummary = regexp.MustCompile(`(?s)\n\n\*\*What automated review may not have read\*\*\n\n(.*?)\n\n<!-- crew review-summary: `)
	commitNamed   = regexp.MustCompile(`<([^>]+)>`)
)

// wantNote checks that the commits no review has read are named once, in the setting's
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
		if strings.Contains(cm.Body, "been reviewed a") || strings.Contains(cm.Body, "may not have read") {
			callingUnread++
		}
		for _, m := range noteInSummary.FindAllStringSubmatch(cm.Body, -1) {
			notes["summary"] = append(notes["summary"], m[1])
		}
	}
	if news := f.leadNews("lead", "p", "", false, 10000); strings.Contains(news, "No automated review has read") {
		heard := news
		if holdsNote(news, want) {
			heard = want
		}
		notes["lead"] = append(notes["lead"], heard)
	}
	if shown, err := shownTask(task.Path); err != nil || strings.Contains(shown, "## What automated review may not have read\n"+want+"\n") != (want != "") {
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

// holdsNote says whether news has all of note, which it gives on one line with no
// Markdown.
func holdsNote(news, note string) bool {
	for _, line := range strings.Split(note, "\n") {
		if !strings.Contains(news, strings.Trim(line, "->* ")) {
			return false
		}
	}
	return true
}

// diagnosedBy is how a note gives the diagnosis settlesTheLast returned with the commit
// called subject.
func diagnosedBy(subject string) string {
	return "\n\n**Why review didn't settle**\n\n" + blockquote(whyFor(subject))
}

// A project's settings give the fixes one place: the PR's body when it follows crew's
// conventions, else the summary, else the lead's news.
func TestWhereTheUnreadCommitsAreNamed(t *testing.T) {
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
func TestTheUserIsToldOfTheCommitsNoReviewRead(t *testing.T) {
	const (
		theseAfter1 = "No automated review has read this commit as it is now. Review 1 was the last one to finish.\n\n"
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
				"No automated review has read these commits as they are now. Review 1 was the last one to finish.\n\n" + fix1 +
					"\n- <Sort it>" + diagnosedBy("Fix 1")},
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
				"No automated review has read this commit as it is now. Review 2 was the last one to finish.\n\n- <Fix 2> — [must fix] It crashes" + diagnosedBy("Fix 2")},
		}},
		"a clean pass, with a nitpick and a gate fixed after it": {"2", only(crewsWithSummary), []event{
			{"the second review is clean", nil, func(wt gitRepo) []func() string {
				return []func() string{reports(mustFix), settles(wt, mustFix, "Fix 1"), reports(nitpick), settles(wt, nitpick, "Fix 2"),
					gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)}
			}, []string{"reviewing", "addressing-review", "reviewing", "addressing-review", "gathering-evidence", "fixing-evidence", "gathering-evidence"},
				"No automated review has read these commits as they are now. Review 2 was the last one to finish.\n\n" +
					"- <Fix 2> — [nitpick] A typo\n- <Sort it>"},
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
	commits := func(wt gitRepo, subject string, then func() string) func() string {
		return func() string { wt.commit(subject, subject+".go", "package a\n"); return then() }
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
			return []func() string{commits(wt, "Fix 1", reports(mustFix)), settlesWithFix1(wt), gathersHere(wt)}
		}, nil, []string{"reviewing", "addressing-review", "gathering-evidence"}, fix1},
		"while the evidence is gathered": {"medium", func(wt gitRepo) []func() string {
			return []func() string{reports(mustFix), settlesTheLast(wt, mustFix, "Fix 1"), commits(wt, "Fix 2", gathersHere(wt)), gathersHere(wt)}
		}, nil, []string{"reviewing", "addressing-review", "gathering-evidence", "gathering-evidence"}, fix1 + "\n" + fix2},
		"while security is reviewed": {"high", func(wt gitRepo) []func() string {
			return []func() string{reports(mustFix), settlesTheLast(wt, mustFix, "Fix 1"), gathersHere(wt),
				commits(wt, "Fix 2", replies(foundNone)), replies(foundNone), gathersHere(wt)}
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
			these := "this commit as it is"
			if strings.Contains(c.listed, "\n") {
				these = "these commits as they are"
			}
			noteSettings[crewsWithSummary].wantNote(t, f, task, wt,
				"No automated review has read "+these+" now. Review 1 was the last one to finish.\n\n"+c.listed+diagnosedBy("Fix 1"))
		})
	}
}

// The user still hears why review didn't settle when no fix is left on the branch.
func TestTheDiagnosisIsToldWhenNoFixIsListed(t *testing.T) {
	f, task, wt := unreviewedTask(t, "1")
	ranReviews(t, task, wt, 1)
	f.enter(t, task, worker.AddressingReview{})
	returnedCall(t, task, worker.AddressingReview{}, worker.Return[worker.ReviewAddressed]{Result: &worker.ReviewAddressed{Diagnosis: whyFor("Fix 1")}})
	f.moves(t, task, moveOutOfBudget, worker.GatheringEvidence{})
	want := "No automated review has read what was done after review 1, the last one to finish." + diagnosedBy("Fix 1")
	if got, err := unreadIn(task, recordsAfter(t, task, 0)); err != nil || !got.any() || got.markdown() != want {
		t.Errorf("the user is told\n%s (%v)\nwant\n%s", got.markdown(), err, want)
	}
}

// The commits a restack has moved a task onto aren't its own work, also before crew has
// recorded its new base.
func TestUnreadInLeavesOutANewBasesCommits(t *testing.T) {
	f, task, wt := unreviewedTask(t, "1")
	ranReviews(t, task, wt, 1)
	f.moves(t, task, "dispatch", worker.AddressingReview{})
	base := wt.commit("The new base's", "base.go", "package a\n")
	wt.commit("Fix 1", "fix.go", "package a\n")
	unread, err := unreadIn(task, recordsAfter(t, task, 0), base)
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for _, c := range unread.commits {
		subjects = append(subjects, c.subject)
	}
	if want := []string{"Fix 1"}; !slices.Equal(subjects, want) {
		t.Errorf("no review has read %q, want %q", subjects, want)
	}
}

// A project whose summaries are to name the fixes gets none when the only review ran
// before the driver, so the lead hears of them.
func TestTheLeadHearsOfUnreadCommitsNoSummaryNames(t *testing.T) {
	f, task, wt := unreviewedTask(t, "1")
	s := noteSettings[reposWithSummary]
	f.tells(t, s.settings)
	ranReviews(t, task, wt, 1)
	f.enter(t, task, worker.GatheringEvidence{})
	f.drivesToTheUser(t, task, takingTurns(t, gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)),
		"gathering-evidence", "fixing-evidence", "gathering-evidence")
	s.place = "lead"
	s.wantNote(t, f, task, wt, "No automated review has read this commit as it is now. Review 1 was the last one to finish.\n\n- <Sort it>")
}

// After a rebase the SHAs in the reviews lead nowhere, so the note says the branch was
// rebased, and names each fix by its subject and its finding. Once crew cleanup has
// removed the branch, only why review didn't settle is left to tell.
func TestARebaseLeavesTheUnreadCommitsNamedBySubject(t *testing.T) {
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
	s.wantNote(t, f, task, wt, "No automated review has read this commit as it is now. Review 1 was the last one to finish.\n\n"+
		"- <Fix 1> — [must fix] It crashes"+diagnosedBy("Fix 1"))

	parentGetsCommits(t, f)
	f.followed(t, task, worker.WithUser{}, "ParentMoved", "Clean", moveHandedOver)
	s.wantNote(t, f, task, wt, "No automated review has read this commit as it is now. Review 1 was the last one to finish. The branch has been rebased since, so it's listed without a commit ID.\n\n"+
		"- Fix 1 — [must fix] It crashes"+diagnosedBy("Fix 1"))

	f.cleanupWith(t, "--force", task.ID())
	want := "\nNo automated review has read what was done after review 1, the last one to finish." + diagnosedBy("Fix 1") + "\n"
	if shown, err := shownTask(task.Path); err != nil || !strings.Contains(shown, want) {
		t.Errorf("after crew cleanup, crew show prints\n%s (%v)\nwant it to hold\n%s", shown, err, want)
	}
}

// A commit made while a review runs, which the review doesn't read, is still named once
// a conflict with the base is settled: by a merge, which isn't named itself, or by a
// rebase that changes what the branch's commits do.
func TestACommitMadeWhileAReviewRunsIsNamedAfterAConflict(t *testing.T) {
	s := noteSettings[crewsWithSummary]
	const unread = "No automated review has read this commit as it is now. Review 1 was the last one to finish."
	meanwhile := func(wt gitRepo, file, text string) func() string {
		return func() string { wt.commit("Meanwhile", file, text); return reports()() }
	}
	judged := func() string { return returning(verdict(false)) }
	t.Run("settled by a merge", func(t *testing.T) {
		f, task, wt := unreviewedTask(t, "1")
		f.tells(t, s.settings)
		f.enter(t, task, worker.OpeningPR{})
		f.moves(t, task, moveOpened, worker.Reviewing{Review: 1})
		a := takingTurns(t, meanwhile(wt, "a.go", "package a // pages by cursor\n"), gathersHere(wt), f.settles(t, task), judged, gathersHere(wt))
		f.drivesToTheUser(t, task, a, "reviewing", "gathering-evidence")
		s.wantNote(t, f, task, wt, unread+"\n\n- <Meanwhile>")

		conflictingBase(t, f)
		conflictRound(t, task, 1, "main")
		f.drivesToTheUser(t, task, a, "resolving", "judging-resolution", "gathering-evidence")
		s.wantNote(t, f, task, wt, unread+"\n\n- <Meanwhile>")
	})
	t.Run("settled by a rebase", func(t *testing.T) {
		f, task, _ := handedOverOnAParent(t)
		nothingLeftRunning(t)
		f.fakes.onSleep = time.Sleep // the reviewer's call waits its turn at the ledger lock
		f.tells(t, s.settings)
		f.setting(t, "CODEX_REVIEW=no")
		f.setting(t, "AUTO_REVIEWS=1")
		wt := gitRepo{t, f.worktree()}
		f.moves(t, task, moveReviewAsked, worker.Reviewing{Review: 1})
		a := takingTurns(t, meanwhile(wt, "main.go", "package a // the task's\n"), gathersHere(wt), f.settles(t, task), judged, gathersHere(wt))
		f.drivesToTheUser(t, task, a, "reviewing", "gathering-evidence")

		squashedDifferently(t, f)
		f.pushFromElsewhere(t, "main", "main.go", "package a // main's\n")
		f.drivesToTheUser(t, task, a, "resolving-restack", "judging-resolution", "gathering-evidence")
		// The review read "page", but the rebase changed what it does.
		s.wantNote(t, f, task, wt, "No automated review has read these commits as they are now. Review 1 was the last one to finish. "+
			"The branch has been rebased since, so they're listed without a commit ID.\n\n- page\n- Meanwhile")
	})
}

// What's unread is what the branch holds that no review read, less what was made for CI
// or for comments. crew says so when it doesn't know what a review read.
func TestUnreadIn(t *testing.T) {
	const (
		unread  = "No automated review has read this commit as it is now. Review 1 was the last one to finish.\n\n- <Fix 1>"
		unknown = "Whether automated review has read %s of this PR isn't known: the record of review 1 doesn't say what it read."
	)
	type history struct {
		testCrew
		task Task
		gitRepo
	}
	commit := func(subject string) func(h history) {
		return func(h history) { h.commit(subject, subject+".go", "package a\n") }
	}
	at := func(step worker.Step) func(h history) {
		return func(h history) { h.moves(h.t, h.task, "dispatch", step) }
	}
	atLostHead := func(step worker.Step) func(h history) {
		return func(h history) {
			add(h.t, h.task, Record{Payload: &Stepped{Step: step.Name(), Move: "dispatch", Head: strings.Repeat("a", 40)}})
		}
	}
	// review is one of the branch as it is, from the last commit called since, or of the
	// whole branch when that's empty. unrecorded ones don't say what they read.
	review := func(n int, since string, unrecorded bool, failed ...string) func(h history) {
		return func(h history) {
			fork := h.git("rev-parse", "origin/main")
			r := &AutomatedReview{Number: n, From: fork, Fork: fork, Head: h.git("rev-parse", "HEAD"), Reviewers: []string{reviewerClaude}, Failed: failed}
			if since != "" {
				r.From = h.git("rev-parse", h.shortSHAOf(since))
			}
			if !unrecorded {
				read, err := ownPatches(h.task, r.From+".."+r.Head)
				if err != nil {
					h.t.Fatal(err)
				}
				r.Read = read
			}
			add(h.t, h.task, Record{Payload: r})
		}
	}
	remove := func(subject, file string) func(h history) {
		return func(h history) {
			h.git("rm", "-q", file)
			h.git("commit", "-q", "-m", subject)
		}
	}
	// redo makes the change of Fix 1 again.
	redo := func(subject string) func(h history) {
		return func(h history) { h.commit(subject, "Fix 1.go", "package a\n") }
	}
	// fixes settles a must fix of review 1 with the commit called subject.
	fixes := func(subject string) func(h history) {
		return func(h history) {
			sha := h.git("rev-parse", h.shortSHAOf(subject))
			finding := add(h.t, h.task, Record{Payload: &Finding{Review: wholeReviews(recordsAfter(h.t, h.task, 0))[0].ID, Number: 1, Title: "It crashes", Severity: SeverityMustFix}})
			add(h.t, h.task, Record{Payload: &FindingOutcome{Finding: finding.ID, Kind: OutcomeFixed, Verdict: VerdictAgree, Severity: SeverityMustFix, Handling: inCommits(sha)}})
		}
	}
	rebase := func(h history) {
		h.git("checkout", "-q", "--detach", "origin/main")
		h.git("update-ref", "refs/remotes/origin/main", h.commit("The base's", "base.go", "package a\n"))
		h.git("checkout", "-q", testBranch)
		h.git("rebase", "-q", "origin/main")
	}
	undoneAndRedone := []func(h history){review(1, "", false), at(worker.AddressingReview{}), commit("Fix 1"), fixes("Fix 1"),
		at(worker.Answering{}), remove("Undo it", "Fix 1.go"), redo("Redo it"), at(worker.HandingOver{})}
	fixedAgain := []func(h history){review(1, "", false), at(worker.AddressingReview{}), commit("Fix 1"),
		remove("Undo it", "Fix 1.go"), redo("Redo it"), fixes("Redo it"), at(worker.GatheringEvidence{}), rebase}
	for name, c := range map[string]struct {
		events []func(h history)
		want   string
	}{
		"a fix, and not the work on a comment that undoes and redoes it": {undoneAndRedone, unread + " — [must fix] It crashes"},
		"the same once it's rebased": {append(slices.Clip(undoneAndRedone), rebase),
			"No automated review has read this commit as it is now. Review 1 was the last one to finish. The branch has been rebased since, so it's listed without a commit ID.\n\n- Fix 1 — [must fix] It crashes"},
		"a finding beside the commit that fixed it, and not an earlier one that made the same change": {fixedAgain,
			"No automated review has read these commits as they are now. Review 1 was the last one to finish. The branch has been rebased since, so they're listed without a commit ID.\n\n- Fix 1\n- Undo it\n- Redo it — [must fix] It crashes"},
		"nothing before the first review": {[]func(h history){at(worker.FixingEvidence{}), commit("Fix 1")}, ""},
		"what came after a review, when no reviewer finished the next": {[]func(h history){review(1, "", false), at(worker.AddressingReview{}), commit("Fix 1"),
			review(2, "", false, reviewerClaude), at(worker.GatheringEvidence{})}, unread},
		"nothing made for red CI, even while its fix waits for an answer or is stopped": {[]func(h history){review(1, "", false), at(worker.FixingCI{}), commit("CI 1"),
			at(worker.Blocked{Then: worker.FixingCI{}}), commit("CI 2"), at(worker.Stopped{Then: worker.FixingCI{}}), commit("CI 3"),
			at(worker.FixingCI{}), at(worker.GatheringEvidence{}), commit("Fix 1")}, unread},
		"what's made for red CI, when this clone lacks the head it began or ended at": {[]func(h history){review(1, "", false), at(worker.FixingCI{}), commit("Fix 1"),
			atLostHead(worker.FixingCI{}), at(worker.GatheringEvidence{})}, unread},
		"what's made on the way from a comment, once the branch is as the user gets it": {[]func(h history){review(1, "", false), at(worker.Answering{}), commit("Rename it"),
			at(worker.HandingOver{}), commit("Fix 1")}, unread},
		"what followed a review that didn't record what it read, and that the rest isn't known": {[]func(h history){commit("Before"), review(1, "", true),
			at(worker.AddressingReview{}), commit("Fix 1")}, unread + "\n\n" + fmt.Sprintf(unknown, "the rest")},
		"only that it isn't known, once a rebase hides what came after": {[]func(h history){commit("Before"), review(1, "", true),
			at(worker.AddressingReview{}), commit("Fix 1"), rebase}, fmt.Sprintf(unknown, "all")},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := unreviewedTask(t, "1")
			for _, happens := range c.events {
				happens(history{f, task, wt})
			}
			want := strings.ReplaceAll(c.want, "<Fix 1>", wt.shortSHAOf("Fix 1")+" Fix 1")
			got, err := unreadIn(task, recordsAfter(t, task, 0))
			if err != nil || got.any() != (want != "") || got.any() && got.markdown() != want {
				t.Errorf("the user is told\n%s (%v)\nwant\n%s", got.markdown(), err, want)
			}
		})
	}
}
