package main

// Where a task's calls keep temporary files: a folder of the task's own, which crew
// clear-files removes once the task has ended.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
)

// tempDir is the folder that t's calls, the commands they run and a review's Codex keep
// temporary files in: ~/.cache/crew/<number>-<hash>. It's on disk, where /tmp is often
// kept in memory. Tools make Unix sockets in it, whose whole path may have only
// maxSocketPath bytes: headless Chrome adds 45 of its own. So the folder's path is short
// however long the project's and the task's names are. It's the same in every crew
// process, whatever its environment says and however CREW_HOME spells the home.
func tempDir(t Task) (string, error) {
	file, err := canonical(t.Path)
	if err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(file))
	return filepath.Join(home, ".cache", "crew", fmt.Sprintf("%s-%x", taskNumber(t), sum[:4])), nil
}

// makeTempDir is t's temp folder, made if it isn't there yet. Only the user can read it,
// as /tmp's own folders for a user are. Each thing that needs the folder makes it as it
// starts, not the driver once for all: a driver that starts none, as a finished task's may,
// mustn't bring back a folder that crew clear-files has removed.
func makeTempDir(t Task) (string, error) {
	dir, err := tempDir(t)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fail("crew can't make %s's temp folder: %v", t.ID(), err)
	}
	return dir, nil
}
