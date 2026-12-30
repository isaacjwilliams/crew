package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	return Task{Doc{Path: p}}
}

// add appends a record, as crew to-learn or crew learned does, and returns it.
// It's made now, unless r says when.
func add(t *testing.T, task Task, r Record) Record {
	t.Helper()
	records, _ := task.Records()
	n := newRecord("test", records)
	n.Payload = r.Payload
	if !r.At.IsZero() {
		n.At = r.At
	}
	if err := task.AddRecords(n); err != nil {
		t.Fatal(err)
	}
	return n
}

// What a caller does to the list it got changes nothing for the next one, though both get
// what the same snapshot keeps.
func TestRecordsGivesEachCallerAListOfItsOwn(t *testing.T) {
	task := learnTask(t, sampleTask)
	first := add(t, task, Record{Payload: &Stepped{Step: "observing", Move: "Under"}})
	add(t, task, Record{Payload: &Stepped{Step: "with-user", Move: "HandedOver"}})
	kept := (&Crew{}).snapshots()().doc(task.Path)
	records, err := kept.Records()
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(records)
	if again, _ := kept.Records(); len(again) != 2 || again[0].ID != first.ID {
		t.Errorf("after one caller reversed its list, the next gets %+v, want the records oldest first", again)
	}
}

// A records file holding every kind of record, with each optional field both
// set and left out, reads to the records in testdata/every-kind.golden, and
// each record written back is its line, byte for byte. crew wrote the file, and
// the golden file holds what crew read from it: at 0f3f11c, and for a kind
// or a field added since, when it was added.
func TestRecordsReadAndWriteAsTheyAlwaysHave(t *testing.T) {
	d := Doc{Path: "testdata/every-kind.md"}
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

// dumpRecord is everything a record holds, in one line: its id, at and by, the
// ones it comes after if it says so, and its payload with the value of each of its fields.
func dumpRecord(r Record) string {
	head := r.ID + " " + r.At.Format(time.RFC3339Nano) + " " + r.By
	if r.After != nil {
		head += fmt.Sprintf(" after %q", r.After)
	}
	return head + " " + dumpPayload(r.Payload)
}

// dumpPayload is a payload as %#v prints it, but with raw JSON as its text:
// %#v prints its bytes, under a type name that changed in Go 1.27.
func dumpPayload(p Payload) string {
	v := reflect.Indirect(reflect.ValueOf(p))
	var fields []string
	for i := range v.NumField() {
		value := fmt.Sprintf("%#v", v.Field(i).Interface())
		if raw, ok := v.Field(i).Interface().(json.RawMessage); ok {
			value = fmt.Sprintf("%q", string(raw))
		}
		fields = append(fields, v.Type().Field(i).Name+":"+value)
	}
	return v.Type().String() + "{" + strings.Join(fields, ", ") + "}"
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

// crew's own questions are records, each with its item under Open questions
// for people reading the file.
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
	task := learnTask(t, "## Open questions\n- [ ] Its worker's turn ended mid-task again after a nudge, with no new commit.\n\n## Log\n")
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

func TestTaskWithRecords(t *testing.T) {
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
		Record{ID: "eeeeeeee", At: at.Add(30 * time.Minute), By: "crew new", Payload: &SpikeOpened{"aaaaaaaa", "042-try-cursor-paging"}},
		Record{ID: "cccccccc", At: at.Add(time.Hour), By: "crew learned", Payload: &Learned{"bbbbbbbb", "The existing one."}},
		Record{ID: "dddddddd", At: at.Add(2 * time.Hour), By: "crew learned", Payload: &Learned{"bbbbbbbb", "Either:\n- the existing one\n- a new one"}},
	)
	got, err := taskWithRecords(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Still to learn\n<!-- Items: crew to-learn.\n     More. -->\n" +
		"- [ ] Does the API page? (aaaaaaaa, added 2026-11-25 10:00 by crew to-learn)\n" +
		"  - spike opened 2026-11-25 10:30 by crew new: 042-try-cursor-paging\n" +
		"- [x] Which index? (bbbbbbbb, added 2026-11-25 10:00 by crew migrate)\n" +
		"  - settled 2026-11-25 11:00 by crew learned: The existing one.\n" +
		"  - settled 2026-11-25 12:00 by crew learned:\n    Either:\n    - the existing one\n    - a new one\n" +
		"\nTyped into the file, so not items crew counts (crew to-learn adds one):\n- [ ] typed by hand\n" +
		"\n## Plan\n\n## Log\n- x\n"
	if got != want {
		t.Errorf("taskWithRecords =\n%s\nwant\n%s", got, want)
	}

	plain := "# B\n\n## Still to learn\n<!-- Items. -->\n\n## Log\n"
	bare := learnTask(t, plain)
	if got, _ := taskWithRecords(bare.Path); got != plain {
		t.Errorf("taskWithRecords of a task with no items = %q; want the file as it is", got)
	}
	noSection := learnTask(t, "# C\n\n## Log\n- x\n")
	if got, _ := taskWithRecords(noSection.Path); got != "# C\n\n## Log\n- x\n" {
		t.Errorf("taskWithRecords of a task with no section and no items = %q; want the file as it is", got)
	}
	write(noSection, Record{ID: "aaaaaaaa", At: at, By: "crew to-learn", Payload: &ToLearn{"Q?"}})
	if got, _ := taskWithRecords(noSection.Path); got != "# C\n\n## Still to learn\n- [ ] Q? (aaaaaaaa, added 2026-11-25 10:00 by crew to-learn)\n\n## Log\n- x\n" {
		t.Errorf("taskWithRecords of a task with items and no section = %q; want the section before Log", got)
	}
	os.WriteFile(noSection.RecordsPath(), []byte("oops\n"), 0o644)
	if got, _ := taskWithRecords(noSection.Path); !strings.Contains(got, "## Still to learn\ncrew can't read the items still to learn: 001-a.records.jsonl:1: not a record crew can read") {
		t.Errorf("taskWithRecords with an unreadable records file = %q; want it to say so in the section", got)
	}
	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	if got, _ := taskWithRecords(task.Path); !strings.Contains(got, "\n\nTyped into the file, so not items crew counts (crew to-learn adds one):\n- [ ] typed by hand\n") {
		t.Errorf("taskWithRecords with an unreadable records file in a migrated project = %q; want what's typed still marked as not items", got)
	}
}

// crew show gives the task's status history its own section, just before the
// Log, oldest change first.
func TestTaskWithRecordsStatusHistory(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	task := learnTask(t, "# A\n\n## Still to learn\n\n## Plan\n\n## Log\n- x\n")
	if err := task.AddRecords(
		Record{ID: "bbbbbbbb", At: at.Add(time.Hour), By: "crew hand-over", Payload: &StatusChanged{To: PROpen}},
		Record{ID: "aaaaaaaa", At: at, By: "crew dispatch", Payload: &StatusChanged{To: Working}},
		Record{ID: "cccccccc", At: at, By: "crew to-learn", Payload: &ToLearn{"Q?"}},
	); err != nil {
		t.Fatal(err)
	}
	got, err := taskWithRecords(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "## Status history\n- working (2026-11-25 10:00 by crew dispatch)\n- pr-open (2026-11-25 11:00 by crew hand-over)\n\n## Log\n- x\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf("taskWithRecords =\n%s\nwant it to end\n%s", got, want)
	}

	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	if got, _ := taskWithRecords(task.Path); strings.Contains(got, "## Status history") {
		t.Errorf("taskWithRecords in a project not yet migrated =\n%s\nwant no status history: its Log is the history there", got)
	}
	writeLedgerFormat(task.projectDir())
	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	if got, _ := taskWithRecords(task.Path); !regexp.MustCompile("\n## Status history\ncrew can't read the status history: 001-a.records.jsonl:1: not a record crew can read[^\n]*\n\n## Log\n").MatchString(got) {
		t.Errorf("taskWithRecords with an unreadable records file =\n%s\nwant the section to say so", got)
	}
}

// crew show gives each question's record under its item: what it's about, who
// asked it and when, and who it waits on or what settled it. A line with no
// record is shown as written. An item ticked or removed by hand settles
// nothing: its question still waits, and one whose item is gone is shown
// with an item again.
func TestTaskWithRecordsQuestions(t *testing.T) {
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
	got, err := taskWithRecords(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Open questions\n<!-- Questions. -->\n" +
		"- [ ] Which way? A or B.\n" +
		"- [X] @bob commented on PR #7, comment 5 — [link](u5) (question aaaaaaaa)\n  > Why not a scan?\n" +
		"  - PR comment from @bob, opened 2026-11-25 10:00 by crew feedback; waits on the user\n" +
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
		"- [ ] Its worktree is gone. (question eeeeeeee)\n" +
		"  - stalled worker from crew, opened 2026-11-25 10:00 by crew nudge; waits on the lead\n" +
		"\n## Log\n- x\n"
	if got != want {
		t.Errorf("taskWithRecords =\n%s\nwant\n%s", got, want)
	}

	plain := "# B\n\n## Open questions\n- [ ] Typed by hand?\n\n## Log\n"
	if got, _ := taskWithRecords(learnTask(t, plain).Path); got != plain {
		t.Errorf("taskWithRecords of a task with no question records = %q; want the file as it is", got)
	}
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	asWritten, _, _ := strings.Cut(contents(t, task.Doc), "## Log")
	if got, _ := taskWithRecords(task.Path); !strings.HasPrefix(got, asWritten) {
		t.Errorf("taskWithRecords before crew migrate = %q; want Open questions as written", got)
	}
}

// A question's follow-ups are shown in the order they were recorded, whatever
// their kinds.
func TestTaskWithRecordsGivesFollowUpsInTheOrderRecorded(t *testing.T) {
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
	got, err := taskWithRecords(task.Path)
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
		t.Errorf("taskWithRecords =\n%s\nwant\n%s", got, want)
	}
}

// crew show adds each section a task's records need and its file lacks before
// the Log, in alphabetical order of their headings, not the template's order.
func TestTaskWithRecordsAddsMissingSectionsInAlphabeticalOrder(t *testing.T) {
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
	got, err := taskWithRecords(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Open questions\n" +
		"- [ ] Which tier? (question 11111111)\n" +
		"  - question from the worker, opened 2026-11-25 10:00 by crew ask; waits on the user\n" +
		"\n## Still to learn\n" +
		"- [ ] Does the API page? (aaaaaaaa, added 2026-11-25 10:00 by crew to-learn)\n" +
		"\n## Log\n- x\n"
	if got != want {
		t.Errorf("taskWithRecords =\n%s\nwant\n%s", got, want)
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
	n, err := migrateStillToLearn(task)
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
	if _, err := migrateStillToLearn(task); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(task.RecordsPath())
	if err := os.WriteFile(task.Path, []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := migrateStillToLearn(task); err != nil || n != 0 {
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
	d := Doc{Path: filepath.Join(t.TempDir(), "projects", "p", suggestionsFile)}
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

func TestTaskWithRecordsGivesASpikesConclusion(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	task := spikeTask(t, "working", "## Report\nTried paging.\n\n")
	if got, _ := taskWithRecords(task.Path); strings.Contains(got, "## Conclusion") {
		t.Errorf("taskWithRecords of a spike with no conclusion recorded = %q; want no Conclusion section", got)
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
	if got, _ := taskWithRecords(task.Path); got != want {
		t.Errorf("taskWithRecords =\n%s\nwant\n%s", got, want)
	}
	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	if got, _ := taskWithRecords(task.Path); !strings.Contains(got, "## Conclusion\ncrew can't read the conclusion: 001-a.records.jsonl:1: not a record crew can read") {
		t.Errorf("taskWithRecords with an unreadable records file = %q; want the Conclusion section to say so", got)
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
		r, _ := newest(records, concluded)
		if conclusion, _ := c.task.Conclusion(); conclusion != c.conclusion || r.By != c.by || c.conclusion != "" && len(records) != 1 {
			t.Errorf("%s: conclusion %q by %q in %d record(s); want %q by %q in one", c.name, conclusion, r.By, len(records), c.conclusion, c.by)
		}
		if after, _ := os.ReadFile(c.task.Path); string(after) != string(before) {
			t.Errorf("%s: migrateSpikeConclusion changed the task file to\n%s\nfrom\n%s", c.name, after, before)
		}
	}
}

// crew migrate dismisses each spike that's done already, once, and no other
// task, and it leaves every task file as it was.
func TestMigrateDoneSpike(t *testing.T) {
	dismissed := spikeTask(t, "done", "")
	if err := dismissed.AddRecords(Record{ID: "aaaaaaaa", At: time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local), By: "crew dismiss", Payload: &Dismissed{}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		task  Task
		moved bool
		by    string // who dismissed it, once it's run
	}{
		{"a done spike", spikeTask(t, "done", ""), true, "crew migrate"},
		{"one dismissed already", dismissed, false, "crew dismiss"},
		{"a spike at work", spikeTask(t, "working", ""), false, ""},
		{"a done task that isn't a spike", learnTask(t, "---\nstatus: done\n---\n# B\n\n## Log\n"), false, ""},
	} {
		project := filepath.Dir(filepath.Dir(c.task.Path))
		before, _ := os.ReadFile(c.task.Path)
		os.Remove(ledgerFormatPath(project))
		if moved, err := migrateDoneSpike(c.task); err != nil || moved != c.moved {
			t.Errorf("%s: migrateDoneSpike = %v, %v; want %v", c.name, moved, err, c.moved)
		}
		// Run again, as after a migration cut short, it dismisses nothing more.
		if moved, err := migrateDoneSpike(c.task); err != nil || moved {
			t.Errorf("%s: migrateDoneSpike run again = %v, %v; want nothing dismissed", c.name, moved, err)
		}
		writeLedgerFormat(project)
		records, err := c.task.Records()
		if err != nil {
			t.Fatal(err)
		}
		r, _ := dismissal(records)
		if r.By != c.by || len(records) > 1 {
			t.Errorf("%s: dismissed by %q in %d record(s); want by %q in at most one", c.name, r.By, len(records), c.by)
		}
		if after, _ := os.ReadFile(c.task.Path); string(after) != string(before) {
			t.Errorf("%s: migrateDoneSpike changed the task file to\n%s\nfrom\n%s", c.name, after, before)
		}
	}
}

// crew migrate counts as sent to a goal lead only what crew sent it before it
// kept question records: its workers' questions, and never the ones crew
// recorded for the user, a collaborator's comment or CI still red past
// MAX_CI_FIXES.
func TestMigrateReadsWorkerQuestionsAsCrewSentThem(t *testing.T) {
	task := Task{docWith(t, "## Open questions\n"+
		"- [ ] Should the export include archived seasons?\n"+
		"- [ ] @bob commented on PR #12, comment 5 — [link](u5)\n"+
		"- [ ] CI is still red on ccc3333 after 2 CI rounds (MAX_CI_FIXES=2): test. Look at it yourself, or tell the worker to try again.\n"+
		"- [x] An answered question\n\n## Log\n")}
	if got, want := workerQuestions(task.lines()).text, "- [ ] Should the export include archived seasons?"; got != want {
		t.Errorf("workerQuestions = %q, want %q", got, want)
	}
}

// crew migrate reads from questions_routed which questions a goal lead was
// sent before crew kept routed records, so it must sum them as crew wrote it:
// otherwise it would record them as unsent, and they'd be sent again. The
// want is POSIX cksum of the three items' first lines with their comments left
// out, as crew always summed them.
func TestMigrateSumsQuestionsAsQuestionsRoutedHolds(t *testing.T) {
	const want = "79294697"
	file := func(routed string) Task {
		return Task{docWith(t, "---\nstatus: working\nquestions_routed: "+routed+"\n---\n# A\n\n## Open questions\n"+
			"<!-- Questions waiting on the user, one unchecked item each (\"- [ ] …\").\n     - [ ] not an item -->\n"+
			"- [ ] Which API? <!-- the old one (question aaaaaaaa)\n  - [ ] still in the comment -->\n"+
			"- [ ] Which port? (question bbbbbbbb)\n  Its second line.\n  - [ ] an indented line\n"+
			"- [ ] Asked before crew kept records? <!-- a note --> And after.\n"+
			"- [ ] @bob commented on PR #12, comment 5 — [link](u5) (question cccccccc)\n"+
			"- [ ] CI is still red on ccc3333 after 2 CI rounds (MAX_CI_FIXES=2): test. Look at it yourself, or tell the worker to try again. (question dddddddd)\n"+
			"- [x] An answered question (question eeeeeeee)\n\n## Log\n")}
	}
	if got := workerQuestions(file(want).lines()).sum(); got != want {
		t.Errorf("workerQuestions sum to %q; want %q, as questions_routed holds them", got, want)
	}
}

// A task file from before crew kept every question in records: items written
// before crew ask (lines alone) and after it (records and lines), some of each
// settled, and a goal lead's notes for the user from before crew hand-on and
// after it.
func goalTaskBeforeQuestionRecords(routed string) string {
	return "---\ngoal: 001-g\nstatus: working\nquestions_routed: " + routed + "\n---\n# A\n\n" +
		"## Open questions\n<!-- What the worker asks. -->\n" +
		"- [x] Answered before crew ask?\n" +
		"- [ ] Which header style?\n" +
		"- [ ] " + nudgeQuestionStart + " at abc1234: stuck or done?\n" +
		"- [ ] @bob commented on PR #12 (https://example.com/12)\n  > Can it page?\n" +
		"- [ ] CI is still red on ccc3333 after 2 CI rounds the branch caused: read the logs.\n" +
		"- [ ] Will the export page? (question aaaaaaaa)\n" +
		"- [x] Ticked by hand? (question bbbbbbbb)\n" +
		"- [x] Answered through crew? (question cccccccc)\n" +
		"- [x] @carol commented on PR #12 (https://example.com/13) (question eeeeeeee)\n\n" +
		"## Log\n" +
		"- 2026-11-10 08:00 — 1 collaborator comment(s) " + recordedForTheUser + "\n" +
		"- 2026-11-10 09:00 — 1 collaborator comment(s) " + recordedForTheUser + "\n" +
		"- 2026-11-10 10:00 — CI still red on ccc3333 after 2 CI rounds the branch caused; " + recordedForTheUser + "\n" +
		"- 2026-11-10 11:00 — For the user: it's theirs.\n" +
		"- 2026-11-10 12:00 — status → needs-input\n" +
		"- 2026-11-10 13:00 — status → working\n" +
		"- 2026-11-10 14:00 — For the user: paging is theirs.\n"
}

// The records the task above had once crew ask kept them: the questions asked
// through it, one answered, one whose item was removed by hand, one crew goal
// followup recorded as sent, a collaborator's comment crew feedback recorded
// before it ticked items, and the hand-on crew hand-on recorded.
func questionRecordsBeforeMigrating() []Record {
	at := time.Date(2026, 11, 10, 8, 0, 0, 0, time.Local)
	question := func(id, text string) Record {
		return Record{ID: id, At: at, By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: text}}
	}
	return []Record{
		question("aaaaaaaa", "Will the export page?"),
		{ID: "aaaaaaab", At: at, By: "crew goal followup", Payload: &Routed{Question: "aaaaaaaa"}},
		question("bbbbbbbb", "Ticked by hand?"),
		question("cccccccc", "Answered through crew?"),
		{ID: "cccccccd", At: at, By: "crew answer", Payload: &Answered{Question: "cccccccc", Text: "Yes."}},
		question("dddddddd", "Its item removed by hand?"),
		{ID: "eeeeeeee", At: at, By: "crew feedback", Payload: &Question{Kind: QuestionCollaborator, Asker: "@carol", For: "user", Text: "@carol commented on PR #12 (https://example.com/13)"}},
		{ID: "cccccccf", At: time.Date(2026, 11, 10, 14, 0, 0, 0, time.Local), By: "crew hand-on", Payload: &HandedOn{Question: "cccccccc", Why: "paging is theirs."}},
	}
}

// migratedTask is a task file and its records, migrated, as crew migrate
// leaves them, with the number of questions it opened.
func migratedTask(t *testing.T, content string, records []Record, now time.Time) (Task, int) {
	t.Helper()
	task := learnTask(t, content)
	os.Remove(task.RecordsPath())
	if len(records) > 0 {
		if err := task.AddRecords(records...); err != nil {
			t.Fatal(err)
		}
	}
	project := filepath.Dir(filepath.Dir(task.Path))
	os.Remove(ledgerFormatPath(project))
	n, err := migrateQuestions(task, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrateStatusHistory(task); err != nil {
		t.Fatal(err)
	}
	writeLedgerFormat(project)
	return task, n
}

// questionsInBrief are a task's questions as the records give them: each one's
// kind, who asked it and who it waits on, when, whether it's open or what
// settled it, how often it was sent to the goal lead, and its first line.
func questionsInBrief(t *testing.T, task Task) []string {
	t.Helper()
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, q := range questions {
		state := "open"
		if !q.Open() {
			state = "settled: " + q.Settled()[0].Answered().Text
		}
		routed := 0
		for _, r := range q.FollowUps {
			if r.Routed() != nil {
				routed++
			}
		}
		first, _, _ := strings.Cut(q.Question().Text, "\n")
		out = append(out, fmt.Sprintf("%s by %s for %s, %s, %s, routed %d: %s",
			q.Question().Kind, q.Question().Asker, q.WaitsOn(), q.At.Format("01-02 15:04"), state, routed, first))
	}
	return out
}

// answers are what crew decides from a task's questions: how many are open,
// which holds its status and its merge check; how many are nudge questions,
// which hold back another nudge and which crew settle settles; whether red CI
// on ccc3333 was put to the user; whether the goal lead has questions to be
// sent; and how long questions waited on the user.
func answers(t *testing.T, task Task) string {
	t.Helper()
	open, err := task.OpenQuestions()
	if err != nil {
		t.Fatal(err)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	reported := ciReported(records, "ccc3333")
	stats, err := statsOf(task, history{})
	if err != nil {
		t.Fatal(err)
	}
	unrouted, err := unroutedQuestions(task)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("open %d, nudge %d, red CI reported %v, unrouted %v, waited %v",
		len(open), len(ofKind(open, QuestionNudge)), reported, len(unrouted) > 0, stats.questionWait)
}

// The answers crew gave for goalTaskBeforeQuestionRecords before it decided
// from question records, when it read the Open questions lines and the Log, as
// main at 846a315 gives them: with every question sent to the goal lead, and
// with none.
const (
	answersBeforeRecords       = "open 5, nudge 1, red CI reported true, unrouted false, waited 5h0m0s"
	answersBeforeRecordsUnsent = "open 5, nudge 1, red CI reported true, unrouted true, waited 5h0m0s"
)

func TestMigrateQuestions(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	before := goalTaskBeforeQuestionRecords("")
	sent := workerQuestions(splitLines(before)).sum()
	before = goalTaskBeforeQuestionRecords(sent)

	task, n := migratedTask(t, before, questionRecordsBeforeMigrating(), now)
	if n != 5 {
		t.Errorf("migrateQuestions opened %d questions; want 5, one for each item with none", n)
	}
	want := []string{
		"worker by worker for goal-lead, 11-10 08:00, open, routed 1: Will the export page?",
		"worker by worker for goal-lead, 11-10 08:00, settled: " + itemTicked + ", routed 0: Ticked by hand?",
		"worker by worker for user, 11-10 08:00, settled: Yes., routed 0: Answered through crew?",
		"worker by worker for goal-lead, 11-10 08:00, settled: " + itemRemoved + ", routed 0: Its item removed by hand?",
		"collaborator by @carol for user, 11-10 08:00, settled: " + itemTicked + ", routed 0: @carol commented on PR #12 (https://example.com/13)",
		"worker by worker for user, 11-30 12:00, settled: " + itemTicked + ", routed 0: Answered before crew ask?",
		"worker by worker for goal-lead, 11-30 12:00, open, routed 1: Which header style?",
		"nudge by crew for lead, 11-30 12:00, open, routed 1: " + nudgeQuestionStart + " at abc1234: stuck or done?",
		"collaborator by @bob for user, 11-10 09:00, open, routed 0: @bob commented on PR #12 (https://example.com/12)",
		"red-ci by crew for user, 11-10 10:00, open, routed 0: CI is still red on ccc3333 after 2 CI rounds the branch caused: read the logs.",
	}
	if got := questionsInBrief(t, task); !slices.Equal(got, want) {
		t.Errorf("questions once migrated:\n%s\nwant each item's, once, open as its item is, and the goal lead's note for the user on the first it could have handed on:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := answers(t, task); got != answersBeforeRecords {
		t.Errorf("the records answer %q once migrated; want what the lines answered before, %q", got, answersBeforeRecords)
	}

	// Only the items' markers and questions_routed change in the file.
	after := contents(t, task.Doc)
	unmarked := regexp.MustCompile(` \(question [0-9a-f]+\)|questions_routed: .*`)
	if unmarked.ReplaceAllString(after, "") != unmarked.ReplaceAllString(before, "") {
		t.Errorf("migrateQuestions changed the task file to\n%s\nfrom\n%s", after, before)
	}
	records, _ := task.Records()
	for _, l := range splitLines(after) {
		if id := itemQuestion(l); strings.HasPrefix(l, "- [") && !slices.ContainsFunc(items(records, kindQuestion), func(q Item) bool { return q.ID == id }) {
			t.Errorf("item %q names no question in the records", l)
		}
	}

	// Run again, as after a migration cut short before its records were
	// written, it opens the questions the markers name, as they were.
	again, n := migratedTask(t, after, questionRecordsBeforeMigrating(), now)
	if n != 5 {
		t.Errorf("migrateQuestions after a run cut short opened %d questions; want the 5 again", n)
	}
	if got := questionsInBrief(t, again); !slices.Equal(got, want) {
		t.Errorf("questions after a run cut short:\n%s\nwant them as the whole run left them:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if contents(t, again.Doc) != after {
		t.Errorf("migrateQuestions after a run cut short changed the task file to\n%s\nfrom\n%s", contents(t, again.Doc), after)
	}
	// And once it's run to the end, it does nothing more.
	os.Remove(ledgerFormatPath(filepath.Dir(filepath.Dir(again.Path))))
	if n, err := migrateQuestions(again, now); err != nil || n != 0 {
		t.Errorf("migrateQuestions run again = %d, %v; want nothing", n, err)
	}
	if got, _ := again.readRecords(); len(got) != len(records) {
		t.Errorf("records after running again = %d; want %d", len(got), len(records))
	}
}

// questions_routed is a checksum of the items the goal lead was last sent, so
// a goal lead that wasn't sent the items is still sent them once they're
// marked, and none is recorded as sent.
func TestMigrateQuestionsLeavesUnsentQuestionsUnsent(t *testing.T) {
	before := goalTaskBeforeQuestionRecords("123")
	task, _ := migratedTask(t, before, nil, time.Now())
	if got := task.Get("questions_routed"); got != "123" {
		t.Errorf("questions_routed once migrated = %q; want it as it was, 123", got)
	}
	records, _ := task.Records()
	if slices.ContainsFunc(records, func(r Record) bool { return r.Routed() != nil }) {
		t.Errorf("migrateQuestions recorded questions as sent to a goal lead that wasn't sent them")
	}
	if got := answers(t, task); got != answersBeforeRecordsUnsent {
		t.Errorf("the records answer %q once migrated; want what the lines answered before, %q, with questions to send", got, answersBeforeRecordsUnsent)
	}
}

// A goal lead's note for the user that crew hand-on didn't record hands on a
// question the goal lead was asked before the note: never a nudge, which waits
// on the lead, nor one asked after it. A note crew hand-on recorded is the one
// written with its record, not an earlier one in the same words.
func TestMigrateQuestionsHandsOnWhatTheGoalLeadWasAsked(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	day := func(d int) time.Time { return time.Date(2026, 11, d, 9, 0, 0, 0, time.Local) }
	before := "---\ngoal: 001-g\nstatus: working\nquestions_routed:\n---\n# A\n\n## Open questions\n" +
		"- [ ] " + nudgeQuestionStart + " at abc1234: stuck or done? (question 11111111)\n" +
		"- [x] Answered by the user? (question 22222222)\n" +
		"- [ ] Asked after the note? (question 33333333)\n\n" +
		"## Log\n" +
		"- 2026-11-05 09:00 — For the user: it's theirs.\n" +
		"- 2026-11-15 09:00 — For the user: it's theirs.\n"
	asked := func(id string, at time.Time, kind QuestionKind, asker, for_ string) Record {
		return Record{ID: id, At: at, By: "test", Payload: &Question{Kind: kind, Asker: asker, For: for_, Text: "Q?"}}
	}
	records := []Record{
		asked("11111111", day(1), QuestionNudge, "crew", "lead"),
		asked("22222222", day(2), QuestionWorker, "worker", "goal-lead"),
		asked("33333333", day(10), QuestionWorker, "worker", "goal-lead"),
		{ID: "44444444", At: day(15).Add(30 * time.Second), By: "crew hand-on", Payload: &HandedOn{Question: "33333333", Why: "it's theirs."}},
	}
	task, _ := migratedTask(t, before, records, now)
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, q := range questions {
		for _, h := range handOns(q) {
			got = append(got, q.ID+" handed on "+h.At.Format("01-02"))
		}
	}
	if want := []string{"22222222 handed on 11-05", "33333333 handed on 11-15"}; !slices.Equal(got, want) {
		t.Errorf("hand-ons once migrated = %q; want the note of 11-05 on the question asked before it, and only crew hand-on's on the later one, %q", got, want)
	}
}

// A note hands on the question that still waited on the goal lead at the
// note's time, though it's been answered since, and though its item has been
// removed: it opens no question of its own.
func TestMigrateQuestionsHandsOnWhatWaitedAtTheNote(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	day := func(d int) time.Time { return time.Date(2026, 11, d, 9, 0, 0, 0, time.Local) }
	records := []Record{
		{ID: "11111111", At: day(1), By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which header?"}},
		{ID: "22222222", At: day(3), By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which port?"}},
		{ID: "33333333", At: day(6), By: "crew answer", Payload: &Answered{Question: "11111111", Text: "Theirs."}},
	}
	log := "## Log\n- 2026-11-05 09:00 — For the user: the header is theirs.\n"
	for name, items := range map[string]string{
		"answered since": "- [x] Which header? (question 11111111)\n- [ ] Which port? (question 22222222)\n\n",
		"removed since":  "- [ ] Which port? (question 22222222)\n\n",
	} {
		before := "---\ngoal: 001-g\nstatus: working\nquestions_routed:\n---\n# A\n\n## Open questions\n" + items + log
		task, n := migratedTask(t, before, records, now)
		questions, err := task.Questions()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, q := range questions {
			got = append(got, q.ID+" waits on "+q.WaitsOn())
		}
		if want := []string{"11111111 waits on user", "22222222 waits on goal-lead"}; n != 0 || !slices.Equal(got, want) {
			t.Errorf("%s: migrateQuestions opened %d, leaving %q; want the note on the question answered after it, and none opened, %q", name, n, got, want)
		}
	}
}

// The migration settles a ticked or removed item's question at its own time,
// which says nothing of when the item was ticked or removed. So the question
// still waited at a note from the migration's own minute, or from a later
// clock time on a machine further east.
func TestMigrateQuestionsSettlesAfterEveryNote(t *testing.T) {
	note := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	day := func(d int) time.Time { return time.Date(2026, 11, d, 9, 0, 0, 0, time.Local) }
	records := []Record{
		{ID: "11111111", At: day(1), By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which header?"}},
		{ID: "22222222", At: day(3), By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which port?"}},
	}
	log := "## Log\n- 2026-11-30 12:00 — For the user: the header is theirs.\n"
	items := map[string]string{
		"ticked":  "- [x] Which header? (question 11111111)\n- [ ] Which port? (question 22222222)\n\n",
		"removed": "- [ ] Which port? (question 22222222)\n\n",
	}
	nows := map[string]time.Time{
		"in the note's minute":                    note.Add(30 * time.Second),
		"an hour behind the clock that logged it": note.Add(-time.Hour),
	}
	for settled, items := range items {
		for when, now := range nows {
			before := "---\ngoal: 001-g\nstatus: working\nquestions_routed:\n---\n# A\n\n## Open questions\n" + items + log
			task, _ := migratedTask(t, before, records, now)
			questions, err := task.Questions()
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, q := range questions {
				got = append(got, q.ID+" waits on "+q.WaitsOn())
			}
			if want := []string{"11111111 waits on user", "22222222 waits on goal-lead"}; !slices.Equal(got, want) {
				t.Errorf("%s, migrated %s: got %q; want the note on the question the migration settled, %q", settled, when, got, want)
			}
		}
	}
}

// crew hand-on only hands on a question that waits on the goal lead, so one it
// handed on after a note wasn't the note's: the note goes to another.
func TestMigrateQuestionsPassesOverWhatWasHandedOnLater(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	day := func(d int) time.Time { return time.Date(2026, 11, d, 9, 0, 0, 0, time.Local) }
	before := "---\ngoal: 001-g\nstatus: working\nquestions_routed:\n---\n# A\n\n## Open questions\n" +
		"- [ ] Which header? (question 11111111)\n" +
		"- [ ] Which port? (question 22222222)\n\n" +
		"## Log\n" +
		"- 2026-11-13 09:00 — For the user: the port is theirs.\n" +
		"- 2026-11-14 09:00 — For the user: the header is theirs.\n"
	records := []Record{
		{ID: "11111111", At: day(11), By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which header?"}},
		{ID: "22222222", At: day(12), By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which port?"}},
		{ID: "33333333", At: day(14), By: "crew hand-on", Payload: &HandedOn{Question: "11111111", Why: "the header is theirs."}},
	}
	task, _ := migratedTask(t, before, records, now)
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, q := range questions {
		got = append(got, fmt.Sprintf("%s handed on %d time(s)", q.ID, len(handOns(q))))
	}
	if want := []string{"11111111 handed on 1 time(s)", "22222222 handed on 1 time(s)"}; !slices.Equal(got, want) {
		t.Errorf("got %q; want the earlier note on the question not yet handed on, %q", got, want)
	}
}

// A Log line has the clock time where it was written, and no time zone. It's
// matched with the records crew wrote with it at their own clock time, so a
// machine that has changed time zone since adds nothing they stand for.
func TestMigrateQuestionsMatchesTheLogAtTheRecordsClockTime(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	_, here := now.Zone()
	elsewhere := time.FixedZone("elsewhere", here-3*60*60)
	at := func(d, sec int) time.Time { return time.Date(2026, 11, d, 9, 0, sec, 0, elsewhere) }
	before := "---\ngoal: 001-g\nstatus: working\nquestions_routed:\n---\n# A\n\n## Open questions\n" +
		"- [ ] @bob commented on PR #12 (question aaaaaaaa)\n" +
		"- [ ] Which port? (question bbbbbbbb)\n" +
		"- [ ] Which header? (question cccccccc)\n\n" +
		"## Log\n" +
		"- 2026-11-10 09:00 — 1 collaborator comment(s) " + recordedForTheUser + "\n" +
		"- 2026-11-12 09:00 — For the user: the header is theirs.\n" +
		"- 2026-11-14 09:00 — For the user: the port is theirs.\n"
	records := []Record{
		{ID: "aaaaaaaa", At: at(10, 20), By: "crew feedback", Payload: &Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #12"}},
		{ID: "cccccccc", At: at(12, 0), By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which header?"}},
		{ID: "bbbbbbbb", At: at(13, 0), By: "crew ask", Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which port?"}},
		{ID: "dddddddd", At: at(14, 30), By: "crew hand-on", Payload: &HandedOn{Question: "bbbbbbbb", Why: "the port is theirs."}},
	}
	task, n := migratedTask(t, before, records, now)
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, q := range questions {
		got = append(got, fmt.Sprintf("%s handed on %d time(s)", q.ID, len(handOns(q))))
	}
	if want := []string{"aaaaaaaa handed on 0 time(s)", "cccccccc handed on 1 time(s)", "bbbbbbbb handed on 1 time(s)"}; n != 0 || !slices.Equal(got, want) {
		t.Errorf("migrateQuestions opened %d, leaving %q; want only the records' questions, and the header's note on the header, %q", n, got, want)
	}
}

// A question crew put to the user whose item was removed before crew kept
// records still waited on the user: the Log line crew wrote with it gives it a
// question, settled as removed. One the records stand for gets no other.
func TestMigrateQuestionsTheLogPutToTheUser(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	before := "---\ngoal: 001-g\nstatus: working\nquestions_routed:\n---\n# A\n\n## Open questions\n" +
		"- [ ] @bob commented on PR #12 (question aaaaaaaa)\n\n## Log\n" +
		"- 2026-11-10 11:00 — 1 collaborator comment(s) " + recordedForTheUser + "\n" +
		"- 2026-11-10 11:00 — status → needs-input\n" +
		"- 2026-11-10 14:00 — status → working\n" +
		"- 2026-11-12 09:00 — CI still red on ccc3333 after 2 CI rounds the branch caused; " + recordedForTheUser + "\n" +
		"- 2026-11-20 09:01 — 1 collaborator comment(s) " + recordedForTheUser + "\n"
	recorded := Record{ID: "aaaaaaaa", At: time.Date(2026, 11, 20, 9, 0, 59, 0, time.Local), By: "crew feedback",
		Payload: &Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #12"}}
	task, n := migratedTask(t, before, []Record{recorded}, now)
	want := []string{
		"collaborator by @bob for user, 11-20 09:00, open, routed 0: @bob commented on PR #12",
		"collaborator by " + unknownCollaborator + " for user, 11-10 11:00, settled: " + itemRemoved + ", routed 0: 1 collaborator comment(s) " + recordedForTheUser,
		"red-ci by crew for user, 11-12 09:00, settled: " + itemRemoved + ", routed 0: CI still red on ccc3333 after 2 CI rounds the branch caused; " + recordedForTheUser,
	}
	if got := questionsInBrief(t, task); n != 0 || !slices.Equal(got, want) {
		t.Errorf("migrateQuestions opened %d for items, leaving\n%s\nwant none for items, and one settled for each line the records don't stand for:\n%s",
			n, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// An item whose words open a comment ends with its marker inside the comment,
// where crew ask and the migration put it, and an item may start after a
// comment. The migration still reads their markers, so it opens no second
// question, records each as sent to the goal lead, and a second run finds the
// markers it wrote, whether the first stopped before writing the records or
// finished.
func TestMigrateQuestionsReadsAMarkerInAComment(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	file := func(routed string) string {
		return "---\ngoal: 001-g\nstatus: working\nquestions_routed: " + routed + "\n---\n# A\n\n## Open questions\n" +
			"- [ ] Which API? <!-- the old one (question aaaaaaaa)\n  -->\n" +
			"- [ ] Which port? <!-- the new one\n  -->\n" +
			"<!-- typed later -->- [ ] Which host?\n\n## Log\n"
	}
	before := file(workerQuestions(splitLines(file(""))).sum())
	asked := []Record{{ID: "aaaaaaaa", At: now, By: "crew ask",
		Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which API? <!-- the old one\n-->"}}}
	task, n := migratedTask(t, before, asked, now)
	got := questionsInBrief(t, task)
	if n != 2 || len(got) != 3 || strings.Contains(strings.Join(got, "\n"), "settled") ||
		strings.Count(strings.Join(got, "\n"), "routed 1") != 3 {
		t.Errorf("migrateQuestions opened %d question(s), leaving\n%s\nwant one for each item with no marker, and all open and sent", n, strings.Join(got, "\n"))
	}
	after := contents(t, task.Doc)

	stopped, n := migratedTask(t, after, asked, now)
	if again := questionsInBrief(t, stopped); n != 2 || !slices.Equal(again, got) || contents(t, stopped.Doc) != after {
		t.Errorf("migrateQuestions after a run stopped before the records = %d, leaving\n%s\n%s\nwant the same questions opened again, and the file as the first run left it",
			n, strings.Join(again, "\n"), contents(t, stopped.Doc))
	}
	os.Remove(ledgerFormatPath(filepath.Dir(filepath.Dir(task.Path))))
	if n, err := migrateQuestions(task, now); err != nil || n != 0 || contents(t, task.Doc) != after {
		t.Errorf("migrateQuestions run again = %d, %v, leaving\n%s\nwant nothing opened or changed", n, err, contents(t, task.Doc))
	}
}

// A question's record has the item's words whole: every paragraph indented
// under it, with the indent they share taken off and the rest kept. A blank
// line is blank whatever space it holds: a carriage return, say.
func TestMigrateQuestionsKeepsAnItemsWholeText(t *testing.T) {
	task, _ := migratedTask(t, "---\nstatus: working\n---\n# A\n\n## Open questions\n"+
		"- [ ] Which API?\n    First option:\r\n\r\n      go run ./cmd\n\u00a0\n    Second option.\n\n- [ ] Which port?\n\n## Log\n",
		nil, time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local))
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, q := range questions {
		got = append(got, q.Question().Text)
	}
	want := []string{"Which API?\nFirst option:\n\n  go run ./cmd\n\nSecond option.", "Which port?"}
	if !slices.Equal(got, want) {
		t.Errorf("questions once migrated = %q; want %q", got, want)
	}
}

// A draft's question is the lead's, parking it: the goal lead's in a goal.
// A goal lead's note for the user on a task with no question is a question of
// its own, put to the goal lead whatever its words start with, then handed on
// and settled, so it isn't left open.
func TestMigrateQuestionsOfADraftAndANote(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	// answers is what main at 846a315 answered for each file before it decided
	// from question records.
	cases := []struct{ name, file, want, answers string }{
		{"a draft", "---\nstatus: draft\n---\n# A\n\n## Open questions\n- [ ] Should exports page?\n\n## Log\n",
			"parked by lead for user, 11-30 12:00, open, routed 0: Should exports page?",
			"open 1, nudge 0, red CI reported false, unrouted false, waited 0s"},
		{"a goal's draft", "---\ngoal: 001-g\nstatus: draft\n---\n# A\n\n## Open questions\n- [ ] Should exports page?\n\n## Log\n",
			"parked by goal-lead for user, 11-30 12:00, open, routed 0: Should exports page?",
			"open 1, nudge 0, red CI reported false, unrouted false, waited 0s"},
		{"a note for the user", "---\ngoal: 001-g\nstatus: merged\nquestions_routed:\n---\n# B\n\n## Log\n" +
			"- 2026-11-10 09:00 — For the user: @isaac sets the release date.\n- 2026-11-10 09:00 — status → needs-input\n" +
			"- 2026-11-10 11:00 — status → working\n",
			"worker by worker for user, 11-10 09:00, settled: " + putInTheLogOnly + ", routed 0: @isaac sets the release date.",
			"open 0, nudge 0, red CI reported false, unrouted false, waited 2h0m0s"},
	}
	for _, c := range cases {
		task, _ := migratedTask(t, c.file, nil, now)
		if got := questionsInBrief(t, task); !slices.Equal(got, []string{c.want}) {
			t.Errorf("%s: questions once migrated = %q; want %q", c.name, got, c.want)
		}
		if got := answers(t, task); got != c.answers {
			t.Errorf("%s: the records answer %q once migrated; want what the lines answered before, %q", c.name, got, c.answers)
		}
	}
}

// Each note for the user with no question to hand on gets a question of its
// own: a later note doesn't hand on an earlier note's.
func TestMigrateQuestionsGivesEachNoteItsOwnQuestion(t *testing.T) {
	file := "---\ngoal: 001-g\nstatus: merged\nquestions_routed:\n---\n# B\n\n## Log\n" +
		"- 2026-11-10 09:00 — For the user: the release date is theirs.\n" +
		"- 2026-11-12 09:00 — For the user: the price is theirs too.\n"
	task, _ := migratedTask(t, file, nil, time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local))
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, q := range questions {
		got = append(got, fmt.Sprintf("%s, handed on %d", q.Question().Text, len(handOns(q))))
	}
	want := []string{"the release date is theirs., handed on 1", "the price is theirs too., handed on 1"}
	if !slices.Equal(got, want) {
		t.Errorf("questions once migrated = %q; want one for each note, each handed on once: %q", got, want)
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
	// Opened for one of the draft's items, it names the item in full.
	draft := Task{Doc{Path: filepath.Join(filepath.Dir(task.Path), "002-b.md")}}
	item := add(t, draft, Record{Payload: &ToLearn{"Does the API page by cursor, and how many rows to a page?"}})
	add(t, draft, Record{Payload: &SpikeOpened{Item: item.ID, Spike: task.ID()}})
	want := "001-a reported: yes, by cursor; it informs 002-b on item " + item.ID + `, "Does the API page by cursor, and how many rows to a page?" (task file: ` + task.Path + ")"
	if line, err := reportLine(task); err != nil || line != want {
		t.Errorf("reportLine of a spike opened for an item = %q, %v; want %q", line, err, want)
	}
}

// decisionsBefore is a task file from before decisions and user checks were
// records, with each kind of Decisions line workers and leads typed.
const decisionsBefore = `---
created: 2026-11-01T09:00:00Z
---
## Acceptance criteria
- one
- User check: two
- three

## Decisions
<!-- The old comment: dated, ending with whose call. -->
- 2026-11-02 — Keep the cache (user)
- 2026-11-03 — Use Redis (lead)
- 2026-11-04: Split the reader out (worker)
- 2026-11-05 — No mark of whose call this was
- Undated, and the user's (user)
- 2026-11-06 — Cache per team,
  over three lines,

  with a gap (lead)
- 2026-11-07 — Ship it behind no flag (user).
- 2026-11-08 — Take option B (user chose this option)
- 2026-11-09 — Rename it to filters,
  as the user said (user)
- 2026-11-10 — Criterion 3 is a user check: needs a real terminal (user)
Some prose that isn't a decision.

## Log
`

// migratedDecisions is each decision and user check record among records, in
// a line: its kind, when it was made, by, whose call it was or which criterion
// it covers, and its text or why.
func migratedDecisions(records []Record) []string {
	var out []string
	for _, r := range records {
		at := r.At.Local().Format("2006-01-02 15:04")
		if d := r.Decided(); d != nil {
			out = append(out, fmt.Sprintf("decided %s %s (%s) %q", at, r.By, d.Call, d.Text))
		}
		if u := r.UserCheck(); u != nil {
			out = append(out, fmt.Sprintf("user_check %s %s [%s] %q", at, r.By, u.Criterion, u.Why))
		}
	}
	return out
}

// Each decision becomes a decided record on its day, with its whole text and
// whose call it was: the user's when any mark names them, variants included.
// Each "User check:" criterion, and each a decision of the user's names,
// becomes a user_check record. One recorded with crew decide stays as it was.
func TestMigrateDecisions(t *testing.T) {
	task := learnTask(t, decisionsBefore)
	if err := task.AddRecords(Record{ID: "0a0b0c0d", At: time.Date(2026, 11, 30, 10, 0, 0, 0, time.Local), By: "crew decide",
		Payload: &Decided{"Recorded already", "lead"}}); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(ledgerFormatPath(task.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644)
	decisions, checks, err := migrateDecisions(task)
	if err != nil || decisions != 10 || checks != 2 {
		t.Fatalf("migrateDecisions = %d, %d, %v; want 10 decisions and 2 user checks", decisions, checks, err)
	}
	records, err := task.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC).Local().Format("2006-01-02 15:04")
	want := []string{
		`decided 2026-11-30 10:00 crew decide (lead) "Recorded already"`,
		`decided 2026-11-02 00:00 crew migrate (user) "Keep the cache"`,
		`decided 2026-11-03 00:00 crew migrate (lead) "Use Redis"`,
		`decided 2026-11-04 00:00 crew migrate (worker) "Split the reader out"`,
		`decided 2026-11-05 00:00 crew migrate () "No mark of whose call this was"`,
		`decided ` + created + ` crew migrate (user) "Undated, and the user's"`,
		`decided 2026-11-06 00:00 crew migrate (lead) "Cache per team,\nover three lines,\n\nwith a gap"`,
		`decided 2026-11-07 00:00 crew migrate (user) "Ship it behind no flag (user)."`,
		`decided 2026-11-08 00:00 crew migrate (user) "Take option B (user chose this option)"`,
		`decided 2026-11-09 00:00 crew migrate (user) "Rename it to filters,\nas the user said"`,
		`decided 2026-11-10 00:00 crew migrate (user) "Criterion 3 is a user check: needs a real terminal"`,
		`user_check 2026-11-10 00:00 crew migrate [three] "Criterion 3 is a user check: needs a real terminal"`,
		`user_check ` + created + ` crew migrate [User check: two] "The brief started it \"User check:\"."`,
	}
	if got := migratedDecisions(records); !slices.Equal(got, want) {
		t.Errorf("records =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	b, _ := os.ReadFile(task.Path)
	wantFile := strings.Replace(decisionsBefore, decisionsBefore[strings.Index(decisionsBefore, "<!-- The old"):strings.Index(decisionsBefore, "Some prose")],
		"", 1)
	if string(b) != wantFile {
		t.Errorf("task file =\n%s\nwant\n%s", b, wantFile)
	}

	writeLedgerFormat(filepath.Dir(filepath.Dir(task.Path)))
	if checks, err := task.UserChecks(); err != nil || !maps.Equal(checks, map[int]bool{2: true, 3: true}) {
		t.Errorf("UserChecks after migrating = %v, %v; want 2 and 3, as before", checks, err)
	}
}

// A crew migrate stopped after writing a task's records, and before taking the
// decisions out of its file, leaves both. Run again, it only takes them out.
func TestMigrateDecisionsAfterARunCutShort(t *testing.T) {
	task := learnTask(t, decisionsBefore)
	os.WriteFile(ledgerFormatPath(task.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644)
	if _, _, err := migrateDecisions(task); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(task.RecordsPath())
	migratedFile, _ := os.ReadFile(task.Path)
	if err := os.WriteFile(task.Path, []byte(decisionsBefore), 0o644); err != nil {
		t.Fatal(err)
	}
	if d, u, err := migrateDecisions(task); err != nil || d+u != 0 {
		t.Fatalf("migrateDecisions run again = %d, %d, %v; want nothing moved", d, u, err)
	}
	if after, _ := os.ReadFile(task.RecordsPath()); string(after) != string(before) {
		t.Errorf("records run again =\n%s\nwant them as the first run left them\n%s", after, before)
	}
	if b, _ := os.ReadFile(task.Path); string(b) != string(migratedFile) {
		t.Errorf("task file run again =\n%s\nwant it as the first run left it\n%s", b, migratedFile)
	}
}

// A task with no created migrates while nothing needs it to date by, and
// refuses, writing nothing, once something does.
func TestMigrateDecisionsDatesByCreatedOnlyWhenItMust(t *testing.T) {
	dated := learnTask(t, "## Decisions\n- 2026-11-02 — Keep the cache (user)\n")
	os.WriteFile(ledgerFormatPath(dated.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644)
	if d, _, err := migrateDecisions(dated); err != nil || d != 1 {
		t.Errorf("migrateDecisions of a dated decision, with no created = %d, %v; want it moved", d, err)
	}
	undated := learnTask(t, "## Decisions\n- Keep the cache (user)\n")
	os.WriteFile(ledgerFormatPath(undated.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644)
	_, _, err := migrateDecisions(undated)
	if want := `its created isn't a time, to date a decision or user check that has no date by: parsing time "" as "2006-01-02T15:04:05Z07:00": cannot parse "" as "2006"`; err == nil || err.Error() != want {
		t.Errorf("migrateDecisions of an undated decision, with no created = %v; want %q", err, want)
	}
	if _, err := os.Stat(undated.RecordsPath()); err == nil {
		t.Error("it wrote records")
	}
}

// A user check names its criterion by its first line, so crew migrate refuses,
// writing nothing, to make one for a criterion another shares it with, whether
// the brief started it "User check:" or a decision of the user's named it.
func TestMigrateDecisionsRefusesAUserCheckItCantTellApart(t *testing.T) {
	for _, c := range []struct{ name, file, want string }{
		{"two User check: criteria",
			"created: 2026-11-01T09:00:00Z\n\n## Acceptance criteria\n- User check: smoke test\n  on Linux\n- User check: smoke test\n  on a Mac\n\n## Decisions\n",
			`another criterion has the same first line as criterion 1, "User check: smoke test": reword one, so a user check can tell them apart, and run crew migrate again`},
		{"a decision naming one of two",
			"## Acceptance criteria\n- one\n- runs\n  on Linux\n- runs\n  on a Mac\n\n## Decisions\n- 2026-11-02 — Criterion 3 is a user check: needs a Mac (user)\n",
			`another criterion has the same first line as criterion 3, "runs": reword one, so a user check can tell them apart, and run crew migrate again`},
	} {
		task := learnTask(t, c.file)
		os.WriteFile(ledgerFormatPath(task.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644)
		if _, _, err := migrateDecisions(task); err == nil || err.Error() != c.want {
			t.Errorf("%s: migrateDecisions = %v; want %q", c.name, err, c.want)
		}
		if _, err := os.Stat(task.RecordsPath()); err == nil {
			t.Errorf("%s: it wrote records", c.name)
		}
		if b, _ := os.ReadFile(task.Path); string(b) != c.file {
			t.Errorf("%s: it changed the task file:\n%s", c.name, b)
		}
	}
}

// crew migrate records each nudge and followup from its Log line, placed where
// the line falls among the changes of status and after the lines before it, and
// nudge's and settle's readers then give the answers the Log gave. It reads
// only the Log, records nothing for a task that has these records already, and
// leaves every task file as it was.
func TestMigrateNudges(t *testing.T) {
	at := func(hour int) time.Time { return time.Date(2026, 11, 1, hour, 0, 0, 0, time.Local) }
	recorded := learnTask(t, "## Log\n- 2026-11-01 09:00 — nudged: turn ended mid-task at aaa1111\n")
	if err := recorded.AddRecords(Record{ID: "aaaaaaaa", At: at(9), By: "crew nudge", Payload: &Nudged{Head: "aaa1111", Resumed: true}}); err != nil {
		t.Fatal(err)
	}
	// Since crew recorded each change of status, its record has the second.
	changedThen := learnTask(t, `## Log
- 2026-11-01 09:00 — status → addressing-feedback
- 2026-11-01 09:00 — followup (resume): worker a, as its turn ended mid-task
- 2026-11-01 09:00 — nudged: turn ended mid-task at aaa1111
`)
	nudgedThen := learnTask(t, `## Log
- 2026-11-01 09:00 — nudged: turn ended mid-task at aaa1111
- 2026-11-01 09:00 — status → pr-open
`)
	// Format 5 recorded a change from before then at its line's minute.
	resumedThenSameMinute := learnTask(t, `## Log
- 2026-11-01 09:00 — nudged: turn ended mid-task at aaa1111
- 2026-11-01 09:00 — status → pr-open
`)
	askedThenSameMinute := learnTask(t, `## Log
- 2026-11-01 09:00 — nudge: stalled again at aaa1111; for the lead
- 2026-11-01 09:00 — status → working
`)
	// A Log line has no time zone. These were written five hours behind
	// this machine, where the records keep their times.
	_, offset := at(9).Zone()
	behind := func(minute, second int) time.Time {
		return time.Date(2026, 11, 1, 9, minute, second, 0, time.FixedZone("behind", offset-5*60*60))
	}
	askedElsewhere := learnTask(t, `## Log
- 2026-11-01 09:00 — status → working
- 2026-11-01 09:01 — nudged: turn ended mid-task at aaa1111
- 2026-11-01 09:10 — nudge: stalled again at aaa1111; for the lead
- 2026-11-01 09:10 — status → needs-input
`)
	// The clock was set back an hour after the followup was logged.
	clockSetBack := learnTask(t, `## Log
- 2026-11-01 09:00 — status → working
- 2026-11-01 10:50 — followup (resume): worker a
- 2026-11-01 10:10 — nudge: stalled again at aaa1111; for the lead
- 2026-11-01 10:10 — status → needs-input
`)
	for task, changes := range map[Task][]Record{
		clockSetBack: {
			{ID: "cdcdcdcd", At: at(9), By: "crew dispatch", Payload: &StatusChanged{To: Working}},
			{ID: "efefefef", At: at(10).Add(10*time.Minute + 30*time.Second), By: "crew tick", Payload: &StatusChanged{To: NeedsInput}},
		},
		changedThen:           {{ID: "bbbbbbbb", At: at(9).Add(41 * time.Second), By: "crew followup", Payload: &StatusChanged{To: AddressingFeedback}}},
		nudgedThen:            {{ID: "cccccccc", At: at(9).Add(41 * time.Second), By: "crew set", Payload: &StatusChanged{To: PROpen}}},
		resumedThenSameMinute: {{ID: "dddddddd", At: at(9), By: "crew migrate", Payload: &StatusChanged{To: PROpen}}},
		askedThenSameMinute:   {{ID: "eeeeeeee", At: at(9), By: "crew migrate", Payload: &StatusChanged{To: Working}}},
		askedElsewhere: {
			{ID: "ffffffff", At: behind(0, 12), By: "crew followup", Payload: &StatusChanged{To: Working}},
			{ID: "abababab", At: behind(10, 30), By: "crew tick", Payload: &StatusChanged{To: NeedsInput}},
		},
	} {
		if err := task.AddRecords(changes...); err != nil {
			t.Fatal(err)
		}
	}
	type answers struct {
		head          string
		stalledAgain  bool   // NudgedWithoutProgress
		workerMovedOn string // WorkerMovedOn
	}
	for _, c := range []struct {
		name     string
		task     Task
		recorded bool     // whether migrateNudges records anything
		records  []Record // At, By and Payload
		answers  []answers
	}{
		{"a worker nudged, asked about, followed up and nudged again", learnTask(t, `## Log
- 2026-11-01 09:00 — nudged: turn ended mid-task at aaa1111
- 2026-11-01 10:00 — nudge: stalled again at aaa1111; for the lead
- 2026-11-01 11:00 — followup (resume): worker a — note: carry on
- 2026-11-01 12:00 — nudged: turn ended mid-task at bbb2222
- 2026-11-01 13:00 — nudge: stalled again at bbb2222; for the lead
- 2026-11-01 13:00 — nudge question settled: new commit ccc3333
`), true, []Record{
			{At: at(9), By: "crew migrate", Payload: &Nudged{Head: "aaa1111", Resumed: true}},
			{At: at(10), By: "crew migrate", Payload: &Nudged{Head: "aaa1111"}},
			{At: at(11), By: "crew migrate", Payload: &FollowedUp{}},
			{At: at(12), By: "crew migrate", Payload: &Nudged{Head: "bbb2222", Resumed: true}},
			{At: at(13), By: "crew migrate", Payload: &Nudged{Head: "bbb2222"}},
		}, []answers{{"bbb2222", true, ""}, {"ccc3333", false, "new commit ccc3333"}}},
		{"a worktree gone missing, then a followup", learnTask(t, `## Log
- 2026-11-01 09:00 — nudge: worktree missing; for the lead
- 2026-11-01 10:00 — followup (resume): worker a
`), true, []Record{
			{At: at(9), By: "crew migrate", Payload: &Nudged{}},
			{At: at(10), By: "crew migrate", Payload: &FollowedUp{}},
		}, []answers{{"aaa1111", false, "a followup to its worker"}}},
		{"a brief that quotes the lines outside its Log", learnTask(t, `## Goal
Stop reading these lines:
- 2026-11-01 09:00 — nudged: turn ended mid-task at aaa1111
- 2026-11-01 10:00 — nudge: stalled again at aaa1111; for the lead
- 2026-11-01 10:00 — nudge: worktree missing; for the lead
- 2026-11-01 11:00 — followup (resume): worker a

## Log
- 2026-11-01 08:00 — created
`), false, nil, []answers{{"aaa1111", false, ""}}},
		{"a change of status recorded to the second, logged just before a nudge in its minute", changedThen, true, []Record{
			{At: at(9).Add(41 * time.Second), By: "crew followup", Payload: &StatusChanged{To: AddressingFeedback}},
			{At: at(9).Add(41 * time.Second), By: "crew migrate", Payload: &FollowedUp{}},
			{At: at(9).Add(41 * time.Second), By: "crew migrate", Payload: &Nudged{Head: "aaa1111", Resumed: true}},
		}, []answers{{"aaa1111", true, "a followup to its worker"}}},
		{"a change of status recorded to the second, logged just after a nudge in its minute", nudgedThen, true, []Record{
			{At: at(9).Add(41 * time.Second), By: "crew set", Payload: &StatusChanged{To: PROpen}},
			{At: at(9), By: "crew migrate", Payload: &Nudged{Head: "aaa1111", Resumed: true}},
		}, []answers{{"aaa1111", false, "status pr-open"}}},
		{"a nudge logged just before a change of status recorded to its minute", resumedThenSameMinute, true, []Record{
			{At: at(9), By: "crew migrate", Payload: &StatusChanged{To: PROpen}},
			{At: at(9).Add(-time.Second), By: "crew migrate", Payload: &Nudged{Head: "aaa1111", Resumed: true}},
		}, []answers{{"aaa1111", false, "status pr-open"}}},
		{"a nudge question logged just before a change of status recorded to its minute", askedThenSameMinute, true, []Record{
			{At: at(9), By: "crew migrate", Payload: &StatusChanged{To: Working}},
			{At: at(9).Add(-time.Second), By: "crew migrate", Payload: &Nudged{Head: "aaa1111"}},
		}, []answers{{"aaa1111", false, "status working"}}},
		{"nudges logged in another time zone than this machine's", askedElsewhere, true, []Record{
			{At: behind(0, 12), By: "crew followup", Payload: &StatusChanged{To: Working}},
			{At: behind(10, 30), By: "crew tick", Payload: &StatusChanged{To: NeedsInput}},
			{At: behind(0, 12), By: "crew migrate", Payload: &Nudged{Head: "aaa1111", Resumed: true}},
			{At: behind(0, 12), By: "crew migrate", Payload: &Nudged{Head: "aaa1111"}},
		}, []answers{{"aaa1111", false, ""}}},
		{"a nudge question logged after a followup, on a clock set back between them", clockSetBack, true, []Record{
			{At: at(9), By: "crew dispatch", Payload: &StatusChanged{To: Working}},
			{At: at(10).Add(10*time.Minute + 30*time.Second), By: "crew tick", Payload: &StatusChanged{To: NeedsInput}},
			{At: at(10).Add(10*time.Minute + 29*time.Second), By: "crew migrate", Payload: &FollowedUp{}},
			{At: at(10).Add(10*time.Minute + 29*time.Second), By: "crew migrate", Payload: &Nudged{Head: "aaa1111"}},
		}, []answers{{"aaa1111", false, ""}}},
		{"a task with its nudges recorded already", recorded, false, []Record{
			{At: at(9), By: "crew nudge", Payload: &Nudged{Head: "aaa1111", Resumed: true}},
		}, []answers{{"aaa1111", true, ""}}},
	} {
		project := c.task.projectDir()
		before, _ := os.ReadFile(c.task.Path)
		os.Remove(ledgerFormatPath(project))
		if got, err := migrateNudges(c.task); err != nil || got != c.recorded {
			t.Errorf("%s: migrateNudges = %v, %v; want %v", c.name, got, err, c.recorded)
		}
		// Run again, as after a migration cut short, it records nothing more.
		if got, err := migrateNudges(c.task); err != nil || got {
			t.Errorf("%s: migrateNudges run again = %v, %v; want nothing recorded", c.name, got, err)
		}
		writeLedgerFormat(project)
		records, err := c.task.Records()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(records, c.records, func(a, b Record) bool {
			return a.At.Equal(b.At) && a.By == b.By && reflect.DeepEqual(a.Payload, b.Payload)
		}) {
			t.Errorf("%s: records = %v, want %v", c.name, records, c.records)
		}
		for _, a := range c.answers {
			if got, err := c.task.NudgedWithoutProgress(a.head); err != nil || got != a.stalledAgain {
				t.Errorf("%s: NudgedWithoutProgress(%s) = %v, %v; want %v", c.name, a.head, got, err, a.stalledAgain)
			}
			if got, err := c.task.WorkerMovedOn(a.head); err != nil || got != a.workerMovedOn {
				t.Errorf("%s: WorkerMovedOn(%s) = %q, %v; want %q", c.name, a.head, got, err, a.workerMovedOn)
			}
		}
		if after, _ := os.ReadFile(c.task.Path); string(after) != string(before) {
			t.Errorf("%s: migrateNudges changed the task file to\n%s\nfrom\n%s", c.name, after, before)
		}
	}
}

func TestMigrateStatusHistory(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 11, day, hour, minute, 0, 0, time.Local) }
	recorded := learnTask(t, "---\nstatus: working\n---\n## Log\n- 2026-11-01 09:00 — status → working\n")
	if err := recorded.AddRecords(Record{ID: "aaaaaaaa", At: at(1, 9, 0), By: "crew dispatch", Payload: &StatusChanged{To: Working}}); err != nil {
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
- 2026-11-01 09:07 — status → nonsense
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

// cutShort are the ways a crew migrate stops partway through a project: at a
// task whose records, or whose file, it can't read. mend undoes damage.
var cutShort = []struct {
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
}

// A crew migrate stopped partway through a project, by a task whose records,
// or whose file, it can't read, and run again once it's mended, leaves each
// task one history. The project stays at its format until then.
func TestMigrateCarriesOnAfterARunCutShort(t *testing.T) {
	for _, c := range cutShort {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			var tasks []Task
			for _, id := range []string{"001-a", "002-b", "003-c"} {
				task := reportTask(t, f.Crew, "p", id, false, "status: working")
				if err := task.Log(statusLogged + string(Working)); err != nil {
					t.Fatal(err)
				}
				tasks = append(tasks, task)
			}
			project := tasks[1].projectDir()
			writeFile(t, f.Crew, "4\n", "projects", "p", "ledger-format")
			c.damage(t, tasks[1])

			if err := cmdMigrate(f.Crew, nil); err == nil || !strings.Contains(err.Error(), "002-b") {
				t.Fatalf("crew migrate = %v, want it to stop at 002-b", err)
			}
			if format, _ := os.ReadFile(ledgerFormatPath(project)); string(format) != "4\n" {
				t.Errorf("ledger-format after the run cut short = %q, want it left at 4", format)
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

// evidenceTask is a task whose ## Evidence holds the evidence given, in a
// project whose ledger is a format behind this crew's, as crew migrate finds it.
func evidenceTask(t *testing.T, evidence string) Task {
	t.Helper()
	task := learnTask(t, "---\nrisk: high\nstatus: pr-open\n---\n# E\n\n"+
		"## Acceptance criteria\n- It builds.\n- It runs in CI.\n- A live session works.\n- The tests pass.\n- It's documented.\n- The page shows it.\n\n"+
		"## Evidence\n<!-- Written by the worker before the hand-over. -->\n"+evidence+"\n## Log\n- x\n")
	if err := os.WriteFile(ledgerFormatPath(task.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644); err != nil {
		t.Fatal(err)
	}
	return task
}

// evidenceDifferences says where the task's evidence and security review
// records differ from what main's crew reads from its ## Evidence (proseEvidence,
// notRunSign, proseSecurityReview), for the acceptance criteria it has: each
// criterion's commit (the record's in full, as repo has the short one), whether
// it ran, and its text, and the security review's. An entry that names no
// commit has no record, as hand-over refused it as if it had none.
func evidenceDifferences(task Task, repo string, records []Record) []string {
	var diffs []string
	main := proseEvidence(task).Within(len(task.AcceptanceCriteria()))
	recorded := recordedEvidence(records)
	for _, n := range slices.Sorted(maps.Keys(recorded)) {
		if main[n].Commit == "" {
			diffs = append(diffs, fmt.Sprintf("criterion %d has a record, and main reads no commit for it", n))
		}
	}
	for _, n := range slices.Sorted(maps.Keys(main)) {
		item, r := main[n], recorded[n]
		e := r.Evidence()
		switch {
		case item.Commit == "":
		case e == nil:
			diffs = append(diffs, fmt.Sprintf("criterion %d has no record; main reads it on %s", n, item.Commit))
		case !strings.HasPrefix(e.Commit, item.Commit) || e.Commit != gitOr(repo, item.Commit):
			diffs = append(diffs, fmt.Sprintf("criterion %d is recorded on %s; main reads %s", n, e.Commit, item.Commit))
		case e.Ran != (notRunSign(item.Text) == ""):
			diffs = append(diffs, fmt.Sprintf("criterion %d is recorded as ran %v; main reads %q", n, e.Ran, notRunSign(item.Text)))
		case e.Shows != strings.TrimSpace(item.Text):
			diffs = append(diffs, fmt.Sprintf("criterion %d shows %q; main reads %q", n, e.Shows, item.Text))
		}
	}
	review, recordedReview := securityReviewRecord(records)
	entry, reviewed := proseSecurityReview(task)
	switch {
	case recordedReview != reviewed:
		diffs = append(diffs, fmt.Sprintf("a security review is recorded: %v; main reads one: %v", recordedReview, reviewed))
	case reviewed && review.SecurityReview().Findings != strings.TrimSpace(entry.body()):
		diffs = append(diffs, fmt.Sprintf("the security review records %q; main reads %q", review.SecurityReview().Findings, entry.body()))
	}
	return diffs
}

// gitOr is the full SHA of the commit sha names in repo, or "".
func gitOr(repo, sha string) string {
	full, _ := git(repo, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
	return full
}

// crew migrate records each criterion's evidence and the security review as
// main's crew reads them from ## Evidence: the last entry for a criterion
// stands, a stale one keeps the commit it names, the not-run words make a
// check not run, and an entry that names no commit, or one past the criteria,
// stays prose only. The security review is dated the task's first hand-over.
// It leaves the task file as it was, and a second run records nothing more.
func TestMigrateEvidence(t *testing.T) {
	g := gitRepo{t, t.TempDir()}
	g.git("init", "-q")
	stale := g.commit("the first try", "work.txt", "first")
	head := g.commit("the work", "work.txt", "the work")
	task := evidenceTask(t, "### 1. It builds. (on "+stale[:7]+")\nAn earlier run, replaced below.\n\n"+
		"### 1. It builds. (on "+head[:7]+")\n```\n$ go build ./...\nnot run here: just output\n```\n\n"+
		"### 2. It runs in CI. (on "+head[:7]+")\nNot run: CI was down.\n\n"+
		"### 3. A live session works. (on "+head[:7]+")\nA real session can't run in the tests.\nTo try: start one and hand over.\n\n"+
		"### 4. The tests pass. (on "+stale[:9]+")\n`go test ./...` passed.\n\n"+
		"### 5. It's documented.\nSETUP.md says so.\n\n"+
		"### 6. The page shows it. (on "+head[:7]+") — the status page\n![the page](https://example.com/page.png)\n\n"+
		"### 7. Past the criteria. (on "+head[:7]+")\nNo criterion's.\n\n"+
		"### Security review\nNothing found.\n")
	handedOver := time.Date(2026, 11, 20, 9, 0, 0, 0, time.Local)
	if err := task.AddRecords(Record{ID: "aaaaaaaa", At: handedOver, By: "crew hand-over", Payload: &StatusChanged{To: PROpen}}); err != nil {
		t.Fatal(err)
	}
	before := contents(t, task.Doc)

	moved, err := migrateEvidence(task, g.repo)
	if want := (evidenceMoved{criteria: 5, reviews: 1}); err != nil || moved != want {
		t.Fatalf("migrateEvidence = %+v, %v; want %+v", moved, err, want)
	}
	if moved, err := migrateEvidence(task, g.repo); err != nil || moved != (evidenceMoved{}) {
		t.Errorf("migrateEvidence run again = %+v, %v; want nothing recorded", moved, err)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("migrateEvidence changed the task file to\n%s\nfrom\n%s", after, before)
	}
	writeLedgerFormat(task.projectDir())
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	if diffs := evidenceDifferences(task, g.repo, records); len(diffs) > 0 {
		t.Errorf("the records differ from what main reads:\n%s", strings.Join(diffs, "\n"))
	}
	type got struct {
		commit string
		ran    bool
		shows  string
	}
	want := map[int]got{
		1: {head, true, "```\n$ go build ./...\nnot run here: just output\n```"},
		2: {head, false, "Not run: CI was down."},
		3: {head, false, "A real session can't run in the tests.\nTo try: start one and hand over."},
		4: {stale, true, "`go test ./...` passed."},
		6: {head, true, "— the status page\n![the page](https://example.com/page.png)"},
	}
	evidence := map[int]got{}
	for n, r := range recordedEvidence(records) {
		e := r.Evidence()
		evidence[n] = got{e.Commit, e.Ran, e.Shows}
	}
	if !reflect.DeepEqual(evidence, want) {
		t.Errorf("evidence recorded %+v; want %+v", evidence, want)
	}
	if r, ok := securityReviewRecord(records); !ok || r.SecurityReview().Findings != "Nothing found." || !r.At.Equal(handedOver) || r.By != "crew migrate" {
		t.Errorf("security review recorded %+v, %v; want 'Nothing found.' by crew migrate at the first hand-over, %v", r, ok, handedOver)
	}
}

// A criterion or a security review that has a record already, made through
// crew before the migration, keeps it, and the other criteria's prose is
// recorded. A task not handed over yet has its security review recorded now.
func TestMigrateEvidenceKeepsWhatWasRecorded(t *testing.T) {
	g := gitRepo{t, t.TempDir()}
	g.git("init", "-q")
	head := g.commit("the work", "work.txt", "the work")
	task := evidenceTask(t, "### 1. It builds. (on "+head[:7]+")\nIt builds.\n\n### 2. It runs in CI. (on "+head[:7]+")\nCI is green.\n\n### Security review\nNothing found.\n")
	byHand := Record{ID: "aaaaaaaa", At: time.Date(2026, 11, 29, 9, 0, 0, 0, time.Local), By: "crew record-evidence",
		Payload: &CriterionEvidence{Criterion: 1, Commit: head, Ran: true, Shows: "Recorded through crew."}}
	if err := task.AddRecords(byHand); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Truncate(time.Second)

	if moved, err := migrateEvidence(task, g.repo); err != nil || moved != (evidenceMoved{criteria: 1, reviews: 1}) {
		t.Fatalf("migrateEvidence = %+v, %v; want criterion 2 and the security review recorded", moved, err)
	}
	writeLedgerFormat(task.projectDir())
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	evidence := recordedEvidence(records)
	if evidence[1].ID != byHand.ID || evidence[2].Evidence() == nil || evidence[2].Evidence().Shows != "CI is green." {
		t.Errorf("evidence recorded %+v; want criterion 1's record kept and criterion 2's from its prose", evidence)
	}
	if r, ok := securityReviewRecord(records); !ok || r.At.Before(start) {
		t.Errorf("security review recorded %+v, %v; want it recorded now, the task not handed over", r, ok)
	}
}

// Evidence whose commit isn't in the project's clone stays prose only:
// hand-over couldn't check it either. The migration counts it, and records the
// rest.
func TestMigrateEvidenceLeavesCommitsTheCloneDoesntHave(t *testing.T) {
	g := gitRepo{t, t.TempDir()}
	g.git("init", "-q")
	head := g.commit("the work", "work.txt", "the work")
	task := evidenceTask(t, "### 1. It builds. (on "+head[:7]+")\nIt builds.\n\n### 2. It runs in CI. (on 0123abc)\nCI is green.\n\n### Security review\nNothing found.\n")
	want := evidenceMoved{criteria: 1, reviews: 1, notInClone: 1}
	if moved, err := migrateEvidence(task, g.repo); err != nil || moved != want {
		t.Errorf("migrateEvidence = %+v, %v; want %+v", moved, err, want)
	}
}

// A clone whose objects git can't all read fails rather than leave a commit
// it couldn't look for as one it doesn't have.
func TestMigrateEvidenceStopsOnObjectsItCantRead(t *testing.T) {
	g := gitRepo{t, t.TempDir()}
	g.git("init", "-q")
	g.commit("the work", "work.txt", "the work")
	if err := os.WriteFile(filepath.Join(g.repo, ".git", "objects", "info", "alternates"), []byte(filepath.Join(t.TempDir(), "gone", "objects")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	task := evidenceTask(t, "### 1. It runs in CI. (on 0123abc)\nCI is green.\n")
	_, err := migrateEvidence(task, g.repo)
	if want := "can't look up 0123abc in " + g.repo; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("migrateEvidence = %v, want it to fail with %q", err, want)
	}
}

// A project whose clone is missing, or isn't a repository of its own, stays
// unmigrated, even when no task names a commit to look for there, and is
// migrated once the clone is back. ownRepo's own tests hold the ways a clone
// can fail to be one.
func TestMigrateEvidenceWaitsForAClone(t *testing.T) {
	for _, c := range []struct {
		name, stops string
		replace     func(t *testing.T, repo string)
	}{
		{"no clone", "no clone of p on this machine", func(*testing.T, string) {}},
		{"a directory inside another repository", "isn't its own git repo", func(t *testing.T, repo string) {
			runIn(t, filepath.Dir(repo), "git", "init", "-q")
			if err := os.Mkdir(repo, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := reportTask(t, f.Crew, "p", "001-a", false, "status: working")
			task.InsertBefore("## Log", "## Acceptance criteria\n- It works.\n\n## Evidence\n### 1. It works.\nRan it: it works.\n\n")
			format := filepath.Join(task.projectDir(), "ledger-format")
			writeFile(t, f.Crew, "9\n", "projects", "p", "ledger-format")
			moved := f.repo + ".moved"
			if err := os.Rename(f.repo, moved); err != nil {
				t.Fatal(err)
			}
			c.replace(t, f.repo)

			err := cmdMigrate(f.Crew, nil)
			if err == nil || !strings.Contains(err.Error(), c.stops) {
				t.Fatalf("crew migrate = %v, want it to stop with %q", err, c.stops)
			}
			if got, _ := os.ReadFile(format); string(got) != "9\n" {
				t.Errorf("ledger-format = %q, want it left at 9", got)
			}
			if err := os.RemoveAll(f.repo); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(moved, f.repo); err != nil {
				t.Fatal(err)
			}
			if err := cmdMigrate(f.Crew, nil); err != nil {
				t.Fatalf("crew migrate with the clone back: %v", err)
			}
			if got, _ := os.ReadFile(format); string(got) != fmt.Sprintln(ledgerFormat) {
				t.Errorf("ledger-format = %q, want %d", got, ledgerFormat)
			}
		})
	}
}

// A crew migrate stopped partway through a project's evidence, and run again
// once it's mended, records each task's evidence once, as main reads it.
func TestMigrateEvidenceCarriesOnAfterARunCutShort(t *testing.T) {
	for _, c := range cutShort {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			head := gitRepo{t, f.repo}.commit("the work", "work.txt", "the work")
			var tasks []Task
			for _, id := range []string{"001-a", "002-b", "003-c"} {
				task := reportTask(t, f.Crew, "p", id, false, "status: working")
				task.InsertBefore("## Log", "## Acceptance criteria\n- It works.\n\n## Evidence\n### 1. It works. (on "+head[:7]+")\nRan it: it works.\n\n### Security review\nNothing found.\n\n")
				tasks = append(tasks, task)
			}
			writeFile(t, f.Crew, "9\n", "projects", "p", "ledger-format")
			c.damage(t, tasks[1])

			if err := cmdMigrate(f.Crew, nil); err == nil || !strings.Contains(err.Error(), "002-b") {
				t.Fatalf("crew migrate = %v, want it to stop at 002-b", err)
			}
			c.mend(t, tasks[1])
			if err := cmdMigrate(f.Crew, nil); err != nil {
				t.Fatalf("crew migrate run again: %v", err)
			}
			for _, task := range tasks {
				records, err := task.Records()
				if err != nil {
					t.Fatal(err)
				}
				if diffs := evidenceDifferences(task, f.repo, records); len(records) != 3 || len(diffs) > 0 {
					t.Errorf("%s: %d record(s), differing from what main reads in %q; want the evidence, the security review and the task's step, once each", task.ID(), len(records), diffs)
				}
			}
		})
	}
}
