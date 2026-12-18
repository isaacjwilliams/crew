package claude

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// ReadLines leaves a line still being written for the next read.
func TestReadLinesWaitsForAWholeLine(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	first := `{"type":"system"}` + "\n"
	write(t, output, first+`{"type":"result","terminal_`)
	lines, offset, err := ReadLines(output, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].Type != "system" || offset != int64(len(first)) {
		t.Fatalf("got %+v up to %d, want the system line up to %d", lines, offset, len(first))
	}

	write(t, output, first+`{"type":"result","terminal_reason":"completed"}`+"\n")
	lines, next, err := ReadLines(output, offset)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].Type != "result" || lines[0].TerminalReason != "completed" {
		t.Errorf("got %+v, want the result line, once", lines)
	}
	if info, _ := os.Stat(output); next != info.Size() {
		t.Errorf("got offset %d, want the end, %d", next, info.Size())
	}
}

// A line of stderr isn't JSON: it comes back as written, a diagnostic with no
// Type.
func TestReadLinesKeepsALineOfStderrAsADiagnostic(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	write(t, output, "Error: a line of stderr\n")
	lines, _, err := ReadLines(output, 0)
	if err != nil || len(lines) != 1 || !reflect.DeepEqual(lines[0], Line{Diagnostic: "Error: a line of stderr"}) {
		t.Errorf("got %+v, %v, want the line as a diagnostic", lines, err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
