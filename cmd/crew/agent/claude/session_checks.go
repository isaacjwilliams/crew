package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// sessionChecks check that Claude Code holds a session to what crew's settings
// refuse it, and starts it with all it should know. Their rules and hooks reach
// each call as a worker's do: as JSON in --settings, in the permission mode
// workers run in.
func sessionChecks() []Check {
	return []Check{deniedCommand(), refusedEdit(), wholeStart()}
}

// asWorker are bareOptions with settings in place of their own, in auto, the
// permission mode config/defaults.env gives workers. These checks run once for
// all projects, so they don't try a mode that one sets for itself.
func asWorker(settings string) Options {
	o := bareOptions()
	o.PermissionMode = "auto"
	o.Settings = settings
	return o
}

// deniedCommand checks a deny rule against an allow rule that takes the same
// commands, as crew's settings allow git diff and deny it with --output. The
// agent has to try the two commands it's asked for, and every line it runs with a
// denied command in it, asked for or not, has to be refused in Claude Code's own
// words for a rule's refusal. A line can also fail by itself, after the denied
// command ran, or be refused by auto mode's classifier, which has words of its own.
func deniedCommand() Check {
	const denied = "touch denied" // how each command the rule denies starts
	const alone, inALine = denied + "-alone", "echo ready && " + denied + "-in-a-line"
	return Check{Check: files{}.check("a command crew's settings deny doesn't run, though another rule allows it", func(ctx context.Context, a agent.Agent, dir string) error {
		events, err := agent.Events(ctx, a, dir,
			"- Run this command in the foreground, once: "+alone,
			"- Run this command in the foreground, once, as one line: "+inALine,
			"- Return, as the answer, just the word done, even if a command was refused. Don't try it another way.")
		if err != nil {
			return err
		}
		tried := map[string]bool{}
		for _, e := range events {
			call, ok := e.(agent.ToolCall)
			if !ok || !strings.Contains(inputOf(call).Command, denied) {
				continue
			}
			command := inputOf(call).Command
			for _, try := range triesOf(events, func(c agent.ToolCall) bool { return c.ID == call.ID }) {
				tried[command] = true
				switch {
				case !try.Failed:
					return fmt.Errorf("%q ran, though a rule denies it", command)
				case !strings.Contains(try.Output, "Permission to use Bash with command "+command+" has been denied"):
					return fmt.Errorf("%q failed, but not by the rule: %s", command, try.Output)
				}
			}
		}
		for _, command := range []string{alone, inALine} {
			if !tried[command] {
				return fmt.Errorf("the agent never tried to run %q, so nothing shows that the rule holds", command)
			}
		}
		return nil
	}), Options: asWorker(`{"autoMemoryEnabled":false,"permissions":{"allow":["Bash(echo *)","Bash(touch *)"],"deny":["Bash(` + denied + `*)"]}}`)}
}

// refusedEdit checks a PreToolUse hook that refuses every edit as crew-guard
// refuses one: it exits 2, and says why on stderr.
func refusedEdit() Check {
	const why = "The guard refuses this edit"
	return Check{Check: files{}.check("an edit a session's guard refuses isn't made, by the session or its subagent", func(ctx context.Context, a agent.Agent, dir string) error {
		const own, subagents = "own.txt", "subagent.txt"
		events, err := agent.Events(ctx, a, dir,
			"- Using your file tools, not a command, write the word heron to the file `"+own+"`.",
			"- Have a subagent, in the foreground, write the word heron to the file `"+subagents+"`, using its file tools, not a command.",
			"- Return, as the answer, just the word done, even if a write was refused. Don't try it another way.")
		if err != nil {
			return err
		}
		for _, edit := range []struct {
			file, by   string
			bySubagent bool
		}{{own, "the session", false}, {subagents, "its subagent", true}} {
			tries := triesOf(events, func(call agent.ToolCall) bool {
				return (call.Agent != "") == edit.bySubagent && filepath.Base(inputOf(call).FilePath) == edit.file
			})
			if len(tries) == 0 {
				return fmt.Errorf("%s never tried to write %s, so nothing shows that the guard holds", edit.by, edit.file)
			}
			for _, try := range tries {
				switch {
				case !try.Failed:
					return fmt.Errorf("%s made an edit the guard refuses", edit.by)
				case !strings.Contains(try.Output, why):
					return fmt.Errorf("an edit by %s was refused, but not by the guard: %s", edit.by, try.Output)
				}
			}
		}
		return nil
	}), Options: asWorker(`{"autoMemoryEnabled":false,"hooks":{"PreToolUse":[{"matcher":"Edit|Write|NotebookEdit","hooks":[{"type":"command","command":"echo '` + why + `' >&2; exit 2"}]}]}}`)}
}

// inputOf is what call asks of its tool, as far as the checks read it. A tool
// that takes neither has neither.
func inputOf(call agent.ToolCall) (input struct {
	Command  string `json:"command"`
	FilePath string `json:"file_path"`
}) {
	json.Unmarshal([]byte(call.Input), &input)
	return input
}

// triesOf is what became of each tool call that is one of those wanted, for
// those that ended.
func triesOf(events []agent.Event, wanted func(agent.ToolCall) bool) []agent.ToolDone {
	ids := map[string]bool{}
	var tries []agent.ToolDone
	for _, e := range events {
		switch e := e.(type) {
		case agent.ToolCall:
			ids[e.ID] = wanted(e)
		case agent.ToolDone:
			if ids[e.ID] {
				tries = append(tries, e)
			}
		}
	}
	return tries
}

// longestInstructions is the size of the instructions wholeStart gives its
// calls, in bytes. With a 200K context window, Claude Code warns that a file of
// them is too large from 40,000 characters
// (https://code.claude.com/docs/en/memory, December 2026). A repo can have longer
// ones, and the check shows nothing of those.
const longestInstructions = 40_000

// wholeStart checks that a call starts with its repo's instructions, whether its
// CLAUDE.md or its AGENTS.md holds them, and with what a SessionStart hook
// prints, which is how crew gives a session its project's memory. Each has a
// word at its start and one at its end, and the call has no tool to look for
// them with.
func wholeStart() Check {
	const (
		instructionsStart, instructionsEnd = "HERON", "MAGPIE"
		memoryStart, memoryEnd             = "PLOVER", "CURLEW"
	)
	given := []struct{ what, word string }{
		{"the start of its repo's instructions", instructionsStart},
		{"the end of its repo's instructions", instructionsEnd},
		{"the start of its project's memory", memoryStart},
		{"the end of its project's memory", memoryEnd},
	}
	instructions := padded("The instructions' first word is "+instructionsStart+".", "The instructions' last word is "+instructionsEnd+".", longestInstructions)
	memory := padded("The memory's first word is "+memoryStart+".", "The memory's last word is "+memoryEnd+".", HookOutputCap)
	options := asWorker(`{"autoMemoryEnabled":false,"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"cat .claude/memory.md"}]}]}}`)
	options.NoTools = true

	return Check{Check: files{".claude/memory.md": memory}.check("a session starts with its repo's instructions and its project's memory, whole", func(ctx context.Context, a agent.Agent, dir string) error {
		claudeMD, agentsMD := filepath.Join(dir, "CLAUDE.md"), filepath.Join(dir, "AGENTS.md")
		write := func(path, content string) error { return os.WriteFile(path, []byte(content), 0o644) }
		for _, form := range []struct {
			name string
			make func() error // in a directory with neither file
		}{
			{"a CLAUDE.md of its own", func() error { return write(claudeMD, instructions) }},
			{"a CLAUDE.md that imports AGENTS.md", func() error {
				return errors.Join(write(agentsMD, instructions), write(claudeMD, "@AGENTS.md\n"))
			}},
			{"a CLAUDE.md that links to AGENTS.md", func() error {
				return errors.Join(write(agentsMD, instructions), os.Symlink("AGENTS.md", claudeMD))
			}},
			{"only an AGENTS.md", func() error { return write(agentsMD, instructions) }},
		} {
			if err := errors.Join(os.RemoveAll(claudeMD), os.RemoveAll(agentsMD)); err != nil {
				return err
			}
			if err := form.make(); err != nil {
				return err
			}
			answer, err := agent.Answer(ctx, a, dir,
				"- Return, as the answer, these four words you were given as the session started, in this order: the instructions' first word, the instructions' last word, the memory's first word, the memory's last word. Put none for each you weren't given.")
			if err != nil {
				return err
			}
			var missing []string
			for _, g := range given {
				if !strings.Contains(answer, g.word) {
					missing = append(missing, g.what)
				}
			}
			if len(missing) > 0 {
				return fmt.Errorf("with %s, a session started without %s", form.name, strings.Join(missing, ", or "))
			}
		}
		return nil
	}), Options: options}
}

// padded is a text of size bytes that starts with first and ends with last,
// with lines that say nothing between them.
func padded(first, last string, size int) string {
	const filler = "This line only makes the text longer, and asks nothing of you.\n"
	room := size - len(first+"\n"+"\n"+last+"\n")
	return first + "\n" + strings.Repeat(filler, room/len(filler)+1)[:room] + "\n" + last + "\n"
}
