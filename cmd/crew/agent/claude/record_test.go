// Command record makes the recordings of real Claude Code that its own tests
// replay through agent/claude. Run it by hand, from the repo's root:
//
//	go run ./cmd/crew/agent/claude/record [case...]
//
// With no case named, it records every case. It's the one way crew's
// development runs real Claude Code, and it runs only Haiku (CLAUDE.md). Each
// case runs in a scratch directory with the role's profile from agents/ and
// nothing else of this machine's Claude Code setup (flags), and each of its
// calls is written to testdata/<case>/: the command line (n.json), what crew
// wrote to stdin (n.stdin) and the call's output file (n.output), with
// Claude Code's stderr in it as crew gets it, less what tells of the account
// (public). It prints each file's git blob hash.
package claude_test

import (
	"bytes"
	"crypto/sha1"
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
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// testdata is where the recordings go, from the repo's root.
const testdata = "cmd/crew/agent/claude/testdata"

// callLimit is how long a call may take before the command gives up on it.
const callLimit = 3 * time.Minute

func main() {
	if err := mainErr(); err != nil {
		fmt.Fprintln(os.Stderr, "record:", err)
		os.Exit(1)
	}
}

func mainErr() error {
	if _, err := os.Stat("go.mod"); err != nil {
		return errors.New("run it from the repo's root")
	}
	todo, err := named(os.Args[1:])
	if err != nil {
		return err
	}
	return run(todo, start)
}

// named is the cases names names, or every case when it names none.
func named(names []string) ([]recordedCase, error) {
	if len(names) == 0 {
		return cases, nil
	}
	var todo []recordedCase
	for _, name := range names {
		i := slices.IndexFunc(cases, func(rc recordedCase) bool { return rc.name == name })
		if i < 0 {
			return nil, fmt.Errorf("no case %q", name)
		}
		todo = append(todo, cases[i])
	}
	return todo, nil
}

// run records each case in todo, starting claude with startClaude. It checks
// every case before it starts any.
func run(todo []recordedCase, startClaude func(*exec.Cmd) error) error {
	for _, rc := range todo {
		if err := rc.check("."); err != nil {
			return err
		}
	}
	// Start claude as crew's tick would, not as part of the Claude Code
	// session this may run in: that session's CLAUDE* variables would carry
	// its settings into the calls, and so into the recordings. The ones that
	// choose the account stay.
	for _, e := range os.Environ() {
		if name, _, _ := strings.Cut(e, "="); strings.HasPrefix(name, "CLAUDE") && !slices.Contains(account, name) {
			os.Unsetenv(name)
		}
	}
	for _, rc := range todo {
		if err := record(rc, startClaude); err != nil {
			return fmt.Errorf("%s: %w", rc.name, err)
		}
	}
	return nil
}

// account are the CLAUDE* variables that choose the account Claude Code runs
// as: its config directory and a login token.
var account = []string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN"}

func start(cmd *exec.Cmd) error { return cmd.Start() }

// A call is what a recording holds of one call, besides its stdin and output.
type call struct {
	Session string   `json:"session"`
	Scratch string   `json:"scratch"` // the directory the case ran in
	Args    []string `json:"args"`    // the command line, as the call's group was given it
	Exit    int      `json:"exit"`    // claude's exit status
}

// record runs rc's calls in a scratch directory and writes them to testdata.
// It writes nothing unless every call ran to the end of its turn and nothing
// it would write names this machine's home directory.
func record(rc recordedCase, startClaude func(*exec.Cmd) error) error {
	scratch, err := os.MkdirTemp("", "crew-record-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	if err := prepare(scratch, rc.role); err != nil {
		return err
	}
	files, err := recordCalls(rc, scratch, startClaude)
	if err != nil {
		return err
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
	return write(filepath.Join(testdata, rc.name), files)
}

// prepare makes the scratch directory a case runs in: a work directory that
// holds role's profile, copied from agents/, and wait.log, and a directory to
// add to the call's. wait.log is for the cases that run a long command:
// Claude Code refuses a foreground sleep, so they tail it.
func prepare(scratch string, role agent.Role) error {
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
	profile, err := os.ReadFile(filepath.Join("agents", string(role)+".md"))
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(agents, string(role)+".md"), profile, 0o644)
}

// A file is one file of a recording.
type file struct {
	name string
	data []byte
}

// recordCalls runs rc's calls, in one session, and returns the files that
// record them.
func recordCalls(rc recordedCase, scratch string, startClaude func(*exec.Cmd) error) ([]file, error) {
	var files []file
	session := agent.NewUUID()
	for i := range rc.calls {
		spec := rc.spec(i, session, scratch)
		run := &capture{start: startClaude}
		if err := steer(claude.New(claude.Config{Run: run.run, Flags: flags}), spec, rc.calls[i].steps); err != nil {
			return nil, err
		}
		recorded, err := json.MarshalIndent(call{Session: session, Scratch: scratch, Args: run.args, Exit: run.exit}, "", "  ")
		if err != nil {
			return nil, err
		}
		output, err := os.ReadFile(spec.Output)
		if err != nil {
			return nil, err
		}
		if output, err = public(output); err != nil {
			return nil, err
		}
		n := fmt.Sprint(i + 1)
		files = append(files, file{n + ".json", append(recorded, '\n')}, file{n + ".output", output}, file{n + ".stdin", run.stdin.Bytes()})
	}
	return files, nil
}

// write puts files in dir, in place of what it held, and prints each one's
// git blob hash, so a run can be checked against what's committed.
func write(dir string, files []file) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		path := filepath.Join(dir, f.name)
		if err := os.WriteFile(path, f.data, 0o644); err != nil {
			return err
		}
		fmt.Printf("%x  %s\n", sha1.Sum(append(fmt.Appendf(nil, "blob %d\x00", len(f.data)), f.data...)), path)
	}
	return nil
}

// accountFields are what Claude Code puts on a line about the account or the
// machine, not the call: when the login expires, on each result line, and a
// socket under /run/user/<uid>, on each init line.
var accountFields = []string{"credential_expires_at", "messaging_socket_path"}

var accountField = regexp.MustCompile(`,"(` + strings.Join(accountFields, "|") + `)":"(?:[^"\\]|\\.)*"`)

// public is a call's output without what tells of the account or the machine
// that made it: rate_limit_event lines, which report the account's usage, and
// accountFields. It refuses output still naming either once they're taken
// out, as it would if Claude Code wrote them some other way.
func public(output []byte) ([]byte, error) {
	var kept []byte
	for _, line := range bytes.SplitAfter(output, []byte("\n")) {
		var l claude.Line
		if json.Unmarshal(line, &l) == nil && l.Type == "rate_limit_event" {
			continue
		}
		kept = append(kept, accountField.ReplaceAll(line, nil)...)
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
// waits for the call to exit. A call that takes longer than callLimit has its
// group ended.
func steer(a *claude.Agent, spec agent.Spec, steps []step) error {
	c, err := a.Start(spec)
	if err != nil {
		return err
	}
	var offset int64
	closed := false
	follow := func() error {
		lines, next, err := claude.ReadLines(spec.Output, offset)
		offset = next
		for _, l := range lines {
			switch {
			case len(steps) > 0 && steps[0].when.shows(l):
				if err := steps[0].do(c); err != nil {
					return err
				}
				steps = steps[1:]
			// A step taken at a turn's end starts another turn, so the input
			// closes at the end of the turn after the last step's.
			case len(steps) == 0 && !closed && turnEnds.shows(l):
				closed = true
				if err := c.CloseInput(); err != nil {
					return err
				}
			}
		}
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	giveUp := time.After(callLimit)
	poll := time.NewTicker(200 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case err := <-exited:
			if followErr := follow(); followErr != nil { // what it wrote before it exited
				return followErr
			}
			if err == nil && len(steps) > 0 {
				err = fmt.Errorf("it exited with %d of its steps not taken", len(steps))
			} else if err == nil && !closed {
				err = errors.New("it exited before its turn ended")
			}
			if err != nil {
				return fmt.Errorf("%w; its output ends:\n%s", err, tail(spec.Output))
			}
			return nil
		case <-giveUp:
			spec.Group.End(5 * time.Second)
			return fmt.Errorf("it took longer than %s; its output ends:\n%s", callLimit, tail(spec.Output))
		case <-poll.C:
			if err := follow(); err != nil {
				return err
			}
		}
	}
}

// capture starts claude, keeping its command line, what's written to its
// stdin and its exit status.
type capture struct {
	start func(*exec.Cmd) error
	args  []string
	stdin bytes.Buffer
	exit  int
}

func (c *capture) run(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
	c.args = proc.Unwrap(cmd.Args)
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := c.start(cmd); err != nil {
		return nil, nil, err
	}
	wait := func() error {
		err := cmd.Wait()
		c.exit = cmd.ProcessState.ExitCode()
		return err
	}
	return tee{pipe, &c.stdin}, wait, nil
}

// tee writes to the call's stdin, and keeps what it wrote.
type tee struct {
	io.WriteCloser
	kept *bytes.Buffer
}

func (t tee) Write(b []byte) (int, error) {
	t.kept.Write(b)
	return t.WriteCloser.Write(b)
}

// tail is the end of a call's output, for an error to show.
func tail(output string) string {
	b, _ := os.ReadFile(output)
	return string(b[max(0, len(b)-2000):])
}

func TestRunRefusesAModelOtherThanHaikuBeforeStartingAnything(t *testing.T) {
	t.Chdir("../../../..") // the repo's root, whose agents/ the check reads
	// A case that would run first, to show nothing starts before every case is checked.
	todo := []recordedCase{caseNamed(t, "new-session"), {name: "c", role: agent.Implementer, model: "sonnet", calls: []callCase{{}}}}
	err := run(todo, func(*exec.Cmd) error {
		t.Fatal("started claude")
		return nil
	})
	if want := `c runs on "sonnet": recordings run on Haiku only`; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// claude starts with the account the command runs as, and without what the
// Claude Code session it may run in set.
func TestRunKeepsTheAccountAndDropsTheSession(t *testing.T) {
	t.Chdir("../../../..")
	t.Setenv("CLAUDE_CONFIG_DIR", "/config")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "token")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "session")
	var env []string
	run([]recordedCase{caseNamed(t, "new-session")}, func(cmd *exec.Cmd) error {
		env = cmd.Env
		return errors.New("not started")
	})
	for _, e := range []string{"CLAUDE_CONFIG_DIR=/config", "CLAUDE_CODE_OAUTH_TOKEN=token"} {
		if !slices.Contains(env, e) {
			t.Errorf("claude's environment lacks %s", e)
		}
	}
	if slices.Contains(env, "CLAUDE_CODE_SESSION_ID=session") {
		t.Error("claude's environment has the session's CLAUDE_CODE_SESSION_ID")
	}
}

func TestPublicTakesOutTheAccountsUsageAndDetails(t *testing.T) {
	output := `{"type":"system","subtype":"init","session_id":"s","messaging_socket_path":"/run/user/1000/cc-socks/1.sock","view_mode":"default"}
{"type":"rate_limit_event","rate_limit_info":{"utilization":0.89,"isUsingOverage":false},"session_id":"s"}
{"type":"result","terminal_reason":"completed","credential_expires_at":"2027-01-13T11:32:38.133Z","written_at":"2026-12-14T23:08:01.652Z"}
Error: a line of stderr
`
	want := `{"type":"system","subtype":"init","session_id":"s","view_mode":"default"}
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
