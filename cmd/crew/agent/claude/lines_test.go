package claude

import (
	"os"
	"path/filepath"
	"testing"
)

// ReadLines leaves a line still being written for the next read, and a line
// of stderr, which isn't JSON, comes back with no Type.
func TestReadLinesWaitsForAWholeLine(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	stderr := "Error: a line of stderr\n"
	write(t, output, stderr+`{"type":"result","terminal_`)
	lines, offset, err := ReadLines(output, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].Type != "" || offset != int64(len(stderr)) {
		t.Fatalf("got %+v up to %d, want a line with no Type up to %d", lines, offset, len(stderr))
	}

	write(t, output, stderr+`{"type":"result","terminal_reason":"completed"}`+"\n")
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

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
