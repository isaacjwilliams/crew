package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveIn(t *testing.T) {
	dir := t.TempDir()
	var files []string
	for _, f := range []string{"001-saved-filters", "002-saved-search", "010-other", "100-big"} {
		p := filepath.Join(dir, f+".md")
		pr := ""
		if f == "010-other" {
			pr = "https://github.com/o/r/pull/12"
		}
		os.WriteFile(p, []byte("---\npr: "+pr+"\n---\n"), 0o644)
		files = append(files, p)
	}
	for arg, want := range map[string]string{
		"001-saved-filters": "001-saved-filters",
		"1":                 "001-saved-filters",
		"010":               "010-other",
		"10":                "010-other",
		"other":             "010-other",
		"#12":               "010-other",
		"#012":              "010-other",
		"big":               "100-big",
		"BiG":               "100-big",
	} {
		f, _ := (&Crew{}).resolveIn(arg, files)
		if (Doc{Path: f}).ID() != want {
			t.Errorf("resolveIn(%q) = %q, want %s", arg, f, want)
		}
	}
	if f, _ := (&Crew{}).resolveIn(files[0], files); f != files[0] {
		t.Errorf("a path to one of the files: %q, want %s", f, files[0])
	}
	elsewhere := filepath.Join(t.TempDir(), "001-saved-filters.md")
	os.WriteFile(elsewhere, nil, 0o644)
	if f, m := (&Crew{}).resolveIn(elsewhere, files); f != "" || len(m) != 0 {
		t.Errorf("a path to a file that isn't one of them: %q, %v", f, m)
	}
	if f, m := (&Crew{}).resolveIn("saved", files); f != "" || len(m) != 2 {
		t.Errorf("an ambiguous substring: %q, %v", f, m)
	}
	// Digits alone are a number, never a PR's or part of an ID, and # takes only
	// a number.
	for _, arg := range []string{"nothing", "12", "00", "#10", "#other"} {
		if f, m := (&Crew{}).resolveIn(arg, files); f != "" || len(m) != 0 {
			t.Errorf("resolveIn(%q), which names no file: %q, %v", arg, f, m)
		}
	}
	twin := filepath.Join(t.TempDir(), "001-saved-filters.md")
	os.WriteFile(twin, nil, 0o644)
	if f, m := (&Crew{}).resolveIn("001-saved-filters", append(files, twin)); f != "" || len(m) != 2 {
		t.Errorf("an ID two projects share: %q, %v", f, m)
	}
}

// twoProjects is a ledger with two projects, p and q, for tasks that wait on
// each other across them.
func twoProjects(t *testing.T) *Crew {
	t.Helper()
	c := &Crew{Home: t.TempDir()}
	for _, p := range []string{"p", "q"} {
		writeFile(t, c, "", "projects", p, "project.env")
	}
	return c
}

func TestWaitedOnLooksInTheProjectAnEntryNames(t *testing.T) {
	c := twoProjects(t)
	own := reportTask(t, c, "p", "001-own", false, "status: working")
	other := reportTask(t, c, "q", "001-checkout", false, "status: working")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready")
	for _, tc := range []struct{ entry, want, project string }{
		{"1", own.Path, "p"},
		{"q/1", other.Path, "q"},
		{"q/001-checkout", other.Path, "q"},
		{"q/checkout", other.Path, "q"},
		{"q/nonesuch", "", "q"},
		{"nowhere/1", "", "p"}, // not a project's name, so a name in p, which matches nothing
		{"q/", "", "p"},        // no task's name, so a name in p, which matches nothing
	} {
		if f, _, project := c.waitedOn(waiting, tc.entry); f != tc.want || project != tc.project {
			t.Errorf("waitedOn(%q) = %q in %s, want %q in %s", tc.entry, f, project, tc.want, tc.project)
		}
	}
}

func TestNamedFromGivesTheProjectOfATaskInAnother(t *testing.T) {
	c := twoProjects(t)
	own := reportTask(t, c, "p", "001-own", false, "status: working")
	other := reportTask(t, c, "q", "001-checkout", false, "status: working")
	from := reportTask(t, c, "p", "010-waiting", false, "status: ready")
	if got := namedFrom(from, own, "001"); got != "001" {
		t.Errorf("a task in its own project is named %q, want 001", got)
	}
	if got := namedFrom(from, other, "001"); got != "q/001" {
		t.Errorf("a task in another project is named %q, want q/001", got)
	}
}

func TestResolveName(t *testing.T) {
	files := []string{"/h/news/2026-11-24.log", "/h/reports/2026-11-24-standup.md", "/h/reports/plan.md", "/h/logs/plan-b.log", "/h/logs/push.log"}
	for arg, want := range map[string]string{
		"2026-11-24":     "/h/news/2026-11-24.log",
		"2026-11-24.log": "/h/news/2026-11-24.log",
		"standup":        "/h/reports/2026-11-24-standup.md",
		"plan":           "/h/reports/plan.md",
		"plan.md":        "/h/reports/plan.md",
		"plan-b":         "/h/logs/plan-b.log",
		"push":           "/h/logs/push.log",
	} {
		if f, _ := resolveName(arg, files); f != want {
			t.Errorf("resolveName(%q) = %q, want %s", arg, f, want)
		}
	}
	if f, m := resolveName("2026", files); f != "" || len(m) != 2 {
		t.Errorf("a part of two names: %q, %v", f, m)
	}
	if f, m := resolveName("news", files); f != "" || len(m) != 0 {
		t.Errorf("a part of the directories, not of a name: %q, %v", f, m)
	}
}

func TestFilesAreInNumberOrder(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	for _, f := range []string{"a/tasks/1000-x", "a/tasks/101-x", "a/tasks/100-x", "a/tasks/999-x", "b/tasks/002-x", "b/tasks/1001-x"} {
		p := c.path("projects", f+".md")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, nil, 0o644)
	}
	var got []string
	for _, f := range c.files("tasks", "") {
		got = append(got, filepath.Base(filepath.Dir(filepath.Dir(f)))+"/"+(Doc{Path: f}).ID())
	}
	want := "a/100-x a/101-x a/999-x a/1000-x b/002-x b/1001-x"
	if strings.Join(got, " ") != want {
		t.Errorf("files = %v, want %s", got, want)
	}
	if n := c.nextNumber("tasks", "a"); n != 1001 {
		t.Errorf("nextNumber = %d, want 1001", n)
	}
}

func TestListFilesFailsOnAFolderItCantList(t *testing.T) {
	if files, err := listFiles(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Errorf("listFiles = %q and no error, want an error", files)
	}
}

// sharedNumbers is a testCrew with a second project, q, which numbers its tasks
// and goals as p does: both have a task and a goal 001, and only p has a 002.
// A session for every project can't tell a bare 1 apart.
func sharedNumbers(t *testing.T) testCrew {
	t.Helper()
	t.Setenv("CREW_PROJECT", "all")
	f := newTestCrew(t, "git")
	env, err := os.ReadFile(f.path("projects", "p", "project.env"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.Crew, string(env), "projects", "q", "project.env")
	writeFile(t, f.Crew, contents(t, Doc{Path: f.path("projects", "p", "local.env")}), "projects", "q", "local.env")
	for _, file := range []struct{ project, id string }{{"p", "001-here"}, {"q", "001-there"}, {"p", "002-only"}} {
		reportTask(t, f.Crew, file.project, file.id, false, "project: "+file.project, "status: draft")
		writeFile(t, f.Crew, "---\nid: "+file.id+"\nproject: "+file.project+"\nstatus: draft\n---\n## Decisions\n\n## Log\n",
			"projects", file.project, "goals", file.id+".md")
	}
	return f
}

// A path to a ledger file resolves to the path crew lists it by, under the home
// as crew was given it, even when the home is reached through a symlink (as
// macOS's temporary folders are), so the task it names is the one crew lists.
func TestAPathResolvesToTheFileAsTheHomeListsIt(t *testing.T) {
	f := newTestCrew(t, "git")
	reportTask(t, f.Crew, "p", "001-here", false, "project: p", "status: draft")
	real := f.path("projects", "p", "tasks", "001-here.md")
	link := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(f.Home, link); err != nil {
		t.Fatal(err)
	}
	f.Home = link
	got, err := f.resolveInProject("tasks", real, "p")
	if want := f.path("projects", "p", "tasks", "001-here.md"); err != nil || got != want {
		t.Errorf("resolving %s = %q, %v; want %q", real, got, err, want)
	}
}

func TestResolveInProjectLooksInThatProjectOnly(t *testing.T) {
	f := sharedNumbers(t)
	here := f.path("projects", "p", "tasks", "001-here.md")
	there := f.path("projects", "q", "tasks", "001-there.md")
	only := f.path("projects", "p", "tasks", "002-only.md")
	for _, tc := range []struct{ arg, project, want, err string }{
		{"1", "q", there, ""},
		{"1", "p", here, ""},
		{there, "q", there, ""},
		{"2", "q", "", "no task matches '2' in project q"},
		{only, "q", "", "'" + only + "' isn't in project q"},
		{"1", "nowhere", "", "unknown project 'nowhere'"},
		{"1", "all", "", "--project all names every project; this command takes one"},
	} {
		got, err := f.Crew.resolveInProject("tasks", tc.arg, tc.project)
		if tc.err != "" && (err == nil || err.Error() != tc.err) {
			t.Errorf("%q in %s: %v, want %q", tc.arg, tc.project, err, tc.err)
		}
		if tc.err == "" && (err != nil || !sameFile(got, tc.want)) {
			t.Errorf("%q in %s: %q, %v; want %q", tc.arg, tc.project, got, err, tc.want)
		}
	}
}
