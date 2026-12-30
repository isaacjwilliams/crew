package claude

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
)

// A Line is one line of a call's output, decoded as far as crew reads it.
type Line struct {
	// Diagnostic is the line as written when it's none of Claude Code's JSON:
	// what claude, or what starts it, wrote to stderr. It has no Type then.
	Diagnostic string `json:"-"`

	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	UUID      string `json:"uuid"`
	Model     string `json:"model"` // on the init line, the model the call runs on

	// The init line also names what the call loaded. Claude Code's own plugins
	// are among the plugins. A skill synced from claude.ai has syncedPrefix
	// before its folder's name, and is in no plugin listed. A claude.ai
	// connector is a server whose name starts with connectorPrefix.
	Skills  []string       `json:"skills"`
	Plugins []loadedPlugin `json:"plugins"`
	Servers []loadedServer `json:"mcp_servers"`

	// An assistant line is a message from an agent, and a user line one to
	// it: a tool's result, or a message from stdin, echoed.
	Message *message `json:"message"`
	// ParentToolUseID is the tool call that started the subagent the line is
	// from, or "" for the call's own agent, as agent.Event's Agent is.
	ParentToolUseID string `json:"parent_tool_use_id"`
	IsReplay        bool   `json:"isReplay"` // a message from stdin, echoed

	// A command_lifecycle line tells how a message sent with a UUID is taken
	// in.
	CommandUUID string `json:"command_uuid"`
	State       string `json:"state"`

	// A task_started line says a command has started running, and a
	// task_notification what became of it. A background_tasks_changed line
	// lists every task running in the background. RunID is the same on all
	// three, and is what Origin names a task by.
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	Status string `json:"status"`
	Tasks  []struct {
		Description string `json:"description"`
		RunID       string `json:"run_id"`
	} `json:"tasks"`

	// Origin is what a user line's message, or a result line's turn, came
	// from, when that wasn't crew. A background task's notification has the
	// Kind "task-notification", and the task's RunID.
	Origin struct {
		Kind  string `json:"kind"`
		RunID string `json:"runId"`
	} `json:"origin"`

	// A control_response answers a control request.
	Response *struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
	} `json:"response"`

	// A rate_limit_event line says how near the account is to its usage
	// limit.
	RateLimitInfo rateLimit `json:"rate_limit_info"`

	// A result line ends a turn.
	IsError          bool            `json:"is_error"`
	NumTurns         int             `json:"num_turns"`
	TerminalReason   string          `json:"terminal_reason"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	Result           string          `json:"result"` // the agent's last words, or what stopped it
	Errors           []string        `json:"errors"`
	// What ended a turn whose request to the API failed: a name, which Claude
	// Code gives only some errors, and the HTTP status, 0 when none came back.
	APIError       string `json:"api_error"`
	APIErrorStatus int    `json:"api_error_status"`
	Usage          struct {
		Iterations []struct {
			Input      int `json:"input_tokens"`
			CacheWrite int `json:"cache_creation_input_tokens"`
			CacheRead  int `json:"cache_read_input_tokens"`
		} `json:"iterations"` // a request each, the last last
	} `json:"usage"` // the last turn's main thread
	ModelUsage map[string]modelUsage `json:"modelUsage"` // the session's so far, by model
}

type loadedPlugin struct {
	Name   string `json:"name"`
	Source string `json:"source"` // its id: name@marketplace
}

type loadedServer struct {
	Name string `json:"name"`
}

type message struct {
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"` // blocks, or a string
}

// A block is a piece of a message: text, a tool call or a tool's result.
type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"` // a tool call's
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"` // the call a tool's result answers
	Content   json.RawMessage `json:"content"`     // a tool's result: blocks, or a string
	IsError   bool            `json:"is_error"`
}

// rateLimit is what a rate_limit_event line says of the account's usage limit.
// Only its top-level status says whether requests are refused: a window under
// unifiedWindows may be rejected while paid extra usage covers it. crew has
// this only from Claude Code's docs: no recording shows a real limit.
type rateLimit struct {
	Status   string `json:"status"`   // allowed, allowed_warning or rejected
	ResetsAt int64  `json:"resetsAt"` // when it lifts, in Unix seconds; 0 when it doesn't say
}

// modelUsage is one model's spend, with agent.Spend's fields under Claude
// Code's names: the same fields in the same order, so agent.Spend(m) converts
// one.
type modelUsage struct {
	Input      int     `json:"inputTokens"`
	CacheWrite int     `json:"cacheCreationInputTokens"`
	CacheRead  int     `json:"cacheReadInputTokens"`
	Output     int     `json:"outputTokens"`
	Dollars    float64 `json:"costUSD"`
}

// ReadLines decodes the whole lines of output from offset on, and returns the
// offset after the last of them: a line still being written waits for the
// next read. Every line of Claude Code's JSON has a type: a line without one
// is a Diagnostic.
func ReadLines(output string, offset int64) ([]Line, int64, error) {
	f, err := os.Open(output)
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, offset, err
	}
	lines, n := decode(b)
	return lines, offset + int64(n), nil
}

// lastRateLimit is what the last rate_limit_event line in output before offset
// said, or nothing when there's none.
func lastRateLimit(output string, offset int64) (rateLimit, error) {
	f, err := os.Open(output)
	if err != nil {
		return rateLimit{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, offset))
	if err != nil {
		return rateLimit{}, err
	}
	lines, _ := decode(b)
	for _, l := range slices.Backward(lines) {
		if l.Type == "rate_limit_event" {
			return l.RateLimitInfo, nil
		}
	}
	return rateLimit{}, nil
}

// decode decodes the whole lines in b, and says how many bytes they take.
func decode(b []byte) ([]Line, int) {
	var lines []Line
	n := 0
	for {
		end := bytes.IndexByte(b[n:], '\n')
		if end < 0 {
			return lines, n
		}
		var l Line
		json.Unmarshal(b[n:n+end], &l)
		if l.Type == "" {
			l = Line{Diagnostic: string(b[n : n+end])}
		}
		lines = append(lines, l)
		n += end + 1
	}
}
