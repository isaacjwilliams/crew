package claude_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude/recordings"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// The Contract's checks (agent.Contract), run against Claude Code's
// implementation. Each check a recording can show is recorded once, live, on
// Haiku, and replayed here: the check runs as it would live, with each call's
// recorded output in claude's place.

// liveOnly are the checks a replay can't show, by their obligations in
// contract/agent/README.md. Claude Code's implementation passes every other
// check in go test (TestClaudeKeepsTheContract). Each of A6, A8, A9, A16 and
// A19 waits on a file or a process that the agent's own command or file tool
// makes, and a replay runs no command or tool; A17 starts its calls from a
// process of its own, which a replay can't stand in for; and A23 rests on what
// the agent does when it's sent TERM, which a replay just dies of. They're left
// to crew doctor --with-agents, which runs every check live, so no test shows
// that Claude Code passes them.
var liveOnly = []string{"A6", "A8", "A9", "A16", "A17", "A19", "A23"}

// replayedChecks are the checks a replay can show, by their obligations.
func replayedChecks() []string {
	var replayed []string
	for _, check := range agent.Contract {
		if !slices.Contains(liveOnly, check.Obligation) {
			replayed = append(replayed, check.Obligation)
		}
	}
	return replayed
}

// checkRecordLimit is how long a check may take while it's recorded, and
// checkReplayLimit while it's replayed.
const (
	checkRecordLimit = 6 * time.Minute
	checkReplayLimit = 30 * time.Second
)

// A checkCase is one of the checks of Claude Code (claude.Checks), and its
// recording in dir.
type checkCase struct {
	dir   string
	check claude.Check
	// unkept, for a recording of Claude Code that can't keep the check's
	// promise, changes claude's command for each of the check's calls, or the
	// files in its directory, so that it doesn't load or fire what the check
	// gives it. The recording holds what crew sent, as a replay of it compares.
	unkept func(cmd *exec.Cmd)
	// limit is how long a replay of the check may take.
	limit time.Duration
}

// contractCaseFor is the case of the Contract's check whose obligation is o.
func contractCaseFor(t *testing.T, o string) checkCase {
	t.Helper()
	for _, check := range claude.Checks() {
		if check.Obligation == o {
			return checkCase{dir: "testdata/contract-" + strings.ToLower(o), check: check, limit: checkReplayLimit}
		}
	}
	t.Fatalf("the Contract has no check %s", o)
	return checkCase{}
}

// wrapped is impl, with wrap around each agent it makes.
func wrapped(impl agent.Implementation, wrap func(agent.Agent) agent.Agent) agent.Implementation {
	newAgent := impl.New
	impl.New = func() agent.Agent { return wrap(newAgent()) }
	return impl
}

// record runs the check, with run in claude's place, and writes each call it
// started to cc.dir. It writes nothing unless the check passes, or for an
// unkept case, fails.
func (cc checkCase) record(run claude.Runner) error {
	return recordings.Make(cc.dir, func(scratch string) ([]recordings.Call, error) {
		var calls []*capture
		capturing := func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
			files, err := projectFiles(cmd.Dir)
			if err != nil {
				return nil, nil, err
			}
			c := &capture{run: run, files: files}
			if cc.unkept != nil {
				c.run = func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
					cc.unkept(cmd)
					return run(cmd, g)
				}
			}
			calls = append(calls, c)
			return c.start(cmd, g)
		}
		ctx, cancel := context.WithTimeout(context.Background(), checkRecordLimit)
		defer cancel()
		err := cc.check.Run(ctx, cc.check.Implementation(capturing, scratch), scratch)
		switch {
		case err != nil && cc.unkept == nil:
			return nil, fmt.Errorf("the check failed: %w", err)
		case err == nil && cc.unkept != nil:
			return nil, errors.New("the check passed on Claude Code that can't keep its promise")
		}
		var rs []recordings.Call
		for _, c := range calls {
			rs = append(rs, c.recording(sessionOf(c.args), scratch))
		}
		return rs, nil
	})
}

// keeps runs cc's check on its recording, which remake lets it record again
// when it isn't current. Its error is the check's, or says how the recording
// differs from what crew sends and how to record it.
func (cc checkCase) keeps(t *testing.T, remake bool) error {
	recorded, err := recordings.Current(t, pkg, cc.dir, cc.stale(t), func() error { return cc.record(startClaude) }, remake)
	if err != nil {
		return err
	}
	if rp := cc.replay(t, recorded); rp.err != nil {
		return fmt.Errorf("%s: %w", cc.check.Name, rp.err)
	}
	return nil
}

// stale says why cc's recording isn't current: it's missing, or crew sends one
// of the check's calls other input than the recording holds, or the check
// starts another number of calls. It replays the check to see what crew sends.
func (cc checkCase) stale(t *testing.T) recordings.Staleness {
	recorded, unjudged := recordings.ToJudge(cc.dir)
	if unjudged.Why != "" {
		return unjudged
	}
	rp := cc.replay(t, recorded)
	now := rp.sent() // never longer than recorded: run refuses a call the recording lacks
	held := recorded[:len(now)]
	// A check that passed or ran out of time is held to all the input of the
	// calls it started. One that failed on what it read stopped early, so it's
	// held only to what it sent: its failure on that is a promise broken, which
	// recording again wouldn't mend.
	if rp.err != nil && !errors.Is(rp.err, context.DeadlineExceeded) {
		held = asFarAs(held, now)
	}
	if why := recordings.FirstDifference(held, now); why != "" {
		if rp.err != nil {
			why += fmt.Sprintf("\nThe check failed: %v", rp.err)
		}
		return recordings.Staleness{Why: why}
	}
	// Only a check that failed may start fewer calls than the recording holds.
	// One that ran out of time has read all the output of those it started.
	if rp.starts > len(recorded) || rp.err == nil && rp.starts < len(recorded) {
		return recordings.WrongCount(len(recorded), "the check started", rp.starts)
	}
	return recordings.Staleness{}
}

// asFarAs is recorded, with each call's stdin cut to as many lines as crew sent
// that call this run (now): for a run that stopped early, which didn't send the
// rest.
func asFarAs(recorded, now []recordings.Call) []recordings.Call {
	cut := slices.Clone(recorded)
	for i := range cut {
		lines := bytes.SplitAfter(cut[i].Stdin, []byte("\n"))
		sent := bytes.Count(now[i].Stdin, []byte("\n"))
		cut[i].Stdin = bytes.Join(lines[:min(sent, len(lines))], nil)
	}
	return cut
}

// replay runs the check with recorded in claude's place, in a directory of
// t's.
func (cc checkCase) replay(t *testing.T, recorded []recordings.Call) *checkReplay {
	t.Helper()
	rp := &checkReplay{recorded: recorded, reads: map[string][]checkReplayRead{}}
	rp.changed = sync.NewCond(&rp.mu)
	ctx, cancel := context.WithTimeout(context.Background(), cc.limit)
	defer cancel()
	dir := t.TempDir()
	impl := wrapped(cc.check.Implementation(rp.run, dir), func(a agent.Agent) agent.Agent { return checkReplayAgent{a, rp} })
	rp.err = cc.check.Run(ctx, impl, dir)
	return rp
}

// A checkReplay replays the calls of one of the Contract's checks, for the
// check to pass or fail on as it would live. Where an inputReplay writes a
// call's whole output at once, this hands it over as a live call would: half a
// line at a time, each half only once the check has read the half before it. So
// the check reads it over many reads, some of them ending mid-line. A line that
// names a message crew sent waits until crew sends it, and names it by this
// run's id. Once the call's input closes, the rest of its output goes in at
// once.
type checkReplay struct {
	recorded []recordings.Call
	err      error // the check's

	mu      sync.Mutex
	changed *sync.Cond                   // told of each read, and of each change to a call's input
	starts  int                          // the calls the check has started, any the recording doesn't hold included
	calls   []*checkReplayCall           // those the recording holds
	reads   map[string][]checkReplayRead // the check's reads of each output file, in order
}

// A checkReplayRead is a read the check made of a call's output file.
type checkReplayRead struct {
	from, next int64 // where it started, and where the next one starts
	size       int64 // the file's size as it began: past next, when the file ended mid-line
}

// hasRead says whether the check has read output up to size. Ask it with the
// replay locked.
func (rp *checkReplay) hasRead(output string, size int64) bool {
	return slices.ContainsFunc(rp.reads[output], func(r checkReplayRead) bool { return r.size >= size })
}

// A checkReplayCall is one call of a checkReplay.
type checkReplayCall struct {
	recorded recordings.Call
	sent     recordings.Sent // what crew sent it this run
	output   string          // its output file, this run
	// swaps are this run's values for those the recording holds that differ
	// on every run: the session, the scratch directory and, once crew has
	// sent the stdin line that carries it, a message's or an interrupt's id.
	swaps  map[string]string
	lines  int // the whole stdin lines crew has sent
	closed bool
}

// update changes the replay with f, and wakes whatever awaits the change.
func (rp *checkReplay) update(f func()) {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	f()
	rp.changed.Broadcast()
}

// await waits until done holds, which it asks with the replay locked.
func (rp *checkReplay) await(done func() bool) {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	for !done() {
		rp.changed.Wait()
	}
}

// run starts the check's next call, in place of claude: it delivers the
// recorded call's output, and exits as it did once its input has closed.
func (rp *checkReplay) run(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
	var i int
	rp.update(func() { i, rp.starts = rp.starts, rp.starts+1 })
	if i >= len(rp.recorded) {
		return nil, nil, fmt.Errorf("the recording holds only %d calls", len(rp.recorded))
	}
	recorded := rp.recorded[i]
	output, err := os.ReadFile(recorded.Output)
	if err != nil {
		return nil, nil, err
	}
	// Start closes its own copy of the output file once claude has started.
	out, err := os.OpenFile(outputOf(cmd), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return nil, nil, err
	}
	files, err := projectFiles(cmd.Dir)
	if err != nil {
		return nil, nil, err
	}
	args := proc.Unwrap(cmd.Args)
	session := sessionOf(args)
	c := &checkReplayCall{
		recorded: recorded,
		sent:     recordings.Sent{Session: session, Scratch: cmd.Dir, Args: args, Files: files},
		output:   out.Name(),
		swaps:    map[string]string{recorded.Session: session, recorded.Scratch: cmd.Dir},
	}
	rp.update(func() { rp.calls = append(rp.calls, c) })
	delivered := make(chan error, 1)
	go func() {
		defer out.Close()
		delivered <- rp.deliver(c, out, output)
	}()
	return checkReplayStdin{rp, c}, func() error {
		if err := <-delivered; err != nil {
			return err
		}
		return exitOf(recorded.Exit)
	}, nil
}

// projectFiles are the files in dir that Claude Code loads as the project's:
// its .claude, CLAUDE.md and AGENTS.md. Each is given by its path in dir, with
// what it holds (heldIn).
func projectFiles(dir string) (map[string]string, error) {
	var files map[string]string
	for _, loaded := range []string{".claude", "CLAUDE.md", "AGENTS.md"} {
		err := filepath.WalkDir(filepath.Join(dir, loaded), func(path string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || d.IsDir() {
				return err
			}
			held, err := heldIn(path, d)
			if err != nil {
				return err
			}
			if files == nil {
				files = map[string]string{}
			}
			files[strings.TrimPrefix(path, dir+string(filepath.Separator))] = held
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// heldIn is what a recording keeps of the file at path: its content, where a
// link leads, or for a file too long to keep in every recording, its size and
// hash.
func heldIn(path string, d fs.DirEntry) (string, error) {
	if d.Type()&fs.ModeSymlink != 0 {
		to, err := os.Readlink(path)
		return "a link to " + to, err
	}
	b, err := os.ReadFile(path)
	if len(b) > 5000 {
		return fmt.Sprintf("%d bytes, SHA-256 %x", len(b), sha256.Sum256(b)), err
	}
	return string(b), err
}

// deliver writes output, the recorded call's, into out, as replay says, and
// returns once the call's input has closed.
func (rp *checkReplay) deliver(c *checkReplayCall, out *os.File, output []byte) error {
	var written int64
	for _, line := range bytes.SplitAfter(output, []byte("\n")) {
		// A closed input ends each wait: the check is done with the call.
		needs := c.needs(line)
		rp.await(func() bool { return c.lines >= needs || c.closed })
		line = rp.asThisRun(c, line)
		for _, half := range [][]byte{line[:len(line)/2], line[len(line)/2:]} {
			if _, err := out.Write(half); err != nil {
				return err
			}
			written += int64(len(half))
			rp.await(func() bool { return rp.hasRead(c.output, written) || c.closed })
		}
	}
	rp.await(func() bool { return c.closed })
	return nil
}

// asThisRun is line, one of the recorded call's output, with this run's
// values in place of the recorded ones (swaps).
func (rp *checkReplay) asThisRun(c *checkReplayCall, line []byte) []byte {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	for was, is := range c.swaps {
		line = bytes.ReplaceAll(line, []byte(was), []byte(is))
	}
	return line
}

// needs is how many of the recorded call's stdin lines crew must have sent
// before line, one of its output's, can go out: those up to the last whose id
// line names.
func (c *checkReplayCall) needs(line []byte) int {
	needs := 0
	for k, sent := range bytes.SplitAfter(c.recorded.Stdin, []byte("\n")) {
		if id := recordings.IDOf(sent); id != nil && bytes.Contains(line, id) {
			needs = k + 1
		}
	}
	return needs
}

// take adds b to what crew has sent the call. crew sends a call the lines its
// recording holds, in their order, or it differs from the recording. So the id
// of each whole line that has come in stands in, from then on, for that of the
// recorded line in its place.
func (c *checkReplayCall) take(b []byte) {
	c.sent.Stdin = append(c.sent.Stdin, b...)
	sent := bytes.SplitAfter(c.sent.Stdin, []byte("\n"))
	recorded := bytes.SplitAfter(c.recorded.Stdin, []byte("\n"))
	for ; c.lines < len(sent)-1; c.lines++ { // the last is a line still to end
		if c.lines >= len(recorded) {
			continue
		}
		if was, is := recordings.IDOf(recorded[c.lines]), recordings.IDOf(sent[c.lines]); was != nil && is != nil {
			c.swaps[string(was)] = string(is)
		}
	}
}

// sent is what crew sent each call this run, in the order it started them.
func (rp *checkReplay) sent() []recordings.Call {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	var now []recordings.Call
	for _, c := range rp.calls {
		now = append(now, recordings.Call{Sent: c.sent})
	}
	return now
}

// checkReplayStdin is the stdin of a checkReplay's call: it keeps what crew
// writes, and tells the replay of it.
type checkReplayStdin struct {
	rp *checkReplay
	c  *checkReplayCall
}

func (in checkReplayStdin) Write(b []byte) (int, error) {
	in.rp.update(func() { in.c.take(b) })
	return len(b), nil
}

func (in checkReplayStdin) Close() error {
	in.rp.update(func() { in.c.closed = true })
	return nil
}

// checkReplayAgent is the agent of a checkReplay's check: Claude Code's, which
// tells the replay of each read.
type checkReplayAgent struct {
	agent.Agent
	rp *checkReplay
}

func (a checkReplayAgent) Read(spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
	info, err := os.Stat(spec.Output)
	if err != nil {
		return nil, offset, err
	}
	events, next, err := a.Agent.Read(spec, offset)
	a.rp.update(func() {
		a.rp.reads[spec.Output] = append(a.rp.reads[spec.Output], checkReplayRead{from: offset, next: next, size: info.Size()})
	})
	return events, next, err
}

// A check that fails while it's recorded writes nothing: here A2, whose one
// call's claude exits non-zero.
func TestRecordingAFailingCheckWritesNothing(t *testing.T) {
	cc := contractCaseFor(t, "A2")
	recorded := cc.dir
	cc.dir = filepath.Join(t.TempDir(), "c")
	err := cc.record((&inputReplay{output: recorded + "/1.output", exit: 1}).start)
	if err == nil || !strings.HasPrefix(err.Error(), "the check failed: ") {
		t.Errorf("got %v, want the check to fail", err)
	}
	if _, err := os.Stat(cc.dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s was written: %v", cc.dir, err)
	}
}

// Recording a check writes what it sent each of its calls and the files each
// found to load as it started: A18's second call's profile, written after the
// first call started, included. So the new recording is current.
func TestRecordingACheckWritesWhatItSentAndTheFilesEachCallFound(t *testing.T) {
	cc := contractCaseFor(t, "A18")
	recorded := cc.dir
	cc.dir = filepath.Join(t.TempDir(), "c")
	calls := 0
	play := func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
		calls++
		return (&inputReplay{output: fmt.Sprintf("%s/%d.output", recorded, calls)}).start(cmd, g)
	}
	if err := cc.record(play); err != nil {
		t.Fatal(err)
	}
	if why := cc.stale(t).Why; why != "" {
		t.Errorf("the recording %s", why)
	}
}

// Claude Code's implementation keeps each promise of the Contract that a
// replay can show.
func TestClaudeKeepsTheContract(t *testing.T) {
	for _, o := range replayedChecks() {
		t.Run(o, func(t *testing.T) {
			if err := contractCaseFor(t, o).keeps(t, *recordings.Record); err != nil {
				t.Error(err)
			}
		})
	}
}

// A10 and A12 check how crew reads a call's output, but would also pass if they
// found it all there at once. Their replays hand it over as a live call would:
// over many reads, some of them ending mid-line. A11 needs no case here: it fails
// when its output is all there at once.
func TestAContractReplayIsReadInPieces(t *testing.T) {
	for _, o := range []string{"A10", "A12"} {
		t.Run(o, func(t *testing.T) {
			cc := contractCaseFor(t, o)
			recorded, err := recordings.Read(cc.dir)
			if err != nil {
				t.Fatal(err)
			}
			rp := cc.replay(t, recorded)
			if rp.err != nil {
				t.Fatalf("the check failed: %v", rp.err)
			}
			reads := rp.reads[rp.calls[0].output] // each of these checks starts one call
			// carriedOn counts the reads that got whole lines past those an
			// earlier read got, and endedMidLine those that left half a line.
			var carriedOn, endedMidLine int
			for _, r := range reads {
				if r.from > 0 && r.next > r.from {
					carriedOn++
				}
				if r.size > r.next {
					endedMidLine++
				}
			}
			if carriedOn == 0 || endedMidLine == 0 {
				t.Errorf("of %d reads, %d got lines past an earlier read's and %d ended mid-line, want some of each", len(reads), carriedOn, endedMidLine)
			}
		})
	}
}

// Each check's recording differs from what crew sends once crew sends a call
// other input than it holds: here, one more flag.
func TestAContractRecordingDiffersWhenCrewSendsOtherInput(t *testing.T) {
	for _, o := range replayedChecks() {
		t.Run(o, func(t *testing.T) {
			cc := contractCaseFor(t, o)
			cc.check.Options.SafeMode = true
			want := "crew's command line for call 1 differs from the recording\n  added: --safe-mode"
			if why := cc.stale(t).Why; !strings.HasPrefix(why, want) {
				t.Errorf("got %q, want %q", why, want)
			}
		})
	}
}

// A recording that can't be read says what stopped the reading
// (recordings.Read).
func TestAContractRecordingThatCantBeReadSaysWhy(t *testing.T) {
	cc := contractCaseFor(t, "A1")
	cc.dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(cc.dir, "1.json"), []byte("not JSON"), 0o644); err != nil {
		t.Fatal(err)
	}
	if why := cc.stale(t).Why; !strings.HasPrefix(why, "can't be read: "+cc.dir) {
		t.Errorf("got %q, want it to say the recording can't be read, and why", why)
	}
}

// copied is cc with a copy of its recording, in a directory of t's, for a test
// to change.
func (cc checkCase) copied(t *testing.T) checkCase {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(cc.dir)); err != nil {
		t.Fatal(err)
	}
	cc.dir = dir
	return cc
}

// A recording doesn't match when the check starts a call it doesn't hold.
func TestAContractRecordingMismatchesWhenItsCheckStartsAnotherCall(t *testing.T) {
	cc := contractCaseFor(t, "A3").copied(t)
	// A recording's calls end at the first with no .json (recordings.Read).
	if err := os.Remove(filepath.Join(cc.dir, "2.json")); err != nil {
		t.Fatal(err)
	}
	want := "the recording holds 1 calls, and the check started 2"
	if why := cc.stale(t).Why; why != want {
		t.Errorf("got %q, want %q", why, want)
	}
}

// A recording doesn't match when it holds a call the check passes without
// starting.
func TestAContractRecordingMismatchesWhenItsCheckStartsOneCallFewer(t *testing.T) {
	cc := contractCaseFor(t, "A3").copied(t)
	for _, ext := range []string{".json", ".stdin", ".output"} {
		second, err := os.ReadFile(filepath.Join(cc.dir, "2"+ext))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cc.dir, "3"+ext), second, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := "the recording holds 3 calls, and the check started 2"
	if why := cc.stale(t).Why; why != want {
		t.Errorf("got %q, want %q", why, want)
	}
}

// A check that runs out of time short of a message its recording holds says
// which message, and what it waited for. A crew that also sends other input
// than the recording holds says so too.
func TestAContractCheckShortOfAMessageSaysWhichMessageWasNotSent(t *testing.T) {
	cc := contractCaseFor(t, "A5")
	cc.limit = time.Second
	run := cc.check.Run
	cc.check.Run = func(ctx context.Context, impl agent.Implementation, dir string) error {
		return run(ctx, wrapped(impl, func(a agent.Agent) agent.Agent { return silent{a} }), dir)
	}
	const starts = "crew's messages to claude in call 1 differ from the recording\n  not sent: \"{"
	const waited = "\nThe check failed: waited in vain for the message "
	got := cc.stale(t)
	if got.Missing || !strings.HasPrefix(got.Why, starts) || !strings.Contains(got.Why, waited) {
		t.Errorf("got %+v, want it to start %q and say %q", got, starts, waited)
	}

	cc.check.Options.SafeMode = true
	got = cc.stale(t)
	const also = "crew's command line for call 1 differs from the recording\n  added: --safe-mode\ncrew's messages to claude in call 1 differ"
	if got.Missing || !strings.HasPrefix(got.Why, also) {
		t.Errorf("got %+v, want it to start %q", got, also)
	}
}

// silent is an agent whose calls get no message after their first.
type silent struct{ agent.Agent }

func (a silent) Start(spec agent.Spec) (agent.Call, error) {
	call, err := a.Agent.Start(spec)
	return silentCall{call}, err
}

type silentCall struct{ agent.Call }

func (silentCall) Send(string) (string, error) { return "unsent", nil }

// A check that waits in vain on all the output of the calls it started has
// failed, and says what it waited for, but not that its recording differs from
// what crew sends, nor how to record it: here A3's first call never ends its
// turn.
func TestAContractCheckFailsOnARecordingWithoutTheLineItWaitsFor(t *testing.T) {
	cc := contractCaseFor(t, "A3").copied(t)
	cc.limit = time.Second
	alter(t, filepath.Join(cc.dir, "1.output"), lastTurnEnd, drop)
	want := "waited in vain for the turn to end: context deadline exceeded"
	if err := cc.keeps(t, false); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "-record") {
		t.Errorf("got %v, want an error saying %q, and not how to record", err, want)
	}
}

// A check whose promise lies in Claude Code's output fails on a recording that
// breaks it, and says nothing of its recording differing. That holds for
// a promise broken early too (the last two), where the check stops before it
// has sent all the recording holds.
func TestAContractCheckFailsOnARecordingThatBreaksItsPromise(t *testing.T) {
	for _, tc := range []struct {
		obligation string
		call       int // the call whose output breaks it, from 1
		pick       pick
		change     func(line []byte) []byte
		want       string
	}{
		{"A1", 1, lastTurnEnd, replace(`"costUSD":[0-9.e-]+`, `"costUSD":0`), "the second turn's usage isn't the total of both turns"},
		{"A2", 1, lastTurnEnd, replace(`^\{`, `{"structured_output":{"n":4},`), `not ErrNoResult and no result`},
		{"A3", 2, lastTurnEnd, replace(`PELICAN`, `PENGUIN`), `not the answer "PELICAN"`},
		{"A4", 1, every("system", "init"), drop, "no event showed a turn starting before the agent spoke in it"},
		{"A4", 1, every("system", "background_tasks_changed"), drop, "no event showed background work"},
		{"A4", 1, firstBackground, replace(`"run_id":"[^"]*",`, ``), "no event showed an ID for all its background work"},
		{"A5", 1, every("command_lifecycle", ""), drop, "the turn ended before the message"},
		{"A7", 1, lastTurnEnd, replace(`"finished"`, `"started"`), `not the answer "finished"`},
		{"A22", 1, notices, drop, "no turn told the agent that its background work"},
		{"A13", 1, lastTurnEnd, replace(`No conversation found`, `No session found`), "not ErrCannotResume"},
		{"A14", 1, lastTurnEnd, replace(`"result":"otter"`, `"result":"badger"`), `the message "badger"`},
		{"A15", 2, diagnostics, drop, "gave no diagnostic of why"},
		{"A21", 1, lastTurnEnd, replace(`"terminal_reason":"api_error"(.*)"is_error":true`, `"terminal_reason":"completed"$1"is_error":false`), "couldn't meet its schema, not as a failure"},
		{"A21", 1, lastTurnEnd, replace(`\(crew-no-such-model\)`, `(that model)`), "doesn't name crew-no-such-model"},
		{"A20", 1, lastTurnEnd, replace(`"claude-haiku-5-5"`, `"claude-sonnet-5-5"`), "spent nothing under a name that starts with claude-haiku-"},
		{"A1", 1, every("result", "success"), replace(`"answer":"\w+"`, `"answer":"no"`), `not the answer "ok"`},
		{"A3", 1, lastTurnEnd, replace(`"answer":"ok"`, `"answer":"no"`), `not the answer "ok"`},
	} {
		t.Run(tc.obligation+": "+tc.want, func(t *testing.T) {
			cc := contractCaseFor(t, tc.obligation).copied(t)
			alter(t, filepath.Join(cc.dir, fmt.Sprint(tc.call)+".output"), tc.pick, tc.change)
			if err := cc.keeps(t, false); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error saying %q", err, tc.want)
			}
		})
	}
}

// A20 holds on whichever Haiku Claude Code's haiku runs: a newer one than the
// recording's keeps its spend under its own full name.
func TestTheModelCheckPassesOnANewerHaiku(t *testing.T) {
	cc := contractCaseFor(t, "A20").copied(t)
	alter(t, filepath.Join(cc.dir, "1.output"), lastTurnEnd, replace(`"claude-haiku-5-5"`, `"claude-haiku-6-0"`))
	if err := cc.keeps(t, false); err != nil {
		t.Errorf("A20 failed on a call that ran on a newer Haiku: %v", err)
	}
}

// A pick is which of an output's lines to change, by their places.
type pick func([]claude.Line) []int

// lastTurnEnd picks the line that ends the last turn.
func lastTurnEnd(lines []claude.Line) []int {
	for k := len(lines) - 1; k >= 0; k-- {
		if lines[k].Returns() {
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

// firstBackground picks the line where background work first shows.
func firstBackground(lines []claude.Line) []int {
	return every("system", "background_tasks_changed")(lines)[:1]
}

// notices picks each line that tells the agent of background work's end.
func notices(lines []claude.Line) []int {
	var picked []int
	for k, l := range lines {
		if l.Origin.Kind == "task-notification" {
			picked = append(picked, k)
		}
	}
	return picked
}

// diagnostics picks each line that isn't Claude Code's JSON.
func diagnostics(lines []claude.Line) []int {
	var picked []int
	for k, l := range lines {
		if l.Type == "" {
			picked = append(picked, k)
		}
	}
	return picked
}

// replace changes what pattern matches in a line to with.
func replace(pattern, with string) func([]byte) []byte {
	re := regexp.MustCompile(pattern)
	return func(line []byte) []byte { return re.ReplaceAll(line, []byte(with)) }
}

// drop changes a line to nothing.
func drop([]byte) []byte { return nil }

// alter makes change to each line of the output file that pick picks. It
// fails t when pick picks none, or change leaves one as it was.
func alter(t *testing.T, output string, pick pick, change func([]byte) []byte) {
	t.Helper()
	b, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	raw := bytes.SplitAfter(b, []byte("\n"))
	lines, _, err := claude.ReadLines(output, 0) // lines[k] is raw[k]: only raw has what follows the last newline
	if err != nil {
		t.Fatal(err)
	}
	picked := pick(lines)
	if len(picked) == 0 {
		t.Fatalf("%s holds no line to change", output)
	}
	for _, k := range picked {
		was := raw[k]
		if raw[k] = change(was); bytes.Equal(raw[k], was) {
			t.Fatalf("the change left line %d of %s as it was", k+1, output)
		}
	}
	if err := os.WriteFile(output, bytes.Join(raw, nil), 0o644); err != nil {
		t.Fatal(err)
	}
}
