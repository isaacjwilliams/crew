package claude_test

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// root is the repo's root, from this package's directory, where go test runs
// its tests.
const root = "../../../.."

// callLimit is how long a call of a recordedCase may take before it's given up
// on while it's recorded, and inputReplayLimit while it's replayed. A replay's
// output is all there from the start, so only a step that can't be followed
// keeps it waiting.
const (
	callLimit        = 3 * time.Minute
	inputReplayLimit = 10 * time.Second
)

// A call is what a recording holds of one call, besides its stdin and output.
type call struct {
	Session string   `json:"session"`
	Scratch string   `json:"scratch"` // the directory the case ran in
	Args    []string `json:"args"`    // the command line, as the call's group was given it
	Exit    int      `json:"exit"`    // claude's exit status
}

// record runs rc's calls, with run in claude's place, and writes them to
// rc.dir. It writes nothing unless every call ran to the end of its turn.
func (rc recordedCase) record(run claude.Runner) error {
	return recordIn(rc.dir, func(scratch string) ([]recording, error) {
		if err := prepare(scratch, rc.roleOptions().Profile, string(rc.subagent)); err != nil {
			return nil, err
		}
		calls, err := rc.run(scratch, func(int) claude.Runner { return run }, endGroup)
		var failed callFailed
		if errors.As(err, &failed) {
			// The scratch directory is removed, and with it all of the call's output
			// but its end: here it's real Claude Code's, which no recording holds.
			err = fmt.Errorf("%w; its output ends:\n%s", err, tail(failed.output))
		}
		return calls, err
	})
}

// recordIn makes the recording in dir, for a case of either kind: makeCalls
// makes the case's calls in a scratch directory, and what they were sent and
// gave back is written to dir (writeRecording). It writes nothing when
// makeCalls fails.
func recordIn(dir string, makeCalls func(scratch string) ([]recording, error)) error {
	scratch, err := os.MkdirTemp("", "crew-record-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	calls, err := makeCalls(scratch)
	if err != nil {
		return err
	}
	return writeRecording(dir, calls)
}

// writeRecording writes calls to dir, in place of what it held: for each
// call, the command line (n.json), what crew wrote to stdin (n.stdin) and the
// call's output file (n.output), with Claude Code's stderr in it as crew gets
// it, less what tells of the account or the machine (public). It writes
// nothing if anything it would write names this machine's home directory.
func writeRecording(dir string, calls []recording) error {
	var files []file
	for i, c := range calls {
		recorded, err := json.MarshalIndent(c.call, "", "  ")
		if err != nil {
			return err
		}
		output, err := os.ReadFile(c.output)
		if err != nil {
			return err
		}
		if output, err = public(output); err != nil {
			return err
		}
		n := fmt.Sprint(i + 1)
		files = append(files, file{n + ".json", append(recorded, '\n')}, file{n + ".output", output}, file{n + ".stdin", c.stdin})
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	for _, f := range files {
		if bytes.Contains(f.data, []byte(home)) {
			return fmt.Errorf("%s names the home directory, %s", f.name, home)
		}
	}
	return write(dir, files)
}

// prepare makes the scratch directory a case runs in: a work directory that
// holds the profiles named, but for "", copied from agents/,
// and wait.log, and a directory to add to the call's. wait.log is for the
// cases that run a long command: Claude Code refuses a foreground sleep, so
// they tail it.
func prepare(scratch string, profiles ...string) error {
	agents := filepath.Join(scratch, "work", ".claude", "agents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Join(scratch, "home"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(scratch, "work", "wait.log"), nil, 0o644); err != nil {
		return err
	}
	for _, name := range profiles {
		if name == "" {
			continue
		}
		profile, err := os.ReadFile(filepath.Join(root, "agents", name+".md"))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(agents, name+".md"), profile, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// endGroup ends a call's group, and every process in it.
func endGroup(g proc.Group) error {
	_, err := g.End(5 * time.Second)
	return err
}

// run runs rc's calls, in one session, in scratch, each with the runner
// claudeFor gives it in claude's place, and with end to end its group when a
// step cuts it. A call that a step of another starts runs then, and not again
// in its turn. It returns what crew sent each call and where its output went.
// When a call fails, it returns only the calls started by then, so stale can
// check what crew did send them.
// Only real Claude Code reads what prepare puts in scratch: an inputReplay
// reads nothing there, so stale replays in an empty one.
func (rc recordedCase) run(scratch string, claudeFor func(call int) claude.Runner, end func(proc.Group) error) ([]recording, error) {
	flags, err := rc.flags()
	if err != nil {
		return nil, err
	}
	session := agent.NewUUID()
	calls := make([]recording, len(rc.calls))
	var runCall func(i int) error
	runCall = func(i int) error {
		spec := rc.spec(i, session, scratch)
		c := &capture{run: claudeFor(i)}
		steps := slices.Clone(rc.calls[i].steps)
		for k := range steps {
			if steps[k].next {
				steps[k].do = func(agent.Call) error { return runCall(i + 1) }
			}
		}
		config := claude.Config{Run: withFlags(c.start, flags), Roles: map[agent.Role]claude.Options{rc.role: rc.roleOptions()}}
		err := steer(claude.New(config), spec, steps, rc.calls[i].refused, cmp.Or(rc.limit, callLimit), end)
		calls[i] = c.recording(session, scratch) // with no output, if it never started
		if err != nil {
			return fmt.Errorf("call %d: %w", i+1, err)
		}
		return nil
	}
	for i := range calls {
		if calls[i].output != "" { // a step of an earlier call ran it
			continue
		}
		if err := runCall(i); err != nil {
			// Calls start in order, so those that started come first.
			if n := slices.IndexFunc(calls, func(r recording) bool { return r.output == "" }); n >= 0 {
				calls = calls[:n]
			}
			return calls, err
		}
	}
	return calls, nil
}

// withFlags is run, with flags added to the end of each command line it's
// given.
func withFlags(run claude.Runner, flags []string) claude.Runner {
	return func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
		cmd.Args = append(cmd.Args, flags...)
		return run(cmd, g)
	}
}

// A file is one file of a recording.
type file struct {
	name string
	data []byte
}

// write puts files in dir, in place of what it held.
func write(dir string, files []file) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f.name), f.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// accountFields are what Claude Code puts on a line about the account or the
// machine, not the call: when the login expires, on each result line, and a
// socket under /run/user/<uid>, on each init line.
var accountFields = []string{"credential_expires_at", "messaging_socket_path"}

var accountField = regexp.MustCompile(`,"(` + strings.Join(accountFields, "|") + `)":"(?:[^"\\]|\\.)*"`)

// userTemp is the directory Claude Code writes a background command's or a
// subagent's output to, under the temp directory, named for the user's UID.
// Its paths show up in a call's output wherever that output is mentioned.
var userTemp = regexp.MustCompile(`/claude-[0-9]+/`)

// public is a call's output without what tells of the account or the machine
// that made it: rate_limit_event lines, which report the account's usage,
// accountFields, and the UID in userTemp's paths. It refuses output still
// naming rate_limit_event or an account field once they're taken out, as it
// would if Claude Code wrote them some other way.
func public(output []byte) ([]byte, error) {
	var kept []byte
	for _, line := range bytes.SplitAfter(output, []byte("\n")) {
		var l claude.Line
		if json.Unmarshal(line, &l) == nil && l.Type == "rate_limit_event" {
			continue
		}
		line = accountField.ReplaceAll(line, nil)
		kept = append(kept, userTemp.ReplaceAll(line, []byte("/claude-<uid>/"))...)
	}
	for _, s := range append([]string{"rate_limit_event"}, accountFields...) {
		if bytes.Contains(kept, []byte(s)) {
			return nil, fmt.Errorf("the output still names %s once it's taken out: Claude Code must write it some other way now", s)
		}
	}
	return kept, nil
}

// steer starts spec's call, takes each of steps as its trigger shows in the
// call's output, then closes its input once the next turn has ended, and
// waits for the call to exit. A step that cuts the call ends its group with
// end. A call that takes longer than limit has its group ended. A call
// Claude Code refuses must run no turn, and one it doesn't refuse must exit
// of its own accord once its input closes. A refusal's test says how it
// exits.
func steer(a *claude.Agent, spec agent.Spec, steps []step, refused bool, limit time.Duration, end func(proc.Group) error) error {
	c, err := a.Start(spec)
	if err != nil {
		return err
	}
	var offset int64
	course := course{steps: steps}
	ran := false // the call ran a turn, as a refused one mustn't
	follow := func() error {
		lines, next, err := claude.ReadLines(spec.Output, offset)
		offset = next
		for _, l := range lines {
			ran = ran || l.Type == "result" && l.NumTurns > 0
			if err := course.take(l, c, func() error { return end(spec.Group) }); err != nil {
				return err
			}
		}
		return err
	}
	if err := follow(); err != nil { // an inputReplay writes its whole output at once
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	giveUp := time.After(limit)
	poll := time.NewTicker(200 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case err := <-exited:
			if followErr := follow(); followErr != nil { // what it wrote before it exited
				return followErr
			}
			switch {
			case course.input == inputCut: // it exits as its group ends, not of its own accord
				return nil
			// A refusal may write a result line, but it runs no turn.
			case refused && ran:
				err = errors.New("it wasn't refused: it ran a turn")
			case refused:
				return nil
			case err == nil && course.taken < len(course.steps):
				err = fmt.Errorf("it exited with %d of its steps not taken", len(course.steps)-course.taken)
			case err == nil && course.input == inputOpen:
				err = errors.New("it exited before its turn ended")
			}
			if err != nil {
				return callFailed{err, spec.Output}
			}
			return nil
		case <-giveUp:
			spec.Group.End(5 * time.Second)
			return callFailed{fmt.Errorf("it took longer than %s, waiting for %s", limit, course.waitingFor()), spec.Output}
		case <-poll.C:
			if err := follow(); err != nil {
				return err
			}
		}
	}
}

// A course is where steer is in a call: how many of the call's steps it has
// taken, and whether it has closed the call's input, and how.
type course struct {
	steps []step
	taken int
	input input
}

// input says whether steer has closed a call's input, and how.
type input int

const (
	inputOpen input = iota
	// inputClosed is closed at the end of the turn after the last step's: a
	// step taken at a turn's end starts another turn. The call exits of its own
	// accord.
	inputClosed
	// inputCut is closed by a step that cut the call, which ended its group
	// too: the call exits as its group ends, and takes no later step.
	inputCut
)

// take takes what l shows: the next step, when l is its trigger, or the
// close of the call's input, when l ends the turn after the last step's. A
// cut ends the call's group with end.
func (cs *course) take(l claude.Line, c agent.Call, end func() error) error {
	switch {
	case cs.input != inputOpen:
	case cs.taken < len(cs.steps) && cs.steps[cs.taken].when.shows(l):
		s := cs.steps[cs.taken]
		cs.taken++
		if !s.cut {
			return s.do(c)
		}
		cs.input = inputCut
		if err := c.CloseInput(); err != nil {
			return err
		}
		return end()
	case cs.taken == len(cs.steps) && turnEnds.shows(l):
		cs.input = inputClosed
		return c.CloseInput()
	}
	return nil
}

// waitingFor says what the call hasn't done that steer is waiting for.
func (cs course) waitingFor() string {
	switch {
	case cs.input != inputOpen:
		return "the call to exit, its input closed"
	case cs.taken < len(cs.steps):
		return fmt.Sprintf("%s, for step %d of %d", cs.steps[cs.taken].when, cs.taken+1, len(cs.steps))
	default:
		return "a turn to end, to close its input"
	}
}

// callFailed is how a call failed, as steer saw it, and the path of its output.
// Only a recording reads the output, to show how it ended: a replay's is the
// recording's own, which it already holds.
type callFailed struct {
	error
	output string
}

func (f callFailed) Unwrap() error { return f.error }

// capture is a runner that starts claude with run, and keeps its command
// line, where its output goes, what's written to its stdin and its exit
// status.
type capture struct {
	run    claude.Runner
	args   []string
	output string
	stdin  bytes.Buffer
	exit   atomic.Int32 // a call steer gave up on may be setting it still
}

// recording is what the call captured, as a recording of a call in session
// that made what it made under scratch.
func (c *capture) recording(session, scratch string) recording {
	return recording{
		sent:   sent{call: call{Session: session, Scratch: scratch, Args: c.args, Exit: int(c.exit.Load())}, stdin: c.stdin.Bytes()},
		output: c.output,
	}
}

func (c *capture) start(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
	c.args, c.output = proc.Unwrap(cmd.Args), outputOf(cmd)
	stdin, wait, err := c.run(cmd, g)
	if err != nil {
		return nil, nil, err
	}
	return tee{stdin, &c.stdin}, func() error {
		err := wait()
		var exit interface{ ExitCode() int } // as *exec.ExitError has
		if errors.As(err, &exit) {
			c.exit.Store(int32(exit.ExitCode()))
		}
		return err
	}, nil
}

// outputOf is the path of the output file Start gave cmd.
func outputOf(cmd *exec.Cmd) string { return cmd.Stdout.(*os.File).Name() }

// tee writes to the call's stdin, and keeps what it wrote.
type tee struct {
	io.WriteCloser
	kept *bytes.Buffer
}

func (t tee) Write(b []byte) (int, error) {
	t.kept.Write(b)
	return t.WriteCloser.Write(b)
}

// tail is the end of a call's output, for an error to show when the recording
// isn't there to hold it.
func tail(output string) string {
	b, _ := os.ReadFile(output)
	return string(b[max(0, len(b)-2000):])
}

func TestPublicTakesOutTheAccountsUsageAndDetails(t *testing.T) {
	output := `{"type":"system","subtype":"init","session_id":"s","messaging_socket_path":"/run/user/1000/cc-socks/1.sock","view_mode":"default"}
{"type":"rate_limit_event","rate_limit_info":{"utilization":0.89,"isUsingOverage":false},"session_id":"s"}
{"type":"system","subtype":"task_notification","status":"completed","output_file":"/tmp/claude-1000/-tmp-work/s/tasks/a1.output"}
{"type":"result","terminal_reason":"completed","credential_expires_at":"2027-01-13T11:32:38.133Z","written_at":"2026-12-14T23:08:01.652Z"}
Error: a line of stderr
`
	want := `{"type":"system","subtype":"init","session_id":"s","view_mode":"default"}
{"type":"system","subtype":"task_notification","status":"completed","output_file":"/tmp/claude-<uid>/-tmp-work/s/tasks/a1.output"}
{"type":"result","terminal_reason":"completed","written_at":"2026-12-14T23:08:01.652Z"}
Error: a line of stderr
`
	got, err := public([]byte(output))
	if err != nil || string(got) != want {
		t.Errorf("got %v:\n%s\nwant:\n%s", err, got, want)
	}
}

// Should Claude Code write one of them some other way, the recording isn't
// written at all.
func TestPublicRefusesWhatItCantTakeOut(t *testing.T) {
	_, err := public([]byte(`{"type":"result","credential_expires_at":null}` + "\n"))
	if want := "the output still names credential_expires_at once it's taken out: Claude Code must write it some other way now"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}
