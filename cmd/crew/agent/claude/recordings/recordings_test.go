package recordings

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
)

// claudeRecordings are agent/claude's, from this package's directory. The tests
// here that need real recordings use those.
const claudeRecordings = "../testdata/*"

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
		Every(t, claudeRecordings)
		read = true
	})
	if read {
		t.Error("read every recording under -record")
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

// A recording is public, so one that names the home directory isn't written, and the
// one it would have taken the place of stays.
func TestMakeWritesNoRecordingThatNamesTheHomeDirectory(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	old := filepath.Join(dir, "1.json")
	if err := os.WriteFile(old, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Make(dir, func(scratch string) ([]Call, error) {
		output := filepath.Join(scratch, "output")
		return []Call{{Sent: Sent{Scratch: scratch}, Output: output}}, os.WriteFile(output, []byte("read "+home+"/notes\n"), 0o644)
	})
	if want := "1.output names the home directory, " + home; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	if kept, err := os.ReadFile(old); err != nil || string(kept) != "{}" {
		t.Errorf("the recording there before holds %q (%v), want it as it was", kept, err)
	}
}

// A task's temp folder, where a worker's recordings are made, is in the home directory.
// The recording names its scratch directory as though it were in /tmp, both as a path
// and as Claude Code writes one in the name of a project's folder.
func TestMakeNamesAScratchDirectoryInTheHomeAsInTmp(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	temp := filepath.Join(home, ".cache/crew/001-0a1b2c3d")
	if err := os.MkdirAll(temp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", temp)
	var name string
	err := Make(dir, func(scratch string) ([]Call, error) {
		name = filepath.Base(scratch)
		dashed := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(scratch, "-")
		output := filepath.Join(scratch, "output")
		sent := Sent{Scratch: scratch, Args: []string{"--add-dir", scratch + "/temp"}, Stdin: []byte("look in " + scratch + "/work\n")}
		return []Call{{Sent: sent, Output: output}}, os.WriteFile(output, []byte(scratch+"/temp/claude-1000/"+dashed+"-work/s/tasks/a1.output\n"), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	calls, err := Read(dir)
	if err != nil || len(calls) != 1 {
		t.Fatalf("read %d calls (%v), want the 1 made", len(calls), err)
	}
	scratch := "/tmp/" + name
	want := Sent{Scratch: scratch, Args: []string{"--add-dir", scratch + "/temp"}, Stdin: []byte("look in " + scratch + "/work\n")}
	if got := calls[0].Sent; !reflect.DeepEqual(got, want) {
		t.Errorf("it was sent %+v, want %+v", got, want)
	}
	output, err := os.ReadFile(calls[0].Output)
	if want := scratch + "/temp/claude-<uid>/-tmp-" + name + "-work/s/tasks/a1.output\n"; err != nil || string(output) != want {
		t.Errorf("its output is %q (%v), want %q", output, err, want)
	}
}
