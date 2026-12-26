package main

import "testing"

func TestWorktreeRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"worktree_begun":{"host":""}`:         "a worktree_begun record needs its host",
		`"worktree_made":{"begun":""}`:         "a worktree_made record needs its worktree_begun",
		`"worktree_made":{"begun":"aaaaaaaa"}`: "it finishes aaaaaaaa, which no line adds as a worktree",
	})
}
