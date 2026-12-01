package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// learnTask is a task file in a project whose ledger is in this crew's format.
func learnTask(t *testing.T, content string) Task {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "projects", "p")
	if err := os.MkdirAll(filepath.Join(dir, "tasks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeLedgerFormat(dir); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "tasks", "001-a.md")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return Task{Doc{p}}
}

// add appends a record, as crew to-learn or crew learned does, and returns it.
func add(t *testing.T, task Task, r Record) Record {
	t.Helper()
	records, _ := task.Records()
	n := newRecord("test", records)
	n.Payload = r.Payload
	if err := task.AddRecords(n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A records file holding every kind of record, with each optional field both
// set and left out, reads to the records in testdata/every-kind.golden, and
// each record written back is its line, byte for byte. crew wrote the file, and
// the golden file holds what crew read from it: at 0f3f11c, and for a kind
// added since, when it was added.
func TestRecordsReadAndWriteAsTheyAlwaysHave(t *testing.T) {
	d := Doc{"testdata/every-kind.md"}
	records, err := d.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range records {
		got = append(got, dumpRecord(r))
	}
	want, err := os.ReadFile("testdata/every-kind.golden")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "\n")+"\n" != string(want) {
		t.Errorf("read\n%s\nwant\n%s", strings.Join(got, "\n"), want)
	}
	lines, err := os.ReadFile(d.RecordsPath())
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(strings.TrimSuffix(string(lines), "\n"), "\n") {
		if b, err := json.Marshal(records[i]); err != nil || string(b) != line {
			t.Errorf("line %d written back = %s, %v; want\n%s", i+1, b, err, line)
		}
	}
}

// dumpRecord is everything a record holds, in one line: its id, at and by, and
// its payload with the value of each of its fields.
func dumpRecord(r Record) string {
	out := r.ID + " " + r.At.Format(time.RFC3339Nano) + " " + r.By
	v := reflect.ValueOf(r)
	for i := range v.NumField() {
		f := v.Field(i)
		if (f.Kind() == reflect.Pointer || f.Kind() == reflect.Interface) && !f.IsNil() {
			out += fmt.Sprintf(" %#v", reflect.Indirect(reflect.ValueOf(f.Interface())).Interface())
		}
	}
	return out
}

// checkRefusals reads, for each case, a task's records whose second line is the
// case's, after a first line aaaaaaaa that adds an item to learn, and checks the
// read fails with the case's message about line 2.
func checkRefusals(t *testing.T, cases map[string]string) {
	t.Helper()
	first := `{"id":"aaaaaaaa","at":"2026-11-25T10:00:00Z","by":"crew to-learn","to_learn":{"text":"Q?"}}`
	for line, want := range cases {
		task := learnTask(t, "## Log\n")
		if err := os.WriteFile(task.RecordsPath(), []byte(first+"\n"+line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := task.Records()
		if want = "001-a.records.jsonl:2: " + want; err == nil || err.Error() != want {
			t.Errorf("reading\n%s\n= %v\nwant %s", line, err, want)
		}
	}
}

// checkPayloadRefusals is checkRefusals for a record bbbbbbbb holding each
// case's payload, given as its key and value.
func checkPayloadRefusals(t *testing.T, cases map[string]string) {
	t.Helper()
	lines := map[string]string{}
	for payload, want := range cases {
		lines[`{"id":"bbbbbbbb","at":"2026-11-25T10:00:00Z","by":"crew x",`+payload+`}`] = want
	}
	checkRefusals(t, lines)
}

func TestRecordsRefuseWhatTheyCantRead(t *testing.T) {
	checkRefusals(t, map[string]string{
		`{"id":"bbbbbbbb","at":"2026-11-25T10:00:00Z","by":"crew x","to_learn":{"text":"Q?"},"extra":1}`:                                 `not a record crew can read: json: unknown field "extra"`,
		`{"id":"bbbbbbbb","at":"2026-11-25T10:00:00Z","by":"crew x","to_learn":{"text":"Q?","why":"newer"}}`:                             `not a record crew can read: json: unknown field "why"`,
		`{"id":"bbbbbbbb","at":"2026-11-25T10:00:00Z","by":"crew x"}`:                                                                    "a record holds exactly one payload, not 0",
		`{"id":"bbbbbbbb","at":"2026-11-25T10:00:00Z","by":"crew x","to_learn":{"text":"Q"},"learned":{"item":"aaaaaaaa","answer":"A"}}`: "a record holds exactly one payload, not 2",
		`{"id":"bbbbbbbb","by":"crew x","to_learn":{"text":"Q"}}`:                                                                        "a record needs an id, an at and a by",
		`{"id":"aaaaaaaa","at":"2026-11-25T10:00:00Z","by":"crew x","to_learn":{"text":"Q"}}`:                                            "id aaaaaaaa is already taken by an earlier line",
		`{"id":"bbbbbbbb","at":"2026-11-25T10:00:00Z","by":"crew x","to_learn":{"text":"Q"}} {}`:                                         "not a record crew can read: more than one value on the line",
		`- [ ] typed by hand`: "not a record crew can read: invalid character ' ' in numeric literal",
		``:                    "not a record crew can read: EOF",
	})
}

func TestStillToLearnReadsRecordsAlone(t *testing.T) {
	// Checkboxes typed into the section count for nothing.
	task := learnTask(t, "## Still to learn\n- [ ] typed by hand\n- [x] and ticked\n\n## Log\n")
	if items, err := task.StillToLearn(); err != nil || len(items) != 0 {
		t.Fatalf("StillToLearn with only typed lines = %v, %v; want none", items, err)
	}
	a := add(t, task, Record{Payload: &ToLearn{"Does the API page?"}})
	b := add(t, task, Record{Payload: &ToLearn{"Is a scan fast enough?"}})
	add(t, task, Record{Payload: &Learned{Item: b.ID, Answer: "Yes, under 50 ms."}})
	add(t, task, Record{Payload: &Learned{Item: b.ID, Answer: "Yes."}})
	items, err := task.StillToLearn()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != a.ID || !items[0].Open() || items[1].ID != b.ID || len(items[1].Settled()) != 2 || openItems(items) != 1 {
		t.Errorf("StillToLearn = %+v; want %s open, then %s with both answers", items, a.ID, b.ID)
	}
}

// crew's own questions are records, each with its item under Open questions,
// which crew still counts until it decides from the records.
func TestAskRecordsEachQuestionWithItsItem(t *testing.T) {
	task := learnTask(t, "## Open questions\n- [ ] Typed by hand?\n\n## Log\n")
	rs, err := task.ask("test",
		Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #7\n> Why not a scan?\n> \n> Just asking."},
		Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: "abc1234", Text: "CI is still red on abc1234 after 2 CI rounds."})
	if err != nil {
		t.Fatal(err)
	}
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, q := range questions {
		got = append(got, fmt.Sprintf("%s %s %s %s open=%v", q.ID, q.Question().Kind, q.Question().Asker, q.Question().For, q.Open()))
	}
	if want := []string{rs[0].ID + " collaborator @bob user open=true", rs[1].ID + " red-ci crew user open=true"}; !slices.Equal(got, want) {
		t.Errorf("Questions = %q, want %q", got, want)
	}
	if questions[1].Question().Head != "abc1234" {
		t.Errorf("the red CI question's head = %q, want abc1234", questions[1].Question().Head)
	}
	wantSection := "- [ ] Typed by hand?\n" +
		"- [ ] @bob commented on PR #7 (question " + rs[0].ID + ")\n  > Why not a scan?\n  > \n  > Just asking.\n" +
		"- [ ] CI is still red on abc1234 after 2 CI rounds. (question " + rs[1].ID + ")"
	if got := strings.TrimSpace(task.Section(questionsHeading)); got != wantSection {
		t.Errorf("Open questions =\n%s\nwant\n%s", got, wantSection)
	}
	if n := task.OpenQuestions(); n != 3 {
		t.Errorf("OpenQuestions = %d, want the typed one and the two crew asked", n)
	}
}

// Routing records each question crew goal followup sent the goal lead once:
// not one sent already, nor one named twice. An ID that no question record has,
// a marker typed by hand say, has nothing to record.
func TestRoutedRecordsNameTheQuestionsSent(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	question := func(id string) Record {
		return Record{ID: id, At: at, By: "test", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Q?"}}
	}
	records := []Record{
		question("11111111"),
		question("22222222"),
		question("33333333"),
		question("44444444"),
		{ID: "88888888", At: at, By: "crew goal followup", Payload: &Routed{Question: "33333333"}},
	}
	sent := []string{"11111111", "33333333", "22222222", "11111111", "99999999"}
	var got []string
	for _, r := range routedRecords("crew goal followup", records, sent) {
		got = append(got, r.Routed().Question)
	}
	if want := []string{"11111111", "22222222"}; !slices.Equal(got, want) {
		t.Errorf("routedRecords route %v; want each question sent once but the one sent already, %v", got, want)
	}
}

// Before crew migrate, a goal lead sent only items with no question marker, as
// written before crew ask, has nothing to record, so crew has nothing to warn of.
func TestRecordRoutedNeedsNoRecordsForUnmarkedItems(t *testing.T) {
	task := learnTask(t, "## Open questions\n- [ ] Which header style?\n\n## Log\n")
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	if err := task.recordRouted(workerQuestions(task.lines()).ids); err != nil {
		t.Errorf("recording the sends of unmarked items before migrate = %v, want nothing to record", err)
	}
}

// Before crew migrate, ask writes nothing, so the command that asked can refuse
// and lose nothing.
func TestAskWritesNothingBeforeMigrate(t *testing.T) {
	task := learnTask(t, "## Open questions\n\n## Log\n")
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	before := contents(t, task.Doc)
	_, err := task.ask("test", Question{Kind: QuestionNudge, Asker: "crew", For: "lead", Text: "Stalled?"})
	if !errors.Is(err, errNotMigrated) {
		t.Errorf("ask before migrate = %v, want it to say to run crew migrate", err)
	}
	if _, statErr := os.Stat(task.RecordsPath()); !errors.Is(statErr, os.ErrNotExist) || contents(t, task.Doc) != before {
		t.Errorf("ask before migrate wrote something: %v\n%s", statErr, contents(t, task.Doc))
	}
}

func TestSettleNudgeQuestionsChangesNothingBeforeMigrate(t *testing.T) {
	task := learnTask(t, "## Open questions\n- [ ] "+nudgeQuestionStart+" again after a nudge, with no new commit.\n\n## Log\n")
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	before := contents(t, task.Doc)
	if err := task.SettleNudgeQuestions("new commit bbb2222"); !errors.Is(err, errNotMigrated) {
		t.Errorf("settling before migrate = %v, want it to say to run crew migrate", err)
	}
	if _, statErr := os.Stat(task.RecordsPath()); !errors.Is(statErr, os.ErrNotExist) || contents(t, task.Doc) != before {
		t.Errorf("settling before migrate wrote something: %v\n%s", statErr, contents(t, task.Doc))
	}
}

// crew migrate writes a task's records, then its file, then the project's
// format. Each replaces the file whole, so a write that fails partway leaves the
// old file, never part of the new one: a reader holding the old file open still
// reads it as it was, and no temporary file is left beside it.
func TestMigrationWritesReplaceTheFileWhole(t *testing.T) {
	task := learnTask(t, "## Still to learn\n- [ ] Open?\n")
	add(t, task, Record{Payload: &ToLearn{Text: "First?"}})
	second := newRecord("test", nil)
	second.Payload = &ToLearn{Text: "Second?"}
	project := filepath.Dir(filepath.Dir(task.Path))
	if err := os.WriteFile(ledgerFormatPath(project), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, w := range []struct {
		name, path string
		write      func() error
	}{
		{"AddRecords", task.RecordsPath(), func() error { return task.AddRecords(second) }},
		{"ReplaceSection", task.Path, func() error { return task.ReplaceSection(learnHeading, "") }},
		{"writeLedgerFormat", ledgerFormatPath(project), func() error { return writeLedgerFormat(project) }},
	} {
		before, _ := os.ReadFile(w.path)
		f, err := os.Open(w.path)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.write(); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		kept := make([]byte, len(before)+100)
		n, _ := f.Read(kept)
		f.Close()
		if string(kept[:n]) != string(before) {
			t.Errorf("%s wrote into the file: one opened before it reads\n%s\nwant\n%s", w.name, kept[:n], before)
		}
		if left, _ := filepath.Glob(w.path + ".*"); len(left) > 0 {
			t.Errorf("%s left %v", w.name, left)
		}
	}
}

func TestReplaceFileGivesTheModeWriteFileWould(t *testing.T) {
	for _, c := range []struct {
		name      string
		umask     int
		old, want os.FileMode // old is 0 for no file yet
	}{
		{"an old file's mode, under a narrower umask", 0o077, 0o640, 0o640},
		{"a private file's mode, under a wider umask", 0o022, 0o600, 0o600},
		{"a new file, under the usual umask", 0o022, 0, 0o644},
		{"a new file, under a narrower umask", 0o077, 0, 0o600},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "task.md")
			if c.old != 0 {
				if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, c.old); err != nil {
					t.Fatal(err)
				}
			}
			defer syscall.Umask(syscall.Umask(c.umask))

			f, err := createReplacement(path)
			if err != nil {
				t.Fatal(err)
			}
			fi, err := f.Stat()
			f.Close()
			os.Remove(f.Name())
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != c.want {
				t.Errorf("replacement made at %v before it's written, want %v", fi.Mode().Perm(), c.want)
			}

			if err := replaceFile(path, []byte("new\n")); err != nil {
				t.Fatal(err)
			}
			fi, err = os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != c.want {
				t.Errorf("file left at %v, want %v", fi.Mode().Perm(), c.want)
			}
		})
	}
}

func TestLedgerFormat(t *testing.T) {
	task := learnTask(t, "## Log\n")
	marker := ledgerFormatPath(filepath.Dir(filepath.Dir(task.Path)))
	for content, want := range map[string]string{
		"":                             "p's ledger isn't migrated to this crew's records yet: run crew migrate",
		"0\n":                          "run crew migrate",
		fmt.Sprintln(ledgerFormat - 1): "run crew migrate",
		fmt.Sprintln(ledgerFormat + 1): "p's ledger is from a newer crew: run crew upgrade",
		"x\n":                          `holds "x", not a format number`,
	} {
		if content == "" {
			os.Remove(marker)
		} else if err := os.WriteFile(marker, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := task.StillToLearn(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("StillToLearn with ledger-format %q = %v; want %q", content, err, want)
		}
	}
}

func TestShownTask(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	write := func(task Task, records ...Record) {
		for _, r := range records {
			if err := task.AddRecords(r); err != nil {
				t.Fatal(err)
			}
		}
	}
	task := learnTask(t, "# A\n\n## Still to learn\n<!-- Items: crew to-learn.\n     More. -->\n- [ ] typed by hand\n\n## Plan\n\n## Log\n- x\n")
	write(task,
		Record{ID: "aaaaaaaa", At: at, By: "crew to-learn", Payload: &ToLearn{"Does the API page?"}},
		Record{ID: "bbbbbbbb", At: at, By: "crew migrate", Payload: &ToLearn{"Which index?"}},
		Record{ID: "cccccccc", At: at.Add(time.Hour), By: "crew learned", Payload: &Learned{"bbbbbbbb", "The existing one."}},
		Record{ID: "dddddddd", At: at.Add(2 * time.Hour), By: "crew learned", Payload: &Learned{"bbbbbbbb", "Either:\n- the existing one\n- a new one"}},
	)
	got, err := shownTask(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Still to learn\n<!-- Items: crew to-learn.\n     More. -->\n" +
		"- [ ] Does the API page? (aaaaaaaa, added 2026-11-25 10:00 by crew to-learn)\n" +
		"- [x] Which index? (bbbbbbbb, added 2026-11-25 10:00 by crew migrate)\n" +
		"  - settled 2026-11-25 11:00 by crew learned: The existing one.\n" +
		"  - settled 2026-11-25 12:00 by crew learned:\n    Either:\n    - the existing one\n    - a new one\n" +
		"\nTyped into the file, so not items crew counts (crew to-learn adds one):\n- [ ] typed by hand\n" +
		"\n## Plan\n\n## Log\n- x\n"
	if got != want {
		t.Errorf("shownTask =\n%s\nwant\n%s", got, want)
	}

	plain := "# B\n\n## Still to learn\n<!-- Items. -->\n\n## Log\n"
	bare := learnTask(t, plain)
	if got, _ := shownTask(bare.Path); got != plain {
		t.Errorf("shownTask of a task with no items = %q; want the file as it is", got)
	}
	noSection := learnTask(t, "# C\n\n## Log\n- x\n")
	if got, _ := shownTask(noSection.Path); got != "# C\n\n## Log\n- x\n" {
		t.Errorf("shownTask of a task with no section and no items = %q; want the file as it is", got)
	}
	write(noSection, Record{ID: "aaaaaaaa", At: at, By: "crew to-learn", Payload: &ToLearn{"Q?"}})
	if got, _ := shownTask(noSection.Path); got != "# C\n\n## Still to learn\n- [ ] Q? (aaaaaaaa, added 2026-11-25 10:00 by crew to-learn)\n\n## Log\n- x\n" {
		t.Errorf("shownTask of a task with items and no section = %q; want the section before Log", got)
	}
	os.WriteFile(noSection.RecordsPath(), []byte("oops\n"), 0o644)
	if got, _ := shownTask(noSection.Path); !strings.Contains(got, "## Still to learn\ncrew can't read the items still to learn: 001-a.records.jsonl:1: not a record crew can read") {
		t.Errorf("shownTask with an unreadable records file = %q; want it to say so in the section", got)
	}
	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	if got, _ := shownTask(task.Path); !strings.Contains(got, "\n\nTyped into the file, so not items crew counts (crew to-learn adds one):\n- [ ] typed by hand\n") {
		t.Errorf("shownTask with an unreadable records file in a migrated project = %q; want what's typed still marked as not items", got)
	}
}

// crew show gives the task's status history its own section, just before the
// Log, oldest change first.
func TestShownTaskStatusHistory(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	task := learnTask(t, "# A\n\n## Still to learn\n\n## Plan\n\n## Log\n- x\n")
	if err := task.AddRecords(
		Record{ID: "bbbbbbbb", At: at.Add(time.Hour), By: "crew hand-over", Payload: &StatusChanged{PROpen}},
		Record{ID: "aaaaaaaa", At: at, By: "crew dispatch", Payload: &StatusChanged{Working}},
		Record{ID: "cccccccc", At: at, By: "crew to-learn", Payload: &ToLearn{"Q?"}},
	); err != nil {
		t.Fatal(err)
	}
	got, err := shownTask(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "## Status history\n- working (2026-11-25 10:00 by crew dispatch)\n- pr-open (2026-11-25 11:00 by crew hand-over)\n\n## Log\n- x\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf("shownTask =\n%s\nwant it to end\n%s", got, want)
	}

	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	if got, _ := shownTask(task.Path); strings.Contains(got, "## Status history") {
		t.Errorf("shownTask in a project not yet migrated =\n%s\nwant no status history: its Log is the history there", got)
	}
	writeLedgerFormat(task.projectDir())
	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	if got, _ := shownTask(task.Path); !regexp.MustCompile("\n## Status history\ncrew can't read the status history: 001-a.records.jsonl:1: not a record crew can read[^\n]*\n\n## Log\n").MatchString(got) {
		t.Errorf("shownTask with an unreadable records file =\n%s\nwant the section to say so", got)
	}
}

// crew show gives each question's record under its item: what it's about, who
// asked it and when, and who it waits on or what settled it. A line with no
// record is shown as written, and a question whose item was ticked or removed
// by hand is settled, since crew counts only the unticked items.
func TestShownTaskQuestions(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	task := learnTask(t, "# A\n\n## Open questions\n<!-- Questions. -->\n"+
		"- [ ] Which way? A or B.\n"+
		"- [X] @bob commented on PR #7, comment 5 — [link](u5) (question aaaaaaaa)\n  > Why not a scan?\n"+
		"- [x] Stalled again. Settled: new commit bbb2222. (question bbbbbbbb)\n\n"+
		"- [ ] CI is still red on ccc3333: test. (question cccccccc)\n"+
		"- [ ] Which tier? (question 11111111)\n"+
		"- [ ] Split it in two? (question 22222222)\n"+
		"- [x] Add a table? (question 33333333)\n\n## Log\n- x\n")
	for _, r := range []Record{
		{ID: "aaaaaaaa", At: at, By: "crew feedback", Payload: &Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #7, comment 5 — [link](u5)\n> Why not a scan?"}},
		{ID: "bbbbbbbb", At: at, By: "crew nudge", Payload: &Question{Kind: QuestionNudge, Asker: "crew", For: "lead", Text: "Stalled again."}},
		{ID: "cccccccc", At: at, By: "crew ci-fix", Payload: &Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: "ccc3333", Text: "CI is still red on ccc3333: test."}},
		{ID: "dddddddd", At: at.Add(time.Hour), By: "crew settle", Payload: &Answered{Question: "bbbbbbbb", Text: "The worker moved on: new commit bbb2222."}},
		{ID: "eeeeeeee", At: at, By: "crew nudge", Payload: &Question{Kind: QuestionNudge, Asker: "crew", For: "lead", Text: "Its worktree is gone."}},
		{ID: "11111111", At: at, By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which tier?"}},
		{ID: "22222222", At: at, By: "crew ask", Payload: &Question{Kind: QuestionSplit, Asker: "worker", For: "goal-lead", Text: "Split it in two?"}},
		{ID: "33333333", At: at, By: "crew ask", Payload: &Question{Kind: QuestionParked, Asker: "goal-lead", For: "user", Text: "Add a table?"}},
		{ID: "44444444", At: at.Add(time.Hour), By: "crew hand-on", Payload: &HandedOn{Question: "11111111", Why: "A pricing call."}},
		{ID: "55555555", At: at.Add(time.Hour), By: "crew answer", Payload: &Answered{Question: "33333333", Text: "Yes."}},
		{ID: "66666666", At: at.Add(time.Hour), By: "crew goal followup", Payload: &Routed{Question: "22222222"}},
	} {
		if err := task.AddRecords(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := shownTask(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Open questions\n<!-- Questions. -->\n" +
		"- [ ] Which way? A or B.\n" +
		"- [X] @bob commented on PR #7, comment 5 — [link](u5) (question aaaaaaaa)\n  > Why not a scan?\n" +
		"  - PR comment from @bob, opened 2026-11-25 10:00 by crew feedback; settled: its item was ticked by hand\n" +
		"- [x] Stalled again. Settled: new commit bbb2222. (question bbbbbbbb)\n" +
		"  - stalled worker from crew, opened 2026-11-25 10:00 by crew nudge\n" +
		"  - settled 2026-11-25 11:00 by crew settle: The worker moved on: new commit bbb2222.\n\n" +
		"- [ ] CI is still red on ccc3333: test. (question cccccccc)\n" +
		"  - red CI on ccc3333 from crew, opened 2026-11-25 10:00 by crew ci-fix; waits on the user\n" +
		"- [ ] Which tier? (question 11111111)\n" +
		"  - question from the worker, opened 2026-11-25 10:00 by crew ask; waits on the user\n" +
		"  - handed on to the user 2026-11-25 11:00 by crew hand-on: A pricing call.\n" +
		"- [ ] Split it in two? (question 22222222)\n" +
		"  - split proposal from the worker, opened 2026-11-25 10:00 by crew ask; waits on the goal lead\n" +
		"  - sent to the goal lead 2026-11-25 11:00 by crew goal followup\n" +
		"- [x] Add a table? (question 33333333)\n" +
		"  - parked draft from the goal lead, opened 2026-11-25 10:00 by crew ask\n" +
		"  - settled 2026-11-25 11:00 by crew answer: Yes.\n" +
		"- [x] Its worktree is gone. (question eeeeeeee)\n" +
		"  - stalled worker from crew, opened 2026-11-25 10:00 by crew nudge; settled: its item was removed by hand\n" +
		"\n## Log\n- x\n"
	if got != want {
		t.Errorf("shownTask =\n%s\nwant\n%s", got, want)
	}

	plain := "# B\n\n## Open questions\n- [ ] Typed by hand?\n\n## Log\n"
	if got, _ := shownTask(learnTask(t, plain).Path); got != plain {
		t.Errorf("shownTask of a task with no question records = %q; want the file as it is", got)
	}
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	asWritten, _, _ := strings.Cut(contents(t, task.Doc), "## Log")
	if got, _ := shownTask(task.Path); !strings.HasPrefix(got, asWritten) {
		t.Errorf("shownTask before crew migrate = %q; want Open questions as written", got)
	}
}

// A question's follow-ups are shown in the order they were recorded, whatever
// their kinds.
func TestShownTaskGivesFollowUpsInTheOrderRecorded(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	task := learnTask(t, "# A\n\n## Open questions\n- [ ] Which tier? (question 11111111)\n\n## Log\n")
	for _, r := range []Record{
		{ID: "11111111", At: at, By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which tier?"}},
		{ID: "22222222", At: at.Add(time.Hour), By: "crew goal followup", Payload: &Routed{Question: "11111111"}},
		{ID: "33333333", At: at.Add(2 * time.Hour), By: "crew hand-on", Payload: &HandedOn{Question: "11111111", Why: "A pricing call."}},
		{ID: "44444444", At: at.Add(3 * time.Hour), By: "crew goal followup", Payload: &Routed{Question: "11111111"}},
	} {
		if err := task.AddRecords(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := shownTask(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Open questions\n- [ ] Which tier? (question 11111111)\n" +
		"  - question from the worker, opened 2026-11-25 10:00 by crew ask; waits on the user\n" +
		"  - sent to the goal lead 2026-11-25 11:00 by crew goal followup\n" +
		"  - handed on to the user 2026-11-25 12:00 by crew hand-on: A pricing call.\n" +
		"  - sent to the goal lead 2026-11-25 13:00 by crew goal followup\n" +
		"\n## Log\n"
	if got != want {
		t.Errorf("shownTask =\n%s\nwant\n%s", got, want)
	}
}

// crew show adds each section a task's records need and its file lacks before
// the Log, in alphabetical order of their headings, not the template's order.
func TestShownTaskAddsMissingSectionsInAlphabeticalOrder(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	task := learnTask(t, "# A\n\n## Log\n- x\n")
	for _, r := range []Record{
		{ID: "aaaaaaaa", At: at, By: "crew to-learn", Payload: &ToLearn{"Does the API page?"}},
		{ID: "11111111", At: at, By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Which tier?"}},
	} {
		if err := task.AddRecords(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := shownTask(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Open questions\n" +
		"- [x] Which tier? (question 11111111)\n" +
		"  - question from the worker, opened 2026-11-25 10:00 by crew ask; settled: its item was removed by hand\n" +
		"\n## Still to learn\n" +
		"- [ ] Does the API page? (aaaaaaaa, added 2026-11-25 10:00 by crew to-learn)\n" +
		"\n## Log\n- x\n"
	if got != want {
		t.Errorf("shownTask =\n%s\nwant\n%s", got, want)
	}
}

func TestMigrateStillToLearn(t *testing.T) {
	task := learnTask(t, `---
status: draft
---
## Goal
G.

## Still to learn
<!-- The old comment: tick each item. -->
- [x] Is it an indented answer?
  - Yes, on one line.
- [ ] Still open?
  A note under an open item.
- [x] Several lines?
  - **Answer:**
    - one
      - nested
    - two

- [x] Answered on its own line? Yes: like this.
- [x] Ticked with nothing?
Some prose that isn't an item.

## Plan
`)
	os.Remove(ledgerFormatPath(filepath.Dir(filepath.Dir(task.Path))))
	comment := []string{"<!-- The new comment. -->", ""}
	n, err := migrateStillToLearn(task, comment)
	if err != nil || n != 5 {
		t.Fatalf("migrateStillToLearn = %d, %v; want 5 items", n, err)
	}
	records, err := task.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	type item struct {
		text    string
		answers []string
	}
	var got []item
	for _, i := range learnItems(records) {
		it := item{text: i.ToLearn().Text}
		for _, a := range i.Settled() {
			it.answers = append(it.answers, a.Learned().Answer)
		}
		got = append(got, it)
		if i.By != "crew migrate" {
			t.Errorf("%q is by %q, want crew migrate", i.ToLearn().Text, i.By)
		}
	}
	want := []item{
		{"Is it an indented answer?", []string{"Yes, on one line."}},
		{"Still open?", nil},
		{"Several lines?", []string{"- **Answer:**\n  - one\n    - nested\n  - two"}},
		{"Answered on its own line?", []string{"Yes: like this."}},
		{"Ticked with nothing?", []string{noAnswer}},
	}
	if !slices.EqualFunc(got, want, func(a, b item) bool { return a.text == b.text && slices.Equal(a.answers, b.answers) }) {
		t.Errorf("items = %q\nwant %q", got, want)
	}
	b, _ := os.ReadFile(task.Path)
	wantFile := `---
status: draft
---
## Goal
G.

## Still to learn
<!-- The new comment. -->

  A note under an open item.
Some prose that isn't an item.

## Plan
`
	if string(b) != wantFile {
		t.Errorf("task file =\n%s\nwant\n%s", b, wantFile)
	}
}

// A crew migrate stopped after writing a task's records, and before taking the
// checkboxes out of its file, leaves both. Run again, it only takes them out.
func TestMigrateStillToLearnAfterARunCutShort(t *testing.T) {
	file := `---
status: draft
---
## Still to learn
- [x] Settled? Yes.
- [ ] Open?
`
	task := learnTask(t, file)
	os.Remove(ledgerFormatPath(filepath.Dir(filepath.Dir(task.Path))))
	if _, err := migrateStillToLearn(task, nil); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(task.RecordsPath())
	if err := os.WriteFile(task.Path, []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := migrateStillToLearn(task, nil); err != nil || n != 0 {
		t.Fatalf("migrateStillToLearn run again = %d, %v; want 0 items", n, err)
	}
	if after, _ := os.ReadFile(task.RecordsPath()); string(after) != string(before) {
		t.Errorf("records run again =\n%s\nwant them as the first run left them\n%s", after, before)
	}
	if b, _ := os.ReadFile(task.Path); strings.Contains(string(b), "- [") {
		t.Errorf("task file still has its checkboxes:\n%s", b)
	}
}

// suggestionsBefore is a memory-suggestions.md from before records, with each
// kind of line crew remember wrote and the lead ticked.
const suggestionsBefore = `# Memory suggestions: p

<!-- The old comment: tick each one. -->
- [ ] **Columns are unlimited** The user chose it over a cap of 12. (lead, 2026-11-09)
- [x] **Screenshots go in Dropbox** Collaborators can't see them. (worker:007-shots, 2026-11-10) → kept
- [X] **Specs run in parallel** It's faster: twice. (gardener, 2026-11-11) → declined: Not on CI, where they share a database.

A note someone typed.
`

// oldSuggestionsDoc is memory-suggestions.md in a project not yet in this crew's
// format, holding content.
func oldSuggestionsDoc(t *testing.T, content string) Doc {
	t.Helper()
	c := &Crew{Home: t.TempDir()}
	writeFile(t, c, content, "projects", "p", suggestionsFile)
	return c.suggestionsDoc("p")
}

func TestMigrateMemorySuggestions(t *testing.T) {
	d := oldSuggestionsDoc(t, suggestionsBefore)
	n, err := migrateMemorySuggestions(d, "p")
	if err != nil || n != 3 {
		t.Fatalf("migrateMemorySuggestions = %d, %v; want 3 suggestions", n, err)
	}
	records, err := d.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if r.By != "crew migrate" {
			t.Errorf("%s is by %q, want crew migrate", r.ID, r.By)
		}
	}
	// As the lines read before, with the date each was made on.
	id, settled := regexp.MustCompile(`^(- \[.\]) [0-9a-f]{8} `), regexp.MustCompile(`^  - (kept|declined) .* by crew migrate`)
	got := suggestionLines(suggestions(records))
	for i, l := range got {
		got[i] = settled.ReplaceAllString(id.ReplaceAllString(l, "$1 "), "  $1")
	}
	want := []string{
		"- [ ] **Columns are unlimited** The user chose it over a cap of 12. (lead, 2026-11-09)",
		"- [x] **Screenshots go in Dropbox** Collaborators can't see them. (worker:007-shots, 2026-11-10)",
		"  kept",
		"- [x] **Specs run in parallel** It's faster: twice. (gardener, 2026-11-11)",
		"  declined: Not on CI, where they share a database.",
	}
	if !slices.Equal(got, want) {
		t.Errorf("suggestions =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	b, _ := os.ReadFile(d.Path)
	if want := suggestionsHead("p") + "\nA note someone typed.\n"; string(b) != want {
		t.Errorf("file =\n%s\nwant\n%s", b, want)
	}
}

// A crew migrate stopped after writing the records, and before rewriting the
// file, leaves both. Run again, it only rewrites the file.
func TestMigrateMemorySuggestionsAfterARunCutShort(t *testing.T) {
	d := oldSuggestionsDoc(t, suggestionsBefore)
	if _, err := migrateMemorySuggestions(d, "p"); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(d.RecordsPath())
	if err := os.WriteFile(d.Path, []byte(suggestionsBefore), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := migrateMemorySuggestions(d, "p"); err != nil || n != 0 {
		t.Fatalf("migrateMemorySuggestions run again = %d, %v; want 0", n, err)
	}
	if after, _ := os.ReadFile(d.RecordsPath()); string(after) != string(before) {
		t.Errorf("records run again =\n%s\nwant them as the first run left them\n%s", after, before)
	}
	if b, _ := os.ReadFile(d.Path); strings.Contains(string(b), "- [") {
		t.Errorf("file still has its checkboxes:\n%s", b)
	}
}

// A suggestion's text may hold "<!--", which crew remember wrote as given: the
// migration keeps it, and doesn't take it for a comment that hides the lines
// after it, suggestions or typed.
func TestMigrateMemorySuggestionsKeepsCommentMarkersInTheirText(t *testing.T) {
	d := oldSuggestionsDoc(t, "# Memory suggestions: p\n\n"+
		"- [x] **Imports keep `<!--private-->` markers** As `<!-- x -->` in the why. (lead, 2026-11-09) → declined: Only `<!--this-->` one.\n"+
		"- [ ] **An open `<!--` marker** Never closed. (lead, 2026-11-10)\n"+
		"A note someone typed.\n"+
		"- [ ] **The next one** Still read. (lead, 2026-11-11)\n")
	if n, err := migrateMemorySuggestions(d, "p"); err != nil || n != 3 {
		t.Fatalf("migrateMemorySuggestions = %d, %v; want 3 suggestions", n, err)
	}
	records, err := d.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	all := suggestions(records)
	got := []string{all[0].Suggested().Fact, all[0].Suggested().Why, all[0].Settled()[0].Declined().Reason, all[1].Suggested().Fact, all[2].Suggested().Fact}
	want := []string{"Imports keep `<!--private-->` markers", "As `<!-- x -->` in the why", "Only `<!--this-->` one.", "An open `<!--` marker", "The next one"}
	if !slices.Equal(got, want) {
		t.Errorf("migrated %q, want %q", got, want)
	}
	b, _ := os.ReadFile(d.Path)
	if want := suggestionsHead("p") + "\nA note someone typed.\n"; string(b) != want {
		t.Errorf("file =\n%s\nwant\n%s", b, want)
	}
}

// A suggestion line crew can't read stops the migration before it writes
// anything, naming the line.
func TestMigrateMemorySuggestionsRefusesWhatItCantRead(t *testing.T) {
	for line, want := range map[string]string{
		"- [ ] **A** a. (lead, 2026-11-09) → kept":   "only a ticked one",
		"- [x] **A** a. (lead, 2026-11-09)":          "only a ticked one",
		"- [x] **A** a. (lead, 2026-11-09) → sorted": "not a suggestion crew can read",
		"- [ ] A fact typed without the shape":       "not a suggestion crew can read",
		"- [ ] **A** a. (lead, 2026-13-40)":          "month out of range",
	} {
		content := "# Memory suggestions: p\n\n- [ ] **B** b. (lead, 2026-11-09)\n" + line + "\n"
		d := oldSuggestionsDoc(t, content)
		_, err := migrateMemorySuggestions(d, "p")
		if err == nil || !strings.Contains(err.Error(), "memory-suggestions.md:4: ") || !strings.Contains(err.Error(), want) {
			t.Errorf("migrating %q: %v; want memory-suggestions.md:4 and %q", line, err, want)
		}
		if b, _ := os.ReadFile(d.Path); string(b) != content || isFile(d.RecordsPath()) {
			t.Errorf("migrating %q changed the ledger", line)
		}
	}
}

// A project with no suggestions file has nothing to migrate.
func TestMigrateMemorySuggestionsWithoutAFile(t *testing.T) {
	d := Doc{filepath.Join(t.TempDir(), "projects", "p", suggestionsFile)}
	if n, err := migrateMemorySuggestions(d, "p"); err != nil || n != 0 || isFile(d.Path) {
		t.Errorf("migrateMemorySuggestions = %d, %v, file made %v; want nothing done", n, err, isFile(d.Path))
	}
}

// spikeTask is a spike's task file in a project whose ledger is in this crew's
// format, with the report given before its Log.
func spikeTask(t *testing.T, status, report string) Task {
	t.Helper()
	return learnTask(t, "---\nkind: spike\nstatus: "+status+"\n---\n# S\n\n"+report+"## Log\n- x\n")
}

func TestConclusionIsTheLastRecorded(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	task := spikeTask(t, "working", "## Report\nAnswer: from the report\n\n")
	if conclusion, err := task.Conclusion(); err != nil || conclusion != "" {
		t.Errorf("Conclusion with only a report = %q, %v; want none: crew reads the conclusion from records alone", conclusion, err)
	}
	// A union merge of two clones' records may put the later conclusion first.
	for _, r := range []Record{
		{ID: "bbbbbbbb", At: at.Add(time.Hour), By: "crew conclude", Payload: &Concluded{"yes, by cursor"}},
		{ID: "aaaaaaaa", At: at, By: "crew conclude", Payload: &Concluded{"no, by offset"}},
	} {
		if err := task.AddRecords(r); err != nil {
			t.Fatal(err)
		}
	}
	if conclusion, err := task.Conclusion(); err != nil || conclusion != "yes, by cursor" {
		t.Errorf("Conclusion = %q, %v; want the one recorded last, whatever its line", conclusion, err)
	}
	// Within a second, the later line is the later conclusion.
	if err := task.AddRecords(Record{ID: "cccccccc", At: at.Add(time.Hour), By: "crew conclude", Payload: &Concluded{"yes, 100 rows a page"}}); err != nil {
		t.Fatal(err)
	}
	if conclusion, _ := task.Conclusion(); conclusion != "yes, 100 rows a page" {
		t.Errorf("Conclusion with two recorded in the same second = %q; want the later line", conclusion)
	}
	os.Remove(ledgerFormatPath(filepath.Dir(filepath.Dir(task.Path))))
	if _, err := task.Conclusion(); err == nil || !strings.Contains(err.Error(), "run crew migrate") {
		t.Errorf("Conclusion before crew migrate = %v; want it to say to run crew migrate", err)
	}
}

func TestShownTaskGivesASpikesConclusion(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	task := spikeTask(t, "working", "## Report\nTried paging.\n\n")
	if got, _ := shownTask(task.Path); strings.Contains(got, "## Conclusion") {
		t.Errorf("shownTask of a spike with no conclusion recorded = %q; want no Conclusion section", got)
	}
	for _, r := range []Record{
		{ID: "aaaaaaaa", At: at, By: "crew conclude", Payload: &Concluded{"no"}},
		{ID: "bbbbbbbb", At: at.Add(time.Hour), By: "crew conclude", Payload: &Concluded{"yes, by cursor"}},
	} {
		if err := task.AddRecords(r); err != nil {
			t.Fatal(err)
		}
	}
	want := "---\nkind: spike\nstatus: working\n---\n# S\n\n## Report\nTried paging.\n\n" +
		"## Conclusion\nyes, by cursor (recorded 2026-11-25 11:00 by crew conclude)\n\n## Log\n- x\n"
	if got, _ := shownTask(task.Path); got != want {
		t.Errorf("shownTask =\n%s\nwant\n%s", got, want)
	}
	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	if got, _ := shownTask(task.Path); !strings.Contains(got, "## Conclusion\ncrew can't read the conclusion: 001-a.records.jsonl:1: not a record crew can read") {
		t.Errorf("shownTask with an unreadable records file = %q; want the Conclusion section to say so", got)
	}
}

func TestReportConclusion(t *testing.T) {
	for report, want := range map[string]string{
		"## Report\nAnswer: yes, it pages by cursor\n\nTried: …\n": "yes, it pages by cursor",
		"## Report\n<!-- comment -->\n\nAnswer:   no  \nmore\n":    "no",
		"## Report\nTried first\nAnswer: later\n":                  "",
		"## Report\nAnswer:\n":                                     "",
		"## Goal\nAnswer: not a report\n":                          "",
	} {
		if got := reportConclusion(spikeTask(t, "done", report+"\n")); got != want {
			t.Errorf("reportConclusion of %q = %q; want %q", report, got, want)
		}
	}
}

// crew migrate records a spike's conclusion from its report's first line, once:
// not for a spike that has one recorded, nor for one whose report doesn't start
// with it, and it leaves every task file as it was.
func TestMigrateSpikeConclusion(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	recorded := spikeTask(t, "done", "## Report\nAnswer: from the report\n\n")
	if err := recorded.AddRecords(Record{ID: "aaaaaaaa", At: at, By: "crew conclude", Payload: &Concluded{"as recorded"}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name       string
		task       Task
		moved      bool
		conclusion string // the conclusion recorded once it's run, by whom
		by         string
	}{
		{"a report that starts with an Answer: line", spikeTask(t, "done", "## Report\nAnswer: yes, 100 rows a page\nTried paging.\n\n"), true, "yes, 100 rows a page", "crew migrate"},
		{"a report that doesn't", spikeTask(t, "done", "## Report\nWe tried paging, and it didn't answer.\n\n"), false, "", ""},
		{"a conclusion recorded already", recorded, false, "as recorded", "crew conclude"},
		{"a task that isn't a spike", learnTask(t, "---\nstatus: merged\n---\n## Report\nAnswer: not a spike\n\n## Log\n"), false, "", ""},
	} {
		project := filepath.Dir(filepath.Dir(c.task.Path))
		before, _ := os.ReadFile(c.task.Path)
		os.Remove(ledgerFormatPath(project))
		if moved, err := migrateSpikeConclusion(c.task); err != nil || moved != c.moved {
			t.Errorf("%s: migrateSpikeConclusion = %v, %v; want %v", c.name, moved, err, c.moved)
		}
		// Run again, as after a migration cut short, it records nothing more.
		if moved, err := migrateSpikeConclusion(c.task); err != nil || moved {
			t.Errorf("%s: migrateSpikeConclusion run again = %v, %v; want nothing recorded", c.name, moved, err)
		}
		writeLedgerFormat(project)
		records, err := c.task.Records()
		if err != nil {
			t.Fatal(err)
		}
		r, _ := lastConclusion(records)
		if conclusion, _ := c.task.Conclusion(); conclusion != c.conclusion || r.By != c.by || c.conclusion != "" && len(records) != 1 {
			t.Errorf("%s: conclusion %q by %q in %d record(s); want %q by %q in one", c.name, conclusion, r.By, len(records), c.conclusion, c.by)
		}
		if after, _ := os.ReadFile(c.task.Path); string(after) != string(before) {
			t.Errorf("%s: migrateSpikeConclusion changed the task file to\n%s\nfrom\n%s", c.name, after, before)
		}
	}
}

func TestReportLine(t *testing.T) {
	task := spikeTask(t, "done", "## Report\nTried paging.\n\n")
	task.Set("informs", "002-b")
	if line, err := reportLine(task); err != nil || line != "001-a reported, with no conclusion recorded: read its report; it informs 002-b (task file: "+task.Path+")" {
		t.Errorf("reportLine of a spike with no conclusion recorded = %q, %v; want it to say so, not send an empty conclusion, should its records have lost it", line, err)
	}
	if err := task.AddRecords(Record{ID: "aaaaaaaa", At: time.Now(), By: "crew conclude", Payload: &Concluded{"yes, by cursor"}}); err != nil {
		t.Fatal(err)
	}
	if line, err := reportLine(task); err != nil || line != "001-a reported: yes, by cursor; it informs 002-b (task file: "+task.Path+")" {
		t.Errorf("reportLine = %q, %v; want the recorded conclusion", line, err)
	}
}

func TestMigrateStatusHistory(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 11, day, hour, minute, 0, 0, time.Local) }
	recorded := learnTask(t, "---\nstatus: working\n---\n## Log\n- 2026-11-01 09:00 — status → working\n")
	if err := recorded.AddRecords(Record{ID: "aaaaaaaa", At: at(1, 9, 0), By: "crew dispatch", Payload: &StatusChanged{Working}}); err != nil {
		t.Fatal(err)
	}
	type change struct {
		to Status
		at time.Time
		by string
	}
	for _, c := range []struct {
		name     string
		task     Task
		recorded bool
		history  []change
	}{
		{"a task with status lines", learnTask(t, `---
status: merged
---
## Log
- 2026-11-01 09:00 — created
- 2026-11-01 09:05 — status → ready
- 2026-11-01 09:10 — go-ahead (002-b pr-open) ended: the task is working now
- 2026-11-01 09:10 — status → working
- 2026-11-01 09:10 — dispatched: worker a
- 2026-11-02 10:00 — status → pr-open
- 2026-11-02 11:00 — followup (resume): worker a
- 2026-11-03 12:00 — status → merged
- 2026-11-03 12:00 — PR merged
`), true, []change{
			{Ready, at(1, 9, 5), "crew migrate"}, {Working, at(1, 9, 10), "crew migrate"},
			{PROpen, at(2, 10, 0), "crew migrate"}, {Merged, at(3, 12, 0), "crew migrate"},
		}},
		{"an old task, dispatched before every change was logged", learnTask(t, `---
status: merged
---
## Log
- 2026-11-01 09:05 — status → ready
- 2026-11-01 09:10 — dispatched: worker a
- 2026-11-01 09:20 — status → working
- 2026-11-01 14:00 — followup (resume): worker a — note: use the cursor
- 2026-11-02 10:00 — status → pr-open
- 2026-11-02 10:55 — review round 1 recorded (1 reviews, 2 inline, 0 conversation)
- 2026-11-02 11:00 — followup (resume): worker a
- 2026-11-02 11:30 — status → needs-input
- 2026-11-02 12:00 — followup (resume): worker a — note: take option b
- 2026-11-02 13:00 — status → pr-open
- 2026-11-02 14:00 — followup (resume): worker a, carrying on after a pause
- 2026-11-03 12:00 — PR merged
`), true, []change{
			{Ready, at(1, 9, 5), "crew migrate"}, {Working, at(1, 9, 10), "crew migrate"},
			{PROpen, at(2, 10, 0), "crew migrate"}, {AddressingFeedback, at(2, 11, 0), "crew migrate"},
			{NeedsInput, at(2, 11, 30), "crew migrate"}, {Working, at(2, 12, 0), "crew migrate"},
			{PROpen, at(2, 13, 0), "crew migrate"}, {Merged, at(3, 12, 0), "crew migrate"},
		}},
		{"an old task whose later commands logged their own changes", learnTask(t, `---
status: merged
---
## Log
- 2026-11-01 09:05 — status → ready
- 2026-11-01 09:10 — dispatched: worker a
- 2026-11-01 12:00 — followup (resume): worker a, as its turn ended mid-task
- 2026-11-02 10:00 — status → pr-open
- 2026-11-16 09:00 — status → needs-input
- 2026-11-16 10:00 — status → addressing-feedback
- 2026-11-16 10:00 — followup (resume): worker a — note: carry on
- 2026-11-16 12:00 — followup (resume): worker a, as its turn ended mid-task
- 2026-11-17 12:00 — status → pr-open
- 2026-11-17 13:00 — review round 2 recorded: a request for another automated review
- 2026-11-17 13:00 — status → addressing-feedback
- 2026-11-17 13:00 — followup (resume): worker a
- 2026-11-17 15:00 — status → pr-open
- 2026-11-18 12:00 — status → merged
- 2026-11-18 12:00 — PR merged
`), true, []change{
			{Ready, at(1, 9, 5), "crew migrate"}, {Working, at(1, 9, 10), "crew migrate"},
			{PROpen, at(2, 10, 0), "crew migrate"}, {NeedsInput, at(16, 9, 0), "crew migrate"},
			{AddressingFeedback, at(16, 10, 0), "crew migrate"}, {PROpen, at(17, 12, 0), "crew migrate"},
			{AddressingFeedback, at(17, 13, 0), "crew migrate"}, {PROpen, at(17, 15, 0), "crew migrate"},
			{Merged, at(18, 12, 0), "crew migrate"},
		}},
		{"a task with its history recorded already", recorded, false, []change{{Working, at(1, 9, 0), "crew dispatch"}}},
		{"a task with no status line", learnTask(t, "---\nstatus: draft\n---\n## Log\n- 2026-11-01 09:00 — created\n"), false, nil},
	} {
		project := c.task.projectDir()
		before, _ := os.ReadFile(c.task.Path)
		os.Remove(ledgerFormatPath(project))
		if recorded, err := migrateStatusHistory(c.task); err != nil || recorded != c.recorded {
			t.Errorf("%s: migrateStatusHistory = %v, %v; want %v", c.name, recorded, err, c.recorded)
		}
		// Run again, as after a migration cut short, it records nothing more.
		if recorded, err := migrateStatusHistory(c.task); err != nil || recorded {
			t.Errorf("%s: migrateStatusHistory run again = %v, %v; want nothing recorded", c.name, recorded, err)
		}
		writeLedgerFormat(project)
		history, err := c.task.StatusHistory()
		if err != nil {
			t.Fatal(err)
		}
		var got []change
		for _, r := range history {
			got = append(got, change{r.StatusChanged().To, r.At, r.By})
		}
		if !slices.EqualFunc(got, c.history, func(a, b change) bool { return a.to == b.to && a.at.Equal(b.at) && a.by == b.by }) {
			t.Errorf("%s: status history = %v, want %v", c.name, got, c.history)
		}
		if after, _ := os.ReadFile(c.task.Path); string(after) != string(before) {
			t.Errorf("%s: migrateStatusHistory changed the task file to\n%s\nfrom\n%s", c.name, after, before)
		}
	}
}

// A crew migrate stopped partway through a project, by a task whose records,
// or whose file, it can't read, and run again once it's mended, leaves each
// task one history. The project stays at its format until then.
func TestMigrateCarriesOnAfterARunCutShort(t *testing.T) {
	for _, c := range []struct {
		name         string
		damage, mend func(t *testing.T, task Task)
	}{
		{"records it can't read",
			func(t *testing.T, task Task) {
				if err := os.WriteFile(task.RecordsPath(), []byte("- [ ] typed by hand\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			func(t *testing.T, task Task) {
				if err := os.Remove(task.RecordsPath()); err != nil {
					t.Fatal(err)
				}
			}},
		{"a task file it can't read",
			func(t *testing.T, task Task) {
				if os.Geteuid() == 0 {
					t.Skip("root reads a file whatever its mode")
				}
				if err := os.Chmod(task.Path, 0); err != nil {
					t.Fatal(err)
				}
			},
			func(t *testing.T, task Task) {
				if err := os.Chmod(task.Path, 0o644); err != nil {
					t.Fatal(err)
				}
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			template, err := os.ReadFile("../../templates/task.md")
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, f.Crew, string(template), "templates", "task.md")
			var tasks []Task
			for _, id := range []string{"001-a", "002-b", "003-c"} {
				task := reportTask(t, f.Crew, "p", id, false, "status: working")
				if err := task.Log(statusLogged + string(Working)); err != nil {
					t.Fatal(err)
				}
				tasks = append(tasks, task)
			}
			project := tasks[1].projectDir()
			writeFile(t, f.Crew, "3\n", "projects", "p", "ledger-format")
			c.damage(t, tasks[1])

			if err := cmdMigrate(f.Crew, nil); err == nil || !strings.Contains(err.Error(), "002-b") {
				t.Fatalf("crew migrate = %v, want it to stop at 002-b", err)
			}
			if format, _ := os.ReadFile(ledgerFormatPath(project)); string(format) != "3\n" {
				t.Errorf("ledger-format after the run cut short = %q, want it left at 3", format)
			}
			c.mend(t, tasks[1])
			if err := cmdMigrate(f.Crew, nil); err != nil {
				t.Fatalf("crew migrate run again: %v", err)
			}
			for _, task := range tasks {
				history, err := task.StatusHistory()
				if err != nil || len(history) != 1 || history[0].StatusChanged().To != Working {
					t.Errorf("%s: status history %+v, %v; want working, once", task.ID(), history, err)
				}
			}
		})
	}
}
