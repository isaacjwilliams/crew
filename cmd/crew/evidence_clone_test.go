package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// evidenceTest is a task whose project has an evidence repo.
type evidenceTest struct {
	testCrew
	task   Task
	remote string
	clone  gitRepo
}

func newEvidenceTest(t *testing.T) evidenceTest {
	t.Helper()
	f := newTestCrew(t, "git")
	task := f.task(t)
	evidenceIn(t)
	remote, clone := f.evidenceRepo(t)
	f.setting(t, "EVIDENCE_REPO="+remote)
	return evidenceTest{f, task, remote, clone}
}

// publish runs crew evidence on a file called name that holds text. It gives back what it
// printed, and its error.
func (e evidenceTest) publish(t *testing.T, name, text string) (string, error) {
	t.Helper()
	file := saveEvidence(t, e.task, name, text)
	terminal := watchTerminal(t)
	err := cmdEvidence(e.another(), []string{testTask, file})
	return terminal(), err
}

// crew evidence publishes nothing while the evidence repo is out of reach, and the next
// one publishes as if it had never run.
func TestEvidenceWhileTheRepoIsOutOfReach(t *testing.T) {
	for name, c := range map[string]struct {
		cloned bool
		want   string
	}{
		"with a clone":  {true, "couldn't fetch the evidence repo "},
		"with no clone": {false, "couldn't clone the evidence repo "},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEvidenceTest(t)
			if !c.cloned {
				if err := os.RemoveAll(e.clone.repo); err != nil {
					t.Fatal(err)
				}
			}
			away := filepath.Join(t.TempDir(), "away.git")
			if err := os.Rename(e.remote, away); err != nil {
				t.Fatal(err)
			}
			out, err := e.publish(t, "shot.png", "PNG")
			if err == nil || !strings.HasPrefix(err.Error(), c.want+e.remote) || strings.Contains(out, "](") {
				t.Errorf("crew evidence = %v, and prints %q; want an error that begins %q, and no link", err, out, c.want+e.remote)
			}
			if err := os.Rename(away, e.remote); err != nil {
				t.Fatal(err)
			}
			if _, err := e.publish(t, "shot.png", "PNG"); err != nil {
				t.Fatal(err)
			}
			if got := gitOut(t, e.remote, "log", "--format=%s", "main"); got != testTask+": shot.png\nfirst" {
				t.Errorf("the evidence repo's main has the commits\n%s\nwant the file's on top of the first", got)
			}
		})
	}
}
