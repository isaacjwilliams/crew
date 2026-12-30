package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A longPiece is a criterion's evidence that holds a long log, which the PR's reader can
// do without: opens and closes are all that it has to say.
type longPiece struct {
	criterion          int
	opens, log, closes string
}

func (p longPiece) shows() string { return p.opens + p.log + p.closes }

// shorter is what p shows without its log.
func (p longPiece) shorter() string { return p.opens + p.closes }

// pieceOf is evidence for criterion, length characters long. A check that wasn't run
// leaves steps for the reviewer.
func pieceOf(criterion, length int, ran bool) longPiece {
	p := longPiece{
		criterion: criterion,
		opens:     fmt.Sprintf("Ran `go test -run Gate%d ./...`: %d passed, 1 skipped. [Its page](https://example.com/shots/%[1]d.png) shows it.", criterion, 40+criterion),
	}
	if !ran {
		p.opens = fmt.Sprintf("It needs a browser. [The page](https://example.com/shots/%d.png) is what to look for.", criterion)
		p.closes = "\n\nTo try: open the list.\n\n1. Go to page 2.\n2. Check that it starts at row 51."
	}
	const opening, closing = "\n\n```\n", "\n```"
	p.log = opening + strings.Repeat(".", length-utf8.RuneCountInString(p.shows()+opening+closing)) + closing
	return p
}

// recordLong records evidence as long as lengths for the task's criteria, on its
// branch as it is, and adds a criterion to the brief for each that has none. The third,
// a user check, isn't run.
func (f testCrew) recordLong(t *testing.T, task Task, lengths ...int) []longPiece {
	t.Helper()
	const last = "- User check: it looks right.\n"
	more := last
	for n := 4; n <= len(lengths); n++ {
		more += fmt.Sprintf("- It holds for case %d.\n", n)
	}
	if err := os.WriteFile(task.Path, []byte(strings.Replace(contents(t, task.Doc), last, more, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	head := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
	var pieces []longPiece
	for i, length := range lengths {
		p := pieceOf(i+1, length, i != 2)
		pieces = append(pieces, p)
		add(t, task, Record{Payload: &CriterionEvidence{Criterion: i + 1, Commit: head, Ran: i != 2, Shows: p.shows()}})
	}
	f.unlock()
	return pieces
}

// gathersLong is a gathering call's turn on the head it finds, whose first two checks give
// first and second.
func gathersLong(wt gitRepo, first, second longPiece) func() string {
	return func() string {
		evidence := checked(wt.git("rev-parse", "HEAD"))
		evidence[0].Shows, evidence[1].Shows = first.shows(), second.shows()
		return gathers(evidence)()
	}
}

// shorterFor is a shorter text for the evidence the criterion has on record now.
func shorterFor(t *testing.T, task Task, criterion int, shows string) worker.ShorterEvidence {
	t.Helper()
	return worker.ShorterEvidence{ID: recordedEvidence(recordsAfter(t, task, 0))[criterion].ID, Shows: shows}
}

// shortens is a turn that takes the log out of each of pieces.
func shortens(t *testing.T, task Task, pieces ...longPiece) func() string {
	return func() string {
		var shorter []worker.ShorterEvidence
		for _, p := range pieces {
			shorter = append(shorter, shorterFor(t, task, p.criterion, p.shorter()))
		}
		return returning(worker.EvidenceShortened{Evidence: shorter})
	}
}

// itemOnPR is the criterion's item in the Evidence list of body, without its indent: the
// line that names the criterion, then what its check showed.
func itemOnPR(t *testing.T, body string, criterion int) string {
	t.Helper()
	marker := fmt.Sprintf("%d. ", criterion)
	_, list, _ := strings.Cut(body, "\n"+evidenceHeading+"\n")
	_, item, ok := strings.Cut(list, "\n"+marker)
	if !ok {
		t.Fatalf("the PR's Evidence list has no criterion %d:\n%s", criterion, list)
	}
	item, _, _ = strings.Cut(item, fmt.Sprintf("\n%d. ", criterion+1))
	return strings.TrimSpace(strings.ReplaceAll(item, "\n"+strings.Repeat(" ", len(marker)), "\n"))
}

// fitsOnThePR checks that the PR's body is one GitHub takes, and logs its length.
func (f testCrew) fitsOnThePR(t *testing.T) string {
	t.Helper()
	body := f.fakes.gh.PRs[0].Body
	length := utf8.RuneCountInString(body)
	t.Logf("the PR's body is %d characters long; GitHub takes 65536", length)
	if length > 65536 {
		t.Errorf("the PR's body is %d characters long, more than GitHub takes", length)
	}
	return body
}

// A task whose evidence is far too long for its PR, as 228-worker-steps-design's was,
// gets its PR opened with nobody recording anything. Each criterion still says whether
// its check ran, what ran and its result, what's left to try, its link and its commit,
// and all of the evidence stays on record.
func TestAPROpensWithEvidenceThatWasTooLongForIt(t *testing.T) {
	f, task := openingTask(t)
	pieces := f.recordLong(t, task, 3112, 4381, 5028, 8290, 13093, 7411, 3920, 6553, 15786, 19265, 8514)
	a := takingTurns(t, shortens(t, task, pieces...), replies(prText))
	f.drivesToTheUser(t, task, a, "shortening-evidence", "opening-pr")
	wantMoves(t, task, moveEvidenceTooLong, "Shortened", moveNoReview, moveHandedOver)

	f.theOnePR(t, task, "main")
	body := f.fitsOnThePR(t)
	head := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
	kept := recordedEvidence(recordsAfter(t, task, 0))
	for i, criterion := range task.AcceptanceCriteria() {
		p := pieces[i]
		if !strings.Contains(a.started[0].Prompt, p.shows()) {
			t.Errorf("the call that shortens isn't given all of criterion %d's evidence", p.criterion)
		}
		notRun := ""
		if p.criterion == 3 {
			notRun = "Not run here: for the reviewer to check.\n\n"
		}
		want := fmt.Sprintf("%s (on %s)\n\n%s%s", criterion, cut(head, 12), notRun, p.shorter())
		got := itemOnPR(t, body, p.criterion)
		if got != want {
			t.Errorf("the PR says of criterion %d\n%s\nwant\n%s", p.criterion, got, want)
		}
		if shows := kept[p.criterion].Evidence().Shows; shows != p.shows() {
			t.Errorf("criterion %d's evidence on record is now\n%s", p.criterion, shows)
		}
		t.Logf("criterion %d: %d characters on record; the PR has %d:\n%s", p.criterion, len(p.shows()), len(got), got)
	}
}

// Whatever makes an open PR's body too long, its next hand-over writes one that GitHub
// takes.
func TestAHandOverShortensEvidenceThatIsTooLongForThePR(t *testing.T) {
	longBody := "Adds paging.\n\n" + strings.Repeat("It pages.\n", 1500) + "That's all."
	for name, c := range map[string]struct {
		setUp func(t *testing.T) (testCrew, Task, []func() string)
		calls []string
		holds string // in the PR's body
	}{
		"a new body": {func(t *testing.T) (testCrew, Task, []func() string) {
			f, task, _ := withUserTask(t)
			pieces := f.recordLong(t, task, 25000, 25000, 5000)
			commented(t, task, 1, convo("5", "Say how it pages."))
			return f, task, []func() string{replies(returning(worker.Answered{Replies: repliesTo("5"), PRBody: longBody})), shortens(t, task, pieces[:2]...)}
		}, []string{"answering", "shortening-evidence"}, longBody},
		"evidence gathered again": {func(t *testing.T) (testCrew, Task, []func() string) {
			f, task, wt := gatheringTask(t)
			f.set(t, task, "auto_review", "no") // so the hand-over is next
			first, second := pieceOf(1, 40000, true), pieceOf(2, 40000, true)
			return f, task, []func() string{gathersLong(wt, first, second), shortens(t, task, first, second)}
		}, []string{"gathering-evidence", "shortening-evidence"}, "Adds paging."},
		"the commits no review has read": {func(t *testing.T) (testCrew, Task, []func() string) {
			f, task, wt := unreviewedTask(t, "1")
			ranReviews(t, task, wt, 1)
			f.enter(t, task, worker.GatheringEvidence{})
			// These fill all the room there is, until the hand-over tells of the fix.
			first, second := pieceOf(1, 24000, true), pieceOf(2, 24000, true)
			var records []Record
			for _, e := range recorded(checked(wt.git("rev-parse", "HEAD"))) {
				records = append(records, Record{Payload: &e})
			}
			records[0].Evidence().Shows, records[1].Evidence().Shows = first.shows(), second.shows()
			p, err := f.ledgerProject(task.Project())
			if err != nil {
				t.Fatal(err)
			}
			fit := evidenceFitIn(p, task, records, unreadWork{})
			second = pieceOf(2, 24000+fit.room-fit.length, true)
			return f, task, []func() string{gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersLong(wt, first, second), shortens(t, task, second)}
		}, []string{"gathering-evidence", "fixing-evidence", "gathering-evidence", "shortening-evidence"}, "Sort it"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, turns := c.setUp(t)
			f.drivesToTheUser(t, task, takingTurns(t, turns...), c.calls...)
			wantLastMoves(t, task, moveEvidenceTooLong, "Shortened", moveHandedOver)
			if body := f.fitsOnThePR(t); !strings.Contains(body, c.holds) {
				t.Errorf("the PR's body lacks %.80q", c.holds)
			}
		})
	}
}

// asksToDrop is a return that asks whether to drop a link.
const asksToDrop = `{"question":"The links alone are too long. Drop the first?"}`

// Evidence that can't be made to fit goes to the lead in one question, which says by how
// much it's too long. The answer lifts what crew holds the shorter text to, and the
// step's call can't ask again.
func TestTheLeadSettlesEvidenceThatCantFit(t *testing.T) {
	f, task := openingTask(t)
	pieces := f.recordLong(t, task, 30000, 30000, 5000)
	dropsLink := returning(worker.EvidenceShortened{Evidence: []worker.ShorterEvidence{shorterFor(t, task, 1, "41 passed, 1 skipped.")}})
	a := takingTurns(t, replies(dropsLink), replies(asksToDrop), replies(asksToDrop), replies(dropsLink), replies(prText))
	drive := func() {
		t.Helper()
		if err := f.drive(task, a, stepPrompt); err != nil {
			t.Fatal(err)
		}
	}
	drive()
	fit, err := driver{Crew: f.Crew, task: task}.evidenceFit(recordsAfter(t, task, 0))
	if err != nil {
		t.Fatal(err)
	}
	q := openQuestion(t, task)
	want := fmt.Sprintf("crew can't put all the task's evidence on its PR: the PR's Evidence list is %d characters long, %d more than its body has room for.\n\nThe links alone are too long. Drop the first?",
		fit.length, fit.length-fit.room)
	if q == nil || q.For != "lead" || q.Text != want {
		t.Fatalf("the task's question is %+v, want the lead asked %q", q, want)
	}
	drive() // nothing has changed, so it waits
	if len(a.started) != 2 {
		t.Fatalf("crew started %d calls before the answer, want 2", len(a.started))
	}

	answerOpen(t, task, "Drop it.")
	f.unlock()
	f.drivesToTheUser(t, task, a, "shortening-evidence", "shortening-evidence", "opening-pr")
	wantMoves(t, task, moveEvidenceTooLong, "Asked", "Answered", "Shortened", moveNoReview, moveHandedOver)
	if told := a.started[2].Prompt; !strings.Contains(told, "Drop it.") {
		t.Errorf("the call after the answer is told\n%.2000s\nwant the answer", told)
	}
	wantWhys := []string{
		`criterion 1's shorter text (shows) drops or changes the link "](https://example.com/shots/1.png)": keep it exactly as it is, with all that touches it`,
		"it asks a question, but an earlier call's question has its answer: do what that says, and return a result",
	}
	if whys := (returnsBody{task: task}).refusals(t); strings.Join(whys, "\n") != strings.Join(wantWhys, "\n") {
		t.Errorf("crew refused the returns for %q, want %q", whys, wantWhys)
	}
	body := f.fitsOnThePR(t)
	if got := itemOnPR(t, body, 1); !strings.HasSuffix(got, "\n\n41 passed, 1 skipped.") {
		t.Errorf("the PR says of criterion 1\n%s\nwant the text the lead's answer allowed", got)
	}
	if got := itemOnPR(t, body, 2); !strings.HasSuffix(got, pieces[1].shows()) {
		t.Error("the PR doesn't have all of criterion 2's evidence, which fits as it is")
	}
}

// Calls that never return a list that fits end in crew's own question, which goes to the
// lead with how much too long the list is.
func TestTheLeadIsAskedWhenNoCallMakesTheEvidenceFit(t *testing.T) {
	f, task := openingTask(t)
	f.recordLong(t, task, 60000, 5000, 5000)
	tooLittle := replies(returning(worker.EvidenceShortened{Evidence: []worker.ShorterEvidence{shorterFor(t, task, 1, pieceOf(1, 59000, true).shows())}}))
	if err := f.drive(task, takingTurns(t, tooLittle, tooLittle, tooLittle), stepPrompt); err != nil {
		t.Fatal(err)
	}
	q := openQuestion(t, task)
	if q == nil || q.For != "lead" || q.Kind != QuestionRetryLimit || !strings.HasPrefix(q.Text, "crew can't put all the task's evidence on its PR: the PR's Evidence list is ") {
		t.Errorf("the task's question is %+v, want crew's to the lead with the list's length", q)
	}
}

// Only an answer to a call's own question is sure to be about the evidence. crew asks at
// the retry limit after an outage too, or after returns it couldn't read, as here.
func TestLeadHasAnswered(t *testing.T) {
	for name, c := range map[string]struct {
		question Question
		want     bool
	}{
		"a call's question":                {Question{Kind: QuestionWorker, Asker: "worker"}, true},
		"crew's at the retry limit":        {Question{Kind: QuestionRetryLimit, Asker: "crew"}, false},
		"crew's about uncommitted changes": {Question{Kind: QuestionEdits, Asker: "crew"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := evidenceCrew(t)
			step := worker.ShorteningEvidence{Then: worker.OpeningPR{}}
			f.enter(t, task, step)
			entries := entriesInOrder(recordsAfter(t, task, 0))
			call := add(t, task, Record{Payload: &Called{Step: entries[len(entries)-1].ID, Session: "a", Host: "here"}})
			add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callRefused, Why: "it returned neither a result nor a question"}})
			c.question.For, c.question.Text = "lead", "What next?"
			asked := add(t, task, Record{Payload: &c.question})
			f.moves(t, task, "Asked", worker.Blocked{Question: asked.ID, Then: step})
			if leadHasAnswered(recordsAfter(t, task, 0)) {
				t.Error("leadHasAnswered = true before the answer")
			}
			answerOpen(t, task, "Drop it.")
			f.moves(t, task, "Answered", step)
			if got := leadHasAnswered(recordsAfter(t, task, 0)); got != c.want {
				t.Errorf("leadHasAnswered = %v after the answer, want %v", got, c.want)
			}
		})
	}
}

// A question returned with uncommitted changes in the worktree isn't asked with crew's own
// about those. The next call asks it, so the lead is told how much too long the list is,
// and the answer lets the link go.
func TestAQuestionLeftWithEditsIsAskedByTheNextCall(t *testing.T) {
	f, task := openingTask(t)
	f.recordLong(t, task, 60000, 5000, 5000)
	wt := gitRepo{t, task.Worktree()}
	drops := func() string {
		return returning(worker.EvidenceShortened{Evidence: []worker.ShorterEvidence{shorterFor(t, task, 1, "41 passed.")}})
	}
	a := takingTurns(t, func() string {
		wt.write("stray.txt", "left behind\n")
		return asksToDrop
	}, replies(asksToDrop), drops, replies(prText))
	drive := func() {
		t.Helper()
		if err := f.drive(task, a, stepPrompt); err != nil {
			t.Fatal(err)
		}
	}
	drive()
	if q := openQuestion(t, task); q == nil || q.Kind != QuestionEdits || strings.Contains(q.Text, "Drop the first?") {
		t.Fatalf("the task's question is %+v, want crew's about the changes alone", q)
	}
	wt.git("rm", "-qf", "stray.txt")
	answerOpen(t, task, "I removed the file.")
	f.unlock()
	drive()
	if q := openQuestion(t, task); q == nil || q.Kind != QuestionWorker || !strings.Contains(q.Text, "characters long") || !strings.Contains(q.Text, "Drop the first?") {
		t.Fatalf("the task's question is %+v, want the call's, with the list's length", q)
	}
	answerOpen(t, task, "Drop it.")
	f.unlock()
	f.drivesToTheUser(t, task, a, "shortening-evidence", "opening-pr")
}

// A step whose evidence fits by the time crew comes to it makes no call.
func TestEvidenceThatFitsAgainIsntShortened(t *testing.T) {
	f, task := openingTask(t)
	f.recordLong(t, task, 60000, 5000, 5000)
	a := takingTurns(t, replies(asksToDrop), replies(prText))
	if err := f.drive(task, a, stepPrompt); err != nil {
		t.Fatal(err)
	}
	f.recordLong(t, task, 5000, 5000, 5000)
	answerOpen(t, task, "It ran again, and says less now.")
	f.unlock()
	f.drivesToTheUser(t, task, a, "opening-pr")
	wantMoves(t, task, moveEvidenceTooLong, "Asked", "Answered", "Fits", moveNoReview, moveHandedOver)
}

// Evidence can grow while the PR's text waits for GitHub. The PR then opens with a text
// written after the evidence was shortened.
func TestEvidenceThatGrowsWhileThePRWaitsIsShortened(t *testing.T) {
	f, task := openingTask(t)
	var pieces []longPiece
	a := takingTurns(t, replies(prText), func() string { return shortens(t, task, pieces...)() }, replies(prText))
	f.fakes.gh.Down = true
	if err := f.drive(task, a, stepPrompt); err != nil {
		t.Fatal(err)
	}
	f.fakes.gh.Down = false
	pieces = f.recordLong(t, task, 60000, 5000, 5000)
	f.drivesToTheUser(t, task, a, "shortening-evidence", "opening-pr")
	f.theOnePR(t, task, "main")
	f.fitsOnThePR(t)
}

// A check recorded again while its evidence is being shortened gives new evidence. The PR
// never shows the old result for it, and the next call is given the new one.
func TestEvidenceRecordedAgainMeanwhileIsShortenedAfresh(t *testing.T) {
	for name, afterTheCheck := range map[string]bool{"while the call runs": false, "after crew checked its return": true} {
		t.Run(name, func(t *testing.T) {
			f, task := openingTask(t)
			before := f.recordLong(t, task, 60000, 5000, 5000)[0]
			again := before
			again.opens = "2 failed. [Its page](https://example.com/shots/1.png) shows it."
			recordAgain := func() {
				head := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
				add(t, task, Record{Payload: &CriterionEvidence{Criterion: 1, Commit: head, Ran: true, Shows: again.shows()}})
			}
			first := func() string {
				defer recordAgain()
				return shortens(t, task, before)()
			}
			if afterTheCheck {
				first = shortens(t, task, before)
				var once sync.Once
				swapReading(t, func(step worker.ShorteningEvidence) reading {
					return func(b json.RawMessage) (returned, error) {
						got, err := readShortened(step)(b)
						check := got.stepCheck
						got.stepCheck = func(d driver, records []Record) error {
							defer once.Do(recordAgain)
							return check(d, records)
						}
						return got, err
					}
				})
			}
			a := takingTurns(t, first, shortens(t, task, again), replies(prText))
			f.drivesToTheUser(t, task, a, "shortening-evidence", "shortening-evidence", "opening-pr")
			if !strings.Contains(a.started[1].Prompt, again.shows()) {
				t.Error("the second call isn't given the new evidence")
			}
			if got := itemOnPR(t, f.fitsOnThePR(t), 1); !strings.HasSuffix(got, "\n\n"+again.shorter()) {
				t.Errorf("the PR says of criterion 1\n%s\nwant what its new evidence shows", got)
			}
		})
	}
}

// Where PRs follow the repo's own conventions, they have no Evidence list, so no
// evidence is too long.
func TestEvidenceIsNeverTooLongForAPRWithNoList(t *testing.T) {
	f, task := openingTask(t)
	f.setting(t, "PR_CONVENTIONS=repo")
	f.recordLong(t, task, 60000, 60000, 5000)
	f.drivesToTheUser(t, task, takingTurns(t, replies(returning(worker.PRText{Title: "Page the list", Body: "Fixes #12"}))), "opening-pr")
}

// crew hand-over sends the PR no body that GitHub won't take, and says what does.
func TestHandOverRefusesEvidenceTooLongForThePR(t *testing.T) {
	f, task := draftToHandOver(t)
	f.recordLong(t, task, 60000, 5000, 5000)
	before := f.fakes.gh.PRs[0].Body
	err := cmdHandOver(f.Crew, []string{testTask})
	const want = "more than its body has room for: crew drive " + testTask + " has it shortened, then hands over"
	if err == nil || !strings.Contains(err.Error(), "the PR's Evidence list is ") || !strings.Contains(err.Error(), want) {
		t.Errorf("hand-over with evidence too long for the PR = %v, want it refused with how long it is, and %q", err, want)
	}
	if f.fakes.gh.PRs[0].Body != before {
		t.Error("the refused hand-over changed the PR's body")
	}
}

// Each shorter text keeps what the PR's reader needs of its evidence, unless the lead has
// answered a call's question.
func TestCheckShortened(t *testing.T) {
	const (
		log     = "\n\n```\nok ok ok ok ok ok ok ok ok ok\n```"
		ran     = "`curl localhost:3000`: ok. [Shot](https://example.com/1.png), and CI at https://example.com/ci/7." + log
		toCheck = "It needs a browser, which this machine lacks.\n\nTo try: open the list.\n\n1. Go to page 2."
	)
	type shorter struct {
		criterion int
		shows     string
	}
	for name, c := range map[string]struct {
		answered bool
		returns  []shorter
		whys     []string
	}{
		"the log dropped":     {false, []shorter{{1, "`curl`: ok. [Its shot](https://example.com/1.png), and https://example.com/ci/7."}}, nil},
		"the steps kept":      {false, []shorter{{3, "It needs a browser.\n\nTo try: open the list.\n\n1. Go to page 2."}}, nil},
		"none, when it fits":  {false, []shorter{}, nil},
		"a failed check's":    {false, []shorter{{2, "ok"}}, []string{`it shortens the evidence "<its ID>", which isn't on the PR's list: shorten only what crew gives you with this`}},
		"one criterion twice": {true, []shorter{{1, "ok"}, {1, "ok"}}, []string{"it shortens criterion 1's evidence more than once"}},
		"blank":               {false, []shorter{{1, " \n"}}, []string{"criterion 1's shorter text (shows) is blank"}},
		"no shorter": {false, []shorter{{1, ran}},
			[]string{"criterion 1's shorter text (shows) isn't shorter than what's on record: leave the criterion out to show that as it is"}},
		"a code block left open": {false, []shorter{{1, "[Shot](https://example.com/1.png), https://example.com/ci/7.\n\n```\nok"}},
			[]string{"criterion 1's shorter text (shows) never closes a code block"}},
		"links and the steps dropped": {false, []shorter{{1, "ok"}, {3, "To try: open the list."}}, []string{
			`criterion 1's shorter text (shows) drops or changes the link "](https://example.com/1.png),": keep it exactly as it is, with all that touches it`,
			`criterion 1's shorter text (shows) drops or changes the link "https://example.com/ci/7.": keep it exactly as it is, with all that touches it`,
			`criterion 3's shorter text (shows) changes what's left for the reviewer: keep it word for word, from "To try:" to the end`,
		}},
		"a link moved into code": {false, []shorter{{1, "`[Shot](https://example.com/1.png), https://example.com/ci/7. `"}}, []string{
			`criterion 1's shorter text (shows) has the link "](https://example.com/1.png)," only in code, or indented as code is: keep it outside`,
			`criterion 1's shorter text (shows) has the link "https://example.com/ci/7." only in code, or indented as code is: keep it outside`,
		}},
		"more after the steps": {false, []shorter{{3, "To try: open the list.\n\n1. Go to page 2.\n\nOr not."}},
			[]string{`criterion 3's shorter text (shows) changes what's left for the reviewer: keep it word for word, from "To try:" to the end`}},
		"both dropped, as the lead said": {true, []shorter{{1, "ok"}, {3, "To try: open the list."}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, sha := evidenceCrew(t)
			step := worker.ShorteningEvidence{Then: worker.OpeningPR{}}
			f.enter(t, task, step)
			add(t, task, Record{Payload: &CriterionEvidence{Criterion: 1, Commit: sha, Ran: true, Shows: ran}})
			add(t, task, Record{Payload: &CriterionEvidence{Criterion: 2, Commit: sha, Ran: true, Failed: true, Shows: "FAIL, " + ran}})
			add(t, task, Record{Payload: &CriterionEvidence{Criterion: 3, Commit: sha, Shows: toCheck}})
			if c.answered {
				q := workersQuestion(task)
				q.Text = "Drop the link?"
				asked := add(t, task, Record{Payload: &q})
				f.moves(t, task, "Asked", worker.Blocked{Question: asked.ID, Then: step})
				answerOpen(t, task, "Yes.")
				f.moves(t, task, "Answered", step)
			}
			var returns worker.EvidenceShortened
			for _, s := range c.returns {
				returns.Evidence = append(returns.Evidence, shorterFor(t, task, s.criterion, s.shows))
			}
			for i := range c.whys {
				c.whys[i] = strings.Replace(c.whys[i], "<its ID>", returns.Evidence[0].ID, 1)
			}
			wantRefusal(t, checkShortened(driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0), returns), c.whys...)
		})
	}
}

// Evidence recorded by hand may leave a check to the reviewer with no steps to try.
func TestAReasonWithNoStepsToTryMayBeShortened(t *testing.T) {
	item := listedEvidence{number: 1, record: Record{Payload: &CriterionEvidence{Criterion: 1, Shows: "It needs a browser, which this machine lacks."}}}
	wantRefusal(t, item.checkShorter("It needs a browser.", false))
}

// A shorter text keeps a link only as it's written, and outside code when it was. Whatever
// the Markdown around it, none passes that's gone, leads elsewhere or no longer links.
func TestAShorterTextKeepsEachLinkAsItsWritten(t *testing.T) {
	for name, c := range map[string]struct{ from, to string }{
		"its parentheses":          {"[Report](https://example.com/report(v1).html)", "[Report](https://example.com/report)"},
		"an escaped one":           {`[Report](https://example.com/result\)old.html)`, `[Report](https://example.com/result\)new.html)`},
		"its last character":       {"[Proof](https://example.com/proof_)", "[Proof](https://example.com/proof)"},
		"on a line of its own":     {"[Proof](\nhttps://example.com/proof_\n)", "[Proof](\nhttps://example.com/proof\n)"},
		"before a title":           {`[Proof](https://example.com/proof. "Its title")`, `[Proof](https://example.com/proof "Its title")`},
		"with a space":             {"[Proof](<https://example.com/my proof>)", "[Proof](<https://example.com/my other>)"},
		"with an escaped bracket":  {`[Proof](<https://example.com/a\> b>)`, `[Proof](<https://example.com/a\> c>)`},
		"in a definition":          {"[proof]: https://example.com/proof_", "[proof]: https://example.com/proof"},
		"in double quotes":         {`<a href="https://example.com/my proof_">it</a>`, `<a href="https://example.com/my proof">it</a>`},
		"in single quotes":         {`<a href='https://example.com/my proof_'>it</a>`, `<a href='https://example.com/my proof'>it</a>`},
		"with a backtick":          {"<a href=\"https://example.com/`a`\">it</a>", "<a href=\"https://example.com/`b`\">it</a>"},
		"no longer a link's":       {"[Proof](https://example.com/proof_)", "(https://example.com/proof_)"},
		"after a wrapped span":     {"`go test\n./...` passed. [Shot](https://example.com/1.png) shows `row 51`.", "`go test` passed: `row 51`."},
		"after a span with a tick": {"``echo `date`` ran. [Shot](https://example.com/1.png) shows `row 51`.", "It ran: `row 51`."},
		"after a one-line fence":   {"```go test``` passed.\n\n[Shot](https://example.com/1.png)", "It passed."},
		"touching a span":          {"[A](https://example.com/a)`go test` [B](https://example.com/b) `done`", "[A](https://example.com/a)`go test` `done`"},
		"in a code block":          {"```\nGET https://example.com/a 200\n```", "```\nGET 200\n```"},
		"now in code":              {"See https://example.com/proof", "See `https://example.com/proof`"},
		"now in wide backticks":    {"See https://example.com/proof", "See `` https://example.com/proof ``"},
		"now between backticks":    {"[Proof](https://example.com/proof)", "`\n[Proof](https://example.com/proof)\n`"},
		"now in a code block":      {"[Proof](https://example.com/proof)", "- ```\n\n  [Proof](https://example.com/proof)\n\n  ```"},
		"now indented as code":     {"[Proof](https://example.com/proof)", "    [Proof](https://example.com/proof)"},
		"an image's, not its link": {"[![Shot](https://example.com/1.png)](https://example.com/shots)", "[Shot](https://example.com/shots)"},
	} {
		t.Run(name, func(t *testing.T) {
			item := listedEvidence{number: 1, record: Record{Payload: &CriterionEvidence{Criterion: 1, Ran: true, Shows: "It holds, as this check's long output shows.\n\n" + c.from}}}
			if err := item.checkShorter("It holds.\n\n"+c.from, false); err != nil {
				t.Errorf("%q kept as it is is refused: %v", c.from, err)
			}
			if err := item.checkShorter("It holds.\n\n"+c.to, false); err == nil || !strings.Contains(err.Error(), "the link") {
				t.Errorf("%q made %q = %v, want it refused", c.from, c.to, err)
			}
		})
	}
}
