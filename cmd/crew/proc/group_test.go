package proc

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The tests on real processes start this test binary as a helper, to do what
// sh can't do the same way on both systems: start a session of its own (a Mac
// has no setsid command), start a group and exit, and end a group from inside
// it.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == helperArg {
		if err := helper(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const helperArg = "proc-test-helper"

// helper runs one of:
//
//   - session DIR PIDFILE: start a session of its own, change to DIR, write its
//     pid, and sleep;
//   - start NAME DIR PIDFILE: start sh in the group NAME working in DIR, which
//     writes its pid and sleeps, and exit without waiting for it;
//   - end NAME DIR: end the group NAME working in DIR, and fail if End reports
//     anything still running.
func helper(args []string) error {
	switch {
	case len(args) == 3 && args[0] == "session":
		if _, err := syscall.Setsid(); err != nil {
			return err
		}
		if err := os.Chdir(args[1]); err != nil {
			return err
		}
		if err := os.WriteFile(args[2], []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
			return err
		}
		time.Sleep(5 * time.Minute)
		return nil
	case len(args) == 4 && args[0] == "start":
		return Group{Name: args[1], Dir: args[2]}.Command("sh", "-c", `echo $$ > "$1"; exec sleep 300`, "sh", args[3]).Start()
	case len(args) == 3 && args[0] == "end":
		left, err := Group{Name: args[1], Dir: args[2]}.End(5 * time.Second)
		if err == nil && len(left) > 0 {
			err = fmt.Errorf("End left %v running", left)
		}
		return err
	}
	return fmt.Errorf("%s: unknown %q", helperArg, args)
}

// Each case is a line of sh, run in the group's directory, that leaves one
// process running and writes its pid to $pidfile. $helper is this test binary.
var groupCases = []struct{ name, sh string }{
	{"in the background", `sleep 300 & echo $! > "$pidfile"`},
	{"a grandchild", `sh -c 'sleep 300 & echo $! > "$1"; wait' sh "$pidfile" &`},
	{"in a session of its own, in the directory", `"$helper" ` + helperArg + ` session "$PWD" "$pidfile" &`},
	{"in a session of its own, in /", `"$helper" ` + helperArg + ` session / "$pidfile" &`},
	{"with an empty environment, in a session of its own, in the directory", `env -i "$helper" ` + helperArg + ` session "$PWD" "$pidfile" &`},
	{"with an empty environment, in /", `env -i sh -c 'cd /; echo $$ > "$1"; exec sleep 300' sh "$pidfile" &`},
	{"ignoring TERM", `sh -c 'trap "" TERM; echo $$ > "$1"; exec sleep 300' sh "$pidfile" &`},
}

func TestGroupEndsEveryProcessItsCommandStarted(t *testing.T) {
	requireGroups(t)
	g := Group{Name: groupName("cases"), Dir: t.TempDir()}
	pidDir := t.TempDir()
	helperPath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "helper=" + quote(helperPath) + "\n"
	for i, c := range groupCases {
		script += "pidfile=" + quote(filepath.Join(pidDir, strconv.Itoa(i))) + "\n" + c.sh + "\n"
	}
	script += "wait\n"
	cmd := g.Command("sh", "-c", script)
	if out, err := startLogged(cmd); err != nil {
		t.Fatalf("starting the group: %v: %s", err, out)
	}
	t.Cleanup(func() {
		g.End(0)
		cmd.Wait()
	})

	pids := make([]int, len(groupCases))
	for i := range groupCases {
		pids[i] = readPid(t, filepath.Join(pidDir, strconv.Itoa(i)))
		killAtCleanup(t, pids[i])
	}
	running, err := g.Running()
	if err != nil {
		t.Fatalf("listing the group: %v", err)
	}

	left, err := g.End(time.Second)
	if err != nil || len(left) > 0 {
		t.Errorf("End left %v running: %v", left, err)
	}
	for i, c := range groupCases {
		t.Run(c.name, func(t *testing.T) {
			if !slices.Contains(running, pids[i]) {
				t.Errorf("the group's processes %v don't include %d", running, pids[i])
			}
			if !gone(pids[i]) {
				t.Errorf("%d is still running after End: %s", pids[i], psLine(pids[i]))
			}
		})
	}
}

func TestGroupCommandWorksInTheGroupsDirectory(t *testing.T) {
	requireGroups(t)
	g := Group{Name: groupName("dir"), Dir: t.TempDir()}
	out, err := g.Command("pwd", "-P").Output()
	if err != nil {
		t.Fatalf("running pwd in the group: %v", err)
	}
	want, err := filepath.EvalSymlinks(g.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("the group's command worked in %s, want %s", got, want)
	}
}

// A command Contain puts in a group stays in this process's process group, so
// Ctrl-C reaches it as it reaches crew. The group still holds it and what it
// starts, and End stops them, with no directory to look in.
func TestContainedCommandKeepsThisProcesssGroupAndEndsWithTheGroup(t *testing.T) {
	requireGroups(t)
	g := Group{Name: groupName("contained")}
	pidDir := t.TempDir()
	cmd := exec.Command("sh", "-c", `echo $$ > "$1"; sleep 300 & echo $! > "$2"; wait`, "sh",
		filepath.Join(pidDir, "sh"), filepath.Join(pidDir, "sleep"))
	g.Contain(cmd)
	if out, err := startLogged(cmd); err != nil {
		t.Fatalf("starting the contained command: %v: %s", err, out)
	}
	t.Cleanup(func() {
		g.End(0)
		cmd.Wait()
	})
	sh, sleep := readPid(t, filepath.Join(pidDir, "sh")), readPid(t, filepath.Join(pidDir, "sleep"))
	killAtCleanup(t, sleep)

	if pgid, err := syscall.Getpgid(sh); err != nil || pgid != syscall.Getpgrp() {
		t.Errorf("the contained command's process group is %d (%v), want this process's, %d", pgid, err, syscall.Getpgrp())
	}
	running, err := g.Running()
	if err != nil || !slices.Contains(running, sh) || !slices.Contains(running, sleep) {
		t.Errorf("the group's processes are %v (%v), want %d and %d among them", running, err, sh, sleep)
	}
	if left, err := g.End(time.Second); err != nil || len(left) > 0 {
		t.Errorf("End left %v running: %v", left, err)
	}
	if !gone(sleep) {
		t.Errorf("%d is still running after End: %s", sleep, psLine(sleep))
	}
}

func TestGroupEndedByAnotherProcess(t *testing.T) {
	requireGroups(t)
	name, dir := groupName("another"), t.TempDir()
	pidfile := filepath.Join(t.TempDir(), "pid")
	if out, err := exec.Command(os.Args[0], helperArg, "start", name, dir, pidfile).CombinedOutput(); err != nil {
		t.Fatalf("the starter failed: %v: %s", err, out)
	}
	pid := readPid(t, pidfile)
	killAtCleanup(t, pid)

	// Only what the ledger will hold: the group's name and the worktree.
	g := Group{Name: name, Dir: dir}
	if running, err := g.Running(); err != nil || !slices.Contains(running, pid) {
		t.Fatalf("the group's processes are %v (%v), want %d among them", running, err, pid)
	}
	if left, err := g.End(5 * time.Second); err != nil || len(left) > 0 {
		t.Errorf("End left %v running: %v", left, err)
	}
	if !gone(pid) {
		t.Errorf("%d is still running after End: %s", pid, psLine(pid))
	}
	if running, err := g.Running(); err != nil || len(running) > 0 {
		t.Errorf("an ended group still lists %v (%v)", running, err)
	}
}

// The group's command exits on the TERM, and leaves behind a process that
// cleared its environment, left the worktree and ignores the TERM, but starts
// a child when it gets one. On a Mac only the process group they share still
// finds the two of them once the marked command has exited, so End has to
// carry that process group from look to look.
func TestGroupEndKillsWhatOutlivesItsMarkedProcesses(t *testing.T) {
	requireGroups(t)
	g := Group{Name: groupName("outlives"), Dir: t.TempDir()}
	pidDir := t.TempDir()
	survivorPid, childPid := filepath.Join(pidDir, "survivor"), filepath.Join(pidDir, "child")
	const survivor = `cd /; trap 'sleep 300 & echo $! > "$2"' TERM; echo $$ > "$1"; while :; do sleep 0.1; done`
	cmd := g.Command("sh", "-c", `env -i sh -c "$1" sh "$2" "$3" & wait`, "sh", survivor, survivorPid, childPid)
	if out, err := startLogged(cmd); err != nil {
		t.Fatalf("starting the group: %v: %s", err, out)
	}
	t.Cleanup(func() { cmd.Wait() })
	pid := readPid(t, survivorPid)
	killAtCleanup(t, pid)

	left, err := g.End(time.Second)
	if err != nil || len(left) > 0 {
		t.Errorf("End left %v running: %v", left, err)
	}
	child := readPid(t, childPid)
	killAtCleanup(t, child)
	for name, pid := range map[string]int{"the survivor": pid, "its child": child} {
		if !gone(pid) {
			t.Errorf("%s (%d) is still running after End: %s", name, pid, psLine(pid))
		}
	}
}

// An editor works outside the worktree, and its helper, in the editor's
// process group, works in the worktree and ignores TERM. On a Mac the group
// takes the helper, as it takes every background process working in its
// worktree, but never the editor.
func TestGroupEndLeavesAloneTheProcessGroupOfAProcessInItsDirectory(t *testing.T) {
	requireGroups(t)
	g := Group{Name: groupName("editor"), Dir: t.TempDir()}
	pidDir := t.TempDir()
	editorPid, helperPid := filepath.Join(pidDir, "editor"), filepath.Join(pidDir, "helper")
	editor := exec.Command("sh", "-c", `sh -c 'cd "$1"; trap "" TERM; echo $$ > "$2"; exec sleep 300' sh "$1" "$3" &
echo $$ > "$2"; exec sleep 300`, "sh", g.Dir, editorPid, helperPid)
	editor.Dir = t.TempDir()
	editor.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if out, err := startLogged(editor); err != nil {
		t.Fatalf("starting the editor: %v: %s", err, out)
	}
	t.Cleanup(func() { editor.Process.Kill(); editor.Wait() })
	killAtCleanup(t, readPid(t, helperPid))
	readPid(t, editorPid)

	if _, err := g.End(time.Second); err != nil {
		t.Fatalf("End: %v", err)
	}
	if !stillRuns(editor.Process.Pid) {
		t.Errorf("the editor (%d) was ended: %s", editor.Process.Pid, psLine(editor.Process.Pid))
	}
}

// The group's command ends its own group from inside it, as crew would if a
// call ran it. It works in the worktree and, on a Mac, carries the marker. The
// end leaves it, the sh that started it and everything outside the group
// running, a process that only mentions the marker included. It ends the rest:
// a sleep, and a process that cleared its environment and left the worktree,
// which a Mac finds by its process group.
func TestGroupLeavesAloneWhatIsntItsOwn(t *testing.T) {
	requireGroups(t)
	g := Group{Name: groupName("own"), Dir: t.TempDir()}
	pidDir := t.TempDir()
	pidfile := func(name string) string { return filepath.Join(pidDir, name) }

	other := Group{Name: groupName("other"), Dir: t.TempDir()}
	otherGroup := other.Command("sh", "-c", `echo $$ > "$1"; exec sleep 300`, "sh", pidfile("other group"))
	elsewhere := exec.Command("sh", "-c", `echo $$ > "$1"; exec sleep 300`, "sh", pidfile("elsewhere"))
	elsewhere.Dir = t.TempDir()
	elsewhere.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// A shell that names the group in an argument and inside another
	// variable's value, but carries no marker of its own.
	mentions := exec.Command("sh", "-c", `echo $$ > "$1"; while :; do sleep 1; done`, "sh", pidfile("mentions"), marker+"="+g.Name)
	mentions.Env = append(os.Environ(), "NOTE=see "+marker+"="+g.Name)
	mentions.Dir = t.TempDir()
	mentions.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// A shell with a terminal, in the group's worktree: the user's. It starts
	// elsewhere, so only the shell works in the worktree.
	terminal := withTerminal("sh", "-c", `cd "$1"; echo $$ > "$2"; exec sleep 300`, "sh", g.Dir, pidfile("terminal"))
	terminal.Dir = t.TempDir()
	if _, err := terminal.StdinPipe(); err != nil { // script ends when its input does
		t.Fatal(err)
	}
	for _, cmd := range []*exec.Cmd{otherGroup, elsewhere, mentions, terminal} {
		if out, err := startLogged(cmd); err != nil {
			t.Fatalf("starting %v: %v: %s", cmd.Args, err, out)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	}
	t.Cleanup(func() { syscall.Kill(-mentions.Process.Pid, syscall.SIGKILL) })
	t.Cleanup(func() { other.End(0) })
	outside := map[string]int{}
	for _, name := range []string{"other group", "elsewhere", "mentions", "terminal"} {
		outside[name] = readPid(t, pidfile(name))
		killAtCleanup(t, outside[name])
	}

	helperPath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ender := g.Command("sh", "-c", `sleep 300 & echo $! > "$1"
env -i sh -c 'cd /; echo $$ > "$1"; exec sleep 300' sh "$2" &
until [ -s "$2" ]; do sleep 0.1; done
"$3" `+helperArg+` end "$4" "$5"`,
		"sh", pidfile("sibling"), pidfile("cleared"), helperPath, g.Name, g.Dir)
	// A file rather than a pipe, which a process the end missed would hold open.
	out, err := os.Create(filepath.Join(pidDir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	ender.Stdout, ender.Stderr = out, out
	if err := ender.Run(); err != nil {
		said, _ := os.ReadFile(out.Name())
		t.Fatalf("the ender or the sh that started it didn't exit on its own: %v: %s", err, said)
	}
	for _, name := range []string{"sibling", "cleared"} {
		pid := readPid(t, pidfile(name))
		killAtCleanup(t, pid)
		if !gone(pid) {
			t.Errorf("the group's own process %s (%d) is still running: %s", name, pid, psLine(pid))
		}
	}
	for name, pid := range outside {
		if !stillRuns(pid) {
			t.Errorf("the process %s (%d) was ended: %s", name, pid, psLine(pid))
		}
	}
}

func TestEndNamesWhatOutlivesIt(t *testing.T) {
	var sent []syscall.Signal
	record := func(_ []int, sig syscall.Signal) { sent = append(sent, sig) }
	stubborn := machine{hold: func(pids []int) held { return heldPids{pids, record} }}
	running := func() ([]int, error) { return []int{42}, nil }
	left, err := stubborn.end(running, 0)
	if !slices.Equal(left, []int{42}) || err != nil {
		t.Errorf("end = %v, %v; want [42]", left, err)
	}
	if want := []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL}; !slices.Equal(sent, want) {
		t.Errorf("end sent %v, want %v", sent, want)
	}
}

// 1 exits on TERM. 3 started after the group was first listed, so it never got
// the TERM; it gets the KILL.
func TestEndKillsWhatStartedAfterTheTerm(t *testing.T) {
	f := &fakeMachine{live: map[int]bool{1: true, 3: true}}
	listings := 0
	running := func() ([]int, error) {
		if listings++; listings == 1 {
			return []int{1}, nil
		}
		return f.machine().alive([]int{1, 3}), nil
	}
	left, err := f.machine().end(running, 0)
	if len(left) > 0 || err != nil {
		t.Errorf("end = %v, %v; want nothing left", left, err)
	}
	if want := []string{"terminated [1]", "killed [3]"}; !slices.Equal(f.sent, want) {
		t.Errorf("end sent %q, want %q", f.sent, want)
	}
}

// 1 is listed, then exits, and before the TERM a process outside the group
// takes its pid: the group no longer lists 1, so it gets no signal.
func TestEndSignalsNoPidTheGroupNoLongerLists(t *testing.T) {
	f := &fakeMachine{live: map[int]bool{1: true, 2: true}}
	listings := 0
	running := func() ([]int, error) {
		if listings++; listings == 1 {
			return []int{1, 2}, nil
		}
		return f.machine().alive([]int{2}), nil
	}
	if left, err := f.machine().end(running, 0); len(left) > 0 || err != nil {
		t.Errorf("end = %v, %v; want nothing left", left, err)
	}
	if want := []string{"terminated [2]"}; !slices.Equal(f.sent, want) {
		t.Errorf("end sent %q, want %q", f.sent, want)
	}
}

func TestEndFailsWhenItCantList(t *testing.T) {
	unlisted := errors.New("can't list")
	listings := 0
	running := func() ([]int, error) {
		if listings++; listings > 1 {
			return nil, unlisted
		}
		return []int{42}, nil
	}
	f := &fakeMachine{live: map[int]bool{42: true}, ignoresTERM: map[int]bool{42: true}}
	left, err := f.machine().end(running, 0)
	if left != nil || !errors.Is(err, unlisted) {
		t.Errorf("end = %v, %v; want nothing and the listing's error", left, err)
	}
}

func TestInScope(t *testing.T) {
	// 900 is crew, started by 600 and 401, which run in the scope; 700 is a
	// zombie; 1200 started after the machine's processes were listed.
	procs := map[int]process{
		1:   {},
		401: {ppid: 1},
		402: {ppid: 401},
		600: {ppid: 401},
		700: {ppid: 401, zombie: true},
		900: {ppid: 600},
		901: {ppid: 900},
	}
	if got, want := inScope(procs, 900, []int{1200, 402, 401, 600, 700, 900, 901}), []int{402, 901, 1200}; !slices.Equal(got, want) {
		t.Errorf("inScope = %v, want %v", got, want)
	}
}

func TestReadScope(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "user.slice", "a.scope"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "user.slice", "a.scope", "cgroup.procs"), []byte("4242\n4243\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// answers gives the cgroups controlGroup names, one a call.
	answers := func(cgroups ...string) func() (string, error) {
		return func() (string, error) {
			cgroup := cgroups[0]
			cgroups = cgroups[1:]
			return cgroup, nil
		}
	}

	if got, err := readScope(root, answers("/user.slice/a.scope")); !slices.Equal(got, []int{4242, 4243}) || err != nil {
		t.Errorf("a scope = %v, %v; want [4242 4243]", got, err)
	}
	if got, err := readScope(root, answers("")); got != nil || err != nil {
		t.Errorf("a scope that has gone = %v, %v; want none", got, err)
	}
	if got, err := readScope(root, answers("/user.slice/b.scope", "")); got != nil || err != nil {
		t.Errorf("a scope that went once named = %v, %v; want none", got, err)
	}
	if got, err := readScope(root, answers("/user.slice/b.scope", "/user.slice/b.scope")); got != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a cgroup that isn't where cgroup v2 keeps it = %v, %v; want the read's error", got, err)
	}
	unreachable := errors.New("systemd can't be reached")
	if got, err := readScope(root, func() (string, error) { return "", unreachable }); got != nil || !errors.Is(err, unreachable) {
		t.Errorf("an unreachable systemd = %v, %v; want its error", got, err)
	}
}

// TestReadScope owns a cgroup.procs with processes in it.
func TestParseCgroupProcs(t *testing.T) {
	if got := parseCgroupProcs(""); got != nil {
		t.Errorf("an empty cgroup.procs gave %v", got)
	}
}

// A Mac's ps and lsof give a directory with its links resolved, so the group
// looks for that one.
func TestRealDir(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if got := (Group{Dir: link}).realDir(); got != real {
		t.Errorf("realDir of a link = %q, want %q", got, real)
	}
	if got := (Group{Dir: filepath.Join(real, "gone")}).realDir(); got != "" {
		t.Errorf("realDir of a directory that has gone = %q, want none", got)
	}
	if got := (Group{}).realDir(); got != "" {
		t.Errorf("realDir of a group with no directory = %q, want none", got)
	}
}

func groupName(what string) string {
	return fmt.Sprintf("crew-proc-test-%d-%s", os.Getpid(), what)
}

// startLogged starts cmd, keeping what it says on stderr in case it fails.
func startLogged(cmd *exec.Cmd) (*strings.Builder, error) {
	var stderr strings.Builder
	cmd.Stderr = &stderr
	return &stderr, cmd.Start()
}

// readPid waits up to 10 seconds for a process to write its pid to file.
func readPid(t *testing.T, file string) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		b, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			return pid
		}
	}
	t.Fatalf("no pid in %s after 10 seconds", file)
	return 0
}

// gone reports whether ps stops listing pid within 2 seconds, which is long
// enough for an orphan's new parent to reap it.
func gone(pid int) bool {
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if psLine(pid) == "" {
			return true
		}
	}
	return false
}

// stillRuns reports whether ps lists pid, and not as a zombie: a child of the
// test that was ended stays listed as one until the test waits for it.
func stillRuns(pid int) bool {
	f := strings.Fields(psLine(pid))
	return len(f) > 1 && !strings.HasPrefix(f[1], "Z")
}

// psLine is ps's line for pid, from the system's own list, or "" when it
// lists none.
func psLine(pid int) string {
	out, _ := exec.Command("ps", "-o", "pid=,stat=,command=", "-p", strconv.Itoa(pid)).Output()
	return strings.TrimSpace(string(out))
}

// killAtCleanup kills pid when the test ends, so a test that fails leaves
// nothing behind.
func killAtCleanup(t *testing.T, pid int) {
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
