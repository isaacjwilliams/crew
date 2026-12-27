package proc

import (
	"errors"
	"fmt"
	"slices"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// timedGroup stands in for a group on a system that takes time to look at it.
// A look reports what ran when it began, however long it takes. Processes
// start at the moments a test sets, and pids are theirs to reuse. fakeMachine
// can't stand in here: it takes no time, so nothing happens during a look.
type timedGroup struct {
	t        *testing.T
	lookTime time.Duration
	procs    []*timedProc
	looks    int
	onLook   func(look int) // as each look begins, counting from 1
	onTERM   func()
	failing  int // the look that fails, if any
	sent     []string
}

// timedProc is one process: of the group, unless it's an outsider.
type timedProc struct {
	pid         int
	born, gone  time.Time // gone is zero while nothing has ended it
	outsider    bool
	ignoresTERM bool
	ignoresKILL bool
	lingers     time.Duration // how long it takes to go after a KILL
}

func (p *timedProc) runsAt(at time.Time) bool {
	return !p.born.After(at) && (p.gone.IsZero() || p.gone.After(at))
}

// start adds p to the machine, born after from now.
func (g *timedGroup) start(after time.Duration, p timedProc) {
	p.born = time.Now().Add(after)
	g.procs = append(g.procs, &p)
}

// running is the group's processes running at at.
func (g *timedGroup) running(at time.Time) []int {
	var pids []int
	for _, p := range g.procs {
		if !p.outsider && p.runsAt(at) {
			pids = append(pids, p.pid)
		}
	}
	slices.Sort(pids)
	return pids
}

var errLook = errors.New("can't list")

func (g *timedGroup) list() ([]int, error) {
	g.looks++
	began := time.Now()
	if g.onLook != nil {
		g.onLook(g.looks)
	}
	pids := g.running(began)
	time.Sleep(g.lookTime)
	if g.looks == g.failing {
		return nil, errLook
	}
	return pids, nil
}

func (g *timedGroup) signal(pids []int, sig syscall.Signal) {
	g.sent = append(g.sent, fmt.Sprint(sig, pids))
	now := time.Now()
	for _, p := range g.procs {
		if !slices.Contains(pids, p.pid) || !p.runsAt(now) {
			continue
		}
		switch {
		case p.outsider:
			g.t.Errorf("%v was sent to %d, which isn't the group's", sig, p.pid)
		case sig == syscall.SIGTERM && !p.ignoresTERM:
			p.gone = now
		case sig == syscall.SIGKILL && !p.ignoresKILL && p.gone.IsZero():
			p.gone = now.Add(p.lingers)
		}
	}
	if sig == syscall.SIGTERM && g.onTERM != nil {
		g.onTERM()
	}
}

// end ends the group with a grace of a second, and says what happened: the
// signals sent, what End returned, what still runs, and what it took.
func (g *timedGroup) end() (string, error) {
	began := time.Now()
	left, err := machine{signal: g.signal}.end(g.list, time.Second)
	took := time.Since(began)
	return fmt.Sprintf("%q left %v, running %v, %d looks in %v", g.sent, left, g.running(time.Now()), g.looks, took), err
}

// Looks that are quick, and looks that take longer than the grace and than the
// second End gives a KILL.
const quickLook, slowLook = 10 * time.Millisecond, 1500 * time.Millisecond

// stubborn is a process that only a KILL ends.
func stubborn(pid int) timedProc { return timedProc{pid: pid, ignoresTERM: true} }

// neverGoes is a group of one process that no signal ends.
func neverGoes(g *timedGroup) {
	p := stubborn(1)
	p.ignoresKILL = true
	g.start(0, p)
}

// Each case sets up a group: the processes it holds, and when others start.
// What End does with it is given for quick looks and for slow ones, with the
// looks it took and the time, since both are bounded. A stubborn group, say:
//
//   - quick: TERM, a second of looks 250ms apart, KILL, one more look;
//   - slow: a look, TERM, a look that outlasts the grace, KILL, one more look,
//     each 1.5s.
var endCases = []struct {
	name        string
	group       func(g *timedGroup)
	quick, slow string
}{
	{
		name:  "a group that empties on the TERM",
		group: func(g *timedGroup) { g.start(0, timedProc{pid: 1}) },
		quick: `["terminated [1]"] left [], running [], 2 looks in 20ms`,
		slow:  `["terminated [1]"] left [], running [], 2 looks in 3s`,
	},
	{
		name:  "a group that empties on the KILL",
		group: func(g *timedGroup) { g.start(0, stubborn(1)) },
		quick: `["terminated [1]" "killed [1]"] left [], running [], 7 looks in 1.07s`,
		slow:  `["terminated [1]" "killed [1]"] left [], running [], 3 looks in 4.5s`,
	},
	{
		name: "a child before the TERM",
		group: func(g *timedGroup) {
			g.start(0, stubborn(1))
			g.onLook = func(look int) {
				if look == 1 {
					g.start(time.Millisecond, stubborn(2))
				}
			}
		},
		quick: `["terminated [1]" "killed [1 2]"] left [], running [], 7 looks in 1.07s`,
		slow:  `["terminated [1]" "killed [1 2]"] left [], running [], 3 looks in 4.5s`,
	},
	{
		name: "a child on the TERM",
		group: func(g *timedGroup) {
			g.start(0, stubborn(1))
			g.onTERM = func() { g.start(0, timedProc{pid: 2}) }
		},
		quick: `["terminated [1]" "killed [1 2]"] left [], running [], 7 looks in 1.07s`,
		slow:  `["terminated [1]" "killed [1 2]"] left [], running [], 3 looks in 4.5s`,
	},
	{
		name: "a child during the grace",
		group: func(g *timedGroup) {
			g.start(0, stubborn(1))
			g.start(500*time.Millisecond, stubborn(2))
		},
		quick: `["terminated [1]" "killed [1 2]"] left [], running [], 7 looks in 1.07s`,
		slow:  `["terminated [1]" "killed [1 2]"] left [], running [], 3 looks in 4.5s`,
	},
	{
		// The second look is the first of the grace. With slow looks it's also the
		// one the KILL goes by.
		name: "a child once the second look has begun",
		group: func(g *timedGroup) {
			g.start(0, stubborn(1))
			g.onLook = func(look int) {
				if look == 2 {
					g.start(time.Millisecond, stubborn(2))
				}
			}
		},
		quick: `["terminated [1]" "killed [1 2]"] left [], running [], 7 looks in 1.07s`,
		slow:  `["terminated [1]" "killed [1]" "killed [2]"] left [], running [], 4 looks in 6.25s`,
	},
	{
		// The sixth look is the last of the grace when looks are quick.
		name: "a child once the sixth look has begun",
		group: func(g *timedGroup) {
			g.start(0, stubborn(1))
			g.onLook = func(look int) {
				if look == 6 {
					g.start(time.Millisecond, stubborn(2))
				}
			}
		},
		quick: `["terminated [1]" "killed [1]" "killed [2]"] left [], running [], 8 looks in 1.33s`,
		slow:  `["terminated [1]" "killed [1]"] left [], running [], 3 looks in 4.5s`,
	},
	{
		name: "a child, then its child, each once a look has begun",
		group: func(g *timedGroup) {
			g.start(0, stubborn(1))
			g.onLook = func(look int) {
				if look == 2 || look == 3 {
					g.start(time.Millisecond, stubborn(look))
				}
			}
		},
		quick: `["terminated [1]" "killed [1 2 3]"] left [], running [], 7 looks in 1.07s`,
		slow:  `["terminated [1]" "killed [1]" "killed [2]" "killed [3]"] left [], running [], 5 looks in 8s`,
	},
	{
		name: "a process that goes a moment after its KILL",
		group: func(g *timedGroup) {
			p := stubborn(1)
			p.lingers = 5 * time.Millisecond
			g.start(0, p)
		},
		quick: `["terminated [1]" "killed [1]"] left [], running [], 8 looks in 1.33s`,
		slow:  `["terminated [1]" "killed [1]"] left [], running [], 4 looks in 6.25s`,
	},
	{
		name:  "a process that never goes",
		group: neverGoes,
		quick: `["terminated [1]" "killed [1]"] left [1], running [1], 11 looks in 2.11s`,
		slow:  `["terminated [1]" "killed [1]"] left [1], running [1], 5 looks in 8s`,
	},
	{
		name: "a new process at every look",
		group: func(g *timedGroup) {
			g.start(0, stubborn(1))
			g.onLook = func(look int) { g.start(time.Millisecond, stubborn(look+1)) }
		},
		quick: `["terminated [1]" "killed [1 2 3 4 5 6]" "killed [7]" "killed [8]" "killed [9]" "killed [10]"] left [11], running [11 12], 11 looks in 2.11s`,
		slow:  `["terminated [1]" "killed [1 2]" "killed [3]" "killed [4]"] left [5], running [5 6], 5 looks in 8s`,
	},
	{
		// 2 exits on the TERM, and an outsider takes its pid.
		name: "an outsider with a pid the group gave up",
		group: func(g *timedGroup) {
			g.start(0, stubborn(1))
			g.start(0, timedProc{pid: 2})
			g.onTERM = func() { g.start(time.Millisecond, timedProc{pid: 2, outsider: true}) }
		},
		quick: `["terminated [1 2]" "killed [1]"] left [], running [], 7 looks in 1.07s`,
		slow:  `["terminated [1 2]" "killed [1]"] left [], running [], 3 looks in 4.5s`,
	},
}

func TestEndAGroupThatTakesTimeToLookAt(t *testing.T) {
	for _, c := range endCases {
		for lookTime, want := range map[time.Duration]string{quickLook: c.quick, slowLook: c.slow} {
			t.Run(fmt.Sprintf("%s, %v looks", c.name, lookTime), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					g := &timedGroup{t: t, lookTime: lookTime}
					c.group(g)
					if got, err := g.end(); err != nil || got != want {
						t.Errorf("end: %v\n got %s\nwant %s", err, got, want)
					}
				})
			})
		}
	}
}

// Every look End makes of a group that never goes fails in turn.
func TestEndFailsWhenAnyLookFails(t *testing.T) {
	for lookTime, total := range map[time.Duration]int{quickLook: 11, slowLook: 5} {
		for failing := 1; failing <= total; failing++ {
			t.Run(fmt.Sprintf("look %d, %v looks", failing, lookTime), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					g := &timedGroup{t: t, lookTime: lookTime, failing: failing}
					neverGoes(g)
					left, err := machine{signal: g.signal}.end(g.list, time.Second)
					if left != nil || !errors.Is(err, errLook) || g.looks != failing {
						t.Errorf("end = %v, %v after %d looks; want nothing and the look's error", left, err, g.looks)
					}
				})
			})
		}
	}
}
