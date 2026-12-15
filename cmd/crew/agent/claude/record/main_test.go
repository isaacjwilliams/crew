package main

import (
	"errors"
	"os/exec"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

func TestRunRefusesAModelOtherThanHaikuBeforeStartingAnything(t *testing.T) {
	t.Chdir("../../../../..") // the repo's root, whose agents/ the check reads
	for _, tc := range []struct {
		name string
		rc   recordedCase
		want string
	}{
		{"the case's own", recordedCase{name: "c", role: agent.Implementer, model: "sonnet", calls: []callCase{{}}},
			`c runs on "sonnet": recordings run on Haiku only`},
		{"its role's", recordedCase{name: "c", role: agent.Observer, model: "haiku", calls: []callCase{{}}},
			`c's role casual-observer runs on "sonnet", as agents/casual-observer.md pins it: recordings run on Haiku only`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A case that would run first, to show nothing starts before every case is checked.
			todo := []recordedCase{caseNamed(t, "new-session"), tc.rc}
			err := run(todo, func(*exec.Cmd) error {
				t.Fatal("started claude")
				return nil
			})
			if err == nil || err.Error() != tc.want {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// claude starts with the account the command runs as, and without what the
// Claude Code session it may run in set.
func TestRunKeepsTheAccountAndDropsTheSession(t *testing.T) {
	t.Chdir("../../../../..")
	t.Setenv("CLAUDE_CONFIG_DIR", "/config")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "token")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "session")
	var env []string
	run([]recordedCase{caseNamed(t, "new-session")}, func(cmd *exec.Cmd) error {
		env = cmd.Env
		return errors.New("not started")
	})
	for _, e := range []string{"CLAUDE_CONFIG_DIR=/config", "CLAUDE_CODE_OAUTH_TOKEN=token"} {
		if !slices.Contains(env, e) {
			t.Errorf("claude's environment lacks %s", e)
		}
	}
	if slices.Contains(env, "CLAUDE_CODE_SESSION_ID=session") {
		t.Error("claude's environment has the session's CLAUDE_CODE_SESSION_ID")
	}
}

func TestPublicTakesOutTheAccountsUsageAndDetails(t *testing.T) {
	output := `{"type":"system","subtype":"init","session_id":"s","messaging_socket_path":"/run/user/1000/cc-socks/1.sock","view_mode":"default"}
{"type":"rate_limit_event","rate_limit_info":{"utilization":0.89,"isUsingOverage":false},"session_id":"s"}
{"type":"result","terminal_reason":"completed","credential_expires_at":"2027-01-13T11:32:38.133Z","written_at":"2026-12-14T23:08:01.652Z"}
Error: a line of stderr
`
	want := `{"type":"system","subtype":"init","session_id":"s","view_mode":"default"}
{"type":"result","terminal_reason":"completed","written_at":"2026-12-14T23:08:01.652Z"}
Error: a line of stderr
`
	got, err := public([]byte(output))
	if err != nil || string(got) != want {
		t.Errorf("got %v:\n%s\nwant:\n%s", err, got, want)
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
