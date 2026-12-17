package main

// A few words from Haiku on what a background command does, for the strip in
// crew status's live view, when the session that started it gave none.

import (
	"context"
	"os"
	"strings"
	"sync"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// summaryCommandLimit is how many characters of a command the summary call
// is given: its start says what it does, and the rest only costs time.
const summaryCommandLimit = 4000

// commandSummary is a few words on what command does, from a Summarizer, or ""
// when none can be had: the agent isn't installed, or the call fails, answers
// nothing or is stopped by ctx. The call can't act on the command: its role
// gives it no tools and none of the user's customizations, and it runs away
// from any repo, so none of a project's reach it either.
func (c *Crew) commandSummary(ctx context.Context, command string) string {
	summary, err := answer(c.agent(ctx, summaryLimit), agent.Spec{
		Role:   agent.Summarizer,
		Prompt: summaryPrompt(command),
		Group:  proc.Group{Dir: os.TempDir(), SharedDir: true},
	})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(summary)
}

// summaryPrompt asks for a few words on what command does.
func summaryPrompt(command string) string {
	if r := []rune(command); len(r) > summaryCommandLimit {
		command = string(r[:summaryCommandLimit]) + "…"
	}
	return `In at most eight words, say what this shell command does, as a plain phrase with no full stop, ` +
		`such as "runs the Rails test suite" or "writes the release notes to a file". ` +
		"Answer with the phrase alone, on one line.\n\n<command>\n" + command + "\n</command>\n"
}

// summarizer asks for the live view's summaries, each in a call of its own
// that ends when the view does, so none of its processes outlives it.
type summarizer struct {
	summarize func(ctx context.Context, command string) string
	ctx       context.Context
	stopCalls context.CancelFunc
	mu        sync.Mutex // holds a new call back while stop runs
	calls     sync.WaitGroup
}

func newSummarizer(summarize func(ctx context.Context, command string) string) *summarizer {
	ctx, stopCalls := context.WithCancel(context.Background())
	return &summarizer{summarize: summarize, ctx: ctx, stopCalls: stopCalls}
}

// commandSummary is the summary of command, or "" once the view has stopped
// its calls.
func (s *summarizer) commandSummary(command string) string {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return ""
	}
	s.calls.Add(1)
	s.mu.Unlock()
	defer s.calls.Done()
	return s.summarize(s.ctx, command)
}

// stop ends the calls still running, waits for them to end, and keeps any
// more from starting.
func (s *summarizer) stop() {
	s.mu.Lock()
	s.stopCalls()
	s.mu.Unlock()
	s.calls.Wait()
}
