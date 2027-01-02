package main

import (
	"fmt"
	"os"
	"slices"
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

// shorter is what p shows without its log.
func (p longPiece) shorter() string { return p.opens + p.closes }

// pieceOf is evidence for criterion, length characters long. The third is a user check's
// that wasn't run, and leaves steps for the reviewer.
func pieceOf(criterion, length int) longPiece {
	p := longPiece{
		criterion: criterion,
		opens:     fmt.Sprintf("Ran `go test -run Gate%d ./...`: %d passed, 1 skipped. [Its page](https://example.com/shots/%[1]d.png) shows it.", criterion, 40+criterion),
	}
	if criterion == 3 {
		p.opens = "It needs a browser. [The page](https://example.com/shots/3.png) is what to look for."
		p.closes = "\n\nTo try: open the list.\n\n1. Go to page 2.\n2. Check that it starts at row 51."
	}
	const opening, closing = "\n\n```\n", "\n```"
	p.log = opening + strings.Repeat(".", length-utf8.RuneCountInString(p.shows()+opening+closing)) + closing
	return p
}

// recordLong records evidence as long as lengths for the task's criteria, on its branch
// as it is, and adds a criterion to the brief for each that has none.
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
		p := pieceOf(i+1, length)
		pieces = append(pieces, p)
		add(t, task, Record{Payload: &CriterionEvidence{Criterion: i + 1, Commit: head, Ran: i != 2, Shows: p.shows(), Wording: task.CriteriaInFull()[i]}})
	}
	f.unlock()
	return pieces
}

// fillsRoom is a second criterion's evidence that, beside first, fills all the room that
// the PR's body has for them while each commit has been reviewed.
func (f testCrew) fillsRoom(t *testing.T, task Task, first longPiece) longPiece {
	t.Helper()
	var records []Record
	for _, e := range recorded(checked(gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD"))) {
		records = append(records, Record{Payload: &e})
	}
	const start = 20000
	records[0].Evidence().Shows, records[1].Evidence().Shows = first.shows(), pieceOf(2, start).shows()
	fit := evidenceFitIn(f.projectOf(t, task), task, records, unreadWork{})
	return pieceOf(2, start+fit.room-fit.length)
}

// gathersShowing is a gathering call's turn on the head it finds, whose first two checks
// show first and second.
func gathersShowing(wt gitRepo, first, second string) func() string {
	return func() string {
		evidence := checked(wt.git("rev-parse", "HEAD"))
		evidence[0].Shows, evidence[1].Shows = first, second
		return gathers(evidence)()
	}
}

// gathersShorter is a gathering call's turn that runs the checks that are due again, and
// leaves the log out of what each of pieces shows.
func (f testCrew) gathersShorter(t *testing.T, task Task, pieces []longPiece) func() string {
	return func() string {
		due, err := checksDue(f.projectOf(t, task), task, recordsAfter(t, task, 0))
		if err != nil {
			t.Fatal(err)
		}
		head := worker.Commit(gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD"))
		var evidence []worker.Evidence
		for _, c := range due {
			evidence = append(evidence, worker.Evidence{Criterion: c.criterion, Commit: head, Held: true, Ran: c.criterion != 3, Shows: pieces[c.criterion-1].shorter()})
		}
		return gathers(evidence)()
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

// A task whose evidence on record is far too long for its PR, as 228-worker-steps-design's
// was, gets its PR opened with nobody recording anything. The checks whose evidence takes
// the most room run again. Each criterion still says whether its check ran, what ran and
// its result, what's left to try, its link and its commit.
func TestAPROpensWithEvidenceThatWasTooLongForIt(t *testing.T) {
	t.Parallel()
	f, task := openingTask(t)
	pieces := f.recordLong(t, task, 3112, 4381, 5028, 8290, 13093, 7411, 3920, 6553, 15786, 19265, 8514)
	a := takingTurns(t, f.gathersShorter(t, task, pieces), replies(prText))
	f.drivesToTheUser(t, task, a, "gathering-evidence", "opening-pr")
	wantMoves(t, task, moveEvidenceTooLong, "AllHeld", moveNoReview, moveHandedOver)
	if told := a.started[0].Prompt; !strings.Contains(told, `- Criterion 10, "It holds for case 10.". Its evidence is too long for the PR: `) {
		t.Errorf("the call isn't told that criterion 10's evidence is too long:\n%s", told)
	}

	f.theOnePR(t, task, "main")
	body := f.fitsOnThePR(t)
	head := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
	stands := []int{1, 2, 7} // less than an equal share of the room, so nothing ran them again
	for i, criterion := range task.AcceptanceCriteria() {
		p := pieces[i]
		shows := p.shorter()
		if slices.Contains(stands, p.criterion) {
			shows = p.shows()
		}
		if p.criterion == 3 {
			shows = "Not run here: for the reviewer to check.\n\n" + shows
		}
		want := fmt.Sprintf("%s (on %s)\n\n%s", criterion, cut(head, 12), shows)
		got := itemOnPR(t, body, p.criterion)
		if got != want {
			t.Errorf("the PR says of criterion %d\n%s\nwant\n%s", p.criterion, got, want)
		}
		t.Logf("criterion %d: %d characters before; the PR has %d:\n%.300s", p.criterion, len(p.shows()), len(got), got)
	}
}

// Whatever could make an open PR's body too long, its next hand-over writes one that
// GitHub takes.
func TestAHandOverWritesABodyThatGitHubTakes(t *testing.T) {
	t.Parallel()
	longBody := "Adds paging.\n\n" + strings.Repeat("It pages.\n", 1500) + "That's all."
	first := pieceOf(1, 24000)
	for name, c := range map[string]struct {
		setUp func(t *testing.T) (testCrew, Task, []func() string)
		calls []string
		moves []string // the last ones
		holds string   // in the PR's body
	}{
		"a new body": {func(t *testing.T) (testCrew, Task, []func() string) {
			f, task, _ := withUserTask(t)
			second := f.fillsRoom(t, task, first)
			head := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
			for _, p := range []longPiece{first, second} {
				add(t, task, Record{Payload: &CriterionEvidence{Criterion: p.criterion, Commit: head, Ran: true, Shows: p.shows(), Wording: task.CriteriaInFull()[p.criterion-1]}})
			}
			commented(t, task, 1, convo("5", "Say how it pages."))
			return f, task, []func() string{replies(returning(worker.Answered{Replies: repliesTo("5"), PRBody: longBody}))}
		}, []string{"answering"}, []string{moveHandedOver}, longBody},
		"evidence already on record": {func(t *testing.T) (testCrew, Task, []func() string) {
			f, task, _ := withUserTask(t)
			pieces := f.recordLong(t, task, 25000, 25000, 5000)
			commented(t, task, 1, convo("5", "Does it page?"))
			return f, task, []func() string{replying("5"), f.gathersShorter(t, task, pieces)}
		}, []string{"answering", "gathering-evidence"}, []string{moveRefusedEvidence, "AllHeldNoPR", moveHandedOver}, "Adds paging."},
		"evidence gathered again": {func(t *testing.T) (testCrew, Task, []func() string) {
			f, task, wt := gatheringTask(t)
			f.set(t, task, "auto_review", "no") // so the hand-over is next
			wt.commit("Sort it", "b.go", "package a\n")
			second := pieceOf(2, 40000)
			return f, task, []func() string{gathersShowing(wt, first.shows(), second.shows()), gathersShowing(wt, first.shows(), second.shorter())}
		}, []string{"gathering-evidence", "gathering-evidence"}, []string{"AllHeldNoPR", moveHandedOver}, "Adds paging."},
		"the commits no review has read": {func(t *testing.T) (testCrew, Task, []func() string) {
			f, task, wt := unreviewedTask(t, "1")
			ranReviews(t, task, wt, 1)
			f.enter(t, task, worker.GatheringEvidence{})
			second := f.fillsRoom(t, task, first) // until the hand-over tells of the fix
			return f, task, []func() string{gathersHere(wt, 2), fixes(wt, commitsAFix, ""),
				gathersShowing(wt, first.shows(), second.shows()), gathersShowing(wt, first.shows(), second.shorter())}
		}, []string{"gathering-evidence", "fixing-evidence", "gathering-evidence", "gathering-evidence"}, []string{"AllHeldNoPR", moveHandedOver}, "Sort it"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, turns := c.setUp(t)
			f.drivesToTheUser(t, task, takingTurns(t, turns...), c.calls...)
			wantLastMoves(t, task, c.moves...)
			if body := f.fitsOnThePR(t); !strings.Contains(body, c.holds) {
				t.Errorf("the PR's body lacks %.80q", c.holds)
			}
		})
	}
}

// Calls that never return evidence that fits end in one question to the lead, which says
// what is too long and by how much. The next call acts on the answer.
func TestTheLeadSettlesEvidenceThatCantFit(t *testing.T) {
	t.Parallel()
	f, task := openingTask(t)
	f.recordLong(t, task, 60000, 5000, 5000)
	head := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
	showsFirst := func(shows string) func() string {
		return gathers([]worker.Evidence{{Criterion: 1, Commit: worker.Commit(head), Held: true, Ran: true, Shows: shows}})
	}
	tooLong := showsFirst(pieceOf(1, 59000).shows())
	a := takingTurns(t, tooLong, tooLong, tooLong, showsFirst("41 passed, 1 skipped."), replies(prText))
	drive := func() {
		t.Helper()
		if err := f.drive(task, a, stepPrompt); err != nil {
			t.Fatal(err)
		}
	}
	drive()
	q := openQuestion(t, task)
	const why = "the PR's Evidence list is 69210 characters long, 20058 more than its body has room for. An equal share of the room is 16384 for each criterion, and these take more: 1."
	if q == nil || q.For != "lead" || q.Kind != QuestionRetryLimit || !strings.Contains(q.Text, why) {
		t.Fatalf("the task's question is %+v, want the lead asked with %q", q, why)
	}
	drive() // nothing has changed, so it waits
	if len(a.started) != 3 {
		t.Fatalf("crew started %d calls before the answer, want 3", len(a.started))
	}

	answerOpen(t, task, "Give the counts alone.")
	f.unlock()
	f.drivesToTheUser(t, task, a, "gathering-evidence", "opening-pr")
	wantMoves(t, task, moveEvidenceTooLong, "Asked", "Answered", "AllHeld", moveNoReview, moveHandedOver)
	if told := a.started[3].Prompt; !strings.Contains(told, "Give the counts alone.") {
		t.Errorf("the call after the answer is told\n%.2000s\nwant the answer", told)
	}
	if got := itemOnPR(t, f.fitsOnThePR(t), 1); !strings.HasSuffix(got, "\n\n41 passed, 1 skipped.") {
		t.Errorf("the PR says of criterion 1\n%s\nwant what the last call returned", got)
	}
}

// Evidence can grow while the PR's text waits for GitHub. Its checks run again, and the
// PR opens with a text written after that.
func TestEvidenceThatGrowsWhileThePRWaitsIsGatheredAgain(t *testing.T) {
	t.Parallel()
	f, task := openingTask(t)
	var pieces []longPiece
	a := takingTurns(t, replies(prText), func() string { return f.gathersShorter(t, task, pieces)() }, replies(prText))
	f.fakes.gh.Down = true
	if err := f.drive(task, a, stepPrompt); err != nil {
		t.Fatal(err)
	}
	f.fakes.gh.Down = false
	pieces = f.recordLong(t, task, 60000, 5000, 5000)
	f.drivesToTheUser(t, task, a, "gathering-evidence", "opening-pr")
	f.theOnePR(t, task, "main")
	f.fitsOnThePR(t)
}

// With no Evidence list on a PR, no evidence is too long.
func TestEvidenceIsNeverTooLongWithNoListForIt(t *testing.T) {
	t.Parallel()
	t.Run("a PR that follows the repo's own conventions", func(t *testing.T) {
		f, task := openingTask(t)
		f.setting(t, "PR_CONVENTIONS=repo")
		f.recordLong(t, task, 60000, 60000, 5000)
		f.drivesToTheUser(t, task, takingTurns(t, replies(returning(worker.PRText{Title: "Page the list", Body: "Fixes #12"}))), "opening-pr")
	})
	t.Run("no PR", func(t *testing.T) {
		f, task := openingTask(t)
		f.set(t, task, "pr_mode", "none")
		f.enter(t, task, worker.GatheringEvidence{})
		f.recordLong(t, task, 60000, 60000, 5000)
		f.drivesToTheUser(t, task, takingTurns(t))
	})
}

// crew hand-over sends the PR no body that GitHub won't take, and says what does.
func TestHandOverRefusesEvidenceTooLongForThePR(t *testing.T) {
	f, task := draftToHandOver(t)
	f.recordLong(t, task, 60000, 5000, 5000)
	before := f.fakes.gh.PRs[0].Body
	err := cmdHandOver(f.Crew, []string{testTask})
	const want = "and these take more: 1. To fix it, run crew drive " + testTask + ", which has those checks run again and shorter evidence returned, then hands over"
	if err == nil || !strings.Contains(err.Error(), "the PR's Evidence list is ") || !strings.Contains(err.Error(), want) {
		t.Errorf("hand-over with evidence too long for the PR = %v, want it refused with how long it is, and %q", err, want)
	}
	if f.fakes.gh.PRs[0].Body != before {
		t.Error("the refused hand-over changed the PR's body")
	}
}
