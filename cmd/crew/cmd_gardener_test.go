package main

import (
	"encoding/json"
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
	if len(f.fakes.claude.Prints) != 0 {
		t.Errorf("claude ran %q; want no misses agent", f.fakes.claude.Prints)
	}
}

// The misses agent's prompt names crew's worker and brief review instructions,
// since a miss can come from either, and both files are outside the project's
// checkout. It runs with the gardener's options, as the misses agent.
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
	f.fakes.claude.StreamSays = turnEnds("sorted one comment")

	if err := f.sortMisses(p, f.repo); err != nil {
		t.Fatal(err)
	}
	if run := f.fakes.claude.Prints; len(run) != 1 {
		t.Fatalf("claude ran %q; want one misses call", run)
	}
	want := "\nCrew's worker instructions: " + f.path("agents/implementer.md") +
		"\nCrew's brief review instructions: " + f.path("agents/brief-reviewer.md") + "\n"
	if got := f.fakes.claude.prompt(t); !strings.Contains(got, want) {
		t.Errorf("the misses agent was asked %q; want a prompt that holds %q", got, want)
	}
	wantTendingCall(t, f, p, agent.Misses, f.fakes.claude.Prints[0], "400")
}

// wantTendingCall fails t unless args are what claude runs the gardener's or
// the misses agent's call for project p with: as role, with a session of its
// own, allowed crew's home, and with the gardener's settings and turns.
func wantTendingCall(t *testing.T, f testCrew, p *Project, role agent.Role, args []string, turns string) {
	t.Helper()
	settings, err := readSettings(f.path("config/gardener-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--replay-user-messages", "--forward-subagent-text", "--session-id", flagValue(args, "--session-id"),
		"--agent", string(role), "--add-dir", f.Home, "--permission-mode", "acceptEdits",
		"--permission-prompts", "none", "--settings", f.sessionSettings(settings, p), "--max-turns", turns}
	if !slices.Equal(args, want) {
		t.Errorf("%s's %s ran with %q, want %q", p.Name, role, args, want)
	}
	if flagValue(args, "--session-id") == "" {
		t.Errorf("%s's %s has no session of its own", p.Name, role)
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
		f.fakes.claude.StreamSays = turnEnds("tidied")
		if err := f.runGardener(p, f.repo); err != nil {
			t.Fatal(err)
		}
		if got := f.fakes.claude.prompt(t); !strings.Contains(got, "\nMost lines a PR may change: "+want+"\n") {
			t.Errorf("with %q, the gardener was asked %q; want its prompt to give the most lines a PR may change as %s", setting, got, want)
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
		f.fakes.claude.StreamSays = turnEnds("read the proposals")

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
		if len(run) != 1 || flagValue(run[0], "--agent") != "gardener" {
			t.Errorf("claude ran %q; want one gardener call", run)
		}
		if got, want := f.fakes.claude.prompt(t), "\nCommit range to review: none: no new commits since the last run\n"; !strings.Contains(got, want) {
			t.Errorf("the gardener was asked %q; want it told there's no range to review", got)
		}
	}
}

// crew gardener --all asks each project's gardener with that project's own
// options: its turn limit, its CREW_PROJECT, its checkout, and the hour's
// limit. The call's environment is claude's for crew, with what the agent
// interface and the call's group add.
func TestGardenerAllAsksEachProjectWithItsOwnOptions(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	writeFile(t, f.Crew, "REPO="+f.repo+"\nWORK_ROOT="+f.work+"\nDEFAULT_BRANCH=main\nWORKTREE_TOOL=git\nGARDENER_MAX_TURNS=7\n", "projects", "q", "project.env")
	f.fakes.claude.StreamSays = turnEnds("tidied")

	if _, err := runCrew(t, f.Crew, "gardener", "--all"); err != nil {
		t.Fatal(err)
	}
	run := f.fakes.claude
	if len(run.Prints) != 2 {
		t.Fatalf("claude ran %q; want one gardener call for each project", run.Prints)
	}
	added := []string{"CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS", "BASH_MAX_TIMEOUT_MS", "CREW_CALL", "XDG_RUNTIME_DIR"}
	for i, name := range []string{"p", "q"} {
		p, err := f.loadProject(name)
		if err != nil {
			t.Fatal(err)
		}
		wantTendingCall(t, f, p, agent.Gardener, run.Prints[i], map[string]string{"p": "400", "q": "7"}[name])
		if dir := run.PrintDirs[i]; dir != gardenerCheckout(p) {
			t.Errorf("%s's gardener ran in %q, want its checkout, %q", name, dir, gardenerCheckout(p))
		}
		env, want := envWithout(run.PrintEnvs[i], added...), envWithout(f.claudeEnv(os.Environ()), added...)
		if !slices.Equal(env, want) {
			t.Errorf("%s's gardener ran with the environment %q, want claude's, %q", name, env, want)
		}
		if l := run.PrintLimits[i]; l != (limit{after: time.Hour, endsWithCrew: true}) {
			t.Errorf("%s's gardener ran with the limit %+v, want the hour's, ending with crew", name, l)
		}
	}
}

// A GARDENER_MAX_TURNS that isn't a number of turns stops the run before its
// call starts, so it never runs with no turn limit, and leaves gardener.last
// where it was.
func TestRunGardenerRefusesATurnLimitThatIsntOne(t *testing.T) {
	for setting, want := range map[string]string{
		"GARDENER_MAX_TURNS=":    "GARDENER_MAX_TURNS must be a whole number, not ''",
		"GARDENER_MAX_TURNS=0":   "GARDENER_MAX_TURNS must be 1 or more, not 0",
		"GARDENER_MAX_TURNS=abc": "GARDENER_MAX_TURNS must be a whole number, not 'abc'",
	} {
		t.Run(setting, func(t *testing.T) {
			f := newTestCrew(t, "git")
			writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
			if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
				t.Fatal(err)
			}
			f.setting(t, setting)
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, f.Crew, "\n", "projects", "p", "gardener.last")

			printed := watchTerminal(t)
			err = f.runGardener(p, f.repo)
			out := printed()
			if !strings.Contains(out, "p: gardener failed: "+want+"; see ") {
				t.Errorf("crew gardener printed\n%s\nwant it to say %q", out, want)
			}
			if err == nil || len(f.fakes.claude.Prints) != 0 {
				t.Errorf("runGardener = %v and claude ran %q; want it to fail before any call", err, f.fakes.claude.Prints)
			}
			if b, _ := os.ReadFile(f.path("projects", "p", "gardener.last")); string(b) != "\n" {
				t.Errorf("gardener.last holds %q, want it left as it was", b)
			}
		})
	}
}

// turnEnds is the line with which Claude Code ends a turn that answers.
func turnEnds(answer string) string {
	return resultLine(map[string]any{"subtype": "success", "num_turns": 1, "terminal_reason": "completed", "result": answer})
}

// turnFails is the line with which Claude Code ends a turn that failed, for
// reason.
func turnFails(reason string) string {
	return resultLine(map[string]any{"subtype": "error_max_turns", "is_error": true, "num_turns": 400, "terminal_reason": "max_turns", "errors": []string{reason}})
}

func resultLine(fields map[string]any) string {
	fields["type"], fields["session_id"] = "result", "s1"
	b, _ := json.Marshal(fields)
	return string(b) + "\n"
}

// A gardener run writes what's said about its agent's call, as it's said, and
// the agent's answer, or why there's none, to a log of its own, and prints the
// log's tail. A run that answers moves gardener.last on; one that fails leaves
// it, warns how the agent ended and fails the run.
func TestRunGardenerReportsHowItsAgentEnded(t *testing.T) {
	for _, tc := range []struct {
		name      string
		says      string
		dies      bool
		exit      int
		wontStart error
		hangs     bool
		log       string
		warns     string // after "p: gardener "
	}{
		{name: "an answer", says: turnEnds("tidied two files"), log: "tidied two files\n"},
		{name: "an answer and a warning",
			says: "Warning: your sign-in ends soon\n" + turnEnds("tidied two files"),
			log:  "Warning: your sign-in ends soon\ntidied two files\n"},
		{name: "a failed turn", says: turnFails("Reached maximum number of turns (400)"), exit: 1,
			log:   "Reached maximum number of turns (400)\nexit status 1\n",
			warns: "exited with 1"},
		{name: "a claude that dies mid-turn", says: "Error: out of memory\n", dies: true, exit: 1,
			log:   "Error: out of memory\nthe call exited before its turn ended\nexit status 1\n",
			warns: "exited with 1"},
		{name: "a claude that exits mid-turn, saying nothing",
			log:   "the call exited before its turn ended\n",
			warns: "failed: the call exited before its turn ended"},
		{name: "a claude that never starts", wontStart: errors.New(`exec: "systemd-run": executable file not found in $PATH`),
			log:   "exec: \"systemd-run\": executable file not found in $PATH\n",
			warns: `failed: exec: "systemd-run": executable file not found in $PATH`},
		{name: "a scope systemd-run can't make", says: "Failed to start transient scope unit: Access denied\n", dies: true, exit: 1,
			log:   "Failed to start transient scope unit: Access denied\nthe call exited before its turn ended\nexit status 1\n",
			warns: "exited with 1"},
		{name: "a call past its limit", says: "Still tidying\n", hangs: true,
			log:   "Still tidying\nthe call exited before its turn ended\ntimed out after 50ms\n",
			warns: "timed out after 50ms"},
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
			c := &f.fakes.claude
			c.StreamSays, c.StreamDies, c.PrintExit, c.StreamWontStart = tc.says, tc.dies, tc.exit, tc.wontStart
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
			if moved := string(b) != "\n"; moved != (tc.warns == "") {
				t.Errorf("gardener.last holds %q; want it moved on: %t", b, tc.warns == "")
			}
			if tc.warns == "" {
				if err != nil {
					t.Errorf("runGardener = %v, want the run to pass", err)
				}
				return
			}
			var exit *exitError
			if !errors.As(err, &exit) || exit.code != 1 {
				t.Errorf("runGardener = %v, want exit 1", err)
			}
			if want := "p: gardener " + tc.warns + "; see " + logs[0] + "\n"; !strings.HasSuffix(out, want) {
				t.Errorf("crew gardener printed\n%s\nwant it to end %q", out, want)
			}
		})
	}
}

// What's said about the gardener's call reaches its log while the call runs,
// not only once it has ended.
func TestRunGardenerLogsWhatsSaidAsItsSaid(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	if err := os.MkdirAll(f.path("logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	f.fakes.claude.StreamSays = "Still tidying\n"
	f.fakes.hang("claude", "-p")
	shorten(t, &sessionLimit, time.Second) // then the call is ended
	watchTerminal(t)
	ended := make(chan error, 1)
	go func() { ended <- f.runAgent(p, f.repo, agent.Gardener, "tidying", "Tend the repo.") }()

	for deadline := time.Now().Add(sessionLimit.after); ; time.Sleep(10 * time.Millisecond) {
		logs, _ := filepath.Glob(f.path("logs", "gardener-p-*.log"))
		if len(logs) == 1 {
			if b, _ := os.ReadFile(logs[0]); string(b) == "Still tidying\n" {
				break
			}
		}
		select {
		case <-ended:
			t.Fatal("the call ended before its log held what it said")
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the log never held what the call said")
		}
	}
	<-ended
}
