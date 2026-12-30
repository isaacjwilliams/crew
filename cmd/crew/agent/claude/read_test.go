package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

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

// Claude Code says how close the account is to its usage limit on
// rate_limit_event lines. No recording holds one (recording takes them out),
// and no account reaches its limit on cue, so these outputs are written by
// hand, each line in a shape Claude Code wrote or documents, named beside it.
//
// Each output is read whole, and in two reads split after its first lines, the
// second made by an Agent that didn't make the first, as another reader of a
// running call would. Both give the same events, and the turn's end returns
// want.
func TestOnlyARejectedRateLimitEventEndsATurnAtAUsageLimitWhereverAReadStarts(t *testing.T) {
	const (
		// The account's own line on 2026-12-14, at a warning: quoted in
		// 423-usage-limit-output-spike's report.
		warning = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","resetsAt":1797321600,"rateLimitType":"seven_day","utilization":0.89,` +
			`"overageStatus":"allowed","overageResetsAt":1798761600,"isUsingOverage":false,"surpassedThreshold":0.75,` +
			`"unifiedWindows":{"seven_day":{"utilization":0.89,"resetsAt":1797321600,"status":"allowed_warning","surpassedThreshold":0.75}},"overageEnabled":true},"session_id":"s"}`
		// That line past the weekly window's limit, with paid extra usage
		// covering the overflow: the window is rejected, but the top-level
		// status, which says whether requests are refused, isn't. The SDK's
		// field description says "A rejected window alone does not mean
		// requests are refused; the top-level status says whether they are."
		overage = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1797321600,"rateLimitType":"seven_day","utilization":1,` +
			`"overageStatus":"allowed","overageResetsAt":1798761600,"isUsingOverage":true,` +
			`"unifiedWindows":{"seven_day":{"utilization":1,"resetsAt":1797321600,"status":"rejected"}},"overageEnabled":true},"session_id":"s"}`
		// The warning's line at the limit: the SDK's rate_limit_info has
		// status "allowed" | "allowed_warning" | "rejected", resetsAt and
		// errorCode "credits_required" (agent-sdk/typescript.md), and the
		// SDK's field description says "resetsAt is unix epoch seconds".
		rejected = `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1797321600,"rateLimitType":"seven_day","utilization":1,` +
			`"overageStatus":"rejected","isUsingOverage":false,` +
			`"unifiedWindows":{"seven_day":{"utilization":1,"resetsAt":1797321600,"status":"rejected"}},"overageEnabled":false},"session_id":"s"}`
		// "the rejection is from a claude.ai subscription whose included
		// usage is exhausted, and the session cannot continue until the user
		// buys usage credits" (agent-sdk/typescript.md): no lift time.
		noCredits = `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","errorCode":"credits_required","isUsingOverage":false},"session_id":"s"}`
		// The rejected line once the limit has lifted, with the next window's
		// lift time.
		lifted = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1797926400,"rateLimitType":"seven_day","utilization":0.01,` +
			`"isUsingOverage":false,"unifiedWindows":{"seven_day":{"utilization":0.01,"resetsAt":1797926400,"status":"allowed"}},"overageEnabled":false},"session_id":"s"}`
		// A turn's text and its end with a result, as the recordings hold
		// them (testdata/contract-a1), trimmed.
		said     = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"ok"}]},"parent_tool_use_id":null,"session_id":"s"}`
		returned = `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"terminal_reason":"completed","api_error_status":null,` +
			`"result":"{\"answer\":\"ok\"}","structured_output":{"answer":"ok"},"session_id":"s"}`
		// A turn ended by an API error, from a real run on 2026-12-17 that
		// couldn't connect, quoted in 423's report.
		refused       = "API Error: Connection refused — a firewall or proxy may be blocking it (ECONNREFUSED)"
		refusedSaid   = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + refused + `"}],"context_management":null},"parent_tool_use_id":null,"session_id":"s","error":"server_error","is_api_error_message":true,"api_error":"connection_failed"}`
		refusedResult = `{"type":"result","subtype":"success","is_error":true,"num_turns":1,"terminal_reason":"api_error","api_error_status":null,"api_error":"connection_failed","result":"` + refused + `","session_id":"s"}`
		// The same lines at a short server throttle, a 429 that isn't the
		// account's limit, in errors.md's words for it. They carry the error
		// and status a usage limit's do: agent-sdk/typescript.md says "A 429
		// against your quota is 'rate_limit'", and api_error_status is "the
		// HTTP status code of the API error that terminated the conversation".
		throttled       = "API Error: Server is temporarily limiting requests (not your usage limit)"
		throttledSaid   = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + throttled + `"}],"context_management":null},"parent_tool_use_id":null,"session_id":"s","error":"rate_limit","is_api_error_message":true}`
		throttledResult = `{"type":"result","subtype":"success","is_error":true,"num_turns":1,"terminal_reason":"api_error","api_error_status":429,"result":"` + throttled + `","session_id":"s"}`
		// The same lines at the account's limit, in errors.md's words for
		// it, which the person reading them sees.
		limited       = "You've hit your weekly limit · resets Mon 12:00am"
		limitedSaid   = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + limited + `"}],"context_management":null},"parent_tool_use_id":null,"session_id":"s","error":"rate_limit","is_api_error_message":true}`
		limitedResult = `{"type":"result","subtype":"success","is_error":true,"num_turns":1,"terminal_reason":"api_error","api_error_status":429,"result":"` + limited + `","session_id":"s"}`
	)
	answered := agent.Return{Result: json.RawMessage(`{"answer":"ok"}`)}
	for _, c := range []struct {
		name        string
		first, then []string // the output, as the split read's two reads find it
		want        agent.Return
	}{
		{"a rejection", []string{rejected}, []string{limitedSaid, limitedResult}, agent.Return{Err: agent.UsageLimit{Until: time.Unix(1797321600, 0)}}},
		{"a rejection for want of credits", []string{noCredits}, []string{limitedSaid, limitedResult}, agent.Return{Err: agent.UsageLimit{}}},
		{"a rejection after a warning", []string{warning, rejected}, []string{limitedSaid, limitedResult}, agent.Return{Err: agent.UsageLimit{Until: time.Unix(1797321600, 0)}}},
		{"a turn returned at a warning", []string{warning}, []string{said, returned}, answered},
		{"a 429 at a warning", []string{warning}, []string{throttledSaid, throttledResult}, agent.Return{Err: agent.NoService{Why: throttled}}},
		{"a turn returned at a rejected window, paid for", []string{overage}, []string{said, returned}, answered},
		{"a refused connection at a rejected window, paid for", []string{overage}, []string{refusedSaid, refusedResult}, agent.Return{Err: agent.NoService{Why: refused}}},
		{"a 429 once a rejection has lifted", []string{rejected}, []string{lifted, throttledSaid, throttledResult}, agent.Return{Err: agent.NoService{Why: throttled}}},
		{"a 429 with no rate-limit line", []string{throttledSaid}, []string{throttledResult}, agent.Return{Err: agent.NoService{Why: throttled}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "output")
			spec := agent.Spec{Schema: []byte(`{"type":"object"}`), Output: output}
			first := strings.Join(c.first, "\n") + "\n"
			write(t, output, first)
			events, offset, err := New(Config{}).Read(spec, 0)
			if err != nil {
				t.Fatal(err)
			}
			write(t, output, first+strings.Join(c.then, "\n")+"\n")
			rest, _, err := New(Config{}).Read(spec, offset)
			if err != nil {
				t.Fatal(err)
			}
			whole, _, err := New(Config{}).Read(spec, 0)
			if err != nil {
				t.Fatal(err)
			}
			if split := append(events, rest...); !reflect.DeepEqual(split, whole) {
				t.Errorf("read in two, the output gave %+v, and read whole, %+v", split, whole)
			}
			want := c.want
			want.Session, want.Turns, want.Usage = "s", 1, agent.Usage{Models: map[string]agent.Spend{}}
			if ended, ok := whole[len(whole)-1].(agent.TurnEnded); !ok || !reflect.DeepEqual(ended.Return, want) {
				t.Errorf("the output ended with %+v, want the turn's end with %+v", whole[len(whole)-1], want)
			}
		})
	}
}

// A turn an API error ended had no service when the status says so: a login the
// API doesn't take, or an error of its own. Any other status is an answer to
// what was asked. The 401 is as 2.1.354 wrote it for a made-up token; the others
// are that line with another status.
func TestAnAPIErrorMeansNoServiceOnlyWhenTheRequestWasNotAtFault(t *testing.T) {
	for status, want := range map[int]error{
		401: agent.NoService{Why: "it broke"},
		500: agent.NoService{Why: "it broke"},
		529: agent.NoService{Why: "it broke"},
		400: agent.Failed{Why: "it broke"},
		403: agent.Failed{Why: "it broke"},
	} {
		output := filepath.Join(t.TempDir(), "output")
		write(t, output, fmt.Sprintf(`{"type":"result","subtype":"success","is_error":true,"num_turns":1,"terminal_reason":"api_error",`+
			`"api_error_status":%d,"result":"it broke","session_id":"s"}`+"\n", status))
		events, _, err := New(Config{}).Read(agent.Spec{Output: output}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if ended, ok := events[0].(agent.TurnEnded); !ok || ended.Return.Err != want {
			t.Errorf("with the status %d the turn's end was %+v, want the error %#v", status, events[0], want)
		}
	}
}
