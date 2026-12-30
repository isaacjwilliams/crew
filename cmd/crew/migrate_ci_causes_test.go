package main

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// migrateCICauses records the word a round's CI line gives on its head where
// the records' latest word differs, counting no word as the branch's cause.
func TestMigrateCICausesRecordsTheLinesWordWhereTheRecordsDiffer(t *testing.T) {
	f := newTestCrew(t, "git")
	for i, c := range []struct {
		name          string
		end           string // the CI line's ending
		before, after []bool // the words on its head recorded, in order
	}{
		{"a marked line, no word", ciNotTheBranch, nil, []bool{false}},
		{"an unmarked line, no word", "", nil, nil},
		{"a marked line, the same word", ciNotTheBranch, []bool{false}, []bool{false}},
		{"a marked line, a later word that the branch caused it", ciNotTheBranch, []bool{false, true}, []bool{false, true, false}},
		{"an unmarked line, the word that the branch didn't cause it", "", []bool{false}, []bool{false, true}},
		{"an unmarked line, the word that the branch caused it", "", []bool{true}, []bool{true}},
	} {
		task := migrateTask(t, f.Crew, "p", fmt.Sprintf("%03d-c", i+1), "### Round 1 — 2026-10-01 09:15 (PR #7)\n\n- [x] CI failed on aaa1111: test"+c.end+"\n", 1)
		for _, caused := range c.before {
			add(t, task, Record{Payload: &CICause{Head: "aaa1111", BranchCaused: caused}})
		}
		n, err := migrateCICauses(task)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		records, err := task.readRecords()
		if err != nil {
			t.Fatal(err)
		}
		var words []bool
		for _, r := range records {
			if cause := r.CICause(); cause != nil {
				words = append(words, cause.BranchCaused)
			}
		}
		if !slices.Equal(words, c.after) || n != len(c.after)-len(c.before) {
			t.Errorf("%s: the words recorded are %v, %d of them new; want %v", c.name, words, n, c.after)
		}
	}
}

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

// lineWords is the word each of the task's rounds' CI lines gives on its
// head, as an older crew marked them before it recorded the words: true
// unless the line says the branch didn't cause it.
func lineWords(task Task) map[string]bool {
	words := map[string]bool{}
	for _, l := range strings.Split(task.Section("## Review rounds"), "\n") {
		if head, ok := ciLineHead(l, ciFailedOn); ok {
			words[head] = !strings.HasSuffix(l, ciNotTheBranch)
		}
	}
	return words
}

// recordsAgreeWithTheLines fails the test unless the records' latest word on
// each head a CI line reports is the one the line gives, so crew ci-fix counts
// the same rounds from the records as it did from the lines.
func recordsAgreeWithTheLines(t *testing.T, task Task) {
	t.Helper()
	recorded := wordsOnRedCI(t, task)
	for head, caused := range lineWords(task) {
		if word, given := recorded[head]; given && word != caused || !given && !caused {
			t.Errorf("the line on %s says the branch caused it: %v; the records' word is %v (given: %v)", head, caused, word, given)
		}
	}
}

// wordsOnRedCI is the worker's latest word on each head the task's records
// report red CI on, in a round or a question: true when it said its branch
// caused it. It fails the test for a word on a head no record reports.
func wordsOnRedCI(t *testing.T, task Task) map[string]bool {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	words := map[string]bool{}
	for head, w := range ciWordsByHead(records) {
		if !ciReported(records, head) {
			t.Errorf("the records hold a word on %s, and report no red CI on it", head)
		}
		words[head], _ = w.latest()
	}
	return words
}
