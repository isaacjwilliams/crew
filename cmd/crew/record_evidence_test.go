package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestEvidenceRecordRefusals(t *testing.T) {
	const want = "an evidence record needs its criterion, its commit in full and what it shows"
	sha := strings.Repeat("a", 40)
	checkPayloadRefusals(t, map[string]string{
		`"evidence":{"criterion":0,"commit":"` + sha + `","ran":true,"shows":"ok"}`:                want,
		`"evidence":{"criterion":1,"commit":"abc1234","ran":true,"shows":"ok"}`:                    want,
		`"evidence":{"criterion":1,"commit":"` + sha + `","ran":false,"shows":" "}`:                want,
		`"evidence":{"criterion":1,"commit":"` + sha + `","ran":false,"failed":true,"shows":"ok"}`: "an evidence record can't say a check failed that didn't run",
	})
}

// Each criterion's evidence is its newest record, read back from the task's
// records file beside records of other kinds.
func TestRecordedEvidenceIsEachCriterionsNewest(t *testing.T) {
	task := learnTask(t, "# A\n\n## Log\n")
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	sha := strings.Repeat("0a1b2c3d", 5)
	add(t, task, Record{At: at, Payload: &ToLearn{Text: "Does it page?"}})
	for _, r := range []Record{
		{At: at.Add(time.Hour), Payload: &CriterionEvidence{Criterion: 1, Commit: sha, Ran: true, Shows: "go test: ok"}},
		{At: at, Payload: &CriterionEvidence{Criterion: 1, Commit: sha, Ran: true, Shows: "go test: FAIL"}}, // older, though written later
		{At: at, Payload: &CriterionEvidence{Criterion: 3, Commit: sha, Shows: "It needs a browser.\nTo try: open the list."}},
		{At: at, Payload: &SecurityReview{Findings: "Nothing found."}},
	} {
		add(t, task, r)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	evidence := recordedEvidence(records)
	if len(evidence) != 2 {
		t.Fatalf("evidence for criteria %v; want 1 and 3", evidence)
	}
	for n, want := range map[int]CriterionEvidence{
		1: {Criterion: 1, Commit: sha, Ran: true, Shows: "go test: ok"},
		3: {Criterion: 3, Commit: sha, Shows: "It needs a browser.\nTo try: open the list."},
	} {
		if got := *evidence[n].Evidence(); got != want {
			t.Errorf("criterion %d's evidence = %+v; want %+v", n, got, want)
		}
	}
}

// typedEvidence is a task whose evidence is typed under ## Evidence, for
// people to read: crew decides nothing from it. Its section opens with
// evidenceComment, then typedEntries, which the Log follows.
const (
	evidenceComment = "## Evidence\n<!-- One entry for each criterion. -->\n"
	typedEntries    = "### 1. It pages (on abc1234)\n```\n$ go test\n  ## not a heading\nok\n```\n\nIt ran.\n\n" +
		"### Security review\nNothing found.\n\n## Log\n- x\n"
	typedEvidence = "# A\n\n" + evidenceComment + typedEntries
)

// crew show gives the evidence typed under ## Evidence as it's written, and
// above it the evidence and security review recorded through crew: each
// criterion's newest record, and the newest review.
func TestTaskWithRecordsEvidence(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	sha := strings.Repeat("abc1234", 5) + "abcde"
	criteria := "## Acceptance criteria\n- It pages.\n  Check: go test.\n- User check: it looks right.\n\n"
	// recorded is a task with two criteria and typedEvidence, holding the
	// records given, as crew record-evidence and crew record-security-review
	// wrote them.
	recorded := func(t *testing.T, records ...Record) Task {
		task := learnTask(t, "# A\n\n"+criteria+evidenceComment+typedEntries)
		if err := task.AddRecords(records...); err != nil {
			t.Fatal(err)
		}
		return task
	}
	evidence := func(id string, at time.Time, e CriterionEvidence) Record {
		e.Commit = sha
		return Record{ID: id, At: at, By: "crew record-evidence", Payload: &e}
	}
	review := func(id string, at time.Time, findings string) Record {
		return Record{ID: id, At: at, By: "crew record-security-review", Payload: &SecurityReview{findings}}
	}
	shows := func(t *testing.T, task Task, want string) {
		t.Helper()
		if got, _ := taskWithRecords(task.Path); got != want {
			t.Errorf("taskWithRecords =\n%s\nwant\n%s", got, want)
		}
	}

	t.Run("no records: as written", func(t *testing.T) {
		shows(t, learnTask(t, typedEvidence), typedEvidence)
	})
	t.Run("each criterion's newest evidence and the newest security review", func(t *testing.T) {
		task := recorded(t,
			evidence("aaaaaaaa", at, CriterionEvidence{Criterion: 1, Ran: true, Shows: "go test: FAIL"}),
			evidence("bbbbbbbb", at, CriterionEvidence{Criterion: 2, Shows: "It needs a browser.\nTo try: open the list."}),
			evidence("cccccccc", at.Add(time.Hour), CriterionEvidence{Criterion: 1, Ran: true, Shows: "go test: ok\n![the list](https://example.com/list.png)"}),
			review("dddddddd", at, "A token in a log line."),
			review("eeeeeeee", at.Add(time.Hour), "Nothing found."),
		)
		shows(t, task, "# A\n\n"+criteria+evidenceComment+
			"### 1. It pages. (on abc1234abc12)\nRan; recorded 2026-11-25 11:00 by crew record-evidence:\ngo test: ok\n![the list](https://example.com/list.png)\n\n"+
			"### 2. User check: it looks right. (on abc1234abc12)\nNot run; recorded 2026-11-25 10:00 by crew record-evidence:\nIt needs a browser.\nTo try: open the list.\n\n"+
			"### Security review\nRecorded 2026-11-25 11:00 by crew record-security-review:\nNothing found.\n\n"+
			typedEntries)
	})
	t.Run("security findings with nothing done about them yet, in place of the review before them", func(t *testing.T) {
		task := recorded(t,
			review("dddddddd", at, "Nothing found."),
			Record{ID: "eeeeeeee", At: at, By: "crew drive", Payload: &SecurityFindings{Findings: []string{"A token in a log line.\nIt's in full.", "An open redirect."}}},
		)
		shows(t, task, "# A\n\n"+criteria+evidenceComment+
			"### Security review\nFound 2026-11-25 10:00 by crew drive, with nothing recorded yet of what was done about it:\n1. A token in a log line.\n   It's in full.\n2. An open redirect.\n\n"+
			typedEntries)
	})
	t.Run("a check that failed", func(t *testing.T) {
		task := recorded(t, evidence("aaaaaaaa", at, CriterionEvidence{Criterion: 1, Ran: true, Failed: true, Shows: "go test: FAIL"}))
		shows(t, task, "# A\n\n"+criteria+evidenceComment+
			"### 1. It pages. (on abc1234abc12)\nRan, and failed; recorded 2026-11-25 10:00 by crew record-evidence:\ngo test: FAIL\n\n"+
			typedEntries)
	})
	t.Run("a criterion the brief no longer has", func(t *testing.T) {
		task := recorded(t, evidence("aaaaaaaa", at, CriterionEvidence{Criterion: 3, Ran: true, Shows: "ok"}))
		shows(t, task, "# A\n\n"+criteria+evidenceComment+
			"### 3. (a criterion the brief no longer has) (on abc1234abc12)\nRan; recorded 2026-11-25 10:00 by crew record-evidence:\nok\n\n"+
			typedEntries)
	})
	t.Run("records and no ## Evidence: the section goes before ## Log", func(t *testing.T) {
		task := learnTask(t, "# C\n\n## Log\n- x\n")
		if err := task.AddRecords(review("aaaaaaaa", at, "Nothing found.")); err != nil {
			t.Fatal(err)
		}
		shows(t, task, "# C\n\n## Evidence\n### Security review\nRecorded 2026-11-25 10:00 by crew record-security-review:\nNothing found.\n\n## Log\n- x\n")
	})
	t.Run("an unreadable records file: the section says so", func(t *testing.T) {
		task := learnTask(t, "# C\n\n## Log\n- x\n")
		if err := os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, _ := taskWithRecords(task.Path); !strings.Contains(got, "## Evidence\ncrew can't read the evidence recorded through crew: 001-a.records.jsonl:1: not a record crew can read") {
			t.Errorf("taskWithRecords = %q; want the Evidence section to say it can't read the records", got)
		}
	})
	t.Run("before crew migrate: as written", func(t *testing.T) {
		task := recorded(t, evidence("aaaaaaaa", at, CriterionEvidence{Criterion: 1, Ran: true, Shows: "go test: ok"}))
		if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
			t.Fatal(err)
		}
		// The other sections say they can't read the records: only this one's
		// view is under test.
		got, _ := taskWithRecords(task.Path)
		evidenceOf := func(task string) string {
			return strings.Join(sectionLines(strings.Split(task, "\n"), evidenceHeading), "\n")
		}
		if got, want := evidenceOf(got), evidenceOf(typedEvidence); got != want {
			t.Errorf("taskWithRecords's Evidence =\n%s\nwant it as written:\n%s", got, want)
		}
	})
}
