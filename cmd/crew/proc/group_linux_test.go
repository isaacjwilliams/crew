package proc

import (
	"os/exec"
	"testing"
)

// requireGroups skips a test on real groups where the user's systemd can't be
// reached, as on a CI runner with no user session.
func requireGroups(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("systemd-run", "--user", "--scope", "--collect", "--quiet", "--", "true").CombinedOutput(); err != nil {
		t.Skipf("the user's systemd can't be reached: %v: %s", err, out)
	}
}
