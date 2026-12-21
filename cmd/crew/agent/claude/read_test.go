package claude

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// An interrupt that lands while the reply is still streaming ends the turn
// aborted_streaming, not aborted_tools. No recording shows one: the line is
// the interrupt recording's result, with that reason.
func TestATurnInterruptedWhileStreamingReturnsInterrupted(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	write(t, output, `{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":3,"terminal_reason":"aborted_streaming",`+
		`"structured_output":null,"errors":["[ede_diagnostic] result_type=user last_content_type=n/a stop_reason=tool_use"]}`+"\n")
	events, _, err := New(Config{}).Read(agent.Spec{Output: output}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %+v, want the turn's end", events)
	}
	if ended, ok := events[0].(agent.TurnEnded); !ok || !errors.Is(ended.Return.Err, agent.ErrInterrupted) {
		t.Errorf("got %+v, want it interrupted", events[0])
	}
}

// A result line that ran no turn ends the turn with ErrCannotResume only for
// Claude Code's refusal of a session it can't find. Any other reason in its
// errors is a plain failure, with that reason. No recording shows one: the
// line is the refusal's, with another reason.
func TestATurnThatRanNothingForAnotherReasonFails(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	write(t, output, `{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":0,"stop_reason":null,`+
		`"session_id":"03a75248-ba2f-42c6-8fca-4a0dd7ee492f","errors":["Session is locked"]}`+"\n")
	events, _, err := New(Config{}).Read(agent.Spec{Output: output}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %+v, want the turn's end", events)
	}
	ended, ok := events[0].(agent.TurnEnded)
	if failed := (agent.Failed{}); !ok || !errors.As(ended.Return.Err, &failed) || failed.Why != "Session is locked" {
		t.Errorf("got %+v, want it failed, with why", events[0])
	}
}

// A turn that ends completed with is_error set reports a failure, which comes
// back as one in its words, not as a turn that couldn't meet its schema: that
// one ends with is_error false (testdata/no-result). No recording shows one:
// the line is no-result's, with is_error set.
func TestACompletedTurnThatReportsAnErrorFails(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	write(t, output, `{"type":"result","subtype":"success","is_error":true,"num_turns":1,"terminal_reason":"completed",`+
		`"result":"The agent couldn't go on.","session_id":"03a75248-ba2f-42c6-8fca-4a0dd7ee492f"}`+"\n")
	events, _, err := New(Config{}).Read(agent.Spec{Output: output, Schema: []byte(`{"type":"object"}`)}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %+v, want the turn's end", events)
	}
	ended, ok := events[0].(agent.TurnEnded)
	if failed := (agent.Failed{}); !ok || !errors.As(ended.Return.Err, &failed) || failed.Why != "The agent couldn't go on." {
		t.Errorf("got %+v, want it failed, with why", events[0])
	}
}

// What starts claude writes to the call's output too, and Read passes its
// words on as a diagnostic: here systemd-run's, which couldn't make the call's
// scope, so claude never ran.
func TestWhatStartsClaudeSaysComesBackAsADiagnostic(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	why := "Failed to connect to user scope bus via local transport: No such file or directory"
	write(t, output, why+"\n")
	events, _, err := New(Config{}).Read(agent.Spec{Output: output}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := []agent.Event{agent.Diagnostic{Text: why}}; !slices.Equal(events, want) {
		t.Errorf("got %+v, want %+v", events, want)
	}
}
