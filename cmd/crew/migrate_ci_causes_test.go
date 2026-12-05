package main

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"
)

// A task file migrateCICauses can't read is an error, never a task with no
// words to record.
func TestMigrateCICausesFailsOnATaskFileItCantRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	f := newTestCrew(t, "git")
	task := migrateTask(t, f.Crew, "p", "001-a", "### Round 1 — 2026-10-01 09:15 (PR #7)\n\n- [x] CI failed on aaa1111: test"+ciNotTheBranch+"\n", 1)
	if err := os.Chmod(task.Path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(task.Path, 0o644) })
	if n, err := migrateCICauses(task); err == nil {
		t.Errorf("migrateCICauses = %d, nil; want it to fail", n)
	}
}

// A crew migrate stopped at any of its writes to records the worker's words
// on red CI, then run again, records each word once, matching its line. The
// tasks hold the round records crew migrate's step for format 11 made, and the
// first holds a still-to-learn item too.
func TestMigrateCICausesAfterARunCutShort(t *testing.T) {
	ci := func(round int, head, end string) string {
		return fmt.Sprintf("### Round %d — 2026-10-0%d 09:15 (PR #7)\n\n- [x] CI failed on %s: test%s\n", round, round, head, end)
	}
	setUp := func(t *testing.T) (*roundsHistory, []Task, [][]Record) {
		f := newTestCrew(t, "git")
		h := &roundsHistory{testCrew: f}
		tasks := []Task{
			migrateTask(t, f.Crew, "p", "001-a", ci(1, "aaa1111", ciNotTheBranch)+ci(2, "bbb2222", ""), 2),
			migrateTask(t, f.Crew, "p", "002-b", ci(1, "ccc3333", ciNotTheBranch), 1),
			migrateTask(t, f.Crew, "p", "003-c", ci(1, "ddd4444", ""), 1),
		}
		add(t, tasks[0], Record{Payload: &ToLearn{Text: "Which API?"}})
		var before [][]Record
		for _, task := range tasks {
			if _, _, err := migrateRounds(task); err != nil {
				t.Fatal(err)
			}
			records, err := task.readRecords()
			if err != nil {
				t.Fatal(err)
			}
			before = append(before, records)
		}
		writeFile(t, f.Crew, "11\n", "projects", "p", "ledger-format")
		return h, tasks, before
	}
	var writes int
	{
		h, _, _ := setUp(t)
		_, writes = h.stopAt(t, 0, "migrate")
	}
	for write := 1; write <= writes; write++ {
		t.Run(fmt.Sprintf("stopped at write %d of %d", write, writes), func(t *testing.T) {
			h, tasks, before := setUp(t)
			if err, _ := h.stopAt(t, write, "migrate"); err == nil {
				t.Fatal("crew migrate didn't say it stopped")
			}
			h.mustRun(t, "migrate")
			for i, want := range [][]string{{"aaa1111"}, {"ccc3333"}, nil} {
				records, err := tasks[i].Records()
				if err != nil {
					t.Fatal(err)
				}
				var heads []string
				for _, r := range records {
					if c := r.CICause(); c != nil {
						heads = append(heads, c.Head)
					}
				}
				if !slices.Equal(heads, want) {
					t.Errorf("%s: words recorded on %q, want %q, each once", tasks[i].ID(), heads, want)
				}
				if len(records) < len(before[i]) || !reflect.DeepEqual(records[:len(before[i])], before[i]) {
					t.Errorf("%s: the records it held before changed", tasks[i].ID())
				}
				recordsAgreeWithTheLines(t, tasks[i])
			}
		})
	}
}
