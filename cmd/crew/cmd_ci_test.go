package main

import (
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

// crew ci-fix counts from the latest word on each head, as records written by an
// older crew give it: a round whose red CI the branch didn't cause doesn't count,
// until a later word says it did after all.
func TestCIFixCountsFromTheLatestWordOnEachHead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t) // MAX_CI_FIXES=1
		word := func(head string, branchCaused bool) {
			t.Helper()
			records, err := h.task.Records()
			if err != nil {
				t.Fatal(err)
			}
			old := newRecord("crew ci-summary", records)
			old.Payload = &CICause{Head: head, BranchCaused: branchCaused}
			if err := h.task.AddRecords(old); err != nil {
				t.Fatal(err)
			}
		}
		h.ciFails("aaaa111", "test")
		h.round(t, "ci-fix", testTask)
		word("aaaa111", false)

		time.Sleep(time.Minute)
		h.ciFails("bbbb222", "lint")
		h.round(t, "ci-fix", testTask) // aaaa111's round doesn't count
		word("bbbb222", false)

		time.Sleep(time.Minute)
		word("aaaa111", true)
		h.ciFails("cccc333", "e2e")
		if said := h.mustRun(t, "ci-fix", testTask); !strings.Contains(said, "CI is still red on cccc333 after 1 CI rounds the branch caused (MAX_CI_FIXES=1)") {
			t.Fatalf("once aaaa111 was the branch's after all, crew ci-fix said %q", said)
		}
	})
}

// crew ci-fix's caller learns from what it returns whether it sent the worker a round,
// asked the user or had nothing to report.
func TestCIFixReturnsItsRoundOrItsQuestion(t *testing.T) {
	h := newRoundsHistory(t) // MAX_CI_FIXES=1
	ciFix := func(wantExit int) redCIReport {
		t.Helper()
		reported, err := h.ciFix(h.projectOf(t, h.task), h.task)
		h.unlock()
		if exitCode(err) != wantExit {
			t.Fatalf("ciFix gave %v, want exit %d", err, wantExit)
		}
		return reported
	}

	h.ciFails("aaaa111", "test")
	if got := ciFix(0); got.round == nil || got.round.Number != 1 || got.round.RedCI.Head != "aaaa111" || got.question != nil || got.fixes != 0 {
		t.Errorf("for the first red head ciFix returned %+v, want round 1 on aaaa111, after no fixes", got)
	}
	if got := ciFix(3); got != (redCIReport{}) {
		t.Errorf("for a head reported already ciFix returned %+v, want nothing", got)
	}
	h.ciFails("bbbb222", "test")
	if got := ciFix(0); got.round != nil || got.question == nil || got.question.Head != "bbbb222" || got.fixes != 1 {
		t.Errorf("past MAX_CI_FIXES ciFix returned %+v, want a question on bbbb222, after 1 fix", got)
	}
}
