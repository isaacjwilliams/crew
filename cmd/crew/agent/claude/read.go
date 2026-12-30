package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// Read decodes the output of the call spec started, from offset on, into
// crew's events. Each line is read with spec, and a failed turn's end also with
// the last rate_limit_event line before it, even one before offset: so the
// output reads the same whoever started the call, and wherever a read starts.
func (a *Agent) Read(spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
	lines, next, err := ReadLines(spec.Output, offset)
	var events []agent.Event
	// limit is what the last rate_limit_event before the line being read
	// said. Only a failed turn's end needs it, so the lines before offset are
	// read for it only then, and only when no line since offset has said it.
	var limit rateLimit
	known := false
	for _, l := range lines {
		switch {
		case l.Type == "rate_limit_event":
			limit, known = l.RateLimitInfo, true
		case l.Returns() && l.IsError && !known:
			before, err := lastRateLimit(spec.Output, offset)
			if err != nil {
				return nil, offset, err
			}
			limit, known = before, true
		}
		// A line that ends a turn may say what the turn told the agent, so its
		// Told goes before its other events.
		if id := l.told(); id != "" {
			events = append(events, agent.Told{ID: id})
		}
		events = append(events, l.events(spec, limit)...)
	}
	return events, next, err
}

// events is what l tells crew of the call spec started, apart from what told
// gives. It's read with limit, the last rate_limit_event before it. Most lines
// tell crew nothing: the echo of a message crew sent, say, whose
// command_lifecycle lines give its Queued and its Taken.
func (l Line) events(spec agent.Spec, limit rateLimit) []agent.Event {
	switch {
	case l.Type == "assistant":
		return l.said()
	case l.Type == "user" && !l.IsReplay:
		return l.toolsDone()
	case l.Type == "command_lifecycle" && l.State == "queued":
		return []agent.Event{agent.Queued{ID: l.CommandUUID}}
	case l.Type == "command_lifecycle" && l.State == "started":
		return []agent.Event{agent.Taken{ID: l.CommandUUID}}
	case l.Type == "system" && l.Subtype == "init":
		return []agent.Event{agent.TurnBegan{}}
	case l.Type == "system" && l.Subtype == "background_tasks_changed":
		var b agent.Background
		for _, t := range l.Tasks {
			b.Running, b.IDs = append(b.Running, t.Description), append(b.IDs, t.RunID)
		}
		return []agent.Event{b}
	case l.Type == "system" && l.Subtype == "api_retry":
		return []agent.Event{agent.Retrying{}}
	case l.Type == "": // none of Claude Code's JSON: see Line.Diagnostic
		return []agent.Event{agent.Diagnostic{Text: l.Diagnostic}}
	case l.Returns():
		return []agent.Event{agent.TurnEnded{Return: l.returned(spec, limit)}}
	case l.Type == "result": // an empty one
		return []agent.Event{agent.TurnEmpty{}}
	}
	return nil
}

// told is the ID of the background task l says the agent knows has ended, or
// "" for none. The agent is told by a notification: one that a turn takes in is
// a user line, and one that starts a turn is on the result line ending it. A
// task the agent stops gets no notification to take in, only the task's own
// line.
func (l Line) told() string {
	switch {
	case l.Origin.Kind == "task-notification":
		return l.Origin.RunID
	case l.Type == "system" && l.Subtype == "task_notification" && l.Status == "stopped":
		return l.RunID
	}
	return ""
}

// said is an agent's text and tool calls. Its thinking comes through empty.
func (l Line) said() []agent.Event {
	var events []agent.Event
	for _, b := range l.blocks() {
		switch b.Type {
		case "text":
			events = append(events, agent.Said{Agent: l.ParentToolUseID, Text: b.Text})
		case "tool_use":
			events = append(events, agent.ToolCall{Agent: l.ParentToolUseID, ID: b.ID, Tool: b.Name, Input: string(b.Input)})
		}
	}
	return events
}

// toolsDone is the end of each tool call whose result l holds.
func (l Line) toolsDone() []agent.Event {
	var events []agent.Event
	for _, b := range l.blocks() {
		if b.Type == "tool_result" {
			events = append(events, agent.ToolDone{Agent: l.ParentToolUseID, ID: b.ToolUseID, Output: text(b.Content), Failed: b.IsError})
		}
	}
	return events
}

// blocks are the pieces of l's message: none when it's a plain string, as a
// message crew sent is.
func (l Line) blocks() []block {
	var blocks []block
	if l.Message != nil {
		json.Unmarshal(l.Message.Content, &blocks)
	}
	return blocks
}

// text is a tool's result as text: the string it is, or its text blocks'
// text, a line each. Content of any other shape reads as no text.
func text(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var blocks []block
	json.Unmarshal(content, &blocks)
	var texts []string
	for _, b := range blocks {
		if b.Type == "text" {
			texts = append(texts, b.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// Returns says whether l ends a turn with a return: a result line with anything
// in it. A prompt a hook blocked runs no turn, but its result line holds the
// hook's message, so that's a return too, a failed one. So is the result line
// of a resume Claude Code refused, which holds only why.
//
// An empty result line returns nothing, so it can't replace an earlier turn's
// return. Claude Code writes one for a background notification that leaves the
// agent nothing to do, and first in a resume after the call's group was ended.
func (l Line) Returns() bool {
	return l.Type == "result" && (l.NumTurns > 0 || l.TerminalReason != "" || l.hasResult() || l.Result != "" || len(l.Errors) > 0)
}

func (l Line) hasResult() bool {
	return len(l.StructuredOutput) > 0 && !bytes.Equal(l.StructuredOutput, []byte("null"))
}

// returned is what a result line says the turn of the call spec started gave
// back, read with limit, the last rate_limit_event before it.
func (l Line) returned(spec agent.Spec, limit rateLimit) agent.Return {
	r := agent.Return{Session: l.SessionID, Turns: l.NumTurns, Usage: l.usage()}
	switch {
	case l.TerminalReason == "aborted_tools" || l.TerminalReason == "aborted_streaming":
		r.Err = agent.ErrInterrupted
	case l.hasResult():
		// The result text holds only the result again, as JSON: the agent's
		// last words aren't on the line.
		r.Result = l.StructuredOutput
	case l.TerminalReason == "completed" && l.IsError:
		// A turn that couldn't meet its schema ends so with is_error false,
		// so this is a failure the agent reports, in its words.
		r.Err = agent.Failed{Why: l.why()}
	case l.TerminalReason == "completed":
		// The turn ended of its own accord with no result, and its result
		// text is the agent's last words. With a schema, that means it
		// couldn't meet it, though the line's subtype says success.
		r.Message = l.Result
		if len(spec.Schema) > 0 {
			r.Err = agent.ErrNoResult
		}
	case l.cannotResume():
		r.Err = agent.ErrCannotResume
	case l.IsError && limit.Status == "rejected":
		// The turn failed while the account's requests were refused. Its
		// result says so too, with a 429, but so does a short server
		// throttle that isn't the account's limit.
		r.Err = agent.UsageLimit{Until: limit.until()}
	case l.noService():
		r.Err = agent.NoService{Why: l.why()}
	default:
		r.Err = agent.Failed{Why: l.why()}
	}
	return r
}

// noService says whether l's turn failed for want of the API rather than for what
// it asked: with no connection or no login, a login the API doesn't take, a
// throttle, or an error of the API's own.
func (l Line) noService() bool {
	switch l.APIError {
	case "connection_failed", "no_credential":
		return true
	}
	return l.APIErrorStatus == 401 || l.APIErrorStatus == 429 || l.APIErrorStatus >= 500
}

// cannotResume says whether l is Claude Code's refusal to resume a session it
// can't find, by its wording. A session another call is running in, it
// resumes all the same.
func (l Line) cannotResume() bool {
	return len(l.Errors) == 1 && strings.HasPrefix(l.Errors[0], "No conversation found with session ID: ")
}

// why is what stopped a turn that failed, in Claude Code's words.
func (l Line) why() string {
	switch {
	case l.Result != "":
		return l.Result
	case len(l.Errors) > 0:
		return strings.Join(l.Errors, "; ")
	}
	return fmt.Sprintf("the turn ended %s (%s)", l.Subtype, l.TerminalReason)
}

// until is when the limit lifts: zero when the line doesn't say, as a
// rejection for want of usage credits doesn't.
func (r rateLimit) until() time.Time {
	if r.ResetsAt == 0 {
		return time.Time{}
	}
	return time.Unix(r.ResetsAt, 0)
}

// usage is the session's spend so far, by model, and the size of the last
// request: what it sent, in fresh input and in the cache written and read.
func (l Line) usage() agent.Usage {
	u := agent.Usage{Models: map[string]agent.Spend{}}
	for model, m := range l.ModelUsage {
		u.Models[model] = agent.Spend(m)
	}
	if its := l.Usage.Iterations; len(its) > 0 {
		last := its[len(its)-1]
		u.Context = last.Input + last.CacheWrite + last.CacheRead
	}
	return u
}
