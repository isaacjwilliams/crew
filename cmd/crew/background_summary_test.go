package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// The summary call gives Haiku the command to word and nothing to act on it
// with: no tools, built-in or MCP, no saved session, none of the user's
// customizations, and no repo around it. It has 30 seconds.
func TestTheSummaryCallCanOnlyWordTheCommand(t *testing.T) {
	c := statusLedger(t)
	inALeadsSession(t)
	f := fakesOf(c)
	f.claude.StreamSays = strings.ReplaceAll(recordedSummary(t), summaryRecorded, `  runs the Rails server\n`)
	if got := c.commandSummary(context.Background(), "bin/rails server"); got != "runs the Rails server" {
		t.Errorf("summary = %q, want %q", got, "runs the Rails server")
	}
	if len(f.claude.Prints) != 1 {
		t.Fatalf("the summary ran claude %q, want it run once", f.claude.Prints)
	}
	args := f.claude.Prints[0]
	options := args[slices.Index(args, "--session-id")+2:] // what comes before is how crew speaks with any call
	want := []string{"--model", "haiku", "--tools", "", "--disallowedTools", "mcp__*", "--strict-mcp-config",
		"--safe-mode", "--no-session-persistence"}
	if !slices.Equal(options, want) {
		t.Errorf("the summary ran claude with %q, want %q", options, want)
	}
	if dir := f.claude.PrintDirs[0]; dir != os.TempDir() {
		t.Errorf("the summary ran in %q, want %q, away from any repo", dir, os.TempDir())
	}
	if !f.groups[0].SharedDir {
		t.Error("the summary's group counts the temp directory as its own, so on a Mac ending it would end other programs there")
	}
	if got := f.claude.PrintLimits[0]; got.after != 30*time.Second {
		t.Errorf("the summary has %s, want 30s", got)
	}
	checkClaudesEnv(t, c, f.claude.PrintEnvs[0])
	if !strings.Contains(f.claude.StreamHeard, `\nbin/rails server\n`) {
		t.Errorf("the prompt doesn't hold the command: %q", f.claude.StreamHeard)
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
		{"claude fails", "", 1},
		{"claude answers, then fails", recordedSummary(t), 1},
		{"claude answers nothing", strings.ReplaceAll(recordedSummary(t), summaryRecorded, ` \n`), 0},
	} {
		c := statusLedger(t)
		fakesOf(c).claude.StreamSays, fakesOf(c).claude.PrintExit = tc.says, tc.exit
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

// However the live view ends in the middle of a summary, it leaves nothing
// behind: no process of the call's, what it started included, and no file. The
// user quits the view, or its terminal closes, which ends crew by a hangup with
// nothing deferred run.
func TestTheLiveViewEndedMidSummaryLeavesNothingBehind(t *testing.T) {
	requireGroups(t)
	for _, tc := range []struct {
		name string
		end  func(keys io.Writer, crew *os.Process)
		died syscall.Signal // the signal crew dies of, 0 when it exits
	}{
		{"the user quits", func(keys io.Writer, _ *os.Process) { io.WriteString(keys, "q") }, 0},
		{"the terminal closes", func(_ io.Writer, crew *os.Process) { crew.Signal(syscall.SIGHUP) }, syscall.SIGHUP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pidsFile, temp := filepath.Join(t.TempDir(), "pids"), t.TempDir()
			crew := exec.Command(os.Args[0])
			crew.Env = append(os.Environ(), "CREW_TEST_SUMMARY_VIEW="+pidsFile, "CREW_TEST_SLEEP="+sleepPath, "TMPDIR="+temp)
			crew.Stderr = os.Stderr
			keys, err := crew.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := crew.Start(); err != nil {
				t.Fatal(err)
			}
			killAtCleanup(t, crew.Process.Pid)
			pids := waitForPids(t, pidsFile) // the call, and the sleep it started
			killAtCleanup(t, pids...)
			if output, _ := filepath.Glob(filepath.Join(temp, "*", "output")); len(output) != 1 {
				t.Fatalf("the call's output is at %q while it runs, want one file", output)
			}

			tc.end(keys, crew.Process)
			crew.Wait()

			if status := crew.ProcessState.Sys().(syscall.WaitStatus); status.Signaled() != (tc.died != 0) || tc.died != 0 && status.Signal() != tc.died {
				t.Errorf("crew ended with %s", crew.ProcessState)
			}
			for _, pid := range pids {
				if processRuns(pid) {
					t.Errorf("process %d (of the call, the sleep it started) still runs", pid)
				}
			}
			nothingLeftIn(t, temp)
		})
	}
}

// claudeStoodIn is the real tools, but with this binary in claude's place in
// each call in a group (standInForClaude).
type claudeStoodIn struct {
	realTools
	pidsFile string
}

func (s claudeStoodIn) startInGroup(cmd *exec.Cmd, g proc.Group, l limit) (running, error) {
	stoodIn := g.Command(os.Args[0], proc.Unwrap(cmd.Args)[1:]...)
	cmd.Path, cmd.Args, cmd.Err = stoodIn.Path, stoodIn.Args, stoodIn.Err
	cmd.Env = append(cmd.Env, "CREW_TEST_GROUP_CALL="+s.pidsFile)
	return s.realTools.startInGroup(cmd, g, l)
}

// liveViewWithASummary is what this binary does when
// TestTheLiveViewEndedMidSummaryLeavesNothingBehind runs it as crew: with
// crew's handler on, as main has it, it runs the live view on a report whose
// one task waits on a command with no description. The view asks for its
// summary, in a call that never answers. Then it exits as main does.
func liveViewWithASummary(pidsFile string) {
	endOnSignals()
	c := &Crew{Home: filepath.Dir(pidsFile), tools: tools{toolset: claudeStoodIn{pidsFile: pidsFile}}}
	waiting := taskRow{Worker: Agent{Background: backgroundWork{running: []backgroundPiece{{command: "bin/rails server"}}}}}
	report := statusReport{Projects: []projectReport{{Name: "p", InScope: true, Rows: []taskRow{waiting}}}}
	hang := make(chan struct{})
	feed := statusFeed{
		pullLedger:   func() { <-hang },
		listWorkers:  func() *workerList { <-hang; return nil },
		readBranches: func() branchReads { <-hang; return nil },
		readPRs:      func() prReads { <-hang; return nil },
		readTick:     func() *tickRead { <-hang; return nil },
		build:        func(statusReads) (statusReport, error) { return report, nil },
		summarize:    c.commandSummary,
	}
	if err := watchStatus(feed, tea.WithInput(os.Stdin), tea.WithOutput(io.Discard), tea.WithWindowSize(160, 40)); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	exit(0)
}
