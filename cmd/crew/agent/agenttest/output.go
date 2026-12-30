package agenttest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// A call's output is one line of JSON for each event, under its kind's name.
type line struct {
	Said       *agent.Said       `json:"said,omitempty"`
	ToolCall   *agent.ToolCall   `json:"tool_call,omitempty"`
	ToolDone   *agent.ToolDone   `json:"tool_done,omitempty"`
	TurnBegan  *agent.TurnBegan  `json:"turn_began,omitempty"`
	TurnEmpty  *agent.TurnEmpty  `json:"turn_empty,omitempty"`
	Queued     *agent.Queued     `json:"queued,omitempty"`
	Taken      *agent.Taken      `json:"taken,omitempty"`
	Background *agent.Background `json:"background,omitempty"`
	Told       *agent.Told       `json:"told,omitempty"`
	Diagnostic *agent.Diagnostic `json:"diagnostic,omitempty"`
	Retrying   *agent.Retrying   `json:"retrying,omitempty"`
	TurnEnded  *turnEnded        `json:"turn_ended,omitempty"`
}

type turnEnded struct {
	Result  json.RawMessage `json:"result,omitempty"`
	Session string          `json:"session"`
	Turns   int             `json:"turns"`
	Usage   agent.Usage     `json:"usage"`
	Error   *failure        `json:"error,omitempty"`
	Message string          `json:"message,omitempty"`
}

// failure is a turn's error, by its kind.
type failure struct {
	Kind  string    `json:"kind"` // interrupted, no result, cannot resume, usage limit, no service or failed
	Until time.Time `json:"until,omitzero"`
	Why   string    `json:"why,omitempty"`
}

// Line is e as a call's output holds it, for a test that writes the output
// itself.
func Line(e agent.Event) []byte {
	b, err := json.Marshal(encode(e))
	if err != nil {
		panic(err) // every event encodes
	}
	return append(b, '\n')
}

func encode(e agent.Event) line {
	switch e := e.(type) {
	case agent.Said:
		return line{Said: &e}
	case agent.ToolCall:
		return line{ToolCall: &e}
	case agent.ToolDone:
		return line{ToolDone: &e}
	case agent.TurnBegan:
		return line{TurnBegan: &e}
	case agent.TurnEmpty:
		return line{TurnEmpty: &e}
	case agent.Queued:
		return line{Queued: &e}
	case agent.Taken:
		return line{Taken: &e}
	case agent.Background:
		return line{Background: &e}
	case agent.Told:
		return line{Told: &e}
	case agent.Diagnostic:
		return line{Diagnostic: &e}
	case agent.Retrying:
		return line{Retrying: &e}
	case agent.TurnEnded:
		r := e.Return
		return line{TurnEnded: &turnEnded{Result: r.Result, Session: r.Session, Turns: r.Turns, Usage: r.Usage, Error: encodeErr(r.Err), Message: r.Message}}
	}
	panic(fmt.Sprintf("agenttest can't write the event %T", e))
}

func encodeErr(err error) *failure {
	var limit agent.UsageLimit
	var noService agent.NoService
	switch {
	case err == nil:
		return nil
	case errors.Is(err, agent.ErrInterrupted):
		return &failure{Kind: "interrupted"}
	case errors.Is(err, agent.ErrNoResult):
		return &failure{Kind: "no result"}
	case errors.Is(err, agent.ErrCannotResume):
		return &failure{Kind: "cannot resume"}
	case errors.As(err, &limit):
		return &failure{Kind: "usage limit", Until: limit.Until}
	case errors.As(err, &noService):
		return &failure{Kind: "no service", Why: noService.Why}
	}
	return &failure{Kind: "failed", Why: err.Error()}
}

func decode(l line) (agent.Event, error) {
	switch {
	case l.Said != nil:
		return *l.Said, nil
	case l.ToolCall != nil:
		return *l.ToolCall, nil
	case l.ToolDone != nil:
		return *l.ToolDone, nil
	case l.TurnBegan != nil:
		return *l.TurnBegan, nil
	case l.TurnEmpty != nil:
		return *l.TurnEmpty, nil
	case l.Queued != nil:
		return *l.Queued, nil
	case l.Taken != nil:
		return *l.Taken, nil
	case l.Background != nil:
		return *l.Background, nil
	case l.Told != nil:
		return *l.Told, nil
	case l.Diagnostic != nil:
		return *l.Diagnostic, nil
	case l.Retrying != nil:
		return *l.Retrying, nil
	case l.TurnEnded != nil:
		t := l.TurnEnded
		err, decodeErr := t.Error.decode()
		return agent.TurnEnded{Return: agent.Return{Result: t.Result, Session: t.Session, Turns: t.Turns, Usage: t.Usage, Err: err, Message: t.Message}}, decodeErr
	}
	return nil, errors.New("the line holds no event")
}

func (f *failure) decode() (error, error) {
	if f == nil {
		return nil, nil
	}
	switch f.Kind {
	case "interrupted":
		return agent.ErrInterrupted, nil
	case "no result":
		return agent.ErrNoResult, nil
	case "cannot resume":
		return agent.ErrCannotResume, nil
	case "usage limit":
		return agent.UsageLimit{Until: f.Until}, nil
	case "no service":
		return agent.NoService{Why: f.Why}, nil
	case "failed":
		return agent.Failed{Why: f.Why}, nil
	}
	return nil, fmt.Errorf("the turn ended with an error of an unknown kind, %q", f.Kind)
}

// Read reads the whole lines of spec's Output from offset on. Each holds an
// event as the fake wrote it, its return already judged against spec.
func (*Fake) Read(spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
	file, err := os.Open(spec.Output)
	if err != nil {
		return nil, offset, err
	}
	defer file.Close()
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, err
	}
	b, err := io.ReadAll(file)
	if err != nil {
		return nil, offset, err
	}
	whole := b[:bytes.LastIndexByte(b, '\n')+1]
	var events []agent.Event
	for l := range bytes.Lines(whole) {
		var decoded line
		err := json.Unmarshal(l, &decoded)
		e, errEvent := decode(decoded)
		if err = errors.Join(err, errEvent); err != nil {
			return nil, offset, fmt.Errorf("%s holds a line agenttest can't read, %q: %w", spec.Output, bytes.TrimSpace(l), err)
		}
		events = append(events, e)
	}
	return events, offset + int64(len(whole)), nil
}
