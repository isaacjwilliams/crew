package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
)

// taskTempDir is the task's temp folder, which may not be there yet.
func taskTempDir(t *testing.T, task Task) string {
	t.Helper()
	dir, err := tempDir(task)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// Headless Chrome makes its socket at org.chromium.Chromium.XXXXXX/SingletonSocket in the
// folder, which takes 45 bytes.
func TestATasksTempFolderLeavesRoomForASocketsPath(t *testing.T) {
	t.Setenv("HOME", "/Users/"+strings.Repeat("u", 12))
	home := t.TempDir()
	task := func(project string) Task {
		return Task{Doc{Path: filepath.Join(home, "projects", project, "tasks", "1234-"+strings.Repeat("t", 80)+".md")}}
	}
	dir := taskTempDir(t, task(strings.Repeat("p", 80)))
	if room := maxSocketPath - len(dir); room < 45 {
		t.Errorf("%s leaves %d bytes of a socket's path, want 45", dir, room)
	}
	if other := taskTempDir(t, task("q")); other == dir {
		t.Errorf("two projects' tasks of one name share %s", dir)
	}
}

// A command may be given another path to the same crew home than the driver was.
func TestATasksTempFolderIsTheSameWhateverPathLeadsToTheHome(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	link := filepath.Join(t.TempDir(), "crew")
	if err := os.Symlink(f.Home, link); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(f.Home, task.Path)
	if err != nil {
		t.Fatal(err)
	}
	linked := Task{Doc{Path: filepath.Join(link, rel)}}
	if got, want := taskTempDir(t, linked), taskTempDir(t, task); got != want {
		t.Errorf("the folder is %s through a symlink to the home, want %s", got, want)
	}
}

// Codex's temporary files, and the home crew makes it, are in the task's temp folder, so a
// driver that's killed leaves none of them elsewhere.
func TestAReviewsCodexKeepsItsFilesInTheTasksTempFolder(t *testing.T) {
	f, task := taskToReview(t, "yes")
	f.codexRuns(codexReports(codexFound))
	if _, err := f.runReviewers(t, task, watched(t, agenttest.Returns(claudeReports(claudeFound))), ""); err != nil {
		t.Fatal(err)
	}
	temp := taskTempDir(t, task)
	ran := f.fakes.codex.Received[0]
	if ran.Temp != temp || filepath.Dir(ran.Home) != temp {
		t.Errorf("Codex ran with TMPDIR %s and its home at %s, want both in %s", ran.Temp, ran.Home, temp)
	}
}

func TestTheJudgeOfATasksEvidenceKeepsItsFilesInTheTasksTempFolder(t *testing.T) {
	f, task, _, now := changedSinceEvidence(t, evidenceOn)
	f.judging(map[string]string{"It pages.": turnEnds("I can't tell."), "It sorts.": skipped, "User check: it looks right.": skipped})
	f.driveTurns(t, task, takingTurns(t, gathers(checked(now)[:1])))
	want := "TMPDIR=" + taskTempDir(t, task)
	if len(f.fakes.claude.PrintEnvs) == 0 {
		t.Fatal("no judge ran")
	}
	for _, env := range f.fakes.claude.PrintEnvs {
		if !slices.Contains(env, want) {
			t.Errorf("a judge ran without %s", want)
		}
	}
}
