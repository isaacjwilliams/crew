package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// filesLeft is what a task's calls left: its two folders, and the processes still running
// (leavesRunning), each with a channel that's closed once it has exited.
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
	return filesLeft{temp: temp, evidence: filepath.Dir(saveEvidence(t, task, "shot.png", "png"))}
}

// leavesRunning is leavesFiles with processes that the task's calls left running.
func leavesRunning(t *testing.T, task Task) filesLeft {
	t.Helper()
	left := leavesFiles(t, task)
	left.running = map[string]<-chan struct{}{
		"working in its temp folder":                        startIn(t, left.temp, "exec "+sleepPath+" 60"),
		"working in its evidence folder":                    startIn(t, left.evidence, "exec "+sleepPath+" 60"),
		"working elsewhere, with its temp folder as TMPDIR": startWithTemp(t, left.temp),
	}
	return left
}

// abandonForGood abandons the task and makes its driver's last move, after which crew set
// can't take that back.
func (f testCrew) abandonForGood(t *testing.T, task Task) {
	t.Helper()
	end(t, task, Abandoned)
	f.moves(t, task, "Abandon", worker.Abandoned{})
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

// Once a task is merged or abandoned, or its spike dismissed, a tick deletes what its calls
// left.
func TestTickClearsTheTemporaryFilesOfATaskThatEnded(t *testing.T) {
	for name, ends := range map[string]func(t *testing.T, f testCrew, task Task){
		"merged":    func(t *testing.T, _ testCrew, task Task) { end(t, task, Merged) },
		"abandoned": func(t *testing.T, f testCrew, task Task) { f.abandonForGood(t, task) },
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

			ends(t, f, task)
			if failed := f.tick(t); failed != "" {
				t.Errorf("the tick's steps failed:\n%s", failed)
			}

			left.wantGone(t)
		})
	}
}

// The user can take an abandonment back until the driver has made the task's last move, and
// the task then goes on with its files. So they stay until that move. The tick says nothing
// of the wait, and starts the driver that ends it.
func TestAnAbandonedTasksFilesStayUntilItsAbandonmentIsFinal(t *testing.T) {
	evidenceIn(t)
	f, task := atStep(worker.Observing{})(t)
	steps := recordSteps(t)
	left := leavesRunning(t, task)
	end(t, task, Abandoned)

	said := watchTerminal(t)
	f.tick(t)
	if out := said(); strings.Contains(out, "temporary files") {
		t.Errorf("the tick said\n%s\nwant nothing of the temporary files", out)
	}
	waitUntil(t, "the task's driver starts", func() bool { return slices.Contains(steps(), "drive "+task.Path) })
	why, err := f.clearFiles(task)
	if want := "crew set can take its abandonment back until its driver has made its last move"; why != want || err != nil {
		t.Errorf("clearFiles says %q, %v, want %q", why, err, want)
	}
	left.wantKept(t)

	if err := cmdSet(f.Crew, []string{task.ID(), "status", string(Working)}); err != nil {
		t.Fatal(err)
	}
	f.unlock()
	if _, err := f.clearFiles(task); err == nil {
		t.Error("clearFiles took a task that's working again")
	}
	left.wantKept(t)

	f.abandonForGood(t, task)
	f.tick(t)
	left.wantGone(t)
}

// crew set can take the abandonment back while crew clear-files runs, which looks at the
// records as they are then, whatever status it may have read before.
func TestClearFilesKeepsTheFilesOfATaskTakenBackAsItRuns(t *testing.T) {
	evidenceIn(t)
	f, task := atStep(worker.Observing{})(t)
	left := leavesRunning(t, task)
	end(t, task, Abandoned)
	// A snapshot keeps the status it has read, but reads the records only once asked for them.
	before := Task{f.snapshots()().doc(task.Path)}
	if st := before.Status(); st != Abandoned {
		t.Fatalf("the task is %s, want it abandoned", st)
	}
	end(t, task, Working)

	_, err := f.clearFiles(before)

	if want := "001-task is 'working': its temporary files and evidence stay until it's merged, done or abandoned"; err == nil || err.Error() != want {
		t.Errorf("clearFiles = %v, want %q", err, want)
	}
	left.wantKept(t)
}

// What the task's calls left running ends, and no other process does: not another task's,
// even when something made the task's temp folder a symlink to that one's.
func TestClearFilesEndsOnlyTheTasksOwnProcesses(t *testing.T) {
	evidenceIn(t)
	f, task := atStep(worker.Observing{})(t)
	left := leavesRunning(t, task)
	others := leavesRunning(t, f.otherTask(t, "claude/other"))
	f.abandonForGood(t, task)
	f.mustClear(t, task)
	left.wantGone(t)
	others.wantKept(t)

	if err := os.Symlink(others.temp, left.temp); err != nil {
		t.Fatal(err)
	}
	f.mustClear(t, task)
	left.wantGone(t)
	others.wantKept(t)
}

// mustClear runs clearFiles on the task, and fails the test when a folder stays.
func (f testCrew) mustClear(t *testing.T, task Task) {
	t.Helper()
	if why, err := f.clearFiles(task); why != "" || err != nil {
		t.Fatalf("clearFiles left something: %q, %v", why, err)
	}
}

// A process that works in the folder could leave it when told to stop, and run on with its
// files open. So it gets no chance to.
func TestClearFilesEndsAProcessThatWouldLeaveTheFolderWhenToldToStop(t *testing.T) {
	evidenceIn(t)
	f, task := atStep(worker.Observing{})(t)
	left := leavesFiles(t, task)
	ready := filepath.Join(t.TempDir(), "ready")
	left.running = map[string]<-chan struct{}{
		"that leaves the folder on TERM": startIn(t, left.temp, `trap 'cd /' TERM
: >"`+ready+`"
while :; do `+sleepPath+` 0.05; done`),
	}
	waitUntil(t, "the process is ready", func() bool { return isFile(ready) })
	f.abandonForGood(t, task)

	f.mustClear(t, task)

	left.wantGone(t)
}

// A process that starts once a look has listed them ends too, whatever that look found.
func TestClearFilesEndsAProcessThatItsFirstLookMissed(t *testing.T) {
	for name, runs := range map[string]func(t *testing.T, left filesLeft){
		"the look found nothing": func(*testing.T, filesLeft) {},
		"the look found another": func(t *testing.T, left filesLeft) {
			left.running["listed by the first look"] = startWithTemp(t, left.temp)
		},
	} {
		t.Run(name, func(t *testing.T) {
			evidenceIn(t)
			f, task := atStep(worker.Observing{})(t)
			left := leavesFiles(t, task)
			left.running = map[string]<-chan struct{}{}
			runs(t, left)
			f.abandonForGood(t, task)
			list := processesWithEnv
			t.Cleanup(func() { processesWithEnv = list })
			processesWithEnv = func(entry string) ([]int, error) {
				processesWithEnv = list
				found, err := list(entry)
				left.running["started once the first look had listed them"] = startWithTemp(t, left.temp)
				waitUntil(t, "a look finds the process it missed", func() bool {
					now, _ := list(entry)
					return len(now) > len(found)
				})
				return found, err
			}

			f.mustClear(t, task)

			left.wantGone(t)
		})
	}
}

// While a process that uses the folders may still run, they stay, so a later tick tries
// again.
func TestClearFilesKeepsTheFoldersWhileAProcessMayStillUseThem(t *testing.T) {
	// Never waited for until the test ends, so no other process takes its pid meanwhile.
	gone := exec.Command(sleepPath, "0")
	if err := gone.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gone.Wait() })
	pid := gone.Process.Pid
	noListing := func(string) ([]int, error) { return nil, errors.New("no listing") }
	listsGone := func(string) ([]int, error) { return []int{pid}, nil }
	for name, c := range map[string]struct {
		firstLook, laterLooks func(string) ([]int, error)
		want                  string
	}{
		"no look can list them":      {noListing, noListing, "crew can't list the processes that use them: no listing"},
		"no look after the KILL can": {listsGone, noListing, "crew can't list the processes that use them: no listing"},
		"one outlasts the KILL":      {listsGone, listsGone, fmt.Sprintf("crew can't kill 1 process(es) that use them: [%d]", pid)},
	} {
		t.Run(name, func(t *testing.T) {
			evidenceIn(t)
			f, task := atStep(worker.Observing{})(t)
			left := leavesFiles(t, task)
			f.abandonForGood(t, task)
			real := processesWithEnv
			t.Cleanup(func() { processesWithEnv = real })
			processesWithEnv = func(entry string) ([]int, error) {
				processesWithEnv = c.laterLooks
				return c.firstLook(entry)
			}

			if why, err := f.clearFiles(task); why != c.want || err != nil {
				t.Errorf("clearFiles says %q, %v, want %q", why, err, c.want)
			}
			left.wantKept(t)

			processesWithEnv = real
			f.mustClear(t, task)
			left.wantGone(t)
		})
	}
}

// A folder that another user made isn't the task's, even where the task's own would be:
// what's in it stays, and what works there goes on.
func TestClearFilesLeavesAnotherUsersFoldersAlone(t *testing.T) {
	evidenceIn(t)
	f, task := atStep(worker.Observing{})(t)
	left := leavesFiles(t, task)
	left.running = map[string]<-chan struct{}{
		"working in the temp folder":     startIn(t, left.temp, "exec "+sleepPath+" 60"),
		"working in the evidence folder": startIn(t, left.evidence, "exec "+sleepPath+" 60"),
	}
	f.abandonForGood(t, task)
	foldersAreAnotherUsers(t)

	f.mustClear(t, task)

	left.wantKept(t)
}

// What a symlink leads to isn't the task's, wherever the symlink is.
func TestClearFilesDeletesNothingASymlinkLeadsTo(t *testing.T) {
	for name, link := range map[string]func(task Task, temp string) string{
		"in its temp folder":                 func(_ Task, temp string) string { return filepath.Join(temp, "link") },
		"in place of its evidence":           func(task Task, _ string) string { return evidenceDir(evidenceTemp, task) },
		"in place of its project's evidence": func(task Task, _ string) string { return filepath.Dir(evidenceDir(evidenceTemp, task)) },
	} {
		t.Run(name, func(t *testing.T) {
			evidenceIn(t)
			f, task := atStep(worker.Observing{})(t)
			temp, err := makeTempDir(task)
			if err != nil {
				t.Fatal(err)
			}
			outside := t.TempDir()
			addFiles(t, outside, map[string]string{"kept.txt": "a", task.ID() + "/kept.txt": "a"})
			at := link(task, temp)
			if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, at); err != nil {
				t.Fatal(err)
			}
			f.abandonForGood(t, task)

			f.mustClear(t, task)

			for _, file := range []string{"kept.txt", task.ID() + "/kept.txt"} {
				if !isFile(filepath.Join(outside, file)) {
					t.Errorf("%s, outside the task's folders, is gone", file)
				}
			}
		})
	}
}

// Uncommitted changes keep a finished task's worktree, but not its temporary files.
func TestTickClearsTheTemporaryFilesOfATaskWhoseWorktreeStays(t *testing.T) {
	for status, ends := range map[Status]func(testCrew, *testing.T, Task){
		Merged:    func(_ testCrew, t *testing.T, task Task) { end(t, task, Merged) },
		Abandoned: testCrew.abandonForGood,
	} {
		t.Run(string(status), func(t *testing.T) {
			evidenceIn(t)
			f, task := atStep(worker.Observing{})(t)
			recordSteps(t)
			left := leavesFiles(t, task)
			addFiles(t, task.Worktree(), map[string]string{"unsaved.go": "package a\n"})
			ends(f, t, task)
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
			left := leavesRunning(t, task)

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
	f.abandonForGood(t, task)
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
	f.abandonForGood(t, task)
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
	f.abandonForGood(t, task)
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
	f.abandonForGood(t, task)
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
