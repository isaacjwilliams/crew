// TestMain is outside package proc because testrun, which it calls, uses proc.
package proc_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/testrun"
)

// The tests on real processes start this test binary as a helper, to do what
// sh can't do the same way on both systems: start a session of its own (a Mac
// has no setsid command), start a group and exit, and end a group from inside
// it.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == proc.HelperArg {
		if err := proc.Helper(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	testrun.Start()
	os.Exit(m.Run())
}
