package main

// Go fakes for the claude, gh, wt, codex, rex and tmux commands crew runs
// through tools (tools.go). Each answers the command lines crew builds, and
// prints what the real tool would, so a test runs crew's own reading of that
// output. Git stays real: the fakes run it on the test's repos.

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// testCrew is a home that runs the crew, with a git repo of its own, and
// project p cloned at repo: its origin is a bare repo holding main and the
// task's branch, agent/task, and its worktrees go under work. Fakes stand in
// for claude, gh and wt. PATH holds git alone (cutOffFromTheMachine), so a
// command crew runs without the fakes fails the test. A testCrew sets nothing
// that other tests share, so a test that has one can run in parallel.
type testCrew struct {
	*Crew
	origin, repo, work string
	fakes              *fakes
}

// The task testCrew.task writes, and its branch.
const (
	testTask   = "001-task"
	testBranch = "agent/task"
)

func newTestCrew(t *testing.T, tool string) testCrew {
	t.Helper()
	return newTestCrewIn(t, t.TempDir(), tool)
}

// newTestCrewIn makes a testCrew's home, repos and worktrees under dir.
func newTestCrewIn(t *testing.T, dir, tool string) testCrew {
	t.Helper()
	return testCrewFrom(t, startingCrew(t, tool), dir)
}

// testCrewFrom is the testCrew that starts with a copy of files in dir, and with
// fakes of its own.
func testCrewFrom(t *testing.T, files startingFiles, dir string) testCrew {
	t.Helper()
	files.copyTo(t, dir)
	home := filepath.Join(dir, "home")
	settings, err := sharedSettings(home)
	if err != nil {
		t.Fatal(err)
	}
	fakes := newFakes(t)
	return testCrew{
		Crew:   &Crew{Home: home, Host: "here", Settings: settings, tools: tools{toolset: fakes}},
		origin: filepath.Join(dir, "origin"),
		repo:   filepath.Join(dir, "repo"),
		work:   filepath.Join(dir, "work"),
		fakes:  fakes,
	}
}

// startingFiles is files made once, in dir, that many tests start with a copy of.
type startingFiles struct {
	dir       string
	toRewrite []string // those that hold dir's path, relative to it: a copy names its own
}

// startingFilesIn is the startingFiles that were made in dir.
func startingFilesIn(t *testing.T, dir string) startingFiles {
	t.Helper()
	s := startingFiles{dir: dir}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if bytes.Contains(b, []byte(dir)) {
			s.toRewrite = append(s.toRewrite, strings.TrimPrefix(path, dir))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// copyTo copies the files to a test's own directory, to. They name each other by
// their full paths, so the copies name to.
func (s startingFiles) copyTo(t *testing.T, to string) {
	t.Helper()
	if err := os.CopyFS(to, os.DirFS(s.dir)); err != nil {
		t.Fatal(err)
	}
	for _, name := range s.toRewrite {
		path := filepath.Join(to, name)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, bytes.ReplaceAll(b, []byte(s.dir), []byte(to)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// startingCrews holds what every testCrew starts with, for each worktree tool,
// made by the first test that needs it.
var startingCrews = struct {
	sync.Mutex
	files map[string]startingFiles
}{files: map[string]startingFiles{}}

// startingCrew is the home, origin and the clone of it that a testCrew whose
// worktrees tool makes starts with. Making them takes a dozen git processes, and
// starting processes is what's slow on a Mac.
func startingCrew(t *testing.T, tool string) startingFiles {
	t.Helper()
	startingCrews.Lock()
	defer startingCrews.Unlock()
	files, made := startingCrews.files[tool]
	if !made {
		files = startingFilesIn(t, makeStartingCrew(t, tool))
		startingCrews.files[tool] = files
	}
	return files
}

// makeStartingCrew makes startingCrew's files for tool, and returns the directory
// they're in.
func makeStartingCrew(t *testing.T, tool string) string {
	t.Helper()
	dir, err := os.MkdirTemp(sharedDir, "starting-crew")
	if err != nil {
		t.Fatal(err)
	}
	c := &Crew{Home: filepath.Join(dir, "home")}
	defaults, err := os.ReadFile("../../config/defaults.env")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, c, string(defaults), "config", "defaults.env")
	writeFile(t, c, "{}\n", "config", "worker-settings.json")
	writeFile(t, c, "here\n", "host")
	// Each copy's paths are its own, so they're in a file the ledger doesn't commit.
	writeFile(t, c, "projects/*/local.env\n", ".gitignore")
	writeFile(t, c, "DEFAULT_BRANCH=main\nWORKTREE_TOOL="+tool+"\n", "projects", "p", "project.env")
	// With no template there are no sample hooks to copy.
	runIn(t, c.Home, "git", "init", "-q", "--template=")
	runIn(t, c.Home, "git", "add", "-A")
	runIn(t, c.Home, "git", "commit", "-qm", "home")

	origin, repo, work := filepath.Join(dir, "origin"), filepath.Join(dir, "repo"), filepath.Join(dir, "work")
	writeFile(t, c, "REPO="+repo+"\nWORK_ROOT="+work+"\n", "projects", "p", "local.env")
	runIn(t, dir, "git", "init", "-q", "--bare", "-b", "main", "--template=", origin)
	runIn(t, dir, "git", "clone", "-q", "--template=", origin, repo)
	g := gitRepo{t, repo}
	g.git("commit", "-q", "--allow-empty", "-m", "init")
	g.git("push", "-q", "origin", "HEAD:main", "HEAD:"+testBranch)
	g.git("fetch", "-q", "origin")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// notParallel fails t if it runs in parallel, now or later. A helper that swaps
// something the whole process shares, a package variable or its output, calls it.
// Go itself refuses t.Setenv in a parallel test, and this sets a variable that
// nothing reads.
func notParallel(t *testing.T) {
	t.Helper()
	t.Setenv("CREW_TEST_NOT_PARALLEL", "1")
}

// goTestPath, goTestHome and goTestClaudeDir are the PATH, HOME and CLAUDE_CONFIG_DIR
// go test ran with, before TestMain set the tests' own.
var goTestPath, goTestHome, goTestClaudeDir = os.Getenv("PATH"), os.Getenv("HOME"), os.Getenv("CLAUDE_CONFIG_DIR")

// allOnPath gives t every command that go test itself could find, for a test
// that runs real ones besides git.
func allOnPath(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", goTestPath)
}

// onTheMachine gives t the tools, home and Claude Code account that go test ran
// with, for a recording of real Claude Code.
func onTheMachine(t *testing.T) {
	t.Helper()
	allOnPath(t)
	t.Setenv("HOME", goTestHome)
	t.Setenv("CLAUDE_CONFIG_DIR", goTestClaudeDir)
	if goTestClaudeDir == "" {
		os.Unsetenv("CLAUDE_CONFIG_DIR") // t.Setenv puts it back once t ends
	}
}

// onlyOnPath leaves cmds the only commands on PATH, so crew finds no claude,
// gh or wt but the fakes. It finds them on the PATH go test ran with, so a
// test may keep more commands than a helper it calls did.
func onlyOnPath(t *testing.T, cmds ...string) {
	t.Helper()
	allOnPath(t)
	bin := t.TempDir()
	for _, cmd := range cmds {
		path, err := exec.LookPath(cmd)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(bin, cmd)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

// ownHome gives t a HOME and a directory of Claude Code's of its own, which it
// can write in: those every other test shares stay empty.
func ownHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
}

// callLog is the command lines run in a test, by crew or by the test itself:
// those the fakes answered, and every git command, which git itself traces. A
// test reads it in turns.
type callLog struct {
	fakes *fakes
	trace string // where git writes its trace
	tools int    // the fakes' calls already read
	read  int64  // the bytes of the trace already read
}

// logCalls starts the log of the calls the fakes answer and git makes, from now on.
func logCalls(t *testing.T, fakes *fakes) *callLog {
	t.Helper()
	l := &callLog{fakes: fakes, trace: filepath.Join(t.TempDir(), "git.trace")}
	t.Setenv("GIT_TRACE2_EVENT", l.trace)
	// Git takes this variable as the SID of the git that started it. Run from
	// a git (a hook, say), the test's own gits would read as that git's
	// children, which next skips; empty, they read as top-level gits again.
	t.Setenv("GIT_TRACE2_PARENT_SID", "")
	return l
}

// next is the calls made since the last read, each its words joined by
// spaces: first the fakes', then git's. The two lists aren't interleaved, so a
// test can't tell from them whether a git command ran before a gh one.
func (l *callLog) next(t *testing.T) []string {
	t.Helper()
	l.fakes.mu.Lock()
	calls := slices.Clone(l.fakes.ran[l.tools:])
	l.tools = len(l.fakes.ran)
	l.fakes.mu.Unlock()

	f, err := os.Open(l.trace)
	if os.IsNotExist(err) { // no git has run yet
		return calls
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Seek(l.read, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	l.read += int64(len(b))
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var e struct {
			Event, SID string
			Argv       []string
		}
		// A git that git runs (git pull's fetch, say) traces as its child: its
		// SID is its parent's, a "/", and its own. Only crew's own count.
		if json.Unmarshal([]byte(line), &e) == nil && e.Event == "start" && !strings.Contains(e.SID, "/") {
			calls = append(calls, strings.Join(e.Argv, " "))
		}
	}
	return calls
}

// skip passes over the calls made so far, so the next read starts from here.
func (l *callLog) skip(t *testing.T) {
	t.Helper()
	l.next(t)
}

// setting adds a setting, a KEY=value line, to project p's project.env.
func (f testCrew) setting(t *testing.T, line string) {
	t.Helper()
	env, err := os.OpenFile(f.path("projects", "p", "project.env"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer env.Close()
	if _, err := fmt.Fprintln(env, line); err != nil {
		t.Fatal(err)
	}
}

// pushFromElsewhere puts a commit of the files named, each with its text, on
// branch on origin, as a push from another machine, or a suggestion applied on
// GitHub, would. git fast-import makes it in origin itself, in one process: a
// clone, a commit and a push take a dozen, and starting processes is what's
// slow on a Mac. Its subject names the branch: crew takes two commits with the same
// subject, author and second, on the parent's branch and the task's say, for copies.
func (f testCrew) pushFromElsewhere(t *testing.T, branch string, files ...string) {
	t.Helper()
	// ^0 is the branch's tip as it is before this commit.
	commit := "commit refs/heads/" + branch + "\ncommitter t <t@t> now\n" + importData("from elsewhere to "+branch) + "from refs/heads/" + branch + "^0\n"
	for i := 0; i < len(files); i += 2 {
		commit += "M 100644 inline " + files[i] + "\n" + importData(files[i+1])
	}
	cmd := exec.Command("git", "-C", f.origin, "fast-import", "--quiet", "--date-format=now")
	cmd.Stdin = strings.NewReader(commit)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git fast-import: %v\n%s", err, out)
	}
}

// importData is text as git fast-import reads it.
func importData(text string) string { return fmt.Sprintf("data %d\n%s\n", len(text), text) }

// worktree is where this machine keeps the task's worktree.
func (f testCrew) worktree() string { return filepath.Join(f.work, "p", testTask) }

// task writes the task, a working one whose worktree is on this machine, then
// changes or adds the front matter lines given.
func (f testCrew) task(t *testing.T, fields ...string) Task {
	t.Helper()
	if _, err := os.Stat(f.worktree()); err != nil {
		runIn(t, f.repo, "git", "worktree", "add", "-q", f.worktree(), testBranch)
	}
	base := []string{"project: p", "status: working", "base: main", "branch: " + testBranch, "worktree: " + f.worktree()}
	task := reportTask(t, f.Crew, "p", testTask, false, base...)
	for _, field := range fields {
		k, v, _ := strings.Cut(field, ": ")
		if err := task.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	return task
}

// whileRuns runs do once, the first time crew runs the command args begin,
// before the command answers: as if it were slow to.
func (f testCrew) whileRuns(args []string, do func()) {
	var once sync.Once
	f.fakes.change(func() {
		f.fakes.onRun = func(ran []string) {
			if len(ran) >= len(args) && slices.Equal(ran[:len(args)], args) {
				once.Do(do)
			}
		}
	})
}

// fakes stands in for claude, gh, wt, codex, rex and tmux, and for the tools that
// run crew's services: the toolset a test gives crew's tools. It answers what
// reads the services and turns them off, and refuses what starts, turns on or
// reloads one. crew reads GitHub from several goroutines at once (readPRs), so each
// command is answered under a lock.
type fakes struct {
	mu       sync.Mutex
	claude   fakeClaude
	gh       fakeGH
	wt       fakeWT
	codex    fakeCodex
	rex      fakeRex
	tmux     fakeTmux
	services fakeServices
	slept    time.Duration // the time crew waited on the tools and for the ledger lock
	ran      []string      // every command line crew ran, its words joined by spaces
	misses   []string      // command lines no fake knows
	steps    []string      // the steps crew tick ran in this process (testCrew.tick), as recordSteps gives them
	// onSleep, when a test sets it, runs each time crew waits, once the wait is
	// counted: a test can act there while crew waits.
	onSleep func(d time.Duration)
	// onRun, when a test sets it, runs before each command is answered, with
	// the fakes unlocked: a test can hold a command there, as a slow network
	// would, while crew and other commands go on. For a call in a group, args
	// is the command line its group was given.
	onRun func(args []string)
	// hung is the commands that never answer, each by the words it begins
	// with (hang).
	hung [][]string
	// hungPastTERM: the hung commands ignore TERM, so only KILL ends them.
	hungPastTERM bool
	// standIns is the file where each hung command's stand-in writes its pid
	// and its sleep's, a line each (standIn).
	standIns string
}

// hang has the commands that begin with words never answer from now on, a
// -C and its directory aside: crew waits out each one's limit, then stops it.
func (f *fakes) hang(words ...string) {
	f.change(func() { f.hung = append(f.hung, words) })
}

// record records that crew ran cmd, and says whether cmd hangs. f.mu is held.
func (f *fakes) record(line []string) (hangs bool) {
	f.ran = append(f.ran, strings.Join(line, " "))
	var args []string // line's, a -C and its directory aside
	for i := 0; i < len(line); i++ {
		if line[i] == "-C" {
			i++
			continue
		}
		args = append(args, line[i])
	}
	return slices.ContainsFunc(f.hung, func(words []string) bool {
		return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
	})
}

// waitOut runs cmd, a command that never answers, through crew's own runner
// with limit l, as crew runs a real tool, so the runner stops it as it would
// the tool. A stand-in runs in the tool's place: this binary, under cmd's own
// name and arguments, which starts a sleep in its group and waits (standIn).
// With pastTERM, the stand-in ignores TERM. The limit starts once the stand-in
// has written its pids: a busy machine could take longer than a test's short
// limit to get there, and crew would stop it before then.
func (f *fakes) waitOut(cmd *exec.Cmd, l limit, pastTERM bool) error {
	cmd.Path, cmd.Err = os.Args[0], nil // Err: the tool isn't installed
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, "CREW_TEST_STAND_IN="+f.standIns, "CREW_TEST_SLEEP="+sleepPath)
	if pastTERM {
		cmd.Env = append(cmd.Env, "CREW_TEST_IGNORE_TERM=1")
	}
	untilUp := l
	untilUp.after = time.Minute
	c, err := startWithin(cmd, untilUp)
	if err != nil {
		return err
	}
	for deadline := time.Now().Add(10 * time.Second); !f.standInIsUp(cmd.Process.Pid) && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	c.limit = l
	c.timer.Reset(l.after)
	return c.wait()
}

// standInIsUp says whether the stand-in pid has written its pids.
func (f *fakes) standInIsUp(pid int) bool {
	return slices.ContainsFunc(f.standInPids(), func(pids []int) bool { return pids[0] == pid })
}

// leftWhatTheyStarted fails t unless crew ran a hung command, and each one has
// ended while the sleep its stand-in started runs on.
func (f *fakes) leftWhatTheyStarted(t *testing.T) {
	t.Helper()
	standIns := f.standInPids()
	if len(standIns) == 0 {
		t.Error("crew ran no hung command")
	}
	for _, pids := range standIns {
		t.Logf("once crew stopped the call:\n%s", psOf(pids))
		leftAlone(t, pids)
	}
}

// standInPids is the pid of each hung command's stand-in, with its sleep's.
func (f *fakes) standInPids() [][]int {
	b, _ := os.ReadFile(f.standIns)
	var standIns [][]int
	for _, line := range splitLines(string(b)) {
		pids := make([]int, 2)
		fmt.Sscan(line, &pids[0], &pids[1])
		standIns = append(standIns, pids)
	}
	return standIns
}

// finishedNear fails t unless a command that waited out limit l took no more
// than a few seconds past it: not the limit crew sets outside the test.
func finishedNear(t *testing.T, took time.Duration, l limit) {
	t.Helper()
	t.Logf("finished %s after it began, with a %s limit", took.Round(time.Millisecond), l)
	if took > l.after+5*time.Second {
		t.Errorf("it took %s, long past its %s limit", took, l)
	}
}

// newFakes are fakes that fail t, once it ends, if crew ran a command line
// none of them knows.
func newFakes(t *testing.T) *fakes {
	t.Helper()
	f := &fakes{standIns: filepath.Join(t.TempDir(), "stand-ins"), services: wellTickService()}
	t.Cleanup(func() {
		for _, pids := range f.standInPids() {
			killAll(pids)
		}
		for _, m := range f.misses {
			t.Errorf("no fake answers %s", m)
		}
	})
	return f
}

// fakedTools are the tools the fakes stand in for, those that run crew's
// services among them (fakeServices). /bin/sh, which reloads a service on a
// Mac, is here only to be refused: no fake answers it, so it's a miss and
// never runs. Every other tool is the real one, even in tests: need looks it
// up for real, and run runs it for real, so crew doctor reads the installed
// git's version. start answers only what crew starts and watches, codex exec
// and the agent's claude -p: any other command is a miss.
var fakedTools = []string{"claude", "gh", "wt", "codex", "rex", "tmux", "systemctl", "journalctl", "/bin/launchctl", "/bin/sh"}

func (f *fakes) need(tool string) error {
	if !slices.Contains(fakedTools, tool) {
		return realTools{}.need(tool)
	}
	return nil
}

// hold gives the command line args to onRun, when a test set it, with f
// unlocked.
func (f *fakes) hold(args []string) {
	f.mu.Lock()
	onRun := f.onRun
	f.mu.Unlock()
	if onRun != nil {
		onRun(args)
	}
}

func (f *fakes) run(cmd *exec.Cmd, l limit) error {
	if !slices.Contains(fakedTools, cmd.Args[0]) {
		return realTools{}.run(cmd, l)
	}
	f.hold(cmd.Args)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.record(cmd.Args) {
		pastTERM := f.hungPastTERM
		// Unlocked while it waits, so other commands answer meanwhile.
		f.mu.Unlock()
		defer f.mu.Lock()
		return f.waitOut(cmd, l, pastTERM)
	}
	stdout, stderr := writerOr(cmd.Stdout), writerOr(cmd.Stderr)
	var known bool
	var err error
	switch cmd.Args[0] {
	case "claude":
		known, err = f.claude.run(cmd, l, stdout)
	case "gh":
		known, err = f.gh.run(cmd.Args[1:], cmd.Dir, cmd.Stdin, stdout, stderr)
	case "codex":
		known, err = f.codex.run(cmd.Args[1:])
	case "wt":
		known, err = f.wt.run(cmd.Args[1:], stdout, stderr)
	case "rex":
		known, err = f.rex.run(cmd.Args[1:], stderr)
	case "tmux":
		known, err = f.tmux.run(cmd.Args[1:], stdout)
	case "systemctl", "journalctl", "/bin/launchctl":
		known, err = f.services.run(cmd.Args, stdout)
	}
	if !known {
		f.misses = append(f.misses, fmt.Sprintf("%q", cmd.Args))
		return fakeExit(127)
	}
	return err
}

// runUnwatched answers cmd as run does, with no limit.
func (f *fakes) runUnwatched(cmd *exec.Cmd) error { return f.run(cmd, limit{}) }

// execClaude answers cmd as run does, with no limit, and crew carries on.
func (f *fakes) execClaude(cmd *exec.Cmd) error { return f.run(cmd, limit{}) }

// startInGroup answers cmd as start does, by the command line g was given:
// past the systemd-run g puts in front of it on Linux, so it answers alike on
// a Mac.
func (f *fakes) startInGroup(cmd *exec.Cmd, g proc.Group, l limit) (running, error) {
	return f.start(cmd, l)
}

// start answers cmd, begun with limit l: a Codex review, or a call the agent
// makes of claude.
func (f *fakes) start(cmd *exec.Cmd, l limit) (running, error) {
	line := proc.Unwrap(cmd.Args) // a group's call, as its group was given it
	f.hold(line)
	f.mu.Lock()
	defer f.mu.Unlock()
	hangs := f.record(line)
	if len(line) > 1 && line[0] == "codex" && line[1] == "exec" {
		return f.codex.start(cmd)
	}
	if len(line) > 1 && line[0] == "claude" && line[1] == "-p" {
		return f.claude.start(cmd, line[1:], l, hangs)
	}
	f.misses = append(f.misses, fmt.Sprintf("%q", line))
	return nil, fakeExit(127)
}

// change runs fn with the fakes locked, for a test that changes their answers
// while crew may be asking them.
func (f *fakes) change(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakes) sleep(d time.Duration) {
	f.mu.Lock()
	f.slept += d
	onSleep := f.onSleep
	f.mu.Unlock()
	if onSleep != nil {
		onSleep(d)
	}
}

func writerOr(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// fakeExit is a tool's non-zero exit.
type fakeExit int

func (e fakeExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

func (e fakeExit) ExitCode() int { return int(e) }

// match reads args against a command line, where "*" takes any one argument,
// and gives back what each "*" took.
func match(args []string, pattern ...string) ([]string, bool) {
	if len(args) != len(pattern) {
		return nil, false
	}
	var took []string
	for i, p := range pattern {
		switch {
		case p == "*":
			took = append(took, args[i])
		case p != args[i]:
			return nil, false
		}
	}
	return took, true
}

// fakeClaude is claude's background sessions, as `claude agents --json --all`
// lists them, and what launching one does.
type fakeClaude struct {
	Jobs []fakeJob
	// ListingFails makes `claude agents` exit non-zero, and ListingUnreadable
	// makes it print what crew can't read. LaunchBreaksListing has a launch set
	// ListingFails, for what comes after it.
	ListingFails, ListingUnreadable, LaunchBreaksListing bool
	// FailResume makes `--resume … --bg` fail as it does for a session claude
	// can't find.
	FailResume bool
	// LaunchSays, when it's set, is all a `--bg` launch prints, and the launch
	// exits with LaunchExit.
	LaunchSays string
	LaunchExit int
	// A launched session never shows in claude agents (NeverListed), or never
	// writes its prompt to its transcript (NeverPrompted).
	NeverListed, NeverPrompted bool
	Launches                   [][]string // every `--bg` launch's arguments, in order
	// Version is the version `claude --version` says, 2.1.354 when it's unset.
	Version string
	// Prints is every `-p` run's arguments, in order, and PrintDirs, PrintEnvs
	// and PrintLimits the directory, environment and limit each ran with.
	// PrintExit is how each exits (see StreamSays).
	Prints      [][]string
	PrintDirs   []string
	PrintEnvs   [][]string
	PrintLimits []limit
	PrintExit   int
	// StreamSays is all that a `-p` run which takes its messages on its input,
	// as the agent's calls do, writes to its output: a recording of Claude
	// Code's, and what it says on its stderr, which goes there too. The run
	// exits with PrintExit once its input closes, at once when StreamSays is
	// empty, or once it has read its prompt when StreamDies is set. A test in
	// a synctest bubble needs that: the fake's read of its input holds the
	// bubble's clock still, so crew never gets to close it. StreamHeard is what the last one read there.
	// A hung run (fakes.hang) never exits: its limit or a kill ends it.
	StreamSays, StreamHeard string
	StreamDies              bool
	// StreamAnswers, when a test sets it, is what each such run writes in place
	// of StreamSays, from the prompt it read. Several can run at once.
	StreamAnswers func(prompt string) string
	// StreamWontStart, when it's set, is why such a run can't start.
	StreamWontStart error
	// OnStreamWait, when a test sets it, runs as crew starts to wait for such a
	// run, which is running by then.
	OnStreamWait func()
	fresh        int // the fresh sessions launched
}

// fakeJob is a background session.
type fakeJob struct {
	ID, State, Status, SessionID, Name string
	Open                               bool // its process runs: claude agents gives its pid
	Stuck                              bool // `claude stop` leaves its process running
	// Fields are added to its entry after those above, so one with the same
	// name replaces theirs, as a later Claude Code might list them.
	Fields map[string]any
}

func (c *fakeClaude) job(id string) *fakeJob {
	for i := range c.Jobs {
		if c.Jobs[i].ID == id {
			return &c.Jobs[i]
		}
	}
	return nil
}

func (c *fakeClaude) run(cmd *exec.Cmd, l limit, stdout io.Writer) (bool, error) {
	args := cmd.Args[1:]
	if _, ok := match(args, "agents", "--json", "--all"); ok {
		switch {
		case c.ListingFails:
			return true, fakeExit(1)
		case c.ListingUnreadable:
			fmt.Fprintln(stdout, "Sessions: none")
			return true, nil
		}
		return true, json.NewEncoder(stdout).Encode(c.listing())
	}
	if job, ok := match(args, "stop", "*"); ok {
		if j := c.job(job[0]); j != nil && !j.Stuck {
			j.Open, j.State, j.Status = false, "stopped", ""
		}
		return true, nil
	}
	if job, ok := match(args, "rm", "*"); ok {
		c.Jobs = slices.DeleteFunc(c.Jobs, func(j fakeJob) bool { return j.ID == job[0] })
		return true, nil
	}
	if slices.Contains(args, "--bg") {
		return true, c.launch(args, cmd.Dir, stdout)
	}
	if _, ok := match(args, "--version"); ok {
		fmt.Fprintln(stdout, cmp.Or(c.Version, "2.1.354"), "(Claude Code)")
		return true, nil
	}
	return false, nil
}

// recordPrint records a `-p` run of cmd, claude with args, with limit l.
func (c *fakeClaude) recordPrint(cmd *exec.Cmd, args []string, l limit) {
	c.Prints = append(c.Prints, args)
	c.PrintDirs = append(c.PrintDirs, cmd.Dir)
	c.PrintEnvs = append(c.PrintEnvs, cmd.Env)
	c.PrintLimits = append(c.PrintLimits, l)
}

func (c *fakeClaude) printExit() error {
	if c.PrintExit != 0 {
		return fakeExit(c.PrintExit)
	}
	return nil
}

// fakeStream is a running `-p` run that takes its messages on its input.
type fakeStream struct {
	input  io.ReadCloser // the end of its input it reads
	heard  *string       // where what it reads goes; nil when it exits at once
	dies   bool          // it reads only its prompt
	onWait func()        // runs as a wait for it starts, unless it's nil
	exit   error
	// answers, unless it's nil, is what it writes to the file output once it has
	// read its prompt.
	answers func(prompt string) string
	output  string
	// hangs makes it run until its limit, as crew's runner ends a call that
	// runs past it, or until it's killed.
	hangs  bool
	limit  limit
	killed chan struct{}
	kills  sync.Once
}

func (s *fakeStream) wait() error {
	defer s.input.Close()
	if s.onWait != nil {
		s.onWait()
	}
	if s.hangs {
		var past <-chan time.Time
		if s.limit.after > 0 {
			past = time.After(s.limit.after)
		}
		select {
		case <-past:
			return timedOut{s.limit}
		case <-s.killed:
			return errors.New("signal: killed")
		}
	}
	switch {
	case s.answers != nil:
		input := bufio.NewReader(s.input)
		first, _ := input.ReadString('\n')
		if err := os.WriteFile(s.output, []byte(s.answers(promptIn(first))), 0); err != nil {
			return err
		}
		io.Copy(io.Discard, input) // until the input closes, as it does once crew has the answer
	case s.heard != nil && s.dies:
		*s.heard, _ = bufio.NewReader(s.input).ReadString('\n') // there once the call has started
	case s.heard != nil:
		b, _ := io.ReadAll(s.input) // until the input closes, or a kill closes it here
		*s.heard = string(b)
	}
	return s.exit
}

func (s *fakeStream) kill() {
	s.kills.Do(func() { close(s.killed) })
	s.input.Close()
}

// start begins a `-p` run of cmd, claude with args, that takes its messages on
// its input.
func (c *fakeClaude) start(cmd *exec.Cmd, args []string, l limit, hangs bool) (running, error) {
	c.recordPrint(cmd, args, l)
	if c.StreamWontStart != nil {
		return nil, c.StreamWontStart
	}
	if c.StreamAnswers != nil {
		s := &fakeStream{input: cmd.Stdin.(io.ReadCloser), exit: c.printExit(), limit: l, killed: make(chan struct{}),
			answers: c.StreamAnswers, output: cmd.Stdout.(*os.File).Name()}
		return s, nil
	}
	if _, err := io.WriteString(cmd.Stdout, c.StreamSays); err != nil {
		return nil, err
	}
	s := &fakeStream{input: cmd.Stdin.(io.ReadCloser), onWait: c.OnStreamWait, exit: c.printExit(),
		dies: c.StreamDies, hangs: hangs, limit: l, killed: make(chan struct{})}
	if c.StreamSays != "" {
		s.heard = &c.StreamHeard
	}
	return s, nil
}

// prompt is the first message the last run that took its messages on its
// input read there: its prompt.
func (c *fakeClaude) prompt(t *testing.T) string {
	t.Helper()
	first, _, _ := strings.Cut(c.StreamHeard, "\n")
	prompt := promptIn(first)
	if prompt == "" {
		t.Fatalf("claude read no prompt: %q", c.StreamHeard)
	}
	return prompt
}

// promptIn is the prompt in the first message a run reads, or "" when that
// isn't one.
func promptIn(message string) string {
	var m struct{ Message struct{ Content string } }
	if json.Unmarshal([]byte(message), &m) != nil {
		return ""
	}
	return m.Message.Content
}

// recordedSummary is what Claude Code wrote, asked for a summary of go test
// ./..., in a recording whose call had the summary's options, and
// summaryRecorded is its answer.
func recordedSummary(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("agent/claude/testdata/no-schema/1.output")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), summaryRecorded) {
		t.Fatalf("the recording doesn't answer %q", summaryRecorded)
	}
	return string(b)
}

// claudeSaying is a recorded call of Claude Code's that answers with text.
func claudeSaying(t *testing.T, text string) string {
	t.Helper()
	inJSON, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(recordedSummary(t), summaryRecorded, strings.Trim(string(inJSON), `"`))
}

const summaryRecorded = "runs all Go tests in the module"

// listing is what `claude agents --json --all` prints.
func (c *fakeClaude) listing() []map[string]any {
	l := []map[string]any{}
	for _, j := range c.Jobs {
		e := map[string]any{"id": j.ID, "kind": "background", "state": j.State, "sessionId": j.SessionID, "name": j.Name, "pid": nil}
		if j.Open {
			e["pid"] = 4242
		}
		if j.Status != "" {
			e["status"] = j.Status
		}
		maps.Copy(e, j.Fields)
		l = append(l, e)
	}
	return l
}

// launch starts a session: the one `--resume` names, in place, or a fresh one.
// Its job ID is the first 8 characters of its session ID, printed in color.
// It writes the prompt to the session's transcript, under the Claude config
// directory, as the real one does.
func (c *fakeClaude) launch(args []string, dir string, stdout io.Writer) error {
	c.Launches = append(c.Launches, args)
	c.ListingFails = c.ListingFails || c.LaunchBreaksListing
	if c.LaunchSays != "" {
		fmt.Fprintln(stdout, c.LaunchSays)
		if c.LaunchExit != 0 {
			return fakeExit(c.LaunchExit)
		}
		return nil
	}
	session, name := flagValue(args, "--resume"), flagValue(args, "--name")
	if session != "" && c.FailResume {
		fmt.Fprintln(stdout, "Error: session not found")
		return fakeExit(1)
	}
	if session == "" {
		c.fresh++
		session = fmt.Sprintf("%08x-fake", c.fresh)
	}
	turn := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": args[len(args)-1]}}
	if c.NeverPrompted {
		turn = map[string]any{"type": "file-history-snapshot"}
	}
	if err := appendTranscript(session, dir, turn); err != nil {
		return err
	}
	id := session[:min(8, len(session))]
	if !c.NeverListed {
		j := c.job(id)
		if j == nil {
			c.Jobs = append(c.Jobs, fakeJob{ID: id, SessionID: session, Name: name})
			j = &c.Jobs[len(c.Jobs)-1]
		}
		j.State, j.Status, j.Open = "working", "busy", true
	}
	fmt.Fprintf(stdout, "backgrounded · \x1b[36m%s\x1b[39m · fake\n", id)
	return nil
}

// flagValue is the argument after flag, or "".
func flagValue(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// appendTranscript adds an entry to a session's transcript, making it, as
// Claude Code does, in a folder named for the directory the session runs in.
func appendTranscript(session, dir string, entry any) error {
	path := transcript(session)
	if path == "" {
		path = filepath.Join(claudeTranscripts(), transcriptFolder(dir), session+".jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// fakeGH is GitHub as gh shows it: the PRs it holds.
type fakeGH struct {
	Login    string // whose account gh is signed in to
	PRs      []fakePR
	Comments []fakeComment // the conversation comments on every PR
	Reviews  []fakeComment // the reviews on every PR
	Inline   []fakeComment // the inline review comments on every PR
	Down     bool          // GitHub can't be reached
	// Refuses is what gh says as it fails to post body as a comment, "" when
	// GitHub takes it. nil takes every one.
	Refuses func(body string) string
	// Posted runs once a comment is posted or edited, before gh says so.
	Posted    func()
	Edits     int      // how many times gh edited a comment
	NoEdits   bool     // gh pr edit fails, of a body or a base, as for an account that can't edit the PR
	NotReady  bool     // gh pr ready fails, as for an account that can't edit the PR
	Reactions []string // each reaction crew added, as "EYES IC_5": its content and its comment's node ID
	Opened    []string // the PRs gh pr view --web opened in the browser
	Browser   string   // the browser gh's config names, which gh config get browser prints
	Runs      []ciRun  // the GitHub Actions runs on testBranch, newest first
	Behind    []ciRun  // what gh run list lists in place of Runs, when GitHub's listing is behind
	Reruns    []int    // the IDs of the runs GitHub reran
	// RerunFails has gh run rerun fail: "refused" by GitHub, or with its answer
	// "lost" though GitHub took it.
	RerunFails string
	// CreateFails has gh pr create fail: with what GitHub says as it refuses, or with
	// its answer "lost" though GitHub opened the PR.
	CreateFails string
}

// fakeComment is a conversation comment, a review or an inline comment as the
// REST API returns it.
type fakeComment struct {
	ID           int
	Login        string
	Body         string
	At           time.Time // when it was made, or submitted
	Collaborator bool      // made by someone with write access to the repo
	State        string    // a review's: CHANGES_REQUESTED, COMMENTED, …
	// An inline comment's place: its line, or the line it was on once the diff
	// moved on (OriginalLine), and the comment it replies to.
	Path                          string
	Line, OriginalLine, InReplyTo int
	Issue                         int // the PR a conversation comment is on
}

// json is the comment as the REST API gives it, with u<id> for its link. One
// with a State is a review, which has a submitted_at and no created_at.
func (c fakeComment) json() map[string]any {
	association := "NONE"
	if c.Collaborator {
		association = "COLLABORATOR"
	}
	at := c.At.UTC().Format(time.RFC3339)
	v := map[string]any{"id": c.ID, "node_id": c.nodeID(), "body": c.Body, "user": map[string]any{"login": c.Login, "type": "User"},
		"author_association": association, "html_url": fmt.Sprintf("u%d", c.ID)}
	if c.State != "" {
		v["state"], v["submitted_at"] = c.State, at
	} else {
		v["created_at"] = at
	}
	if c.Path != "" {
		v["path"] = c.Path
	}
	if c.Issue != 0 {
		v["issue_url"] = fmt.Sprintf("https://api.github.com/repos/o/r/issues/%d", c.Issue)
	}
	for k, n := range map[string]int{"line": c.Line, "original_line": c.OriginalLine, "in_reply_to_id": c.InReplyTo} {
		if n != 0 {
			v[k] = n
		}
	}
	return v
}

// nodeID is the comment's ID in GraphQL, which says its kind too: a review's
// has a State, an inline comment's a Path.
func (c fakeComment) nodeID() string {
	kind := "IC"
	switch {
	case c.State != "":
		kind = "PRR"
	case c.Path != "":
		kind = "PRRC"
	}
	return fmt.Sprintf("%s_%d", kind, c.ID)
}

// fakePR is a PR with what `gh pr view --json` reports of it.
type fakePR struct {
	URL, Branch string
	// Repo, when it's set, is the clone gh has to run in to find the PR: a
	// PR named by its number alone is named within its repository.
	Repo           string
	State          string // OPEN, MERGED or CLOSED
	Fork           bool   // its branch is a fork's
	Draft          bool
	Title          string
	ReviewDecision string   // APPROVED, CHANGES_REQUESTED, …
	Base           string   // as gh pr create or the last `gh pr edit --base` set it
	Mergeable      string   // MERGEABLE, CONFLICTING or UNKNOWN
	Body           string   // as gh pr create or the last `gh pr edit --body-file -` wrote it
	Head           string   // the head commit's SHA
	Failed         []string // the checks that finished red on the head
	MergeCommit    string   // the commit it was merged as
}

func (g *fakeGH) run(args []string, dir string, stdin io.Reader, stdout, stderr io.Writer) (bool, error) {
	if g.Down && slices.Contains([]string{"api", "pr", "run"}, args[0]) {
		fmt.Fprintln(stderr, "error connecting to api.github.com")
		return true, fakeExit(1)
	}
	if known, err := g.runAPI(args, stdin, stdout, stderr); known {
		return true, err
	}
	if _, ok := match(args, "config", "get", "browser"); ok {
		fmt.Fprintln(stdout, g.Browser)
		return true, nil
	}
	if _, ok := match(args, "auth", "status"); ok {
		return true, nil
	}
	listed, listing := match(args, "run", "list", "--branch", testBranch, "--limit", "*", "--json", "*")
	if !listing {
		listed, listing = match(args, "run", "list", "--branch", testBranch, "--limit", "*", "--json", "*", "--commit", "*")
	}
	if listing {
		limit, err := strconv.Atoi(listed[0])
		if err != nil {
			return true, err
		}
		runs := g.Runs
		if g.Behind != nil {
			runs = g.Behind
		}
		if len(listed) == 3 { // GitHub narrows to a commit before it applies the limit
			runs = slices.DeleteFunc(slices.Clone(runs), func(r ciRun) bool { return r.Head != listed[2] })
		}
		return true, json.NewEncoder(stdout).Encode(runs[:min(limit, len(runs))])
	}
	if took, ok := match(args, "run", "rerun", "*", "--failed"); ok {
		i := slices.IndexFunc(g.Runs, func(r ciRun) bool { return strconv.Itoa(r.ID) == took[0] })
		if i < 0 || g.RerunFails == "refused" {
			fmt.Fprintf(stderr, "run %s cannot be rerun; Must have admin rights to Repository.\n", took[0])
			return true, fakeExit(1)
		}
		g.Reruns = append(g.Reruns, g.Runs[i].ID)
		g.Runs[i].Attempt++
		g.Runs[i].Status, g.Runs[i].Conclusion = "queued", ""
		if g.RerunFails == "lost" {
			fmt.Fprintln(stderr, "unexpected EOF")
			return true, fakeExit(1)
		}
		return true, nil
	}
	if made, ok := match(args, "pr", "create", "--draft", "--head", "*", "--base", "*", "--title", "*", "--body-file", "-"); ok {
		return true, g.createPR(made[0], made[1], made[2], dir, stdin, stdout, stderr)
	}
	if head, ok := match(args, "pr", "list", "--head", "*", "--state", "open", "--json", "url,isCrossRepository",
		"--jq", "map(select(.isCrossRepository | not)) | .[0].url // empty"); ok {
		for _, pr := range g.PRs {
			if pr.Branch == head[0] && pr.State == "OPEN" && !pr.Fork {
				fmt.Fprintln(stdout, pr.URL)
				break
			}
		}
		return true, nil
	}
	branch, list := match(args, "pr", "list", "--head", "*", "--state", "all", "--json", "url", "--jq", ".[0].url // empty")
	view, viewing := match(args, "pr", "view", "*", "--json", "*")
	browse, browsing := match(args, "pr", "view", "*", "--web")
	_, editingBody := match(args, "pr", "edit", "*", "--body-file", "-")
	retarget, retargeting := match(args, "pr", "edit", "*", "--base", "*")
	editing := editingBody || retargeting // args[2] is the PR either way
	_, readying := match(args, "pr", "ready", "*")
	if !list && !viewing && !browsing && !editing && !readying {
		return false, nil
	}
	for i, pr := range g.PRs {
		switch {
		case list && pr.Branch == branch[0]:
			fmt.Fprintln(stdout, pr.URL)
			return true, nil
		case viewing && pr.URL == view[0] && (pr.Repo == "" || pr.Repo == dir):
			return true, json.NewEncoder(stdout).Encode(pr.fields(strings.Split(view[1], ",")))
		case browsing && pr.URL == browse[0]:
			g.Opened = append(g.Opened, pr.URL)
			return true, nil
		case readying && pr.URL == args[2]:
			if pr.State != "OPEN" {
				fmt.Fprintf(stderr, "X Pull request %s is closed. Only draft pull requests can be marked as \"ready for review\"\n", pr.URL)
				return true, fakeExit(1)
			}
			if g.NotReady {
				fmt.Fprintln(stderr, "GraphQL: Resource not accessible by integration (markPullRequestReadyForReview)")
				return true, fakeExit(1)
			}
			g.PRs[i].Draft = false
			return true, nil
		case editing && pr.URL == args[2]:
			if g.NoEdits {
				fmt.Fprintln(stderr, "GraphQL: Resource not accessible by integration (updatePullRequest)")
				return true, fakeExit(1)
			}
			if retargeting {
				g.PRs[i].Base = retarget[1]
				return true, nil
			}
			body, err := io.ReadAll(stdin)
			if err == nil && overGitHubsLimit(body) {
				fmt.Fprintln(stderr, "GraphQL: Body is too long (maximum is 65536 characters) (updatePullRequest)")
				return true, fakeExit(1)
			}
			g.PRs[i].Body = string(body)
			return true, err
		}
	}
	if viewing || browsing || editing || readying {
		fmt.Fprintf(stderr, "no pull requests found for %s\n", args[2])
		return true, fakeExit(1)
	}
	return true, nil
}

// createPR opens a draft PR from head, a branch of the repo dir is a clone of, as
// GitHub does: at the commit origin has it at, only into a branch origin has, and with a
// body no longer than it takes.
func (g *fakeGH) createPR(head, base, title, dir string, stdin io.Reader, stdout, stderr io.Writer) error {
	body, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	refuse := func(why string) error {
		fmt.Fprintln(stderr, "pull request create failed: "+why)
		return fakeExit(1)
	}
	onOrigin := func(branch string) string {
		out, _ := git(dir, "ls-remote", "origin", "refs/heads/"+branch)
		sha, _, _ := strings.Cut(out, "\t")
		return sha
	}
	switch {
	case g.CreateFails != "" && g.CreateFails != "lost":
		return refuse(g.CreateFails)
	case onOrigin(head) == "":
		return refuse("GraphQL: Head sha can't be blank, Head ref must be a branch (createPullRequest)")
	case onOrigin(base) == "":
		return refuse("GraphQL: Base ref must be a branch (createPullRequest)")
	case overGitHubsLimit(body):
		return refuse("GraphQL: Body is too long (maximum is 65536 characters) (createPullRequest)")
	}
	url := fmt.Sprintf("https://github.com/o/r/pull/%d", 100+len(g.PRs))
	g.PRs = append(g.PRs, fakePR{URL: url, Branch: head, State: "OPEN", Draft: true, Title: title, Base: base, Body: string(body), Head: onOrigin(head)})
	if g.CreateFails == "lost" {
		fmt.Fprintln(stderr, "unexpected EOF")
		return fakeExit(1)
	}
	fmt.Fprintln(stdout, url)
	return nil
}

// fields is the JSON `gh pr view --json <names>` prints: those fields only.
func (pr fakePR) fields(names []string) map[string]any {
	all := map[string]any{
		"state": pr.State, "isDraft": pr.Draft, "reviewDecision": pr.ReviewDecision, "updatedAt": "2026-09-25T21:31:00Z",
		"baseRefName": pr.Base, "statusCheckRollup": pr.checks(), "mergeable": pr.Mergeable, "mergeStateStatus": "CLEAN",
		"headRefOid": pr.Head, "mergeCommit": nil,
	}
	if pr.MergeCommit != "" {
		all["mergeCommit"] = map[string]any{"oid": pr.MergeCommit}
	}
	v := map[string]any{}
	for _, n := range names {
		v[n] = all[n]
	}
	return v
}

// checks is the head's statusCheckRollup: its failed checks, as finished check runs.
func (pr fakePR) checks() []any {
	checks := []any{}
	for _, name := range pr.Failed {
		checks = append(checks, map[string]any{"__typename": "CheckRun", "name": name, "status": "COMPLETED", "conclusion": "FAILURE"})
	}
	return checks
}

// fakeServices stands in for what systemd and launchd say of the service that
// runs crew tick (readTickService), and for turning crew's services off.
type fakeServices struct {
	// timer and service are systemctl show's lines for crew-tick.timer and
	// crew-tick.service, besides each one's Id.
	timer, service string
	// journal is journalctl's lines for the service's last run.
	journal string
	// listTimers is systemctl list-timers' JSON for crew-tick.timer.
	listTimers string
	// launchctlList is launchctl list's lines.
	launchctlList string
	// enabled is the services crew host up has turned on; none, unless a test
	// says so.
	enabled []string
}

// wellTickService is what systemd and launchd say of a tick's service that's
// on, and whose last run ended 2 minutes ago and succeeded. systemd starts
// the next in a minute.
func wellTickService() fakeServices {
	return fakeServices{
		timer:         "ActiveState=active",
		service:       "ActiveState=inactive\nResult=success\nExecMainStatus=0\nExecMainExitTimestamp=" + systemdTime(2*time.Minute),
		listTimers:    fmt.Sprintf(`[{"next":%d,"unit":"crew-tick.timer"}]`, time.Now().Add(time.Minute).UnixMicro()),
		launchctlList: "PID\tStatus\tLabel\n-\t0\tcrew-gardener\n-\t0\tcrew-tick\n",
	}
}

// systemdTime is the time ago as systemctl show --timestamp=utc gives it.
func systemdTime(ago time.Duration) string {
	return time.Now().Add(-ago).UTC().Format(systemdTimestamp)
}

func (s *fakeServices) run(args []string, stdout io.Writer) (known bool, err error) {
	var out string
	switch {
	case slices.Equal(args, append([]string{"systemctl", "--user"}, tickShow...)):
		out = "Id=crew-tick.service\n" + s.service + "\n\nId=crew-tick.timer\n" + s.timer + "\n"
	case slices.Equal(args, []string{"systemctl", "--user", "list-timers", tickTimerUnit, "--output=json"}):
		out = s.listTimers
	case len(args) == 5 && args[0] == "journalctl" && strings.HasPrefix(args[2], "_SYSTEMD_INVOCATION_ID="):
		out = s.journal
	case slices.Equal(args, []string{"/bin/launchctl", "list"}):
		out = s.launchctlList
	case len(args) == 5 && slices.Equal(args[:4], []string{"systemctl", "--user", "is-enabled", "--quiet"}),
		len(args) == 3 && slices.Equal(args[:2], []string{"/bin/launchctl", "print"}):
		if !slices.Contains(s.enabled, filepath.Base(args[len(args)-1])) {
			return true, fakeExit(1)
		}
	case slices.Equal(args, append([]string{"systemctl", "--user", "disable", "--now"}, crewServices...)):
		s.enabled = nil
	case len(args) == 3 && slices.Equal(args[:2], []string{"/bin/launchctl", "disable"}):
		s.enabled = slices.DeleteFunc(s.enabled, func(job string) bool { return job == filepath.Base(args[2]) })
	case len(args) == 3 && slices.Equal(args[:2], []string{"/bin/launchctl", "bootout"}):
	case len(args) == 7 && slices.Equal(args[:3], []string{"systemctl", "--user", "show"}) && slices.Equal(args[4:], []string{"-p", "Environment", "--value"}):
		out = "\n" // a unit that sets no Environment
	default:
		return false, nil
	}
	io.WriteString(stdout, out)
	return true, nil
}

// fakeWT is Worktrunk's `wt switch` and `wt remove` as crew runs them: they make
// and remove a real git worktree.
type fakeWT struct {
	Unapproved  bool // the repo's hooks need approval, which wt can't ask for without a terminal
	RemoveFails bool // `wt remove` exits non-zero, saying so on stderr
}

func (w *fakeWT) run(args []string, stdout, stderr io.Writer) (bool, error) {
	if len(args) > 3 && args[0] == "-C" && args[2] == "remove" {
		return true, w.remove(args[1], args[3:], stderr)
	}
	var repo, setPath, branch, base string
	if took, ok := match(args, "-C", "*", "switch", "--no-cd", "--format", "json", "--config-set", "*", "*"); ok {
		repo, setPath, branch = took[0], took[1], took[2]
	} else if took, ok := match(args, "-C", "*", "switch", "--no-cd", "--format", "json", "--config-set", "*", "--create", "--base", "*", "*"); ok {
		repo, setPath, base, branch = took[0], took[1], took[2], took[3]
	} else {
		return false, nil
	}
	if w.Unapproved {
		fmt.Fprintln(stderr, "✗ Cannot prompt for approval in non-interactive environment")
		return true, fakeExit(1)
	}
	value, ok := strings.CutPrefix(setPath, "worktree-path=")
	var path string
	if !ok || json.Unmarshal([]byte(value), &path) != nil {
		fmt.Fprintf(stderr, "fake wt: can't read %q\n", setPath)
		return true, fakeExit(1)
	}
	add := []string{"-C", repo, "worktree", "add", "--quiet", path, branch}
	if base != "" {
		add = []string{"-C", repo, "worktree", "add", "--quiet", "--no-track", "-b", branch, path, base}
	}
	if said, err := exec.Command("git", add...).CombinedOutput(); err != nil {
		stderr.Write(said)
		return true, fakeExit(1)
	}
	return true, json.NewEncoder(stdout).Encode(map[string]any{"action": "created", "branch": branch, "path": path})
}

// runAPI answers `gh api`: who is signed in, listing a PR's reviews, inline
// comments or conversation comments, reading one of any of them, posting or
// editing a conversation comment, replying in an inline comment's thread, and
// reacting to any.
func (g *fakeGH) runAPI(args []string, stdin io.Reader, stdout, stderr io.Writer) (bool, error) {
	if took, ok := match(args, "api", "--silent", "*", "-F", "body=@-"); ok {
		return true, g.post(took[0], stdin, stderr)
	}
	if took, ok := match(args, "api", "--silent", "--method", "PATCH", "*", "-F", "body=@-"); ok {
		return true, g.edit(took[0], stdin, stderr)
	}
	if _, ok := match(args, "api", "--silent", "repos/{owner}/{repo}"); ok {
		return true, nil
	}
	if _, ok := match(args, "api", "user", "--jq", ".login"); ok {
		fmt.Fprintln(stdout, g.Login)
		return true, nil
	}
	if took, ok := match(args, "api", "*", "--paginate", "--jq", ".[]"); ok {
		var list []fakeComment
		switch endpoint := took[0]; {
		case strings.HasSuffix(endpoint, "/reviews"):
			list = g.Reviews
		case strings.Contains(endpoint, "/pulls/") && strings.HasSuffix(endpoint, "/comments"):
			list = g.Inline
		case strings.HasSuffix(endpoint, "/comments"): // the conversation's
			list = g.Comments
		default:
			return false, nil
		}
		enc := json.NewEncoder(stdout)
		for _, c := range list {
			if err := enc.Encode(c.json()); err != nil {
				return true, err
			}
		}
		return true, nil
	}
	// One comment or review by its ID.
	if took, ok := match(args, "api", "*"); ok {
		var list []fakeComment
		of, id := path.Split(took[0])
		switch {
		case strings.HasSuffix(of, "/pulls/comments/"):
			list = g.Inline
		case strings.HasSuffix(of, "/issues/comments/"):
			list = g.Comments
		case strings.HasSuffix(of, "/reviews/"):
			list = g.Reviews
		default:
			return false, nil
		}
		for _, c := range list {
			if fmt.Sprint(c.ID) == id {
				return true, json.NewEncoder(stdout).Encode(c.json())
			}
		}
		return true, fakeExit(1)
	}
	if took, ok := match(args, "api", "graphql", "--silent", "-f", "*", "-f", "*", "-f", "*"); ok && strings.Contains(took[0], "addReaction") {
		g.Reactions = append(g.Reactions, strings.TrimPrefix(took[2], "content=")+" "+strings.TrimPrefix(took[1], "subject="))
		return true, nil
	}
	if took, ok := match(args, "api", "--silent", "*", "-f", "*"); ok && strings.HasSuffix(took[0], "/comments") {
		body, _ := strings.CutPrefix(took[1], "body=")
		return true, g.post(took[0], strings.NewReader(body), stderr)
	}
	if took, ok := match(args, "api", "--silent", "--method", "PATCH", "*", "-f", "*"); ok {
		body, _ := strings.CutPrefix(took[1], "body=")
		return true, g.edit(took[0], strings.NewReader(body), stderr)
	}
	return false, nil
}

// edit has the conversation comment at endpoint say what text holds.
func (g *fakeGH) edit(endpoint string, text io.Reader, stderr io.Writer) error {
	body, said, err := g.takes(text)
	if err != nil {
		return err
	}
	_, id, _ := strings.Cut(endpoint, "/issues/comments/")
	i := slices.IndexFunc(g.Comments, func(c fakeComment) bool { return fmt.Sprint(c.ID) == id })
	if i < 0 {
		said = "gh: Not Found (HTTP 404)"
	}
	if said != "" {
		fmt.Fprintln(stderr, said)
		return fakeExit(1)
	}
	g.Comments[i].Body = body
	g.Edits++
	if g.Posted != nil {
		g.Posted()
	}
	return nil
}

// overGitHubsLimit is whether body is longer than GitHub takes, for a PR or a comment.
func overGitHubsLimit(body []byte) bool { return utf8.RuneCount(body) > 65536 }

// takes reads the body of a comment from text, and what gh says when GitHub won't
// take it, "" when it does.
func (g *fakeGH) takes(text io.Reader) (body, said string, err error) {
	read, err := io.ReadAll(text)
	if err != nil {
		return "", "", err
	}
	if g.Refuses != nil {
		said = g.Refuses(string(read))
	}
	if overGitHubsLimit(read) {
		said = "gh: Validation Failed (HTTP 422)"
	}
	return string(read), said, nil
}

// post posts the comment text holds at endpoint: the conversation's, or the
// replies to an inline comment.
func (g *fakeGH) post(endpoint string, text io.Reader, stderr io.Writer) error {
	body, said, err := g.takes(text)
	if err != nil {
		return err
	}
	posted := fakeComment{ID: 100 + len(g.Comments) + len(g.Inline), Login: g.Login, Body: body, At: time.Now()}
	_, thread, inThread := strings.Cut(endpoint, "/comments/")
	if inThread {
		posted.InReplyTo, _ = strconv.Atoi(strings.TrimSuffix(thread, "/replies"))
		if !slices.ContainsFunc(g.Inline, func(c fakeComment) bool { return c.ID == posted.InReplyTo && c.InReplyTo == 0 }) {
			said = "gh: Not Found (HTTP 404)"
		}
	}
	switch {
	case said != "":
		fmt.Fprintln(stderr, said)
		return fakeExit(1)
	case inThread:
		g.Inline = append(g.Inline, posted)
	default:
		g.Comments = append(g.Comments, posted)
	}
	if g.Posted != nil {
		g.Posted()
	}
	return nil
}

// remove is `wt remove [flags] <path>`, which ends in the worktree's path.
func (w *fakeWT) remove(repo string, args []string, stderr io.Writer) error {
	if w.RemoveFails {
		fmt.Fprintln(stderr, "✗ Cannot remove: worktree has changes")
		return fakeExit(1)
	}
	rm := []string{"-C", repo, "worktree", "remove"}
	if slices.Contains(args, "--force") {
		rm = append(rm, "--force")
	}
	if said, err := exec.Command("git", append(rm, args[len(args)-1])...).CombinedOutput(); err != nil {
		stderr.Write(said)
		return fakeExit(1)
	}
	return nil
}

// fakeRex is `rex open` with a URL, as the live view runs it in a Rex pane.
type fakeRex struct {
	Missing bool     // rex isn't installed
	Fails   string   // what rex open says on stderr as it exits non-zero, when it can't open the URL
	Opened  []string // the URLs rex open opened on the Rex client's computer
}

func (r *fakeRex) run(args []string, stderr io.Writer) (bool, error) {
	url, ok := match(args, "open", "--autostart=false", "*")
	switch {
	case !ok:
		return false, nil
	case r.Missing:
		return true, &exec.Error{Name: "rex", Err: exec.ErrNotFound}
	case r.Fails != "":
		fmt.Fprint(stderr, r.Fails)
		return true, fakeExit(1)
	}
	r.Opened = append(r.Opened, url[0])
	return true, nil
}

// fakeTmux is the tmux session the live view runs in.
type fakeTmux struct {
	// SSHConnection is the session's SSH_CONNECTION, which tmux takes from
	// the client that attached last: "" when that client had none.
	SSHConnection string
	// KeepsNone: the session keeps no SSH_CONNECTION, as when its
	// update-environment leaves it out, so show-environment fails.
	KeepsNone bool
}

func (x *fakeTmux) run(args []string, stdout io.Writer) (bool, error) {
	if _, ok := match(args, "show-environment", "SSH_CONNECTION"); !ok {
		return false, nil
	}
	if x.KeepsNone {
		return true, fakeExit(1)
	}
	shown := "-SSH_CONNECTION"
	if x.SSHConnection != "" {
		shown = "SSH_CONNECTION=" + x.SSHConnection
	}
	fmt.Fprintln(stdout, shown)
	return true, nil
}

// fakeCodex is `codex exec` as a review runs it, and `codex login status`.
type fakeCodex struct {
	SignedOut bool
	// Events are the lines `codex exec --json` prints, and Final its final message.
	Events []string
	Final  string
	Exit   int  // `codex exec` exits with this status
	Stalls bool // `codex exec` goes quiet after its events, until crew stops it or a minute passes
	// Then is how each `codex exec` after the first goes, by the fields above. The
	// last of them is how any more go.
	Then []fakeCodex
	// Received is what crew gave each `codex exec`.
	Received []codexReceived
}

// codexReceived is what crew gave one `codex exec`.
type codexReceived struct {
	Prompt string // on its stdin
	Root   string // where it reads
	Schema string // what its final message is held to, or "" for nothing
}

// run is every codex command but the one that starts a review.
func (x *fakeCodex) run(args []string) (bool, error) {
	if _, ok := match(args, "login", "status"); !ok {
		return false, nil
	}
	if x.SignedOut {
		return true, fakeExit(1)
	}
	return true, nil
}

// fakeCodexRun is a running `codex exec`.
type fakeCodexRun struct {
	stopped chan struct{}
	exit    error
	stalls  bool
}

func (r *fakeCodexRun) wait() error {
	if r.stalls {
		// A minute, so a crew that never stops it fails the test instead of
		// hanging it.
		select {
		case <-r.stopped:
		case <-time.After(time.Minute):
		}
		return nil
	}
	return r.exit
}

func (r *fakeCodexRun) kill() { close(r.stopped) }

// start begins a review: Codex prints its events, writes its final message to
// the file `-o` names, and then exits, or goes quiet.
func (x *fakeCodex) start(cmd *exec.Cmd) (running, error) {
	goes := *x
	if n := len(x.Received); n > 0 && len(x.Then) > 0 {
		goes = x.Then[min(n, len(x.Then))-1]
	}
	prompt, _ := io.ReadAll(cmd.Stdin)
	received := codexReceived{Prompt: string(prompt), Root: flagValue(cmd.Args, "-C")}
	if file := flagValue(cmd.Args, "--output-schema"); file != "" {
		schema, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		received.Schema = string(schema)
	}
	x.Received = append(x.Received, received)
	for _, e := range goes.Events {
		fmt.Fprintln(cmd.Stdout, e)
	}
	if out := flagValue(cmd.Args, "-o"); out != "" {
		if err := os.WriteFile(out, []byte(goes.Final), 0o644); err != nil {
			return nil, err
		}
	}
	r := &fakeCodexRun{stopped: make(chan struct{}), stalls: goes.Stalls}
	if goes.Exit != 0 {
		r.exit = fakeExit(goes.Exit)
	}
	return r, nil
}

// brokenListing is a way `claude agents` can leave crew without a listing,
// and what crew says of it (listAgents).
type brokenListing struct {
	name, says        string
	fails, unreadable bool
}

// brokenListings: claude agents fails, or prints what crew can't read.
var brokenListings = []brokenListing{
	{name: "failing", says: "couldn't list the sessions with claude agents: exit status 1", fails: true},
	{name: "unreadable", says: "couldn't read what claude agents listed", unreadable: true},
}

// breaks has claude agents fail in this way from now on.
func (b brokenListing) breaks(f *fakes) {
	f.change(func() { f.claude.ListingFails, f.claude.ListingUnreadable = b.fails, b.unreadable })
}

// sessionsLeftAlone fails the test if crew started, resumed, stopped or
// removed a session.
func (f testCrew) sessionsLeftAlone(t *testing.T) {
	t.Helper()
	f.fakes.mu.Lock()
	defer f.fakes.mu.Unlock()
	for _, cmd := range f.fakes.ran {
		args := strings.Fields(cmd)
		if args[0] == "claude" && (slices.Contains(args, "--bg") || args[1] == "stop" || args[1] == "rm") {
			t.Errorf("crew ran %s", cmd)
		}
	}
}

// oldSession is a front-matter line that gives a task the background session of job w1
// (listsOldSession), which it worked in before crew ran tasks through drivers.
const oldSession = "worker_session: w1-session"

// listsOldSession has claude agents list job w1 alone, in state, with its process
// open or not.
func (f testCrew) listsOldSession(state string, open bool) {
	w := fakeJob{ID: "w1", State: state, SessionID: "w1-session", Open: open}
	if open {
		w.Status = "busy"
	}
	f.fakes.claude.Jobs = []fakeJob{w}
}

// claudeSays has every claude launch print out alone and exit with code.
func (f testCrew) claudeSays(out string, code int) {
	f.fakes.claude.LaunchSays, f.fakes.claude.LaunchExit = out, code
}

// lastPrompt is the prompt of claude's last launch.
func (f testCrew) lastPrompt(t *testing.T) string {
	t.Helper()
	ls := f.fakes.claude.Launches
	if len(ls) == 0 {
		t.Fatal("claude launched nothing")
	}
	last := ls[len(ls)-1]
	return last[len(last)-1]
}

// watchTerminal swaps the process's stdout and stderr for a pipe until the
// function it returns is called, which gives back what was written to either.
func watchTerminal(t *testing.T) func() string {
	t.Helper()
	notParallel(t)
	stdout, stderr := os.Stdout, os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = w, w
	read := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		read <- string(b)
	}()
	return func() string {
		os.Stdout, os.Stderr = stdout, stderr
		w.Close()
		defer r.Close()
		return <-read
	}
}

func lastLog(task Task) string {
	es := task.LogEntries()
	if len(es) == 0 {
		return ""
	}
	return es[len(es)-1].msg
}
