package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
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

// recordedAnswer is what Claude Code wrote, and exited with, when it was run
// with args and sent prompt, as if in the session args name: nil when no
// recording holds that. A recording of Claude Code without what a check needs
// (-unkept) was run with the same, and isn't one of them.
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
	// recordedClaude can't show these: the first five by their obligations in
	// contract/agent/README.md.
	unshown := []string{"A5", "A6", "A8", "A9", "A11", "ending the group ends an MCP server the call started"}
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

// A check that fails and one that hangs leave the others to finish. The one
// that hangs fails at the checks' time limit, and nothing is left of any.
func TestLiveChecksFinishWhenOneFailsAndOneHangs(t *testing.T) {
	requireGroups(t)
	path := os.Getenv("PATH")
	f := newTestCrew(t, "git")
	t.Setenv("PATH", path) // for the fake agent to run its commands
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	i := slices.IndexFunc(agent.Contract, func(c agent.Check) bool { return c.Obligation == "A14" })
	// on is the contract's check of a call with no schema, on a fake whose call
	// takes outcomes.
	on := func(name string, outcomes ...agenttest.Outcome) liveCheck {
		return liveCheck{name, func(ctx context.Context, dir string) error {
			return agent.Contract[i].Run(ctx, func() agent.Agent {
				a := agenttest.New()
				for _, o := range outcomes {
					a.Then(o)
				}
				return a
			}, dir)
		}}
	}
	hangs := on("hangs", agenttest.Holds())
	held := make(chan bool, 1) // whether the hanging check's call ran a command
	checks := []liveCheck{on("fails", agenttest.Exits()), {"hangs", func(ctx context.Context, dir string) error {
		go func() {
			running := false
			for ctx.Err() == nil && !running {
				working, err := proc.WorkingIn(dir)
				running = err == nil && len(working[dir]) > 0
				time.Sleep(50 * time.Millisecond)
			}
			held <- running
		}()
		return hangs.run(ctx, dir)
	}}, on("passes")}

	printed := watchTerminal(t)
	(&doctor{}).runLive(checks, 3*time.Second)
	out := printed()

	lines := strings.Split(out, "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "  FAIL fails — the call exited too soon") ||
		lines[1] != "  FAIL hangs — timed out after 3s" || lines[2] != "  ok   passes" {
		t.Errorf("doctor printed:\n%s", out)
	}
	if !<-held {
		t.Error("the hanging check's call ran nothing, so nothing shows doctor ends it")
	}
	if working, err := proc.WorkingIn(temp); err != nil || len(working[temp]) > 0 {
		t.Errorf("processes %v of the checks are still running (%v)", working[temp], err)
	}
	nothingLeftIn(t, temp)
	nothingLeftIn(t, os.Getenv("HOME"))
	if changed := gitOut(t, f.Home, "status", "--porcelain", "--ignored"); changed != "" {
		t.Errorf("the crew home changed:\n%s", changed)
	}
}
