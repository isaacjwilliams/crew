package worker

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The machine knows agents only through the agent package: nothing it holds is
// Claude Code's.
func TestWorkerDependsOnNoAgentImplementation(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	const claude = "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	if slices.Contains(strings.Fields(string(out)), claude) {
		t.Errorf("worker depends on %s", claude)
	}
}
