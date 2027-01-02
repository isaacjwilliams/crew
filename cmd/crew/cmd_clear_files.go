package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

func init() {
	addCommand("clear-files", cmdClearFiles)
	addHelp(helpEntry{
		section: helpTasks,
		order:   435,
		usage:   `crew clear-files TASK`,
		text: `Delete the temporary files and saved evidence of a
task that's merged, done or abandoned (crew tick
does this)`,
	})
}

// crew clear-files TASK: ends what a finished task's calls left running with its temp
// folder, and deletes that folder and the evidence they saved. Its worktree, and any
// changes in it, stay as they are. What it can't delete yet it warns of last, and the exit
// code is exitNotYet. crew tick runs it for each finished task that has either folder, and
// reads that warning, the last line of stderr, to tell the leads why.
func cmdClearFiles(c *Crew, args []string) error {
	if err := c.requireHost(); err != nil {
		return err
	}
	if len(args) != 1 {
		return usage("crew clear-files TASK")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	why, err := c.clearFiles(t)
	if err != nil {
		return err
	}
	if why != "" {
		warn("%s: its temporary files and evidence stay: %s", t.ID(), why)
		return exitQuietly(exitNotYet)
	}
	return nil
}

// clearFiles is the work of crew clear-files. It says why when a folder stays.
func (c *Crew) clearFiles(t Task) (why string, err error) {
	// Held throughout, so no driver puts files there meanwhile, or makes the task's last move.
	driving, err := c.driverLock(t)
	if errors.Is(err, errLocked) {
		return "its driver is still running", nil
	}
	if err != nil {
		return "", err
	}
	defer driving.Close()
	if why, err := mayNeedFiles(t); why != "" || err != nil {
		return why, err
	}
	dirs, err := foldersLeft(t)
	if err != nil {
		return "", err
	}
	// First, so that nothing writes there again once it's gone. While a process may still
	// run, the folders stay: they're what has a later tick try again.
	if why := stopProcessesUsing(t, dirs); why != "" {
		return why, nil
	}
	var stay []string
	for _, dir := range dirs {
		if err := removeTree(dir); err != nil {
			stay = append(stay, fmt.Sprintf("%s (%v)", leftIn(dir), err))
		}
	}
	if len(stay) == 0 {
		return "", nil
	}
	return "crew can't delete " + andList(stay), nil
}

// mayNeedFiles says why t, a finished task, may still need what its calls left, and refuses
// one that isn't finished. crew set can take an abandonment back until the task's driver has
// made its last move. All of it comes from one read of the records, as crew set may write
// there at any time: once they say that the task has ended for good, nothing changes that.
func mayNeedFiles(t Task) (why string, err error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	status := Status(t.Get("status"))
	var takes []Status // what crew set can give a driven task
	if s := statusFromRecords(records); s.driven {
		status = s.status
		takes, _ = takenByHand(t, records)
	}
	if !status.Finished() {
		return "", fail("%s is '%s': its temporary files and evidence stay until it's merged, done or abandoned", t.ID(), status)
	}
	if slices.ContainsFunc(takes, func(s Status) bool { return !s.Finished() }) {
		return "crew set can take its abandonment back until its driver has made its last move", nil
	}
	return "", nil
}

// foldersLeft are the folders with what t's calls left that are still there: its temp
// folder, and the one its evidence was saved in. Anyone can make a folder in /var/tmp or /tmp,
// so one of either name that another user made isn't the task's, and crew leaves it alone.
func foldersLeft(t Task) ([]string, error) {
	temp, err := tempDir(t)
	if err != nil {
		return nil, err
	}
	var left []string
	if isDir(temp) && ownFile(temp) {
		left = append(left, temp)
	}
	// Reached through a symlink, it's some other folder, which crew mustn't delete.
	if evidence := evidenceDir(evidenceTemp, t); isDir(evidence) && ownFile(evidence) && fromEvidenceDir(evidence, t) {
		left = append(left, evidence)
	}
	return left, nil
}

// stopProcessesUsing kills the processes that t's calls left running (processesUsing), and
// what those start meanwhile. It says why when one may still run. A call's own group ends
// with it, but what a driver that was killed had started may still run. They get no TERM
// first: one could handle it by changing its directory and running on where crew no longer
// finds it. So one that works elsewhere, a server in the worktree say, can't shut down
// tidily.
func stopProcessesUsing(t Task, dirs []string) (why string) {
	running := func() ([]int, error) {
		pids, err := processesUsing(t, dirs)
		if err != nil || len(pids) > 0 {
			return pids, err
		}
		// One that exits while crew looks may have started another, which that look missed.
		return processesUsing(t, dirs)
	}
	left, err := running()
	if err == nil && len(left) > 0 {
		fmt.Printf("killing %d process(es) that %s left running\n", len(left), t.ID())
		left, err = proc.KillAll(running, left)
	}
	if err != nil {
		return fmt.Sprintf("crew can't list the processes that use them: %v", err)
	}
	if len(left) > 0 {
		return fmt.Sprintf("crew can't kill %d process(es) that use them: %v", len(left), left)
	}
	return ""
}

// processesUsing lists the processes that have t's temp folder as theirs, wherever they
// work, and those that work in dirs. It finds the first kind by the TMPDIR that env
// (agent/claude) and waitForCodex give a call, which is tempDir's path exactly. When
// something replaced the temp folder with a symlink, what works where that leads isn't the
// task's.
func processesUsing(t Task, dirs []string) ([]int, error) {
	temp, err := tempDir(t)
	if err != nil {
		return nil, err
	}
	pids, err := processesWithEnv("TMPDIR=" + temp)
	if err != nil {
		return nil, err
	}
	in, err := proc.WorkingIn(slices.DeleteFunc(slices.Clone(dirs), isSymlink)...)
	if err != nil {
		return nil, err
	}
	for _, working := range in {
		pids = append(pids, working...)
	}
	slices.Sort(pids)
	return slices.Compact(pids), nil
}

// processesWithEnv is a variable so a test can have the listing fail, or name a process that
// never goes.
var processesWithEnv = proc.WithEnv

// removeTree deletes dir and everything in it, but nothing that a symlink in it leads to.
// Folders made read-only, as Go's module cache makes its own, it makes writable first.
func removeTree(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() {
			os.Chmod(path, 0o700) // before WalkDir lists it
		}
		return nil // what can't be changed or listed, RemoveAll fails on
	})
	return os.RemoveAll(dir)
}

// leftIn names what's left in dir: the files, and the folders with nothing in them that
// crew can see. It names the first three, and counts the rest.
func leftIn(dir string) string {
	var left []string
	// WalkDir visits a folder right before what's in it. So the first thing in a folder
	// takes the folder's place, which leaves only files and empty folders.
	filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		last := len(left) - 1
		switch {
		case err != nil: // a folder it can't list, which left has already
		case last >= 0 && left[last] == filepath.Dir(path):
			left[last] = path
		default:
			left = append(left, path)
		}
		return nil
	})
	if more := len(left) - 3; more > 0 {
		left = append(left[:3], fmt.Sprintf("%d more", more))
	}
	return andList(left)
}
