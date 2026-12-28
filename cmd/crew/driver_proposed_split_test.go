package main

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// bothReplySettings are the values of REPLY_TO_THREADS.
var bothReplySettings = []string{"yes", "no"}

// splitAskedFor is a task with the user, in a project whose REPLY_TO_THREADS is
// replies, whose branch has three commits. A comment on its PR, made an hour ago, asks
// for a split.
func splitAskedFor(t *testing.T, replies string) (testCrew, Task, gitRepo, []worker.Commit) {
	t.Helper()
	withoutEyes(t)
	f, task, first := prTask(t)
	f.setting(t, "REPLY_TO_THREADS="+replies)
	wt := gitRepo{t, f.worktree()}
	made := append([]worker.Commit{worker.Commit(first)}, zoneCommits(wt)...)
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	f.recordAll(t, task, string(made[2]))
	if err := task.InsertBefore("## Log", roundsHeading+"\n"); err != nil {
		t.Fatal(err)
	}
	f.enter(t, task, worker.WithUser{})
	f.fakes.gh.Login = "me"
	f.comments(t, task, 5, "Can you split this?", time.Now().Add(-time.Hour))
	return f, task, wt, made
}

// comments has the user comment on the task's PR, in a round of its own.
func (f testCrew) comments(t *testing.T, task Task, id int, body string, at time.Time) {
	t.Helper()
	f.fakes.gh.Comments = append(f.fakes.gh.Comments, fakeComment{ID: id, Login: "me", Body: body, At: at})
	round := 1
	for _, r := range recordsAfter(t, task, 0) {
		if r.Round() != nil {
			round++
		}
	}
	commented(t, task, round, convo(fmt.Sprint(id), body))
}

// inAMinute is when a comment is made that's later than all crew has done: GitHub's
// times are in whole seconds.
func inAMinute() time.Time { return time.Now().Add(time.Minute) }

// proposing is a turn that answers the comment with this ID with plan's pieces.
func proposing(id string, plan worker.SplitPlan) func() string {
	return func() string {
		return returning(worker.Answered{Replies: repliesTo(id), Split: &worker.ProposedSplit{Comment: "comment " + id, SplitPlan: plan}})
	}
}

// taking is a turn that says the comment with this ID takes the pieces proposed.
func taking(id string) func() string {
	return func() string {
		return returning(worker.Answered{Replies: repliesTo(id), SplitChosen: "comment " + id})
	}
}

// splitProposed is splitAskedFor's, handed over again with splitInTwo's pieces
// proposed.
func splitProposed(t *testing.T, replies string) (testCrew, Task, gitRepo, []worker.Commit) {
	t.Helper()
	f, task, wt, made := splitAskedFor(t, replies)
	f.driveTurns(t, task, takingTurns(t, proposing("5", splitInTwo(made))))
	wantSteps(t, task, "answering 1", "handing-over", "with-user")
	return f, task, wt, made
}

// openPieces are the texts of the questions that ask the lead to open pieces.
func openPieces(t *testing.T, task Task) (asks []string) {
	t.Helper()
	for _, q := range ofKind(items(recordsAfter(t, task, 0), kindQuestion), QuestionOpenPieces) {
		asks = append(asks, q.Question().Text)
	}
	return asks
}

// wantHolds checks that text holds each of want.
func wantHolds(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s is\n%s\nwant it to hold\n%s", what, text, w)
		}
	}
}

// The pieces reach the user under the reply to the comment that asked, and in the news
// of the hand-over and crew show whether or not crew replies on the PR.
func TestASplitAskedForIsProposedToTheUser(t *testing.T) {
	for _, replies := range bothReplySettings {
		t.Run("REPLY_TO_THREADS="+replies, func(t *testing.T) {
			f, task, _, made := splitAskedFor(t, replies)
			news := f.newsOfDoing(func() {
				f.driveTurns(t, task, takingTurns(t, proposing("5", splitInTwo(made))))
			})

			pieces := `Done for 5.

What got in the way: The parser and the page it feeds came together.

Piece 1: Read dates in any format
  What a person gets: People paste dates as they have them.
  Commits:
    ` + string(made[0]) + `
    ` + string(made[1]) + `
  Takes: parse.go, and parse.go's part of the second commit
  Still to write: nothing
  Builds on: no other piece
  Why it should come back clean: It's the parser alone, in 200 lines.

Piece 2: Show the date's zone
  What a person gets: People see which zone a date is in.
  Commits:
    ` + string(made[1]) + `
    ` + string(made[2]) + `
  Takes: page.go, and page.go's part of the second commit
  Still to write: The page's help text.
  Builds on: Read dates in any format
  Why it should come back clean: It's one page, in 150 lines.

I'd split it. To take these pieces, say so in a comment on this PR, with any change you'd like.`
			if replies == "yes" {
				f.wantPosted(t, "comment 5 in the conversation")
				wantHolds(t, "the reply", f.fakes.gh.Comments[len(f.fakes.gh.Comments)-1].Body, pieces)
			} else {
				f.wantPosted(t)
			}
			shown, err := shownTask(task.Path)
			if err != nil {
				t.Fatal(err)
			}
			wantHolds(t, "crew show", strings.ReplaceAll(shown, "\n      ", "\n"), strings.ReplaceAll(blockquote(pieces), "> \n", ">\n"))
			wantHolds(t, "the news", strings.Join(news, "\n"), "; the split asked for is proposed as 2 pieces: "+
				"1. Read dates in any format (People paste dates as they have them), 2. Show the date's zone (People see which zone a date is in). "+
				"`crew show "+testTask+"` gives them whole, and the user takes them in a comment on the PR or through you (crew send-back)")
			wantSteps(t, task, "answering 1", "handing-over", "with-user")
		})
	}
}

// Only the hand-over after the pieces were proposed gives them in its news.
func TestLaterHandOversDontRepeatThePiecesProposed(t *testing.T) {
	f, task, _, _ := splitProposed(t, "no")
	f.comments(t, task, 6, "Why?", inAMinute())
	news := f.newsOfDoing(func() { f.driveTurns(t, task, takingTurns(t, replying("6"))) })
	if text := strings.Join(news, "\n"); len(news) == 0 || strings.Contains(text, "pieces") {
		t.Errorf("the news is\n%s\nwant a hand-over's, without the pieces", text)
	}
}

// The comments in hand are comment 5 and a note the lead passed on, and no pieces have
// been proposed.
func TestCheckSplitAnswers(t *testing.T) {
	f, task, made := proposingOn(t)
	records := []Record{
		{Payload: &Round{Number: 1, Comments: []UserComment{convo("5", "Split it?"), {Kind: passedOn, ID: "1", Text: "Split it."}}}},
		{Payload: &Stepped{Step: "answering", Move: "Comments", Round: 1}},
	}
	onePiece := splitInTwo(made)
	onePiece.Pieces = onePiece.Pieces[:1]
	noneProposed := "split_chosen takes the pieces of a split, and none have been proposed. When a comment asks for a split, propose the pieces in split"
	for name, c := range map[string]struct {
		result worker.Answered
		whys   []string
	}{
		"pieces for a comment":              {worker.Answered{Split: &worker.ProposedSplit{Comment: "comment 5", SplitPlan: splitInTwo(made)}}, nil},
		"pieces for words a lead passed on": {worker.Answered{Split: &worker.ProposedSplit{Comment: "note 1", SplitPlan: splitInTwo(made)}}, nil},
		"pieces for no comment": {worker.Answered{Split: &worker.ProposedSplit{Comment: "comment 6", SplitPlan: splitInTwo(made)}},
			[]string{`it proposes a split in answer to "comment 6", which isn't the name of a comment listed (comment)`}},
		"pieces that don't hold up": {worker.Answered{Split: &worker.ProposedSplit{Comment: "comment 5", SplitPlan: onePiece}},
			[]string{"it proposes 1 piece, and a split takes two or more", "no piece carries the branch's commit " + string(made[2])}},
		"a choice when none were proposed": {worker.Answered{SplitChosen: "comment 5"}, []string{noneProposed}},
		"a choice no comment made": {worker.Answered{SplitChosen: "comment 6"},
			[]string{noneProposed, `split_chosen is "comment 6", which isn't the name of a comment listed`}},
		"both": {worker.Answered{Split: &worker.ProposedSplit{Comment: "comment 5", SplitPlan: splitInTwo(made)}, SplitChosen: "comment 5"},
			[]string{"it both proposes a split (split) and takes one (split_chosen)", noneProposed}},
	} {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, checkSplitAnswers(driver{Crew: f.Crew, task: task}, records, c.result), c.whys...)
		})
	}
}

// A comment made before the pieces reached the user can't be about them, whenever crew
// reads it: its call is told so, and runs again.
func TestAnEarlierCommentTakesNoPieces(t *testing.T) {
	for _, replies := range bothReplySettings {
		for when, waits := range map[string]bool{"while the call runs": false, "while GitHub can't be reached": true} {
			t.Run(when+", REPLY_TO_THREADS="+replies, func(t *testing.T) {
				f, task, _, made := splitAskedFor(t, replies)
				early := func() { f.comments(t, task, 6, "Yes, split it.", time.Now()) }
				a := takingTurns(t, func() string {
					if waits {
						f.fakes.gh.Down = true
					} else {
						early()
					}
					return proposing("5", splitInTwo(made))()
				}, taking("6"), replying("6"))
				if waits {
					f.driveTurns(t, task, a)
					f.fakes.gh.Down = false
					early()
				}
				calls := f.driveTurns(t, task, a)

				if len(calls) != 3 {
					t.Fatalf("crew made %d calls, want 3", len(calls))
				}
				wantHolds(t, "the last call's prompt", calls[2].Prompt,
					"split_chosen says comment 6 takes the pieces proposed, but it was made before they reached the user, so it can't be about them. Answer it as any other comment")
				if asks := openPieces(t, task); len(asks) > 0 {
					t.Errorf("crew asks the lead %q, want nothing", asks)
				}
				wantSteps(t, task, "answering 1", "handing-over", "with-user", "answering 2", "handing-over", "with-user")
			})
		}
	}
}

// A comment takes the pieces only when it was made after they reached the user, by
// GitHub's times. An inline comment dates from its draft, and a review from when it was
// submitted.
func TestCheckMadeAfter(t *testing.T) {
	for _, replies := range bothReplySettings {
		t.Run("REPLY_TO_THREADS="+replies, func(t *testing.T) {
			f, task, _, _ := splitProposed(t, replies)
			records := recordsAfter(t, task, 0)
			p := newestProposal(records)
			// The hand-over came an hour after the call that proposed them, and any
			// reply an hour after that.
			reached := p.end.At.Add(time.Hour)
			for i := range records {
				if handsOver(records[i]) {
					records[i].At = reached
				}
			}
			if replies == "yes" {
				reached = reached.Add(time.Hour)
				f.fakes.gh.Comments[len(f.fakes.gh.Comments)-1].At = reached
			}
			for when, c := range map[string]struct {
				after time.Duration
				takes bool
			}{"before": {-time.Second, false}, "in the same second": {0, false}, "after": {time.Second, true}} {
				at := reached.Add(c.after)
				f.fakes.gh.Reviews = []fakeComment{{ID: 7, Login: "me", Body: "Take them.", At: at, State: "COMMENTED"}}
				f.fakes.gh.Inline = []fakeComment{{ID: 9, Login: "me", Body: "Take them.", At: at, Path: "a.go", Line: 3}}
				for _, cm := range []commentInRound{
					{UserComment: UserComment{Kind: reviewSummary, ID: "7"}},
					{UserComment: UserComment{Kind: inlineComment, ID: "9"}},
					{UserComment{Kind: passedOn, ID: "1"}, at},
				} {
					err := driver{Crew: f.Crew, task: task}.checkMadeAfter(records, cm, *p)
					if takes := err == nil; takes != c.takes {
						t.Errorf("%s made %s the pieces reached the user takes them: %v (%v), want %v", cm.key(), when, takes, err, c.takes)
					}
				}
			}
		})
	}
}

// The comment that takes the pieces ends the round in one ask for the lead, which gives
// the pieces and what the user said, with no hand-over.
func TestTakingThePiecesAsksTheLeadToOpenThem(t *testing.T) {
	for _, replies := range bothReplySettings {
		t.Run("REPLY_TO_THREADS="+replies, func(t *testing.T) {
			f, task, wt, _ := splitProposed(t, replies)
			f.comments(t, task, 6, "Split it, with one change:\ncall the first one Dates.", inAMinute())
			f.driveTurns(t, task, takingTurns(t, taking("6")))

			asks := openPieces(t, task)
			if len(asks) != 1 {
				t.Fatalf("crew asks the lead %q, want one ask", asks)
			}
			first, second, third := wt.shortSHAOf("work"), wt.shortSHAOf("Parse and show zones"), wt.shortSHAOf("Style the page")
			wantHolds(t, "the ask", asks[0],
				"The user takes these 2 pieces in place of the branch. Open each as a task, and abandon this one. Its PR, "+testPR+", is the user's to close.\nWhat the user said, in conversation comment 6, u6:",
				"\n> Split it, with one change:\n> call the first one Dates.\n",
				"Piece 1: Read dates in any format\n  What a person gets: People paste dates as they have them.\n  Commits:\n    "+first+" work\n    "+second+" Parse and show zones\n",
				"Piece 2: Show the date's zone\n  What a person gets: People see which zone a date is in.\n  Commits:\n    "+second+" Parse and show zones\n    "+third+" Style the page\n")
			if strings.Contains(asks[0], "none of the pieces") {
				t.Errorf("the ask is\n%s\nwant no work left over", asks[0])
			}
			wantShown(t, task, "The user takes these 2 pieces in place of the branch.")
			wantSteps(t, task, "answering 1", "handing-over", "with-user", "answering 2", "split-chosen")
		})
	}
}

// Words the lead passed on have no time on GitHub: they count from their round.
func TestWordsTheLeadPassedOnTakeThePieces(t *testing.T) {
	f, task, _, _ := splitProposed(t, "no")
	recordRounds(t, task, testRound{inAMinute().Format(time.DateTime), Round{Number: 2, Comments: []UserComment{{Kind: passedOn, ID: "1", Text: "Split it as proposed."}}}})
	f.driveTurns(t, task, takingTurns(t, func() string {
		return returning(worker.Answered{Replies: []worker.Reply{}, SplitChosen: "note 1"})
	}))
	asks := openPieces(t, task)
	if len(asks) != 1 {
		t.Fatalf("crew asks the lead %q, want one ask", asks)
	}
	wantHolds(t, "the ask", asks[0], "What the user said, in note 1, passed on by the lead:\n> Split it as proposed.\n")
}

// The pieces stay there to be taken through a round about something else, and the
// newest proposal is the one taken.
func TestTheNewestPiecesAreTaken(t *testing.T) {
	f, task, _, made := splitProposed(t, "yes")
	again := splitInTwo(made)
	again.Pieces[0].Title, again.Pieces[1].BuildsOn = "Parse dates", "Parse dates"
	for _, c := range []struct {
		id   int
		says string
		turn func() string
		want string // the piece the ask then opens first
	}{
		{6, "Why a page?", replying("6"), ""},
		{7, "Call the first one Parse dates.", proposing("7", again), ""},
		{8, "Take them.", taking("8"), "Piece 1: Parse dates\n"},
	} {
		at := time.Now().Add(time.Duration(c.id) * time.Minute)
		f.fakes.gh.Posted = func() { // crew's reply comes after what it answers
			f.fakes.gh.Comments[len(f.fakes.gh.Comments)-1].At = at.Add(time.Second)
		}
		f.comments(t, task, c.id, c.says, at)
		f.driveTurns(t, task, takingTurns(t, c.turn))
		if asks := openPieces(t, task); c.want == "" && len(asks) > 0 {
			t.Fatalf("after comment %d, crew asks the lead %q", c.id, asks)
		} else if c.want != "" {
			if len(asks) != 1 {
				t.Fatalf("crew asks the lead %q, want one ask", asks)
			}
			wantHolds(t, "the ask", asks[0], c.want)
		}
	}
}

// The lead opens the pieces from origin. So the ask, which names the work done since the
// pieces were proposed, waits until origin has it, with no reply on the PR to push it.
func TestTheAskWaitsUntilOriginHasTheWorkItNames(t *testing.T) {
	f, task, wt, _ := splitProposed(t, "no")
	f.comments(t, task, 6, "Take them, and rename it.", inAMinute())
	a := takingTurns(t, func() string {
		wt.commit("Rename it", "b.go", "package a\n")
		wt.git("remote", "set-url", "origin", f.origin+"-gone")
		return taking("6")()
	})
	f.driveTurns(t, task, a)
	if asks := openPieces(t, task); len(asks) > 0 {
		t.Errorf("crew asks the lead %q before origin has the branch", asks)
	}
	wt.git("remote", "set-url", "origin", f.origin)
	f.driveTurns(t, task, a)

	asks := openPieces(t, task)
	if len(asks) != 1 {
		t.Fatalf("crew asks the lead %q, want one ask", asks)
	}
	wantHolds(t, "the ask", asks[0], "The branch also holds work that's in none of the pieces. Give each of these commits to a piece too:\n    "+wt.shortSHAOf("Rename it")+" Rename it\n")
	if head := wt.git("rev-parse", "HEAD"); f.originsBranch(t) != head {
		t.Errorf("origin's branch is at %s, want %s, the commit the ask names", f.originsBranch(t), head)
	}
}

// A change to the pieces may be in an inline comment beside the review that takes them.
func TestTheAskQuotesTheRoundsOtherComments(t *testing.T) {
	f, task, _, _ := splitProposed(t, "no")
	at := inAMinute()
	f.fakes.gh.Reviews = []fakeComment{{ID: 7, Login: "me", Body: "Take them.", At: at, State: "COMMENTED"}}
	f.fakes.gh.Inline = []fakeComment{{ID: 9, Login: "me", Body: "Put this in piece 2.", At: at, Path: "a.go", Line: 3}}
	commented(t, task, 2,
		UserComment{Kind: inlineComment, ID: "9", Path: "a.go", Line: 3, URL: "u9", Text: "Put this in piece 2."},
		UserComment{Kind: reviewSummary, ID: "7", State: "commented", URL: "u7", Text: "Take them."})
	f.driveTurns(t, task, takingTurns(t, func() string {
		return returning(worker.Answered{SplitChosen: "review 7",
			Replies: []worker.Reply{{Comment: "review 7", Text: "I will."}, {Comment: "inline comment 9", Text: "It will be."}}})
	}))

	asks := openPieces(t, task)
	if len(asks) != 1 {
		t.Fatalf("crew asks the lead %q, want one ask", asks)
	}
	wantHolds(t, "the ask", asks[0],
		"What the user said, in review 7 (commented), u7:\n> Take them.\nThey also said, in inline comment 9 on `a.go:3`, u9:\n> Put this in piece 2.\nPiece 1: ")
}

// A round that takes the pieces has no hand-over after it, and what it decides about a
// finding still goes on record.
func TestTakingThePiecesRecordsWhatTheRoundDecides(t *testing.T) {
	f, task, _, _ := splitProposed(t, "no")
	var rs testRecords
	ids := rs.raised(t, []testFinding{leftForUser("a leak")})
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	f.comments(t, task, 6, "Take them, and leave the leak.", inAMinute())
	f.driveTurns(t, task, takingTurns(t, func() string {
		return returning(worker.Answered{Replies: repliesTo("6"), SplitChosen: "comment 6", Decided: deciding("leave it", "1.1")})
	}))

	wantSteps(t, task, "answering 1", "handing-over", "with-user", "answering 2", "split-chosen")
	wantDecisions(t, task, ids, map[string][]string{"1.1": {"leave it"}})
}

// Whatever changed on the branch since the pieces were proposed, each piece's commits
// are found on the branch as it is now, and each of its own is in a piece or in none.
func TestCommitsNow(t *testing.T) {
	const parse, both, style = "Parse dates", "Parse and show zones", "Style the page"
	rebase := func(f testCrew, wt gitRepo) {
		f.pushFromElsewhere(wt.t, "main", "theirs.go", "package a\n")
		wt.git("fetch", "-q", "origin")
		wt.git("rebase", "-q", "origin/main")
	}
	proposed := [][]string{{parse, both}, {both, style}}
	for name, c := range map[string]struct {
		change  func(f testCrew, wt gitRepo)
		ofPiece [][]string // each piece's commits by subject, or the line that stands for one that's gone
		inNone  []string
	}{
		"nothing": {func(testCrew, gitRepo) {}, proposed, nil},
		"a new commit": {func(_ testCrew, wt gitRepo) {
			wt.commit("Fix the page", "fix.go", "package a\n")
		}, proposed, []string{"Fix the page"}},
		"a rebase": {rebase, proposed, nil},
		"a rebase that changed a commit": {func(f testCrew, wt gitRepo) {
			f.pushFromElsewhere(wt.t, "main", "page.go", "theirs\n")
			wt.git("fetch", "-q", "origin")
			wt.rebaseKeepingBoth("origin/main")
		}, [][]string{{parse, "(no longer on the branch as it was: " + both + ")"}, {style, "(no longer on the branch as it was: " + both + ")"}}, []string{both}},
		"a rebase, and git no longer has what it replaced": {func(f testCrew, wt gitRepo) {
			rebase(f, wt)
			wt.git("reflog", "expire", "--expire=now", "--all")
			wt.git("gc", "-q", "--prune=now")
		}, [][]string{{"(2 commits that git no longer has)"}, {"(2 commits that git no longer has)"}}, []string{parse, both, style}},
		"a merge of the base": {func(_ testCrew, wt gitRepo) { wt.mergeNewBase() }, proposed, nil},
		"a merge of the base that settled a conflict": {func(f testCrew, wt gitRepo) {
			f.pushFromElsewhere(wt.t, "main", "a.go", "theirs\n")
			wt.commit("Page both ways", "a.go", "package a // pages\n")
			wt.git("fetch", "-q", "origin")
			wt.mergeKeepingBoth("origin/main")
		}, proposed, []string{"Page both ways", "Merge the base"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, made := proposingOn(t)
			wt := gitRepo{t, task.Worktree()}
			p := splitProposal{worker.ProposedSplit{SplitPlan: splitInTwo(made)}, Record{Payload: &CallEnded{Head: string(made[2])}}}
			c.change(f, wt)

			got, err := commitsNow(task, p)
			if err != nil {
				t.Fatal(err)
			}
			now := func(subjects []string) (lines []string) {
				for _, s := range subjects {
					if !strings.HasPrefix(s, "(") {
						s = wt.shortSHAOf(s) + " " + s
					}
					lines = append(lines, s)
				}
				return lines
			}
			for i, want := range c.ofPiece {
				if !slices.Equal(got.ofPiece[i], now(want)) {
					t.Errorf("piece %d's commits are %q, want %q", i+1, got.ofPiece[i], now(want))
				}
			}
			if !slices.Equal(got.inNone, now(c.inNone)) {
				t.Errorf("the commits in no piece are %q, want %q", got.inNone, now(c.inNone))
			}
		})
	}
}

// A comment the user deleted before crew could tell when it was made takes nothing.
func TestADeletedCommentTakesNoPieces(t *testing.T) {
	f, task, _, _ := splitProposed(t, "no")
	f.comments(t, task, 6, "Take them.", inAMinute())
	f.fakes.gh.Comments = slices.DeleteFunc(f.fakes.gh.Comments, func(cm fakeComment) bool { return cm.ID == 6 })
	f.driveTurns(t, task, takingTurns(t, taking("6")))

	ends := endsOf(t, task, worker.Answering{})
	if why := "split_chosen says comment 6 takes the pieces proposed, but it's no longer on the PR"; !slices.ContainsFunc(ends, func(e CallEnded) bool { return e.Outcome == callRefused && e.Why == why }) {
		t.Errorf("the calls ended with %+v, want one refused since %q", ends, why)
	}
}

// Whether the comment came after the pieces waits for GitHub. The next driver finishes
// from the same call's return.
func TestTakingThePiecesWaitsForGitHub(t *testing.T) {
	f, task, _, _ := splitProposed(t, "no")
	f.comments(t, task, 6, "Take them.", inAMinute())
	a := takingTurns(t, func() string {
		f.fakes.gh.Down = true
		return taking("6")()
	})
	f.driveTurns(t, task, a)
	wantHolds(t, "drive.log", f.driveLog(t), "answering waits on origin or GitHub")
	if asks := openPieces(t, task); len(asks) > 0 {
		t.Errorf("crew asks the lead %q before GitHub can be reached", asks)
	}
	f.fakes.gh.Down = false
	f.driveTurns(t, task, a)
	if asks := openPieces(t, task); len(asks) != 1 {
		t.Errorf("crew asks the lead %q, want one ask", asks)
	}
	wantAnswered(t, task, []string{"5"}, []string{"6"})
}

// A driver stopped at any point after the call returned leaves the next one to finish:
// one reply, and one ask.
func TestAStopWhileThePiecesAreTakenAsksTheLeadOnce(t *testing.T) {
	stops := map[string]func(*testing.T, testCrew, Task){
		"as GitHub takes the reply": func(t *testing.T, f testCrew, _ Task) {
			f.fakes.gh.Posted = func() {
				f.fakes.gh.Posted = nil
				runtime.Goexit()
			}
		},
	}
	for stop, s := range splitStops {
		stops[stop] = func(t *testing.T, f testCrew, task Task) { s.at(t, f, task) }
	}
	for stop, at := range stops {
		t.Run(stop, func(t *testing.T) {
			nothingLeftRunning(t)
			f, task, _, _ := splitProposed(t, "yes")
			f.comments(t, task, 6, "Take them.", inAMinute())
			a := takingTurns(t, func() string {
				at(t, f, task)
				return taking("6")()
			})
			f.driveUntilDead(task, a)
			os.Remove(f.path(".git", "hooks", "pre-commit"))
			f.driveTurns(t, task, a)

			if asks := openPieces(t, task); len(asks) != 1 {
				t.Errorf("crew asks the lead %q, want one ask", asks)
			}
			wantAnswered(t, task, []string{"5"}, []string{"6"})
			f.wantPosted(t, "comment 5 in the conversation", "comment 6 in the conversation")
			wantSteps(t, task, "answering 1", "handing-over", "with-user", "answering 2", "split-chosen")
		})
	}
}

// A call of Answering is told the pieces a comment may take, and the commits that the
// pieces it proposes must hold.
func TestAnsweringIsToldThePiecesProposed(t *testing.T) {
	f, task, _, made := splitAskedFor(t, "yes")
	a := takingTurns(t, proposing("5", splitInTwo(made)), replying("6"))
	f.driveTurns(t, task, a)
	f.comments(t, task, 6, "Why a page?", inAMinute())
	calls := f.driveTurns(t, task, a)
	if len(calls) != 2 {
		t.Fatalf("crew made %d calls, want 2", len(calls))
	}
	wantHolds(t, "the first call's prompt", calls[0].Prompt, "A comment listed above may take them:\n\nNone.\n",
		"- "+string(made[0])+" work\n- "+string(made[1])+" Parse and show zones\n- "+string(made[2])+" Style the page\n")
	wantHolds(t, "the next call's prompt", calls[1].Prompt, "Proposed in answer to `comment 5`:\n\nWhat got in the way: The parser and the page it feeds came together.\n\nPiece 1: Read dates in any format\n")
}
