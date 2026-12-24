package main

import "fmt"

// worker-launch is for crew-e2e.sh alone: it builds this file into a crew of its
// own, so no crew under test has the command. It prints what a fresh worker of
// a task is launched with, each value ended by a NUL: its fingerprint, then its
// flags but for its name, model and effort.
func init() {
	addCommand("worker-launch", func(c *Crew, args []string) error {
		t, err := c.resolveTask(args[0])
		if err != nil {
			return err
		}
		p, err := c.loadProject(t.Project())
		if err != nil {
			return err
		}
		start, err := c.launchWorker(p, t.Model(), t.Effort())
		if err != nil {
			return err
		}
		mcp, err := c.refreshMCPConfig(p)
		if err != nil {
			return err
		}
		for _, value := range append(append([]string{start.fingerprint}, mcp...), start.flags...) {
			fmt.Printf("%s\x00", value)
		}
		return nil
	})
}
