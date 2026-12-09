package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestMain keeps git from starting work in the background that outlives a test.
// A commit can start git's maintenance (maintenance.auto, gc.auto) or a hook
// (core.hooksPath). It keeps writing inside .git while Go removes the test's
// temp dir, which fails the test. The settings reach every git process the tests
// start, including crew's own ledger commits.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		runAsStep(os.Args[1:])
	}
	for i, setting := range [][2]string{
		{"maintenance.auto", "false"},
		{"gc.auto", "0"},
		{"core.hooksPath", os.DevNull},
	} {
		os.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i), setting[0])
		os.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i), setting[1])
	}
	os.Setenv("GIT_CONFIG_COUNT", "3")
	os.Exit(m.Run())
}

// runAsStep is what this binary does when crew runs it as a step of crew tick
// (Crew.step), which under go test runs this binary in place of crew. It
// records the step's arguments, a line each, in the file CREW_TEST_STEPS
// names, and exits, rather than run every test again.
func runAsStep(args []string) {
	steps := os.Getenv("CREW_TEST_STEPS")
	if steps == "" {
		fmt.Fprintf(os.Stderr, "a test ran crew %s as a step without recordSteps\n", strings.Join(args, " "))
		os.Exit(1)
	}
	f, err := os.OpenFile(steps, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		_, err = fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// recordSteps has the steps crew runs from now on recorded rather than run
// (runAsStep). The function it returns gives back the steps run so far, each
// its arguments joined by spaces.
func recordSteps(t *testing.T) func() []string {
	t.Helper()
	steps := filepath.Join(t.TempDir(), "steps")
	t.Setenv("CREW_TEST_STEPS", steps)
	return func() []string {
		b, err := os.ReadFile(steps)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

func TestParseText(t *testing.T) {
	var why string
	flags := func() map[string]*string { why = ""; return map[string]*string{"--why": &why} }
	text, err := parseText([]string{"two", "--why", "a reason", "words"}, flags(), "use")
	if err != nil || text != "two words" || why != "a reason" {
		t.Errorf("got %q, why %q, err %v; want the words joined and the flag set", text, why, err)
	}
	for _, args := range [][]string{
		{"title", "--project x --source y"}, // flags in one argument, as an unsplit shell variable passes them
		{"title", "--unknown", "value"},
		{"title", "--why"},
	} {
		if _, err := parseText(args, flags(), "use"); err == nil {
			t.Errorf("parseText(%q) succeeded; want a refusal", args)
		}
	}
}

func TestParseArgsSetsSwitches(t *testing.T) {
	var fork string
	var split, flipped bool
	words, err := parseArgs([]string{"a", "--split", "--fork", "f", "b"},
		map[string]*string{"--fork": &fork}, map[string]*bool{"--split": &split, "--flipped": &flipped}, "use")
	if err != nil || len(words) != 2 || words[0] != "a" || words[1] != "b" || fork != "f" || !split || flipped {
		t.Errorf("got %q, fork %q, split %v, flipped %v, err %v; want the words apart, the flag set and only --split on", words, fork, split, flipped, err)
	}
}

func TestTakeProjectKeepsTheOtherArgumentsInOrder(t *testing.T) {
	for name, tc := range map[string]struct {
		args, rest []string
		project    string
	}{
		"no --project":            {[]string{"-c", "hello"}, []string{"-c", "hello"}, ""},
		"no arguments":            {nil, nil, ""},
		"--project first":         {[]string{"--project", "shop", "-c"}, []string{"-c"}, "shop"},
		"--project in the middle": {[]string{"-c", "--project", "shop", "hello"}, []string{"-c", "hello"}, "shop"},
		"--project last":          {[]string{"hello", "--project", "all"}, []string{"hello"}, "all"},
		"the last one wins":       {[]string{"--project", "a", "hello", "--project", "b"}, []string{"hello"}, "b"},
	} {
		project, rest, err := takeProject(tc.args)
		if err != nil || project != tc.project || !slices.Equal(rest, tc.rest) {
			t.Errorf("%s: got %q %q %v, want %q %q", name, project, rest, err, tc.project, tc.rest)
		}
	}
}

func TestTakeProjectRefusesAProjectlessFlag(t *testing.T) {
	_, _, err := takeProject([]string{"-c", "--project"})
	if err == nil || !strings.Contains(err.Error(), "--project needs a project") {
		t.Errorf("got %v", err)
	}
}

// runCrew runs a crew command and returns what it printed.
func runCrew(t *testing.T, c *Crew, args ...string) (string, error) {
	t.Helper()
	printed := watchTerminal(t)
	err := commands[args[0]](c, args[1:])
	return printed(), err
}

// crewPrints runs a crew command that must succeed, and returns what it printed.
func crewPrints(t *testing.T, c *Crew, args ...string) string {
	t.Helper()
	out, err := runCrew(t, c, args...)
	if err != nil {
		t.Fatalf("crew %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out)
}

// refuses runs a crew command that must refuse, saying want, and leave the
// ledger as it was.
func refuses(t *testing.T, f testCrew, task Task, want string, args ...string) {
	t.Helper()
	records, _ := os.ReadFile(task.RecordsPath())
	head := gitOut(t, f.Home, "rev-parse", "HEAD")
	_, err := runCrew(t, f.Crew, args...)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("crew %s: %v; want it to refuse, saying %q", strings.Join(args, " "), err, want)
	}
	if after, _ := os.ReadFile(task.RecordsPath()); string(after) != string(records) {
		t.Errorf("crew %s changed the records:\n%s", strings.Join(args, " "), after)
	}
	if after := gitOut(t, f.Home, "rev-parse", "HEAD"); after != head {
		t.Errorf("crew %s committed to the ledger", strings.Join(args, " "))
	}
}

// implementerMD is agents/implementer.md, as a worker reads it.
func implementerMD(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../agents/implementer.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// lastLine is the last line of a ledger file that holds text.
func lastLine(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return lines[len(lines)-1]
}

func TestFreeWordsThatStartWithDashesAreWritten(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	crewPrints(t, f.Crew, "set", testTask, "title", "--force", "was", "needed")
	if got := task.Get("title"); got != "--force was needed" {
		t.Errorf("title: %q", got)
	}
	crewPrints(t, f.Crew, "log", testTask, "--force", "was", "needed")
	if got := lastLine(t, task.Path); !strings.HasSuffix(got, " — --force was needed") {
		t.Errorf("Log: %q", got)
	}
	writeFile(t, f.Crew, "edited\n", "projects", "p", "notes.md")
	crewPrints(t, f.Crew, "commit", "--force", "was", "needed")
	if got := gitOut(t, f.Home, "log", "-1", "--format=%s"); strings.TrimSpace(got) != "--force was needed" {
		t.Errorf("commit message: %q", got)
	}
}

// sharedNumbers is a testCrew with a second project, q, which numbers its tasks
// and goals as p does: both have a task 001 and a goal 001, and only p has a
// 002. A session for every project can't tell a bare 1 apart.
func sharedNumbers(t *testing.T) testCrew {
	t.Helper()
	t.Setenv("CREW_PROJECT", "all")
	f := newTestCrew(t, "git")
	env, err := os.ReadFile(f.path("projects", "p", "project.env"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.Crew, string(env), "projects", "q", "project.env")
	for _, file := range []struct{ project, id string }{{"p", "001-here"}, {"q", "001-there"}, {"p", "002-only"}} {
		reportTask(t, f.Crew, file.project, file.id, false, "project: "+file.project, "status: draft")
		writeFile(t, f.Crew, "---\nid: "+file.id+"\nproject: "+file.project+"\nstatus: draft\n---\n## Decisions\n\n## Log\n",
			"projects", file.project, "goals", file.id+".md")
	}
	return f
}

// positions is a command line with --project P in each place it can go: before
// the task or goal, before the words, and after them. command is the words
// that name the command, target its task or goal.
func positions(project string, command []string, target string, words ...string) [][]string {
	flag := []string{"--project", project}
	return [][]string{
		slices.Concat(command, flag, []string{target}, words),
		slices.Concat(command, []string{target}, flag, words),
		slices.Concat(command, []string{target}, words, flag),
	}
}

func TestProjectFlagIsNeverWritten(t *testing.T) {
	f := sharedNumbers(t)
	task := Task{Doc{f.path("projects", "p", "tasks", "001-here.md")}}
	goal := f.path("projects", "p", "goals", "001-here.md")
	proposal := Doc{f.path("projects", "p", "proposals", "2026-12-01-idea.md")}
	writeFile(t, f.Crew, "---\nid: 2026-12-01-idea\nproject: p\nstatus: open\n---\n## Log\n", "projects", "p", "proposals", "2026-12-01-idea.md")
	if err := task.Set("pr", "https://github.com/o/r/pull/7"); err != nil {
		t.Fatal(err)
	}
	f.fakes.gh.Comments = []fakeComment{{ID: 5, Body: "Why?", Issue: 7}}

	for _, args := range positions("p", []string{"set"}, "1", "title", "two", "words") {
		task.Set("title", "")
		crewPrints(t, f.Crew, args...)
		if got := task.Get("title"); got != "two words" {
			t.Errorf("crew %q set the title to %q", args, got)
		}
	}
	for _, args := range positions("p", []string{"set"}, proposal.Path, "status", "obsolete") {
		proposal.Set("status", "open")
		crewPrints(t, f.Crew, args...)
		if got := proposal.Get("status"); got != "obsolete" {
			t.Errorf("crew %q set the proposal's status to %q", args, got)
		}
	}
	for _, path := range []string{task.Path, proposal.Path} {
		for _, args := range positions("p", []string{"log"}, path, "two", "words") {
			crewPrints(t, f.Crew, args...)
			if got := lastLine(t, path); !strings.HasSuffix(got, " — two words") {
				t.Errorf("crew %q logged %q", args, got)
			}
		}
	}
	for _, args := range positions("p", []string{"goal", "note"}, "1", "two", "words") {
		crewPrints(t, f.Crew, args...)
		b, err := os.ReadFile(goal)
		if err != nil {
			t.Fatal(err)
		}
		_, notes, _ := strings.Cut(string(b), "## Decisions\n")
		notes, _, _ = strings.Cut(notes, "## Log")
		lines := strings.Split(strings.TrimSpace(notes), "\n")
		if got := lines[len(lines)-1]; !strings.HasSuffix(got, "from the user: two words") {
			t.Errorf("crew %q noted %q", args, got)
		}
	}
	for _, args := range positions("p", []string{"reply"}, "1", "5", "two", "words") {
		crewPrints(t, f.Crew, args...)
		got := f.fakes.gh.Comments[len(f.fakes.gh.Comments)-1].Body
		if want := "> [Comment](u5): Why?\n\ntwo words\n\n" + replyMarker; got != want {
			t.Errorf("crew %q replied %q", args, got)
		}
	}
	for i, args := range [][]string{{"commit", "--project", "p", "two", "words"}, {"commit", "two", "words", "--project", "p"}} {
		writeFile(t, f.Crew, fmt.Sprintln("edit", i), "projects", "p", "notes.md")
		crewPrints(t, f.Crew, args...)
		if got := strings.TrimSpace(gitOut(t, f.Home, "log", "-1", "--format=%s")); got != "two words" {
			t.Errorf("crew %q committed with %q", args, got)
		}
	}
}

func TestProjectFlagChoosesWhereATaskOrGoalIsLookedUp(t *testing.T) {
	f := sharedNumbers(t)
	// Only q's task has a PR, so crew reply refuses p's.
	if err := (Doc{f.path("projects", "q", "tasks", "001-there.md")}).Set("pr", "https://github.com/o/r/pull/7"); err != nil {
		t.Fatal(err)
	}
	f.fakes.gh.Comments = []fakeComment{{ID: 5, Body: "Why?", Issue: 7}}

	for _, c := range []struct {
		command []string
		kind    string
		words   []string
	}{
		{[]string{"set"}, "tasks", []string{"title", "x"}},
		{[]string{"log"}, "tasks", []string{"x"}},
		{[]string{"goal", "note"}, "goals", []string{"x"}},
		{[]string{"reply"}, "tasks", []string{"5", "x"}},
	} {
		read := func(project, id string) string {
			b, err := os.ReadFile(f.path("projects", project, c.kind, id+".md"))
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		for _, args := range positions("q", c.command, "1", c.words...) {
			here, there, replies := read("p", "001-here"), read("q", "001-there"), len(f.fakes.gh.Comments)
			crewPrints(t, f.Crew, args...)
			if read("p", "001-here") != here {
				t.Errorf("crew %q changed p's", args)
			}
			if read("q", "001-there") == there && len(f.fakes.gh.Comments) == replies {
				t.Errorf("crew %q did nothing to q's", args)
			}
			// So the next position starts from the same files.
			writeFile(t, f.Crew, there, "projects", "q", c.kind, "001-there.md")
		}
		for _, args := range positions("q", c.command, "2", c.words...) {
			want := "no " + strings.TrimSuffix(c.kind, "s") + " matches '2' in project q"
			if _, err := runCrew(t, f.Crew, args...); err == nil || err.Error() != want {
				t.Errorf("crew %q: %v; want %q", args, err, want)
			}
		}
	}

	path := f.path("projects", "p", "tasks", "002-only.md")
	want := "'" + path + "' isn't in project q"
	if _, err := runCrew(t, f.Crew, "log", path, "x", "--project", "q"); err == nil || err.Error() != want {
		t.Errorf("a path to p's task: %v; want %q", err, want)
	}
}
