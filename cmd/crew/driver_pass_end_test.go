package main

import (
	"fmt"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// The settings that say where a pass's end is told.
var (
	summaryOn   = []string{"REVIEW_SUMMARY=yes"}
	repliesOnly = []string{"REVIEW_SUMMARY=no", "REPLY_TO_THREADS=yes"}
	leadOnly    = []string{"REVIEW_SUMMARY=no", "REPLY_TO_THREADS=no"}
)

// toldOf is what has been said of the task's passes: by the comments on the PR,
// each as its tag and its count of the reviews, and in the news a lead heard.
type toldOf struct{ onPR, lead []string }

// tells sets the settings, and starts a lead that hears what happens from now on.
func (f testCrew) tells(t *testing.T, settings []string) {
	t.Helper()
	for _, s := range settings {
		f.setting(t, s)
	}
	f.leadNews("lead", "p", "", false, 10000)
}

// wantTold checks what the PR says of the task's passes, and what the lead has
// heard of them since it was last checked.
func (f testCrew) wantTold(t *testing.T, want toldOf) {
	t.Helper()
	tag := regexp.MustCompile(`<!-- crew (?:review-summary|reply): (.*) -->`)
	counted := regexp.MustCompile(`\d+ (?:more )?automated reviews? [^.]*\.`)
	var got toldOf
	for _, cm := range f.fakes.gh.Comments {
		if says := counted.FindString(cm.Body); says != "" {
			got.onPR = append(got.onPR, tag.FindStringSubmatch(cm.Body)[1]+": "+says)
		}
	}
	for _, line := range strings.Split(f.leadNews("lead", "p", "", false, 10000), "\n") {
		if _, says, passes := strings.Cut(line, testTask+": a pass of automated review "); passes {
			got.lead = append(got.lead, says)
		}
	}
	if !slices.Equal(got.onPR, want.onPR) {
		t.Errorf("the PR says %q, want %q", got.onPR, want.onPR)
	}
	if !slices.Equal(got.lead, want.lead) {
		t.Errorf("the lead heard %q, want %q; drive.log holds\n%s", got.lead, want.lead, f.driveLog(t))
	}
}

// askedReviewTakenUp has comment 8 ask for a review, and the task's next pass take that up.
func askedReviewTakenUp(t *testing.T, task Task) {
	t.Helper()
	asked(t, task, 1, "comment 8")
	data, err := worker.Data(worker.Reviewing{Review: 1})
	if err != nil {
		t.Fatal(err)
	}
	add(t, task, Record{Payload: &Stepped{Step: worker.Reviewing{}.Name(), Move: moveReviewAsked, Round: 1, Data: data}})
}

// endedClean is what the lead hears of a pass of these reviews that ended clean.
func endedClean(reviews string) string {
	return "(" + reviews + ") ended clean. " + seeFindings
}

const seeFindings = "crew show " + testTask + " gives each finding, and what's left for the user."

// A review belongs to the pass started last before it. A pass that ran none gives
// way to the next, which takes over its requests.
func TestReviewPasses(t *testing.T) {
	const at = "2026-12-01 12:00"
	type history struct {
		*testing.T
		passRecords
	}
	starts := func(move string) func(h *history) { return func(h *history) { h.add(h.T, at, &Stepped{Move: move}) } }
	asks := func(round int) func(h *history) {
		return func(h *history) {
			h.add(h.T, at, &Round{Number: round, ReviewRequests: []string{fmt.Sprint("comment ", round)}})
			h.add(h.T, at, &Stepped{Step: worker.Reviewing{}.Name(), Move: moveReviewAsked, Round: round})
		}
	}
	reviews := func(h *history) { h.passRecords.review(h.T, localTime(h.T, at)) }
	handsOver := func(h *history) { h.add(h.T, at, &Stepped{Step: worker.WithUser{}.Name(), Move: moveHandedOver}) }
	crewHandsOver := func(h *history) { h.add(h.T, at, &StatusChanged{To: PROpen}) }

	// A pass, with its reviews and requests by number.
	type pass struct {
		before, reviews, after, requests []int
		asked, afterHandOver             bool
		told                             int
	}
	for name, c := range map[string]struct {
		history []func(h *history)
		want    []pass
	}{
		"a review from before any pass is in none": {[]func(h *history){reviews, starts(moveOpened), reviews},
			[]pass{{before: []int{1}, reviews: []int{2}}}},
		"one pass after another": {[]func(h *history){asks(1), reviews, starts(moveNeedsReview), reviews, reviews},
			[]pass{{reviews: []int{1}, after: []int{2, 3}, requests: []int{1}, asked: true}, {before: []int{1}, reviews: []int{2, 3}, asked: true}}},
		"a pass that ran no review": {[]func(h *history){asks(1), starts(moveNeedsReview), asks(2), reviews},
			[]pass{{reviews: []int{1}, requests: []int{1, 2}, asked: true}}},
		"a review after the pass was told of": {[]func(h *history){starts(moveOpened), reviews, handsOver, reviews},
			[]pass{{reviews: []int{1, 2}, afterHandOver: true, told: 1}}},
		"a pass after the last was told of": {[]func(h *history){starts(moveOpened), reviews, handsOver, asks(1), reviews},
			[]pass{{reviews: []int{1}, after: []int{2}, told: 1}, {before: []int{1}, reviews: []int{2}, requests: []int{1}, asked: true, afterHandOver: true}}},
		"a review after two passes were told of": {[]func(h *history){asks(1), reviews, starts(moveNeedsReview), reviews, handsOver, reviews},
			[]pass{{reviews: []int{1}, after: []int{2, 3}, requests: []int{1}, asked: true, told: 1},
				{before: []int{1}, reviews: []int{2, 3}, asked: true, afterHandOver: true, told: 1}}},
		"a pass after crew hand-over": {[]func(h *history){reviews, crewHandsOver, asks(1), reviews},
			[]pass{{before: []int{1}, reviews: []int{2}, requests: []int{1}, asked: true, afterHandOver: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			h := &history{T: t}
			for _, happens := range c.history {
				happens(h)
			}
			var got []pass
			for _, p := range reviewPasses(setAfter(nil, h.testRecords)) {
				var requests []int
				for _, request := range p.requests {
					n, err := strconv.Atoi(request.ID)
					if err != nil {
						t.Fatal(err)
					}
					requests = append(requests, n)
				}
				got = append(got, pass{numbersOf(p.before), numbersOf(p.reviews), numbersOf(p.after), requests, p.asked, p.afterHandOver, p.toldReviews})
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("the passes are %+v, want %+v", got, c.want)
			}
		})
	}
}

// Once git has merged two clones that each ran a review in the same pass, the pass
// has both, in the order they ran, whichever clone's lines come first.
func TestAPassHasTheReviewsOfBothClones(t *testing.T) {
	var shared passRecords
	noon := localTime(t, "2026-12-01 12:00")
	shared.move(t, noon, moveOpened)
	shared.review(t, noon)
	shared.move(t, noon, moveNeedsReview)
	merged := setAfter(nil, shared.testRecords)
	for _, clone := range []struct {
		at   string
		head string
	}{{"2026-12-01 14:00", "later"}, {"2026-12-01 13:00", "earlier"}} {
		var its testRecords
		its.review(t, clone.at, AutomatedReview{Number: 2, From: "h1", Fork: "f1", Head: clone.head, Reviewers: reviewers})
		merged = append(merged, setAfter(merged[:3], its)...)
	}
	passes := reviewPasses(merged)
	var heads []string
	for _, r := range passes[len(passes)-1].reviews {
		heads = append(heads, r.Head)
	}
	if want := []string{"earlier", "later"}; !slices.Equal(heads, want) {
		t.Errorf("the pass has the reviews of %q, want %q", heads, want)
	}
	if before := numbersOf(passes[1].before); !slices.Equal(before, []int{1}) {
		t.Errorf("reviews %v ran before the pass, want review 1", before)
	}
}

// Whoever asked for a pass learns once that it ended, where they look.
func TestARequestIsAnsweredWhereItsRequesterLooks(t *testing.T) {
	t.Parallel()
	heard := []string{endedClean("review 1")}
	summary := []string{"review 1: 1 automated review ran on this PR."}
	for name, c := range map[string]struct {
		settings, requests []string
		want               toldOf
	}{
		"a PR comment, with summaries":             {summaryOn, []string{"comment 8"}, toldOf{onPR: summary}},
		"crew review, with summaries":              {summaryOn, []string{"crew review"}, toldOf{onPR: summary}},
		"a PR comment, with replies":               {repliesOnly, []string{"comment 8"}, toldOf{[]string{"comment 8: 1 automated review ran on this PR."}, heard}},
		"crew review, with replies":                {repliesOnly, []string{"crew review"}, toldOf{nil, heard}},
		"a PR comment, with neither":               {leadOnly, []string{"comment 8"}, toldOf{nil, heard}},
		"crew review, with neither":                {leadOnly, []string{"crew review"}, toldOf{nil, heard}},
		"two PR comments and crew review together": {repliesOnly, []string{"comment 8", "crew review", "comment 9"}, toldOf{[]string{"comment 8: 1 automated review ran on this PR.", "comment 9: 1 automated review ran on this PR."}, heard}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverTask(t, "3", 0)
			f.tells(t, c.settings)
			for i, request := range c.requests {
				asked(t, task, i+1, request)
			}
			f.drivesToTheUser(t, task, takingTurns(t, reports()), "reviewing")
			f.wantTold(t, c.want)
		})
	}
}

// A request made while a pass runs is answered by the pass that takes it up.
func TestARequestMadeDuringAPassIsAnsweredByTheNext(t *testing.T) {
	t.Parallel()
	f, task, _ := handedOverTask(t, "3", 0)
	f.tells(t, repliesOnly)
	asked(t, task, 1, "comment 8")
	f.drivesToTheUser(t, task, takingTurns(t, func() string {
		asked(t, task, 2, "comment 9")
		return claudeReports()
	}, func() string {
		f.wantTold(t, toldOf{[]string{"comment 8: 1 automated review ran on this PR."}, []string{endedClean("review 1")}})
		return claudeReports()
	}), "reviewing", "reviewing")
	f.wantTold(t, toldOf{
		[]string{"comment 8: 1 automated review ran on this PR.", "comment 9: 1 automated review ran on this PR."},
		[]string{endedClean("review 2")}})
}

// Each pass is told of once: a first run's, then one the user asks for. A later
// review in that pass, of a gate's fix, brings what was said of it up to date, and
// a hand-over with no new review says nothing more.
func TestWhatWasSaidOfAPassStaysTrueOfIt(t *testing.T) {
	t.Parallel()
	const first = "review 1: 1 automated review ran before this PR was ready for you."
	for name, c := range map[string]struct {
		settings                      []string
		firstRun, asked, reviewedMore []string // what the PR says after each
		leadHears                     bool
	}{
		"in summaries": {summaryOn,
			[]string{first},
			[]string{first, "review 2: 1 more automated review of this PR ran since the last summary."},
			[]string{first, "review 2: 2 more automated reviews of this PR ran since the last summary."}, false},
		"in replies": {repliesOnly, nil,
			[]string{"comment 8: 1 automated review ran on this PR."},
			[]string{"comment 8: 2 automated reviews ran on this PR."}, true},
		"to the lead alone": {leadOnly, nil, nil, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := unreviewedTask(t, "2")
			f.tells(t, c.settings)
			hears := func(reviews string) []string {
				if !c.leadHears {
					return nil
				}
				return []string{endedClean(reviews)}
			}
			f.enter(t, task, worker.OpeningPR{})
			f.moves(t, task, moveOpened, worker.Reviewing{Review: 1})
			f.drivesToTheUser(t, task, takingTurns(t, reports()), "reviewing")
			f.wantTold(t, toldOf{c.firstRun, hears("review 1")})

			asked(t, task, 1, "comment 8")
			f.drivesToTheUser(t, task, takingTurns(t, reports()), "reviewing")
			f.wantTold(t, toldOf{c.asked, hears("review 2")})

			commented(t, task, 2, convo("5", "Rename it."))
			f.drivesToTheUser(t, task, takingTurns(t, renames(wt), gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt), reports()),
				"answering", "gathering-evidence", "fixing-evidence", "gathering-evidence", "reviewing")
			f.wantTold(t, toldOf{c.reviewedMore, hears("reviews 2 and 3")})

			commented(t, task, 3, convo("9", "Why?"))
			answers := replying("9")
			edits := f.fakes.gh.Edits
			// This agent can't resume the last round's session, so the call starts afresh.
			f.drivesToTheUser(t, task, takingTurns(t, answers, answers), "answering", "answering")
			f.wantTold(t, toldOf{c.reviewedMore, nil})
			if more := f.fakes.gh.Edits - edits; more != 0 {
				t.Errorf("crew edited %d comments that already said what's true", more)
			}
		})
	}
}

// A judge can have the PR reviewed again before the pass the user asked for is
// handed over. Each pass that ran a review is told of, and the user is answered,
// by the judge's pass when the one they asked for never ran a review.
func TestAPassAJudgeFollowsIsStillToldOf(t *testing.T) {
	t.Parallel()
	const second = "review 2: 1 more automated review of this PR ran since the last summary."
	answer := []string{"comment 8: 1 automated review ran on this PR."}
	for name, c := range map[string]struct {
		settings []string
		ran      bool // the pass the user asked for ran its review
		want     toldOf
	}{
		"in summaries":                {summaryOn, true, toldOf{onPR: []string{"review 1: 1 automated review ran on this PR.", second}}},
		"in replies":                  {repliesOnly, true, toldOf{answer, []string{endedClean("review 1"), endedClean("review 2")}}},
		"in replies, before a review": {repliesOnly, false, toldOf{answer, []string{endedClean("review 1")}}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := handedOverTask(t, "3", 0)
			f.tells(t, c.settings)
			askedReviewTakenUp(t, task)
			var at worker.BaseChecked = worker.Reviewing{Review: 1}
			if c.ran {
				ranReviews(t, task, wt, 1)
				at = worker.HandingOver{}
				f.moves(t, task, "Clean", at)
			}
			f.judgesAConflict(t, task, at, moveNeedsReview)
			f.drivesToTheUser(t, task, takingTurns(t, gathersHere(wt), reports()), "gathering-evidence", "reviewing")
			f.wantTold(t, c.want)
		})
	}
}

// The reply to a request says how the judge's pass that followed ended, so it's kept
// true when that one runs another review. The lead hears only of the pass that did.
func TestAReplyStaysTrueOfTheJudgesPassToo(t *testing.T) {
	t.Parallel()
	f, task, wt := handedOverTask(t, "3", 0)
	f.tells(t, repliesOnly)
	askedReviewTakenUp(t, task)
	ranReviews(t, task, wt, 1)
	f.moves(t, task, "Clean", worker.HandingOver{})
	f.judgesAConflict(t, task, worker.HandingOver{}, moveNeedsReview)
	f.drivesToTheUser(t, task, takingTurns(t, gathersHere(wt), reports()), "gathering-evidence", "reviewing")
	says := func(since string) {
		t.Helper()
		want := "1 automated review ran on this PR. It came back clean. " + since
		reply := f.fakes.gh.Comments[len(f.fakes.gh.Comments)-1].Body
		if !strings.Contains(reply, want) {
			t.Errorf("the reply is\n%s\nwant %q in it", reply, want)
		}
	}
	says("Review 2 ran since. It came back clean.")
	f.wantTold(t, toldOf{[]string{"comment 8: 1 automated review ran on this PR."}, []string{endedClean("review 1"), endedClean("review 2")}})

	fork, head := wt.git("rev-parse", "origin/main"), wt.git("rev-parse", "HEAD")
	add(t, task, Record{Payload: &AutomatedReview{Number: 3, From: fork, Fork: fork, Head: head, Reviewers: []string{reviewerClaude}}})
	f.enter(t, task, worker.HandingOver{})
	f.drivesToTheUser(t, task, takingTurns(t))
	says("Reviews 2 and 3 ran since. The last came back clean.")
	f.wantTold(t, toldOf{[]string{"comment 8: 1 automated review ran on this PR."}, []string{endedClean("reviews 2 and 3")}})
}

// A hand-over with no review by the driver's own passes has nothing to tell.
func TestAHandOverWithNoPassTellsOfNone(t *testing.T) {
	t.Parallel()
	for name, ran := range map[string]int{"no review at all": 0, "reviews from before the driver": 2} {
		for _, settings := range [][]string{summaryOn, repliesOnly} {
			t.Run(name+", "+settings[0], func(t *testing.T) {
				f, task, wt := unreviewedTask(t, "3")
				f.tells(t, settings)
				f.set(t, task, "auto_review", "no")
				ranReviews(t, task, wt, ran)
				f.enter(t, task, worker.HandingOver{})
				f.drivesToTheUser(t, task, takingTurns(t))
				f.wantTold(t, toldOf{})
			})
		}
	}
}

// A reply quotes the comment that asked, then says what came of the pass, under the
// tags crew finds it by.
func TestAReplyQuotesTheRequestItAnswers(t *testing.T) {
	t.Parallel()
	f, task, _ := handedOverTask(t, "3", 0)
	f.tells(t, repliesOnly)
	f.fakes.gh.Comments[1].Body = "Review it again, please."
	asked(t, task, 1, "comment 8")
	f.drivesToTheUser(t, task, takingTurns(t, reports()), "reviewing")
	want := attribution + "\n\n> [Comment](u8): Review it again, please.\n\n" +
		"1 automated review ran on this PR. It came back clean.\n\n" +
		replyTag("comment 8") + "\n" + replyMarker
	if got := f.fakes.gh.Comments[len(f.fakes.gh.Comments)-1].Body; got != want {
		t.Errorf("the reply is\n%s\nwant\n%s", got, want)
	}
}

// A driver stopped as it tells of a pass leaves the next one to tell of it, with
// one comment on the PR. The lead hears of it once, or twice when the stop came
// between its news and the move.
func TestAStopWhileTellingOfAPassLeavesOneComment(t *testing.T) {
	for where, stop := range map[string]struct {
		at     func(t *testing.T, f testCrew, task Task)
		before int // the comments it had posted
		heard  int
	}{
		"before the comment": {func(_ *testing.T, f testCrew, _ Task) {
			f.fakes.gh.Refuses = func(string) string {
				f.fakes.gh.Refuses = nil
				runtime.Goexit()
				return ""
			}
		}, 0, 1},
		"as GitHub takes it": {func(_ *testing.T, f testCrew, _ Task) {
			f.fakes.gh.Posted = func() {
				f.fakes.gh.Posted = nil
				runtime.Goexit()
			}
		}, 1, 1},
		"before the move": {func(t *testing.T, f testCrew, task Task) {
			f.fakes.gh.Posted = func() {
				f.fakes.gh.Posted = nil
				failWrite(t, task.RecordsPath(), 1)
			}
		}, 1, 2},
	} {
		for name, c := range map[string]struct {
			settings []string
			says     string
			hears    bool
		}{
			"a summary": {summaryOn, "review 1: 1 automated review ran on this PR.", false},
			"a reply":   {repliesOnly, "comment 8: 1 automated review ran on this PR.", true},
		} {
			t.Run(name+", "+where, func(t *testing.T) {
				f, task, wt := handedOverTask(t, "3", 0)
				f.tells(t, c.settings)
				askedReviewTakenUp(t, task)
				ranReviews(t, task, wt, 1)
				f.moves(t, task, "Clean", worker.HandingOver{})
				already := len(f.fakes.gh.Comments)
				stop.at(t, f, task)
				a := takingTurns(t)
				f.driveUntilDead(task, a)
				if got, at := len(f.fakes.gh.Comments)-already, lastStep(t, task); got != stop.before || at != "handing-over" {
					t.Fatalf("the driver stopped at %s with %d comments posted, want handing-over with %d", at, got, stop.before)
				}

				f.drivesToTheUser(t, task, a)
				want := toldOf{onPR: []string{c.says}}
				if c.hears {
					want.lead = slices.Repeat([]string{endedClean("review 1")}, stop.heard)
				}
				f.wantTold(t, want)
			})
		}
	}
}

// A pass GitHub will never take word of holds up no hand-over, and the lead hears
// how it ended and why the PR doesn't say.
func TestAPassGitHubNeverTakesWordOfReachesTheLead(t *testing.T) {
	t.Parallel()
	locked := func(f testCrew) {
		f.fakes.gh.Refuses = func(string) string { return "gh: Unable to create comment because issue is locked. (HTTP 403)" }
	}
	const isLocked = "the PR's conversation is locked."
	tooLong := func(testCrew) {}
	for name, c := range map[string]struct {
		settings []string
		breaks   func(f testCrew)
		title    string // of what the review found
		why      string
	}{
		"a summary, the conversation locked": {summaryOn, locked, "A typo", "crew gave up on posting its summary: " + isLocked},
		"a reply, the conversation locked":   {repliesOnly, locked, "A typo", "crew gave up on replying to comment 8: " + isLocked},
		"a summary, its text too long":       {summaryOn, tooLong, strings.Repeat("界", 65536), "characters long, and GitHub takes 65536."},
		"a reply, its text too long":         {repliesOnly, tooLong, strings.Repeat("界", 65536), "characters long, and GitHub takes 65536."},
		"a reply, its comment deleted": {repliesOnly, func(f testCrew) {
			f.fakes.change(func() { // crew may still be reacting to the comments
				f.fakes.gh.Comments = slices.Delete(f.fakes.gh.Comments, 1, 2)
			})
		}, "A typo", "crew gave up on replying to comment 8: the comment is no longer on the PR."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverTask(t, "3", 0)
			f.tells(t, c.settings)
			asked(t, task, 1, "comment 8")
			found := nitpick
			found.Title = c.title
			f.drivesToTheUser(t, task, takingTurns(t, func() string {
				c.breaks(f)
				return claudeReports(found)
			}, func() string {
				// Some cases give the finding a title too long for GitHub. The PR's body names
				// what an unread commit fixed, so a fix would make the body too long as well.
				return returning(withOutcomes(agrees(SeverityNitpick, OutcomeLeftForUser, leftForThem)))
			}), "reviewing", "addressing-review")
			news := f.leadNews("lead", "p", "", false, 10000)
			for _, want := range []string{endedClean("review 1"), c.why} {
				if !strings.Contains(news, want) {
					t.Errorf("the lead heard\n%s\nwant %q", news, want)
				}
			}
			f.wantTold(t, toldOf{})
		})
	}
}

// A finding's outcome may be on record in words alone, with no verdict. crew can't
// write that finding's line, which holds up no hand-over.
func TestAPassWithAnOutcomeInWordsReachesTheLead(t *testing.T) {
	t.Parallel()
	for what, settings := range map[string][]string{"summary": summaryOn, "reply": repliesOnly} {
		t.Run(what, func(t *testing.T) {
			f, task, wt := handedOverTask(t, "3", 0)
			f.tells(t, settings)
			askedReviewTakenUp(t, task)
			fork, head := wt.git("rev-parse", "origin/main"), wt.git("rev-parse", "HEAD")
			var rs testRecords
			rs.review(t, time.Now().Format("2006-01-02 15:04"), AutomatedReview{Number: 1, From: fork, Fork: fork, Head: head, Reviewers: []string{reviewerClaude}}, inWords("left for the user: a cost"))
			if err := task.AddRecords(rs...); err != nil {
				t.Fatal(err)
			}
			f.moves(t, task, "Clean", worker.HandingOver{})
			f.drivesToTheUser(t, task, takingTurns(t))
			f.wantTold(t, toldOf{lead: []string{endedClean("review 1") + " crew gave up on writing its " + what + ": finding 1.1 has its outcome recorded only in words."}})
		})
	}
}

// Someone can record another review of the pass while GitHub takes word of it. What
// was said of the pass is then brought up to date before the task is handed over.
func TestAReviewRecordedWhileTellingOfItsPassIsToldOfToo(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		settings []string
		want     toldOf
	}{
		"in a summary": {summaryOn, toldOf{onPR: []string{"review 1: 2 automated reviews ran on this PR."}}},
		"in a reply":   {repliesOnly, toldOf{[]string{"comment 8: 2 automated reviews ran on this PR."}, []string{endedClean("reviews 1 and 2")}}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := handedOverTask(t, "3", 0)
			f.tells(t, c.settings)
			askedReviewTakenUp(t, task)
			ranReviews(t, task, wt, 1)
			f.moves(t, task, "Clean", worker.HandingOver{})
			f.fakes.gh.Posted = func() {
				f.fakes.gh.Posted = nil
				head := wt.git("rev-parse", "HEAD")
				add(t, task, Record{Payload: &AutomatedReview{Number: 2, From: head, Fork: head, Head: head, Reviewers: []string{reviewerClaude}}})
			}
			f.drivesToTheUser(t, task, takingTurns(t))
			f.wantTold(t, c.want)
		})
	}
}

// The user can delete what crew said of a pass. A later review of the pass posts
// it no second time, whether the comment went before crew read the PR or since.
func TestADeletedWordOfAPassIsNotPostedAgain(t *testing.T) {
	t.Parallel()
	deletes := func(f testCrew) {
		f.fakes.gh.Comments = slices.DeleteFunc(f.fakes.gh.Comments, func(cm fakeComment) bool { return strings.Contains(cm.Body, "automated review") })
	}
	for when, c := range map[string]struct {
		deleted func(f testCrew)
		why     string
	}{
		"before crew reads the PR": {deletes, "its comment from an earlier hand-over isn't on the PR."},
		"as crew edits it": {func(f testCrew) {
			f.fakes.gh.Refuses = func(body string) string {
				if strings.Contains(body, "2 automated reviews") {
					deletes(f)
				}
				return ""
			}
		}, "its comment is no longer on the PR."},
	} {
		for what, settings := range map[string][]string{"posting its summary": summaryOn, "replying to comment 8": repliesOnly} {
			t.Run(fmt.Sprintf("%s, %s", what, when), func(t *testing.T) {
				f, task, wt := handedOverTask(t, "2", 0)
				asked(t, task, 1, "comment 8")
				f.tells(t, settings)
				f.drivesToTheUser(t, task, takingTurns(t, reports()), "reviewing")
				f.leadNews("lead", "p", "", false, 10000)
				c.deleted(f)

				commented(t, task, 2, convo("5", "Rename it."))
				f.drivesToTheUser(t, task, takingTurns(t, renames(wt), gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt), reports()),
					"answering", "gathering-evidence", "fixing-evidence", "gathering-evidence", "reviewing")
				f.wantTold(t, toldOf{lead: []string{endedClean("reviews 1 and 2") + " crew gave up on " + what + ": " + c.why}})
			})
		}
	}
}

// While GitHub can't take word of a pass, the hand-over waits for it.
func TestAHandOverWaitsToTellOfItsPass(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		settings []string
		want     toldOf
	}{
		"a summary": {summaryOn, toldOf{onPR: []string{"review 1: 1 automated review ran on this PR."}}},
		"a reply":   {repliesOnly, toldOf{[]string{"comment 8: 1 automated review ran on this PR."}, []string{endedClean("review 1")}}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverTask(t, "3", 0)
			f.tells(t, c.settings)
			asked(t, task, 1, "comment 8")
			f.fakes.gh.Refuses = func(string) string { return "gh: Bad Gateway (HTTP 502)" }
			a := takingTurns(t, reports())
			if err := f.drive(task, a, stepPrompt); err != nil {
				t.Fatal(err)
			}
			wantSteps(t, task, "reviewing 1", "handing-over")
			f.wantTold(t, toldOf{})

			f.fakes.gh.Refuses = nil
			f.drivesToTheUser(t, task, a)
			f.wantTold(t, c.want)
		})
	}
}
