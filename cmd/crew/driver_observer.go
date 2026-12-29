package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// observersCopy is the copy of t's branch that its observer works in, so nothing
// it does reaches the task's work. Every call of the observer uses this path,
// since a session resumes only where it began.
func observersCopy(t Task) string { return reviewCopy(t, string(agent.Observer)) }

// observersChange is the file in the observer's copy that holds the change it
// reads. It's under .git, where the observer's searches of the code don't look.
const observersChange = ".git/change.diff"

// freshObserversCopy makes the observer's copy, in place of one that a call
// before it may have changed, and writes the change into it.
func (d driver) freshObserversCopy() error {
	wt, dir := d.task.Worktree(), observersCopy(d.task)
	head, err := branchHead(d.task)
	if err != nil {
		return fmt.Errorf("crew couldn't read the branch's head: %w", err)
	}
	own, err := workIn(d.task, wt, head)
	if err != nil {
		return fmt.Errorf("crew can't tell where the branch's own commits start: %w", err)
	}
	err = copyForReview(wt, dir, head)
	if err == nil {
		err = writeChange(dir, own)
	}
	if err != nil {
		return fmt.Errorf("crew can't make the observer's copy of the branch: %w", err)
	}
	return nil
}

// writeChange writes the task's own work, own, to the observer's copy dir: its
// commits, then the files it changes and its diff. It isn't read against
// origin/<base>, which may be gone or rebased. The user's git settings don't
// colour it or hand it to a diff tool of theirs.
func writeChange(dir string, own branchWork) error {
	commits, err := git(dir, "log", "--no-color", own.since+".."+own.tip)
	if err != nil {
		return err
	}
	diff, err := git(dir, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--stat", "--patch", own.since, own.tip)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, observersChange), []byte(commits+"\n\n"+diff+"\n"), 0o644)
}

// readOnlySettings leave the observer the tools of its profile that read: Read,
// Glob and Grep. They deny its shell whole. Claude Code adds what the user's and
// the repo's settings allow to what a call's own do, so rules for single commands
// would miss some, while a deny rule wins over any that allows. Even a git command
// that reads can run a program, such as a diff tool. Claude Code offers Glob and
// Grep only where Bash is taken away.
//
// The observer gets no memory hook either, on purpose: its value is reading as a
// teammate who knows little.
const readOnlySettings = `{"permissions": {"deny": ["Bash", "Edit", "Write", "NotebookEdit"]}}`
