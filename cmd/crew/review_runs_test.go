package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// runsText is each of the task's runs as "<time> <step> <raised>/<taken>", or
// "?" for a run of unknown value.
func runsText(t *testing.T, task Task) []string {
	t.Helper()
	runs, err := task.ReviewRuns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range runs {
		value := "?"
		if r.Known {
			value = fmt.Sprintf("%d/%d", r.Raised, r.Taken)
		}
		out = append(out, r.At.Format(logTime)+" "+r.Step+" "+value)
	}
	return out
}

func TestReviewRuns(t *testing.T) {
	recorded := recordReviews(t, learnTask(t, "## Log\n"+
		// An old record from before the step's first counted one is a run.
		"- 2026-11-09 07:00 — Plan review: 3 of 4 taken.\n"+
		// Records in the form the agent files give, a rerun's label included.
		"- 2026-11-09 08:00 — Brief review: 5 raised, 3 taken. (1) a gate sharpened; (4) kept: …\n"+
		"- 2026-11-09 08:30 — Brief review (2nd): 1 raised, 1 taken. …\n"+
		"- 2026-11-10 09:00 — Exhale: 4 raised, 2 taken. Folded …; reverted …\n"+
		"- 2026-11-10 09:10 — test-review: 2 raised, 1 taken. …\n"+
		"- 2026-11-10 09:20 — Pre-PR review: 3 raised, 2 taken. Findings declined: (3) …\n"+
		"- 2026-11-10 09:30 — Security review: 0 raised, 0 taken\n"+
		// Later entries that name a step in an old form don't add a run to it,
		// and nor does the recorded security review.
		"- 2026-11-10 09:40 — PR #70 opened. Pre-PR review (casual-observer, test-review): declined (3) …\n"), reviewedReviews...)
	review := newRecord("crew record-security-review", nil)
	review.At, review.Payload = time.Date(2026, 11, 10, 9, 35, 0, 0, time.Local), &SecurityReview{Findings: "No findings."}
	if err := recorded.AddRecords(review); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"2026-11-09 07:00 Brief review ?",
		"2026-11-09 08:00 Brief review 5/3",
		"2026-11-09 08:30 Brief review 1/1",
		"2026-11-10 09:00 Exhale 4/2",
		"2026-11-10 09:10 test-review 2/1",
		"2026-11-10 09:20 Pre-PR review 3/2",
		"2026-11-10 09:30 Security review 0/0",
		// reviewedReviews: every finding raised, the fixed ones taken.
		"2026-11-10 10:00 Automated review 4/1",
		"2026-11-10 11:00 Automated review 2/1",
		"2026-11-10 12:00 Automated review 4/0",
		"2026-11-11 09:00 Automated review 0/0",
	}
	if got := runsText(t, recorded); !slices.Equal(got, want) {
		t.Errorf("ReviewRuns =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	old := learnTask(t, "## Log\n"+
		// The old forms: each counts as a run, of unknown value.
		"- 2026-11-11 08:00 — Plan review: 3 of 4 taken. Rewritten as objective + gates.\n"+
		"- 2026-11-11 08:01 — Plan review 2: (1) Raise, taken: …\n"+
		"- 2026-11-11 08:02 — Brief review (2nd): 5 findings. Taken: (1) …\n"+
		"- 2026-11-11 08:03 — Exhale: folded a repeated line. Skipped: …\n"+
		"- 2026-11-11 08:04 — Specs pass. test-review: no findings. comment-review: cut one sentence.\n"+
		"- 2026-11-11 08:05 — PR #24 opened (draft). Pre-PR review (casual-observer, test-review x2, comment-review): fixed …. test-review: no must/should fix.\n"+
		"- 2026-11-11 08:06 — Branch pushed. test-review x3 (all findings addressed).\n"+
		// Lines that only mention a step aren't runs of it, and the observer
		// ran once however many entries name it.
		"- 2026-11-11 08:07 — Plan review skipped: a one-condition fix.\n"+
		"- 2026-11-11 08:08 — Plan review 3 settled with the user: (1) …\n"+
		"- 2026-11-11 08:09 — Plan review of 057 changed this brief too: …\n"+
		"- 2026-11-11 08:10 — Pre-PR review findings declined: see the entry above. No re-review: …\n")
	want = []string{
		"2026-11-11 08:00 Brief review ?",
		"2026-11-11 08:01 Brief review ?",
		"2026-11-11 08:02 Brief review ?",
		"2026-11-11 08:03 Exhale ?",
		"2026-11-11 08:04 test-review ?",
		"2026-11-11 08:04 comment-review ?",
		"2026-11-11 08:05 Pre-PR review ?",
		"2026-11-11 08:05 test-review ?",
		"2026-11-11 08:05 test-review ?",
		"2026-11-11 08:05 comment-review ?",
		"2026-11-11 08:06 test-review ?",
		"2026-11-11 08:06 test-review ?",
		"2026-11-11 08:06 test-review ?",
	}
	if got := runsText(t, old); !slices.Equal(got, want) {
		t.Errorf("old records: ReviewRuns =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	if got := runsText(t, learnTask(t, sampleTask)); got != nil {
		t.Errorf("a task with no review step: %v", got)
	}
}

// The record each agent file tells its agent to write, as written there, is
// read as a run of its step with the counts it states. Every other record of a
// review step the files ask for would be read as a run of unknown value, so
// there is none.
func TestAgentFilesWriteReviewRecords(t *testing.T) {
	logCommand := regexp.MustCompile("`crew log <task> \"([^\"`]*)\"`")
	for file, steps := range map[string][]string{
		"lead.md":        {stepBriefReview},
		"goal-lead.md":   {stepBriefReview},
		"implementer.md": {stepExhale, stepPrePRReview, stepSecurityReview, "<agent name>"},
	} {
		b, err := os.ReadFile("../../agents/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range logCommand.FindAllStringSubmatch(string(b), -1) {
			msg := strings.NewReplacer("<raised>", "7", "<taken>", "2").Replace(m[1])
			e := logEntry{msg: msg}
			if r, ok := recordedRun(e); ok && r.Raised == 7 && r.Taken == 2 {
				got = append(got, r.Step)
			} else if ok || len(oldRunsIn(e)) > 0 {
				t.Errorf("%s: %q isn't read as 7 raised and 2 taken: %+v", file, m[1], r)
			}
		}
		if !slices.Equal(got, steps) {
			t.Errorf("%s records the steps %q, want %q", file, got, steps)
		}
	}
}

// A security review recorded through crew is a run at its earliest record, as
// crew migrate dates one it moved from ## Evidence at the task's first
// hand-over. Recording it again doesn't add a run, and one typed under
// ## Evidence is none.
func TestReviewRunsTimesTheSecurityReviewByItsFirstRecord(t *testing.T) {
	typed := learnTask(t, "## Evidence\n### Security review\nNo findings.\n\n## Log\n")
	if got := runsText(t, typed); len(got) != 0 {
		t.Errorf("ReviewRuns with a security review typed, not recorded = %q, want none", got)
	}
	task := learnTask(t, "## Log\n")
	for _, at := range []time.Time{time.Date(2026, 11, 12, 9, 0, 0, 0, time.Local), time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)} {
		r := newRecord("crew record-security-review", nil)
		r.At, r.Payload = at, &SecurityReview{Findings: "No findings."}
		if err := task.AddRecords(r); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"2026-11-10 09:00 Security review ?"}
	if got := runsText(t, task); !slices.Equal(got, want) {
		t.Errorf("ReviewRuns = %q, want %q", got, want)
	}
}
