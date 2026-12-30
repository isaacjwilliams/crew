// Command reap is testrun.Reap for tests/lint.sh, whose checks are a run too:
//
//	reap RUN OWNER
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/testrun"
)

func main() {
	var run, owner int
	if _, err := fmt.Sscan(strings.Join(os.Args[1:], " "), &run, &owner); err != nil {
		fmt.Fprintln(os.Stderr, "usage: reap RUN OWNER")
		os.Exit(2)
	}
	testrun.Reap(run, owner)
}
