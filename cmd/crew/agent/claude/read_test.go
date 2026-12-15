package claude

import (
	"errors"
	"path/filepath"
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
	events, _, err := New(Config{}).Read(output, 0)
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
