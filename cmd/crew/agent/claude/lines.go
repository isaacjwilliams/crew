package claude

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
)

// A Line is one line of a call's output, decoded only as far as crew reads it
// so far: what the recordings' tests steer their calls by, and what they
// check.
type Line struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	UUID      string `json:"uuid"`
	IsReplay  bool   `json:"isReplay"` // a message from stdin, echoed
	Model     string `json:"model"`    // on the init line, the model the call runs on
	Message   *struct {
		Model string `json:"model"`
	} `json:"message"`

	// A command_lifecycle line tells how a message sent with a UUID is taken
	// in.
	CommandUUID string `json:"command_uuid"`
	State       string `json:"state"`

	// A task_started line says a command has started running, and a
	// task_notification what became of it.
	TaskID string `json:"task_id"`
	Status string `json:"status"`

	// A control_response answers a control request.
	Response *struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
	} `json:"response"`

	// A result line ends a turn.
	TerminalReason   string                     `json:"terminal_reason"`
	StructuredOutput json.RawMessage            `json:"structured_output"`
	ModelUsage       map[string]json.RawMessage `json:"modelUsage"`
}

// ReadLines decodes the whole lines of output from offset on, and returns the
// offset after the last of them: a line still being written waits for the
// next read. A line that isn't JSON, which Claude Code writes to stderr,
// decodes to a Line with no Type.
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
		json.Unmarshal(b[:end], &l) // stderr's lines aren't JSON: they stay a Line with no Type
		lines = append(lines, l)
		b, offset = b[end+1:], offset+int64(end)+1
	}
}
