package proc

import (
	"reflect"
	"testing"
)

// The ps and lsof output here is written from their macOS man pages, not taken
// from a Mac: swap in real output when one is at hand. Processes 401 to 500 and
// 1000 to 1001 are a call's, crew-call-007-c1, which works in the worktree 007,
// and 900 is crew, run from inside it.
const samplePs = `    1     0     1 ??       Ss   /sbin/launchd
  401     1   401 ??       Ss   claude -p PATH=/usr/bin CREW_CALL=crew-call-007-c1
  402   401   401 ??       S    npm run dev PATH=/usr/bin CREW_CALL=crew-call-007-c1
  500   402   500 ??       Ss   sleep 300
  600     1   600 ??       Ss   login -pf me
  601   600   601 ttys001  S+   -zsh TERM=xterm-256color
  700   401   401 ??       Z    <defunct>
  800     1   800 ??       S    sleep 301
  900   600   900 ??       R    crew stop 007 CREW_CALL=crew-call-007-c1
  901   900   900 ??       S    git status
 1000     1  1000 ??       Ss   sleep 302 CREW_CALL=crew-call-007-c1
 1001     1   401 ??       S    sleep 303
 1100     1  1100 ??       Ss   sleep 304 CREW_CALL=crew-call-008-c1
`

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

func TestParsePsAndLsof(t *testing.T) {
	procs := parsePs(samplePs)
	addLsofCwds(procs, sampleLsof)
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
	}
	if !reflect.DeepEqual(procs, want) {
		t.Errorf("got  %+v\nwant %+v", procs, want)
	}
}

func TestProcessesToStop(t *testing.T) {
	procs := parsePs(samplePs)
	addLsofCwds(procs, sampleLsof)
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

func TestInGroup(t *testing.T) {
	procs := parsePs(samplePs)
	addLsofCwds(procs, sampleLsof)
	dir := "/Users/me/agent-work/acme-app/007"
	// 401, 402 and 1000 hold the marker; 1001 is in 401's process group; 500
	// works in the worktree. Not 601 (a terminal), 700 (a zombie), 800 (a
	// directory that only starts the same), 1100 (another call's marker), or
	// crew (900), the processes that started it, and its process group (901).
	if got, want := inGroup(procs, 900, "crew-call-007-c1", dir), []int{401, 402, 500, 1000, 1001}; !reflect.DeepEqual(got, want) {
		t.Errorf("with the worktree: %v, want %v", got, want)
	}
	// Once the worktree has gone, the marker and the process group still find
	// the rest.
	if got, want := inGroup(procs, 900, "crew-call-007-c1", ""), []int{401, 402, 1000, 1001}; !reflect.DeepEqual(got, want) {
		t.Errorf("without the worktree: %v, want %v", got, want)
	}
}

func TestParseProcStat(t *testing.T) {
	for stat, want := range map[string]process{
		"4242 (node) S 4200 4242 4242 0 -1 4194560 1":            {ppid: 4200, pgid: 4242},
		"4243 (my ) dev server) S 1 4243 4243 34817 4243 0":      {ppid: 1, pgid: 4243, terminal: true},
		"4244 (sh) Z 4242 4200 4242 0 -1 4227084 0 0 0 0 0 0 0 ": {ppid: 4242, pgid: 4200, zombie: true},
	} {
		if got, ok := parseProcStat(stat); !ok || got != want {
			t.Errorf("parseProcStat(%q) = %+v, %v; want %+v", stat, got, ok, want)
		}
	}
	if _, ok := parseProcStat("4245 (cut"); ok {
		t.Error("a stat without the fields after the name parsed")
	}
}
