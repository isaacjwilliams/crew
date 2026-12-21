package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// recordedClaude answers each call of a live check with what real Claude Code
// wrote when it was sent the same, in the recordings agent/claude's tests
// check. It writes it all at once, and follows no message sent after the
// first. So a check that needs more fails here, and is left to agent/claude's
// tests, or to a live run.
type recordedClaude struct {
	*fakes
	t      *testing.T
	models chan string // the --model of each call
}

func (r recordedClaude) startInGroup(cmd *exec.Cmd, g proc.Group, _ limit) (running, error) {
	args := proc.Unwrap(cmd.Args)
	r.models <- args[slices.Index(args, "--model")+1]
	return &recordedCall{t: r.t, args: args, stdin: cmd.Stdin.(*os.File), output: cmd.Stdout.(*os.File).Name()}, nil
}

type recordedCall struct {
	t      *testing.T
	args   []string
	stdin  *os.File
	output string
}

func (c *recordedCall) kill() {}

func (c *recordedCall) wait() error {
	defer c.stdin.Close()
	stdin := bufio.NewReader(c.stdin)
	prompt, err := stdin.ReadString('\n')
	if err != nil {
		return err
	}
	said, exit := recordedAnswer(c.t, c.args, prompt)
	if said == nil {
		return fakeExit(1)
	}
	if err := os.WriteFile(c.output, said, 0o644); err != nil {
		return err
	}
	io.Copy(io.Discard, stdin) // until the input closes
	if exit != 0 {
		return fakeExit(exit)
	}
	return nil
}

// recordedAnswer is what Claude Code wrote, and the code it exited with, in the
// recording of a call with these args and this prompt: nil when there's none.
// It skips the -unkept recordings: they're of a Claude Code that can't keep its
// check's promise, sent the same args and prompt, so they answer with a failure.
func recordedAnswer(t *testing.T, args []string, prompt string) (said []byte, exit int) {
	recordings, err := filepath.Glob("agent/claude/testdata/c*-*/*.json")
	if err != nil || len(recordings) == 0 {
		t.Errorf("no recordings: %v", err)
	}
	for _, path := range recordings {
		base := strings.TrimSuffix(path, ".json")
		sent, err := os.ReadFile(base + ".stdin")
		if err != nil {
			t.Error(err)
		}
		if first, _, _ := strings.Cut(string(sent), "\n"); first+"\n" != prompt || strings.HasSuffix(filepath.Dir(path), "-unkept") {
			continue
		}
		var call struct {
			Session string
			Args    []string
			Exit    int
		}
		b, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(b, &call)
		}
		if err != nil {
			t.Error(err)
		}
		session := slices.IndexFunc(args, func(a string) bool { return a == "--session-id" || a == "--resume" }) + 1
		now := slices.Clone(args)
		now[session] = call.Session
		if !slices.Equal(now, call.Args) {
			continue
		}
		said, err := os.ReadFile(base + ".output")
		if err != nil {
			t.Error(err)
		}
		return bytes.ReplaceAll(said, []byte(call.Session), []byte(args[session])), call.Exit
	}
	return nil, 0
}

// Every live check runs on Haiku, and prints one line: ok for each whose
// recording shows its promise kept.
func TestDoctorPrintsALineForEachLiveCheck(t *testing.T) {
	f := newTestCrew(t, "git")
	// recordedClaude can't show these: the first six by their obligations in
	// contract/agent/README.md. A5 and A11 follow a message sent, or output
	// read, midway, which agent/claude's own replays show. The rest wait on
	// processes, or files they write, that a replay doesn't start.
	unshown := []string{"A5", "A6", "A8", "A9", "A11", "A16", "ending the group ends an MCP server the call started"}
	checks := f.liveChecks()
	for i, check := range claudecode.Checks() {
		t.Run(check.Name, func(t *testing.T) {
			models := make(chan string, 10)
			f.tools = tools{toolset: recordedClaude{f.fakes, t, models}}
			printed := watchTerminal(t)
			(&doctor{}).runLive(checks[i:i+1], time.Minute)
			out := printed()
			want := "  ok   " + check.Name + "\n"
			if slices.Contains(unshown, cmp.Or(check.Obligation, check.Name)) {
				want = "  FAIL " + check.Name + " — "
			}
			if !strings.HasPrefix(out, want) || strings.Count(out, "\n") != 1 {
				t.Errorf("doctor printed %q, want one line, %q", out, want)
			}
			close(models)
			calls := 0
			for model := range models {
				calls++
				if model != "haiku" {
					t.Errorf("a call ran on the model %q", model)
				}
			}
			if calls == 0 {
				t.Error("the check started no call")
			}
		})
	}
}

// doctor starts every live check at once: one that can't finish until the
// check after it has started passes.
func TestLiveChecksRunAtOnce(t *testing.T) {
	newTestCrew(t, "git")
	started := make(chan struct{})
	waits := liveCheck{"waits for the next", func(ctx context.Context, _ string) error {
		select {
		case <-started:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	starts := liveCheck{"starts", func(context.Context, string) error { close(started); return nil }}

	printed := watchTerminal(t)
	(&doctor{}).runLive([]liveCheck{waits, starts}, 5*time.Second)
	if out, want := printed(), "  ok   waits for the next\n  ok   starts\n"; out != want {
		t.Errorf("doctor printed:\n%s\nwant:\n%s", out, want)
	}
}

// A check that fails and one whose call hangs, started as doctor starts its
// calls, leave the others to finish. The one that hangs fails at the checks'
// time limit, and nothing is left of any: no process, no scratch directory.
func TestLiveChecksFinishWhenOneFailsAndOneHangs(t *testing.T) {
	requireGroups(t)
	path := os.Getenv("PATH")
	f := newTestCrew(t, "git")
	t.Setenv("PATH", path) // for systemd-run, which puts a call in its group
	pidsFile := filepath.Join(t.TempDir(), "pids")
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("CREW_TEST_SLEEP", sleepPath)
	// This binary stands in for claude: it starts a sleep that gets away from
	// the call, and echoes the prompt but never ends its turn.
	f.tools = tools{toolset: claudeStoodIn{pidsFile: pidsFile}}
	hangs := f.liveChecks()[slices.IndexFunc(agent.Contract, func(c agent.Check) bool { return c.Obligation == "A14" })]
	checks := []liveCheck{failingCheck, hangs, passingCheck}

	printed := watchTerminal(t)
	began := time.Now()
	(&doctor{}).runLive(checks, 3*time.Second)
	took := time.Since(began)
	out := printed()

	// The hung check's line says it timed out, then what its call said.
	lines := strings.SplitAfter(out, "\n")
	timedOut := "  FAIL " + hangs.name + " — timed out after 3s: "
	if len(lines) != 4 || lines[0] != "  FAIL fails — it broke\n" || lines[2] != "  ok   passes\n" ||
		!strings.HasPrefix(lines[1], timedOut) || len(lines[1]) <= len(timedOut)+1 {
		t.Errorf("doctor printed:\n%s\nwant the failing check's line, then %q and its call's error, then the passing check's", out, timedOut)
	}
	// The limit, and the moments it takes to end the hung call's group.
	if took > 10*time.Second {
		t.Errorf("the checks took %s", took)
	}
	pids, err := readPids(pidsFile)
	if err != nil {
		t.Fatalf("the hung call didn't start: %v", err)
	}
	killAtCleanup(t, pids...)
	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d of the hung call still runs:\n%s", pid, psOf(pids))
		}
	}
	nothingLeftIn(t, temp)
	nothingLeftIn(t, os.Getenv("HOME"))
	if changed := gitOut(t, f.Home, "status", "--porcelain", "--ignored"); changed != "" {
		t.Errorf("the crew home changed:\n%s", changed)
	}
}

// Two live checks that settle at once, for tests of what doctor does with
// their results.
var (
	passingCheck = liveCheck{"passes", func(context.Context, string) error { return nil }}
	failingCheck = liveCheck{"fails", func(context.Context, string) error { return errors.New("it broke") }}
)

// With the flag, doctor fails when any live check fails, and passes as plain
// doctor does when none does.
func TestDoctorFailsWhenALiveCheckFails(t *testing.T) {
	f := newTestCrew(t, "git")
	for _, tc := range []struct {
		name   string
		checks []liveCheck
		last   string
		exit   int
	}{
		{"none fails", []liveCheck{passingCheck}, "Claude Code's checks passed.", 0},
		{"one fails", []liveCheck{passingCheck, failingCheck}, "Some of Claude Code's checks failed.", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			printed := watchTerminal(t)
			err := f.checkAgents(tc.checks)
			out := printed()
			if exitCode(err) != tc.exit {
				t.Errorf("it exited %d (%v), want %d", exitCode(err), err, tc.exit)
			}
			if lines := strings.Split(strings.TrimSpace(out), "\n"); lines[len(lines)-1] != tc.last {
				t.Errorf("doctor printed:\n%s\nwant it to end %q", out, tc.last)
			}
		})
	}
}
