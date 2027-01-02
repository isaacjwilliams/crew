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

// However long the names and the home's path are, the folder leaves room for the socket
// that headless Chrome makes in it. It's in the home when that leaves the room.
func TestATasksTempFolderLeavesRoomForASocketsPath(t *testing.T) {
	crewHome := t.TempDir()
	task := func(project string) Task {
		return Task{Doc{Path: filepath.Join(crewHome, "projects", project, "tasks", "1234-"+strings.Repeat("t", 80)+".md")}}
	}
	before := shortTemp
	t.Cleanup(func() { shortTemp = before })
	shortTemp = "/var/tmp"
	for home, in := range map[string]string{
		"/Users/" + strings.Repeat("u", 25): "/Users/" + strings.Repeat("u", 25) + "/.cache/crew/1234-",
		"/Users/" + strings.Repeat("u", 26): "/var/tmp/crew-1234-",
		"/home/" + strings.Repeat("u", 100): "/var/tmp/crew-1234-",
	} {
		t.Setenv("HOME", home)
		dir := taskTempDir(t, task(strings.Repeat("p", 80)))
		if !strings.HasPrefix(dir, in) {
			t.Errorf("with the home %s, the folder is %s, want it at %s…", home, dir, in)
		}
		if room := maxSocketPath - len(dir); room < 45 {
			t.Errorf("%s leaves %d bytes of a socket's path, want 45", dir, room)
		}
		if other := taskTempDir(t, task("q")); other == dir {
			t.Errorf("two projects' tasks of one name share %s", dir)
		}
	}
}

// foldersAreAnotherUsers has crew run as some other user than the one whose files the test made.
func foldersAreAnotherUsers(t *testing.T) {
	t.Helper()
	before := userID
	t.Cleanup(func() { userID = before })
	userID = func() int { return before() + 1 }
}

// Anyone can make a folder in /var/tmp, and could read what crew put in one of theirs.
func TestCrewRefusesATempFolderThatAnotherUserMade(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	dir, err := makeTempDir(task)
	if err != nil {
		t.Fatal(err)
	}
	foldersAreAnotherUsers(t)
	want := "crew can't use " + dir + " as 001-task's temp folder: another user made it"
	if _, err := makeTempDir(task); err == nil || err.Error() != want {
		t.Errorf("makeTempDir = %v, want %q", err, want)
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

// What runCodex does with the folder, TestRunCodexKeepsItsFilesInItsTempFolder checks.
func TestAReviewsCodexKeepsItsFilesInTheTasksTempFolder(t *testing.T) {
	f, task := taskToReview(t, "yes")
	f.codexRuns(codexReports(codexFound))
	if _, err := f.runReviewers(t, task, watched(t, agenttest.Returns(claudeReports(claudeFound))), ""); err != nil {
		t.Fatal(err)
	}
	if got, want := f.fakes.codex.Received[0].Temp, taskTempDir(t, task); got != want {
		t.Errorf("Codex ran with TMPDIR %s, want %s", got, want)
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
