package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// lint and CI's Mac run the Go tests through tests/side-by-side.sh, so a test
// it left out, or a failure it didn't pass on, would go unseen.
func TestSideBySideRunsEveryTestOnce(t *testing.T) {
	const failing = "Test7"
	tests := []string{"FuzzSeeds", "Example"}
	source := `package a

import (
	"fmt"
	"testing"
)

func FuzzSeeds(f *testing.F) { f.Fuzz(func(*testing.T, int) {}) }

func Example() {
	fmt.Println("a")
	// Output: a
}
`
	// More tests than the script starts processes.
	for i := range 300 {
		name, body := fmt.Sprintf("Test%d", i), ""
		if name == failing {
			body = `t.Error("why it failed")`
		}
		tests = append(tests, name)
		source += fmt.Sprintf("func %s(t *testing.T) { %s }\n", name, body)
	}
	script, err := filepath.Abs("../../tests/side-by-side.sh")
	if err != nil {
		t.Fatal(err)
	}
	module := t.TempDir()
	for name, text := range map[string]string{
		"go.mod":    "module a\n\ngo 1.24\n",
		"a.go":      "package a\n",
		"a_test.go": source,
	} {
		if err := os.WriteFile(filepath.Join(module, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	goTest := func(flags ...string) (out string, err error) {
		cmd := exec.Command("go", append([]string{"test", "-v", "-exec", script}, flags...)...)
		cmd.Dir = module
		text, err := cmd.CombinedOutput()
		return string(text), err
	}

	out, err := goTest()
	if err == nil {
		t.Errorf("go test passed, want it to fail as %s does", failing)
	}
	for _, want := range []string{"--- FAIL: " + failing + " ", "why it failed"} {
		if !strings.Contains(out, want) {
			t.Errorf("go test's output doesn't say %q", want)
		}
	}
	for _, name := range tests {
		if n := strings.Count(out, "=== RUN   "+name+"\n"); n != 1 {
			t.Errorf("%s ran %d times, want once", name, n)
		}
	}
	if t.Failed() {
		t.Logf("go test said:\n%s", out)
	}

	// Someone's own -run still chooses the tests, and a profile is still written.
	profile := filepath.Join(module, "profile")
	out, err = goTest("-run", "^Test8$", "-coverprofile", profile)
	if err != nil || strings.Count(out, "=== RUN ") != 1 || !strings.Contains(out, "--- PASS: Test8 ") {
		t.Errorf("go test -run ^Test8$: %v, want Test8 alone to run and pass\n%s", err, out)
	}
	if _, err := os.Stat(profile); err != nil {
		t.Error(err)
	}
}
