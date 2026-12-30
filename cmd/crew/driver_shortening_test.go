package main

import (
	"fmt"
	"os"
	"strings"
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

// shorter is p without its log.
func (p longPiece) shorter() worker.ShorterEvidence {
	return worker.ShorterEvidence{Criterion: p.criterion, Shows: p.opens + p.closes}
}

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

// shortens is a turn that takes the log out of each of pieces.
func shortens(pieces ...longPiece) func() string {
	var shorter []worker.ShorterEvidence
	for _, p := range pieces {
		shorter = append(shorter, p.shorter())
	}
	return replies(returning(worker.EvidenceShortened{Evidence: shorter}))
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
	a := takingTurns(t, shortens(pieces...), replies(prText))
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
		want := fmt.Sprintf("%s (on %s)\n\n%s%s", criterion, cut(head, 12), notRun, p.shorter().Shows)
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
			return f, task, []func() string{replies(returning(worker.Answered{Replies: repliesTo("5"), PRBody: longBody})), shortens(pieces[:2]...)}
		}, []string{"answering", "shortening-evidence"}, longBody},
		"evidence gathered again": {func(t *testing.T) (testCrew, Task, []func() string) {
			f, task, wt := gatheringTask(t)
			f.set(t, task, "auto_review", "no") // so the hand-over is next
			first, second := pieceOf(1, 40000, true), pieceOf(2, 40000, true)
			return f, task, []func() string{gathersLong(wt, first, second), shortens(first, second)}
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
			return f, task, []func() string{gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersLong(wt, first, second), shortens(second)}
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
	dropsLink := returning(worker.EvidenceShortened{Evidence: []worker.ShorterEvidence{{Criterion: 1, Shows: "41 passed, 1 skipped."}}})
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
		"criterion 1's shorter text (shows) drops the link to https://example.com/shots/1.png",
		"it asks a question, but this step's question has its answer: do what that says, and return a result",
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
	tooLittle := replies(returning(worker.EvidenceShortened{Evidence: []worker.ShorterEvidence{{Criterion: 1, Shows: pieceOf(1, 59000, true).shows()}}}))
	if err := f.drive(task, takingTurns(t, tooLittle, tooLittle, tooLittle), stepPrompt); err != nil {
		t.Fatal(err)
	}
	q := openQuestion(t, task)
	if q == nil || q.For != "lead" || q.Kind != QuestionRetryLimit || !strings.HasPrefix(q.Text, "crew can't put all the task's evidence on its PR: the PR's Evidence list is ") {
		t.Errorf("the task's question is %+v, want crew's to the lead with the list's length", q)
	}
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
	a := takingTurns(t, replies(prText), func() string { return shortens(pieces...)() }, replies(prText))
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
// answered the step's question.
func TestCheckShortened(t *testing.T) {
	const (
		log     = "\n\n```\n[a link](https://example.com/log)\nok ok ok ok ok ok ok ok ok ok\n```"
		ran     = "`curl http://localhost:3000`: ok. [Shot](https://example.com/1.png), and CI at https://example.com/ci/7." + log
		toCheck = "It needs a browser, which this machine lacks.\n\nTo try: open the list.\n\n1. Go to page 2."
	)
	type shorter = worker.ShorterEvidence
	for name, c := range map[string]struct {
		answered bool
		returns  []shorter
		whys     []string
	}{
		"the log dropped":     {false, []shorter{{Criterion: 1, Shows: "`curl`: ok. [Shot](https://example.com/1.png), [CI](https://example.com/ci/7)"}}, nil},
		"the steps kept":      {false, []shorter{{Criterion: 3, Shows: "It needs a browser.\n\nTo try: open the list.\n\n1. Go to page 2."}}, nil},
		"none, when it fits":  {false, []shorter{}, nil},
		"a criterion unknown": {false, []shorter{{Criterion: 4, Shows: "ok"}}, []string{"it shortens criterion 4's evidence, and the PR lists none for it"}},
		"a failed check's":    {false, []shorter{{Criterion: 2, Shows: "ok"}}, []string{"it shortens criterion 2's evidence, and the PR lists none for it"}},
		"one criterion twice": {true, []shorter{{Criterion: 1, Shows: "ok"}, {Criterion: 1, Shows: "ok"}}, []string{"it shortens criterion 1's evidence more than once"}},
		"blank":               {false, []shorter{{Criterion: 1, Shows: " \n"}}, []string{"criterion 1's shorter text (shows) is blank"}},
		"no shorter": {false, []shorter{{Criterion: 1, Shows: ran}},
			[]string{"criterion 1's shorter text (shows) isn't shorter than what's on record: leave the criterion out to show that as it is"}},
		"a code block left open": {false, []shorter{{Criterion: 1, Shows: "[Shot](https://example.com/1.png) https://example.com/ci/7\n\n```\nok"}},
			[]string{"criterion 1's shorter text (shows) never closes a code block"}},
		"links and the steps dropped": {false, []shorter{{Criterion: 1, Shows: "ok"}, {Criterion: 3, Shows: "To try: open the list."}}, []string{
			"criterion 1's shorter text (shows) drops the link to https://example.com/1.png",
			"criterion 1's shorter text (shows) drops the link to https://example.com/ci/7",
			`criterion 3's shorter text (shows) changes what's left for the reviewer: keep it word for word, from "To try:" to the end`,
		}},
		"more after the steps": {false, []shorter{{Criterion: 3, Shows: "To try: open the list.\n\n1. Go to page 2.\n\nOr not."}},
			[]string{`criterion 3's shorter text (shows) changes what's left for the reviewer: keep it word for word, from "To try:" to the end`}},
		"both dropped, as the lead said": {true, []shorter{{Criterion: 1, Shows: "ok"}, {Criterion: 3, Shows: "To try: open the list."}}, nil},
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
			wantRefusal(t, checkShortened(driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0), worker.EvidenceShortened{Evidence: c.returns}), c.whys...)
		})
	}
}

// Evidence recorded by hand may leave a check to the reviewer with no steps to try.
func TestAReasonWithNoStepsToTryMayBeShortened(t *testing.T) {
	item := listedEvidence{number: 1, record: Record{Payload: &CriterionEvidence{Criterion: 1, Shows: "It needs a browser, which this machine lacks."}}}
	wantRefusal(t, item.checkShorter("It needs a browser.", false))
}
