package claude

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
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
	// lists every task running in the background.
	TaskID string `json:"task_id"`
	Status string `json:"status"`
	Tasks  []struct {
		Description string `json:"description"`
	} `json:"tasks"`

	// A control_response answers a control request.
	Response *struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
	} `json:"response"`

	// A result line ends a turn.
	NumTurns         int             `json:"num_turns"`
	TerminalReason   string          `json:"terminal_reason"`
	IsError          bool            `json:"is_error"` // the turn ended in an error the agent reports
	StructuredOutput json.RawMessage `json:"structured_output"`
	Result           string          `json:"result"` // the agent's last words, or what stopped it
	Errors           []string        `json:"errors"`
	Usage            struct {
		Iterations []struct {
			Input      int `json:"input_tokens"`
			CacheWrite int `json:"cache_creation_input_tokens"`
			CacheRead  int `json:"cache_read_input_tokens"`
		} `json:"iterations"` // a request each, the last last
	} `json:"usage"` // the last turn's main thread
	ModelUsage map[string]modelUsage `json:"modelUsage"` // the session's so far, by model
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
	var lines []Line
	for {
		end := bytes.IndexByte(b, '\n')
		if end < 0 {
			return lines, offset, nil
		}
		var l Line
		json.Unmarshal(b[:end], &l)
		if l.Type == "" {
			l = Line{Diagnostic: string(b[:end])}
		}
		lines = append(lines, l)
		b, offset = b[end+1:], offset+int64(end)+1
	}
}
