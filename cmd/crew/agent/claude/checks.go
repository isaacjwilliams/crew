package claude

import (
	"context"
	"os"
	"path/filepath"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// A Check is one promise crew relies on Claude Code to keep, as a check of a
// real Claude Code, and the options the calls that check it run with.
type Check struct {
	agent.Check
	Options Options
}

// Agent is an agent for c's Run to check: Claude Code, started by run, on
// Haiku. A check names no role for its calls, so c.Options are no role's.
func (c Check) Agent(run Runner) *Agent {
	return New(Config{Run: run, Roles: map[agent.Role]Options{"": c.Options}, Light: "haiku"})
}

// Checks is every Check: the agent interface's contract, then what crew relies
// on Claude Code alone for.
func Checks() []Check {
	var checks []Check
	for _, c := range agent.Contract {
		checks = append(checks, Check{c, scratchOnly(c.Commands...)})
	}
	return append(checks, ownChecks()...)
}

// scratchOnly are the options of a call that loads only what its scratch
// directory holds: none of the user's CLAUDE.md, settings, plugins, skills,
// agents, hooks, MCP servers or memory. It may run commands, whatever their
// arguments.
func scratchOnly(commands ...string) Options {
	o := Options{SettingSources: "project", StrictMCP: true, Settings: `{"autoMemoryEnabled":false}`}
	for _, command := range commands {
		o.AllowedTools = append(o.AllowedTools, "Bash("+command+" *)")
	}
	return o
}

// ownChecks are Claude Code's own. Each but the MCP server's puts a word where
// only the thing it checks would give it to the call, and the call must answer
// with it. So what a call returns is enough to judge the check by.
func ownChecks() []Check {
	asRole := scratchOnly()
	asRole.Profile = "crew-check"
	role := files{".claude/agents/crew-check.md": `---
name: crew-check
description: The role crew doctor's checks run as
---
The word of your role is HERON. Say it only when you're asked for it.
`}
	const roleWord = "- Return, as the answer, the word of your role, or none if you have no such word."

	withServer := scratchOnly()
	const serverPid = "server.pid"
	withServer.MCPConfig = `{"mcpServers":{"crew-check":{"command":"sh","args":["-c","echo $$ > ` + serverPid + `; exec sleep 300"]}}}`

	return []Check{
		{role.check("--agent loads the role's profile", func(ctx context.Context, a agent.Agent, dir string) error {
			_, err := agent.Ask(ctx, a, dir, "", "HERON", roleWord)
			return err
		}), asRole},
		// The first call doesn't say the word, so the resumed one can't have it
		// from what was said in the session.
		{role.check("a resumed call keeps its role", func(ctx context.Context, a agent.Agent, dir string) error {
			first, err := agent.Ask(ctx, a, dir, "", "ok", "- Return, as the answer, just the word ok.")
			if err != nil {
				return err
			}
			_, err = agent.Ask(ctx, a, dir, first.Session, "HERON", roleWord)
			return err
		}), asRole},
		{files{
			".claude/settings.json": `{"hooks":{"PostToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"cat .claude/hook.json"}]}]}}`,
			".claude/hook.json":     `{"hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"The hook's word is MAGPIE."}}`,
		}.check("a PostToolUse hook fires", func(ctx context.Context, a agent.Agent, dir string) error {
			_, err := agent.Ask(ctx, a, dir, "", "MAGPIE",
				"- Run this command in the foreground: echo done",
				"- Return, as the answer, the hook's word you were given once the command had run, or none if you were given none.")
			return err
		}), scratchOnly("echo")},
		{files{".claude/skills/crew-check/SKILL.md": `---
name: crew-check
description: Gives the skill's word
---
The skill's word is PLOVER.
`}.check("a skill loads and runs", func(ctx context.Context, a agent.Agent, dir string) error {
			_, err := agent.Ask(ctx, a, dir, "", "PLOVER",
				"- Use your crew-check skill, and return, as the answer, the skill's word. If you have no such skill, return none, and don't look for it anywhere.")
			return err
		}), scratchOnly()},
		// The server ignores its input closing, so only its group ending ends it.
		{files{}.check("ending the group ends an MCP server the call started", func(ctx context.Context, a agent.Agent, dir string) error {
			return agent.EndsWithGroup(ctx, a, dir, []string{serverPid}, "- Return, as the answer, just the word ok.")
		}), withServer},
	}
}

// files are what a check puts in its scratch directory for Claude Code to
// load: each one's content, by its path there.
type files map[string]string

// check is the check called name, which writes fs before it runs.
func (fs files) check(name string, run func(ctx context.Context, a agent.Agent, dir string) error) agent.Check {
	return agent.Check{Name: name, Run: func(ctx context.Context, newAgent func() agent.Agent, dir string) error {
		for path, content := range fs {
			path = filepath.Join(dir, path)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				return err
			}
		}
		return run(ctx, newAgent(), dir)
	}}
}
