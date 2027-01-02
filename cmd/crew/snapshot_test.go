package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// openView is project p's live view on the ledger c is on, once it has built a report.
// shows builds the next one, and is what it says.
func openView(t *testing.T, c *Crew) (shows func() string) {
	t.Helper()
	feed := feedOf(c, "p", othersInFull, false)
	shows = func() string {
		t.Helper()
		r, err := feed.build(statusReads{})
		if err != nil {
			t.Fatal(err)
		}
		return plainText(r)
	}
	shows()
	return shows
}

// viewLedger is a home whose live view can build a report, with a goal in project p, a
// task that's ready and one that waits for GitHub.
func viewLedger(t *testing.T) (testCrew, Task) {
	t.Helper()
	f, task, _ := waitsToHandOver(t)
	writeFile(t, f.Crew, "---\nid: 001-launch\nstatus: running\n---\n# launch\n", "projects", "p", "goals", "001-launch.md")
	reportTask(t, f.Crew, "p", "002-next", false, "status: ready", "base: main")
	return f, task
}

// settled makes every file of the ledger look long unchanged, as most of a real one's are.
func settled(t *testing.T, c *Crew) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	err := filepath.WalkDir(c.path("projects"), func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, old, old)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Whatever another process changes, the next report of a view that's open shows.
func TestAnOpenViewShowsWhatChanged(t *testing.T) {
	t.Parallel()
	next := []string{"projects", "p", "tasks", "002-next.md"}
	for name, tc := range map[string]struct {
		change func(t *testing.T, f testCrew, waiting Task)
		want   string // what the view then says, and didn't before
	}{
		"a task's front matter, edited in place": {func(t *testing.T, f testCrew, _ Task) {
			writeFile(t, f.Crew, "---\nid: 002-next\nstatus: working\nbase: main\n---\n# 002-next\n", next...)
		}, "002-next working"},
		"a task's file, replaced": {func(t *testing.T, f testCrew, _ Task) {
			writeFile(t, f.Crew, "---\nid: 002-next\nstatus: working\nbase: main\n---\n# 002-next\n", "new.md")
			if err := os.Rename(f.path("new.md"), f.path(next...)); err != nil {
				t.Fatal(err)
			}
		}, "002-next working"},
		"a task's records": {func(t *testing.T, f testCrew, _ Task) {
			opened(t, Task{Doc{Path: f.path(next...)}}, Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Which way?"})
		}, "1 open question(s)"},
		"a task added": {func(t *testing.T, f testCrew, _ Task) {
			reportTask(t, f.Crew, "p", "003-new", false, "status: ready", "base: main")
		}, "003-new ready"},
		"a goal": {func(t *testing.T, f testCrew, _ Task) {
			writeFile(t, f.Crew, "---\nid: 002-grow\nstatus: running\n---\n# grow\n", "projects", "p", "goals", "002-grow.md")
		}, "goal 002-grow running"},
		"a proposal": {func(t *testing.T, f testCrew, _ Task) {
			writeFile(t, f.Crew, "---\nstatus: open\n---\n# An idea\n", "projects", "p", "proposals", "an-idea.md")
		}, "open proposals in p: 1"},
		"a memory suggestion": {func(t *testing.T, f testCrew, _ Task) {
			suggestFact(t, f.Crew, "p", "A fact.")
		}, "memory suggestions in p: 1"},
		"a pause": {func(t *testing.T, f testCrew, _ Task) {
			pause(t, f, "p")
		}, "paused"},
		"a project's setting": {func(t *testing.T, f testCrew, _ Task) {
			writeFile(t, f.Crew, "GOAL_MAX_IN_FLIGHT=77\n", "projects", "p", "project.env")
		}, "0/77 in flight"},
		"a project's ledger format": {func(t *testing.T, f testCrew, _ Task) {
			if err := os.WriteFile(ledgerFormatPath(f.path("projects", "p")), []byte("1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "crew migrate"},
		"a driver's last try": {func(t *testing.T, f testCrew, waiting Task) {
			driver{Crew: f.Crew, task: waiting}.keepStepTry(originWait("origin is gone"))
		}, "waits on origin"},
		"a driver starting": {func(t *testing.T, f testCrew, waiting Task) {
			f.moves(t, waiting, "dispatch", worker.Implementing{})
			f.holdDriverLock(t, waiting)
			f.startCall(t, waiting, "s", time.Now())
		}, "call running"},
	} {
		t.Run(name, func(t *testing.T) {
			f, waiting := viewLedger(t)
			settled(t, f.Crew)
			shows := openView(t, f.Crew)
			if before := words(shows()); strings.Contains(before, tc.want) {
				t.Fatalf("before the change, the view already says %q:\n%s", tc.want, before)
			}
			tc.change(t, f, waiting)
			if after := words(shows()); !strings.Contains(after, tc.want) {
				t.Errorf("after the change, the view doesn't say %q:\n%s", tc.want, after)
			}
		})
	}
}

func TestAnOpenViewDropsWhatIsGone(t *testing.T) {
	f, waiting := viewLedger(t)
	shows := openView(t, f.Crew)
	if err := os.Remove(waiting.Path); err != nil {
		t.Fatal(err)
	}
	if after := shows(); strings.Contains(after, waiting.ID()) {
		t.Errorf("the view still shows a task whose file is gone:\n%s", after)
	}
}

// A snapshot takes what the one before it read from a file only when the file can't have
// changed since.
func TestTheNextSnapshotReadsWhatMayHaveChanged(t *testing.T) {
	long := time.Now().Add(-time.Hour)
	write := func(t *testing.T, path, text string, changed time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, changed, changed); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		changed time.Time // when the file had last changed, at the first read
		fails   error     // what the first read fails with
		then    func(t *testing.T, path string)
		again   bool
	}{
		"a file long unchanged": {changed: long},
		"a new time": {changed: long, again: true, then: func(t *testing.T, path string) {
			write(t, path, "ready", long.Add(time.Minute))
		}},
		"a new size, at the same time": {changed: long, again: true, then: func(t *testing.T, path string) {
			write(t, path, "working", long)
		}},
		"another file in its place, of the same time and size": {changed: long, again: true, then: func(t *testing.T, path string) {
			write(t, path+".new", "draft", long)
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatal(err)
			}
		}},
		"a file that's gone": {changed: long, again: true, then: func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
		// Another edit can come so soon after that it leaves the same time and size.
		"a file that had only just changed": {changed: time.Now().Add(time.Hour), again: true},
		"a read that failed":                {changed: long, fails: errors.New("too many open files"), again: true},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "file")
			write(t, path, "ready", tc.changed)
			var first fileReads[string]
			first.of(path, func() (string, error) { return "first", tc.fails })
			if tc.then != nil {
				tc.then(t, path)
			}
			second, want := first.next(), "first"
			if tc.again {
				want = "second"
			}
			if got, _ := second.of(path, func() (string, error) { return "second", nil }); got != want {
				t.Errorf("the next snapshot has what the %s read made; want the %s's", got, want)
			}
		})
	}
}

// A view left open costs little only if each report doesn't read the whole ledger again.
// With its files unreadable, only one that kept what they held says the same.
func TestAnOpenViewDoesntReadAnUnchangedFileAgain(t *testing.T) {
	f, waiting := viewLedger(t)
	next := Task{Doc{Path: f.path("projects", "p", "tasks", "002-next.md")}}
	opened(t, next, Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Which way?"})
	settled(t, f.Crew)
	shows := openView(t, f.Crew)
	before := shows()
	for _, p := range []string{waiting.Path, waiting.RecordsPath(), next.Path, next.RecordsPath()} {
		makeUnreadable(t, p)
	}
	if after := shows(); after != before {
		t.Errorf("once it can't read the files again, the view says:\n%s\nwant what it said before:\n%s", after, before)
	}
}

// Listing a folder can fail with the folder as it was before and will be after: too many
// files open, say. An open view shows what it holds once it can be listed again.
func TestAnOpenViewTriesAFailedReadAgain(t *testing.T) {
	f, _ := viewLedger(t)
	settled(t, f.Crew)
	readable := makeUnreadable(t, f.path("projects", "p", "tasks"))
	shows := openView(t, f.Crew)
	readable()
	if after := words(shows()); !strings.Contains(after, "002-next ready") {
		t.Errorf("once it can list the tasks, the view doesn't show 002-next:\n%s", after)
	}
}

// makeUnreadable makes a file or a folder fail to read until readable, and leaves its time as
// it is.
func makeUnreadable(t *testing.T, path string) (readable func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can read a file whatever its mode")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	readable = func() { os.Chmod(path, info.Mode()) }
	t.Cleanup(readable)
	return readable
}

// A report asks for each task's status several times. It says one thing throughout, and
// crew looks at the task's records once.
func TestASnapshotKeepsTheStatusItFirstReads(t *testing.T) {
	f, waiting := viewLedger(t)
	next := f.snapshots()
	report := Task{next().doc(waiting.Path)}
	before := report.Status()
	f.moves(t, waiting, moveHandedOver, worker.WithUser{})
	if got := report.Status(); got != before {
		t.Errorf("the task moved during the report, and its status went from %q to %q", before, got)
	}
	if got := (Task{next().doc(waiting.Path)}).Status(); got != PROpen {
		t.Errorf("in the next report, status is %q; want %q", got, PROpen)
	}
}

// A task that couldn't be read has no value to show, and the next report reads it again
// though its files haven't changed.
func TestTheNextSnapshotReadsATaskThatFailedAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		file         func(Task) string
		value        func(Task) string
		failed, want string
	}{
		"its front matter": {file: func(t Task) string { return t.Path },
			value: func(t Task) string { return t.Get("base") }, failed: "", want: "main"},
		"its records": {file: Task.RecordsPath, value: func(t Task) string {
			records, _ := t.Records()
			return strconv.Itoa(len(records))
		}, failed: "0", want: "1"},
		"its status": {file: Task.RecordsPath,
			value: func(t Task) string { return string(t.Status()) }, failed: string(Unknown), want: string(PROpen)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := reportTask(t, f.Crew, "p", "001-task", false, "base: main")
			f.moves(t, task, moveHandedOver, worker.WithUser{})
			settled(t, f.Crew)
			next := f.snapshots()
			value := func() string { return tc.value(Task{next().doc(task.Path)}) }
			readable := makeUnreadable(t, tc.file(task))
			if got := value(); got != tc.failed {
				t.Fatalf("with the file unreadable, the report has %q; want %q", got, tc.failed)
			}
			readable()
			if got := value(); got != tc.want {
				t.Errorf("in the next report, it has %q; want %q", got, tc.want)
			}
		})
	}
}

// A command or a driver acts on a file as it is by the time it needs a value, and what it
// writes keeps another process's change, a view open in the same process or not.
func TestActingOnATaskReadsItsFileAfresh(t *testing.T) {
	f, _ := viewLedger(t)
	openView(t, f.Crew)
	task, err := f.resolveTaskIn("002-next", "p")
	if err != nil {
		t.Fatal(err)
	}
	if got := task.Get("status"); got != "ready" {
		t.Fatalf("status is %q; want ready", got)
	}
	writeFile(t, f.Crew, "---\nid: 002-next\nstatus: draft\nbase: main\n---\n# 002-next\n", "projects", "p", "tasks", "002-next.md")
	if got := task.Get("status"); got != "draft" {
		t.Errorf("after another process changed it, status is %q; want draft", got)
	}
	if err := task.Set("risk", "high"); err != nil {
		t.Fatal(err)
	}
	if got := task.Get("status"); got != "draft" {
		t.Errorf("after crew's own write, status is %q; want draft kept", got)
	}
}

// A session whose turn ended can wait for hours on what it started. An open view reads
// its whole transcript again only once that changes.
func TestAnOpenViewDoesntReadAnUnchangedTranscriptAgain(t *testing.T) {
	c := listingCrew(t, []fakeJob{{ID: "a1", State: "working", Open: true, Status: "busy", SessionID: "s1"}},
		map[string]string{"s1": background("b1", "Serve the app") + turnEnd})
	feed := feedOf(c, "p", othersInFull, false)
	runs := func() []string {
		t.Helper()
		s := feed.listSessions()
		if s.err != nil {
			t.Fatal(s.err)
		}
		return labelsOf(s.agents[0].Background)
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(transcript("s1"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(transcript("s1"), old, old); err != nil {
			t.Fatal(err)
		}
	}
	write(background("b1", "Serve the app") + turnEnd)
	runs()
	read, _ := os.Stat(transcript("s1"))
	write(background("b1", "Watch the app") + turnEnd)
	os.Chtimes(transcript("s1"), read.ModTime(), read.ModTime())
	if got := runs(); !slices.Equal(got, []string{"Serve the app"}) {
		t.Errorf("with a transcript of the same time and size, %q runs; want what the view read before", got)
	}
	write(background("b1", "Serve the app") + turnEnd + notice("b1", "completed") + turnEnd)
	if got := runs(); len(got) > 0 {
		t.Errorf("once the transcript says the command ended, %q runs; want nothing", got)
	}
}
