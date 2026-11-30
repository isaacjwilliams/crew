package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// roundRecords is the task's records of review rounds, in the order written.
func roundRecords(t *testing.T, task Task) []Record {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(records, func(r Record) bool { return r.Round == nil })
}

// Each of the four commands records the round it writes, and the record holds
// all of it: its number and time, whether it's the user's feedback, and each
// comment with its ID, kind, place and text.
func TestRoundsOfEveryKindAreRecorded(t *testing.T) {
	f := newTestCrew(t, "git")
	task := roundsTask(t, f)
	start := time.Now().Truncate(time.Second)
	for _, r := range roundsOfEveryKind {
		if out, err := r.make(t, f); err != nil {
			t.Fatalf("%s: %v\n%s", r.name, err, out)
		}
	}

	records := roundRecords(t, task)
	var got []string
	for _, r := range records {
		if r.At.Before(start) || r.At.After(time.Now()) {
			t.Errorf("round %d is at %s, want the time it was written", r.Round.Number, r.At)
		}
		got = append(got, fmt.Sprintf("%d by %s, feedback %v", r.Round.Number, r.By, r.Round.Feedback()))
	}
	want := []string{
		"1 by crew feedback, feedback true",
		"2 by crew feedback, feedback true",
		"3 by crew review, feedback true",
		"4 by crew ci-fix, feedback false",
		"5 by crew catch-up, feedback false",
		"6 by crew feedback, feedback true",
		"7 by crew ci-fix, feedback false",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the round records are %q, want %q", got, want)
	}

	comments := map[int][]PRComment{
		1: {
			{Kind: reviewSummary, ID: "900", State: "changes_requested", URL: "u900", Text: "Please split this."},
			{Kind: inlineComment, ID: "111", Path: "src/search.ts", Line: 42, URL: "u111", Text: "Rename `f`."},
			{Kind: convoComment, ID: "115", URL: "u115", Text: "Also keep the cutover dates as they are.\nThanks."},
		},
		6: {{Kind: inlineComment, ID: "132", Path: "src/search.ts", Line: 40, Thread: "111", URL: "u132", Text: "Still `f` here."}},
	}
	requests := map[int][]string{2: {"comment 116"}, 3: {"crew review"}}
	redCI := map[int]RedCI{4: {"aaaa111", []string{"test", "lint"}}, 7: {"bbbb222", []string{"e2e"}}}
	conflicts := map[int]BaseConflict{5: {"main", f.originMain(t)}}
	for _, r := range records {
		n := r.Round.Number
		if !slices.Equal(r.Round.Comments, comments[n]) {
			t.Errorf("round %d holds the comments %+v, want %+v", n, r.Round.Comments, comments[n])
		}
		if !slices.Equal(r.Round.ReviewRequests, requests[n]) {
			t.Errorf("round %d holds the review requests %q, want %q", n, r.Round.ReviewRequests, requests[n])
		}
		if want, ok := redCI[n]; ok != (r.Round.RedCI != nil) || ok && (r.Round.RedCI.Head != want.Head || !slices.Equal(r.Round.RedCI.Checks, want.Checks)) {
			t.Errorf("round %d holds the red CI %+v, want %+v", n, r.Round.RedCI, want)
		}
		if want, ok := conflicts[n]; ok != (r.Round.Conflict != nil) || ok && *r.Round.Conflict != want {
			t.Errorf("round %d holds the conflict %+v, want %+v", n, r.Round.Conflict, want)
		}
		if r.Round.PR != "12" {
			t.Errorf("round %d is on PR #%s, want #12", n, r.Round.PR)
		}
	}
	oneRecordEach(t, task)
}

// oneRecordEach fails the test unless the task's rounds and its round records
// match one to one: rounds 1 to review_rounds, each in the file once, under
// the heading its record gives it.
func oneRecordEach(t *testing.T, task Task) {
	t.Helper()
	records, text := roundRecords(t, task), contents(t, task.Doc)
	var recorded, written []int
	for _, r := range records {
		recorded = append(recorded, r.Round.Number)
		heading, _, _ := strings.Cut(r.Round.text(r.At), "\n")
		if n := strings.Count(text, heading+"\n"); n != 1 {
			t.Errorf("the task file has %q %d times, want once", heading, n)
		}
	}
	for _, r := range task.ReviewRounds() {
		written = append(written, r.Number)
	}
	var want []int
	for n := range atoiOr0(task.Get("review_rounds")) {
		want = append(want, n+1)
	}
	if !slices.Equal(recorded, want) || !slices.Equal(written, want) {
		t.Errorf("the rounds recorded are %v, and in the task file %v; want %v, as review_rounds says", recorded, written, want)
	}
}

// roundWriters write the task's next round through each of the four commands.
// The i-th round of a command has a comment, a red head or a commit of main of
// its own.
var roundWriters = []struct {
	name  string
	write func(t *testing.T, f testCrew, i int) (string, error)
}{
	{"crew feedback", func(t *testing.T, f testCrew, i int) (string, error) {
		f.fakes.gh.Comments = append(f.fakes.gh.Comments, fakeComment{ID: 200 + i, Login: "me", Body: fmt.Sprintf("Note %d.", i)})
		return f.feedback(t)
	}},
	{"crew review", func(t *testing.T, f testCrew, i int) (string, error) {
		return f.runs(t, cmdReview, testTask)
	}},
	{"crew ci-fix", func(t *testing.T, f testCrew, i int) (string, error) {
		f.fakes.gh.PRs[0].Head, f.fakes.gh.PRs[0].Failed = strings.Repeat(strconv.Itoa(i), 12), []string{"test"}
		return f.runs(t, cmdCIFix, testTask)
	}},
	{"crew catch-up", func(t *testing.T, f testCrew, i int) (string, error) {
		f.fakes.gh.PRs[0].Mergeable = "CONFLICTING"
		f.pushFromElsewhere(t, "main", "README.md", fmt.Sprintf("moved on %d\n", i))
		return f.runs(t, cmdCatchUp, testTask)
	}},
}

// stopAt makes the run stop at its write-th write to the ledger: that write
// and every one after it don't land. 0 lets every write land, and counts them
// in *writes.
func stopAt(t *testing.T, write int, writes *int) {
	t.Cleanup(func() { rename = os.Rename })
	*writes = 0
	rename = func(old, new string) error {
		if *writes++; write > 0 && *writes >= write {
			return errors.New("the run stopped")
		}
		return os.Rename(old, new)
	}
}

// sendRounds sends the worker the rounds it hasn't had, as crew tick does once
// it's free, and hands the PR over again, as the worker does once it has
// addressed them, though it's still busy. It gives back the rounds it sent.
func (f testCrew) sendRounds(t *testing.T, task Task) []int {
	t.Helper()
	if atoiOr0(task.Get("review_rounds")) == atoiOr0(task.Get("last_round_sent")) {
		return nil
	}
	f.workers("done", false)
	launches := len(f.fakes.claude.Launches)
	if _, _, err := f.followupInProcess(t, task, followupWith{}); err != nil {
		t.Fatalf("followup: %v", err)
	}
	if err := task.Set("status", string(PROpen)); err != nil {
		t.Fatal(err)
	}
	var sent []int
	for _, l := range f.fakes.claude.Launches[launches:] {
		m := sentRounds.FindStringSubmatch(l[len(l)-1])
		if m == nil {
			t.Fatalf("the worker was sent %q, which names no rounds", l[len(l)-1])
		}
		from, to := atoiOr0(m[1]), atoiOr0(cmp.Or(m[2], m[1]))
		for n := from; n <= to; n++ {
			sent = append(sent, n)
		}
	}
	return sent
}

var sentRounds = regexp.MustCompile(`New review feedback is in rounds? ([0-9]+)(?: to ([0-9]+))? under`)

// A run that stops at any of its writes loses nothing and sends nothing twice:
// whichever of the four commands adds the next round, the worker is sent each
// round once, under its own number, and every round has its record. Each of
// the user's comments is in one round, though crew feedback reads them all
// each time, as it does when a run stops before it moves feedback_since on.
func TestAStoppedRoundIsSentOnce(t *testing.T) {
	for _, stopped := range roundWriters {
		// A run that every write lands for says how many writes it makes.
		f := newTestCrew(t, "git")
		roundsTask(t, f)
		var writes int
		stopAt(t, 0, &writes)
		if out, err := stopped.write(t, f, 1); err != nil {
			t.Fatalf("%s: %v\n%s", stopped.name, err, out)
		}
		all := writes

		for write := 1; write <= all; write++ {
			for _, next := range roundWriters {
				t.Run(fmt.Sprintf("%s stops at write %d of %d, then %s", stopped.name, write, all, next.name), func(t *testing.T) {
					f := newTestCrew(t, "git")
					task := roundsTask(t, f)
					f.resumable(t, task)
					stopAt(t, write, new(int))
					stopped.write(t, f, 1)
					rename = os.Rename

					sent := f.sendRounds(t, task)
					if out, err := next.write(t, f, 2); err != nil {
						t.Fatalf("%s: %v\n%s", next.name, err, out)
					}
					sent = append(sent, f.sendRounds(t, task)...)
					if _, err := f.feedback(t); err != nil && !errors.As(err, new(*exitError)) {
						t.Fatalf("crew feedback: %v", err)
					}
					sent = append(sent, f.sendRounds(t, task)...)

					var want []int
					for n := range atoiOr0(task.Get("review_rounds")) {
						want = append(want, n+1)
					}
					if !slices.Equal(sent, want) {
						t.Errorf("the worker was sent rounds %v, want %v", sent, want)
					}
					oneRecordEach(t, task)
					rounds := map[string][]int{}
					for _, r := range roundRecords(t, task) {
						for _, cm := range r.Round.Comments {
							rounds[cm.ID] = append(rounds[cm.ID], r.Round.Number)
						}
					}
					for _, cm := range f.fakes.gh.Comments {
						if id := strconv.Itoa(cm.ID); len(rounds[id]) != 1 {
							t.Errorf("comment %d is in rounds %v, want one", cm.ID, rounds[id])
						}
					}
				})
			}
		}
	}
}

// A round goes at the end of ## Review rounds, where crew reads rounds, even
// when the worker has written ## Evidence after it.
func TestARoundGoesUnderReviewRounds(t *testing.T) {
	task := learnTask(t, "---\nid: 001-a\nreview_rounds: 1\n---\n\n## Review rounds\n\n### Round 1 — 2026-11-24 14:50 (PR #7)\n\n- [ ] Automated review requested (crew review)\n\n"+
		"## Evidence\n\n### 1. It works (on abc1234)\n\nIt does.\n\n## Log\n")
	if _, err := task.addRound("crew ci-fix", Round{PR: "7", RedCI: &RedCI{"aaaa111", []string{"test"}}}); err != nil {
		t.Fatal(err)
	}
	if got := task.CIFailures(); !slices.Equal(got, []string{"aaaa111"}) {
		t.Errorf("the rounds report red CI on %v, want aaaa111:\n%s", got, contents(t, task.Doc))
	}
	if evidence := task.Section("## Evidence"); strings.Contains(evidence, "Round 2") {
		t.Errorf("round 2 is under ## Evidence:\n%s", evidence)
	}
}

// beforeRoundRecords puts project p's ledger in format 3, from before round
// records, with the task template crew migrate reads.
func (f testCrew) beforeRoundRecords(t *testing.T) {
	t.Helper()
	template, err := os.ReadFile("../../templates/task.md")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.Crew, string(template), "templates", "task.md")
	writeFile(t, f.Crew, "3\n", "projects", "p", "ledger-format")
}

// oldRoundsTask is a task whose file holds the seven rounds of
// roundsOfEveryKind, with a line typed by hand into round 1, in a ledger from
// before round records: its records hold only a still-to-learn item an earlier
// crew migrate moved. It gives back the rounds as their commands recorded them.
func oldRoundsTask(t *testing.T, f testCrew) (Task, []Record) {
	t.Helper()
	task := roundsTask(t, f)
	for _, r := range roundsOfEveryKind {
		if out, err := r.make(t, f); err != nil {
			t.Fatalf("%s: %v\n%s", r.name, err, out)
		}
	}
	recorded := roundRecords(t, task)
	typed := strings.Replace(contents(t, task.Doc), "\n### Round 2 ", "\n- [ ] Copilot: rename `f` (typed by hand)\n  > Quoted by hand.\n\n### Round 2 ", 1)
	if err := os.WriteFile(task.Path, []byte(typed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(task.RecordsPath()); err != nil {
		t.Fatal(err)
	}
	learn := newRecord("crew migrate", nil)
	learn.ToLearn = &ToLearn{Text: "Open?"}
	if err := task.AddRecords(learn); err != nil {
		t.Fatal(err)
	}
	f.beforeRoundRecords(t)
	return task, recorded
}

// crew migrate records each round in a task file as crew's readers read the
// text: what each command recorded, but for what the text never held (a
// review summary's link, and the seconds), and it leaves the file as it was.
func TestMigrateRoundsOfEveryKind(t *testing.T) {
	f := newTestCrew(t, "git")
	task, recorded := oldRoundsTask(t, f)
	before := contents(t, task.Doc)
	if out, err := f.runs(t, cmdMigrate); err != nil || out != "p: recorded 7 review round(s) from their task files\n" {
		t.Fatalf("crew migrate said %q, %v; want 7 rounds recorded", out, err)
	}
	if contents(t, task.Doc) != before {
		t.Errorf("crew migrate changed the task file to\n%s", contents(t, task.Doc))
	}
	migrated := roundRecords(t, task)
	if len(migrated) != len(recorded) {
		t.Fatalf("crew migrate recorded %d rounds, want %d", len(migrated), len(recorded))
	}
	for i, m := range migrated {
		want := *recorded[i].Round
		want.Comments = slices.Clone(want.Comments)
		for j := range want.Comments {
			if want.Comments[j].Kind == reviewSummary {
				want.Comments[j].URL = ""
			}
		}
		if !reflect.DeepEqual(*m.Round, want) || m.By != "crew migrate" || !m.At.Equal(recorded[i].At.Truncate(time.Minute)) {
			t.Errorf("crew migrate recorded round %d as %+v at %s by %s, want %+v at %s", want.Number, *m.Round, m.At, m.By, want, recorded[i].At.Truncate(time.Minute))
		}
	}
	oneRecordEach(t, task)

	// What crew reads from the text, read from the records instead.
	var rounds, comments []string
	feedback := 0
	var redCI []string
	for _, r := range migrated {
		rounds = append(rounds, fmt.Sprintf("%d at %s", r.Round.Number, r.At))
		for _, cm := range r.Round.Comments {
			comments = append(comments, fmt.Sprintf("%d: %s: %s", r.Round.Number, cm.item(), cm.Text))
		}
		if r.Round.Feedback() {
			feedback++
		}
		if r.Round.RedCI != nil {
			redCI = append(redCI, r.Round.RedCI.Head)
		}
		if c := r.Round.Conflict; c != nil && !task.ConflictReported(c.At) {
			t.Errorf("round %d's conflict at %s isn't one crew reads from the text", r.Round.Number, c.At)
		}
	}
	var readRounds, readComments []string
	for _, r := range task.ReviewRounds() {
		readRounds = append(readRounds, fmt.Sprintf("%d at %s", r.Number, r.At))
		for _, cm := range r.Comments {
			readComments = append(readComments, fmt.Sprintf("%d: %s: %s", r.Number, cm.Item, cm.Text))
		}
	}
	if !slices.Equal(rounds, readRounds) || !slices.Equal(comments, readComments) {
		t.Errorf("the records hold the rounds %q and comments %q, want %q and %q, as crew reads the text", rounds, comments, readRounds, readComments)
	}
	if s := statsOf(task, history{}); feedback != s.rounds {
		t.Errorf("%d rounds recorded hold feedback, want %d, as crew stats counts them", feedback, s.rounds)
	}
	if !slices.Equal(redCI, task.CIFailures()) {
		t.Errorf("the records report red CI on %v, want %v", redCI, task.CIFailures())
	}

	mergedAfterAReview(t, task)
	var cases, readCases []string
	for _, r := range migrated {
		for _, cm := range r.Round.Comments {
			kind := "comment"
			if cm.Kind == reviewSummary {
				kind = "review"
			}
			cases = append(cases, fmt.Sprintf("%s/round-%d/%s-%s", task.ID(), r.Round.Number, kind, cm.ID))
		}
	}
	for _, c := range evalCases([]Task{task}) {
		readCases = append(readCases, c.id)
	}
	if !slices.Equal(cases, readCases) {
		t.Errorf("the records give the cases %q, want %q", cases, readCases)
	}
}

// A crew migrate stopped at any of its writes, then run again, leaves one
// record for each round, beside the records an earlier crew migrate wrote.
func TestMigrateRoundsAfterARunCutShort(t *testing.T) {
	f := newTestCrew(t, "git")
	oldRoundsTask(t, f)
	var writes int
	stopAt(t, 0, &writes)
	if out, err := f.runs(t, cmdMigrate); err != nil {
		t.Fatalf("crew migrate: %v\n%s", err, out)
	}
	all := writes
	for write := 1; write <= all; write++ {
		t.Run(fmt.Sprintf("stopped at write %d of %d", write, all), func(t *testing.T) {
			f := newTestCrew(t, "git")
			task, _ := oldRoundsTask(t, f)
			stopAt(t, write, new(int))
			if _, err := f.runs(t, cmdMigrate); err == nil {
				t.Fatal("crew migrate went through, want it stopped")
			}
			rename = os.Rename
			if out, err := f.runs(t, cmdMigrate); err != nil {
				t.Fatalf("crew migrate run again: %v\n%s", err, out)
			}
			oneRecordEach(t, task)
			records, _ := task.Records()
			if learn := slices.DeleteFunc(records, func(r Record) bool { return r.ToLearn == nil }); len(learn) != 1 {
				t.Errorf("the task has %d still-to-learn records, want the one it had", len(learn))
			}
		})
	}
}

// Before crew migrate, each command that writes rounds refuses, naming crew
// migrate, and writes and sends nothing. Run again once it's migrated, it
// writes its round, and the worker is sent it once.
func TestRoundsWaitForMigrate(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(f testCrew)
		run   func(t *testing.T, f testCrew) (string, error)
	}{
		{"crew feedback", func(f testCrew) {
			f.fakes.gh.Comments = []fakeComment{{ID: 201, Login: "me", Body: "Note."}}
		}, func(t *testing.T, f testCrew) (string, error) { return f.feedback(t) }},
		{"crew review", func(f testCrew) {}, func(t *testing.T, f testCrew) (string, error) {
			return f.runs(t, cmdReview, testTask)
		}},
		{"crew ci-fix", func(f testCrew) {
			f.fakes.gh.PRs[0].Head, f.fakes.gh.PRs[0].Failed = "aaaa1111aaaa", []string{"test"}
		}, func(t *testing.T, f testCrew) (string, error) { return f.runs(t, cmdCIFix, testTask) }},
		{"crew catch-up", func(f testCrew) {
			f.fakes.gh.PRs[0].Mergeable = "CONFLICTING"
			f.pushFromElsewhere(t, "main", "README.md", "moved on\n")
		}, func(t *testing.T, f testCrew) (string, error) { return f.runs(t, cmdCatchUp, testTask) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := roundsTask(t, f)
			f.resumable(t, task)
			f.beforeRoundRecords(t)
			c.setup(f)
			before := contents(t, task.Doc)
			if out, err := c.run(t, f); err == nil || !strings.Contains(err.Error(), "run crew migrate") {
				t.Errorf("before crew migrate, %s = %v\n%s; want it to say to run crew migrate", c.name, err, out)
			}
			if _, err := os.Stat(task.RecordsPath()); !errors.Is(err, os.ErrNotExist) || contents(t, task.Doc) != before || len(f.fakes.claude.Launches) > 0 {
				t.Fatalf("before crew migrate, %s wrote or sent something: records %v, launches %q\n%s", c.name, err, f.fakes.claude.Launches, contents(t, task.Doc))
			}

			if out, err := f.runs(t, cmdMigrate); err != nil {
				t.Fatalf("crew migrate: %v\n%s", err, out)
			}
			if out, err := c.run(t, f); err != nil {
				t.Fatalf("%s once migrated: %v\n%s", c.name, err, out)
			}
			if sent := f.sendRounds(t, task); !slices.Equal(sent, []int{1}) {
				t.Errorf("the worker was sent rounds %v, want round 1 once", sent)
			}
			oneRecordEach(t, task)
		})
	}
}

// crew migrate refuses rounds it can't record as crew read them, and says
// which, having recorded none.
func TestMigrateRoundsRefusesWhatItCantRead(t *testing.T) {
	const request = "- [ ] Automated review requested (crew review)\n"
	for rounds, want := range map[string]string{
		"### Round 1 — 2026-11-24 14:50 (PR #7)\n\n" + request + "\n### Round 2 — 2026-11-24 15:50 (PR #7)\n\n" + request:     "round 2 is past review_rounds (1)",
		"### Round 1 — 2026-11-24 14:50 (PR #7)\n\n" + request + "\n### Round 1 — 2026-11-24 15:50 (PR #7)\n\n" + request:     "round 1 comes after round 1",
		"### Round 1 — yesterday (PR #7)\n\n" + request:                                                                       `can't read the review round heading "### Round 1 — yesterday (PR #7)"`,
		"### Round 1 — 2026-11-24 14:50 (PR #7)\n\n- [ ] review 9\n":                                                          `round 1: can't read the comment "review 9"`,
		"### Round 1 — 2026-11-24 14:50 (PR #7)\n\n- [ ] Copilot: rename `f`\n":                                               "round 1: a round holds comments, review requests, red CI or a conflict",
		"### Round 1 — 2026-11-24 14:50 (PR #7)\n\n- [ ] CI failed on aaaa111: test\n" + "- [ ] CI failed on bbbb222: test\n": "round 1 reports red CI twice",
	} {
		task := learnTask(t, "---\nreview_rounds: 1\n---\n\n## Review rounds\n\n"+rounds+"\n## Log\n")
		os.Remove(ledgerFormatPath(task.projectDir()))
		if n, err := migrateRounds(task); err == nil || err.Error() != want {
			t.Errorf("migrateRounds of\n%s= %d, %v; want %q", rounds, n, err, want)
		}
		if _, err := os.Stat(task.RecordsPath()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("migrateRounds of\n%srecorded something", rounds)
		}
	}
}
