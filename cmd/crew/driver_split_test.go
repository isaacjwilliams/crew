package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// splitInTwo is a plan for a branch of three commits, whose pieces each take a
// part of the second.
func splitInTwo(made []worker.Commit) worker.SplitPlan {
	return worker.SplitPlan{
		InTheWay: "The parser and the page\nit feeds came together.",
		Pieces: []worker.Piece{
			{Title: "Read dates in any format", Gives: "People paste dates as they have them.", Commits: []worker.Commit{made[0], made[1]},
				Takes: "parse.go, and parse.go's part of the second commit", WhyClean: "It's the parser alone, in 200 lines."},
			{Title: "Show the date's zone", Gives: "People see which zone a date is in.", Commits: []worker.Commit{made[1], made[2]},
				Takes: "page.go, and page.go's part of the second commit", ToWrite: "The page's help text.", BuildsOn: "Read dates in any format", WhyClean: "It's one page, in 150 lines."},
		},
		Recommends: worker.ChoseSplit,
	}
}

// proposingOn is a task at ProposingSplit, past a MAX_PR_LINES of 4, whose
// branch has three commits of its own.
func proposingOn(t *testing.T, fields ...string) (testCrew, Task, []worker.Commit) {
	t.Helper()
	f := newTestCrew(t, "git")
	f.setting(t, "MAX_PR_LINES=4")
	task := f.enter(t, implemented(t, f.task(t, fields...)), worker.ProposingSplit{})
	wt := gitRepo{t, task.Worktree()}
	return f, task, append([]worker.Commit{worker.Commit(wt.commit("Parse dates", "parse.go", linesOf(3)))}, zoneCommits(wt)...)
}

// zoneCommits makes the last two of the three commits that splitInTwo's pieces share out.
func zoneCommits(wt gitRepo) []worker.Commit {
	return []worker.Commit{
		worker.Commit(wt.commit("Parse and show zones", "parse.go", linesOf(4), "page.go", linesOf(1))),
		worker.Commit(wt.commit("Style the page", "page.go", linesOf(2))),
	}
}

// The commits the prompt lists for the plan are the ones crew holds it to, on a
// parent rebased on origin and on one whose branch is gone.
func TestSplitPromptListsTheCommitsThePlanMustCarry(t *testing.T) {
	for name, move := range map[string]func(t *testing.T, f testCrew){"rebased": parentRebased, "gone": parentSquashMerged} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			wt := gitRepo{t, task.Worktree()}
			made := wt.git("log", "--reverse", "--format=- %H %s", "origin/"+parentBranch+"..HEAD")
			move(t, f)
			wt.git("fetch", "-q", "--prune", "origin")

			if prompt := f.stepPrompt(t, task, worker.ProposingSplit{}); !strings.Contains(prompt, "\n\n"+made+"\n3. ") {
				t.Errorf("the prompt doesn't list just\n%s\nin\n%s", made, prompt)
			}
			own, err := ownCommits(task)
			if err != nil || len(own) != len(strings.Split(made, "\n")) {
				t.Errorf("crew holds the plan to %q (%v), want the commits of\n%s", own, err, made)
			}
		})
	}
}

// A merge of the base is work of the branch's own only when it changes something itself.
func TestOwnCommitsLeaveOutAMergeThatOnlyBringsInTheBase(t *testing.T) {
	f, task, made := proposingOn(t)
	wt := gitRepo{t, task.Worktree()}
	wantOwn := func(want ...worker.Commit) {
		t.Helper()
		if own, err := ownCommits(task); err != nil || !slices.Equal(own, want) {
			t.Errorf("the branch's own commits are %q (%v), want %q", own, err, want)
		}
	}
	wt.mergeNewBase()
	wantOwn(made...)

	f.pushFromElsewhere(t, "main", "page.go", "package a // main's page\n")
	wt.git("fetch", "-q", "origin")
	if gitOK(wt.repo, "merge", "--no-edit", "origin/main") {
		t.Fatal("the merge of the base's page.go doesn't conflict")
	}
	settled := wt.commit("Merge the base", "page.go", "package a // both\n")
	wantOwn(append(made, worker.Commit(settled))...)
}

// Each case changes a plan crew takes into one it refuses, and gives the
// reasons.
func TestDriverRefusesASplitPlan(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]func(p *worker.SplitPlan, made []worker.Commit, base worker.Commit) []string{
		"one piece": func(p *worker.SplitPlan, made []worker.Commit, _ worker.Commit) []string {
			p.Pieces = p.Pieces[:1]
			p.Pieces[0].Commits = made
			return []string{"it proposes 1 piece, and a split takes two or more"}
		},
		"no pieces": func(p *worker.SplitPlan, made []worker.Commit, _ worker.Commit) []string {
			p.Pieces = []worker.Piece{}
			return []string{"it proposes 0 pieces, and a split takes two or more", "no piece carries the branch's commit " + string(made[0]),
				"no piece carries the branch's commit " + string(made[1]), "no piece carries the branch's commit " + string(made[2])}
		},
		"a commit of the base's": func(p *worker.SplitPlan, _ []worker.Commit, base worker.Commit) []string {
			p.Pieces[0].Commits = append(p.Pieces[0].Commits, base)
			return []string{"piece 1 names commit " + string(base) + ", which holds no work of the branch's own"}
		},
		"a commit two pieces name that isn't on the branch": func(p *worker.SplitPlan, _ []worker.Commit, _ worker.Commit) []string {
			unknown := worker.Commit(strings.Repeat("0123456789", 4))
			p.Pieces[0].Commits = append(p.Pieces[0].Commits, unknown)
			p.Pieces[1].Commits = append(p.Pieces[1].Commits, unknown)
			return []string{"it names commit " + string(unknown) + ", which isn't on the task's branch"}
		},
		"a commit left out": func(p *worker.SplitPlan, made []worker.Commit, _ worker.Commit) []string {
			p.Pieces[1].Commits = made[1:2]
			return []string{"no piece carries the branch's commit " + string(made[2])}
		},
		"a piece with no commit and nothing to write": func(p *worker.SplitPlan, _ []worker.Commit, _ worker.Commit) []string {
			p.Pieces = append(p.Pieces, worker.Piece{Title: "Docs", Gives: "A guide.", Commits: []worker.Commit{}, Takes: "nothing", WhyClean: "It's short."})
			return []string{"piece 3 carries none of the branch's commits"}
		},
		"a piece with no commit, all still to write": func(p *worker.SplitPlan, _ []worker.Commit, _ worker.Commit) []string {
			p.Pieces = append(p.Pieces, worker.Piece{Title: "Docs", Gives: "A guide.", Commits: []worker.Commit{}, Takes: "nothing", ToWrite: "All of it.", WhyClean: "It's short."})
			return []string{"piece 3 carries none of the branch's commits"}
		},
		"the same commits, with nothing to tell apart what each takes": func(p *worker.SplitPlan, made []worker.Commit, _ worker.Commit) []string {
			p.Pieces[0].Commits = made
			p.Pieces[1].Commits = []worker.Commit{made[2], made[0], made[1]}
			p.Pieces[1].Takes = " " + p.Pieces[0].Takes + "\n"
			return []string{"pieces 1 and 2 carry the same commits, and don't tell apart what each takes (takes)"}
		},
		"a piece that builds on a later one": func(p *worker.SplitPlan, _ []worker.Commit, _ worker.Commit) []string {
			p.Pieces[0].BuildsOn, p.Pieces[1].BuildsOn = p.Pieces[1].Title, ""
			return []string{`piece 1 builds on "Show the date's zone", which isn't an earlier piece's title`}
		},
		"two pieces of one title": func(p *worker.SplitPlan, _ []worker.Commit, _ worker.Commit) []string {
			p.Pieces[1].Title = p.Pieces[0].Title
			return []string{"pieces 1 and 2 have the same title"}
		},
		"nothing said": func(p *worker.SplitPlan, _ []worker.Commit, _ worker.Commit) []string {
			p.InTheWay = " "
			piece := &p.Pieces[1]
			piece.Title, piece.Gives, piece.Takes, piece.WhyClean = "", "", "", ""
			return []string{"it doesn't say what got in the way (in_the_way)", "piece 2 leaves title empty", "piece 2 leaves gives empty",
				"piece 2 leaves takes empty", "piece 2 leaves why_clean empty"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, made := proposingOn(t)
			base := worker.Commit(gitRepo{t, task.Worktree()}.git("rev-parse", "origin/main"))
			plan := splitInTwo(made)
			why := strings.Join(c(&plan, made, base), "\n")

			calls := f.driveTurns(t, task, takingTurns(t, func() string { return returning(plan) }))
			if ends := endsOf(t, task, worker.ProposingSplit{}); ends[0].Outcome != callRefused || ends[0].Why != why {
				t.Errorf("the call ended %s for\n%s\nwant it refused for\n%s", ends[0].Outcome, ends[0].Why, why)
			}
			if len(calls) != 2 || !strings.Contains(calls[1].Prompt, why) {
				t.Errorf("the calls were %+v, want a second told\n%s", calls, why)
			}
			if at := lastStep(t, task); at != "proposing-split" {
				t.Errorf("the task is at %s, want it still at proposing-split", at)
			}
		})
	}
}

// proposed is proposingOn once crew has taken splitInTwo and asked about it,
// with the question.
func proposed(t *testing.T, fields ...string) (testCrew, Task, Item) {
	t.Helper()
	f, task, made := proposingOn(t, fields...)
	f.driveTurns(t, task, takingTurns(t, func() string { return returning(splitInTwo(made)) }))
	questions := items(recordsAfter(t, task, 0), kindQuestion)
	if at := lastStep(t, task); at != "size-question" || len(questions) != 1 {
		t.Fatalf("the task is at %s with the questions %+v, want one at size-question", at, questions)
	}
	return f, task, questions[0]
}

// The question holds the branch's size and all the plan says, with each
// commit's subject. It waits on whoever leads the task's goal, or on the user,
// and until it's answered no call starts.
func TestDriverAsksWhetherToSplit(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		fields    []string
		waitsOn   string
		opensThem string
	}{
		"outside a goal": {nil, "user", "lead"},
		"in a goal":      {[]string{"goal: 004-dates"}, "goal-lead", "goal lead"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, q := proposed(t, c.fields...)
			short := strings.Fields(gitRepo{t, task.Worktree()}.git("log", "--reverse", "--format=%h", "origin/main..HEAD"))
			answer := "crew answer " + testTask + " <this question's ID> "
			want := `The branch changes 6 lines, past MAX_PR_LINES. Split it into these 2 pieces, or review it as it is?
What got in the way: The parser and the page it feeds came together.
Piece 1: Read dates in any format
  What a person gets: People paste dates as they have them.
  Commits:
    ` + short[0] + ` Parse dates
    ` + short[1] + ` Parse and show zones
  Takes: parse.go, and parse.go's part of the second commit
  Still to write: nothing
  Builds on: no other piece
  Why it should come back clean: It's the parser alone, in 200 lines.
Piece 2: Show the date's zone
  What a person gets: People see which zone a date is in.
  Commits:
    ` + short[1] + ` Parse and show zones
    ` + short[2] + ` Style the page
  Takes: page.go, and page.go's part of the second commit
  Still to write: The page's help text.
  Builds on: Read dates in any format
  Why it should come back clean: It's one page, in 150 lines.
The worker recommends splitting it.
Give the choice, and in quotes after it anything you want to say:
` + answer + `--split: the ` + c.opensThem + ` opens the pieces as tasks and abandons this one. What you say reaches the ` + c.opensThem + `.
` + answer + `--review: the branch is reviewed as it is. What you say is for its worker.`
			if got := *q.Question(); got != (Question{Kind: QuestionSplit, Asker: "worker", For: c.waitsOn, Text: want}) {
				t.Errorf("crew asked %s of %s:\n%s\nwant it asked of %s:\n%s", got.Kind, got.For, got.Text, c.waitsOn, want)
			}
			if calls := f.driveTurns(t, task, takingTurns(t)); len(calls) > 0 {
				t.Errorf("the open question let %d calls start", len(calls))
			}
		})
	}
}

// answerSplit answers the split question with given, through crew answer.
func answerSplit(t *testing.T, f testCrew, q Item, given ...string) {
	t.Helper()
	done := watchTerminal(t)
	err := cmdAnswer(f.Crew, append([]string{testTask, q.ID}, given...))
	if done(); err != nil {
		t.Fatal(err)
	}
}

// The recorded choice alone moves the task, whatever words came with it: to
// the observer, or to wait on an ask to open the pieces.
func TestDriverMovesByTheSplitChoice(t *testing.T) {
	for name, c := range map[string]struct {
		given []string
		at    string
		words string // what the ask to open the pieces passes on
	}{
		"split":                         {[]string{"--split"}, "split-chosen", ""},
		"split, with a change":          {[]string{"--split", "with one change: piece 1 takes\nthe help text."}, "split-chosen", "with one change: piece 1 takes\nthe help text."},
		"review, with words against it": {[]string{"--review", "yes, split it"}, "observing", ""},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, q := proposed(t, "goal: 004-dates")
			answerSplit(t, f, q, c.given...)
			f.driveTurns(t, task, takingTurns(t))
			if at := lastStep(t, task); at != c.at {
				t.Errorf("the task is at %s, want %s", at, c.at)
			}
			asks := items(recordsAfter(t, task, 0), kindQuestion)[1:]
			if c.at == "observing" {
				if len(asks) > 0 {
					t.Errorf("the choice to review left the asks %+v", asks)
				}
				return
			}
			text := "Split as question " + q.ID + " proposes: open its pieces as tasks and abandon this one."
			if c.words != "" {
				text += "\nWhat was said with the choice:\n" + c.words
			}
			if want := (Question{Kind: QuestionOpenPieces, Asker: "crew", For: "goal-lead", Text: text}); len(asks) != 1 || !asks[0].Open() || *asks[0].Question() != want {
				t.Errorf("the choice to split left the asks %+v, want one open: %+v", asks, want)
			}
		})
	}
}

// splitStops stop a driver as it asks about a split, and say whether the
// question and the move that waits on it are then on record. The question's
// item, for people, is written once they are.
var splitStops = map[string]struct {
	at    func(*testing.T, testCrew, Task) string
	moved bool
}{
	"writing the records":    {driverWriteFailures["a write"], false},
	"committing the records": {driverWriteFailures["the commit"], false},
	"writing the question's item": {func(t *testing.T, _ testCrew, task Task) string {
		failWrite(t, task.Path, 1)
		return ""
	}, true},
}

// However a driver is stopped as it asks whether to split, or asks to open the
// pieces, the question and the move that waits on it are on record together or
// not at all. The next driver asks what wasn't asked, and nothing twice.
func TestDriverStartedAgainAsksAboutASplitOnce(t *testing.T) {
	for asking, c := range map[string]struct {
		ready     func(t *testing.T) (testCrew, Task, *watchedAgent)
		inCall    bool // the driver asks once a call has returned
		from, to  string
		questions []QuestionKind
	}{
		"whether to split": {func(t *testing.T) (testCrew, Task, *watchedAgent) {
			f, task, made := proposingOn(t)
			return f, task, watched(t, agenttest.Returns(returning(splitInTwo(made))))
		}, true, "proposing-split", "size-question", []QuestionKind{QuestionSplit}},
		"to open the pieces": {func(t *testing.T) (testCrew, Task, *watchedAgent) {
			f, task, q := proposed(t)
			answerSplit(t, f, q, "--split")
			return f, task, watched(t)
		}, false, "size-question", "split-chosen", []QuestionKind{QuestionSplit, QuestionOpenPieces}},
	} {
		for stop, s := range splitStops {
			t.Run(asking+", stopped "+stop, func(t *testing.T) {
				f, task, a := c.ready(t)
				if c.inCall {
					a.during = func() { s.at(t, f, task) }
				} else {
					s.at(t, f, task)
				}
				check := func(when, at string, questions []QuestionKind) {
					t.Helper()
					var asked []QuestionKind
					for _, q := range items(recordsAfter(t, task, 0), kindQuestion) {
						asked = append(asked, q.Question().Kind)
					}
					if is := lastStep(t, task); is != at || !slices.Equal(asked, questions) {
						t.Errorf("%s, the task is at %s with the questions %q, want %s with %q", when, is, asked, at, questions)
					}
				}

				if err := f.driveWith(task, a); (err == nil) != s.moved {
					t.Errorf("the driver says %v, want an error: %t", err, !s.moved)
				}
				if s.moved {
					check("stopped", c.to, c.questions)
				} else {
					check("stopped", c.from, c.questions[:len(c.questions)-1])
				}
				os.Remove(f.path(".git", "hooks", "pre-commit"))
				if err := f.driveWith(task, watched(t)); err != nil {
					t.Fatal(err)
				}
				check("driven again", c.to, c.questions)
			})
		}
	}
}

const inThePR = "review it, and say in the PR why it's over the limit"

// choseReview answers a split question of task's with the choice to review the
// branch as it is, saying words, and leaves the driver to take it.
func (f testCrew) choseReview(t *testing.T, task Task, words string) Task {
	t.Helper()
	asked, err := task.ask("test", Question{Kind: QuestionSplit, Asker: "worker", For: "user", Text: "Split it?"})
	if err != nil {
		t.Fatal(err)
	}
	add(t, task, Record{Payload: &Answered{Question: asked[0].ID, Choice: worker.ChoseReview, Text: words}})
	return f.enter(t, task, worker.SizeQuestion{Question: asked[0].ID})
}

// choiceWords tells a call that words came with the choice to review as it is.
func choiceWords(words string) string {
	return "The branch is past its project's size limit, and the answer was to review it as it is. What was said with that answer:\n" +
		words + "\n\nDo what it asks of this step, and keep in mind what it asks of a later one."
}

// What's said with the choice to review the branch as it is reaches the worker's
// first call after it, whichever step makes that one, and no side call. A call
// that gives no return doesn't count as having told the session, and a session
// that lost the words with its earlier one is told them again.
func TestDriverTellsTheWorkerWhatWasSaidWithTheChoiceToReview(t *testing.T) {
	addressing, gathering := worker.AddressingObserver{}, worker.GatheringEvidence{}
	words := choiceWords(inThePR)
	foundNothing, tryDeclined := try{outcome: agenttest.Returns(foundNone)}, try{outcome: agenttest.Returns(declined)}
	for name, c := range map[string]struct {
		observer string // the task's pre_pr_review
		words    string
		tries    []try
		want     []made
	}{
		"the observer found something": {"yes", inThePR, []try{tryFound, tryDeclined, tryAsks}, []made{
			{"a", callReturned, told(worker.Observing{})},
			{"b", callReturned, told(addressing, words)},
			{"b", callReturned, told(gathering)},
		}},
		"the observer found nothing": {"yes", inThePR, []try{foundNothing, tryAsks}, []made{
			{"a", callReturned, told(worker.Observing{})},
			{"b", callReturned, told(gathering, words)},
		}},
		"the observer was skipped": {"no", inThePR, []try{tryAsks}, []made{
			{"a", callReturned, told(gathering, words)},
		}},
		"calls that gave no return": {"no", inThePR, []try{tryFails, tryExitsMidTurn, tryLimited, tryStopped, tryCannotResume, tryAsks}, []made{
			{"a", callFailed, told(gathering, words)},
			{"a", callDied, told(gathering, words)},
			{"a", callUsageLimited, told(gathering, words, cutShortTold)},
			{"a", callStopped, told(gathering, words, cutShortTold)},
			{"a", callCannotResume, told(gathering, words, stoppedTold)},
			{"b", callReturned, told(gathering, words, stoppedTold)},
		}},
		"a refused return, then the same session, not told again": {"no", inThePR, []try{tryRefused, tryFails, tryAsks}, []made{
			{"a", callRefused, told(gathering, words)},
			{"a", callFailed, refusalTold(noResult)},
			{"a", callReturned, told(gathering, refusalTold(noResult))},
		}},
		"a refused return, then a fresh session": {"no", inThePR, []try{tryRefused, tryCannotResume, tryAsks}, []made{
			{"a", callRefused, told(gathering, words)},
			{"a", callCannotResume, refusalTold(noResult)},
			{"b", callReturned, told(gathering, words, refusalTold(noResult))},
		}},
		"nothing said": {"yes", "", []try{tryFound, tryDeclined, tryAsks}, []made{
			{"a", callReturned, told(worker.Observing{})},
			{"b", callReturned, told(addressing)},
			{"b", callReturned, told(gathering)},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.choseReview(t, f.task(t, "risk: medium", "pre_pr_review: "+c.observer), c.words)
			wantMade(t, f.driveTries(t, task, c.tries), c.want)
		})
	}
}

// A conflict with the base, found on entering Observing, is settled in the
// worker's session, so that call is the first told.
func TestDriverTellsTheCallThatSettlesAConflictWhatWasSaidWithTheChoiceToReview(t *testing.T) {
	t.Parallel()
	f, task := baseCheckedTask(t, false)
	conflictingParent(t, f)
	f.choseReview(t, task, inThePR)
	wantMade(t, f.driveTries(t, task, []try{tryAsks}), []made{
		{"a", callReturned, pickUpTaskTold(task) + "\n\n" + told(worker.Resolving{}, choiceWords(inThePR), reasonTold("000-parent moved, and the rebase conflicts: page.go"))},
	})
}

// A worker session gone cold after a told call returned gives way to a fresh
// one, whose first call is told too.
func TestDriverTellsAFreshWorkerSessionWhatWasSaidWithTheChoiceToReview(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.choseReview(t, f.task(t, "risk: medium"), inThePR)
	f.moves(t, task, moveReviewAnyway, worker.AddressingObserver{})
	entered, _ := lastDriverRecord(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() != nil })
	at := time.Now().Add(-3 * time.Hour)
	call := add(t, task, Record{At: at, Payload: &Called{Step: entered.ID, Role: agent.Implementer, Session: "told", Fresh: true, Worker: true,
		Fingerprint: string(agent.Implementer), Host: "here"}})
	// A context this large goes cold after an hour.
	add(t, task, Record{At: at, Payload: &CallEnded{Call: call.ID, Outcome: callReturned, Result: json.RawMessage(addressed), Usage: agent.Usage{Context: 150_000}}})
	f.enter(t, task, worker.GatheringEvidence{})

	wantMade(t, f.driveTries(t, task, []try{tryAsks}), []made{
		{"a", callReturned, ""}, // made by hand
		{"b", callReturned, told(worker.GatheringEvidence{}, choiceWords(inThePR))},
	})
}

// Two clones may each answer the question. The task moves by the last answer, so
// the words told are that one's.
func TestDriverTellsTheWorkerTheWordsOfTheAnswerItMovedBy(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.choseReview(t, f.task(t, "risk: medium", "pre_pr_review: no"), "")
	question := items(recordsAfter(t, task, 0), kindQuestion)[0].ID
	add(t, task, Record{Payload: &Answered{Question: question, Choice: worker.ChoseReview, Text: inThePR}})
	wantMade(t, f.driveTries(t, task, []try{tryAsks}), []made{{"a", callReturned, told(worker.GatheringEvidence{}, choiceWords(inThePR))}})
}

// The session that proposed the split returned before the answer, so it's told
// when it carries on.
func TestDriverTellsTheSessionThatProposedTheSplitWhatWasSaid(t *testing.T) {
	f, task, made := proposingOn(t, "pre_pr_review: no")
	a := takingTurns(t, func() string { return returning(splitInTwo(made)) })
	f.driveTurns(t, task, a)
	answerSplit(t, f, items(recordsAfter(t, task, 0), kindQuestion)[0], "--review", inThePR)
	calls := f.driveTurns(t, task, a)
	if len(calls) != 2 || !calls[1].Resume || calls[1].Session != calls[0].Session || !strings.Contains(calls[1].Prompt, choiceWords(inThePR)) {
		t.Errorf("the calls were %+v, want a second that resumes the first's session, told %q", calls, inThePR)
	}
}

// What's said is about the first run: a fresh session is told until the PR's
// text is written, or the task is handed over when it has no PR.
func TestAFreshWorkerCallIsToldTheChoiceToReviewUntilThePRsText(t *testing.T) {
	text := worker.PRText{Title: "Pages", Objective: "Page.", Risk: "Low.", Revert: "Revert it.", Notes: "None."}
	for name, c := range map[string]struct {
		since func(t *testing.T, f testCrew, task Task)
		told  bool
	}{
		"the call that writes it": {func(*testing.T, testCrew, Task) {}, true},
		"a question from the call that writes it": {func(t *testing.T, _ testCrew, task Task) {
			returnedCall(t, task, worker.OpeningPR{}, json.RawMessage(asks))
		}, true},
		"the text is written": {func(t *testing.T, _ testCrew, task Task) {
			returnedCall(t, task, worker.OpeningPR{}, worker.Return[worker.PRText]{Result: &text})
		}, false},
		"handed over with no PR": {func(t *testing.T, f testCrew, task Task) {
			f.moves(t, task, moveHandedOver, worker.WithUser{})
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.choseReview(t, f.task(t), inThePR)
			f.moves(t, task, moveReviewAnyway, worker.OpeningPR{})
			c.since(t, f, task)
			want := told(worker.OpeningPR{})
			if c.told {
				want = told(worker.OpeningPR{}, choiceWords(inThePR))
			}
			if got := f.freshCallsPrompt(t, task, worker.OpeningPR{}, tries{}); got != want {
				t.Errorf("the call is told\n%s\nwant\n%s", got, want)
			}
		})
	}
}
