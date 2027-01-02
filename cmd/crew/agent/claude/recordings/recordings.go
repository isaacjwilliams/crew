// Package recordings keeps recordings of real Claude Code calls in files, for
// tests to replay in claude's place: what crew sent each call, and what the call
// wrote. A test that replays one first checks that it's current: that it holds
// what crew sends today. With -record, real Claude Code makes those that aren't
// (Current). A recording holds the calls of one case: what a test runs and
// records together. Only test files import this package: it adds that flag.
package recordings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// A Call is one recorded call, as Make wrote it: what crew sent it, and its
// output.
type Call struct {
	Sent
	Output string // the path of its output file
}

// Sent is what crew sent a call, with the session and scratch directory the run
// that sent it chose, and how the call exited.
type Sent struct {
	Session string   `json:"session"`
	Scratch string   `json:"scratch"` // the directory the case ran in; a recording names it as in /tmp (inTmp)
	Args    []string `json:"args"`    // the command line, as the call's group was given it
	Exit    int      `json:"exit"`    // claude's exit status
	// Files are what a check's call had in its directory's .claude for Claude
	// Code to load, as it started: each file's content, by its path there.
	Files map[string]string `json:"files,omitempty"`
	Stdin []byte            `json:"-"` // in a file of its own
}

// Read reads the recording in dir: each call's files, from 1.json on, as Make
// wrote them. It's none when dir holds no 1.json. It names each call's output,
// and reads none: a call that has lost its output is an error.
func Read(dir string) ([]Call, error) {
	var calls []Call
	for n := 1; ; n++ {
		base := filepath.Join(dir, fmt.Sprint(n))
		b, err := os.ReadFile(base + ".json")
		if errors.Is(err, fs.ErrNotExist) {
			return calls, nil
		}
		if err != nil {
			return nil, err
		}
		c := Call{Output: base + ".output"}
		if err := json.Unmarshal(b, &c.Sent); err != nil {
			return nil, fmt.Errorf("%s.json: %w", base, err)
		}
		if c.Stdin, err = os.ReadFile(base + ".stdin"); err != nil {
			return nil, err
		}
		if _, err := os.Stat(c.Output); err != nil {
			return nil, err
		}
		calls = append(calls, c)
	}
}

// Every is each recording whose directory matches pattern, by its directory,
// whichever case it records. Under -record it skips t: a case's test may be
// about to make or remake its recording, so the recordings are read on a run
// that records nothing.
func Every(t *testing.T, pattern string) map[string][]Call {
	t.Helper()
	if *Record {
		t.Skip("the recordings may be about to change: run without -record to check them")
	}
	dirs, err := filepath.Glob(pattern)
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no recordings in %s: %v", pattern, err)
	}
	all := map[string][]Call{}
	for _, dir := range dirs {
		if all[dir], err = Read(dir); err != nil {
			t.Fatal(err)
		}
	}
	return all
}

// CheckPublic fails t for each recording that matches pattern and holds what
// public takes out of a call's output: the account's usage and details, the
// person's own plugins, and the UID in Claude Code's temp directory. Each
// package that keeps recordings has a test that calls it.
func CheckPublic(t *testing.T, pattern string) {
	t.Helper()
	for dir, recorded := range Every(t, pattern) {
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

// Make makes the recording in dir, in place of what it held: makeCalls makes the
// case's calls in a scratch directory, and what they were sent and gave back is
// written to dir (write). It writes nothing when makeCalls fails.
func Make(dir string, makeCalls func(scratch string) ([]Call, error)) error {
	scratch, err := os.MkdirTemp("", "crew-record-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	calls, err := makeCalls(scratch)
	if err != nil {
		return err
	}
	return write(dir, scratch, calls)
}

// write writes calls to dir, in place of what it held: for each call, the
// command line (n.json), what crew wrote to stdin (n.stdin) and the call's
// output file (n.output), with Claude Code's stderr in it as crew gets it, less
// what tells of the account or the machine (public). Each file names the calls'
// scratch directory as though it were in /tmp (inTmp). It writes nothing if
// anything it would write names this machine's home directory.
func write(dir, scratch string, calls []Call) error {
	var files []file
	for i, c := range calls {
		recorded, err := json.MarshalIndent(c.Sent, "", "  ")
		if err != nil {
			return err
		}
		output, err := os.ReadFile(c.Output)
		if err != nil {
			return err
		}
		if output, err = public(output); err != nil {
			return err
		}
		n := fmt.Sprint(i + 1)
		files = append(files,
			file{n + ".json", inTmp(append(recorded, '\n'), scratch)},
			file{n + ".output", inTmp(output, scratch)},
			file{n + ".stdin", inTmp(c.Stdin, scratch)})
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	for _, f := range files {
		if bytes.Contains(f.data, []byte(home)) {
			return fmt.Errorf("%s names the home directory, %s", f.name, home)
		}
	}
	return replace(dir, files)
}

// notInFolderNames is what Claude Code replaces with a dash when it names a
// project's folder for the project's path.
var notInFolderNames = regexp.MustCompile(`[^a-zA-Z0-9]`)

// inTmp is data with scratch named as though it were in /tmp, both as a path and
// with dashes, as in the name of a project's folder. Where it really is can be in
// the home directory, as a task's temp folder is, and would name the user.
func inTmp(data []byte, scratch string) []byte {
	tmp := "/tmp/" + filepath.Base(scratch)
	dashed := func(path string) []byte { return notInFolderNames.ReplaceAll([]byte(path), []byte("-")) }
	data = bytes.ReplaceAll(data, []byte(scratch), []byte(tmp))
	return bytes.ReplaceAll(data, dashed(scratch), dashed(tmp))
}

// A file is one file of a recording.
type file struct {
	name string
	data []byte
}

// replace puts files in dir, in place of what it held.
func replace(dir string, files []file) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f.name), f.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// accountFields are what Claude Code puts on a line about the account or the
// machine, not the call: when the login expires, on each result line, and a
// socket under /run/user/<uid>, on each init line.
var accountFields = []string{"credential_expires_at", "messaging_socket_path"}

var accountField = regexp.MustCompile(`,"(` + strings.Join(accountFields, "|") + `)":"(?:[^"\\]|\\.)*"`)

// userTemp is the directory Claude Code writes a background command's or a
// subagent's output to, under the temp directory, named for the user's UID.
// Its paths show up in a call's output wherever that output is mentioned.
var userTemp = regexp.MustCompile(`/claude-[0-9]+/`)

// ownPlugin is a plugin the person has installed, in an init line's list. Claude
// Code lists them even for a call told to load none. It takes the comma before
// the entry, or the one after it when the entry is first, so the list stays valid
// JSON.
var ownPlugin = func() *regexp.Regexp {
	plugin := `\{"name":"[^"]*","path":"[^"]*/plugins/cache/[^"]*"[^{}]*\}`
	return regexp.MustCompile("," + plugin + "|" + plugin + ",?")
}()

// public is a call's output without what tells of the account or the machine
// that made it: rate_limit_event lines, which report the account's usage,
// accountFields, the person's own plugins, and the UID in userTemp's paths. It
// refuses output still naming rate_limit_event or an account field once they're
// taken out, as it would if Claude Code wrote them some other way.
func public(output []byte) ([]byte, error) {
	var kept []byte
	for _, line := range bytes.SplitAfter(output, []byte("\n")) {
		var l claude.Line
		if json.Unmarshal(line, &l) == nil && l.Type == "rate_limit_event" {
			continue
		}
		line = accountField.ReplaceAll(line, nil)
		line = ownPlugin.ReplaceAll(line, nil)
		kept = append(kept, userTemp.ReplaceAll(line, []byte("/claude-<uid>/"))...)
	}
	for _, s := range append([]string{"rate_limit_event"}, accountFields...) {
		if bytes.Contains(kept, []byte(s)) {
			return nil, fmt.Errorf("the output still names %s once it's taken out: Claude Code must write it some other way now", s)
		}
	}
	return kept, nil
}
