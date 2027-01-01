package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// filesLeft is what a task's calls left: its two folders, and the processes still running,
// each with a channel that's closed once it has exited.
type filesLeft struct {
	temp, evidence string
	running        map[string]<-chan struct{}
}

// leavesFiles leaves what a task's calls can leave in its temp folder, with evidence saved
// beside it.
func leavesFiles(t *testing.T, task Task) filesLeft {
	t.Helper()
	temp, err := makeTempDir(task)
	if err != nil {
		t.Fatal(err)
	}
	addFiles(t, temp, map[string]string{"tmp.a1/notes.txt": "a", "mod/pkg@v1/a.go": "package a\n"})
	// As Go makes the folders of its module cache.
	for _, dir := range []string{"mod/pkg@v1", "mod"} {
		if err := os.Chmod(filepath.Join(temp, dir), 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { removeTree(temp) }) // t.TempDir can't delete a read-only folder
	return filesLeft{
		temp:     temp,
		evidence: filepath.Dir(saveEvidence(t, task, "shot.png", "png")),
		running: map[string]<-chan struct{}{
			"working in its temp folder":                        startIn(t, temp, "exec "+sleepPath+" 60"),
			"working elsewhere, with its temp folder as TMPDIR": startWithTemp(t, temp),
		},
	}
}

// startWithTemp is startIn for a process that works elsewhere, and has temp as its TMPDIR.
func startWithTemp(t *testing.T, temp string) <-chan struct{} {
	t.Helper()
	return startIn(t, t.TempDir(), "TMPDIR='"+temp+"' exec "+sleepPath+" 60")
}

// wantGone checks that nothing of it is left.
func (l filesLeft) wantGone(t *testing.T) {
	t.Helper()
	for _, dir := range []string{l.temp, l.evidence} {
		if exists(dir) {
			t.Errorf("%s is still there", dir)
		}
	}
	for which, exited := range l.running {
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			t.Errorf("the process %s still runs", which)
		}
	}
}

// wantKept checks that all of it is as it was.
func (l filesLeft) wantKept(t *testing.T) {
	t.Helper()
	for _, file := range []string{filepath.Join(l.temp, "tmp.a1/notes.txt"), filepath.Join(l.temp, "mod/pkg@v1/a.go"), filepath.Join(l.evidence, "shot.png")} {
		if !isFile(file) {
			t.Errorf("%s is gone", file)
		}
	}
	for which, exited := range l.running {
		select {
		case <-exited:
			t.Errorf("the process %s was stopped", which)
		default:
		}
	}
}

// Once a task is merged or abandoned, or its spike dismissed, the next tick deletes what
// its calls left and ends what they left running. What a symlink there leads to stays, and
// so does another task's.
func TestTickClearsTheTemporaryFilesOfATaskThatEnded(t *testing.T) {
	for name, ends := range map[string]func(t *testing.T, f testCrew, task Task){
		"merged":    func(t *testing.T, _ testCrew, task Task) { end(t, task, Merged) },
		"abandoned": func(t *testing.T, _ testCrew, task Task) { end(t, task, Abandoned) },
		"a dismissed spike": func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "kind", "spike")
			reportDismissed(t, f, task)
			f.unlock()
		},
	} {
		t.Run(name, func(t *testing.T) {
			evidenceIn(t)
			f, task := atStep(worker.Observing{})(t)
			recordSteps(t) // no driver it starts does anything
			left := leavesFiles(t, task)
			others := leavesFiles(t, f.otherTask(t, "claude/other"))
			outside := t.TempDir()
			addFiles(t, outside, map[string]string{"kept.txt": "a"})
			if err := os.Symlink(outside, filepath.Join(left.temp, "link")); err != nil {
				t.Fatal(err)
			}

			ends(t, f, task)
			if failed := f.tick(t); failed != "" {
				t.Errorf("the tick's steps failed:\n%s", failed)
			}

			left.wantGone(t)
			others.wantKept(t)
			if !isFile(filepath.Join(outside, "kept.txt")) {
				t.Error("the file that a symlink in the folder led to is gone")
			}
		})
	}
}

// Uncommitted changes keep a finished task's worktree, but not its temporary files.
func TestTickClearsTheTemporaryFilesOfATaskWhoseWorktreeStays(t *testing.T) {
	for _, status := range []Status{Merged, Abandoned} {
		t.Run(string(status), func(t *testing.T) {
			evidenceIn(t)
			f, task := atStep(worker.Observing{})(t)
			recordSteps(t)
			left := leavesFiles(t, task)
			addFiles(t, task.Worktree(), map[string]string{"unsaved.go": "package a\n"})
			end(t, task, status)
			tip := gitRepo{t, f.repo}.git("rev-parse", testBranch)

			f.tick(t)

			left.wantGone(t)
			if !isFile(filepath.Join(f.worktree(), "unsaved.go")) || task.Worktree() != f.worktree() {
				t.Errorf("the worktree, on record at %q, lost its uncommitted change", task.Worktree())
			}
			if now := (gitRepo{t, f.repo}).git("rev-parse", testBranch); now != tip {
				t.Errorf("the branch is at %s, want it left at %s", now, tip)
			}
		})
	}
}

// Nothing goes while the task has anything left to do, whatever it waits for.
func TestATasksTemporaryFilesStayUntilItHasEnded(t *testing.T) {
	for name, made := range map[string]makesTask{
		"its worker asked a question": withAQuestion,
		"its driver died":             withALeftCall,
		"it's with the user":          withUser,
		"it has a round to work on":   withARound,
		"its project is paused": func(t *testing.T) (testCrew, Task) {
			f, task := atStep(worker.Observing{})(t)
			pause(t, f, "p")
			return f, task
		},
		"its spike's report waits on its reader": func(t *testing.T) (testCrew, Task) {
			f, task := atStep(worker.Observing{})(t)
			f.set(t, task, "kind", "spike")
			reportWaits(t, f, task)
			return f, task
		},
	} {
		t.Run(name, func(t *testing.T) {
			evidenceIn(t)
			f, task := made(t)
			recordSteps(t)
			left := leavesFiles(t, task)

			f.tick(t)
			err := cmdClearFiles(f.Crew, []string{task.ID()})

			left.wantKept(t)
			if want := "001-task is '" + string(task.Status()) + "': its temporary files and evidence stay until it's merged, done or abandoned"; err == nil || err.Error() != want {
				t.Errorf("crew clear-files = %v, want %q", err, want)
			}
		})
	}
}

// What can't be deleted holds up none of the rest. The tick says what's left and why, and
// a later one deletes it once it can.
func TestTickTellsWhatTemporaryFilesItCantDeleteAndTriesAgain(t *testing.T) {
	evidenceIn(t)
	f, task := atStep(worker.Observing{})(t)
	recordSteps(t)
	left := leavesFiles(t, task)
	end(t, task, Abandoned)
	// Nothing can be taken out of a read-only folder.
	holder := filepath.Dir(left.evidence)
	if err := os.Chmod(holder, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(holder, 0o755) })

	said := watchTerminal(t)
	f.tick(t)
	out := said()

	want := "001-task: its temporary files and evidence stay: crew can't delete " + left.evidence + " (unlinkat " + left.evidence + ": permission denied)\n"
	if !strings.Contains(out, want) {
		t.Errorf("the tick said\n%s\nwant it to say\n%s", out, want)
	}
	if exists(left.temp) || exists(filepath.Join(left.evidence, "shot.png")) {
		t.Error("the tick left what it could delete")
	}

	if err := os.Chmod(holder, 0o755); err != nil {
		t.Fatal(err)
	}
	f.tick(t)
	left.wantGone(t)
}

func TestClearFilesSaysWhyEachFolderStays(t *testing.T) {
	evidenceIn(t)
	f, task := atStep(worker.Observing{})(t)
	left := leavesFiles(t, task)
	end(t, task, Abandoned)
	var each []string
	for _, dir := range []string{left.temp, left.evidence} {
		// Nothing can be taken out of a read-only folder.
		holder := filepath.Dir(dir)
		if err := os.Chmod(holder, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(holder, 0o755) })
		each = append(each, dir+" (unlinkat "+dir+": permission denied)")
	}

	why, err := f.clearFiles(task)
	if want := "crew can't delete " + each[0] + " and " + each[1]; err != nil || why != want {
		t.Errorf("clearFiles says %q, %v, want %q", why, err, want)
	}
}

// A driver may still put files there, such as its review's.
func TestClearFilesWaitsForTheTasksDriver(t *testing.T) {
	evidenceIn(t)
	f, task := atStep(worker.Observing{})(t)
	left := leavesFiles(t, task)
	end(t, task, Abandoned)
	driving, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	defer driving.Close()

	said := watchTerminal(t)
	err = cmdClearFiles(f.Crew, []string{task.ID()})
	out := said()
	var held *exitError
	if !errors.As(err, &held) || held.code != exitNotYet {
		t.Errorf("crew clear-files = %v, want it to exit %d", err, exitNotYet)
	}
	if want := "crew: 001-task: its temporary files and evidence stay: its driver is still running\n"; out != want {
		t.Errorf("crew clear-files said %q, want %q", out, want)
	}
	left.wantKept(t)
}

// A task's driver ends soon after the task does, so the leads aren't told of the wait.
func TestTickSaysNothingOfTemporaryFilesThatWaitForTheDriver(t *testing.T) {
	evidenceIn(t)
	f, task := atStep(worker.Observing{})(t)
	recordSteps(t)
	left := leavesFiles(t, task)
	end(t, task, Abandoned)
	driving, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}

	said := watchTerminal(t)
	f.tick(t)
	if out := said(); strings.Contains(out, "temporary files") {
		t.Errorf("the tick said\n%s\nwant nothing of the temporary files", out)
	}
	left.wantKept(t)

	driving.Close()
	f.tick(t)
	left.wantGone(t)
}

func TestLeftInNamesTheFirstThreeThingsLeft(t *testing.T) {
	dir := t.TempDir()
	addFiles(t, dir, map[string]string{"a/deep/1.txt": "", "b.txt": ""})
	if err := os.Mkdir(filepath.Join(dir, "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	three := dir + "/a/deep/1.txt, " + dir + "/b.txt and " + dir + "/c"
	if got := leftIn(dir); got != three {
		t.Errorf("leftIn says %q, want %q", got, three)
	}
	addFiles(t, dir, map[string]string{"d.txt": "", "e.txt": ""})
	want := dir + "/a/deep/1.txt, " + dir + "/b.txt, " + dir + "/c and 2 more"
	if got := leftIn(dir); got != want {
		t.Errorf("leftIn says %q, want %q", got, want)
	}
}
