package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRoundRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"round":{"pr":"7","review_requests":["crew review"]}`:                                     "a round needs its number",
		`"round":{"number":1,"pr":"7"}`:                                                            "a round holds comments, review requests, red CI, a conflict or notes",
		`"round":{"number":1,"pr":"7","red_ci":{"head":"abc1234","checks":[]}}`:                    "a round's red CI needs its head and its checks",
		`"round":{"number":1,"pr":"7","red_ci":{"head":"","checks":["test"]}}`:                     "a round's red CI needs its head and its checks",
		`"round":{"number":1,"pr":"7","conflict":{"base":"main","at":""}}`:                         "a round's conflict needs its base and its commit",
		`"round":{"number":1,"pr":"7","comments":[{"kind":"reply","id":"9","text":"T"}]}`:          `a round's comment is one of ["review" "inline comment" "comment" "note"], not "reply"`,
		`"round":{"number":1,"pr":"7","comments":[{"kind":"comment","id":"","text":"T"}]}`:         "a round's comment needs its id",
		`"round":{"number":1,"pr":"7","comments":[{"kind":"inline comment","id":"9","text":"T"}]}`: "a round's inline comment needs its path",
		`"round":{"number":1,"pr":"7","comments":[{"kind":"note","id":"1","text":""}]}`:            "a round's note needs its text",
		`"round":{"number":1,"notes":["cccccccc"]}`:                                                `its round names "cccccccc", which isn't a note on record`,
		`"round":{"number":1,"notes":["aaaaaaaa"]}`:                                                `its round names "aaaaaaaa", which isn't a note on record`,
	})
}

// Of a round's requests for a review, only the PR's comments have one to react to.
func TestARoundsRequestComments(t *testing.T) {
	for name, c := range map[string]struct{ requests, want []string }{
		"PR comments":            {[]string{"comment 12", "comment 13"}, []string{"comment 12", "comment 13"}},
		"crew review":            {[]string{"crew review"}, nil},
		"a comment and a review": {[]string{"crew review", "comment 12"}, []string{"comment 12"}},
	} {
		var got []string
		for _, cm := range (&Round{ReviewRequests: c.requests}).requestComments() {
			got = append(got, commentKey(cm.Kind, cm.ID))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: the round's requests came from %q, want %q", name, got, c.want)
		}
	}
}

// crew show lists the rounds crew recorded at the top of Review rounds, each
// once, saying whether it holds the user's feedback or only crew's report, and
// keeps the rounds' text below as it's written, ticks and all. Under each red
// CI it gives the worker's words on that head, and whether the round counts
// toward MAX_CI_FIXES: on abc1234 the worker reversed its word, and on cccc333
// it said nothing yet.
func TestTaskWithRecordsRounds(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	rounds := []Round{
		{Number: 1, PR: "12", Comments: []UserComment{
			{Kind: reviewSummary, ID: "7", State: "changes_requested", Text: "Two things.\n\n- [ ] not an item"},
			{Kind: inlineComment, ID: "9", Path: "a.go", Line: 3, Thread: "8", URL: "u9", Text: "why?"},
			{Kind: convoComment, ID: "10", URL: "u10", Text: "ok"},
			{Kind: passedOn, ID: "1", Text: "Keep the dates."},
		}},
		{Number: 2, PR: "12", RedCI: RedCI{Head: "abc1234", Checks: []string{"lint", "test"}}},
		{Number: 3, PR: "12", Conflict: BaseConflict{Base: "main", At: "def5678"}},
		{Number: 4, PR: "12", ReviewRequests: []string{"comment 12", "crew review"}},
		{Number: 5, PR: "12", RedCI: RedCI{Head: "cccc333", Checks: []string{"e2e"}}},
		{Number: 6, Notes: []string{"n1"}},
	}
	var text string
	records := []Record{{ID: "n1", At: at, By: "crew drive", Payload: &FollowedUp{Note: "Mind the gap.\nBoth of them."}}}
	for i, round := range rounds {
		r := Record{ID: fmt.Sprintf("r%d", round.Number), At: at.Add(time.Duration(i) * time.Hour), By: "crew feedback", Payload: &round}
		records = append(records, r)
		text += round.text(r.At)
	}
	for i, word := range []CICause{{Head: "abc1234", BranchCaused: true}, {Head: "abc1234"}} {
		records = append(records, Record{ID: fmt.Sprintf("c%d", i), At: at, By: "crew ci-summary", Payload: &word})
	}
	// The worker ticked the first round's review.
	text = strings.Replace(text, "- [ ] review 7", "- [x] review 7", 1)
	task := learnTask(t, "# A\n\n## Review rounds\n<!-- Rounds. -->\n\n"+text+"## Log\n- x\n")
	if err := task.AddRecords(records...); err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Review rounds\n<!-- Rounds. -->\nRecorded by crew:\n" +
		"- Round 1, 2026-11-25 10:00: the user's feedback\n" +
		"  - review 7 (changes requested)\n    > Two things.\n    >\n    > - [ ] not an item\n" +
		"  - inline comment 9 on `a.go:3`\n    > why?\n" +
		"  - conversation comment 10\n    > ok\n" +
		"  - note 1, passed on by the lead\n    > Keep the dates.\n" +
		"- Round 2, 2026-11-25 11:00: only crew's report\n  - red CI on abc1234: lint, test (doesn't count toward MAX_CI_FIXES)\n" +
		"    - the worker said its branch caused it\n    - then said its branch didn't cause it\n" +
		"- Round 3, 2026-11-25 12:00: only crew's report\n  - a conflict with main at def5678\n" +
		"- Round 4, 2026-11-25 13:00: the user's feedback\n" +
		"  - a request for another automated review (comment 12)\n" +
		"  - a request for another automated review (crew review)\n" +
		"- Round 5, 2026-11-25 14:00: only crew's report\n  - red CI on cccc333: e2e (counts toward MAX_CI_FIXES)\n" +
		"- Round 6, 2026-11-25 15:00: from the lead, not the user\n  - the lead's note\n    > Mind the gap.\n    > Both of them.\n\n" +
		text + "## Log\n- x\n"
	if got, err := taskWithRecords(task.Path); err != nil || got != want {
		t.Errorf("taskWithRecords =\n%s\nwant\n%s", got, want)
	}
}

// When crew can't read a task's records, before crew migrate too, crew show
// still prints the whole task, and says so under Review rounds, above the
// rounds' text. With no rounds recorded, the section is as it's written.
func TestTaskWithRecordsUnreadableRounds(t *testing.T) {
	const rounds = "## Review rounds\n<!-- Rounds. -->\n"
	const text = "\n### Round 1 — 2026-11-25 10:00 (PR #12)\n\n- [ ] Automated review requested (crew review)\n\n"
	task := learnTask(t, "# A\n\n"+rounds+text+"## Log\n- x\n")
	if got, _ := taskWithRecords(task.Path); got != "# A\n\n"+rounds+text+"## Log\n- x\n" {
		t.Errorf("taskWithRecords of a task with no round records =\n%s\nwant the file as it is", got)
	}
	shows := func(why string) {
		t.Helper()
		want := rounds + "crew can't read the review rounds it recorded: " + why
		got, err := taskWithRecords(task.Path)
		if err != nil || !strings.Contains(got, want) || !strings.Contains(got, text+"## ") || !strings.HasSuffix(got, "## Log\n- x\n") {
			t.Errorf("taskWithRecords =\n%s\nwant the whole task, saying under Review rounds, above its text\n%s", got, want)
		}
	}
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	shows("p's ledger isn't migrated to this crew's records yet: run crew migrate\n")
	if err := writeLedgerFormat(task.projectDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shows("001-a.records.jsonl:1: not a record crew can read")
}

// A task whose rounds crew migrate recorded from their text shows each red CI
// with its head and checks, and each conflict with its base commit. Only a CI
// line marked ciNotTheBranch gave the worker's word, so only that red CI lists
// one: an unmarked line meant either that the branch caused it or that the
// worker hadn't said yet, and crew show claims neither.
func TestTaskWithRecordsMigratedReports(t *testing.T) {
	const text = "### Round 1 — 2026-10-02 11:40 (PR #7)\n\n- [x] CI failed on aaa1111: test, lint" + ciNotTheBranch + "\n\n" +
		"### Round 2 — 2026-10-03 08:05 (PR #7)\n\n- [x] CI failed on bbb2222: test\n\n" +
		"### Round 3 — 2026-10-03 09:00 (PR #7)\n\n- [ ] Conflicts with main at ccc3333\n\n"
	task := learnTask(t, "---\nreview_rounds: 3\n---\n# A\n\n## Review rounds\n\n"+text+"## Log\n- x\n")
	if _, cantRecord, err := migrateRounds(task); err != nil || cantRecord != nil {
		t.Fatalf("migrateRounds: %v %q", err, cantRecord)
	}
	if _, err := migrateCICauses(task); err != nil {
		t.Fatal(err)
	}
	want := "## Review rounds\nRecorded by crew:\n" +
		"- Round 1, 2026-10-02 11:40: only crew's report\n" +
		"  - red CI on aaa1111: test, lint (doesn't count toward MAX_CI_FIXES)\n" +
		"    - the worker said its branch didn't cause it\n" +
		"- Round 2, 2026-10-03 08:05: only crew's report\n" +
		"  - red CI on bbb2222: test (counts toward MAX_CI_FIXES)\n" +
		"- Round 3, 2026-10-03 09:00: only crew's report\n" +
		"  - a conflict with main at ccc3333\n\n" + text + "## Log\n"
	if got, err := taskWithRecords(task.Path); err != nil || !strings.Contains(got, want) {
		t.Errorf("taskWithRecords =\n%s\nwant it to hold\n%s", got, want)
	}
}
