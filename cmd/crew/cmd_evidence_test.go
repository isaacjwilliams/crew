package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Under its lock, crew evidence pushes right after it fetches, so only a
// publisher crew doesn't know of moves origin in between: this test is that one.
func TestPushEvidenceRebasesOntoOriginWhenItMoved(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@t")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@t")
	dir := t.TempDir()
	origin, other, clone := filepath.Join(dir, "evidence.git"), filepath.Join(dir, "other"), filepath.Join(dir, "_evidence")
	runIn(t, dir, "git", "init", "-q", "--bare", "-b", "main", origin)
	runIn(t, dir, "git", "clone", "-q", origin, other)
	commitFile(t, other, "README.md")
	runIn(t, other, "git", "push", "-q", "origin", "main")
	runIn(t, dir, "git", "clone", "-q", origin, clone)

	commitFile(t, other, "002-b/b.png")
	runIn(t, other, "git", "push", "-q", "origin", "main")
	commitFile(t, clone, "001-a/a.png")

	if err := pushEvidence(clone, "main"); err != nil {
		t.Fatalf("pushEvidence: %v", err)
	}
	if head, main := gitOut(t, clone, "rev-parse", "HEAD"), gitOut(t, origin, "rev-parse", "main"); head != main {
		t.Errorf("origin's main is %s, want the clone's HEAD %s", main, head)
	}
	if got := gitOut(t, origin, "log", "--format=%s", "main"); got != "001-a/a.png\n002-b/b.png\nREADME.md" {
		t.Errorf("origin's main has commits\n%s\nwant the clone's on top of the other publisher's", got)
	}
}

// commitFile adds a file at path in repo, in a commit named for it.
func commitFile(t *testing.T, repo, path string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(repo, path)), 0o755)
	if err := os.WriteFile(filepath.Join(repo, path), []byte(path), 0o644); err != nil {
		t.Fatal(err)
	}
	runIn(t, repo, "git", "add", "--", path)
	runIn(t, repo, "git", "commit", "-qm", path)
}

// evidenceIn moves the temp folder crew evidence takes files from to a
// folder of the test's own.
func evidenceIn(t *testing.T) {
	t.Helper()
	temp := evidenceTemp
	t.Cleanup(func() { evidenceTemp = temp })
	evidenceTemp = t.TempDir()
}

// saveEvidence writes a file in the task's evidence folder, as a worker saves
// one, and returns its path.
func saveEvidence(t *testing.T, task Task, name, content string) string {
	t.Helper()
	path := filepath.Join(evidenceDir(evidenceTemp, task), name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// fromEvidenceDir takes a file only when it leads into the task's own evidence
// folder, symlinks resolved: not the folder of another project's task with the
// same ID, and not through a task folder that is itself a symlink.
func TestFromEvidenceDirTakesOnlyTheTasksOwnFolder(t *testing.T) {
	c := twoProjects(t)
	own := reportTask(t, c, "p", "001-fix-login", false, "project: p")
	sameID := reportTask(t, c, "q", "001-fix-login", false, "project: q")
	moved := reportTask(t, c, "q", "002-moved", false, "project: q")
	evidenceIn(t)
	shot := saveEvidence(t, own, "shot.png", "PNG")
	theirs := saveEvidence(t, sameID, "shot.png", "PNG")
	outside := filepath.Join(t.TempDir(), "project.env")
	if err := os.WriteFile(outside, []byte("REPO=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(evidenceDir(evidenceTemp, own), "link.png")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evidenceDir(evidenceTemp, own), evidenceDir(evidenceTemp, moved)); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name string
		file string
		task Task
		want bool
	}{
		{"a file in the task's folder", shot, own, true},
		{"a file of another project's task with the same ID", theirs, own, false},
		{"a symlink in the task's folder to a file outside it", link, own, false},
		{"a file through a task folder that is a symlink", filepath.Join(evidenceDir(evidenceTemp, moved), "shot.png"), moved, false},
	} {
		if got := fromEvidenceDir(c.file, c.task); got != c.want {
			t.Errorf("%s: fromEvidenceDir(%s, %s/%s) = %v; want %v", c.name, c.file, c.task.Project(), c.task.ID(), got, c.want)
		}
	}
}

// crew evidence publishes the files a worker saved in its task's evidence
// folder, and prints a link to each.
func TestEvidencePublishesFromTheTasksEvidenceFolder(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	evidenceIn(t)
	notes := saveEvidence(t, task, "notes.txt", "what I ran\n")
	remote := filepath.Join(t.TempDir(), "evidence.git")
	runIn(t, filepath.Dir(remote), "git", "init", "-q", "--bare", "-b", "main", remote)
	seed := filepath.Join(t.TempDir(), "seed")
	runIn(t, filepath.Dir(seed), "git", "clone", "-q", remote, seed)
	commitFile(t, seed, "README.md")
	runIn(t, seed, "git", "push", "-q", "origin", "main")
	f.setting(t, "EVIDENCE_REPO="+remote)

	terminal := watchTerminal(t)
	err := cmdEvidence(f.Crew, []string{testTask, notes})
	out := terminal()
	if err != nil {
		t.Fatalf("crew evidence: %v\n%s", err, out)
	}
	sha := gitOut(t, remote, "rev-parse", "main")
	if got := gitOut(t, remote, "show", "main:"+testTask+"/notes.txt"); got != "what I ran" {
		t.Errorf("origin's %s/notes.txt holds %q; want the file published", testTask, got)
	}
	if !strings.Contains(out, "[notes.txt](") || !strings.Contains(out, "/blob/"+sha+"/"+testTask+"/notes.txt)") {
		t.Errorf("crew evidence printed %q; want a link to notes.txt at %s", out, sha)
	}
}

// crew evidence refuses a file that leads outside the task's evidence folder,
// and a task that isn't in flight, before it publishes anything.
func TestEvidenceRefusesFilesFromElsewhereAndTasksNotInFlight(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	evidenceIn(t)
	shot := saveEvidence(t, task, "shot.png", "PNG")
	f.setting(t, "EVIDENCE_REPO="+filepath.Join(t.TempDir(), "none.git"))

	settings := f.path("projects", "p", "project.env")
	want := settings + " leads outside " + evidenceDir(evidenceTemp, task) + "/: crew evidence publishes only the files saved there"
	if err := cmdEvidence(f.Crew, []string{testTask, shot, settings}); err == nil || err.Error() != want {
		t.Errorf("a file in the crew home: crew evidence = %v; want %q", err, want)
	}
	f.task(t, "worktree: ")
	want = testTask + " has no worktree, so it isn't in flight and has no evidence to publish"
	if err := cmdEvidence(f.Crew, []string{testTask, shot}); err == nil || err.Error() != want {
		t.Errorf("a task without a worktree: crew evidence = %v; want %q", err, want)
	}
	if _, err := os.Stat(filepath.Join(f.work, "p", "_evidence")); err == nil {
		t.Error("crew evidence made a clone of the evidence repo, though it refused every publish")
	}
}
