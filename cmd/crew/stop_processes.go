package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// termGrace is how long a process has to exit after TERM before it gets KILL.
// It is a variable so a test can shorten it.
var termGrace = 10 * time.Second

// stopProcessesIn ends the background processes still running in the
// directories, such as a dev server a worker started in a background shell,
// and says what it's doing, with one wait for all the directories
// (stopProcesses).
func stopProcessesIn(dirs ...string) {
	in, err := proc.WorkingIn(dirs...)
	if err != nil {
		warn("couldn't list the processes still running in %s, so they're left running: %v", strings.Join(dirs, ", "), err)
		return
	}
	var pids []int
	for _, dir := range dirs {
		if n := len(in[dir]); n > 0 {
			fmt.Printf("stopping %d process(es) still running in %s\n", n, dir)
			pids = append(pids, in[dir]...)
		}
	}
	stopProcesses(pids)
}

// stopProcesses sends pids TERM, then KILL to any still running after termGrace, which it
// warns of.
func stopProcesses(pids []int) {
	if len(pids) == 0 {
		return
	}
	ignored := proc.Term(pids, termGrace)
	if len(ignored) == 0 {
		return
	}
	warn("killing %d process(es) that ignored TERM", len(ignored))
	if left := proc.Kill(ignored); len(left) > 0 {
		warn("%d process(es) still running even after KILL: %v", len(left), left)
	}
}
