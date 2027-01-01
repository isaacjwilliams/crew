package recordings

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The message names the caller's package in the command, and says to record
// what's missing, or to record again what differs, if that's intended.
func TestCurrentSaysWhyAndHowToRecordInTheCallersPackage(t *testing.T) {
	const command = ", from the repo's root, with:\n  go test ./cmd/crew -run '^TestCurrentSaysWhyAndHowToRecordInTheCallersPackage$' -record"
	for _, tc := range []struct {
		stale Staleness
		want  string
	}{
		{Staleness{Why: "has no recording", Missing: true}, "dir: has no recording\nRecord it" + command},
		{Staleness{Why: "differs"}, "dir: differs\nIf that's intended, record it again" + command},
	} {
		_, err := Current(t, "./cmd/crew", "dir", tc.stale, nil, false)
		if err == nil || err.Error() != tc.want {
			t.Errorf("got %v, want %q", err, tc.want)
		}
	}
}

func TestCurrentRecordsAStaleRecordingAndReadsIt(t *testing.T) {
	dir := t.TempDir()
	makeRecording := func() error {
		for name, data := range map[string]string{"1.json": "{}", "1.stdin": "", "1.output": ""} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
				return err
			}
		}
		return nil
	}
	calls, err := Current(t, "./cmd/crew", dir, Staleness{Why: "differs"}, makeRecording, true)
	if err != nil || len(calls) != 1 {
		t.Errorf("got %d calls and %v, want the 1 recorded", len(calls), err)
	}
}

func TestCurrentSaysWhyRecordingFailed(t *testing.T) {
	failed := errors.New("not started")
	_, err := Current(t, "./cmd/crew", "dir", Staleness{Why: "differs"}, func() error { return failed }, true)
	if !errors.Is(err, failed) || err.Error() != "recording dir: not started" {
		t.Errorf("got %v, want it to say recording dir failed, and why", err)
	}
}

func TestClaudeStartsWithTheAccountAndNotTheSession(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/config")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "token")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "session")
	var env []string
	Current(t, "./cmd/crew", "dir", Staleness{Why: "differs"}, func() error {
		env = os.Environ()
		return errors.New("not started")
	}, true)
	for _, e := range []string{"CLAUDE_CONFIG_DIR=/config", "CLAUDE_CODE_OAUTH_TOKEN=token"} {
		if !slices.Contains(env, e) {
			t.Errorf("claude's environment lacks %s", e)
		}
	}
	if slices.Contains(env, "CLAUDE_CODE_SESSION_ID=session") {
		t.Error("claude's environment has the session's CLAUDE_CODE_SESSION_ID")
	}
}

func TestToJudgeSaysWhyThereIsNothingToJudge(t *testing.T) {
	unreadable := t.TempDir()
	if err := os.WriteFile(filepath.Join(unreadable, "1.json"), []byte("not JSON"), 0o644); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{
		t.TempDir(): "has no recording",
		unreadable:  "can't be read: " + filepath.Join(unreadable, "1.json") + ": invalid character 'o' in literal null (expecting 'u')",
	} {
		if _, got := ToJudge(dir); got != (Staleness{Why: want, Missing: true}) {
			t.Errorf("got %+v, want %q, missing", got, want)
		}
	}
}

// The command names one case alone, when each case is a subtest.
func TestCurrentNamesTheCommandThatRecordsASubtestsCase(t *testing.T) {
	t.Run("one-case", func(t *testing.T) {
		_, err := Current(t, "./cmd/crew", "testdata/one-case", Staleness{Why: "has no recording", Missing: true}, nil, false)
		want := `testdata/one-case: has no recording
Record it, from the repo's root, with:
  go test ./cmd/crew -run '^TestCurrentNamesTheCommandThatRecordsASubtestsCase$/^one-case$' -record`
		if err == nil || err.Error() != want {
			t.Errorf("got:\n%v\nwant:\n%s", err, want)
		}
	})
}
