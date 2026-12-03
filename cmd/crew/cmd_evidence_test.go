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
// folder of the test's own, and returns the task's evidence folder in it.
func evidenceIn(t *testing.T) string {
	t.Helper()
	temp := evidenceTemp
	t.Cleanup(func() { evidenceTemp = temp })
	evidenceTemp = t.TempDir()
	dir := evidenceDir(evidenceTemp, testTask)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// crew evidence publishes the files a worker saved in its task's evidence
// folder, and prints a link to each.
func TestEvidencePublishesFromTheTasksEvidenceFolder(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	dir := evidenceIn(t)
	remote := filepath.Join(t.TempDir(), "evidence.git")
	runIn(t, filepath.Dir(remote), "git", "init", "-q", "--bare", "-b", "main", remote)
	seed := filepath.Join(t.TempDir(), "seed")
	runIn(t, filepath.Dir(seed), "git", "clone", "-q", remote, seed)
	commitFile(t, seed, "README.md")
	runIn(t, seed, "git", "push", "-q", "origin", "main")
	f.setting(t, "EVIDENCE_REPO="+remote)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("what I ran\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	terminal := watchTerminal(t)
	err := cmdEvidence(f.Crew, []string{testTask, filepath.Join(dir, "notes.txt")})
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
// symlinks followed, and a task that isn't in flight, before it publishes.
func TestEvidenceRefusesFilesFromElsewhereAndTasksNotInFlight(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	dir := evidenceIn(t)
	f.setting(t, "EVIDENCE_REPO="+filepath.Join(t.TempDir(), "none.git"))
	inWorktree := filepath.Join(f.worktree(), "shot.png")
	if err := os.WriteFile(inWorktree, []byte("PNG"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.png")
	if err := os.Symlink(inWorktree, link); err != nil {
		t.Fatal(err)
	}
	// A task folder that is itself a symlink leads outside too.
	folder := evidenceDir(evidenceTemp, "002-other")
	if err := os.Symlink(f.worktree(), folder); err != nil {
		t.Fatal(err)
	}
	reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: working", "worktree: "+f.worktree())

	outside := func(file string) string {
		return file + " leads outside " + dir + "/: crew evidence publishes only the files saved there"
	}
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"a file in the worktree", []string{testTask, inWorktree}, outside(inWorktree)},
		{"a file in the crew home", []string{testTask, f.path("projects", "p", "project.env")}, outside(f.path("projects", "p", "project.env"))},
		{"a symlink in the evidence folder", []string{testTask, link}, outside(link)},
		{"a task folder that is a symlink", []string{"002-other", filepath.Join(folder, "shot.png")},
			filepath.Join(folder, "shot.png") + " leads outside " + folder + "/: crew evidence publishes only the files saved there"},
	} {
		if err := cmdEvidence(f.Crew, c.args); err == nil || err.Error() != c.want {
			t.Errorf("%s: crew evidence = %v; want %q", c.name, err, c.want)
		}
	}
	f.task(t, "worktree: ")
	want := testTask + " has no worktree, so it isn't in flight and has no evidence to publish"
	if err := cmdEvidence(f.Crew, []string{testTask, link}); err == nil || err.Error() != want {
		t.Errorf("a task without a worktree: crew evidence = %v; want %q", err, want)
	}
	if _, err := os.Stat(filepath.Join(f.work, "p", "_evidence")); err == nil {
		t.Error("crew evidence made a clone of the evidence repo, though it refused every publish")
	}
}
