package claude_test

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// An inputReplay replays one call of a recordedCase, to see what input crew
// gives it: it takes whatever crew sends, for the recording to be compared
// with afterwards. It writes the call's recorded output: its first line, then,
// once beforeRest returns, the rest. Then it waits for crew to close its stdin,
// and exits with the recorded call's exit status. A refused call exits once it
// has written its output, as a refusal can beat the prompt: it never waits on
// crew. A test can hold the rest back with beforeRest, to see whether a result
// hangs on when the output is written. Tests of recording also play it in
// claude's place. To replay a Contract check, which reads as it goes, use a
// checkReplay.
type inputReplay struct {
	output  string // the path of the recorded call's output
	exit    int
	refused bool
	// beforeRest, if set, runs once the first line is written.
	beforeRest func()
	standIn
}

func (r *inputReplay) start(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
	output, err := os.ReadFile(r.output)
	if err != nil {
		return nil, nil, err
	}
	// It writes on after start returns, and Start then closes its copy of the
	// output, so it opens its own, as claude has.
	out, err := os.OpenFile(outputOf(cmd), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return nil, nil, err
	}
	var stdin io.WriteCloser = inputReplayRefusedStdin{}
	exit := func() error { return claude.ExitStatus(r.exit) }
	if !r.refused {
		in := inputReplayStdin{make(chan struct{}), &r.standIn}
		stdin, exit = in, func() error { <-in.closed; return exitOf(r.exit) }
	}
	written := make(chan error, 1)
	go func() {
		defer out.Close()
		first := bytes.IndexByte(output, '\n') + 1
		_, err := out.Write(output[:first])
		if err == nil {
			if r.beforeRest != nil {
				r.beforeRest()
			}
			_, err = out.Write(output[first:])
		}
		if !r.refused {
			r.startWaiting()
		}
		written <- err
	}()
	return stdin, func() error {
		if err := <-written; err != nil {
			return err
		}
		return exit()
	}, nil
}

// A standIn keeps the time of a stand-in for claude, which runs no process:
// its time passes only while it waits on crew. It's busy while it writes, it
// waits once it has written all it will until crew closes its input (or for
// good), and it exits once crew closes its input. Steer looks at the output
// once the stand-in waits, and acts on it. A stand-in that still waits after
// that would wait forever, as steer won't act again: longer than any limit.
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
// input. One that's exiting already doesn't wait.
func (s *standIn) startWaiting() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == busy {
		s.state = waiting
		close(s.waits())
	}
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

// A staleness says why a recording isn't current. Its zero value says it is.
type staleness struct {
	why string
	// missing says there's no recording to compare with: it's missing, or can't
	// be read. Any other recording was made by a crew that sent what it holds.
	missing bool
}

// stale says why rc's recording isn't current: it's missing, or what crew
// sends one of rc's calls today isn't what the recording holds. It replays rc's
// calls as record runs them, with the recorded outputs in claude's place, to
// see what crew sends.
func (rc recordedCase) stale(t *testing.T) staleness {
	recorded, unjudged := recordingToJudge(rc.dir)
	switch {
	case unjudged.why != "":
		return unjudged
	case len(recorded) != len(rc.calls):
		return wrongCount(len(recorded), "the case makes", len(rc.calls))
	}
	now, err := rc.run(t.TempDir(), func(i int) player {
		return &inputReplay{output: recorded[i].output, exit: recorded[i].Exit, refused: rc.calls[i].refused}
	})
	// now holds the calls crew started before the replay failed. A message it
	// hadn't sent by then shows as not sent, beside why the replay failed.
	why := firstDifference(recorded[:len(now)], now)
	switch {
	case err != nil && why != "":
		why += fmt.Sprintf("\nReplaying it failed: %v", err)
	case err != nil:
		why = fmt.Sprintf("replaying it failed: %v", err)
	}
	return staleness{why: why}
}

// recordingToJudge is the recording in dir, for a case of either kind to judge
// whether it's current. When there's none to judge, it says why.
func recordingToJudge(dir string) ([]recording, staleness) {
	recorded, err := readRecordings(dir)
	switch {
	case err != nil:
		return nil, staleness{why: fmt.Sprintf("can't be read: %v", err), missing: true}
	case len(recorded) == 0:
		return nil, staleness{why: "has no recording", missing: true}
	}
	return recorded, staleness{}
}

// wrongCount says that a recording holds another number of calls than a case of
// either kind has: has says how the case came by its number.
func wrongCount(held int, has string, calls int) staleness {
	return staleness{why: fmt.Sprintf("the recording holds %d calls, and %s %d", held, has, calls)}
}

// firstDifference says how what crew sent a call this run (now) differs from what
// its recording holds, for the first call that differs: "" when none does.
// now holds a call for each of recorded's, in the same order.
func firstDifference(recorded, now []recording) string {
	for i := range recorded {
		if d := differs(i+1, recorded[i].sent, now[i].sent); d != "" {
			return d
		}
	}
	return ""
}

// asFarAs is recorded, with each call's stdin cut to as many lines as crew sent
// that call this run (now): for a run that stopped early, which didn't send the
// rest.
func asFarAs(recorded, now []recording) []recording {
	cut := slices.Clone(recorded)
	for i := range cut {
		lines := bytes.SplitAfter(cut[i].stdin, []byte("\n"))
		sent := bytes.Count(now[i].stdin, []byte("\n"))
		cut[i].stdin = bytes.Join(lines[:min(sent, len(lines))], nil)
	}
	return cut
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

// differs says how what crew sent call n differs from what it sent the
// recorded one: a command line and messages block each, for each that
// differs, and "" when neither does. It sets aside only what differs on every
// run: the session ID, the scratch directory and the stdin lines' ids. (The
// group name never reaches claude's command line.)
func differs(n int, recorded, now sent) string {
	args := func(r sent) []string {
		var out []string
		for _, a := range r.Args {
			a = strings.ReplaceAll(a, r.Session, "<session>")
			out = append(out, strings.ReplaceAll(a, r.Scratch, "<scratch>"))
		}
		return out
	}
	messages := func(r sent) []string {
		lines := strings.SplitAfter(ids.ReplaceAllString(string(r.stdin), `"$1":"<id>"`), "\n")
		return slices.DeleteFunc(lines, func(l string) bool { return l == "" })
	}
	var blocks []string
	if d := listDiffers(args(recorded), args(now), "dropped"); d != "" {
		blocks = append(blocks, fmt.Sprintf("crew's command line for call %d differs from the recording%s", n, d))
	}
	if d := listDiffers(messages(recorded), messages(now), "not sent"); d != "" {
		blocks = append(blocks, fmt.Sprintf("crew's messages to claude in call %d differ from the recording%s", n, d))
	}
	return strings.Join(blocks, "\n")
}

// listDiffers lists, a line each and indented, what was added to a list of
// strings since it was recorded, what was dropped (as gone says), and what
// changed. It is "" when they're the same.
func listDiffers(recorded, now []string, gone string) string {
	var b strings.Builder
	for _, e := range edits(recorded, now) {
		changes := min(len(e.recorded), len(e.now))
		for i := range changes {
			was, is := where(e.recorded[i], e.now[i])
			fmt.Fprintf(&b, "\n  changed%s:\n    recorded: %s\n         now: %s", after(now, e.at+i), was, is)
		}
		if dropped := e.recorded[changes:]; len(dropped) > 0 {
			fmt.Fprintf(&b, "\n  %s: %s", gone, quoted(dropped))
		}
		if added := e.now[changes:]; len(added) > 0 {
			fmt.Fprintf(&b, "\n  added: %s", quoted(added))
		}
	}
	return b.String()
}

// An edit is what changed in one place of a list: the items recorded held
// there, and the items it holds now, which start at index at.
type edit struct {
	at            int
	recorded, now []string
}

// edits are the places where now differs from recorded, keeping the longest
// run of items the two share.
func edits(recorded, now []string) []edit {
	// shared[i][j] is the length of the longest common subsequence of
	// recorded[i:] and now[j:].
	shared := make([][]int, len(recorded)+1)
	for i := range shared {
		shared[i] = make([]int, len(now)+1)
	}
	for i := len(recorded) - 1; i >= 0; i-- {
		for j := len(now) - 1; j >= 0; j-- {
			if recorded[i] == now[j] {
				shared[i][j] = shared[i+1][j+1] + 1
			} else {
				shared[i][j] = max(shared[i+1][j], shared[i][j+1])
			}
		}
	}
	var out []edit
	var current *edit
	for i, j := 0, 0; i < len(recorded) || j < len(now); {
		switch {
		case i < len(recorded) && j < len(now) && recorded[i] == now[j]:
			current = nil
			i, j = i+1, j+1
			continue
		case current == nil:
			out = append(out, edit{at: j})
			current = &out[len(out)-1]
		}
		if j < len(now) && (i == len(recorded) || shared[i][j+1] >= shared[i+1][j]) {
			current.now = append(current.now, now[j])
			j++
		} else {
			current.recorded = append(current.recorded, recorded[i])
			i++
		}
	}
	return out
}

// after names the flag a changed argument is the value of, as " --flag", or
// "" when it's no value.
func after(now []string, i int) string {
	if i > 0 && strings.HasPrefix(now[i-1], "-") && !strings.HasPrefix(now[i], "-") {
		return " " + now[i-1]
	}
	return ""
}

// shown is how much of a value a change shows beside the first and last
// characters that differ, and where is how it shows the difference between
// two values: both quoted, and for a long value only what differs, with some
// of what's around it.
const shown = 20

func where(recorded, now string) (string, string) {
	if len(recorded) <= 4*shown && len(now) <= 4*shown {
		return strconv.Quote(recorded), strconv.Quote(now)
	}
	start := 0
	for start < min(len(recorded), len(now)) && recorded[start] == now[start] {
		start++
	}
	end := 0
	for end < min(len(recorded), len(now))-start && recorded[len(recorded)-1-end] == now[len(now)-1-end] {
		end++
	}
	around := func(s string) string {
		from, to := max(0, start-shown), min(len(s), len(s)-end+shown)
		part := s[from:to]
		if from > 0 {
			part = "…" + part
		}
		if to < len(s) {
			part += "…"
		}
		return strconv.Quote(part)
	}
	return around(recorded), around(now)
}

// quoted is items, quoted when they aren't plain words and numbers, on a line.
func quoted(items []string) string {
	var out []string
	for _, s := range items {
		if plain.MatchString(s) {
			out = append(out, s)
		} else {
			out = append(out, strconv.Quote(s))
		}
	}
	return strings.Join(out, " ")
}

var plain = regexp.MustCompile(`^[\w./:=@%+,-]+$`)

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
	s.startWaiting()
	if s.overdue(0) {
		t.Error("an exiting stand-in waits again")
	}
}

// An inputReplay waits on crew only once its whole output is written, so steer,
// looking then, sees all of it however late the rest comes.
func TestAnInputReplayWaitsOnceItsWholeOutputIsWritten(t *testing.T) {
	dir := t.TempDir()
	recorded := filepath.Join(dir, "recorded")
	const written = `{"type":"assistant","message":{"content":[]}}` + "\n" +
		`{"type":"result","terminal_reason":"completed"}` + "\n"
	if err := os.WriteFile(recorded, []byte(written), 0o644); err != nil {
		t.Fatal(err)
	}
	output, err := os.Create(filepath.Join(dir, "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	cmd := exec.Command("claude")
	cmd.Stdout = output
	held, release := make(chan struct{}), make(chan struct{})
	r := &inputReplay{output: recorded, beforeRest: func() { close(held); <-release }}
	stdin, wait, err := r.start(cmd, proc.Group{})
	if err != nil {
		t.Fatal(err)
	}
	<-held
	select {
	case <-r.look():
		t.Error("it waits on crew with the rest of its output held back")
	default:
	}
	close(release)
	<-r.look()
	if got, err := os.ReadFile(output.Name()); err != nil || string(got) != written {
		t.Errorf("once it waits, the output holds %q (%v), want %q", got, err, written)
	}
	stdin.Close()
	if err := wait(); err != nil {
		t.Errorf("wait: %v", err)
	}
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
				if differs(i+1, r.sent, changed) == "" {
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
			if differs(i+1, r.sent, unended) == "" {
				t.Errorf("%s call %d: a dropped final newline went unseen", dir, i+1)
			}
			lines := bytes.SplitAfter(r.stdin, []byte("\n"))
			for j := range lines {
				changed := r.sent
				changed.stdin = slices.Concat(slices.Concat(lines[:j]...), []byte(" "), slices.Concat(lines[j:]...))
				if differs(i+1, r.sent, changed) == "" {
					t.Errorf("%s call %d: a change to stdin line %d went unseen", dir, i+1, j+1)
				}
			}
		}
	}
}

// differs quotes each difference in what crew sends a call, and only that,
// where a long value shows only where it changed.
func TestDiffersShowsEachDifferenceAndNothingElse(t *testing.T) {
	sentWith := func(args []string, stdin ...string) sent {
		return sent{call: call{Session: "0000-session", Scratch: "/scratch-dir", Args: args}, stdin: []byte(strings.Join(stdin, ""))}
	}
	schema := `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"string"},"c":{"type":"string"}}}`
	longer := strings.Replace(schema, `"c":{"type":"string"}`, `"c":{"type":"string"},"d":{"type":"integer"}`, 1)
	retyped := strings.Replace(schema, `"object"`, `"array"`, 1)
	line := func(content, uuid string) string {
		return `{"type":"user","message":{"role":"user","content":"` + content + `"}` + uuid + "}\n"
	}
	id := `,"uuid":"c3b0a0ad-9d4c-4b4e-8f6c-0d1a3f2b1e11"`
	base := sentWith([]string{"-p", "--model", "haiku", "--session-id", "0000-session", "--json-schema", schema, "--setting-sources", "project"}, line("p", ""), line("more", id))
	with := func(change func(*sent)) sent {
		now := base
		now.Args = slices.Clone(base.Args)
		change(&now)
		return now
	}
	for _, tc := range []struct {
		name string
		now  sent
		want string
	}{
		{"nothing", base, ""},
		{"a flag added", with(func(s *sent) { s.Args = append(s.Args, "--debug") }),
			"crew's command line for call 2 differs from the recording\n  added: --debug"},
		{"a flag dropped", with(func(s *sent) { s.Args = slices.Delete(s.Args, 7, 9) }),
			"crew's command line for call 2 differs from the recording\n  dropped: --setting-sources project"},
		{"a field added to the schema", with(func(s *sent) { s.Args[6] = longer }),
			"crew's command line for call 2 differs from the recording\n  changed --json-schema:\n" +
				`    recorded: "…c\":{\"type\":\"string\"}}}"` + "\n" +
				`         now: "…c\":{\"type\":\"string\"},\"d\":{\"type\":\"integer\"}}}"`},
		{"the schema's type changed", with(func(s *sent) { s.Args[6] = retyped }),
			"crew's command line for call 2 differs from the recording\n  changed --json-schema:\n" +
				`    recorded: "{\"type\":\"object\",\"properties\":{\"a\":…"` + "\n" +
				`         now: "{\"type\":\"array\",\"properties\":{\"a\":…"`},
		{"a changed prompt", with(func(s *sent) { s.stdin = []byte(line("q", "") + line("more", id)) }),
			"crew's messages to claude in call 2 differ from the recording\n  changed:\n" +
				`    recorded: "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"p\"}}\n"` + "\n" +
				`         now: "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"q\"}}\n"`},
		{"a message never sent", with(func(s *sent) { s.stdin = []byte(line("p", "")) }),
			"crew's messages to claude in call 2 differ from the recording\n  not sent: " + strconv.Quote(line("more", `,"uuid":"<id>"`))},
	} {
		if got := differs(2, base, tc.now); got != tc.want {
			t.Errorf("%s:\ngot:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}
