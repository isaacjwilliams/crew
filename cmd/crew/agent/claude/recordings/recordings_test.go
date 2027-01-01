package recordings

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// everywhere is where the recordings are, from this package's directory:
// agent/claude's own, and the evidence judge's.
var everywhere = []string{"../testdata/*", "../../../testdata/judge-evidence/*"}

func TestARecordingThatHasLostACallsOutputCantBeRead(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{"1.json": "{}", "1.stdin": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := "stat " + filepath.Join(dir, "1.output") + ": no such file or directory"
	if calls, err := Read(dir); err == nil || err.Error() != want {
		t.Errorf("got %v and the error %v, want the error %q", calls, err, want)
	}
}

func TestRecordLeavesEveryRecordingUnread(t *testing.T) {
	defer func(was bool) { *Record = was }(*Record)
	*Record = true
	read := false
	t.Run("check", func(t *testing.T) {
		Every(t, everywhere...)
		read = true
	})
	if read {
		t.Error("read every recording under -record")
	}
}

// No recording holds what public takes out of a call's output: the account's
// usage and details, the person's own plugins, and the UID in Claude Code's temp
// directory.
func TestRecordingsArePublic(t *testing.T) {
	for dir, recorded := range Every(t, everywhere...) {
		for i, r := range recorded {
			output, err := os.ReadFile(r.Output)
			if err != nil {
				t.Fatal(err)
			}
			if kept, err := public(output); err != nil || !bytes.Equal(kept, output) {
				t.Errorf("%s call %d's output holds what public takes out: %v", dir, i+1, err)
			}
		}
	}
}

func TestPublicTakesOutTheAccountsUsageAndDetails(t *testing.T) {
	output := `{"type":"system","subtype":"init","session_id":"s","messaging_socket_path":"/run/user/1000/cc-socks/1.sock","view_mode":"default"}
{"type":"rate_limit_event","rate_limit_info":{"utilization":0.89,"isUsingOverage":false},"session_id":"s"}
{"type":"system","subtype":"task_notification","status":"completed","output_file":"/tmp/claude-1000/-tmp-work/s/tasks/a1.output"}
{"type":"result","terminal_reason":"completed","credential_expires_at":"2027-01-13T11:32:38.133Z","written_at":"2026-12-14T23:08:01.652Z"}
Error: a line of stderr
`
	want := `{"type":"system","subtype":"init","session_id":"s","view_mode":"default"}
{"type":"system","subtype":"task_notification","status":"completed","output_file":"/tmp/claude-<uid>/-tmp-work/s/tasks/a1.output"}
{"type":"result","terminal_reason":"completed","written_at":"2026-12-14T23:08:01.652Z"}
Error: a line of stderr
`
	got, err := public([]byte(output))
	if err != nil || string(got) != want {
		t.Errorf("got %v:\n%s\nwant:\n%s", err, got, want)
	}
}

func TestPublicTakesOutThePersonsOwnPlugins(t *testing.T) {
	const (
		own     = `{"name":"cards","path":"/home/ana/.claude/plugins/cache/market/cards/0.1.0","source":"cards@market","version":"0.1.0"}`
		builtin = `{"name":"agents-md","path":"builtin","source":"agents-md@builtin"}`
		cases   = `{"name":"crew-plugin","path":"/tmp/case/plugins/crew-market/crew-plugin","source":"crew-plugin@crew-market"}`
	)
	for listed, want := range map[string]string{
		own:                               "",
		own + "," + own + "," + builtin:   builtin,
		builtin + "," + own + "," + own:   builtin,
		builtin + "," + own + "," + cases: builtin + "," + cases,
		own + "," + cases + "," + own:     cases,
	} {
		line := `{"type":"system","subtype":"init","plugins":[%s],"view_mode":"default"}` + "\n"
		got, err := public(fmt.Appendf(nil, line, listed))
		if want := fmt.Sprintf(line, want); err != nil || string(got) != want {
			t.Errorf("got %v:\n%s\nwant:\n%s", err, got, want)
		}
	}
}

// Should Claude Code write one of them some other way, the recording isn't
// written at all.
func TestPublicRefusesWhatItCantTakeOut(t *testing.T) {
	_, err := public([]byte(`{"type":"result","credential_expires_at":null}` + "\n"))
	if want := "the output still names credential_expires_at once it's taken out: Claude Code must write it some other way now"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}
