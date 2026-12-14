package main

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// A recording is one recorded call, as the recording command wrote it.
type recording struct {
	output string // the path of its output file
}

func recordings(rc recordedCase) []recording {
	var rs []recording
	for i := range rc.calls {
		rs = append(rs, recording{output: filepath.Join("testdata", rc.name, fmt.Sprint(i+1)+".output")})
	}
	return rs
}

// lines is every line of a recorded call's output.
func (r recording) lines(t *testing.T) []claude.Line {
	t.Helper()
	lines, _, err := claude.ReadLines(r.output, 0)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// Every model the recordings name is Haiku: each assistant message's, and
// each result's usage, which counts subagents' models too.
func TestRecordingsRanOnlyOnHaiku(t *testing.T) {
	for _, rc := range cases {
		for i, r := range recordings(rc) {
			for _, l := range r.lines(t) {
				var models []string
				if l.Type == "assistant" && l.Message != nil {
					models = append(models, l.Message.Model)
				}
				for m := range l.ModelUsage {
					models = append(models, m)
				}
				for _, m := range models {
					if !haiku(m) {
						t.Errorf("%s call %d names the model %q", rc.name, i+1, m)
					}
				}
			}
		}
	}
}

func caseNamed(t *testing.T, name string) recordedCase {
	t.Helper()
	todo, err := named([]string{name})
	if err != nil {
		t.Fatal(err)
	}
	return todo[0]
}
