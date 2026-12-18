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
	if len(f.fakes.claude.Prints) != 0 {
		t.Errorf("claude ran %q; want no misses agent", f.fakes.claude.Prints)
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

	if err := f.sortMisses(p, f.repo); err != nil {
		t.Fatal(err)
	}
	run := f.fakes.claude.Prints
	want := "\nCrew's worker instructions: " + f.path("agents/implementer.md") +
		"\nCrew's brief review instructions: " + f.path("agents/brief-reviewer.md") + "\n"
	if len(run) != 1 || !strings.Contains(run[0][len(run[0])-1], want) {
		t.Errorf("claude ran %q; want one misses session whose prompt holds %q", run, want)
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

	f.fakes.claude.PrintExit = 3
	if err := f.runAgent(p, f.repo, "gardener", "tidying", "Tend the repo."); err == nil {
		t.Error("a session that exited 3 didn't fail the run")
	}
}

// The gardener runs once, in the directory it's given, with its profile, its
// settings and its limits, and the prompt last.
func TestRunAgentRunsTheGardenerInItsDirectoryWithItsFlags(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runAgent(p, f.repo, "gardener", "tidying", "Tend the repo."); err != nil {
		t.Fatal(err)
	}
	settings, err := readSettings(f.path("config/gardener-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-p", "--add-dir", f.Home, "--agent", "gardener", "--permission-mode", "acceptEdits",
		"--permission-prompts", "none", "--max-turns", p.Settings["GARDENER_MAX_TURNS"],
		"--settings", f.sessionSettings(settings, p), "Tend the repo."}
	if run := f.fakes.claude.Prints; len(run) != 1 || !slices.Equal(run[0], want) {
		t.Errorf("claude ran %q; want one gardener session with %q", run, want)
	}
	if got := f.fakes.claude.PrintDirs[0]; got != f.repo {
		t.Errorf("the gardener ran in %q, want %q", got, f.repo)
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
		if err := f.runGardener(p, f.repo); err != nil {
			t.Fatal(err)
		}
		run := f.fakes.claude.Prints
		if len(run) != 1 || !strings.Contains(run[0][len(run[0])-1], "\nMost lines a PR may change: "+want+"\n") {
			t.Errorf("with %q, the gardener ran %q; want its prompt to give the most lines a PR may change as %s", setting, run, want)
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

		printed := watchTerminal(t)
		err = f.runGardener(p, f.repo)
		out := printed()
		if err != nil {
			t.Fatal(err)
		}
		run := f.fakes.claude.Prints
		if status == "rejected" {
			if want := "p: no new commits and no open proposals\n"; out != want || len(run) != 0 {
				t.Errorf("with no proposal open, crew gardener printed %q and claude ran %q; want %q and no session", out, run, want)
			}
			continue
		}
		if want := "p: no new commits; reading the proposals — log: "; !strings.HasPrefix(out, want) {
			t.Errorf("crew gardener printed %q, want it to start %q", out, want)
		}
		if len(run) != 1 || flagValue(run[0], "--agent") != "gardener" || !strings.Contains(run[0][len(run[0])-1], "\nCommit range to review: none: no new commits since the last run\n") {
			t.Errorf("claude ran %q; want one gardener session, told there's no range to review", run)
		}
	}
}

// crew gardener --all asks each project's gardener with that project's own
// options: its turn limit, its CREW_PROJECT, its checkout, and the hour's limit.
func TestGardenerAllAsksEachProjectWithItsOwnOptions(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	writeFile(t, f.Crew, "REPO="+f.repo+"\nWORK_ROOT="+f.work+"\nDEFAULT_BRANCH=main\nWORKTREE_TOOL=git\nGARDENER_MAX_TURNS=7\n", "projects", "q", "project.env")
	f.fakes.claude.PrintSays = "tidied\n"

	if _, err := runCrew(t, f.Crew, "gardener", "--all"); err != nil {
		t.Fatal(err)
	}
	settings, err := readSettings(f.path("config/gardener-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	run := f.fakes.claude
	if len(run.Prints) != 2 {
		t.Fatalf("claude ran %q; want one gardener call for each project", run.Prints)
	}
	for i, name := range []string{"p", "q"} {
		p, err := f.loadProject(name)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"-p", "--add-dir", f.Home, "--agent", "gardener", "--permission-mode", "acceptEdits",
			"--permission-prompts", "none", "--max-turns", map[string]string{"p": "400", "q": "7"}[name],
			"--settings", f.sessionSettings(settings, p)}
		if args := run.Prints[i]; !slices.Equal(args[:len(args)-1], want) {
			t.Errorf("%s's gardener ran with %q, want %q", name, args[:len(args)-1], want)
		}
		if dir := run.PrintDirs[i]; dir != gardenerCheckout(p) {
			t.Errorf("%s's gardener ran in %q, want its checkout, %q", name, dir, gardenerCheckout(p))
		}
		if env := run.PrintEnvs[i]; !slices.Equal(env, f.claudeEnv(os.Environ())) {
			t.Errorf("%s's gardener ran with the environment %q, want claude's, %q", name, env, f.claudeEnv(os.Environ()))
		}
		if l := run.PrintLimits[i]; l != sessionLimit {
			t.Errorf("%s's gardener ran with the limit %+v, want the hour's, %+v", name, l, sessionLimit)
		}
	}
}

// A gardener run writes what its agent said to a log of its own, and prints the
// log's tail. A run that answers moves gardener.last on; one that fails leaves
// it, warns how the agent ended and fails the run.
func TestRunGardenerReportsHowItsAgentEnded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		says  string
		exit  int
		hangs bool
		log   string
		warns string // after "p: gardener "
		moves bool
	}{
		{name: "an answer", says: "tidied two files\n", log: "tidied two files\n", moves: true},
		{name: "an exit", says: "Error: Reached max turns (400)\n", exit: 3, log: "Error: Reached max turns (400)\n", warns: "exited with 3"},
		{name: "past its limit", hangs: true, log: "", warns: "timed out after 50ms"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
			if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
				t.Fatal(err)
			}
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			cursor := filepath.Join(p.Dir, "gardener.last")
			writeFile(t, f.Crew, "\n", "projects", "p", "gardener.last")
			f.fakes.claude.PrintSays, f.fakes.claude.PrintExit = tc.says, tc.exit
			if tc.hangs {
				shorten(t, &sessionLimit, 50*time.Millisecond)
				f.fakes.hang("claude", "-p")
			}

			printed := watchTerminal(t)
			err = f.runGardener(p, f.repo)
			out := printed()

			logs, _ := filepath.Glob(f.path("logs", "gardener-p-*.log"))
			if len(logs) != 1 {
				t.Fatalf("logs = %v; want one", logs)
			}
			if got, _ := os.ReadFile(logs[0]); string(got) != tc.log {
				t.Errorf("the log holds %q, want %q", got, tc.log)
			}
			if !strings.Contains(out, " — log: "+logs[0]+"\n"+tc.log) {
				t.Errorf("crew gardener printed\n%s\nwant the log's tail after where the log is", out)
			}
			b, _ := os.ReadFile(cursor)
			if moved := string(b) != "\n"; moved != tc.moves {
				t.Errorf("gardener.last holds %q; want it moved on: %t", b, tc.moves)
			}
			var exit *exitError
			if tc.warns == "" {
				if err != nil {
					t.Errorf("runGardener = %v, want the run to pass", err)
				}
				return
			}
			if !errors.As(err, &exit) || exit.code != 1 {
				t.Errorf("runGardener = %v, want exit 1", err)
			}
			if want := "p: gardener " + tc.warns + "; see " + logs[0] + "\n"; !strings.HasSuffix(out, want) {
				t.Errorf("crew gardener printed\n%s\nwant it to end %q", out, want)
			}
		})
	}
}
