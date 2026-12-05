package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestRollup(t *testing.T) {
	run := func(name, status, conclusion string) ciCheck {
		return ciCheck{Typename: "CheckRun", Name: name, Status: status, Conclusion: conclusion}
	}
	status := func(context, state string) ciCheck {
		return ciCheck{Typename: "StatusContext", Context: context, State: state}
	}
	for _, c := range []struct {
		name   string
		checks []ciCheck
		state  ciState
		failed []string
	}{
		{"no checks", nil, "", nil},
		{"check runs that passed", []ciCheck{run("test", "COMPLETED", "SUCCESS"), run("lint", "COMPLETED", "SUCCESS")}, ciPassing, nil},
		{"a failed check run", []ciCheck{run("test", "COMPLETED", "FAILURE"), run("lint", "COMPLETED", "SUCCESS")}, ciFailing, []string{"test"}},
		{"timed out, failed to start or needing action is red", []ciCheck{run("a", "COMPLETED", "TIMED_OUT"), run("b", "COMPLETED", "STARTUP_FAILURE"), run("c", "COMPLETED", "ACTION_REQUIRED")}, ciFailing, []string{"a", "b", "c"}},
		{"skipped and neutral aren't red", []ciCheck{run("a", "COMPLETED", "SUCCESS"), run("b", "COMPLETED", "SKIPPED"), run("c", "COMPLETED", "NEUTRAL")}, ciPassing, nil},
		{"a cancelled check run isn't red, nor green", []ciCheck{run("a", "COMPLETED", "SUCCESS"), run("b", "COMPLETED", "CANCELLED")}, ciCancelled, nil},
		{"a stale check run isn't red, nor green", []ciCheck{run("a", "COMPLETED", "STALE")}, ciCancelled, nil},
		{"a failed check run outweighs a cancelled one", []ciCheck{run("a", "COMPLETED", "CANCELLED"), run("b", "COMPLETED", "FAILURE")}, ciFailing, []string{"b"}},
		{"a check run still in progress", []ciCheck{run("test", "COMPLETED", "FAILURE"), run("lint", "IN_PROGRESS", "")}, ciRunning, nil},
		{"a check run queued", []ciCheck{run("test", "QUEUED", "")}, ciRunning, nil},
		{"status contexts that passed", []ciCheck{status("ci/semaphore", "SUCCESS")}, ciPassing, nil},
		{"a failed or errored status context", []ciCheck{status("ci/semaphore", "FAILURE"), status("ci/other", "ERROR")}, ciFailing, []string{"ci/semaphore", "ci/other"}},
		{"a pending status context", []ciCheck{status("ci/semaphore", "FAILURE"), status("ci/other", "PENDING")}, ciRunning, nil},
		{"an expected status context that hasn't reported", []ciCheck{status("ci/semaphore", "EXPECTED")}, ciRunning, nil},
		{"both kinds, one red", []ciCheck{run("test", "COMPLETED", "SUCCESS"), status("ci/semaphore", "FAILURE")}, ciFailing, []string{"ci/semaphore"}},
	} {
		state, failed := rollup(c.checks)
		if state != c.state || !slices.Equal(failed, c.failed) {
			t.Errorf("%s: rollup = %q, %q; want %q, %q", c.name, state, failed, c.state, c.failed)
		}
	}
}

// ciSummaryFile is a worker's CI summary, ready for crew ci-summary to post.
func ciSummaryFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ci.md")
	if err := os.WriteFile(path, []byte("A flaky test.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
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
	reported := map[string]bool{}
	for _, r := range records {
		if round := r.Round(); round != nil && round.RedCI.Head != "" {
			reported[round.RedCI.Head] = true
		}
		if q := r.Question(); q != nil && q.Kind == QuestionRedCI {
			reported[q.Head] = true
		}
	}
	words := ciCauses(records)
	for head := range words {
		if !reported[head] {
			t.Errorf("the records hold a word on %s, and report no red CI on it", head)
		}
	}
	return words
}

// ciFixesFromRecords counts the task's rounds of red CI that count toward
// MAX_CI_FIXES, as its records give them: those whose head the worker hasn't
// said its branch didn't cause.
func ciFixesFromRecords(t *testing.T, task Task) int {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	causes, n := ciCauses(records), 0
	for _, r := range records {
		if round := r.Round(); round != nil && round.RedCI.Head != "" {
			if caused, given := causes[round.RedCI.Head]; caused || !given {
				n++
			}
		}
	}
	return n
}

// lineWords is the word each of the task's rounds' CI lines gives on its
// head: true unless the line says the branch didn't cause it.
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
// each head a CI line reports is the one the line ends with, each head marked
// not caused by the branch has its word recorded, and crew ci-fix's count
// comes out the same from the records as from the lines.
func recordsAgreeWithTheLines(t *testing.T, task Task) {
	t.Helper()
	recorded := wordsOnRedCI(t, task)
	for head, caused := range lineWords(task) {
		if word, given := recorded[head]; given && word != caused || !given && !caused {
			t.Errorf("the line on %s says the branch caused it: %v; the records' word is %v (given: %v)", head, caused, word, given)
		}
	}
	if fromRecords := ciFixesFromRecords(t, task); fromRecords != task.CIFixes() {
		t.Errorf("crew ci-fix counts %d rounds from the records and %d from the lines", fromRecords, task.CIFixes())
	}
}

// crew ci-summary records each word the worker gives on red CI, with or
// without --not-the-branch, on red CI a round reported and on a head only the
// question past MAX_CI_FIXES reports; the latest word on a head counts, and a
// word it holds already isn't recorded again.
func TestCISummaryRecordsTheWorkersWord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t) // MAX_CI_FIXES=1
		summary := ciSummaryFile(t)
		h.ciFails("aaaa111", "test")
		h.round(t, "ci-fix", testTask)

		h.mustRun(t, "ci-summary", "--not-the-branch", testTask, "aaaa111", summary)
		if got := wordsOnRedCI(t, h.task); !maps.Equal(got, map[string]bool{"aaaa111": false}) {
			t.Errorf("after --not-the-branch, the words are %v", got)
		}
		time.Sleep(time.Minute)
		h.mustRun(t, "ci-summary", testTask, "aaaa111", summary)
		h.mustRun(t, "ci-summary", testTask, "aaaa111", summary)
		if got := wordsOnRedCI(t, h.task); !maps.Equal(got, map[string]bool{"aaaa111": true}) {
			t.Errorf("after the worker said its branch caused it, the words are %v", got)
		}

		time.Sleep(time.Minute)
		h.ciFails("bbbb222", "lint")
		if said := h.mustRun(t, "ci-fix", testTask); !strings.Contains(said, "recorded under Open questions") {
			t.Fatalf("past MAX_CI_FIXES, crew ci-fix said %q", said)
		}
		h.mustRun(t, "ci-summary", "--not-the-branch", testTask, "bbbb222", summary)
		if got, want := wordsOnRedCI(t, h.task), map[string]bool{"aaaa111": true, "bbbb222": false}; !maps.Equal(got, want) {
			t.Errorf("after a word on the question's head, the words are %v, want %v", got, want)
		}
		records, _ := h.task.Records()
		if n := len(slices.DeleteFunc(records, func(r Record) bool { return r.CICause() == nil })); n != 3 {
			t.Errorf("crew ci-summary recorded %d words, want 3: the same word again isn't recorded", n)
		}
		recordsAgreeWithTheLines(t, h.task)
	})
}

// A crew ci-summary whose writes to the ledger fail or stop at any one of
// them, run again, leaves the records' word on the head the same as its
// line's, and crew ci-fix's count the same from either.
func TestCISummaryRunAgainKeepsTheRecordsAndTheLineInStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		history := func(t *testing.T) *roundsHistory {
			h := newRoundsHistory(t)
			h.ciFails("aaaa111", "test")
			h.round(t, "ci-fix", testTask)
			h.mustRun(t, "ci-summary", testTask, "aaaa111", ciSummaryFile(t))
			return h
		}
		args := []string{"ci-summary", "--not-the-branch", testTask, "aaaa111", ciSummaryFile(t)}
		_, writes := history(t).stopAt(t, 0, args...)
		if writes < 2 {
			t.Fatalf("crew ci-summary wrote to the ledger %d times, want its record and its line", writes)
		}
		for write := 1; write <= writes; write++ {
			for _, c := range []struct {
				name  string
				stops func(int, string) bool
			}{
				{"fails", func(n int, _ string) bool { return n == write }},
				{"stops", func(n int, _ string) bool { return n >= write }},
			} {
				h := history(t)
				h.stopWhen(t, c.stops, args...)
				h.mustRun(t, args...)
				if got := lineWords(h.task)["aaaa111"]; got {
					t.Errorf("when write %d %s and it ran again, the line isn't marked", write, c.name)
				}
				recordsAgreeWithTheLines(t, h.task)
			}
		}
	})
}

// In a home upgraded to this crew whose ledger isn't migrated yet, crew
// ci-summary refuses before it posts or writes anything, and the same command
// once crew migrate has run records the worker's word and marks the line, so
// crew ci-fix counts it.
func TestCISummaryBeforeMigrateRefusesUntilItHasRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t)
		h.resumable(t, h.task)
		h.writtenBeforeRecords(t) // round 2 reports red CI on aaaa111
		args := []string{"ci-summary", "--not-the-branch", testTask, "aaaa111", ciSummaryFile(t)}
		comments, text := len(h.fakes.gh.Comments), contents(t, h.task.Doc)

		if _, err := h.run(t, args...); err == nil || err.Error() != "p's ledger isn't migrated to this crew's records yet: run crew migrate" {
			t.Errorf("before crew migrate, crew ci-summary = %v", err)
		}
		if len(h.fakes.gh.Comments) != comments || contents(t, h.task.Doc) != text {
			t.Error("before crew migrate, crew ci-summary posted a comment or changed the task file")
		}

		h.mustRun(t, "migrate")
		h.mustRun(t, args...)
		if got := wordsOnRedCI(t, h.task); !maps.Equal(got, map[string]bool{"aaaa111": false}) {
			t.Errorf("after crew migrate, the words are %v", got)
		}
		recordsAgreeWithTheLines(t, h.task)
		// With MAX_CI_FIXES at 1, the next red CI is a round only if the word
		// counts: aaaa111 isn't the branch's.
		h.ciFails("bbbb222", "test")
		h.round(t, "ci-fix", testTask)
	})
}

// A crew ci-summary run again after an earlier run wrote its record and
// stopped before committing it commits it, though it has nothing to write.
func TestCISummaryRunAgainCommitsWhatAnEarlierRunWrote(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t)
		h.ciFails("aaaa111", "test")
		h.round(t, "ci-fix", testTask)
		if _, err := h.task.recordCICause("aaaa111", true); err != nil {
			t.Fatal(err)
		}

		h.mustRun(t, "ci-summary", testTask, "aaaa111", ciSummaryFile(t))
		if left, _ := git(h.Home, "status", "--porcelain", "--", h.task.RecordsPath()); left != "" {
			t.Errorf("after crew ci-summary ran again, the ledger has uncommitted changes:\n%s", left)
		}
	})
}
