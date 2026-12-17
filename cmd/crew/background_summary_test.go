package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The summary call gives Haiku the command to word and nothing to act on it
// with: no tools, built-in or MCP, no saved session, none of the user's
// customizations, and no repo around it. It has 30 seconds.
func TestTheSummaryCallCanOnlyWordTheCommand(t *testing.T) {
	c := statusLedger(t)
	inALeadsSession(t)
	f := fakesOf(c)
	f.claude.PrintSays = "  runs the Rails server\n"
	if got := c.commandSummary(context.Background(), "bin/rails server"); got != "runs the Rails server" {
		t.Errorf("summary = %q, want %q", got, "runs the Rails server")
	}
	want := []string{"-p", "--model", "haiku", "--safe-mode", "--tools", "", "--disallowedTools", "mcp__*",
		"--strict-mcp-config", "--no-session-persistence", summaryPrompt("bin/rails server")}
	if len(f.claude.Prints) != 1 || !slices.Equal(f.claude.Prints[0], want) {
		t.Fatalf("the summary ran claude %q, want once with %q", f.claude.Prints, want)
	}
	if dir := f.claude.PrintDirs[0]; dir != os.TempDir() {
		t.Errorf("the summary ran in %q, want %q, away from any repo", dir, os.TempDir())
	}
	if got := f.claude.PrintLimits[0]; got.after != 30*time.Second {
		t.Errorf("the summary has %s, want 30s", got)
	}
	checkClaudesEnv(t, c, f.claude.PrintEnvs[0])
	if !strings.Contains(want[len(want)-1], "<command>\nbin/rails server\n</command>") {
		t.Errorf("the prompt doesn't hold the command: %q", want[len(want)-1])
	}
}

// The summary is nothing when claude fails, answers nothing or isn't
// installed, so the strip goes by the command.
func TestTheSummaryIsNothingWhenNoneCanBeHad(t *testing.T) {
	for _, tc := range []struct {
		name string
		says string
		exit int
	}{
		{"claude fails", "API Error: 529 Overloaded", 1},
		{"claude answers nothing", " \n", 0},
	} {
		c := statusLedger(t)
		fakesOf(c).claude.PrintSays, fakesOf(c).claude.PrintExit = tc.says, tc.exit
		if got := c.commandSummary(context.Background(), "bin/rails server"); got != "" {
			t.Errorf("when %s, summary = %q, want nothing", tc.name, got)
		}
	}
	onlyOnPath(t, "git")
	c := &Crew{Home: t.TempDir()}
	if got := c.commandSummary(context.Background(), "bin/rails server"); got != "" {
		t.Errorf("without claude installed, summary = %q, want nothing", got)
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
