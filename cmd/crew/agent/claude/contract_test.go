package claude_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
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
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// The Contract's checks (agent.Contract), run against Claude Code's
// implementation. Each check a recording can show is recorded once, live, on
// Haiku, and replayed here: the check runs as it would live, with each call's
// recorded output in claude's place.

// liveOnly are the checks a replay can't show, by their obligations in
// contract/agent/README.md. Each waits on a file or a process that the
// agent's own command makes, and a replay runs no command: they're left to a
// live run by crew doctor.
var liveOnly = []string{"A6", "A8", "A9"}

// obligation is the tag of the Contract's check i: the Contract lists its
// checks in the order of their obligations.
func obligation(i int) string { return fmt.Sprintf("A%d", i+1) }

// contractLimit is how long a check may take while it's recorded, and
// replayLimit while it's replayed.
const (
	contractLimit = 6 * time.Minute
	replayLimit   = 30 * time.Second
)

// A contractCase is one of the Contract's checks, and its recording in dir.
type contractCase struct {
	dir   string
	check agent.Check
	// more are flags each call gets besides the contract's: none, but in a
	// test that other input makes the recording out of date.
	more []string
}

// contractCaseFor is the case of the check whose obligation is o.
func contractCaseFor(t *testing.T, o string) contractCase {
	t.Helper()
	i, err := strconv.Atoi(strings.TrimPrefix(o, "A"))
	if err != nil || i < 1 || i > len(agent.Contract) {
		t.Fatalf("the Contract has no check %s", o)
	}
	return contractCase{dir: "testdata/contract-" + strings.ToLower(o), check: agent.Contract[i-1]}
}

func (cc contractCase) recordingDir() string { return cc.dir }

// config is what the check's agents share: they run claude with run, on
// Haiku, isolated, with the commands the checks' prompts run allowed.
func (cc contractCase) config(run claude.Runner) (claude.Config, error) {
	flags, err := isolated("", "Bash(./hold *)")
	return claude.Config{Run: run, Flags: append(flags, cc.more...), Light: "haiku"}, err
}

// record runs the check with run in claude's place, in a scratch directory,
// and writes each call it started to cc.dir (writeRecording). It writes
// nothing unless the check passes.
func (cc contractCase) record(run claude.Runner) error {
	dir, err := os.MkdirTemp("", "crew-contract-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	var calls []*capture
	config, err := cc.config(func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
		c := &capture{run: run}
		calls = append(calls, c)
		return c.start(cmd, g)
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), contractLimit)
	defer cancel()
	if err := cc.check.Run(ctx, func() agent.Agent { return claude.New(config) }, dir); err != nil {
		return fmt.Errorf("the check failed: %w", err)
	}
	var rs []recording
	for _, c := range calls {
		session := cmp.Or(flagValue(c.args, "--session-id"), flagValue(c.args, "--resume"))
		rs = append(rs, recording{
			sent:   sent{call: call{Session: session, Scratch: c.dir, Args: c.args, Exit: c.exit}, stdin: c.stdin.Bytes()},
			output: c.output,
		})
	}
	return writeRecording(cc.dir, rs)
}

// stale says why cc's recording isn't current: it's missing, or crew sends
// one of the check's calls other input than the recording holds, or starts
// another number of them. It's "" when the recording is current, whether or
// not the replayed check passes.
func (cc contractCase) stale(t *testing.T) string {
	recorded, err := readRecordings(cc.dir)
	switch {
	case err != nil:
		return fmt.Sprintf("can't be read: %v", err)
	case len(recorded) == 0:
		return "has no recording"
	}
	rp := cc.replay(t, recorded)
	now := rp.sent()
	n := min(len(now), len(recorded))
	if why := outOfDate(recorded[:n], now[:n]); why != "" {
		return why
	}
	if rp.starts != len(recorded) {
		return fmt.Sprintf("is out of date: it holds %d calls, and the check started %d", len(recorded), rp.starts)
	}
	return ""
}

// replay runs the check with recorded in claude's place, in a directory of
// t's.
func (cc contractCase) replay(t *testing.T, recorded []recording) *replay {
	t.Helper()
	rp := &replay{recorded: recorded, changed: make(chan struct{}), covered: map[string]int64{}}
	config, err := cc.config(rp.run)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), replayLimit)
	defer cancel()
	rp.err = cc.check.Run(ctx, func() agent.Agent { return reader{claude.New(config), rp} }, t.TempDir())
	return rp
}

// A replay is one of the Contract's checks, run with recorded calls in
// claude's place. A call's output goes into its file half a line at a time,
// and each half only once a read has taken in the half before it: so the
// check reads it as it would a live call's, over many reads, some of them
// ending mid-line. A line that names a message crew sends waits until crew
// sends it, and names it by this run's uuid. Once the call's input closes,
// the rest of its output goes in at once.
type replay struct {
	recorded []recording
	err      error // the check's

	mu      sync.Mutex
	changed chan struct{} // closed, and replaced, at each read and each change to a call's input
	starts  int           // the calls the check has started, the one refused for want of a recording included
	calls   []*replayed
	reads   []read           // every read the check made, in order
	covered map[string]int64 // how much of each output file the reads have found
}

// A read is one the check made of a replayed call's output.
type read struct {
	output       string
	offset, next int64
	size         int64 // how big the file was as the read began: what it had to read
	events       []agent.Event
}

// A replayed call is one call of a replay.
type replayed struct {
	recorded recording
	sent     sent   // what crew sent it this run
	output   string // its output file, this run
	// swaps are this run's values for those the recording holds that differ
	// on every run: the session, the scratch directory and, once crew has sent
	// the message that carries it, each stdin line's id.
	swaps  map[string]string
	lines  int // the whole stdin lines crew has sent
	closed bool
}

// update changes the replay with f, and tells whatever waits on it.
func (rp *replay) update(f func()) {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	f()
	close(rp.changed)
	rp.changed = make(chan struct{})
}

// await waits until done holds, which it asks with the replay locked.
func (rp *replay) await(done func() bool) {
	for {
		rp.mu.Lock()
		if done() {
			rp.mu.Unlock()
			return
		}
		changed := rp.changed
		rp.mu.Unlock()
		<-changed
	}
}

// run starts the check's next call, in place of claude: it delivers the
// recorded call's output, and exits as it did once its input has closed.
func (rp *replay) run(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
	rp.mu.Lock()
	i := rp.starts
	rp.starts++
	rp.mu.Unlock()
	if i >= len(rp.recorded) {
		return nil, nil, fmt.Errorf("the recording holds only %d calls", len(rp.recorded))
	}
	recorded := rp.recorded[i]
	output, err := os.ReadFile(recorded.output)
	if err != nil {
		return nil, nil, err
	}
	// Start closes its own copy of the output file once claude has started.
	name := cmd.Stdout.(*os.File).Name()
	out, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return nil, nil, err
	}
	args := proc.Unwrap(cmd.Args)
	session := cmp.Or(flagValue(args, "--session-id"), flagValue(args, "--resume"))
	c := &replayed{
		recorded: recorded,
		sent:     sent{call: call{Session: session, Scratch: cmd.Dir, Args: args}},
		output:   name,
		swaps:    map[string]string{recorded.Session: session, recorded.Scratch: cmd.Dir},
	}
	rp.update(func() { rp.calls = append(rp.calls, c) })
	delivered := make(chan error, 1)
	go func() {
		defer out.Close()
		delivered <- rp.deliver(c, out, output)
	}()
	return input{rp, c}, func() error {
		if err := <-delivered; err != nil {
			return err
		}
		if recorded.Exit != 0 {
			return claude.ExitStatus(recorded.Exit)
		}
		return nil
	}, nil
}

// deliver writes output, the recorded call's, into out, as replay says, and
// returns once the call's input has closed.
func (rp *replay) deliver(c *replayed, out *os.File, output []byte) error {
	var written int64
	for _, line := range bytes.SplitAfter(output, []byte("\n")) {
		rp.awaitMessage(c, line)
		rp.mu.Lock()
		for was, is := range c.swaps {
			line = bytes.ReplaceAll(line, []byte(was), []byte(is))
		}
		rp.mu.Unlock()
		for _, piece := range [][]byte{line[:len(line)/2], line[len(line)/2:]} {
			if len(piece) == 0 {
				continue
			}
			if _, err := out.Write(piece); err != nil {
				return err
			}
			written += int64(len(piece))
			rp.await(func() bool { return c.closed || rp.covered[c.output] >= written })
		}
	}
	rp.await(func() bool { return c.closed })
	return nil
}

// awaitMessage waits, when line names a message crew hasn't sent yet, until
// crew sends it. It waits no longer once the input closes, or once the check
// reads again, having found nothing new: then crew sends no such message
// now, and the rest of the output goes in as it is.
func (rp *replay) awaitMessage(c *replayed, line []byte) {
	recorded := bytes.SplitAfter(c.recorded.stdin, []byte("\n"))
	rp.mu.Lock()
	reads, waitFor := len(rp.reads), -1
	for k := c.lines; k < len(recorded) && waitFor < 0; k++ {
		for _, id := range ids.FindAllSubmatch(recorded[k], -1) {
			if bytes.Contains(line, id[2]) {
				waitFor = k
			}
		}
	}
	rp.mu.Unlock()
	if waitFor >= 0 {
		rp.await(func() bool { return c.lines > waitFor || c.closed || len(rp.reads) > reads })
	}
}

// sent is what crew sent each call this run, in order.
func (rp *replay) sent() []recording {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	var now []recording
	for _, c := range rp.calls {
		now = append(now, recording{sent: c.sent, output: c.output})
	}
	return now
}

// input is a replayed call's stdin. As each whole line comes in, the ids it
// carries stand in for those of the recorded line in its place.
type input struct {
	rp *replay
	c  *replayed
}

func (in input) Write(b []byte) (int, error) {
	in.rp.update(func() {
		c := in.c
		c.sent.stdin = append(c.sent.stdin, b...)
		sent := bytes.SplitAfter(c.sent.stdin, []byte("\n"))
		recorded := bytes.SplitAfter(c.recorded.stdin, []byte("\n"))
		for ; c.lines < len(sent) && bytes.HasSuffix(sent[c.lines], []byte("\n")); c.lines++ {
			if c.lines >= len(recorded) {
				continue
			}
			was, is := ids.FindAllSubmatch(recorded[c.lines], -1), ids.FindAllSubmatch(sent[c.lines], -1)
			for j := range min(len(was), len(is)) {
				c.swaps[string(was[j][2])] = string(is[j][2])
			}
		}
	})
	return len(b), nil
}

func (in input) Close() error {
	in.rp.update(func() { in.c.closed = true })
	return nil
}

// reader is a replayed check's agent: Claude Code's, whose every read it
// tells the replay of.
type reader struct {
	*claude.Agent
	rp *replay
}

func (a reader) Read(output string, offset int64) ([]agent.Event, int64, error) {
	info, err := os.Stat(output)
	if err != nil {
		return nil, offset, err
	}
	events, next, err := a.Agent.Read(output, offset)
	a.rp.update(func() {
		a.rp.reads = append(a.rp.reads, read{output: output, offset: offset, next: next, size: info.Size(), events: events})
		a.rp.covered[output] = max(a.rp.covered[output], info.Size())
	})
	return events, next, err
}

// Claude Code's implementation keeps each promise of the Contract that a
// recording can show.
func TestClaudeKeepsTheContract(t *testing.T) {
	for _, o := range replayedChecks() {
		t.Run(o, func(t *testing.T) {
			cc := contractCaseFor(t, o)
			rs, err := current(t, cc, *record, startClaude)
			if err != nil {
				t.Fatal(err)
			}
			if err := cc.replay(t, rs).err; err != nil {
				t.Errorf("%s: %v", cc.check.Name, err)
			}
		})
	}
}

// replayedChecks are the checks a recording shows, by their obligations.
func replayedChecks() []string {
	var replayed []string
	for i := range agent.Contract {
		if !slices.Contains(liveOnly, obligation(i)) {
			replayed = append(replayed, obligation(i))
		}
	}
	return replayed
}

// Each check's replay is out of date once crew sends a call other input than
// its recording holds: here, one more flag.
func TestAContractRecordingIsOutOfDateWhenCrewSendsOtherInput(t *testing.T) {
	for _, o := range replayedChecks() {
		t.Run(o, func(t *testing.T) {
			cc := contractCaseFor(t, o)
			cc.more = []string{"--debug"}
			want := "is out of date: crew sends call 1 a different command line"
			if why := cc.stale(t); !strings.HasPrefix(why, want) {
				t.Errorf("got %q, want %q", why, want)
			}
		})
	}
}

// A check whose promise lies in Claude Code's output fails on a recording that
// breaks it.
func TestAContractCheckFailsOnARecordingThatBreaksItsPromise(t *testing.T) {
	for _, tc := range []struct {
		obligation string
		call       int                 // the call whose output breaks it, from 1
		pick       pick                // the lines it changes
		change     func([]byte) []byte // nil drops them
		want       string
	}{
		{"A1", 1, lastTurnEnd, replace(`"costUSD":[0-9.e-]+`, `"costUSD":0`), "the second turn's usage isn't the total of both turns"},
		{"A2", 1, lastTurnEnd, replace(`^\{`, `{"structured_output":{"n":4},`), `a turn whose result can't meet its schema returned {"n":4}`},
		{"A3", 2, lastTurnEnd, replace(`PELICAN`, `PENGUIN`), `not the answer "PELICAN"`},
		{"A4", 1, every("system", "background_tasks_changed"), nil, "no event showed background work"},
		{"A5", 1, every("command_lifecycle", ""), nil, "the turn ended before the message"},
		{"A7", 1, lastTurnEnd, replace(`"finished"`, `"started"`), `not the answer "finished"`},
		{"A13", 1, lastTurnEnd, replace(`No conversation found`, `No session found`), "not ErrCannotResume"},
	} {
		t.Run(tc.obligation, func(t *testing.T) {
			cc := contractCaseFor(t, tc.obligation)
			recorded, err := readRecordings(cc.dir)
			if err != nil || len(recorded) < tc.call {
				t.Fatalf("%s holds no call %d: %v", cc.dir, tc.call, err)
			}
			recorded[tc.call-1].output = changed(t, recorded[tc.call-1].output, tc.pick, tc.change)
			if err := cc.replay(t, recorded).err; err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error saying %q", err, tc.want)
			}
		})
	}
}

// The replays of the checks about reading (A10 to A12) hand a call's output
// to crew over many reads, some of them ending mid-line, as a live call's
// arrives.
func TestAReplayDeliversOutputOverManyReads(t *testing.T) {
	for _, o := range []string{"A10", "A11", "A12"} {
		t.Run(o, func(t *testing.T) {
			rp := replayOf(t, o)
			var found, midLine int
			for _, r := range rp.reads {
				if r.next > r.offset {
					found++
				}
				if r.size > r.next {
					midLine++
				}
			}
			if found < 2 {
				t.Errorf("%d reads found any of the output, not more than one", found)
			}
			if midLine == 0 {
				t.Errorf("none of %d reads ended mid-line", len(rp.reads))
			}
		})
	}
}

// A11's replay writes the line that ends the turn only once crew has read the
// tool call before it.
func TestA11sReplayEndsTheTurnAfterTheToolCallIsRead(t *testing.T) {
	rp := replayOf(t, "A11")
	output, err := os.ReadFile(rp.calls[0].output)
	if err != nil {
		t.Fatal(err)
	}
	var turnEnd int64 // where the line ending the turn starts
	for _, line := range bytes.SplitAfter(output, []byte("\n")) {
		var l claude.Line
		if json.Unmarshal(line, &l) == nil && l.EndsTurn() {
			break
		}
		turnEnd += int64(len(line))
	}
	for _, r := range rp.reads {
		if slices.ContainsFunc(r.events, func(e agent.Event) bool { _, ok := e.(agent.ToolCall); return ok }) {
			if r.size > turnEnd {
				t.Errorf("the tool call was first read from %d bytes of output, which held the turn's end at byte %d", r.size, turnEnd)
			}
			return
		}
	}
	t.Error("no read found a tool call")
}

// replayOf is the replay of the check whose obligation is o, from its
// recording. It fails t unless the check passes.
func replayOf(t *testing.T, o string) *replay {
	t.Helper()
	cc := contractCaseFor(t, o)
	recorded, err := readRecordings(cc.dir)
	if err != nil {
		t.Fatal(err)
	}
	rp := cc.replay(t, recorded)
	if rp.err != nil {
		t.Fatalf("%s: %v", cc.check.Name, rp.err)
	}
	return rp
}

// A pick is which of an output's lines to change, by their places.
type pick func([]claude.Line) []int

// lastTurnEnd picks the line that ends the last turn.
func lastTurnEnd(lines []claude.Line) []int {
	for k := len(lines) - 1; k >= 0; k-- {
		if lines[k].EndsTurn() {
			return []int{k}
		}
	}
	return nil
}

// every picks each line of a type and subtype.
func every(typ, subtype string) pick {
	return func(lines []claude.Line) []int {
		var picked []int
		for k, l := range lines {
			if l.Type == typ && l.Subtype == subtype {
				picked = append(picked, k)
			}
		}
		return picked
	}
}

// replace changes what pattern matches in a line to with.
func replace(pattern, with string) func([]byte) []byte {
	re := regexp.MustCompile(pattern)
	return func(line []byte) []byte { return re.ReplaceAll(line, []byte(with)) }
}

// changed is a copy of the output file, in a directory of t's, with change
// made to each line pick picks. It fails t when pick picks none, or change
// leaves one as it was.
func changed(t *testing.T, output string, pick pick, change func([]byte) []byte) string {
	t.Helper()
	b, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	raw := bytes.SplitAfter(b, []byte("\n"))
	lines := make([]claude.Line, len(raw))
	for k := range raw {
		json.Unmarshal(raw[k], &lines[k]) // stderr reads as no line of any type
	}
	picked := pick(lines)
	if len(picked) == 0 {
		t.Fatalf("%s holds no line to change", output)
	}
	for _, k := range picked {
		was := raw[k]
		if change == nil {
			raw[k] = nil
		} else if raw[k] = change(was); bytes.Equal(raw[k], was) {
			t.Fatalf("the change left line %d of %s as it was", k+1, output)
		}
	}
	copied := filepath.Join(t.TempDir(), filepath.Base(output))
	if err := os.WriteFile(copied, bytes.Join(raw, nil), 0o644); err != nil {
		t.Fatal(err)
	}
	return copied
}
