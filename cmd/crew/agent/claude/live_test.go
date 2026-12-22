package claude_test

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// live has TestClaudeKeepsTheLiveContract run the Contract's checks that a
// replay can't show (liveOnly) against real Claude Code, on Haiku. No test or
// suite passes it (CLAUDE.md): it's for the user to run.
var live = flag.Bool("live", false, "run the Contract's checks that a replay can't show against real Claude Code, on Haiku")

// Claude Code's implementation keeps each promise of the Contract that only a
// live run can show.
func TestClaudeKeepsTheLiveContract(t *testing.T) {
	if !*live {
		t.Skip("runs real Claude Code: run with -live")
	}
	withoutSession(t)
	for _, o := range liveOnly {
		t.Run(o, func(t *testing.T) {
			cc := contractCaseFor(t, o)
			ctx, cancel := context.WithTimeout(context.Background(), checkLiveLimit)
			defer cancel()
			dir := t.TempDir()
			impl := wrapped(cc.check.Implementation(startClaude, dir), func(a agent.Agent) agent.Agent {
				return liveAgent{Agent: a.(*claude.Agent), obligation: o, dir: dir}
			})
			if err := cc.check.Run(ctx, impl, dir); err != nil {
				t.Error(err)
			}
		})
	}
}

// liveAgent is Claude Code's implementation, run live for the check of
// obligation in dir, whose process to start a call (agent.Starter) is this test
// program, run again in dir with liveStarterEnv set to obligation.
type liveAgent struct {
	*claude.Agent
	obligation, dir string
}

const liveStarterEnv = "CREW_LIVE_STARTER"

func (a liveAgent) StarterCommand() (*exec.Cmd, error) {
	cmd, err := agenttest.Again(liveStarterEnv, a.obligation)
	if err == nil {
		cmd.Dir = a.dir
	}
	return cmd, err
}

func TestMain(m *testing.M) {
	if o := os.Getenv(liveStarterEnv); o != "" {
		os.Exit(serveLiveStarter(o))
	}
	os.Exit(m.Run())
}

// serveLiveStarter is a liveAgent's process to start a call of the check of
// obligation o: it starts claude with startClaude, as the agent the check
// made in its directory, the process's own, would. It returns the process's
// exit status.
func serveLiveStarter(o string) int {
	err := func() error {
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		for _, check := range claude.Checks() {
			if check.Obligation == o {
				return agent.ServeStarter(check.Implementation(startClaude, dir).New())
			}
		}
		return fmt.Errorf("the Contract has no check %s", o)
	}()
	if err != nil {
		fmt.Fprint(os.Stderr, err)
		return 1
	}
	return 0
}
