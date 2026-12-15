package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

func init() {
	addCommand("observe", cmdObserve)
	addHelp(helpEntry{
		section: helpReview,
		order:   10,
		usage:   `crew observe [TASK|PATH] [--base REF]`,
		text:    `Run the casual observer headless on a branch`,
	})
}

// crew observe [TASK|PATH] [--base REF]: the casual observer, headless, on a
// task's worktree, a directory, or the current one.
func cmdObserve(c *Crew, args []string) error {
	if err := c.tools.need("claude"); err != nil {
		return err
	}
	var arg, base string
	for len(args) > 0 {
		if args[0] == "--base" && len(args) > 1 {
			base, args = args[1], args[2:]
		} else {
			arg, args = args[0], args[1:]
		}
	}
	var dir string
	switch {
	case arg != "" && isDir(arg):
		abs, err := filepath.Abs(arg)
		if err == nil {
			dir, err = filepath.EvalSymlinks(abs)
		}
		if err != nil {
			return err
		}
	case arg != "":
		t, err := c.resolveTask(arg)
		if err != nil {
			return err
		}
		dir = t.Worktree()
		if dir == "" {
			return fail("task has no worktree")
		}
		if !isDir(dir) {
			fmt.Printf("nothing to observe: %s's worktree isn't on this machine\n", t.ID())
			return nil
		}
		if base == "" {
			base = "origin/" + t.Base()
			// A merged parent's branch may be gone from origin; base_sha still marks
			// where this task's own commits start.
			if sha := t.Get("base_sha"); !gitOK(dir, "rev-parse", "--verify", "--quiet", base+"^{commit}") && sha != "" {
				base = sha
			}
		}
	default:
		dir, _ = os.Getwd()
	}
	if base == "" {
		base = "origin/HEAD"
		if name, ok := c.projectFromDir(dir); ok {
			p, err := c.loadProject(name)
			if err != nil {
				return err
			}
			base = "origin/" + p.DefaultBranch()
		}
	}
	observer := c.claudeAgent(observeLimit, "--permission-mode", "default", "--permission-prompts", "none",
		"--settings", c.path("config/readonly-settings.json"))
	report, err := c.answer(context.Background(), observer, agent.Spec{Role: agent.Observer,
		Prompt: "Review the change " + base + "...HEAD in this repository.", Group: proc.Group{Dir: dir}})
	if report != "" {
		fmt.Println(report)
	}
	if err != nil {
		warn("the observer didn't finish: %v", err)
		var x exitCoder
		if errors.As(err, &x) {
			return exitQuietly(x.ExitCode())
		}
		return exitQuietly(1)
	}
	return nil
}
