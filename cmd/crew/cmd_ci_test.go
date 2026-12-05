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

// crew ci-summary records each word the worker gives on red CI, on heads
// rounds sent and on one only the question past MAX_CI_FIXES names. crew
// ci-fix counts from the latest word on each head: a round whose red CI the
// branch didn't cause doesn't count, until the worker says it did after all.
func TestCIFixCountsFromTheWorkersLatestWord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t) // MAX_CI_FIXES=1
		summary := ciSummaryFile(t)
		h.ciFails("aaaa111", "test")
		h.round(t, "ci-fix", testTask)
		h.mustRun(t, "ci-summary", "--not-the-branch", testTask, "aaaa111", summary)

		time.Sleep(time.Minute)
		h.ciFails("bbbb222", "lint")
		h.round(t, "ci-fix", testTask) // aaaa111's round doesn't count
		h.mustRun(t, "ci-summary", "--not-the-branch", testTask, "bbbb222", summary)

		time.Sleep(time.Minute)
		h.mustRun(t, "ci-summary", testTask, "aaaa111", summary)
		h.ciFails("cccc333", "e2e")
		if said := h.mustRun(t, "ci-fix", testTask); !strings.Contains(said, "CI is still red on cccc333 after 1 CI rounds the branch caused (MAX_CI_FIXES=1)") {
			t.Fatalf("once the worker said its branch caused aaaa111, crew ci-fix said %q", said)
		}

		h.mustRun(t, "ci-summary", "--not-the-branch", testTask, "cccc333", summary)
		if got, want := wordsOnRedCI(t, h.task), map[string]bool{"aaaa111": true, "bbbb222": false, "cccc333": false}; !maps.Equal(got, want) {
			t.Errorf("the words are %v, want %v", got, want)
		}
	})
}

// A crew ci-summary whose record doesn't land after it posted, run again,
// edits the comment it posted and records the worker's word.
func TestCISummaryRunAgainRecordsTheWord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t)
		h.ciFails("aaaa111", "test")
		h.round(t, "ci-fix", testTask)
		comments := len(h.fakes.gh.Comments)
		args := []string{"ci-summary", "--not-the-branch", testTask, "aaaa111", ciSummaryFile(t)}
		h.failToWrite(t, args...)
		h.mustRun(t, args...)
		if n := len(h.fakes.gh.Comments) - comments; n != 1 {
			t.Errorf("crew ci-summary, run twice, posted %d comments, want 1", n)
		}
		if got := wordsOnRedCI(t, h.task); !maps.Equal(got, map[string]bool{"aaaa111": false}) {
			t.Errorf("the words are %v, want aaaa111's", got)
		}
	})
}

// In a home upgraded to this crew whose ledger isn't migrated yet, crew
// ci-summary refuses before it posts or writes anything, and the same command
// once crew migrate has run records the worker's word, which crew ci-fix
// counts from.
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
