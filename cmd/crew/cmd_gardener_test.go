package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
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
	task := func(st Status, round Round, merged time.Time) Task {
		task := learnTask(t, "---\nstatus: "+string(st)+"\n---\n## Review rounds\n\n## Log\n")
		round.Number = 1
		recordRounds(t, task, testRound{"2026-11-06 11:00", round})
		recordReviews(t, task, testReview{"2026-11-06 10:00", nil, nil})
		recordStatus(t, task, Merged, merged)
		return task
	}
	comment := Round{Comments: []UserComment{convo("5", "rename it")}}
	tasks := []Task{
		task(Merged, comment, at("2026-11-06 12:00").Add(37*time.Second)),                                    // recorded to the second
		task(Merged, comment, at("2026-11-06 16:00")),                                                        // merged in now's minute
		task(Merged, comment, at("2026-11-04 12:00")),                                                        // merged before since
		task(PROpen, comment, at("2026-11-06 12:00")),                                                        // not merged any more
		task(Merged, Round{RedCI: RedCI{Head: "aaa1111", Checks: []string{"test"}}}, at("2026-11-06 13:00")), // no comment after the review
	}
	picked, newest, err := tasksToSort(tasks, at("2026-11-05 00:00"), at("2026-11-06 16:00").Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range picked {
		got = append(got, p.task.Path)
		if len(p.comments) != 1 || p.comments[0].Comment.name() != "comment 5" || p.comments[0].Review.Number != 1 {
			t.Errorf("%s: comments %+v", p.task.Path, p.comments)
		}
	}
	if !slices.Equal(got, []string{tasks[0].Path}) {
		t.Errorf("picked %v, want only %s", got, tasks[0].Path)
	}
	if !newest.Equal(at("2026-11-06 12:00")) {
		t.Errorf("newest = %v, want the minute of the picked task's merge", newest)
	}
	// A minute later, the task merged at 16:00 is picked, and the one merged in
	// the cursor's minute isn't picked again.
	if picked, _, _ := tasksToSort(tasks, at("2026-11-06 12:00"), at("2026-11-06 16:01")); len(picked) != 1 || picked[0].task.Path != tasks[1].Path {
		t.Errorf("a minute later, picked %v", picked)
	}
}

// Before crew migrate, the misses run can't read a merged task's status
// history, its automated reviews or its rounds, which are still only text, so
// it fails without starting the misses agent, and leaves its cursor where it
// was: the next run, after the migration, reads the task and the comment after
// its review.
func TestSortMissesBeforeCrewMigrateLeavesItsCursor(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	task := f.task(t)
	if err := os.WriteFile(task.Path, []byte(mergedBeforeStatusLines), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ledgerFormatPath(task.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	cursor := filepath.Join(p.Dir, "misses.last")
	if err := os.WriteFile(cursor, []byte("2026-10-01T00:00:00Z\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err = f.sortMisses(p, f.repo)
	if want := testTask + ": p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("the misses run before crew migrate = %v, want %q", err, want)
	}
	if b, _ := os.ReadFile(cursor); string(b) != "2026-10-01T00:00:00Z\n" {
		t.Errorf("misses.last = %q, want it left at 2026-10-01T00:00:00Z", b)
	}
	if len(f.fakes.claude.Calls) != 0 {
		t.Errorf("claude ran %v; want no misses agent", f.fakes.claude.Calls)
	}
}

// The misses agent's prompt names crew's worker and brief review instructions,
// since a miss can come from either, and both files are outside the project's
// checkout.
func TestSortMissesNamesCrewsInstructions(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	task := f.task(t, "status: "+string(Merged))
	recordReviews(t, task, testReview{"2026-11-06 10:00", nil, nil})
	recordRounds(t, task, testRound{"2026-11-06 11:00", Round{Number: 1, Comments: []UserComment{convo("5", "rename it")}}})
	recordStatus(t, task, Merged, time.Date(2026, 11, 6, 12, 0, 0, 0, time.Local))
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.Crew, "2026-11-01T00:00:00Z\n", "projects", "p", "misses.last")

	misses := agentAnswering(f.Crew, "sorted")
	if err := f.sortMisses(p, f.repo); err != nil {
		t.Fatal(err)
	}
	run := misses.Started()
	want := "\nCrew's worker instructions: " + f.path("agents/implementer.md") +
		"\nCrew's brief review instructions: " + f.path("agents/brief-reviewer.md") + "\n"
	if len(run) != 1 || run[0].Role != agent.Misses || !strings.Contains(run[0].Prompt, want) {
		t.Errorf("crew asked %+v; want one misses session whose prompt holds %q", run, want)
	}
}

// The gardener runs as its role in the worktree, with crew's home, its
// settings with the project's, and the project's turn limit.
func TestRunAgentStartsTheGardener(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	inALeadsSession(t)
	f.runAgent(p, f.repo, "gardener", "tidying", "Tend the repo.") // the tools' fake claude answers nothing: the fake agent answers

	settings, err := readSettings(f.path("config/gardener-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	call := theCall(t, f.Crew)
	want := []string{"--agent", "gardener", "--add-dir", f.Home, "--permission-mode", "acceptEdits",
		"--permission-prompts", "none", "--max-turns", p.Settings["GARDENER_MAX_TURNS"],
		"--settings", f.sessionSettings(settings, p)}
	if !slices.Equal(call.Args, want) {
		t.Errorf("claude ran with %q; want %q", call.Args, want)
	}
	if call.Dir != f.repo || call.Prompt != "Tend the repo." {
		t.Errorf("the gardener ran in %q, asked %q; want %q, asked to tend the repo", call.Dir, call.Prompt, f.repo)
	}
}

// The gardener's answer goes to a log of its own, which crew tails, and a
// failed session fails the run.
func TestRunAgentKeepsTheAnswerInItsLog(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	agentAnswering(f.Crew, "tidied two files")
	printed := watchTerminal(t)
	if err := f.runAgent(p, f.repo, "gardener", "tidying", "Tend the repo."); err != nil {
		t.Fatal(err)
	}
	logs, _ := filepath.Glob(f.path("logs", "gardener-p-*.log"))
	if len(logs) != 1 {
		t.Fatalf("logs = %v; want one", logs)
	}
	if got, _ := os.ReadFile(logs[0]); string(got) != "tidied two files\n" {
		t.Errorf("log = %q; want the gardener's answer", got)
	}
	if out := printed(); !strings.HasSuffix(out, "\ntidied two files\n") {
		t.Errorf("runAgent printed %q; want the log's tail", out)
	}
}

// A gardener session that exits with a code fails the run, naming it.
func TestRunAgentSaysHowASessionExited(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	f.fakes.claude.CallExit = 3
	said := watchTerminal(t)
	err = f.runAgent(p, f.repo, "gardener", "tidying", "Tend the repo.")
	out := said()
	var exit *exitError
	if !errors.As(err, &exit) || exit.code != 1 {
		t.Errorf("runAgent = %v, want exit 1", err)
	}
	if want := "p: gardener exited with 3; see "; !strings.Contains(out, want) {
		t.Errorf("runAgent said\n%s\nwant it to say %q", out, want)
	}
}

// A gardener session that runs past its limit fails the run, saying it timed
// out rather than that claude didn't start.
func TestRunAgentSaysASessionTimedOut(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	shorten(t, &sessionLimit, 50*time.Millisecond)
	f.fakes.hang("claude", "-p")
	said := watchTerminal(t)
	err = f.runAgent(p, f.repo, "gardener", "tidying", "Tend the repo.")
	out := said()
	var exit *exitError
	if !errors.As(err, &exit) || exit.code != 1 {
		t.Errorf("runAgent = %v, want exit 1", err)
	}
	if want := "p: gardener timed out after 50ms; see "; !strings.Contains(out, want) {
		t.Errorf("runAgent said\n%s\nwant it to say %q", out, want)
	}
}

// The gardener's prompt gives it the most lines a PR may change, which it
// can't read itself, so it keeps each cleanup proposal to one PR's worth.
func TestRunGardenerTellsItTheMostLinesAPRMayChange(t *testing.T) {
	for setting, want := range map[string]string{"": "1000", "MAX_PR_LINES=400": "400", "MAX_PR_LINES=0": "no limit"} {
		f := newTestCrew(t, "git")
		writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
		if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if setting != "" {
			f.setting(t, setting)
		}
		p, err := f.loadProject("p")
		if err != nil {
			t.Fatal(err)
		}
		gardener := agentAnswering(f.Crew, "tidied")
		if err := f.runGardener(p, f.repo); err != nil {
			t.Fatal(err)
		}
		run := gardener.Started()
		if len(run) != 1 || !strings.Contains(run[0].Prompt, "\nMost lines a PR may change: "+want+"\n") {
			t.Errorf("with %q, crew asked %+v; want its prompt to give the most lines a PR may change as %s", setting, run, want)
		}
	}
}

// A first run that finds no commits in GARDENER_LOOKBACK and no open proposal
// starts no session, but records where it stopped, so a later run reads from
// there, however long the gap.
func TestRunGardenerRecordsWhereAQuietFirstRunStopped(t *testing.T) {
	f := newTestCrew(t, "git")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	// A lookback that every commit is older than.
	p.Settings["GARDENER_LOOKBACK"] = "tomorrow"
	head := gitRepo{t, f.repo}.git("rev-parse", "HEAD")

	if err := f.runGardener(p, f.repo); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f.path("projects", "p", "gardener.last")); string(b) != head+"\n" {
		t.Errorf("gardener.last holds %q after a quiet first run, want %s", b, head)
	}
}

// With no commits since its last run, the gardener still runs while a
// proposal is open, for the proposals, and its prompt says there's no range to
// review. With none open, there's nothing for it to do, and no session starts.
func TestRunGardenerWithNoNewCommits(t *testing.T) {
	for _, status := range []string{"open", "rejected"} {
		f := newTestCrew(t, "git")
		writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
		if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
			t.Fatal(err)
		}
		p, err := f.loadProject("p")
		if err != nil {
			t.Fatal(err)
		}
		head := gitRepo{t, f.repo}.git("rev-parse", "HEAD")
		writeFile(t, f.Crew, head+"\n", "projects", "p", "gardener.last")
		proposal(t, f, "2026-11-20-tidy", "status: "+status)

		gardener := agentAnswering(f.Crew, "tidied")
		printed := watchTerminal(t)
		err = f.runGardener(p, f.repo)
		out := printed()
		if err != nil {
			t.Fatal(err)
		}
		run := gardener.Started()
		if status == "rejected" {
			if want := "p: no new commits and no open proposals\n"; out != want || len(run) != 0 {
				t.Errorf("with no proposal open, crew gardener printed %q and asked %+v; want %q and no session", out, run, want)
			}
			continue
		}
		if want := "p: no new commits; reading the proposals — log: "; !strings.HasPrefix(out, want) {
			t.Errorf("crew gardener printed %q, want it to start %q", out, want)
		}
		if len(run) != 1 || run[0].Role != agent.Gardener || !strings.Contains(run[0].Prompt, "\nCommit range to review: none: no new commits since the last run\n") {
			t.Errorf("crew asked %+v; want one gardener session, told there's no range to review", run)
		}
	}
}
