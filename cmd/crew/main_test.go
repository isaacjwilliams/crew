package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/testrun"
)

// TestMain keeps git from starting work in the background that outlives a test.
// A commit can start git's maintenance (maintenance.auto, gc.auto) or a hook
// (core.hooksPath). It keeps writing inside .git while Go removes the test's
// temp dir, which fails the test. The settings reach every git process the tests
// start, including crew's own ledger commits. They don't reach the git that
// takes a push in a local origin, because git clears them for it: that one reads
// cutOffFromTheMachine's settings file. TestMain also gives every test one
// environment, cut off from the machine, so that no test has to set its own and
// they can run in parallel.
func TestMain(m *testing.M) {
	// A stand-in runs under a tool's own arguments, which runAsStep would take
	// for a step's.
	if pids := os.Getenv("CREW_TEST_STAND_IN"); pids != "" {
		standIn(pids)
	}
	// Before the starter: the call it starts inherits its environment.
	if pids := os.Getenv("CREW_TEST_GROUP_CALL"); pids != "" {
		standInForClaude(pids)
	}
	if pids := os.Getenv("CREW_TEST_GROUP_CALL_STARTER"); pids != "" {
		startsACallInAGroup(pids, os.Getenv("CREW_TEST_GROUP"), os.Getenv("CREW_TEST_GROUP_DIR"), os.Getenv("CREW_TEST_ENDS_BY"))
	}
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		runAsStep(os.Args[1:])
	}
	// After runAsStep: the tick's steps run with its environment.
	if home := os.Getenv("CREW_TEST_TICK"); home != "" {
		tickAsCrew(home, os.Getenv("CREW_TEST_TICK_LIMIT"))
	}
	if pids := os.Getenv("CREW_TEST_CALL"); pids != "" {
		callUntilEnded(pids)
	}
	if pids := os.Getenv("CREW_TEST_ALONE_CALL"); pids != "" {
		aloneCallUntilEnded(pids, os.Getenv("CREW_TEST_ENDS_BY"))
	}
	if pids := os.Getenv("CREW_TEST_LIVE_VIEW_CALL"); pids != "" {
		liveViewWithACall(pids)
	}
	if pids := os.Getenv("CREW_TEST_SUMMARY_VIEW"); pids != "" {
		liveViewWithASummary(pids)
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
	testrun.Start()
	nothingLeftRunning()
	if err := cutOffFromTheMachine(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(sharedDir)
	os.Exit(code)
}

// sharedDir holds what the tests share: their PATH and HOME, and the files that
// each copies to start with. TestMain removes it.
var sharedDir string

// cutOffFromTheMachine makes sharedDir, and has every test run with git alone on
// PATH, an empty HOME and Claude Code directory that none can write in, and
// nothing that a crew session, or git's settings elsewhere, would give it. Git
// reads a file in sharedDir as the system's settings: it stops a push from starting
// maintenance in the origin.
func cutOffFromTheMachine() error {
	git, err := exec.LookPath("git")
	if err != nil {
		return err
	}
	if sharedDir, err = os.MkdirTemp("", "crew-tests"); err != nil {
		return err
	}
	bin, home, claude := filepath.Join(sharedDir, "bin"), filepath.Join(sharedDir, "home"), filepath.Join(sharedDir, "claude")
	gitSettings := filepath.Join(sharedDir, "gitconfig")
	if err := errors.Join(os.Mkdir(bin, 0o755), os.Symlink(git, filepath.Join(bin, "git")), os.Mkdir(home, 0o555), os.Mkdir(claude, 0o555),
		os.WriteFile(gitSettings, []byte("[receive]\n\tautogc = false\n"), 0o644)); err != nil {
		return err
	}
	for _, e := range os.Environ() {
		name, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(name, "CREW_") && !strings.HasPrefix(name, "CREW_TEST_") {
			os.Unsetenv(name)
		}
	}
	for _, name := range []string{"CLAUDE_PROJECT_DIR", "CLAUDE_JOB_DIR", "XDG_CONFIG_HOME"} {
		os.Unsetenv(name)
	}
	for name, value := range map[string]string{
		"PATH": bin, "HOME": home, "CLAUDE_CONFIG_DIR": claude, "GIT_CONFIG_SYSTEM": gitSettings,
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t",
	} {
		os.Setenv(name, value)
	}
	return nil
}

// standIn is what this binary does in place of a claude, gh or wt that never
// answers (fakes.waitOut). It starts a sleep in its group, with no output, as
// claude may start the background-session daemon or gh a browser, adds its pid
// and the sleep's as a line of pidsFile, and waits until something ends it.
// With CREW_TEST_IGNORE_TERM set, only KILL ends it.
func standIn(pidsFile string) {
	if os.Getenv("CREW_TEST_IGNORE_TERM") != "" {
		signal.Ignore(syscall.SIGTERM)
	}
	sleep := exec.Command(os.Getenv("CREW_TEST_SLEEP"), "600")
	sleep.Args[0] = "sleep"
	err := sleep.Start()
	if err == nil {
		var f *os.File
		if f, err = os.OpenFile(pidsFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, err = fmt.Fprintln(f, os.Getpid(), sleep.Process.Pid)
			f.Close()
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	time.Sleep(time.Hour)
	os.Exit(1)
}

// runAsStep is what this binary does when crew runs it as a step of crew tick
// (Crew.step), which under go test runs this binary in place of crew. It
// records the step's arguments, a line each, in the file CREW_TEST_STEPS
// names, and exits, rather than run every test again. Meanwhile it runs, as
// calls, the shell line CREW_TEST_STEP_DOES gives (stepDoes) with git's limit,
// and the one CREW_TEST_STEP_LAUNCHES gives with a launch's. A line that fails
// says why itself, as crew does, and the step exits with the line's code. It
// ends them as crew does when a signal ends it, with the stopGrace
// CREW_TEST_STOP_GRACE gives, if any.
func runAsStep(args []string) {
	endOnSignals()
	if grace, err := time.ParseDuration(os.Getenv("CREW_TEST_STOP_GRACE")); err == nil {
		stopGrace = grace
	}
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
	var ran sync.WaitGroup
	for _, call := range []struct {
		script string
		limit  limit
	}{
		{os.Getenv("CREW_TEST_STEP_DOES"), gitHookLimit},
		{os.Getenv("CREW_TEST_STEP_LAUNCHES"), launchLimit},
	} {
		if call.script == "" {
			continue
		}
		ran.Go(func() {
			cmd := exec.Command("/bin/sh", "-c", call.script)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := runWithin(cmd, call.limit); err != nil {
				if failed, ok := errors.AsType[*exec.ExitError](err); ok && failed.Exited() {
					exit(failed.ExitCode())
				}
				fmt.Fprintln(os.Stderr, err)
				exit(1)
			}
		})
	}
	ran.Wait()
	exit(0)
}

// stepDoes has each recorded step run script too, standing in for what the
// step's command would have changed.
func stepDoes(t *testing.T, script string) {
	t.Setenv("CREW_TEST_STEP_DOES", script)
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
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if len(b) == 0 { // a step makes the file before it writes its line
			return nil
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

// A test on the fakes finds none of the tools they stand in for, a home and a Claude
// Code directory with nothing of the user's in them, and nothing that says which home or
// project crew is run for.
func TestATestOnTheFakesIsCutOffFromTheMachine(t *testing.T) {
	newTestCrew(t, "git")
	for _, tool := range fakedTools {
		if filepath.IsAbs(tool) {
			continue // crew runs it by its path, so PATH can't hide it
		}
		if path, err := exec.LookPath(tool); err == nil {
			t.Errorf("%s is on PATH, at %s", tool, path)
		}
	}
	for _, name := range []string{"HOME", "CLAUDE_CONFIG_DIR"} {
		files, err := os.ReadDir(os.Getenv(name))
		if err != nil || len(files) > 0 {
			t.Errorf("%s holds %v (%v), want an empty directory", name, files, err)
		}
	}
	for _, name := range callersOwn {
		if value, set := os.LookupEnv(name); set {
			t.Errorf("%s is %q, want it unset", name, value)
		}
	}
}

// A push starts no maintenance in the origin: it would go on in the background while
// a test copies the origin, or while Go removes it.
func TestAPushStartsNoMaintenanceInTheOrigin(t *testing.T) {
	c := newTestCrew(t, "git")
	trace := filepath.Join(t.TempDir(), "git.trace")
	push := exec.Command("git", "push", "-q", "origin", "origin/main:refs/heads/new")
	push.Dir = c.repo
	push.Env = append(os.Environ(), "GIT_TRACE2_EVENT="+trace)
	if out, err := push.CombinedOutput(); err != nil {
		t.Fatalf("git push: %v\n%s", err, out)
	}
	ran, err := os.ReadFile(trace)
	if err != nil || !bytes.Contains(ran, []byte("receive-pack")) || bytes.Contains(ran, []byte(`"maintenance"`)) {
		t.Errorf("want the push traced in the origin, with no maintenance; err %v, and git ran:\n%s", err, ran)
	}
}

// callersOwn are variables that a crew session, or its user, may have set where the
// tests are run.
var callersOwn = []string{"CREW_HOME", "CREW_PROJECT", "CLAUDE_PROJECT_DIR", "CLAUDE_JOB_DIR", "XDG_CONFIG_HOME"}

// The tests are as cut off wherever they're run: here with every faked tool on PATH, a
// home with files in it, and all of callersOwn set.
func TestTheTestsAreCutOffFromWhereTheyAreRun(t *testing.T) {
	dir := t.TempDir()
	for _, tool := range fakedTools {
		writeScript(t, filepath.Join(dir, filepath.Base(tool)), "")
	}
	run := exec.Command(os.Args[0], "-test.run=^TestATestOnTheFakesIsCutOffFromTheMachine$", "-test.v")
	run.Env = append(os.Environ(), "PATH="+dir+":"+goTestPath, "HOME="+dir, "CLAUDE_CONFIG_DIR="+dir)
	for _, name := range callersOwn {
		run.Env = append(run.Env, name+"="+dir)
	}
	if out, err := run.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS") {
		t.Errorf("run from there, the test that checks it ended with %v:\n%s", err, out)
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

// lastLineOfFile is the last line of a ledger file that holds text.
func lastLineOfFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return lines[len(lines)-1]
}
