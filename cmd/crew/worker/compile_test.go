package worker

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestCompilerRefusesMovesTheMachineRulesOut builds a small program for each
// kind of move the machine rules out, and checks go build refuses it for that
// reason. A program of allowed moves builds, so the refusals are the moves'.
func TestCompilerRefusesMovesTheMachineRulesOut(t *testing.T) {
	cases := []struct {
		name, code, refusal string
	}{
		{"allowed moves", `
			var s worker.Step = worker.Implementing{}.Implemented(worker.Implemented{})
			s = worker.Asked(worker.Exhaling{}, "q1").Answered("yes")
			s = worker.Conflicted(worker.Reviewing{Review: 2}, worker.Conflict{}).Resolved(worker.Resolved{})
			s = worker.AskedBase(worker.HandingOver{}, "q1").Answered()
			s = worker.Stop(worker.FixingCI{}).Released("go on")
			s = worker.WithUser{}.Merged()
			_ = s`, ""},
		{"a move a step doesn't have", `_ = worker.Implementing{}.HandedOver()`,
			"worker.Implementing has no field or method HandedOver"},
		{"a move to another step than its own", `var next worker.Exhaling = worker.Asked(worker.Implementing{}, "q1"); _ = next`,
			"worker.Blocked) as worker.Exhaling value"},
		{"a merge before the PR is open", `_ = worker.Implementing{}.Merged()`,
			"worker.Implementing has no field or method Merged"},
		{"a question from a step that makes no call", `_ = worker.Asked(worker.CheckingSize{}, "q1")`,
			"worker.CheckingSize) does not satisfy worker.Caller"},
		{"an answer resuming a step that makes no call", `_ = worker.Blocked{Then: worker.CheckingSize{}}`,
			"worker.CheckingSize does not implement worker.Caller"},
		{"a stop of a step that makes no call", `_ = worker.Stop(worker.CheckingSize{})`,
			"worker.CheckingSize) does not satisfy worker.Caller"},
		{"a release into a step that makes no call", `_ = worker.Stopped{Then: worker.HandingOver{}}`,
			"worker.HandingOver does not implement worker.Caller"},
		{"a conflict found by a step that doesn't check its base", `_ = worker.Conflicted(worker.OpeningPR{}, worker.Conflict{})`,
			"worker.OpeningPR) does not satisfy worker.BaseChecked"},
		{"a conflict resolved back into a step that doesn't check its base", `_ = worker.Resolving{Then: worker.OpeningPR{}}`,
			"worker.OpeningPR does not implement worker.BaseChecked"},
		{"a question about its base from a step that doesn't check it", `_ = worker.AskedBase(worker.OpeningPR{}, "q1")`,
			"worker.OpeningPR) does not satisfy worker.BaseChecked"},
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// The program is laid over a package path that doesn't exist in the
			// module, so it builds against this package without writing into it.
			pkg := filepath.Join(dir, "testdata", "moves", strconv.Itoa(i))
			src := filepath.Join(t.TempDir(), "main.go")
			code := "package main\n\nimport \"github.com/isaacjwilliams/crew/cmd/crew/worker\"\n\nfunc main() {\n" + c.code + "\n}\n"
			if err := os.WriteFile(src, []byte(code), 0o644); err != nil {
				t.Fatal(err)
			}
			overlay, _ := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(pkg, "main.go"): src}})
			overlayFile := filepath.Join(t.TempDir(), "overlay.json")
			if err := os.WriteFile(overlayFile, overlay, 0o644); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("go", "build", "-overlay", overlayFile, "-o", os.DevNull, pkg).CombinedOutput()
			switch {
			case c.refusal == "" && err != nil:
				t.Fatalf("go build refused it: %v\n%s", err, out)
			case c.refusal != "" && err == nil:
				t.Fatal("go build accepted it")
			case c.refusal != "" && !strings.Contains(string(out), c.refusal):
				t.Fatalf("go build refused it with\n%s\nwant %s", out, c.refusal)
			}
		})
	}
}
