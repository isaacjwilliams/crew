package main

import (
	"os"
	"testing"
)

// A done or reported spike waits to be dismissed until a dismissed record says it was;
// crew can't tell for one whose records it can't read, and reads none for any
// other task.
func TestAwaitsDismissal(t *testing.T) {
	unreadable := spikeTask(t, "done", "")
	os.WriteFile(unreadable.RecordsPath(), []byte("oops\n"), 0o644)
	dismissed := spikeTask(t, "done", "")
	add(t, dismissed, Record{Payload: &Dismissed{}})
	reported := spikeTask(t, "working", "")
	add(t, reported, Record{Payload: &Stepped{Step: "with-reader", Move: "Concluded"}})
	notASpike := learnTask(t, "---\nstatus: done\n---\n# B\n\n## Log\n")
	os.WriteFile(notASpike.RecordsPath(), []byte("oops\n"), 0o644)
	working := spikeTask(t, "working", "")
	os.WriteFile(working.RecordsPath(), []byte("oops\n"), 0o644)
	for _, c := range []struct {
		name    string
		task    Task
		awaits  bool
		wantErr string
	}{
		{"a done spike", spikeTask(t, "done", ""), true, ""},
		{"a reported spike", reported, true, ""},
		{"a dismissed one", dismissed, false, ""},
		{"one whose records crew can't read", unreadable, false, "can't tell whether 001-a was dismissed: 001-a.records.jsonl:1: not a record crew can read: invalid character 'o' looking for beginning of value"},
		{"a done task that isn't a spike", notASpike, false, ""},
		{"a spike still at work", working, false, ""},
	} {
		awaits, err := c.task.AwaitsDismissal()
		got := ""
		if err != nil {
			got = err.Error()
		}
		if awaits != c.awaits || got != c.wantErr {
			t.Errorf("%s: AwaitsDismissal = %v, %q; want %v, %q", c.name, awaits, got, c.awaits, c.wantErr)
		}
	}
}
