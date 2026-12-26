package main

import "errors"

// WorktreeBegun, a worktree_begun record, is a worktree the driver has begun to
// make for the task on a host (makeWorktree). The driver writes it before the
// worktree's folder exists, and a worktree_made record settles it once the
// setup has finished. While it's open, no call starts in the folder on that
// host: a tool's hook may have failed, or crew been stopped, partway through.
// The next driver there has git remove the folder (removeUnfinished), and makes
// the worktree again under the same record.
type WorktreeBegun struct {
	Host string `json:"host"`
}

func init() {
	registerPayload("worktree_begun", &WorktreeBegun{})
	registerPayload("worktree_made", &WorktreeMade{})
}

const kindWorktree = "a worktree"

func (r Record) WorktreeBegun() *WorktreeBegun { p, _ := r.Payload.(*WorktreeBegun); return p }

func (b *WorktreeBegun) check() error {
	if b.Host == "" {
		return errors.New("a worktree_begun record needs its host")
	}
	return nil
}

func (*WorktreeBegun) adds() string { return kindWorktree }

// WorktreeMade, a worktree_made record, settles a WorktreeBegun: the worktree's
// setup finished. The driver writes it with the task's worktree key.
type WorktreeMade struct {
	Begun string `json:"begun"` // the WorktreeBegun record's ID
}

func (m *WorktreeMade) check() error {
	if m.Begun == "" {
		return errors.New("a worktree_made record needs its worktree_begun")
	}
	return nil
}

func (m *WorktreeMade) names() link           { return link{m.Begun, kindWorktree, "finishes"} }
func (*WorktreeMade) settles() bool           { return true }
func (*WorktreeMade) lines(r Record) []string { return settledLines(r, "made") }

// unfinishedWorktree is the worktree that a driver on host began and hasn't
// finished, if there's one. A driver begins no other while one is open, so
// there's at most one a host.
func unfinishedWorktree(records []Record, host string) (Item, bool) {
	for _, i := range items(records, kindWorktree) {
		if i.Open() && i.WorktreeBegun().Host == host {
			return i, true
		}
	}
	return Item{}, false
}
