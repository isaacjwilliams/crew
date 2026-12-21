package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// A Starter is an Agent that can have a call started by a process of its own.
// A17's check needs one: it ends that process while the call runs, as crew's
// own process may be ended while its calls run on.
type Starter interface {
	Agent
	// StarterCommand is the command for that process, not yet started. The
	// process runs ServeStarter with an Agent like this one.
	StarterCommand() (*exec.Cmd, error)
}

// ServeStarter is a starter process's work. It reads a Spec, as JSON, from its
// stdin, starts that call with a, and says "started" on its stdout. Then it
// waits for its stdin to close, and returns, leaving the call to run on.
func ServeStarter(a Agent) error {
	var spec Spec
	if err := json.NewDecoder(os.Stdin).Decode(&spec); err != nil {
		return fmt.Errorf("can't read the call's spec: %w", err)
	}
	if _, err := a.Start(spec); err != nil {
		return err
	}
	if _, err := fmt.Println("started"); err != nil {
		return err
	}
	_, err := io.Copy(io.Discard, os.Stdin)
	return err
}
