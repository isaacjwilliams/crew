package claude

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// A Check is one promise crew relies on Claude Code to keep, as a check of a
// real Claude Code, and the options the calls that check it run with.
type Check struct {
	agent.Check
	Options Options
	// Light is the model a call that asks for agent.Light runs on: Haiku,
	// the cheapest, when it's "".
	Light string
}

// Implementation is Claude Code's, for c's Run to check in dir: its agents
// run claude with run, on c.Light when a call asks for agent.Light, each call
// with c.Options. It gives a role instructions as the role's profile, in dir's
// .claude/agents, where Claude Code loads it from, and runs the role's calls
// as that profile. The model it names is Haiku, which keeps its spend under
// its full name.
func (c Check) Implementation(run Runner, dir string) agent.Implementation {
	profiles := filepath.Join(dir, ".claude", "agents")
	// Every agent shares these, so each sees what Instruct adds.
	roles := map[agent.Role]Options{
		"":   c.Options,
		bare: bareOptions(), // LoadsOnlyWhatsKept's first call, which shows what Claude Code ships
	}
	return agent.Implementation{
		New: func() agent.Agent {
			return New(Config{Run: run, Roles: roles, Profiles: profiles, Light: cmp.Or(c.Light, "haiku")})
		},
		Instruct: func(role agent.Role, instructions string) error {
			o := c.Options
			o.Profile = string(role)
			roles[role] = o
			if err := os.MkdirAll(profiles, 0o755); err != nil {
				return err
			}
			profile := fmt.Sprintf("---\nname: %s\ndescription: The %s of crew's contract checks\n---\n\n%s\n", role, role, instructions)
			return os.WriteFile(filepath.Join(profiles, string(role)+".md"), []byte(profile), 0o644)
		},
		Model: agent.Model{Name: "haiku", UsagePrefix: "claude-haiku-"},
	}
}

// Checks is every Check but LoadsOnlyWhatsKept, which needs a project's
// settings: the agent interface's contract, then what crew relies on Claude
// Code alone for.
func Checks() []Check {
	var checks []Check
	for _, c := range agent.Contract {
		checks = append(checks, contractCheck(c))
	}
	return slices.Concat(checks, ownChecks(), sessionChecks())
}

// contractCheck is c, its calls run with only what their scratch directory
// holds. A19's calls are let edit files as Claude Code lets them in its
// working directories, which the extra directories it's given join, and may
// run no rule that names a path: a call that may reach any path would pass
// with the directories left out, and the check would show nothing. A20's one call asks for Haiku by name, where the others ask for
// agent.Light, so its default and light model are Sonnet: a call that ran on
// either in Haiku's place shows in its usage.
func contractCheck(c agent.Check) Check {
	check := Check{Check: c, Options: ScratchOnly(c.Commands...)}
	if c.Obligation == "A19" {
		check.Options.PermissionMode = "acceptEdits"
		check.Options.DenyPrompts = true
	}
	if c.Obligation == "A20" {
		check.Options.Settings = `{"autoMemoryEnabled":false,"model":"sonnet"}`
		check.Light = "sonnet"
	}
	return check
}

// ScratchOnly are the options of a call that loads only what its scratch
// directory holds: none of the user's CLAUDE.md, settings, plugins, skills,
// agents, hooks, MCP servers or memory. It may run commands, whatever their
// arguments.
func ScratchOnly(commands ...string) Options {
	o := Options{SettingSources: "project", StrictMCP: true, Settings: `{"autoMemoryEnabled":false}`}
	for _, command := range commands {
		o.AllowedTools = append(o.AllowedTools, "Bash("+command+" *)")
	}
	return o
}

// bare is the role of a call that loads nothing of the user's (bareOptions), so
// what it loads is what Claude Code ships.
const bare agent.Role = "bare"

// bareOptions are ScratchOnly's, for a call that leaves no transcript.
func bareOptions() Options {
	o := ScratchOnly()
	o.Unsaved = true
	return o
}

// ownChecks are Claude Code's own. Each but the MCP server's puts a word where
// only the thing it checks would give it to the call, and the call must answer
// with it. So what a call returns is enough to judge the check by.
func ownChecks() []Check {
	asRole := ScratchOnly()
	asRole.Profile = "crew-check"
	role := files{".claude/agents/crew-check.md": `---
name: crew-check
description: The role crew doctor's checks run as
---
The word of your role is HERON. Say it only when you're asked for it.
`}
	const roleWord = "- Return, as the answer, the word of your role, or none if you have no such word."

	withServer := ScratchOnly()
	const serverPid = "server.pid"
	withServer.MCPConfig = `{"mcpServers":{"crew-check":{"command":"sh","args":["-c","echo $$ > ` + serverPid + `; exec sleep 300"]}}}`

	return []Check{
		{Check: role.check("--agent loads the role's profile", func(ctx context.Context, a agent.Agent, dir string) error {
			_, err := agent.Ask(ctx, a, dir, "", "HERON", roleWord)
			return err
		}), Options: asRole},
		// The first call doesn't say the word, so the resumed one can't have it
		// from what was said in the session.
		{Check: role.check("a resumed call keeps its role", func(ctx context.Context, a agent.Agent, dir string) error {
			first, err := agent.Ask(ctx, a, dir, "", "ok", "- Return, as the answer, just the word ok.")
			if err != nil {
				return err
			}
			_, err = agent.Ask(ctx, a, dir, first.Session, "HERON", roleWord)
			return err
		}), Options: asRole},
		{Check: files{
			".claude/settings.json": `{"hooks":{"PostToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"cat .claude/hook.json"}]}]}}`,
			".claude/hook.json":     `{"hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"The hook's word is MAGPIE."}}`,
		}.check("a PostToolUse hook fires", func(ctx context.Context, a agent.Agent, dir string) error {
			_, err := agent.Ask(ctx, a, dir, "", "MAGPIE",
				"- Run this command in the foreground: echo done",
				"- Return, as the answer, the hook's word you were given once the command had run, or none if you were given none.")
			return err
		}), Options: ScratchOnly("echo")},
		{Check: files{".claude/skills/crew-check/SKILL.md": `---
name: crew-check
description: Gives the skill's word
---
The skill's word is PLOVER.
`}.check("a skill loads and runs", func(ctx context.Context, a agent.Agent, dir string) error {
			_, err := agent.Ask(ctx, a, dir, "", "PLOVER",
				"- Use your crew-check skill, and return, as the answer, the skill's word. If you have no such skill, return none, and don't look for it anywhere.")
			return err
		}), Options: ScratchOnly()},
		// The server ignores its input closing, so only its group ending ends it.
		{Check: files{}.check("ending the group ends an MCP server the call started", func(ctx context.Context, a agent.Agent, dir string) error {
			return agent.EndsWithGroup(ctx, a, dir, []string{serverPid}, "- Return, as the answer, just the word ok.")
		}), Options: withServer},
	}
}

// files are what a check puts in its scratch directory for Claude Code to
// load: each one's content, by its path there.
type files map[string]string

// check is the check called name, which writes fs before it runs.
func (fs files) check(name string, run func(ctx context.Context, a agent.Agent, dir string) error) agent.Check {
	return agent.Check{Name: name, Run: func(ctx context.Context, impl agent.Implementation, dir string) error {
		for path, content := range fs {
			path = filepath.Join(dir, path)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				return err
			}
		}
		return run(ctx, impl.New(), dir)
	}}
}
