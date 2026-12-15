package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
)

// The summary call gives Haiku the command to word and nothing to act on it
// with: no tools, built-in or MCP, no saved session, none of the user's
// customizations, and no repo around it.
func TestTheSummaryCallCanOnlyWordTheCommand(t *testing.T) {
	c := statusLedger(t)
	inALeadsSession(t)
	c.commandSummary(context.Background(), "bin/rails server") // the tools' fake claude answers nothing
	call := theCall(t, c)
	want := []string{"--model", "haiku", "--safe-mode", "--tools", "", "--disallowedTools", "mcp__*",
		"--strict-mcp-config", "--no-session-persistence"}
	if !slices.Equal(call.Args, want) {
		t.Errorf("the summary ran claude with %q, want %q", call.Args, want)
	}
	if call.Dir != os.TempDir() || call.Prompt != summaryPrompt("bin/rails server") {
		t.Errorf("the summary ran in %q, asked %q; want %q, away from any repo, asked to word the command", call.Dir, call.Prompt, os.TempDir())
	}
}

// The summary is Haiku's answer, trimmed.
func TestTheSummaryIsHaikusAnswer(t *testing.T) {
	c := statusLedger(t)
	agentAnswering(c, "  runs the Rails server\n")
	if got := c.commandSummary(context.Background(), "bin/rails server"); got != "runs the Rails server" {
		t.Errorf("summary = %q, want %q", got, "runs the Rails server")
	}
}

// The summary is nothing when claude fails, answers nothing or isn't
// installed, so the strip goes by the command. No summary leaves its output
// behind.
func TestTheSummaryIsNothingWhenNoneCanBeHad(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	for name, outcome := range map[string]agenttest.Outcome{
		"claude fails":           agenttest.EndsWith(agent.Failed{Why: "API Error: 529 Overloaded"}),
		"claude answers nothing": agenttest.Answers(" \n"),
	} {
		c := statusLedger(t)
		a := agenttest.New()
		a.Then(outcome)
		c.agent = a
		if got := c.commandSummary(context.Background(), "bin/rails server"); got != "" {
			t.Errorf("when %s, summary = %q, want nothing", name, got)
		}
	}
	onlyOnPath(t, "git")
	c := &Crew{Home: t.TempDir()}
	if got := c.commandSummary(context.Background(), "bin/rails server"); got != "" {
		t.Errorf("without claude installed, summary = %q, want nothing", got)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "crew-*")); len(left) > 0 {
		t.Errorf("the summaries left %q behind", left)
	}
}

// The prompt holds at most the start of a long command.
func TestTheSummaryPromptCutsALongCommand(t *testing.T) {
	prompt := summaryPrompt(strings.Repeat("x", summaryCommandLimit+500))
	if n := strings.Count(prompt, "x"); n != summaryCommandLimit {
		t.Errorf("the prompt holds %d of the command's characters, want %d", n, summaryCommandLimit)
	}
}

// Stopping the view's summary calls ends the one still running, and returns
// only once it has: a call that hangs leaves no claude process behind the
// view. No call starts after that.
func TestStoppingTheSummarizerEndsItsCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopped, finish := make(chan struct{}), make(chan struct{})
		calls := 0
		s := newSummarizer(func(ctx context.Context, command string) string {
			calls++
			<-ctx.Done()
			<-finish // the call takes a moment to end once it's stopped
			return ""
		})
		go s.commandSummary("bin/rails server")
		synctest.Wait()
		go func() {
			s.stop()
			close(stopped)
		}()
		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("stop returned while the call it stopped was still running")
		default:
		}
		close(finish)
		<-stopped
		if got := s.commandSummary("bin/test"); got != "" || calls != 1 {
			t.Errorf("after stop, a summary was asked for (%d calls) and is %q, want none", calls, got)
		}
	})
}
