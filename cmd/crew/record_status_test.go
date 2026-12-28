package main

import "testing"

func TestStatusRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"status":{"to":"accepted"}`:                   `a status record needs a task's status, not "accepted"`,
		`"status":{"to":"pr-open","commit":"5555555"}`: `a status record names a commit only for a merge, not for "pr-open"`,
	})
}

func TestMergedAsIsTheCommitOfAMergeThatStands(t *testing.T) {
	merge := StatusChanged{To: Merged, Commit: "aaa1111"}
	for name, c := range map[string]struct {
		history []StatusChanged
		want    string
	}{
		"never merged":             {[]StatusChanged{{To: PROpen}}, ""},
		"merged":                   {[]StatusChanged{{To: PROpen}, merge}, "aaa1111"},
		"merged, with no commit":   {[]StatusChanged{{To: Merged}}, ""},
		"no longer merged since":   {[]StatusChanged{merge, {To: Working}}, ""},
		"merged again, as another": {[]StatusChanged{merge, {To: Working}, {To: Merged, Commit: "bbb2222"}}, "bbb2222"},
	} {
		t.Run(name, func(t *testing.T) {
			task := learnTask(t, "## Log\n")
			for _, s := range c.history {
				add(t, task, Record{Payload: &s})
			}
			if got := mergedAs(task); got != c.want {
				t.Errorf("mergedAs = %q, want %q", got, c.want)
			}
		})
	}
}
