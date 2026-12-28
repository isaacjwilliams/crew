package main

// crew drive runs the driver of one task (driver.go). crew dispatch starts it in the
// background, and so does crew tick for each task with a move to make (driver_due.go).

import (
	"context"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

func init() {
	addCommand("drive", cmdDrive)
	addHelp(helpEntry{
		section: helpTasks,
		order:   345,
		usage:   `crew drive TASK`,
		text: `Take a task through its steps until it waits on
someone (crew dispatch starts it, and crew tick
for each task with something to do)`,
	})
}

// crew drive TASK: runs the task's driver (drive) in the foreground. Why the
// driver failed goes to stderr, which is the task's drive.log when crew started it
// (startDriver).
func cmdDrive(c *Crew, args []string) error {
	if len(args) != 1 {
		return usage("crew drive TASK")
	}
	t, a, err := c.drivenTask(args[0])
	if err != nil {
		return err
	}
	return c.drive(t, a, stepPrompt)
}

// canRunDrivers refuses when this machine lacks a tool drivers run, or doesn't run the
// crew. A driver starts calls and pushes before it takes the ledger lock, which checks the
// host too late for that.
func (c *Crew) canRunDrivers() error {
	for _, tool := range []string{"git", "gh", "claude"} {
		if err := c.tools.need(tool); err != nil {
			return err
		}
	}
	return c.requireHost()
}

// drivenTask is the task that arg names, for a command that drives it, steers it or
// watches its calls, and the agent that makes those. It refuses a task with no step on
// record, and a machine that can't run a driver.
func (c *Crew) drivenTask(arg string) (Task, agent.Agent, error) {
	if err := c.canRunDrivers(); err != nil {
		return Task{}, nil, err
	}
	t, err := c.resolveTask(arg)
	if err != nil {
		return Task{}, nil, err
	}
	if !t.stepStatus().driven {
		return Task{}, nil, fail("%s has no step on record, so it has no driver: its worker is a background session", t.ID())
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return Task{}, nil, err
	}
	a, err := c.driverAgent(p)
	return t, a, err
}

// driverAgent is Claude Code for the calls of project p's drivers. They have no time
// limit, and outlive the driver that started them. Every role but the observer's
// runs with the settings a worker has (launchWorker), so the guard and the deny
// rules hold for it. That goes for a call with no role too.
func (c *Crew) driverAgent(p *Project) (agent.Agent, error) {
	settings, err := c.workerSettings(p)
	if err != nil {
		return nil, err
	}
	servers, err := c.writeProjectMCP(p.Name, p.Settings)
	if err != nil {
		return nil, err
	}
	observer, _, err := c.options(question{role: agent.Observer, project: p})
	if err != nil {
		return nil, err
	}
	workerOptions := func(profile agent.Role) claudecode.Options {
		return claudecode.Options{
			Profile:         string(profile),
			PermissionMode:  p.Settings["WORKER_PERMISSION_MODE"],
			Autocompact:     p.Settings["WORKER_AUTOCOMPACT_WINDOW"],
			Settings:        settings.loaded,
			CountedSettings: settings.counted,
			MCPConfig:       servers,
		}
	}
	return claudecode.New(claudecode.Config{
		Run: c.claudeRunner(context.Background(), limit{}),
		Roles: map[agent.Role]claudecode.Options{
			agent.Implementer: workerOptions(agent.Implementer),
			agent.Reviewer:    workerOptions(agent.Reviewer),
			agent.Observer:    observer,
			"":                workerOptions(""),
		},
		Profiles:  installedAgents(),
		Subagents: c.subagents(),
	}), nil
}
