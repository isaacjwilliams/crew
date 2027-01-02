package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// lint and CI's Mac run the Go tests through tests/side-by-side.sh. A test it
// left out, or a failure it didn't pass on, would go unseen.

func TestSideBySideRunsEveryTestOnce(t *testing.T) {
	names := []string{"FuzzSeeds", "Example"}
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
	// More tests than the script makes batches, on a machine with up to 32 cores.
	for i := range 600 {
		name := fmt.Sprintf("Test%d", i)
		names = append(names, name)
		source += "func " + name + "(*testing.T) {}\n"
	}

	out, err := goTestSideBySide(t, source)

	if err != nil {
		t.Errorf("go test: %v", err)
	}
	for _, name := range names {
		if n := strings.Count(out, "=== RUN   "+name+"\n"); n != 1 {
			t.Errorf("%s ran %d times, want once", name, n)
		}
	}
	if t.Failed() {
		t.Logf("go test said:\n%s", out)
	}
}

// CI's two Macs each run one half, so a test that neither had would never run on
// a Mac.
func TestSideBySideRunsEachTestInOneHalf(t *testing.T) {
	source := "package a\n\nimport \"testing\"\n"
	for i := range 5 {
		source += fmt.Sprintf("\nfunc Test%d(*testing.T) {}\n", i)
	}
	var halves [2]string
	for i := range halves {
		t.Setenv("PART", fmt.Sprintf("%d/2", i+1))
		out, err := goTestSideBySide(t, source)
		if err != nil {
			t.Errorf("go test of half %d: %v\n%s", i+1, err, out)
		}
		halves[i] = out
	}

	for i := range 5 {
		ran := fmt.Sprintf("=== RUN   Test%d\n", i)
		if first, second := strings.Count(halves[0], ran), strings.Count(halves[1], ran); first+second != 1 {
			t.Errorf("Test%d ran %d times in the first half and %d in the second, want once in one of them", i, first, second)
		}
	}
	if !strings.Contains(halves[0], "=== RUN") || !strings.Contains(halves[1], "=== RUN") {
		t.Errorf("one half ran every test:\n%s\n%s", halves[0], halves[1])
	}
}

func TestSideBySidePassesAHalfWithNoTests(t *testing.T) {
	t.Setenv("PART", "2/2")

	out, err := goTestSideBySide(t, "package a\n\nimport \"testing\"\n\nfunc TestAlone(*testing.T) {}\n")

	if err != nil || strings.Contains(out, "=== RUN") {
		t.Errorf("go test of the half with no tests: %v, want it to pass and run none\n%s", err, out)
	}
}

func TestSideBySideFailsWhenOneTestDoes(t *testing.T) {
	out, err := goTestSideBySide(t, `package a

import "testing"

func TestFails(t *testing.T) { t.Error("why it failed") }
func TestPasses(*testing.T)  {}
`)

	if err == nil || !strings.Contains(out, "--- FAIL: TestFails ") || !strings.Contains(out, "why it failed") {
		t.Errorf("go test: %v, want it to fail and say why TestFails did\n%s", err, out)
	}
}

// testsOfOneAndTwo each cover a function of their own.
const testsOfOneAndTwo = `package a

import "testing"

func TestOne(*testing.T) { one() }
func TestTwo(*testing.T) { two() }
`

func TestSideBySideRunsOnlyTheTestsRunNames(t *testing.T) {
	out, err := goTestSideBySide(t, testsOfOneAndTwo, "-run", "^TestTwo$")

	if err != nil || strings.Contains(out, "=== RUN   TestOne\n") || !strings.Contains(out, "--- PASS: TestTwo ") {
		t.Errorf("go test -run ^TestTwo$: %v, want TestTwo alone to run\n%s", err, out)
	}
}

// Processes that wrote one profile together would lose coverage only now and
// then, so this counts them: each prints the coverage it found.
func TestSideBySideProfilesInOneProcess(t *testing.T) {
	out, err := goTestSideBySide(t, testsOfOneAndTwo, "-coverprofile", filepath.Join(t.TempDir(), "profile"))

	if err != nil || strings.Count(out, "\ncoverage: ") != 1 || !strings.Contains(out, "\ncoverage: 100.0% ") {
		t.Errorf("go test -coverprofile: %v, want one process to cover both functions\n%s", err, out)
	}
}

// A test that hangs in a process that started late still has to end, and be named,
// before go test gives up on the package.
func TestSideBySideGivesALateProcessWhatsLeftOfTheLimit(t *testing.T) {
	allOnPath(t)
	source := `package a

import (
	"os"
	"testing"
	"time"
)

// inTime takes a second, and fails t if its process may run past the limit of a
// minute, counted from when the first test began.
func inTime(t *testing.T) {
	os.Mkdir("began", 0o755)
	began, err := os.Stat("began")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if deadline, _ := t.Deadline(); deadline.Sub(began.ModTime()) > 61*time.Second {
		t.Errorf("the process may run for %v", deadline.Sub(began.ModTime()))
	}
}
`
	// The CPUs side-by-side.sh counts, which may be more than this process may use.
	out, err := exec.Command("getconf", "_NPROCESSORS_ONLN").Output()
	if err != nil {
		t.Fatal(err)
	}
	cpus, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	// Three for each process that runs at once, so that some start after two seconds.
	for i := range 6 * cpus {
		source += fmt.Sprintf("func Test%d(t *testing.T) { inTime(t) }\n", i)
	}

	if out, err := goTestSideBySide(t, source, "-timeout", "1m"); err != nil {
		t.Errorf("go test: %v\n%s", err, out)
	}
}

// The script can't share out part of a second, and a limit it ignored would leave a
// hung test unnamed.
func TestSideBySideRefusesALimitWithPartOfASecond(t *testing.T) {
	source := "package a\n\nimport \"testing\"\n\nfunc TestPasses(*testing.T) {}\n"
	for _, limit := range []string{"1m0.5s", "500ms"} {
		out, err := goTestSideBySide(t, source, "-timeout", limit)
		if want := "give -timeout in whole seconds, not " + limit; err == nil || !strings.Contains(out, want) {
			t.Errorf("with -timeout %s, go test ended with %v, want a failure that says %q:\n%s", limit, err, want, out)
		}
	}
}

// callersCache is where whoever ran go test keeps their caches, before TestMain
// set the tests' own HOME.
var callersCache, _ = os.UserCacheDir()

// goTestSideBySide runs go test -v with flags, through side-by-side.sh, on a
// package whose tests are testSource, and returns what it printed.
func goTestSideBySide(t *testing.T, testSource string, flags ...string) (out string, err error) {
	t.Helper()
	allOnPath(t)
	// The tests' own HOME can't be written in, so go can't keep its cache there. Given
	// the caller's HOME instead, it would write its telemetry there too.
	if os.Getenv("GOCACHE") == "" {
		t.Setenv("GOCACHE", filepath.Join(callersCache, "go-build"))
	}
	script, err := filepath.Abs("../../tests/side-by-side.sh")
	if err != nil {
		t.Fatal(err)
	}
	module := t.TempDir()
	for name, text := range map[string]string{
		"go.mod":    "module a\n\ngo 1.24\n",
		"a.go":      "package a\n\nfunc one() int { return 1 }\nfunc two() int { return 2 }\n",
		"a_test.go": testSource,
	} {
		if err := os.WriteFile(filepath.Join(module, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", append([]string{"test", "-v", "-exec", script}, flags...)...)
	cmd.Dir = module
	text, err := cmd.CombinedOutput()
	return string(text), err
}
