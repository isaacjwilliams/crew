package proc

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"syscall"
	"testing"
	"time"
)

// The ps and lsof output here is written from their macOS man pages, not taken
// from a Mac: swap in real output when one is at hand. Processes 401 to 500 and
// 1000 to 1001 are a call's, crew-call-007-c1, which works in the worktree 007,
// and 900 is crew, run from inside it.
const samplePs = `    1     0     1 ??       Ss
  401     1   401 ??       Ss
  402   401   401 ??       S
  500   402   500 ??       Ss
  600     1   600 ??       Ss
  601   600   601 ttys001  S+
  700   401   401 ??       Z
  800     1   800 ??       S
  900   600   900 ??       R
  901   900   900 ??       S
 1000     1  1000 ??       Ss
 1001     1   401 ??       S
 1100     1  1100 ??       Ss
 1200   601  1200 ttys001  S+
 1201   601  1200 ttys001  S+
 1300     1  1300 ??       Ss
`

// The arguments and environment of each process in samplePs that this user
// can read, as sampleProcargs gives them.
var sampleArgs = map[int]struct{ args, env []string }{
	401:  {[]string{"claude", "-p"}, []string{"PATH=/usr/bin", "CREW_CALL=crew-call-007-c1"}},
	402:  {[]string{"npm", "run", "dev"}, []string{"PATH=/usr/bin", "CREW_CALL=crew-call-007-c1"}},
	500:  {[]string{"sleep", "300"}, nil},
	601:  {[]string{"-zsh"}, []string{"TERM=xterm-256color"}},
	800:  {[]string{"sleep", "301"}, []string{"PATH=/usr/bin"}},
	900:  {[]string{"crew", "stop", "007"}, []string{"CREW_CALL=crew-call-007-c1"}},
	901:  {[]string{"git", "status"}, []string{"PATH=/usr/bin"}},
	1000: {[]string{"sleep", "302"}, []string{"CREW_CALL=crew-call-007-c1"}},
	1001: {[]string{"sleep", "303"}, nil},
	1100: {[]string{"sleep", "304"}, []string{"CREW_CALL=crew-call-008-c1"}},
	// A grep for the call's marker, and a pager whose variable holds it.
	1200: {[]string{"grep", "CREW_CALL=crew-call-007-c1"}, []string{"TERM=xterm-256color"}},
	1201: {[]string{"less"}, []string{"NOTE=see CREW_CALL=crew-call-007-c1"}},
	1300: {[]string{"sleep", "305"}, []string{"NOTE=not CREW_CALL=crew-call-007-c1", "CREW_CALL=crew-call-008-c1"}},
}

// sampleProcargs gives sampleArgs as a Mac's kern.procargs2 does, and fails
// for the other processes, as a Mac does for another user's.
func sampleProcargs(pid int) ([]byte, error) {
	a, ok := sampleArgs[pid]
	if !ok {
		return nil, syscall.EINVAL
	}
	return procargs2(a.args, a.env), nil
}

// procargs2 lays out args and env as kern.procargs2 does: the number of
// arguments, the executable's path padded with NULs, the arguments and the
// environment, each ending in a NUL, then an empty entry and the strings the
// system adds for itself.
func procargs2(args, env []string) []byte {
	b := binary.NativeEndian.AppendUint32(nil, uint32(len(args)))
	b = append(b, "/usr/bin/"+args[0]+"\x00\x00\x00"...)
	for _, word := range append(slices.Clone(args), env...) {
		b = append(b, word+"\x00"...)
	}
	return append(b, "\x00executable_path=/usr/bin/"+args[0]+"\x00\x00"...)
}

const sampleLsof = `p1
fcwd
n/
p401
fcwd
n/Users/me/agent-work/acme-app/007
p402
fcwd
n/Users/me/agent-work/acme-app/007/web
p500
fcwd
n/Users/me/agent-work/acme-app/007
p601
fcwd
n/Users/me/agent-work/acme-app/007
p800
fcwd
n/Users/me/agent-work/acme-app/0070
p900
fcwd
n/Users/me/crew
p901
fcwd
n/
p1000
fcwd
n/
p1001
fcwd
n/
p1100
fcwd
n/
p999
fcwd
n/Users/me/agent-work/acme-app/007
`

// sampleProcesses is the samples read as processes() reads a Mac's.
func sampleProcesses() map[int]process {
	procs := parsePs(samplePs)
	addLsofCwds(procs, sampleLsof)
	addCalls(procs, sampleProcargs)
	return procs
}

func TestParsePsLsofAndProcargs(t *testing.T) {
	procs := sampleProcesses()
	call := "crew-call-007-c1"
	want := map[int]process{
		1:    {ppid: 0, pgid: 1, cwd: "/"},
		401:  {ppid: 1, pgid: 401, cwd: "/Users/me/agent-work/acme-app/007", call: call},
		402:  {ppid: 401, pgid: 401, cwd: "/Users/me/agent-work/acme-app/007/web", call: call},
		500:  {ppid: 402, pgid: 500, cwd: "/Users/me/agent-work/acme-app/007"},
		600:  {ppid: 1, pgid: 600},
		601:  {ppid: 600, pgid: 601, cwd: "/Users/me/agent-work/acme-app/007", terminal: true},
		700:  {ppid: 401, pgid: 401, zombie: true},
		800:  {ppid: 1, pgid: 800, cwd: "/Users/me/agent-work/acme-app/0070"},
		900:  {ppid: 600, pgid: 900, cwd: "/Users/me/crew", call: call},
		901:  {ppid: 900, pgid: 900, cwd: "/"},
		1000: {ppid: 1, pgid: 1000, cwd: "/", call: call},
		1001: {ppid: 1, pgid: 401, cwd: "/"},
		1100: {ppid: 1, pgid: 1100, cwd: "/", call: "crew-call-008-c1"},
		// The marker counts only as an entry of its environment of its own.
		1200: {ppid: 601, pgid: 1200, terminal: true},
		1201: {ppid: 601, pgid: 1200, terminal: true},
		1300: {ppid: 1, pgid: 1300, call: "crew-call-008-c1"},
	}
	if !reflect.DeepEqual(procs, want) {
		t.Errorf("got  %+v\nwant %+v", procs, want)
	}
}

// A procargs cut short, or with fewer words than it says it has arguments,
// names no group.
func TestCallInReadsNoGroupFromWhatIsCutShort(t *testing.T) {
	whole := procargs2([]string{"sleep", "300"}, []string{"CREW_CALL=crew-call-007-c1"})
	if got := callIn(whole); got != "crew-call-007-c1" {
		t.Fatalf("callIn of the whole = %q, want crew-call-007-c1", got)
	}
	tooMany := slices.Clone(whole)
	binary.NativeEndian.PutUint32(tooMany, 9)
	for about, procargs := range map[string][]byte{
		"empty":               nil,
		"cut in its count":    whole[:3],
		"cut in its path":     whole[:8],
		"more arguments said": tooMany,
	} {
		if got := callIn(procargs); got != "" {
			t.Errorf("%s: callIn = %q, want none", about, got)
		}
	}
}

func TestProcessesToStop(t *testing.T) {
	procs := sampleProcesses()
	dir := "/Users/me/agent-work/acme-app/007"
	// From outside the worktree: everything in it without a terminal. Not 601 (a
	// terminal), 700 (a zombie), 800 (a directory that only starts the same), or
	// 999 (not listed by ps).
	if got, want := processesToStop(procs, 900, dir), []int{401, 402, 500}; !reflect.DeepEqual(got, want) {
		t.Errorf("from outside: %v, want %v", got, want)
	}
	// crew itself, 500, and the processes that started it, are left alone.
	if got, want := processesToStop(procs, 500, dir), []int(nil); !reflect.DeepEqual(got, want) {
		t.Errorf("from inside: %v, want %v", got, want)
	}
}

func TestTreeListsWhatAProcessStartedDownTheLine(t *testing.T) {
	procs := sampleProcesses()
	// 401 started 402 and 700, and 402 started 500. 700 is a zombie. 1001 is in
	// 401's process group, but 401 didn't start it.
	if got, want := tree(procs, 401), []int{401, 402, 500}; !reflect.DeepEqual(got, want) {
		t.Errorf("tree from 401 = %v, want %v", got, want)
	}
	// 600 started 601 and 900; 601 started 1200 and 1201, and 900 started 901.
	if got, want := tree(procs, 600), []int{600, 601, 900, 1200, 1201, 901}; !reflect.DeepEqual(got, want) {
		t.Errorf("tree from 600 = %v, want %v", got, want)
	}
	// From several, each is listed with what it started, and once only.
	if got, want := tree(procs, 402, 900, 500), []int{402, 900, 500, 901}; !reflect.DeepEqual(got, want) {
		t.Errorf("tree from 402, 900 and 500 = %v, want %v", got, want)
	}
	if got := tree(procs, 999); got != nil {
		t.Errorf("tree from a process that isn't running = %v, want none", got)
	}
}

func TestTreeFindsWhatARealProcessStarted(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 60 & echo $!; wait")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var sleep int
	if _, err := fmt.Fscan(out, &sleep); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Kill([]int{cmd.Process.Pid, sleep}); cmd.Wait() })

	got, err := Tree(cmd.Process.Pid)
	if want := []int{cmd.Process.Pid, sleep}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Tree = %v, %v; want %v", got, err, want)
	}
}

func TestInGroup(t *testing.T) {
	procs := sampleProcesses()
	dir := "/Users/me/agent-work/acme-app/007"
	// 401, 402 and 1000 hold the marker; 1001 is in 401's process group; 500
	// works in the worktree. crew (900) runs inside the call, so 901, in its
	// process group, is the call's too. Not 601 (a terminal), 700 (a zombie),
	// 800 (a directory that only starts the same), 1100 and 1300 (another call's
	// marker), 1200 and 1201 (none of their own), or crew and the processes that
	// started it.
	want := []int{401, 402, 500, 901, 1000, 1001}
	if got, _ := inGroup(procs, 900, "crew-call-007-c1", dir, nil); !slices.Equal(got, want) {
		t.Errorf("with the worktree: %v, want %v", got, want)
	}
	// Once the worktree has gone, the marker and the process group still find
	// the rest.
	want = []int{401, 402, 901, 1000, 1001}
	if got, _ := inGroup(procs, 900, "crew-call-007-c1", "", nil); !slices.Equal(got, want) {
		t.Errorf("without the worktree: %v, want %v", got, want)
	}
}

// A call Contain started runs in crew's own process group, and that process
// group isn't the call's: crew isn't in the call. A process group the call
// starts is the call's, as ever.
func TestInGroupLeavesCrewsProcessGroupOutOfACallItContains(t *testing.T) {
	const call = "crew-limit-1"
	procs := map[int]process{
		900: {ppid: 1, pgid: 900, cwd: "/repo"},               // crew
		901: {ppid: 1, pgid: 900, cwd: "/repo"},               // crew's pipe into less
		902: {ppid: 900, pgid: 900, cwd: "/repo", call: call}, // the call
		903: {ppid: 902, pgid: 903, cwd: "/", call: call},     // in a session of its own
		904: {ppid: 1, pgid: 903, cwd: "/"},                   // in that session, its environment cleared
	}
	if got, want := inGroupOf(procs, call), []int{902, 903, 904}; !slices.Equal(got, want) {
		t.Errorf("the call's processes are %v, want %v", got, want)
	}
}

// inGroupOf is inGroup's first look for crew, 900, with no directory.
func inGroupOf(procs map[int]process, call string) []int {
	got, _ := inGroup(procs, 900, call, "", nil)
	return got
}

// Looks one after another during an end, as End makes them. A process group
// stays the group's once its marked processes have exited, until nothing is
// left in it, whichever of its processes come and go. A process found only in
// the worktree never brings its process group in.
func TestInGroupCarriesItsProcessGroupsFromLookToLook(t *testing.T) {
	const call, dir = "crew-call-007-c1", "/Users/me/agent-work/acme-app/007"
	// 401 is the call's command, and 1001 one of its processes that cleared
	// its environment and left the worktree. 500 is an editor's helper working
	// in the worktree, in the process group of the editor, 600.
	editor := map[int]process{
		600: {ppid: 1, pgid: 600, cwd: "/Applications"},
		500: {ppid: 600, pgid: 600, cwd: dir},
	}
	var pgids map[int]bool
	for _, look := range []struct {
		about string
		procs map[int]process
		want  []int
	}{
		{"at first", map[int]process{
			401:  {ppid: 1, pgid: 401, call: call},
			1001: {ppid: 401, pgid: 401, cwd: "/"},
		}, []int{401, 500, 1001}},
		{"once the marked 401 has exited, and 1001 has started 1002 and exited", map[int]process{
			1002: {ppid: 1, pgid: 401, cwd: "/"},
		}, []int{500, 1002}},
		{"once nothing is left in 401's process group", map[int]process{}, []int{500}},
		{"when a new process takes 401's number", map[int]process{
			401: {ppid: 1, pgid: 401, cwd: "/"},
		}, []int{500}},
	} {
		maps.Copy(look.procs, editor)
		var got []int
		got, pgids = inGroup(look.procs, 900, call, dir, pgids)
		if !slices.Equal(got, look.want) {
			t.Errorf("%s: %v, want %v", look.about, got, look.want)
		}
	}
}

func TestParseProcStat(t *testing.T) {
	for stat, want := range map[string]process{
		"4242 (node) S 4200 4242 4242 0 -1 4194560 1":            {ppid: 4200},
		"4243 (my ) dev server) S 1 4243 4243 34817 4243 0":      {ppid: 1, terminal: true},
		"4244 (sh) Z 4242 4242 4242 0 -1 4227084 0 0 0 0 0 0 0 ": {ppid: 4242, zombie: true},
	} {
		if got, ok := parseProcStat(stat); !ok || got != want {
			t.Errorf("parseProcStat(%q) = %+v, %v; want %+v", stat, got, ok, want)
		}
	}
	if _, ok := parseProcStat("4245 (cut"); ok {
		t.Error("a stat without the fields after the name parsed")
	}
}

// startIgnoringTERM starts a process that ignores TERM, once it has said it
// does, and returns its id. It's ended when the test ends.
func startIgnoringTERM(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sh", "-c", `trap "" TERM; echo ready; exec sleep 60`)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait() // reaps it, so it doesn't stay a zombie
	t.Cleanup(func() { cmd.Process.Kill() })
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("the process didn't say it was ready: %q, %v", line, err)
	}
	return cmd.Process.Pid
}

func TestTermLeavesAProcessThatIgnoresItAndKillEndsIt(t *testing.T) {
	pid := startIgnoringTERM(t)
	grace := 500 * time.Millisecond

	start := time.Now()
	ignored := Term([]int{pid}, grace)
	if !reflect.DeepEqual(ignored, []int{pid}) {
		t.Fatalf("Term returned %v, want [%d]", ignored, pid)
	}
	if took := time.Since(start); took < grace {
		t.Errorf("Term gave up after %v, before its grace of %v", took, grace)
	}
	if left := Kill(ignored); len(left) > 0 {
		t.Errorf("Kill left %v running", left)
	}
}

func TestTermReturnsNothingWhenTheProcessExits(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	t.Cleanup(func() { cmd.Process.Kill() })

	if ignored := Term([]int{cmd.Process.Pid}, 5*time.Second); len(ignored) > 0 {
		t.Errorf("Term returned %v for a process that exits on TERM", ignored)
	}
}

// fakeMachine stands in for the machine in the tests that end processes. live
// is what still runs. A TERM ends what it's sent to unless it's in ignoresTERM;
// a KILL ends what it's sent to. sent is each signal sent, with its pids.
type fakeMachine struct {
	live, ignoresTERM map[int]bool
	sent              []string
}

func (f *fakeMachine) machine() machine {
	return machine{
		signal: func(pids []int, sig syscall.Signal) {
			f.sent = append(f.sent, fmt.Sprint(sig, pids))
			for _, pid := range pids {
				if sig == syscall.SIGKILL || !f.ignoresTERM[pid] {
					delete(f.live, pid)
				}
			}
		},
		alive: func(pids []int) []int {
			return slices.DeleteFunc(slices.Clone(pids), func(pid int) bool { return !f.live[pid] })
		},
	}
}

// 1 exits on TERM, and at the second look another process has taken its pid.
// The wait has seen 1 exit, so it doesn't look at it again, and it's over once
// 2 exits, at the third look, long before its minute is up.
func TestSignalAndWaitNeverLooksAgainAtAPidThatExited(t *testing.T) {
	f := &fakeMachine{live: map[int]bool{1: true, 2: true}, ignoresTERM: map[int]bool{2: true}}
	m := f.machine()
	looks := 0
	alive := m.alive
	m.alive = func(pids []int) []int {
		switch looks++; looks {
		case 2:
			f.live[1] = true // the pid is taken again
		case 3:
			delete(f.live, 2)
		}
		return alive(pids)
	}
	if left := m.signalAndWait([]int{1, 2}, syscall.SIGTERM, time.Minute); len(left) > 0 {
		t.Errorf("signalAndWait = %v, want nothing left", left)
	}
}

// WorkingIn keys what it finds by the directory as given, even when that is a
// symlink, since its caller looks each of its directories up. A directory that
// doesn't exist is left out.
func TestWorkingInKeysByTheDirectoryAsGiven(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "60")
	cmd.Dir = real
	// Its own session, so it has no terminal: a process with one is left alone.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	t.Cleanup(func() { cmd.Process.Kill() })

	in, err := WorkingIn(link, filepath.Join(real, "missing"))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string][]int{link: {cmd.Process.Pid}}; !reflect.DeepEqual(in, want) {
		t.Errorf("WorkingIn = %v, want %v", in, want)
	}
}

// AwaitExit returns once the child exits, whether that's while it waits or
// before, and leaves it for Wait.
func TestAwaitExitLeavesTheChildForItsParentToWaitFor(t *testing.T) {
	for name, script := range map[string]string{
		"exits while awaited": "sleep 0.2; exit 3",
		"exited before":       "exit 3",
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", script)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if name == "exited before" {
				for len(stillRunning([]int{cmd.Process.Pid})) > 0 {
					time.Sleep(10 * time.Millisecond)
				}
			}
			if err := AwaitExit(cmd.Process.Pid); err != nil {
				t.Fatalf("AwaitExit gave %v", err)
			}
			if left := stillRunning([]int{cmd.Process.Pid}); len(left) != 0 {
				t.Errorf("AwaitExit returned while the child ran")
			}
			// Reaped, Wait would fail for want of a child, and not give its exit code.
			if err := cmd.Wait(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 3 {
				t.Errorf("Wait gave %v, want the child's exit 3", err)
			}
		})
	}
}
