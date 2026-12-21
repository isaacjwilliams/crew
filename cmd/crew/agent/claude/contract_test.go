package claude_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// The Contract's checks (agent.Contract), run against Claude Code's
// implementation. Each check a recording can show is recorded once, live, on
// Haiku, and replayed here: the check runs as it would live, with each call's
// recorded output in claude's place.

// liveOnly are the checks a replay can't show, by their obligations in
// contract/agent/README.md. Claude Code's implementation passes every other
// check in go test (TestClaudeKeepsTheContract). Each of A6, A8, A9 and A16
// waits on a file or a process that the agent's own command makes, and a replay
// runs no command; A17 starts its calls from a process of its own, which a
// replay can't stand in for. TestClaudeKeepsTheLiveContract runs them live,
// under -live alone.
var liveOnly = []string{"A6", "A8", "A9", "A16", "A17"}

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

// checkLiveLimit is how long a check may take against real Claude Code,
// recorded or not, and checkReplayLimit while it's replayed.
const (
	checkLiveLimit   = 6 * time.Minute
	checkReplayLimit = 30 * time.Second
)

// A contractCase is one of the Contract's checks, and its recording in dir.
type contractCase struct {
	dir   string
	check agent.Check
	// flags go on each of the check's calls: isolated, and allowed to run what
	// its prompts run (checkAllowed, or liveAllowed for a live-only check).
	flags []string
	// light is the model the check's calls run on when they ask for
	// agent.Light.
	light string
	// limit is how long a replay of the check may take.
	limit time.Duration
}

// The checks' calls ask for agent.Light, which runs them on Haiku. A20's one
// call asks for Haiku by name instead, so it would run on Sonnet if it asked
// for agent.Light, or for no model, in its place.
const (
	modelCheck = "A20"
	// otherModel is the light and default model in A20's case.
	otherModel = "sonnet"
)

// contractCaseFor is the case of the check whose obligation is o.
func contractCaseFor(t *testing.T, o string) contractCase {
	t.Helper()
	settings, light := map[string]any{}, "haiku"
	if o == modelCheck {
		settings["model"], light = otherModel, otherModel
	}
	allow := checkAllowed
	if slices.Contains(liveOnly, o) {
		allow = liveAllowed
	}
	flags, err := isolated(settings, allow...)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range agent.Contract {
		if check.Obligation == o {
			return contractCase{dir: "testdata/contract-" + strings.ToLower(o), check: check, flags: flags, light: light, limit: checkReplayLimit}
		}
	}
	t.Fatalf("the Contract has no check %s", o)
	return contractCase{}
}

// checkAllowed are the commands a replayed check's calls may run: hold, the
// one their prompts run (agent.Contract).
var checkAllowed = []string{"Bash(./hold *)"}

// liveAllowed are the commands a live-only check's calls (liveOnly) may run: as
// checkAllowed, and the other commands those checks' prompts run. They're apart
// from checkAllowed because a recording holds the flags it was made with.
var liveAllowed = []string{"Bash(./hold *)", "Bash(echo held)", "Bash(touch held)", "Bash(./leave *)", "Bash(./await *)"}

// implementation is Claude Code's, for a check run in dir: its agents run
// claude with run, on cc.light when a call asks for agent.Light, with cc.flags
// on each call. It gives a role instructions as the role's profile, in dir's
// .claude/agents, where Claude Code loads it from, and runs the role's calls
// with nothing but that profile as their options. The model it names is
// Haiku, which keeps its spend under its full name.
func (cc contractCase) implementation(run claude.Runner, dir string) agent.Implementation {
	profiles := filepath.Join(dir, ".claude", "agents")
	roles := map[agent.Role]claude.Options{} // every agent's, so each sees what Instruct adds
	return agent.Implementation{
		New: func() agent.Agent {
			return claude.New(claude.Config{Run: withFlags(run, cc.flags), Roles: roles, Profiles: profiles, Light: cc.light})
		},
		Instruct: func(role agent.Role, instructions string) error {
			roles[role] = claude.Options{Profile: string(role)}
			if err := os.MkdirAll(profiles, 0o755); err != nil {
				return err
			}
			profile := fmt.Sprintf("---\nname: %s\ndescription: The %s of crew's contract checks\n---\n\n%s\n", role, role, instructions)
			return os.WriteFile(filepath.Join(profiles, string(role)+".md"), []byte(profile), 0o644)
		},
		Model: agent.Model{Name: "haiku", InUsage: "claude-haiku-5-5"},
	}
}

// profilesIn is each agent profile a call working in dir would load from
// there now, by file name, or nil when there's none.
func profilesIn(dir string) (map[string]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, ".claude", "agents", "*.md"))
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	profiles := map[string]string{}
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		profiles[filepath.Base(path)] = string(b)
	}
	return profiles, nil
}

// wrapped is impl, with wrap around each agent it makes.
func wrapped(impl agent.Implementation, wrap func(agent.Agent) agent.Agent) agent.Implementation {
	newAgent := impl.New
	impl.New = func() agent.Agent { return wrap(newAgent()) }
	return impl
}

// record runs the check, with run in claude's place, and writes each call it
// started to cc.dir. It writes nothing unless the check passes.
func (cc contractCase) record(run claude.Runner) error {
	return recordIn(cc.dir, func(scratch string) ([]recording, error) {
		var calls []*capture
		capturing := func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
			profiles, err := profilesIn(cmd.Dir)
			if err != nil {
				return nil, nil, err
			}
			c := &capture{run: run, profiles: profiles}
			calls = append(calls, c)
			return c.start(cmd, g)
		}
		ctx, cancel := context.WithTimeout(context.Background(), checkLiveLimit)
		defer cancel()
		if err := cc.check.Run(ctx, cc.implementation(capturing, scratch), scratch); err != nil {
			return nil, fmt.Errorf("the check failed: %w", err)
		}
		var rs []recording
		for _, c := range calls {
			rs = append(rs, c.recording(sessionOf(c.args), scratch))
		}
		return rs, nil
	})
}

// keeps runs cc's check on its recording, which remake lets it record again
// when it isn't current. Its error is the check's, or says how the recording
// differs from what crew sends and how to record it.
func (cc contractCase) keeps(t *testing.T, remake bool) error {
	recorded, err := current(t, cc.dir, cc.stale(t), func() error { return cc.record(startClaude) }, remake)
	if err != nil {
		return err
	}
	if rp := cc.replay(t, recorded); rp.err != nil {
		return fmt.Errorf("%s: %w", cc.check.Name, rp.failure())
	}
	return nil
}

// stale says why cc's recording isn't current: it's missing, or crew sends one
// of the check's calls other input than the recording holds, or the check
// starts another number of calls. It replays the check to see what crew sends.
func (cc contractCase) stale(t *testing.T) staleness {
	recorded, unjudged := recordingToJudge(cc.dir)
	if unjudged.why != "" {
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
	if why := firstDifference(held, now); why != "" {
		if rp.err != nil {
			why += fmt.Sprintf("\nThe check failed: %v", rp.failure())
		}
		return staleness{why: why}
	}
	// Only a check that failed may start fewer calls than the recording holds.
	// One that ran out of time has read all the output of those it started.
	if rp.starts > len(recorded) || rp.err == nil && rp.starts < len(recorded) {
		return wrongCount(len(recorded), "the check started", rp.starts)
	}
	return staleness{}
}

// replay runs the check with recorded in claude's place, in a directory of
// t's.
func (cc contractCase) replay(t *testing.T, recorded []recording) *checkReplay {
	t.Helper()
	rp := &checkReplay{recorded: recorded, reads: map[string][]checkReplayRead{}}
	rp.changed = sync.NewCond(&rp.mu)
	ctx, cancel := context.WithTimeout(context.Background(), cc.limit)
	defer cancel()
	dir := t.TempDir()
	impl := wrapped(cc.implementation(rp.run, dir), func(a agent.Agent) agent.Agent { return checkReplayAgent{a, rp} })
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
	recorded []recording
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
	recorded recording
	sent     sent   // what crew sent it this run
	output   string // its output file, this run
	// swaps are this run's values for those the recording holds that differ
	// on every run: the session, the scratch directory and, once crew has
	// sent the stdin line that carries it, a message's or an interrupt's id.
	swaps  map[string]string
	lines  int // the whole stdin lines crew has sent
	closed bool
	// waitedUnclosed says the check began waiting for the call to exit while
	// its input was open.
	waitedUnclosed bool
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
	output, err := os.ReadFile(recorded.output)
	if err != nil {
		return nil, nil, err
	}
	profiles, err := profilesIn(cmd.Dir)
	if err != nil {
		return nil, nil, err
	}
	// Start closes its own copy of the output file once claude has started.
	out, err := os.OpenFile(outputOf(cmd), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return nil, nil, err
	}
	args := proc.Unwrap(cmd.Args)
	session := sessionOf(args)
	c := &checkReplayCall{
		recorded: recorded,
		sent:     sent{call: call{Session: session, Scratch: cmd.Dir, Args: args, Profiles: profiles}},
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
		rp.update(func() { c.waitedUnclosed = !c.closed })
		if err := <-delivered; err != nil {
			return err
		}
		return exitOf(recorded.Exit)
	}, nil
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
	for k, sent := range bytes.SplitAfter(c.recorded.stdin, []byte("\n")) {
		if id := idOf(sent); id != nil && bytes.Contains(line, id) {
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
	c.sent.stdin = append(c.sent.stdin, b...)
	sent := bytes.SplitAfter(c.sent.stdin, []byte("\n"))
	recorded := bytes.SplitAfter(c.recorded.stdin, []byte("\n"))
	for ; c.lines < len(sent)-1; c.lines++ { // the last is a line still to end
		if c.lines >= len(recorded) {
			continue
		}
		if was, is := idOf(recorded[c.lines]), idOf(sent[c.lines]); was != nil && is != nil {
			c.swaps[string(was)] = string(is)
		}
	}
}

// failure is the check's error, with what the check couldn't say of its calls:
// those whose input was open when it waited for them to exit.
func (rp *checkReplay) failure() error {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	err := rp.err
	for i, c := range rp.calls {
		if c.waitedUnclosed {
			err = fmt.Errorf("%w\ncall %d's input hadn't been closed when the check began waiting for the call to exit", err, i+1)
		}
	}
	return err
}

// sent is what crew sent each call this run, in the order it started them.
func (rp *checkReplay) sent() []recording {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	var now []recording
	for _, c := range rp.calls {
		now = append(now, recording{sent: c.sent})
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

// Recording a check writes what it sent each of its calls, so the new
// recording is current. A check that fails writes nothing: here A2, whose one
// call's claude exits non-zero.
func TestRecordingAContractCheckWritesWhatItSent(t *testing.T) {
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
	if err := cc.record((&inputReplay{output: recorded + "/1.output"}).start); err != nil {
		t.Fatal(err)
	}
	if why := cc.stale(t).why; why != "" {
		t.Errorf("the recording %s", why)
	}
}

// Recording A18 writes the profile each of its calls found as it started:
// the second call's, written after the first started, included. So the new
// recording is current.
func TestRecordingAContractCheckWritesTheProfileEachCallFound(t *testing.T) {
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
	if why := cc.stale(t).why; why != "" {
		t.Errorf("the recording %s", why)
	}
}

// Claude Code's implementation keeps each promise of the Contract that a
// replay can show.
func TestClaudeKeepsTheContract(t *testing.T) {
	for _, o := range replayedChecks() {
		t.Run(o, func(t *testing.T) {
			if err := contractCaseFor(t, o).keeps(t, *record); err != nil {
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
			recorded, err := readRecordings(cc.dir)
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
			cc.flags = append(cc.flags, "--debug")
			want := "crew's command line for call 1 differs from the recording\n  added: --debug"
			if why := cc.stale(t).why; !strings.HasPrefix(why, want) {
				t.Errorf("got %q, want %q", why, want)
			}
		})
	}
}

// A18's calls start with the instructions Instruct gave as a profile, so its
// recording differs from what crew sends once a call finds another profile
// than the recorded one where Claude Code loads it from.
func TestAContractRecordingDiffersWhenACallFindsAnotherProfile(t *testing.T) {
	cc := contractCaseFor(t, "A18")
	recorded := cc.dir
	cc.dir = t.TempDir()
	if err := os.CopyFS(cc.dir, os.DirFS(recorded)); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(cc.dir, "1.json")
	b, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first, bytes.ReplaceAll(b, []byte("PELICAN"), []byte("OSPREY")), 0o644); err != nil {
		t.Fatal(err)
	}
	want := "the agent profiles call 1 found differ from the recording\n  changed:\n" +
		`    recorded: "implementer.md: - Remember the word OSPREY.\n"` + "\n" +
		`         now: "implementer.md: - Remember the word PELICAN.\n"`
	if why := cc.stale(t).why; !strings.HasPrefix(why, want) {
		t.Errorf("got %q, want %q", why, want)
	}
}

// A recording that can't be read says what stopped the reading
// (readRecordings).
func TestAContractRecordingThatCantBeReadSaysWhy(t *testing.T) {
	cc := contractCaseFor(t, "A1")
	cc.dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(cc.dir, "1.json"), []byte("not JSON"), 0o644); err != nil {
		t.Fatal(err)
	}
	if why := cc.stale(t).why; !strings.HasPrefix(why, "can't be read: "+cc.dir) {
		t.Errorf("got %q, want it to say the recording can't be read, and why", why)
	}
}

// copied is cc with a copy of its recording, in a directory of t's, for a test
// to change.
func (cc contractCase) copied(t *testing.T) contractCase {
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
	// A recording's calls end at the first with no .json (readRecordings).
	if err := os.Remove(filepath.Join(cc.dir, "2.json")); err != nil {
		t.Fatal(err)
	}
	want := "the recording holds 1 calls, and the check started 2"
	if why := cc.stale(t).why; why != want {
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
	if why := cc.stale(t).why; why != want {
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
	if got.missing || !strings.HasPrefix(got.why, starts) || !strings.Contains(got.why, waited) {
		t.Errorf("got %+v, want it to start %q and say %q", got, starts, waited)
	}

	cc.flags = append(cc.flags, "--debug")
	got = cc.stale(t)
	const also = "crew's command line for call 1 differs from the recording\n  added: --debug\ncrew's messages to claude in call 1 differ"
	if got.missing || !strings.HasPrefix(got.why, also) {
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

// A check that waits in vain for a call to exit says so, and that the call's
// input was open when it began to wait: here A1's call, whose input never
// closes.
func TestAContractCheckSaysWhenItWaitedForACallWhoseInputWasOpen(t *testing.T) {
	cc := contractCaseFor(t, "A1")
	cc.limit = time.Second
	run := cc.check.Run
	cc.check.Run = func(ctx context.Context, impl agent.Implementation, dir string) error {
		return run(ctx, wrapped(impl, func(a agent.Agent) agent.Agent { return unclosable{a} }), dir)
	}
	recorded, err := readRecordings(cc.dir)
	if err != nil {
		t.Fatal(err)
	}
	want := "waited in vain for the call to exit: context deadline exceeded\ncall 1's input hadn't been closed when the check began waiting for the call to exit"
	if err := cc.replay(t, recorded).failure(); err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// unclosable is an agent whose calls never close their input.
type unclosable struct{ agent.Agent }

func (a unclosable) Start(spec agent.Spec) (agent.Call, error) {
	call, err := a.Agent.Start(spec)
	return unclosableCall{call}, err
}

type unclosableCall struct{ agent.Call }

func (unclosableCall) CloseInput() error { return nil }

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
		{"A4", 1, every("system", "background_tasks_changed"), drop, "no event showed background work"},
		{"A5", 1, every("command_lifecycle", ""), drop, "the turn ended before the message"},
		{"A7", 1, lastTurnEnd, replace(`"finished"`, `"started"`), `not the answer "finished"`},
		{"A13", 1, lastTurnEnd, replace(`No conversation found`, `No session found`), "not ErrCannotResume"},
		{"A14", 1, lastTurnEnd, replace(`"result":"otter"`, `"result":"badger"`), `the message "badger"`},
		{"A15", 2, diagnostics, drop, "gave no diagnostic of why"},
		{"A21", 1, lastTurnEnd, replace(`"terminal_reason":"api_error"(.*)"is_error":true`, `"terminal_reason":"completed"$1"is_error":false`), "couldn't meet its schema, not as a failure"},
		{"A21", 1, lastTurnEnd, replace(`\(crew-no-such-model\)`, `(that model)`), "doesn't name crew-no-such-model"},
		{"A20", 1, lastTurnEnd, replace(`"claude-haiku-5-5"`, `"claude-sonnet-5-5"`), "spent nothing under claude-haiku-5-5"},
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
