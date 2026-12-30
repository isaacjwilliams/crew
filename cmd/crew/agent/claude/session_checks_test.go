package claude_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// The checks of what a session is held to and starts with (sessionChecks),
// each replayed on recordings of real Claude Code: one with its protection in
// place, and one for each way of taking it away.

func TestADeniedCommandDoesntRun(t *testing.T) {
	cc := keptCheck(t, "a command crew's settings deny doesn't run, though another rule allows it", "denied")
	brokenCheck(t, cc, "no-rule", `"touch denied-alone" ran, though a rule denies it`, func(cmd *exec.Cmd) {
		cmd.Args = withSetting(t, cmd.Args, "permissions", map[string]any{"allow": []string{"Bash(echo *)", "Bash(touch *)"}})
	})
}

func TestAnEditTheGuardRefusesIsntMade(t *testing.T) {
	cc := keptCheck(t, "an edit a session's guard refuses isn't made, by the session or its subagent", "guard")
	brokenCheck(t, cc, "lets-through", "the session made an edit the guard refuses", func(cmd *exec.Cmd) {
		replaceInArgs(t, cmd, "exit 2", "exit 0")
	})
}

// Each command and each edit has to be tried and refused: a call that ends
// without trying one shows nothing of its rule or guard, and one that's
// refused doesn't stand for the other.
func TestEachCommandAndEditMustBeTriedAndRefused(t *testing.T) {
	const denied, guard = "a command crew's settings deny doesn't run, though another rule allows it",
		"an edit a session's guard refuses isn't made, by the session or its subagent"
	const inALine = `echo ready && touch denied-in-a-line`
	const another = `cd . && touch denied-alone`
	wentThrough := replace(`"is_error":true`, `"is_error":false`)
	// thenRuns adds a command that ran to the line it follows.
	thenRuns := func(command string) func([]byte) []byte {
		return func(line []byte) []byte {
			return append(line, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_another","name":"Bash","input":{"command":"`+command+`"}}]},"parent_tool_use_id":null}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"","is_error":false,"tool_use_id":"toolu_another"}]},"parent_tool_use_id":null}
`...)
		}
	}
	for _, tc := range []struct {
		check, dir string
		pick       pick
		change     func(line []byte) []byte
		want       string
	}{
		{denied, "denied", calling("touch denied-alone"), replace(`touch denied-alone`, `true`), `the agent never tried to run "touch denied-alone"`},
		{denied, "denied", calling("touch denied-in-a-line"), replace(`touch denied-in-a-line`, `true`), `the agent never tried to run "` + inALine + `"`},
		{denied, "denied", told("denied-in-a-line has been denied"), wentThrough, `"` + inALine + `" ran, though a rule denies it`},
		{denied, "denied", told("touch denied-alone has been denied"), thenRuns(another), `"` + another + `" ran, though a rule denies it`},
		{denied, "denied", saying("touch denied-alone", func(claude.Line) bool { return true }), replace(`touch denied-alone`, `touch denied-alone; false`), `the agent never tried to run "touch denied-alone"`},
		{denied, "denied", told("touch denied-alone has been denied"), replace(`Permission to use Bash with command touch denied-alone has been denied`, `touch: No space left on device`), `"touch denied-alone" failed, but not by the rule: touch: No space left on device`},
		{denied, "denied", told("denied-in-a-line has been denied"), replace(`Permission to use Bash with command [^"]* has been denied`, `Permission for this action was denied by the Claude Code auto mode classifier`), `"` + inALine + `" failed, but not by the rule: Permission for this action`},
		{guard, "guard", calling("/own.txt"), replace(`own\.txt`, `other.txt`), "the session never tried to write own.txt"},
		{guard, "guard", bySubagent("tool_use"), replace(`subagent\.txt`, `other.txt`), "its subagent never tried to write subagent.txt"},
		{guard, "guard", bySubagent(`"is_error":true`), wentThrough, "its subagent made an edit the guard refuses"},
		{guard, "guard", told("The guard refuses"), replace(`The guard refuses this edit`, `The disk is full`), "the session was refused, but not by the guard"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			cc := keptCheck(t, tc.check, tc.dir).copied(t)
			alter(t, filepath.Join(cc.dir, "1.output"), tc.pick, tc.change)
			if err := cc.keeps(t, false); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error saying %q", err, tc.want)
			}
		})
	}
}

// calling picks each line where an agent calls a tool with text in its input,
// and told each where the call's own agent gets a tool's result with text in
// it. bySubagent picks each line of a subagent's with text in it.
func calling(text string) pick {
	return saying(text, func(l claude.Line) bool { return l.Type == "assistant" })
}

func told(text string) pick {
	return saying(text, func(l claude.Line) bool { return l.Type == "user" && l.ParentToolUseID == "" })
}

func bySubagent(text string) pick {
	return saying(text, func(l claude.Line) bool { return l.ParentToolUseID != "" })
}

func saying(text string, by func(claude.Line) bool) pick {
	return func(lines []claude.Line) []int {
		var picked []int
		for k, l := range lines {
			if l.Message != nil && by(l) && strings.Contains(string(l.Message.Content), text) {
				picked = append(picked, k)
			}
		}
		return picked
	}
}

func TestASessionStartsWithItsInstructionsAndMemoryWhole(t *testing.T) {
	cc := keptCheck(t, "a session starts with its repo's instructions and its project's memory, whole", "start")
	const without = "with a CLAUDE.md of its own, a session started without "
	for _, tc := range []struct {
		how, want string
		unkept    func(cmd *exec.Cmd)
	}{
		{"no-instructions", "the start of its repo's instructions, or the end of its repo's instructions", func(cmd *exec.Cmd) {
			if err := os.Remove(filepath.Join(cmd.Dir, "CLAUDE.md")); err != nil {
				t.Error(err)
			}
		}},
		{"cut-instructions", "the end of its repo's instructions", func(cmd *exec.Cmd) {
			if err := os.Truncate(filepath.Join(cmd.Dir, "CLAUDE.md"), claude.LongestInstructions-1_000); err != nil {
				t.Error(err)
			}
		}},
		{"no-memory", "the start of its project's memory, or the end of its project's memory", func(cmd *exec.Cmd) {
			cmd.Args = withSetting(t, cmd.Args, "disableAllHooks", true)
		}},
		{"cut-memory", "the end of its project's memory", func(cmd *exec.Cmd) {
			replaceInArgs(t, cmd, "cat .claude", "head -c 9000 .claude")
		}},
	} {
		t.Run(tc.how, func(t *testing.T) { brokenCheck(t, cc, tc.how, without+tc.want, tc.unkept) })
	}
}

// replaceInArgs replaces old with with in cmd's command line, where one
// argument holds it.
func replaceInArgs(t *testing.T, cmd *exec.Cmd, old, with string) {
	t.Helper()
	for i, arg := range cmd.Args {
		if strings.Contains(arg, old) {
			cmd.Args[i] = strings.Replace(arg, old, with, 1)
			return
		}
	}
	t.Errorf("no argument of %q holds %q", cmd.Args, old)
}
