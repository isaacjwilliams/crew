package main

// Where a task's calls keep temporary files: a folder of the task's own, which crew
// clear-files removes once the task has ended.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
)

// shortTemp is where a task's temp folder goes when the path of the user's home is too
// long for it. Like the home, it's on disk. It's a variable only for the tests: lib.sh
// builds crew with one of its own (-X main.shortTemp=...), and Go tests set it.
var shortTemp = "/var/tmp"

// roomForSocket is how many bytes of a socket's path a temp folder leaves for what's in it.
// Headless Chrome needs them all: /org.chromium.Chromium.XXXXXX/SingletonSocket.
const roomForSocket = 45

// tempDir is the folder that t's calls, the commands they run and a review's Codex keep
// temporary files in: ~/.cache/crew/<number>-<hash>. It's on disk, where /tmp is often
// kept in memory. Tools make Unix sockets in it, whose whole path may have only
// maxSocketPath bytes. So the folder's name is short however long the project's and the
// task's are, and when the home's path leaves too little room, the folder is
// /var/tmp/crew-<number>-<hash>. It's the same in every crew process, whatever its
// environment says and however CREW_HOME spells the home.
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
	name := fmt.Sprintf("%s-%x", taskNumber(t), sum[:4])
	dir := filepath.Join(home, ".cache", "crew", name)
	if len(dir)+roomForSocket > maxSocketPath {
		dir = filepath.Join(shortTemp, "crew-"+name)
	}
	return dir, nil
}

// makeTempDir is t's temp folder, made if it isn't there yet. Only the user can read it,
// as /tmp's own folders for a user are. In /var/tmp, where anyone can make a folder or a
// symlink, one of that name that isn't the user's own is refused. Each thing that needs the
// folder makes it as it starts, not the driver once for all: a driver that starts none, as a
// finished task's may, mustn't bring back a folder that crew clear-files has removed.
func makeTempDir(t Task) (string, error) {
	dir, err := tempDir(t)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fail("crew can't make %s's temp folder: %v", t.ID(), err)
	}
	if !ownFile(dir) {
		return "", fail("crew can't use %s as %s's temp folder: another user made it", dir, t.ID())
	}
	return dir, nil
}
