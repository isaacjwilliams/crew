package claude_test

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude/recordings"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// An inputReplay replays one call of a recordedCase, to see what input crew
// gives it: it takes whatever crew sends, for the recording to be compared
// with afterwards. It writes the call's recorded output at once and, once crew
// closes its stdin, exits with the recorded call's exit status. With the output
// written before start returns, steer finds each of its steps' triggers already
// there. A refused call has exited already, as a refusal can beat the prompt.
// Tests of recording also play it in claude's place. To replay a Contract
// check, which reads as it goes, use a checkReplay.
type inputReplay struct {
	output  string // the path of the recorded call's output
	exit    int
	refused bool
	standIn
}

func (r *inputReplay) start(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
	output, err := os.ReadFile(r.output)
	if err != nil {
		return nil, nil, err
	}
	if _, err := cmd.Stdout.Write(output); err != nil {
		return nil, nil, err
	}
	if r.refused {
		return inputReplayRefusedStdin{}, func() error { return claude.ExitStatus(r.exit) }, nil
	}
	r.startWaiting()
	stdin := inputReplayStdin{make(chan struct{}), &r.standIn}
	return stdin, func() error {
		<-stdin.closed
		return exitOf(r.exit)
	}, nil
}

// A standIn keeps the time of a stand-in for claude, which runs no process:
// its time passes only while it waits on crew. It's busy until it has written
// its output, then waits on crew (for good, if it never exits), and exits once
// crew closes its input. A refused call never waits: it has exited already.
// Steer looks at the output once the stand-in waits, and acts on it. A
// stand-in that still waits after that would wait forever, as steer won't act
// again: longer than any limit.
type standIn struct {
	mu    sync.Mutex
	state standInState
	// waited is closed once the stand-in waits. It's made when first needed,
	// so that a standIn's zero value is busy.
	waited chan struct{}
}

type standInState int

const (
	busy standInState = iota
	waiting
	exiting
)

// startWaiting says the stand-in has written all it will until crew closes its
// input.
func (s *standIn) startWaiting() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = waiting
	close(s.waits())
}

// stopWaiting says crew has closed the stand-in's input: it's exiting.
func (s *standIn) stopWaiting() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = exiting
}

// waits is the channel closed once the stand-in waits. s.mu must be held.
func (s *standIn) waits() chan struct{} {
	if s.waited == nil {
		s.waited = make(chan struct{})
	}
	return s.waited
}

// look is once the stand-in waits: until then, it may still write. An exiting
// stand-in has nothing more to show, so it's never: steer waits for the exit.
func (s *standIn) look() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == exiting {
		return nil
	}
	return s.waits()
}

func (s *standIn) overdue(time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state == waiting
}

// end ends nothing: a stand-in has no process to end.
func (*standIn) end(proc.Group) error { return nil }

// exitOf is what Wait gets from a claude that exited with code.
func exitOf(code int) error {
	if code != 0 {
		return claude.ExitStatus(code)
	}
	return nil
}

// inputReplayStdin is the stdin of an inputReplay's call: it takes what crew
// writes, and tells when crew closes it.
type inputReplayStdin struct {
	closed  chan struct{}
	standIn *standIn
}

func (inputReplayStdin) Write(b []byte) (int, error) { return len(b), nil }

func (in inputReplayStdin) Close() error {
	in.standIn.stopWaiting()
	close(in.closed)
	return nil
}

// inputReplayRefusedStdin is the stdin of an inputReplay's refused call, which
// has exited already: as a pipe whose reader has gone, it takes nothing, and
// closes.
type inputReplayRefusedStdin struct{}

func (inputReplayRefusedStdin) Write([]byte) (int, error) { return 0, syscall.EPIPE }
func (inputReplayRefusedStdin) Close() error              { return nil }

// stale says why rc's recording isn't current: it's missing, or what crew
// sends one of rc's calls today isn't what the recording holds. It replays rc's
// calls as record runs them, with the recorded outputs in claude's place, to
// see what crew sends.
func (rc recordedCase) stale(t *testing.T) recordings.Staleness {
	recorded, unjudged := recordings.ToJudge(rc.dir)
	switch {
	case unjudged.Why != "":
		return unjudged
	case len(recorded) != len(rc.calls):
		return recordings.WrongCount(len(recorded), "the case makes", len(rc.calls))
	}
	now, err := rc.run(t.TempDir(), func(i int) player {
		return &inputReplay{output: recorded[i].Output, exit: recorded[i].Exit, refused: rc.calls[i].refused}
	})
	// now holds the calls crew started before the replay failed. A message it
	// hadn't sent by then shows as not sent, beside why the replay failed.
	why := recordings.FirstDifference(recorded[:len(now)], now)
	switch {
	case err != nil && why != "":
		why += fmt.Sprintf("\nReplaying it failed: %v", err)
	case err != nil:
		why = fmt.Sprintf("replaying it failed: %v", err)
	}
	return recordings.Staleness{Why: why}
}

// A stand-in's time passes only while it waits on crew: steer looks at its
// output once it waits, and only then is it overdue, whatever the limit. Once
// its input closes, it has nothing more to show, and it's never overdue.
func TestAStandInIsOverdueOnlyWhileItWaits(t *testing.T) {
	var s standIn
	looks := func() bool {
		select {
		case <-s.look():
			return true
		default:
			return false
		}
	}
	if looks() || s.overdue(0) {
		t.Errorf("busy: steer looks %t, overdue %t; want neither", looks(), s.overdue(0))
	}
	s.startWaiting()
	if !looks() || !s.overdue(time.Hour) {
		t.Errorf("waiting: steer looks %t, overdue %t; want both", looks(), s.overdue(time.Hour))
	}
	s.stopWaiting()
	if s.look() != nil || s.overdue(0) {
		t.Errorf("exiting: look %v, overdue %t; want no look and not overdue", s.look(), s.overdue(0))
	}
}
