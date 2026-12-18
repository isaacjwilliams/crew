package claude_test

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// An inputReplay replays one call of a recordedCase, to see what input crew
// gives it: it takes whatever crew sends, for the recording to be compared
// with afterwards. It writes the call's recorded output at once and, once crew
// closes its stdin, exits with the recorded call's exit status. With the output
// written before run returns, steer finds each of its steps' triggers already
// there. A refused call has exited already, as a refusal can beat the prompt.
// Tests of recording also run it in claude's place. To replay a Contract
// check, which reads as it goes, use a checkReplay.
type inputReplay struct {
	output  string // the path of the recorded call's output
	exit    int
	refused bool
}

func (r inputReplay) run(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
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
	stdin := inputReplayStdin{make(chan struct{})}
	return stdin, func() error {
		<-stdin.closed
		return exitOf(r.exit)
	}, nil
}

// exitOf is what Wait gets from a claude that exited with code.
func exitOf(code int) error {
	if code != 0 {
		return claude.ExitStatus(code)
	}
	return nil
}

// inputReplayStdin is the stdin of an inputReplay's call: it takes what crew
// writes, and tells when crew closes it.
type inputReplayStdin struct{ closed chan struct{} }

func (inputReplayStdin) Write(b []byte) (int, error) { return len(b), nil }
func (in inputReplayStdin) Close() error             { close(in.closed); return nil }

// inputReplayRefusedStdin is the stdin of an inputReplay's refused call, which
// has exited already: as a pipe whose reader has gone, it takes nothing, and
// closes.
type inputReplayRefusedStdin struct{}

func (inputReplayRefusedStdin) Write([]byte) (int, error) { return 0, syscall.EPIPE }
func (inputReplayRefusedStdin) Close() error              { return nil }

// A staleness says why a recording isn't current. Its zero value says it is.
type staleness struct {
	why string
	// inDoubt says an out-of-date recording is only one possible cause of why:
	// crew may have misread the output, which recording again wouldn't mend.
	inDoubt bool
}

// stale says why rc's recording isn't current: it's missing, or what crew
// sends one of rc's calls today isn't what the recording holds. It replays rc's
// calls as record runs them, with the recorded outputs in claude's place, to
// see what crew sends. A replay crew can't follow to its end, with nothing sent
// that the recording doesn't hold, leaves that in doubt.
func (rc recordedCase) stale(t *testing.T) staleness {
	recorded, unjudged := recordingToJudge(rc.dir)
	switch {
	case unjudged.why != "":
		return unjudged
	case len(recorded) != len(rc.calls):
		return wrongCount(len(recorded), "the case makes", len(rc.calls))
	}
	// An inputReplay runs no process: closing its input, as a cut does first, is
	// all that ends it.
	rc.limit = cmp.Or(rc.limit, inputReplayLimit)
	now, err := rc.run(t.TempDir(), func(i int) claude.Runner {
		return inputReplay{output: recorded[i].output, exit: recorded[i].Exit, refused: rc.calls[i].refused}.run
	}, func(proc.Group) error { return nil })
	if err == nil {
		return staleness{why: outOfDate(recorded, now)}
	}
	// now holds the calls crew started before the replay failed.
	if why := outOfDateSoFar(recorded[:len(now)], now); why != "" {
		return staleness{why: fmt.Sprintf("%s\nReplaying it failed: %v", why, err)}
	}
	return staleness{why: fmt.Sprintf("failed to replay: %v", err), inDoubt: true}
}

// recordingToJudge is the recording in dir, for a case of either kind to judge
// whether it's current. When there's none to judge, it says why.
func recordingToJudge(dir string) ([]recording, staleness) {
	recorded, err := readRecordings(dir)
	switch {
	case err != nil:
		return nil, staleness{why: fmt.Sprintf("can't be read: %v", err)}
	case len(recorded) == 0:
		return nil, staleness{why: "has no recording"}
	}
	return recorded, staleness{}
}

// wrongCount says that a recording holds another number of calls than a case of
// either kind has: has says how the case came by its number.
func wrongCount(held int, has string, calls int) staleness {
	return staleness{why: fmt.Sprintf("is out of date: it holds %d calls, and %s %d", held, has, calls)}
}

// outOfDate says how what crew sent a call this run (now) differs from what
// its recording holds, for the first call that differs: "" when none does.
// now holds a call for each of recorded's, in the same order.
func outOfDate(recorded, now []recording) string {
	for i := range recorded {
		if d := differs(recorded[i].sent, now[i].sent); d != "" {
			return fmt.Sprintf("is out of date: crew sends call %d a different %s", i+1, d)
		}
	}
	return ""
}

// asFarAs is recorded, with each call's stdin cut to as many lines as crew sent
// that call this run (now).
func asFarAs(recorded, now []recording) []recording {
	cut := slices.Clone(recorded)
	for i := range cut {
		lines := bytes.SplitAfter(cut[i].stdin, []byte("\n"))
		sent := bytes.Count(now[i].stdin, []byte("\n"))
		cut[i].stdin = bytes.Join(lines[:min(sent, len(lines))], nil)
	}
	return cut
}

// outOfDateSoFar is outOfDate for calls crew may not have finished sending: it
// takes no line crew hasn't sent yet as a difference.
func outOfDateSoFar(recorded, now []recording) string {
	return outOfDate(asFarAs(recorded, now), now)
}

// ids are what differs on every run in a stdin line: a message's uuid and an
// interrupt's request_id.
var ids = regexp.MustCompile(`"(uuid|request_id)":"([0-9a-f-]{36})"`)

// idOf is the id a stdin line carries, or nil when it has none.
func idOf(line []byte) []byte {
	if m := ids.FindSubmatch(line); m != nil {
		return m[2]
	}
	return nil
}

// differs says how what crew sent a call differs from what it sent the
// recorded one, setting aside only what differs on every run: the session ID,
// the scratch directory and the stdin lines' ids. (The group name never
// reaches claude's command line.)
func differs(recorded, now sent) string {
	args := func(r sent) []string {
		var out []string
		for _, a := range r.Args {
			a = strings.ReplaceAll(a, r.Session, "<session>")
			out = append(out, strings.ReplaceAll(a, r.Scratch, "<scratch>"))
		}
		return out
	}
	if was, is := args(recorded), args(now); !slices.Equal(is, was) {
		return fmt.Sprintf("command line\n     now: %q\nrecorded: %q", is, was)
	}
	stdin := func(r sent) string { return ids.ReplaceAllString(string(r.stdin), `"$1":"<id>"`) }
	if was, is := stdin(recorded), stdin(now); is != was {
		is, ended := strings.CutSuffix(is, "\n")
		was, _ = strings.CutSuffix(was, "\n")
		switch {
		case is != was:
			return fmt.Sprintf("stdin\n     now: %s\nrecorded: %s", is, was)
		case ended:
			return "stdin: it now ends in a newline"
		default:
			return "stdin: it no longer ends in a newline"
		}
	}
	return ""
}

// What differs sets aside hides no other change to the command line: a change
// to any argument, the session's and the scratch directory's included, is
// seen.
func TestDiffersSeesAChangeToAnyArgument(t *testing.T) {
	for dir, recorded := range everyRecording(t) {
		for i, r := range recorded {
			for j := range r.Args {
				changed := r.sent
				changed.Args = slices.Clone(r.Args)
				changed.Args[j] += "x"
				if differs(r.sent, changed) == "" {
					t.Errorf("%s call %d: a change to argument %d (%q) went unseen", dir, i+1, j, r.Args[j])
				}
			}
		}
	}
}

// What differs sets aside hides no other change to stdin: a change to any of
// its lines is seen, and so is a dropped final newline.
func TestDiffersSeesAChangeToAnyStdinLine(t *testing.T) {
	for dir, recorded := range everyRecording(t) {
		for i, r := range recorded {
			unended := r.sent
			unended.stdin = bytes.TrimSuffix(r.stdin, []byte("\n"))
			if d := differs(r.sent, unended); d != "stdin: it no longer ends in a newline" {
				t.Errorf("%s call %d: a dropped final newline was reported as %q", dir, i+1, d)
			}
			lines := bytes.SplitAfter(r.stdin, []byte("\n"))
			for j := range lines {
				changed := r.sent
				changed.stdin = slices.Concat(slices.Concat(lines[:j]...), []byte(" "), slices.Concat(lines[j:]...))
				if differs(r.sent, changed) == "" {
					t.Errorf("%s call %d: a change to stdin line %d went unseen", dir, i+1, j+1)
				}
			}
		}
	}
}
