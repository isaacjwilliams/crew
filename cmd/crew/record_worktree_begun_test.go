package main

import "testing"

func TestWorktreeRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"worktree_begun":{"host":""}`:         "a worktree_begun record needs its host",
		`"worktree_made":{"begun":""}`:         "a worktree_made record needs its worktree_begun",
		`"worktree_made":{"begun":"aaaaaaaa"}`: "it finishes aaaaaaaa, which no line adds as a worktree",
	})
}

// A machine makes again only the worktree it began itself and hasn't finished.
func TestUnfinishedWorktreeIsThisHostsOpenOne(t *testing.T) {
	made := func(host string) []Record {
		return []Record{{ID: host, Payload: &WorktreeBegun{Host: host}}, {ID: host + "-made", Payload: &WorktreeMade{Begun: host}}}
	}
	begun := func(id, host string) Record { return Record{ID: id, Payload: &WorktreeBegun{Host: host}} }
	for name, c := range map[string]struct {
		records []Record
		want    string // the ID of the record it finds, if any
	}{
		"none":                               {nil, ""},
		"finished":                           {made("here"), ""},
		"another host's":                     {[]Record{begun("theirs", "there")}, ""},
		"begun here":                         {[]Record{begun("ours", "here")}, "ours"},
		"begun here after another host's":    {[]Record{begun("theirs", "there"), begun("ours", "here")}, "ours"},
		"begun here again, after a finished": {append(made("here"), begun("ours", "here")), "ours"},
	} {
		t.Run(name, func(t *testing.T) {
			got, unfinished := unfinishedWorktree(c.records, "here")
			if got.ID != c.want || unfinished != (c.want != "") {
				t.Errorf("found %q, %v; want %q", got.ID, unfinished, c.want)
			}
		})
	}
}
