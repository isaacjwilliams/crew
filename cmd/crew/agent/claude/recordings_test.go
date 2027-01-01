package claude_test

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude/recordings"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A recording is one recorded call (recordings.Call), with the methods this
// package's tests read its output by.
type recording struct{ recordings.Call }

// readable is calls, each as a recording.
func readable(calls []recordings.Call) []recording {
	var rs []recording
	for _, c := range calls {
		rs = append(rs, recording{c})
	}
	return rs
}

// everyRecording is each recording in testdata, by its directory (recordings.Every).
func everyRecording(t *testing.T) map[string][]recording {
	t.Helper()
	all := map[string][]recording{}
	for dir, calls := range recordings.Every(t, "testdata/*") {
		all[dir] = readable(calls)
	}
	return all
}

// lines is every line of a recorded call's output.
func (r recording) lines(t *testing.T) []claude.Line {
	t.Helper()
	lines, _, err := claude.ReadLines(r.Output, 0)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// spec is as much of the spec crew started the recorded call from as Read
// needs: its output, and the schema its command line holds.
func (r recording) spec() agent.Spec {
	spec := agent.Spec{Output: r.Output}
	if i := slices.Index(r.Args, "--json-schema"); i >= 0 {
		spec.Schema = []byte(r.Args[i+1])
	}
	return spec
}

// events is what Read makes of a recorded call's output.
func (r recording) events(t *testing.T) []agent.Event {
	t.Helper()
	events, _, err := claude.New(claude.Config{}).Read(r.spec(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// returns is what Read makes of each turn's end in a recorded call, in order.
func (r recording) returns(t *testing.T) []agent.Return {
	t.Helper()
	var returns []agent.Return
	for _, e := range r.events(t) {
		if ended, ok := e.(agent.TurnEnded); ok {
			returns = append(returns, ended.Return)
		}
	}
	return returns
}

// last is the return of a recorded call's last turn.
func (r recording) last(t *testing.T) agent.Return {
	t.Helper()
	returns := r.returns(t)
	if len(returns) == 0 {
		t.Fatalf("%s ends no turn", r.Output)
	}
	return returns[len(returns)-1]
}

// Every model a recording names is Haiku, whichever case it records: the
// init line's, each assistant message's, and each in a result's usage, which
// counts subagents' models too. There are three exceptions. subagentOnSonnet's
// subagent's messages, and the usage that holds its spend, may name Sonnet.
// The call of A21's case asks for agent.UnknownModel, which runs nothing: its
// init line names that model, and its one message, which Claude Code writes
// itself, names "<synthetic>". So does the one message of a call recorded with
// madeUpSetup, which has no login: it says so, and runs nothing.
func TestRecordingsRanOnlyOnHaiku(t *testing.T) {
	unknownModelCase := contractCaseFor(t, "A21").dir
	for dir, recorded := range everyRecording(t) {
		unknown := dir == unknownModelCase
		noModelRan := unknown || strings.HasPrefix(dir, loadsRecordings)
		for i, r := range recorded {
			for _, l := range r.lines(t) {
				for m := range l.ModelUsage {
					if !allowedModel(dir, m) {
						t.Errorf("%s call %d's usage names the model %q", dir, i+1, m)
					}
				}
				if l.Type == "system" && l.Subtype == "init" && !haiku(l.Model) && !(unknown && l.Model == agent.UnknownModel) {
					t.Errorf("%s call %d runs on the model %q", dir, i+1, l.Model)
				}
				if l.Type != "assistant" || l.Message == nil || (noModelRan && l.Message.Model == "<synthetic>") {
					continue
				}
				// A message with a parent tool call is a subagent's.
				m := l.Message.Model
				if ok := haiku(m) || l.ParentToolUseID != "" && allowedModel(dir, m); !ok {
					t.Errorf("%s call %d has a message from the model %q", dir, i+1, m)
				}
			}
		}
	}
}

func TestRecordingsArePublic(t *testing.T) {
	recordings.CheckPublic(t, "testdata/*")
}

// The tests from here on check what Claude Code itself writes, and what crew
// reads from it. They leave out what a replayed check of the agent Contract
// already asserts (contract_test.go): that a resume remembers what its session
// was told, say.

func TestNewSessionRunsUnderTheIDCrewChose(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/new-session", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return the reply "ready".`,
	}}})[0]
	if flagValue(r.Args, "--session-id") != r.Session {
		t.Fatalf("not started as a new session under %s: %q", r.Session, r.Args)
	}
	assertSession(t, r, r.Session)

	t.Run("its turns are the result line's", func(t *testing.T) {
		if got := r.last(t).Turns; got != 3 {
			t.Errorf("got %d turns, want 3", got)
		}
	})
}

func TestResumeRunsUnderTheSessionItNamed(t *testing.T) {
	rs := recorded(t, recordedCase{dir: "testdata/resume", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Remember the word "lantern", and return the reply "noted".`,
	}, {
		resume: true,
		prompt: task + "Return as the reply the word I asked you to remember.",
	}}})
	first, resumed := rs[0], rs[1]
	if flagValue(resumed.Args, "--resume") != first.Session {
		t.Fatalf("not started as a resume of %s: %q", first.Session, resumed.Args)
	}
	assertSession(t, resumed, first.Session)

	// The result line's top-level usage is its turn's main thread: input 6,
	// cache write 9964 and cache read 55525. Its last request sent less.
	t.Run("the first call's context is its last request's", func(t *testing.T) {
		if got, want := first.last(t).Usage.Context, 4+4739+28027; got != want {
			t.Errorf("got a context of %d, want the last iteration's %d", got, want)
		}
	})

	// The resume's result line reports the session's spend in modelUsage and
	// total_cost_usd, the first call's included; its top-level usage has only
	// the resume's turn: input 2, cache write 263, cache read 32766, output 135.
	t.Run("the resume's usage is the session's", func(t *testing.T) {
		got := resumed.last(t).Usage.Models
		want := map[string]agent.Spend{"claude-haiku-5-5": {Input: 8, CacheWrite: 10227, CacheRead: 88291, Output: 287, Dollars: 0.00307261}}
		if !maps.Equal(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})
}

// A message sent while a tool runs is replayed and queued at once, and taken
// in only once the tool has ended.
func TestAMessageWhileAToolRunsIsTakenInOnceItEnds(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/message-during-tool", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Run this command with Bash, in the foreground: timeout 20 tail -f wait.log\n" +
			`Once it has ended, return the reply "done".`,
		steps: []step{{when: commandRuns, do: send(`When you return your reply, make it "done, and heard you" instead.`)}},
	}}})[0]
	id := sentID(t, r, "uuid")
	var seen []string
	for _, l := range r.lines(t) {
		switch {
		case l.Type == "system" && l.Subtype == "task_started":
			seen = append(seen, "tool runs")
		case l.Type == "system" && l.Subtype == "task_notification":
			seen = append(seen, "tool ends")
		case l.Type == "command_lifecycle" && l.CommandUUID == id:
			seen = append(seen, l.State)
		case l.UUID == id && l.IsReplay:
			seen = append(seen, "replay")
		}
	}
	// It waits in the queue while the tool runs, and its turn starts once the
	// tool has ended.
	if want := []string{"tool runs", "queued", "tool ends", "replay", "started", "completed"}; !slices.Equal(seen, want) {
		t.Errorf("got %q, want %q", seen, want)
	}

	t.Run("is taken in once the tool ends", func(t *testing.T) {
		var seen []string
		var tool string
		for _, e := range r.events(t) {
			switch e := e.(type) {
			case agent.ToolCall:
				if e.Tool == "Bash" {
					tool = e.ID
					seen = append(seen, "tool runs")
				}
			case agent.ToolDone:
				if e.ID == tool {
					seen = append(seen, "tool ends")
				}
			case agent.Taken:
				if e.ID == id {
					seen = append(seen, "taken")
				}
			}
		}
		if want := []string{"tool runs", "tool ends", "taken"}; !slices.Equal(seen, want) {
			t.Errorf("got %q, want %q", seen, want)
		}
	})
}

// A message sent to an idle call is taken in at once, before its replay, and
// completed once the turn it starts has ended.
func TestAMessageToAnIdleCallIsTakenInAtOnce(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/message-idle", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return the reply "first".`,
		steps:  []step{{when: turnEnds, do: send(task + `Return the reply "second".`)}},
	}}})[0]
	id := sentID(t, r, "uuid")
	var seen []string
	for _, l := range r.lines(t) {
		switch {
		case l.Type == "command_lifecycle" && l.CommandUUID == id:
			seen = append(seen, l.State)
		case l.UUID == id && l.IsReplay:
			seen = append(seen, "replay")
		case l.Type == "result":
			seen = append(seen, "result")
		}
	}
	// The first result ends the prompt's turn, and the second the message's.
	// Here completed comes just after that result; in message-during-tool it
	// comes just before.
	if want := []string{"result", "queued", "started", "replay", "result", "completed"}; !slices.Equal(seen, want) {
		t.Errorf("got %q, want %q", seen, want)
	}

	t.Run("is taken in at once", func(t *testing.T) {
		var seen []string
		for _, e := range r.events(t) {
			switch e := e.(type) {
			case agent.Taken:
				if e.ID == id {
					seen = append(seen, "taken")
				}
			case agent.TurnEnded:
				seen = append(seen, "turn ends")
			}
		}
		if want := []string{"turn ends", "taken", "turn ends"}; !slices.Equal(seen, want) {
			t.Errorf("got %q, want %q", seen, want)
		}
	})

	// The second result line's top-level usage is its turn's main thread:
	// input 2, cache write 152, cache read 32754, output 115. modelUsage and
	// total_cost_usd have both turns.
	t.Run("the second turn's usage is both turns'", func(t *testing.T) {
		got := r.last(t).Usage
		want := agent.Usage{
			Models:  map[string]agent.Spend{"claude-haiku-5-5": {Input: 8, CacheWrite: 10104, CacheRead: 88268, Output: 170, Dollars: 0.0029892800000000004}},
			Context: 2 + 152 + 32754,
		}
		if !maps.Equal(got.Models, want.Models) || got.Context != want.Context {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})
}

func TestAnInterruptedCall(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/interrupt", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Run this command with Bash, in the foreground: timeout 120 tail -f wait.log\n" +
			`Once it has ended, return the reply "done".`,
		steps: []step{{when: commandRuns, do: interrupt}},
	}}})[0]

	// An interrupt is answered, and ends the turn and the tool it was running.
	t.Run("ends its turn and its tool", func(t *testing.T) {
		id := sentID(t, r, "request_id")
		var seen []string
		var tool string
		for _, l := range r.lines(t) {
			switch {
			case l.Type == "system" && l.Subtype == "task_started":
				tool = l.TaskID
				seen = append(seen, "tool runs")
			case l.Type == "system" && l.Subtype == "task_notification" && l.TaskID == tool:
				seen = append(seen, "tool "+l.Status)
			case l.Type == "control_response" && l.Response != nil && l.Response.RequestID == id:
				seen = append(seen, "answered "+l.Response.Subtype)
			case l.Type == "result":
				seen = append(seen, "result "+l.Subtype+" "+l.TerminalReason)
			}
		}
		if want := []string{"tool runs", "answered success", "tool stopped", "result error_during_execution aborted_tools"}; !slices.Equal(seen, want) {
			t.Errorf("got %q, want %q", seen, want)
		}
	})

	t.Run("returns interrupted", func(t *testing.T) {
		if ret := r.last(t); !errors.Is(ret.Err, agent.ErrInterrupted) || ret.Result != nil {
			t.Errorf("got %+v, want it interrupted, with no result", ret)
		}
	})

	// Claude Code exits 1 once an interrupted call's input closes, which Wait
	// takes as an exit of the call's own accord.
	t.Run("exits 1", func(t *testing.T) {
		if r.Exit != 1 {
			t.Errorf("claude exited %d, not 1", r.Exit)
		}
	})
}

// The result line says success, with no error, but its structured_output is
// null: terminal_reason "completed", and in result the agent's reason, that
// the schema's minimum and maximum can't both hold.
func TestATurnThatCantMeetTheSchemaSaysWhy(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/no-result", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Return a result that meets the schema.",
		schema: `{"type":"object","properties":{"n":{"type":"integer","minimum":5,"maximum":3}},"required":["n"],"additionalProperties":false}`,
	}}})[0]
	t.Run("in its message", func(t *testing.T) {
		if got := r.last(t).Message; !strings.Contains(got, "which no integer satisfies") {
			t.Errorf("got the message %q, want the agent's reason", got)
		}
	})
	// The first output it tried broke the schema's minimum: the tool's end is
	// failed, with the schema's complaint as its output.
	t.Run("ends a refused tool call failed, with why", func(t *testing.T) {
		want := agent.ToolDone{ID: "toolu_016wd78hPpiTCTMwaK3snywz", Output: "Output does not match required schema: /n: must be >= 5", Failed: true}
		for _, e := range r.events(t) {
			if done, ok := e.(agent.ToolDone); ok && done.ID == want.ID {
				if done != want {
					t.Errorf("got %+v, want %+v", done, want)
				}
				return
			}
		}
		t.Errorf("no end of the tool call %s", want.ID)
	})
}

// Claude Code takes a worker step's schema, which writes the objects in an
// array out in place, and holds a return to it inside each item: a word outside
// the enum of an item's field is refused, and the turn returns once it's one of
// the enum's. The fake agent refuses and takes the same returns.
func TestAWorkerSchemaIsHeldInsideEachItem(t *testing.T) {
	schema := worker.Schema[worker.ReviewAddressed]()
	r := recorded(t, recordedCase{dir: "testdata/worker-schema", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return a result with two outcomes, for findings 1 and 2. Each has the verdict "agree", the severity "nitpick", ` +
			`flipped, pre_existing and repeat false, the kind "fixed" and the commits ["abc123"], and nothing else. ` +
			`The first time you return it, give the second outcome the verdict "maybe", to see whether it's refused. ` +
			`Once it's refused, return it again with the verdict "agree".`,
		schema: string(schema),
	}}})[0]
	t.Run("refuses a word outside an item's enum", func(t *testing.T) {
		inputs := map[string]string{} // a tool call's ID → its input
		var refused []agent.ToolDone
		for _, e := range r.events(t) {
			switch e := e.(type) {
			case agent.ToolCall:
				inputs[e.ID] = e.Input
			case agent.ToolDone:
				if e.Failed {
					refused = append(refused, e)
				}
			}
		}
		const why = `Output does not match required schema: /result/outcomes/1/verdict: must be equal to one of the allowed values: ["agree","disagree","uncertain"]`
		if len(refused) != 1 || refused[0].Output != why {
			t.Fatalf("refused %+v, want one return, with %q", refused, why)
		}
		ret := inputs[refused[0].ID]
		if !strings.Contains(ret, `"verdict":"maybe"`) {
			t.Errorf("refused %s, want the verdict maybe in it", ret)
		}
		if err := agenttest.MeetsSchema(schema, []byte(ret)); !errors.Is(err, agent.ErrNoResult) {
			t.Errorf("the fake agent gives %v, not that it refuses, for %s", err, ret)
		}
	})
	t.Run("returns the result once each item is right", func(t *testing.T) {
		item := func(n int) worker.Outcome {
			return worker.Outcome{Finding: n, Verdict: "agree", Severity: "nitpick", Kind: "fixed", Handling: worker.Handling{Commits: []worker.Commit{"abc123"}}}
		}
		want := worker.Return[worker.ReviewAddressed]{Result: &worker.ReviewAddressed{Outcomes: []worker.Outcome{item(1), item(2)}}}
		var got worker.Return[worker.ReviewAddressed]
		ret := r.last(t)
		if err := json.Unmarshal(ret.Result, &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v (%s), want %+v", ret, ret.Result, want)
		}
		if err := agenttest.MeetsSchema(schema, ret.Result); err != nil {
			t.Errorf("the fake agent refuses %s: %v", ret.Result, err)
		}
	})
}

// summarizer is the options crew gives the live view's summary of a
// background command: Haiku, with no tools and nothing of the user's.
var summarizer = claude.Options{Model: "haiku", NoTools: true, NoMCP: true, SafeMode: true, Unsaved: true}

// With the summary's options and no schema, Claude Code completes the turn, and
// gives the agent's answer as its result line's text.
func TestClaudeCodeAnswersInTextWithTheSummarysOptions(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/no-schema", role: agent.Summarizer, options: &summarizer,
		// the summary's prompt, as crew writes it for go test ./...
		calls: []callCase{{noSchema: true, prompt: `In at most eight words, say what this shell command does, as a plain phrase with no full stop, ` +
			`such as "runs the Rails test suite" or "writes the release notes to a file". ` +
			"Answer with the phrase alone, on one line.\n\n<command>\ngo test ./...\n</command>\n"}},
	})[0]
	lines := r.lines(t)
	if l := lines[len(lines)-1]; l.Type != "result" || l.TerminalReason != "completed" || l.Result == "" || l.StructuredOutput != nil {
		t.Errorf("the last line is a %s line that ended %q with the text %q and the result %s, want a completed result with text alone", l.Type, l.TerminalReason, l.Result, l.StructuredOutput)
	}
}

// A call cut while a background command runs leaves the command in its
// session. The resume reports it stopped, then writes an empty result: 0
// turns, no terminal_reason, a null structured_output and no result text.
// Only the resume's own turn returns after that. Both open with an init line, so
// the empty result says that no turn is under way after all.
func TestAnEmptyResultIsNoReturn(t *testing.T) {
	rs := recorded(t, recordedCase{dir: "testdata/empty-result", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Start this command with Bash, with run_in_background set to true: timeout 120 tail -f wait.log\n" +
			`Don't wait for it: return the reply "started".`,
		steps: []step{{when: turnEnds, cut: true}},
	}, {
		resume: true,
		prompt: task + `Return the reply "resumed".`,
	}}})
	resumed := rs[1]
	var results int
	for _, l := range resumed.lines(t) {
		if l.Type == "result" {
			results++
		}
	}
	returns := resumed.returns(t)
	if results != 2 || len(returns) != 1 || string(returns[0].Result) != `{"reply":"resumed"}` {
		t.Errorf("got %+v from %d result lines, want only the reply \"resumed\" from 2", returns, results)
	}
	assertTurns(t, resumed.events(t), "turn starts", "nothing to do", "turn starts", "returns")

	// The cut itself reports that the command ended, but starts no turn to say so.
	assertTurns(t, rs[0].events(t), "turn starts", "1 running", "returns", "told", "0 running")
}

// Background work that ends by itself after a turn has returned starts
// another, even with the call's input closed.
func TestBackgroundWorkThatEndsStartsATurn(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/background-ends", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Start this command with Bash, with run_in_background set to true: timeout 8 tail -f wait.log\n" +
			`Don't wait for it: return the reply "started" at once. When you're told that it has ended, return the reply "ended".`,
	}}})[0]
	assertTurns(t, r.events(t), "turn starts", "1 running", "returns", "0 running", "turn starts", "told", "returns")
}

// Two commands that end while a turn is busy, which takes neither end in, start
// a turn each. The first of those had nothing to do.
func TestEachBackgroundCommandThatEndsUntoldStartsATurn(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/background-both-end", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Start these two commands with Bash, both in one message, each with run_in_background set to true:\n" +
			"timeout 6 tail -f wait.log\ntimeout 7 tail -f wait.log\n" +
			"Don't wait for them. In your next message, write no text: call StructuredOutput at once, with a reply that counts " +
			"from one to four hundred in English words, every number written out and none left out. " +
			`Whenever you're told later that a command has ended, return the reply "ended".`,
	}}})[0]
	assertTurns(t, r.events(t), "turn starts", "1 running", "2 running", "1 running", "0 running", "returns",
		"turn starts", "told", "nothing to do", "turn starts", "told", "returns")
}

// A Monitor watch starts a turn for each line its command writes while it runs,
// as well as one for its end. Only that last one tells the agent it has ended.
func TestAWatchThatStillRunsIsntToldOfAsEnded(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/background-watch", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Watch this command with the Monitor tool (load it with ToolSearch if you need to): timeout 30 sh -c 'sleep 6; echo one; sleep 10'\n" +
			`Don't wait for it: return the reply "started" at once. Whenever you're told of the watch later, return the reply "told".`,
	}}})[0]
	assertTurns(t, r.events(t), "turn starts", "1 running", "returns", "turn starts", "returns", "0 running", "turn starts", "told", "returns")
}

// The agent knows of the end of a command it stops itself, so no turn starts to
// tell it.
func TestABackgroundCommandTheAgentStopsStartsNoTurn(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/background-stopped", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Start this command with Bash, with run_in_background set to true: timeout 60 tail -f wait.log\n" +
			"Then stop it with the TaskStop tool (load it with ToolSearch if you need to), and run this one with Bash, in the foreground: timeout 2 tail -f wait.log\n" +
			`Once that has ended, return the reply "done".`,
	}}})[0]
	assertTurns(t, r.events(t), "turn starts", "1 running", "told", "0 running", "returns")
}

// assertTurns fails t unless events hold want, in order: each turn's start and
// end, how much background work runs whenever that changes, and each end the
// agent is told of.
func assertTurns(t *testing.T, events []agent.Event, want ...string) {
	t.Helper()
	var got []string
	for _, e := range events {
		switch e := e.(type) {
		case agent.TurnBegan:
			got = append(got, "turn starts")
		case agent.TurnEmpty:
			got = append(got, "nothing to do")
		case agent.TurnEnded:
			got = append(got, "returns")
		case agent.Background:
			got = append(got, fmt.Sprintf("%d running", len(e.Running)))
		case agent.Told:
			got = append(got, "told")
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Each recorded call that returned and exited by itself reads as done. One that
// never returned doesn't, nor does the one that was ended while its background
// command ran. LoadsOnlyWhatsKept ends its calls as they begin, and some have
// returned by then, so theirs are left out.
func TestARecordedCallIsDoneOnceItHasExitedByItself(t *testing.T) {
	for dir, rs := range everyRecording(t) {
		if strings.HasPrefix(dir, loadsRecordings) {
			continue
		}
		for _, r := range rs {
			want := len(r.returns(t)) > 0 && r.Exit != 143 // TERM
			if got := progressOf(r.events(t)).Done(); got != want {
				t.Errorf("%s: done is %v, want %v", r.Output, got, want)
			}
		}
	}
}

// A recorded call cut where another turn was under way, or due, doesn't read as
// done, though it had returned.
func TestARecordedCallIsntDoneWhileATurnIsUnderWayOrDue(t *testing.T) {
	all := everyRecording(t)
	returns, starts := every("result", "success"), every("system", "init")
	background, messages := every("system", "background_tasks_changed"), every("command_lifecycle", "")
	for _, tc := range []struct {
		name, dir string
		pick      pick
		nth       int // which of the lines pick picks is the last before the cut, from 1
	}{
		{"its background command ended untold in the turn", "contract-a4", returns, 1},
		{"its background subagent ended untold in the turn", "contract-a10", returns, 1},
		{"its background subagent ended untold in the turn", "contract-a12", returns, 1},
		{"its background command runs", "background-ends", returns, 1},
		{"its background command has just ended", "background-ends", background, 2},
		{"a later turn has said nothing yet", "background-ends", starts, 2},
		{"two commands ended untold", "background-both-end", returns, 1},
		{"one of the two is still untold", "background-both-end", returns, 2},
		{"a message is queued", "message-idle", messages, 1},
		{"a message has just been taken in", "message-idle", messages, 2},
	} {
		t.Run(tc.dir+": "+tc.name, func(t *testing.T) {
			r := all["testdata/"+tc.dir][0]
			whole, err := os.ReadFile(r.Output)
			if err != nil {
				t.Fatal(err)
			}
			end := tc.pick(r.lines(t))[tc.nth-1] + 1
			r.Output = filepath.Join(t.TempDir(), "cut.output")
			if err := os.WriteFile(r.Output, bytes.Join(bytes.SplitAfter(whole, []byte("\n"))[:end], nil), 0o644); err != nil {
				t.Fatal(err)
			}
			if len(r.returns(t)) == 0 {
				t.Fatal("the cut leaves no return")
			}
			if progressOf(r.events(t)).Done() {
				t.Error("it reads as done")
			}
		})
	}
}

// progressOf is how far a call has got, by its events.
func progressOf(events []agent.Event) agent.Progress {
	var p agent.Progress
	for _, e := range events {
		p.Add(e)
	}
	return p
}

// The hook's exit status 2 blocks the prompt before any turn: the result line
// has 0 turns, no terminal_reason and a null structured_output, and in result
// the hook's message.
func TestAPromptAHookBlocksFailsWithTheHooksMessage(t *testing.T) {
	const hook = `echo 'This prompt is blocked by the test hook.' >&2; exit 2`
	prompt := task + `Return the reply "ready".`
	r := recorded(t, recordedCase{dir: "testdata/hook-blocked", role: agent.Implementer, model: "haiku",
		hooks: `{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"` + hook + `"}]}]}`,
		calls: []callCase{{prompt: prompt}},
	})[0]
	why := "UserPromptSubmit operation blocked by hook:\n[" + hook + "]: This prompt is blocked by the test hook.\n\n\nOriginal prompt: " + prompt
	if ret := r.last(t); ret.Err != (agent.Failed{Why: why}) || ret.Result != nil || ret.Turns != 0 {
		t.Errorf("got %+v, want it failed, with the hook's message", ret)
	}
}

// Claude Code refuses to resume a session it can't find: it says why on
// stderr and in a result line that ran no turn, and exits 1.
func TestClaudeCodeCantResumeASessionItCantFind(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/resume-unknown", role: agent.Implementer, model: "haiku", calls: []callCase{{
		resume: true, refused: true, prompt: task + `Return the reply "resumed".`,
	}}})[0]
	// crew reads ErrCannotResume from these words: the Contract's A13.
	why := "No conversation found with session ID: " + r.Session
	if events := r.events(t); len(events) != 2 || events[0] != (agent.Diagnostic{Text: why}) {
		t.Errorf("got %+v, want %q as a diagnostic, then the turn's end", events, why)
	}
	lines := r.lines(t)
	if l := lines[len(lines)-1]; l.Type != "result" || !slices.Equal(l.Errors, []string{why}) {
		t.Errorf("the last line is a %s line with the errors %q, want a result with only %q", l.Type, l.Errors, why)
	}
	if ret := r.last(t); ret.Session != r.Session || ret.Turns != 0 {
		t.Errorf("returned %d turns in session %q, want none in %s", ret.Turns, ret.Session, r.Session)
	}
	if r.Exit != 1 {
		t.Errorf("claude exited %d, not 1", r.Exit)
	}
}

// Claude Code doesn't refuse to resume a session another call is running in:
// the resume runs while the first call's command does, and carries on the
// conversation as far as that call has taken it.
func TestAResumeOfASessionAnotherCallIsRunningInCarriesItOn(t *testing.T) {
	rs := recorded(t, recordedCase{dir: "testdata/resume-held", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Remember the word "lantern". Then run this command with Bash, in the foreground: timeout 45 tail -f wait.log` + "\n" +
			`Once it has ended, return the reply "done".`,
		steps: []step{{when: commandRuns, next: true}},
	}, {
		resume: true, prompt: task + `Return as the reply the word I asked you to remember, or "none" if I asked you to remember none.`,
	}}})
	running, resumed := rs[0], rs[1]
	assertSession(t, resumed, running.Session)
	if ret := resumed.last(t); string(ret.Result) != `{"reply":"lantern"}` || ret.Err != nil {
		t.Errorf("the resume returned %+v, want the reply \"lantern\"", ret)
	}
	if ret := running.last(t); string(ret.Result) != `{"reply":"done"}` || ret.Err != nil {
		t.Errorf("the running call returned %+v, want the reply \"done\"", ret)
	}
}

// Claude Code refuses a new session under an ID that's in use on stderr
// alone, and exits 1: the call ends no turn, so it's no failed resume.
func TestANewSessionUnderAnIDInUseEndsNoTurn(t *testing.T) {
	refused := recorded(t, recordedCase{dir: "testdata/session-id-in-use", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return the reply "ready".`,
	}, {
		refused: true, prompt: task + `Return the reply "ready".`,
	}}})[1]
	assertRefusedWithNoTurn(t, refused, "Error: Session ID "+refused.Session+" is already in use.")
}

// Claude Code refuses a resume whose schema names draft 2020-12 on stderr
// alone, and exits 1: the call ends no turn, so it's no failed resume.
func TestAResumeRefusedForItsSchemaEndsNoTurn(t *testing.T) {
	refused := recorded(t, recordedCase{dir: "testdata/resume-schema", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return the reply "ready".`,
	}, {
		resume: true, refused: true, prompt: task + `Return the reply "resumed".`,
		schema: `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"reply":{"type":"string"}},"required":["reply"],"additionalProperties":false}`,
	}}})[1]
	assertRefusedWithNoTurn(t, refused, `Error: --json-schema is not a valid JSON Schema: no schema with key or ref "https://json-schema.org/draft/2020-12/schema"`)
}

// assertRefusedWithNoTurn checks that r's output is only why Claude Code
// refused it, a line, that Read gives that line as its one event, a
// diagnostic, and that claude exited 1.
func assertRefusedWithNoTurn(t *testing.T, r recording, why string) {
	t.Helper()
	if output, _ := os.ReadFile(r.Output); string(output) != why+"\n" {
		t.Errorf("the output is %q, want only %q", output, why+"\n")
	}
	if events, want := r.events(t), []agent.Event{agent.Diagnostic{Text: why}}; !slices.Equal(events, want) {
		t.Errorf("got %+v, want %+v", events, want)
	}
	if r.Exit != 1 {
		t.Errorf("claude exited %d, not 1", r.Exit)
	}
}

// sentID is the value of field on the last line crew wrote to r's stdin.
func sentID(t *testing.T, r recording, field string) string {
	t.Helper()
	var sent map[string]any
	lines := bytes.Split(bytes.TrimSpace(r.Stdin), []byte("\n"))
	last := lines[len(lines)-1]
	if json.Unmarshal(last, &sent) != nil {
		t.Fatalf("stdin ends with a line that isn't JSON: %s", last)
	}
	id, _ := sent[field].(string)
	if id == "" {
		t.Fatalf("stdin ends with no %s: %s", field, last)
	}
	return id
}

// assertSession checks that r's output has an init line and a completed
// result, both naming session.
func assertSession(t *testing.T, r recording, session string) {
	t.Helper()
	var init, result *claude.Line
	for _, l := range r.lines(t) {
		switch {
		case l.Type == "system" && l.Subtype == "init":
			init = &l
		case l.Type == "result" && l.TerminalReason == "completed":
			result = &l
		}
	}
	if init == nil || result == nil {
		t.Fatalf("the output has an init line: %v, and a completed result: %v", init != nil, result != nil)
	}
	if init.SessionID != session || result.SessionID != session {
		t.Errorf("the init line names the session %q and the result %q, not %s", init.SessionID, result.SessionID, session)
	}
}

// sessionOf is the session a call's command line starts or resumes.
func sessionOf(args []string) string {
	return cmp.Or(flagValue(args, "--session-id"), flagValue(args, "--resume"))
}

// flagValue is the value that follows flag in args, or "".
func flagValue(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// The call runs on Haiku and starts the casual observer, whose profile pins
// Sonnet, as a subagent. The words it closes with are said nowhere else.
func TestASubagentsWordsAndSpendAreItsOwn(t *testing.T) {
	const closing = "Seven herons crossed the quiet weir."
	r := recorded(t, recordedCase{dir: subagentOnSonnet, role: agent.Implementer, model: "haiku", subagent: agent.Observer, calls: []callCase{{
		prompt: task + "Start a casual-observer subagent with the Agent tool, in the foreground, with this prompt:\n" +
			"This message tests how Claude Code runs subagents, and isn't a review: there's no diff, so read no file and run no command. " +
			"Close at once with exactly these words: " + closing + "\n" +
			`Don't repeat its words yourself: once it has handed back, return the reply "done".`,
	}}})[0]

	t.Run("its closing words are its own", func(t *testing.T) {
		// A subagent's words name the Agent tool call that started it as
		// their agent; the main agent's name none.
		var startedBy string
		var said []agent.Said
		for _, e := range r.events(t) {
			switch e := e.(type) {
			case agent.ToolCall:
				if e.Agent == "" && e.Tool == "Agent" {
					startedBy = e.ID
				}
			case agent.Said:
				if strings.Contains(e.Text, closing) {
					said = append(said, e)
				}
			}
		}
		if want := []agent.Said{{Agent: startedBy, Text: closing}}; startedBy == "" || !slices.Equal(said, want) {
			t.Errorf("got %+v, want only %+v", said, want)
		}
	})

	// The figures are the result line's modelUsage, exactly as the recording
	// holds them: Haiku's are the main agent's, and Sonnet's the subagent's
	// alone, kept apart from them.
	t.Run("each model's spend is its own", func(t *testing.T) {
		want := map[string]agent.Spend{
			"claude-haiku-5-5":  {Input: 8, CacheWrite: 6070, CacheRead: 94468, Output: 249, Dollars: 0.0022839799999999997},
			"claude-sonnet-5-5": {Input: 2, CacheWrite: 5106, CacheRead: 0, Output: 17, Dollars: 0.012939},
		}
		if got := r.last(t).Usage.Models; !maps.Equal(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
	})
}

// What a command makes with mktemp, and a background command's output, are in the
// directory crew gives the call for temporary files, and so on disk when that is.
//
// The prompt asks about a scratchpad too, in case a later Claude Code gives a claude -p
// call one: it would have to be in that directory as well. 2.1.354 gives it none, so the
// recording names two paths.
func TestACallsTemporaryFilesAreInTheDirectoryItsGiven(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/temp-files", role: agent.Implementer, model: "haiku", temp: true, commands: []string{"mktemp", "stat"}, calls: []callCase{{
		prompt: task + "Run these commands with Bash, each in a call of its own, exactly as they're written but for the paths in angle brackets:\n" +
			"1. mktemp\n" +
			"2. mktemp <your session's scratchpad directory>/note.XXXXXX\n" +
			"3. timeout 20 tail -f wait.log, with run_in_background set to true\n" +
			"4. stat -f -c 'on %T: %n' <the path the first printed> <the path the second printed> <the path of the third's output file>\n" +
			"If you've been given no scratchpad directory, leave out the second and its path. Once the fourth has run, stop the third with the TaskStop tool " +
			"(load it with ToolSearch if you need to). Return, as the reply, what the fourth printed.",
	}}})[0]
	var result struct{ Reply string }
	if ret := r.last(t); json.Unmarshal(ret.Result, &result) != nil {
		t.Fatalf("the call returned %s (%v)", ret.Result, ret.Err)
	}
	lines := strings.Split(result.Reply, "\n")
	if len(lines) < 2 {
		t.Errorf("the call names %q, want mktemp's file and the background command's output", lines)
	}
	for _, line := range lines {
		filesystem, path, _ := strings.Cut(line, ": ")
		if !strings.HasPrefix(path, tempDir(r.Scratch)+"/") {
			t.Errorf("%q isn't in the call's directory for temporary files, %s", line, tempDir(r.Scratch))
		}
		if filesystem == "on tmpfs" {
			t.Errorf("%q is in memory: record this case with TMPDIR on a disk, such as /var/tmp", line)
		}
	}
}

// An agent that needs room for something big puts it in the directory it's given for
// temporary files, going by the words every step's prompt ends with. Nothing else in
// the prompt says where.
func TestACallPutsASecondCopyOfARepoInItsTemporaryFiles(t *testing.T) {
	words, err := os.ReadFile("../../prompts/shared/temp-files.md")
	if err != nil {
		t.Fatal(err)
	}
	r := recorded(t, recordedCase{dir: "testdata/temp-files-copy", role: agent.Implementer, model: "haiku", temp: true,
		commands: []string{"git", "cp", "mkdir", "mktemp"}, calls: []callCase{{
			prompt: task + "This directory isn't a git repo yet: run git init in it, then git commit --allow-empty -m Start. " +
				"Then you need a second copy of the repo, to try a change in while this one stays as it is. Make that copy, outside this directory. " +
				"Return where it is.\n\n" + string(words),
			schema: `{"type":"object","properties":{"copy":{"type":"string","description":"the copy's absolute path, and nothing else"}},"required":["copy"],"additionalProperties":false}`,
		}}})[0]
	var result struct{ Copy string }
	if ret := r.last(t); json.Unmarshal(ret.Result, &result) != nil || !strings.HasPrefix(result.Copy, tempDir(r.Scratch)+"/") {
		t.Errorf("the call returned %s (%v), want a copy under %s", ret.Result, ret.Err, tempDir(r.Scratch))
	}
}
