package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestTasksToSort(t *testing.T) {
	at := func(s string) time.Time {
		tm, err := time.ParseInLocation(logTime, s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	// A task with status st, an automated review at 10:00 and a round at 11:00
	// holding round, merged at merged.
	task := func(st Status, round, merged string) Task {
		return Task{docWith(t, "---\nstatus: "+string(st)+"\n---\n"+
			"## Automated reviews\n### Automated review 1 — 2026-11-06 10:00\n- Reviewers: Claude reviewer\nNo findings.\n\n"+
			"## Review rounds\n### Round 1 — 2026-11-06 11:00 (PR #3)\n"+round+"\n\n"+
			"## Log\n- "+merged+" — status → merged\n")}
	}
	comment := "**Conversation comments**\n- [x] comment 5 — [link](u5)\n  > rename it"
	tasks := []Task{
		task(Merged, comment, "2026-11-06 12:00"),
		task(Merged, comment, "2026-11-06 16:00"),                            // merged in now's minute
		task(Merged, comment, "2026-11-04 12:00"),                            // merged before since
		task(PROpen, comment, "2026-11-06 12:00"),                            // not merged any more
		task(Merged, "- [x] CI failed on aaa1111: test", "2026-11-06 13:00"), // no comment after the review
	}
	picked, newest := tasksToSort(tasks, at("2026-11-05 00:00"), at("2026-11-06 16:00").Add(30*time.Second))
	var got []string
	for _, p := range picked {
		got = append(got, p.task.Path)
		if len(p.comments) != 1 || p.comments[0].Comment.Item != "comment 5 — [link](u5)" || p.comments[0].Review.Number != 1 {
			t.Errorf("%s: comments %+v", p.task.Path, p.comments)
		}
	}
	if !slices.Equal(got, []string{tasks[0].Path}) {
		t.Errorf("picked %v, want only %s", got, tasks[0].Path)
	}
	if !newest.Equal(at("2026-11-06 12:00")) {
		t.Errorf("newest = %v, want the picked task's merge time", newest)
	}
	// A minute later, the task merged at 16:00 is picked.
	if picked, _ := tasksToSort(tasks, at("2026-11-06 12:00"), at("2026-11-06 16:01")); len(picked) != 1 || picked[0].task.Path != tasks[1].Path {
		t.Errorf("a minute later, picked %v", picked)
	}
}

// The gardener's claude session writes its output to a log of its own, which
// crew tails, and a failed session fails the run.
func TestRunAgentKeepsTheSessionsOutputInItsLog(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	f.fakes.claude.PrintSays = "tidied two files\n"
	if err := f.runAgent(p, f.repo, "gardener", "tidying", "Tend the repo."); err != nil {
		t.Fatal(err)
	}
	logs, _ := filepath.Glob(f.path("logs", "gardener-p-*.log"))
	if len(logs) != 1 {
		t.Fatalf("logs = %v; want one", logs)
	}
	if got, _ := os.ReadFile(logs[0]); string(got) != "tidied two files\n" {
		t.Errorf("log = %q; want what the session printed", got)
	}
	run := f.fakes.claude.Prints
	if len(run) != 1 || flagValue(run[0], "--agent") != "gardener" || run[0][len(run[0])-1] != "Tend the repo." {
		t.Errorf("claude ran %q; want one gardener session given the prompt", run)
	}

	f.fakes.claude.PrintExit = 3
	if err := f.runAgent(p, f.repo, "gardener", "tidying", "Tend the repo."); err == nil {
		t.Error("a session that exited 3 didn't fail the run")
	}
}
