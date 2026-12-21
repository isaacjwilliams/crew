package claude_test

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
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
			ctx, cancel := context.WithTimeout(context.Background(), checkRecordLimit)
			defer cancel()
			if err := cc.check.Run(ctx, func() agent.Agent { return liveAgent{cc.agent(startClaude)} }, t.TempDir()); err != nil {
				t.Error(err)
			}
		})
	}
}

// liveAgent is Claude Code's implementation, run live, whose process to start
// a call (agent.Starter) is this test program, run again with liveStarterEnv
// set.
type liveAgent struct{ *claude.Agent }

const liveStarterEnv = "CREW_LIVE_STARTER"

func (liveAgent) StarterCommand() (*exec.Cmd, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), liveStarterEnv+"=1")
	return cmd, nil
}

func TestMain(m *testing.M) {
	if os.Getenv(liveStarterEnv) != "" {
		os.Exit(serveLiveStarter())
	}
	os.Exit(m.Run())
}

// serveLiveStarter is a liveAgent's process to start a call: it starts claude
// with startClaude, with the flags the checks' calls have. It returns the
// process's exit status.
func serveLiveStarter() int {
	flags, err := checkFlags()
	if err == nil {
		err = agent.ServeStarter(contractCase{flags: flags}.agent(startClaude))
	}
	if err != nil {
		fmt.Fprint(os.Stderr, err)
		return 1
	}
	return 0
}
