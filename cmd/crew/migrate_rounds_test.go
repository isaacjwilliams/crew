package main

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Rounds of every kind crew wrote before it recorded them, as text alone:
// round 1 holds the user's comments of each kind, quoted over several lines,
// with a blank line, and lines that look like a round's own, among them;
// round 2 only red CI, which the worker found the branch didn't cause; round 3
// only a conflict; round 4 a request for another automated review, and the
// comment that made it; round 5 the request crew review makes; and round 6
// comments as crew feedback --all wrote them, with their authors, and a line
// typed by hand.
const roundsBeforeRecords = "### Round 1 — 2026-10-02 09:15 (PR #7)\n\n" +
	"**Review summaries**\n- [x] review 501 (changes_requested)\n  > Please split this.\n  >\n  > Two concerns here.\n\n" +
	"**Inline comments**\n- [x] `cmd/a.go:12` — comment 502 — [link](u502)\n  > Rename `f`.\n  > It says nothing.\n" +
	"- [x] `cmd/b.go:?` — comment 503 (in thread 502) — [link](u503)\n  > Same here.\n\n" +
	"**Conversation comments**\n- [x] comment 504 — [link](u504)\n  > Keep the cutover dates.\n  > ### Round 99 — 2026-10-02 09:15 (PR #7)\n  > - [ ] CI failed on 9999999: quoted\n\n" +
	"### Round 2 — 2026-10-02 11:40 (PR #7)\n\n- [x] CI failed on aaa1111: test, lint (the branch didn't cause it)\n\n" +
	"### Round 3 — 2026-10-03 08:05 (PR #7)\n\n- [x] Conflicts with main at bbb2222\n\n" +
	"### Round 4 — 2026-10-03 10:30 (PR #7)\n\n**Conversation comments**\n- [x] comment 505 — [link](u505)\n  > crew review\n\n" +
	"- [x] Automated review requested (comment 505)\n\n" +
	"### Round 5 — 2026-10-04 14:00 (PR #7)\n\n- [ ] Automated review requested (crew review)\n\n" +
	"### Round 6 — 2026-10-05 09:00 (PR #7)\n\nAnswered on the PR first.\n\n" +
	"**Review summaries**\n- [x] review 506 (commented) — @copilot-pull-request-reviewer[bot]\n  > Copilot reviewed 3 files.\n\n" +
	"**Inline comments**\n- [x] `web/home.js:80` — comment 507 — [link](u507) — @Copilot\n  > Jumps on load.\n\n"

// recordedRound records a round as crew feedback, crew ci-fix, crew catch-up
// or crew review does, by, at the time given (to the minute or the second),
// and writes its text.
func recordedRound(t *testing.T, task Task, by, at string, round Round) {
	t.Helper()
	records, err := task.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	r := newRecord(by, records)
	r.At, r.Payload = localTime(t, at), &round
	if err := task.AddRecords(r); err != nil {
		t.Fatal(err)
	}
	if err := task.AppendToSection("## Review rounds", round.text(r.At)); err != nil {
		t.Fatal(err)
	}
	if err := task.Set("review_rounds", fmt.Sprint(round.Number)); err != nil {
		t.Fatal(err)
	}
}

// roundFacts is what each of the task's round records holds, and each
// comment's case for crew review-eval.
func roundFacts(t *testing.T, task Task) []string {
	t.Helper()
	records, err := task.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	var facts []string
	for _, r := range records {
		round := r.Round()
		if round == nil {
			continue
		}
		facts = append(facts, fmt.Sprintf("round %d at %s by %s, PR #%s: feedback %v, red CI on %q %q, conflict with %q at %q, review requests %q",
			round.Number, r.At.Local().Format(logTime), r.By, round.PR, round.Feedback(), round.RedCI.Head, round.RedCI.Checks, round.Conflict.Base, round.Conflict.At, round.ReviewRequests))
		for _, cm := range round.Comments {
			facts = append(facts, fmt.Sprintf("  %s/round-%d/%s: %s %q", task.ID(), round.Number, strings.Replace(cm.name(), " ", "-", 1), cm.item(), cm.Text))
		}
	}
	return facts
}

// crew migrate records each round crew wrote before it recorded them, once,
// read in the format crew wrote it, and leaves the rounds crew recorded as it
// wrote them, and the task file, as they are.
func TestMigrateRoundsOfEveryKind(t *testing.T) {
	task := learnTask(t, "---\nreview_rounds: 6\n---\n# A\n\n## Review rounds\n"+roundsBeforeRecords+"## Log\n- x\n")
	recordedRound(t, task, "crew feedback", "2026-11-20 10:00", Round{Number: 7, PR: "7", Comments: []PRComment{
		{Kind: inlineComment, ID: "508", Path: "cmd/a.go", Line: 14, Thread: "502", URL: "u508", Text: "Better.\n\nThanks."},
	}})
	recordedRound(t, task, "crew ci-fix", "2026-11-20 11:00", Round{Number: 8, PR: "7", RedCI: RedCI{Head: "ccc3333", Checks: []string{"e2e"}}})
	before, err := os.ReadFile(task.Path)
	if err != nil {
		t.Fatal(err)
	}

	recorded, cantRecord, err := migrateRounds(task)
	if recorded != 6 || cantRecord != nil || err != nil {
		t.Fatalf("migrateRounds = %d, %q, %v; want 6 rounds recorded", recorded, cantRecord, err)
	}
	want := []string{
		`round 7 at 2026-11-20 10:00 by crew feedback, PR #7: feedback true, red CI on "" [], conflict with "" at "", review requests []`,
		"  001-a/round-7/comment-508: `cmd/a.go:14` — comment 508 (in thread 502) — [link](u508) \"Better.\\n\\nThanks.\"",
		`round 8 at 2026-11-20 11:00 by crew ci-fix, PR #7: feedback false, red CI on "ccc3333" ["e2e"], conflict with "" at "", review requests []`,
		`round 1 at 2026-10-02 09:15 by crew migrate, PR #7: feedback true, red CI on "" [], conflict with "" at "", review requests []`,
		`  001-a/round-1/review-501: review 501 (changes_requested) "Please split this.\n\nTwo concerns here."`,
		"  001-a/round-1/comment-502: `cmd/a.go:12` — comment 502 — [link](u502) \"Rename `f`.\\nIt says nothing.\"",
		"  001-a/round-1/comment-503: `cmd/b.go:?` — comment 503 (in thread 502) — [link](u503) \"Same here.\"",
		`  001-a/round-1/comment-504: comment 504 — [link](u504) "Keep the cutover dates.\n### Round 99 — 2026-10-02 09:15 (PR #7)\n- [ ] CI failed on 9999999: quoted"`,
		`round 2 at 2026-10-02 11:40 by crew migrate, PR #7: feedback false, red CI on "aaa1111" ["test" "lint"], conflict with "" at "", review requests []`,
		`round 3 at 2026-10-03 08:05 by crew migrate, PR #7: feedback false, red CI on "" [], conflict with "main" at "bbb2222", review requests []`,
		`round 4 at 2026-10-03 10:30 by crew migrate, PR #7: feedback true, red CI on "" [], conflict with "" at "", review requests ["comment 505"]`,
		`  001-a/round-4/comment-505: comment 505 — [link](u505) "crew review"`,
		`round 5 at 2026-10-04 14:00 by crew migrate, PR #7: feedback true, red CI on "" [], conflict with "" at "", review requests ["crew review"]`,
		`round 6 at 2026-10-05 09:00 by crew migrate, PR #7: feedback true, red CI on "" [], conflict with "" at "", review requests []`,
		`  001-a/round-6/review-506: review 506 (commented) "Copilot reviewed 3 files."`,
		"  001-a/round-6/comment-507: `web/home.js:80` — comment 507 — [link](u507) \"Jumps on load.\"",
	}
	if got := roundFacts(t, task); !slices.Equal(got, want) {
		t.Errorf("the round records hold\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Rounds 1, 4, 5, 6 and 7 hold the user's feedback.
	if feedback := holding(t, task, (*Round).Feedback); feedback != 5 {
		t.Errorf("%d rounds' records hold feedback; want 5", feedback)
	}
	if after, _ := os.ReadFile(task.Path); string(after) != string(before) {
		t.Errorf("the migration changed the task file:\n%s", after)
	}
	if again, cantRecord, err := migrateRounds(task); again != 0 || cantRecord != nil || err != nil {
		t.Errorf("a second run = %d, %q, %v; want nothing recorded", again, cantRecord, err)
	}
}

// Each way a round can be one crew can't record: the user is told the round
// and what's wrong with it, and the task gets no round records, so it can be
// fixed and migrated whole.
func TestMigrateRoundsNamesWhatItCantRecord(t *testing.T) {
	const ci = "- [ ] CI failed on aaa1111: test\n"
	for rounds, want := range map[string][]string{
		"### Round 1 — yesterday\n" + ci: {
			`can't read the heading "### Round 1 — yesterday": write it as '### Round N — YYYY-MM-DD HH:MM (PR #N)'`},
		"### Round 1 — 2026-13-40 09:00 (PR #7)\n" + ci: {
			`can't read the time in the heading "### Round 1 — 2026-13-40 09:00 (PR #7)": parsing time "2026-13-40 09:00": month out of range`},
		"### Round 1 — 2026-10-02 09:00 (PR #7)\n- [ ] comment 5 by me\n  > Hi.\n" + ci: {
			`round 1: can't read the comment "comment 5 by me"`},
		"### Round 1 — 2026-10-02 09:00 (PR #7)\n" + ci + ci: {
			"round 1 reports red CI twice"},
		"### Round 1 — 2026-10-02 09:00 (PR #7)\n- [ ] Conflicts with main at a1\n- [ ] Conflicts with main at b2\n": {
			"round 1 reports a conflict twice"},
		"### Round 1 — 2026-10-02 09:00 (PR #7)\n- [ ] CI failed on aaa1111\n": {
			"round 1: a round's red CI needs its head and its checks"},
		"### Round 1 — 2026-10-02 09:00 (PR #7)\nNothing crew wrote.\n": {
			"round 1: a round holds comments, review requests, red CI or a conflict"},
		"### Round 1 — 2026-10-02 09:00 (PR #7)\n" + ci + "### Round 1 — 2026-10-02 10:00 (PR #7)\n" + ci: {
			"round 1 comes twice"},
		"### Round 1 — 2026-10-02 09:00 (PR #7)\n" + ci + "### Round 3 — 2026-10-02 10:00 (PR #7)\n" + ci: {
			"round 3 is past review_rounds (2)"},
	} {
		task := learnTask(t, "---\nreview_rounds: 2\n---\n# A\n\n## Review rounds\n"+rounds+"\n## Log\n- x\n")
		recorded, cantRecord, err := migrateRounds(task)
		if recorded != 0 || !slices.Equal(cantRecord, want) || err != nil {
			t.Errorf("migrateRounds on\n%s= %d, %q, %v; want nothing recorded, and %q", rounds, recorded, cantRecord, err, want)
		}
		if _, err := os.Stat(task.RecordsPath()); err == nil {
			t.Errorf("migrateRounds on\n%srecorded something", rounds)
		}
	}
}

// migrateTask is a task in the project that crew wrote rounds for before it
// recorded them, as text alone, at the ledger format before them, with the
// crew's task template, which crew migrate reads.
func migrateTask(t *testing.T, c *Crew, project, id, rounds string, n int) Task {
	t.Helper()
	copyTemplate(t, c)
	task := reportTask(t, c, project, id, false, fmt.Sprintf("review_rounds: %d", n))
	if err := task.InsertBefore("## Log", "## Review rounds\n"+rounds+"\n"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, c, "10\n", "projects", project, "ledger-format")
	return task
}

// recordedOnce fails the test unless each of the task's rounds 1 to n has one
// round record, and the records it held before still stand.
func recordedOnce(t *testing.T, task Task, n int, before []Record) {
	t.Helper()
	records, err := task.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	var numbers, want []int
	for _, r := range records {
		if r.Round() != nil {
			numbers = append(numbers, r.Round().Number)
		}
	}
	slices.Sort(numbers)
	for i := 1; i <= n; i++ {
		want = append(want, i)
	}
	if !slices.Equal(numbers, want) {
		t.Errorf("%s: rounds %v are recorded, want %v, each once", task.ID(), numbers, want)
	}
	if len(records) < len(before) || !slices.EqualFunc(records[:len(before)], before, func(a, b Record) bool { return reflect.DeepEqual(a, b) }) {
		t.Errorf("%s: the records it held before changed:\n%+v\nwant them to start\n%+v", task.ID(), records, before)
	}
}

// A crew migrate stopped at any of its writes, then run again, records each
// round once. The second task holds records already: a still-to-learn item, a
// spike's conclusion, and a round crew recorded as it wrote it.
func TestMigrateRoundsAfterARunCutShort(t *testing.T) {
	setUp := func(t *testing.T) (*roundsHistory, []Task, [][]Record) {
		f := newTestCrew(t, "git")
		h := &roundsHistory{testCrew: f}
		tasks := []Task{
			migrateTask(t, f.Crew, "p", "001-a", roundsBeforeRecords, 6),
			migrateTask(t, f.Crew, "p", "002-b", roundsBeforeRecords, 6),
			migrateTask(t, f.Crew, "p", "003-c", "### Round 1 — 2026-10-02 09:15 (PR #9)\n\n- [ ] CI failed on aaa1111: test\n", 1),
		}
		add(t, tasks[1], Record{Payload: &ToLearn{Text: "Which API?"}})
		add(t, tasks[1], Record{Payload: &Concluded{Conclusion: "yes, it pages by cursor"}})
		recordedRound(t, tasks[1], "crew feedback", "2026-11-20 10:00", Round{Number: 7, PR: "7", Comments: []PRComment{{Kind: convoComment, ID: "508", URL: "u508", Text: "Thanks."}}})
		var before [][]Record
		for _, task := range tasks {
			records, err := task.readRecords()
			if err != nil {
				t.Fatal(err)
			}
			before = append(before, records)
		}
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
			for i, n := range []int{6, 7, 1} {
				recordedOnce(t, tasks[i], n, before[i])
			}
		})
	}
}

// A task with a round crew migrate can't read keeps its project at its format,
// and the user is told the task and the round, while the home's other rounds
// are recorded: the project's other tasks', and another project's. Once the
// user has fixed the round, crew migrate records it, and every round is
// recorded once.
func TestMigrateRoundsWaitsForARoundItCantRead(t *testing.T) {
	f := newTestCrew(t, "git")
	ci := "- [ ] CI failed on aaa1111: test\n"
	readable := migrateTask(t, f.Crew, "p", "001-a", "### Round 1 — 2026-10-02 09:15 (PR #7)\n"+ci, 1)
	broken := migrateTask(t, f.Crew, "p", "002-b", "### Round 1 — 2026-10-02 09:15 (PR #8)\n"+ci+"### Round 2 — yesterday\n"+ci, 2)
	other := migrateTask(t, f.Crew, "q", "001-c", "### Round 1 — 2026-10-02 09:15 (PR #9)\n"+ci, 1)
	writeFile(t, f.Crew, contents(t, Doc{f.path("projects", "p", "project.env")}), "projects", "q", "project.env")

	said, err := runCrew(t, f.Crew, "migrate")
	if want := "can't migrate p yet: fix the review rounds named above, then run crew migrate again, or crew upgrade if an upgrade stopped here"; err == nil || err.Error() != want {
		t.Fatalf("crew migrate = %v\nwant %s", err, want)
	}
	if named := "p: can't record a review round of " + broken.Path +
		`: can't read the heading "### Round 2 — yesterday": write it as '### Round N — YYYY-MM-DD HH:MM (PR #N)'` + "\n"; !strings.Contains(said, named) {
		t.Errorf("crew migrate said\n%s\nwant it to name the round:\n%s", said, named)
	}
	for _, c := range []struct {
		task   Task
		rounds int
		format string
	}{{readable, 1, "10\n"}, {broken, 0, "10\n"}, {other, 1, fmt.Sprintf("%d\n", ledgerFormat)}} {
		if records, _ := c.task.readRecords(); len(records) != c.rounds {
			t.Errorf("%s: %d rounds recorded, want %d", c.task.ID(), len(records), c.rounds)
		}
		if format, _ := os.ReadFile(ledgerFormatPath(c.task.projectDir())); string(format) != c.format {
			t.Errorf("%s's ledger-format = %q, want %q", c.task.ID(), format, c.format)
		}
	}

	fixed := strings.Replace(contents(t, broken.Doc), "### Round 2 — yesterday", "### Round 2 — 2026-10-03 09:15 (PR #8)", 1)
	if err := os.WriteFile(broken.Path, []byte(fixed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmdMigrate(f.Crew, nil); err != nil {
		t.Fatal(err)
	}
	for task, n := range map[Task]int{readable: 1, broken: 2, other: 1} {
		recordedOnce(t, task, n, nil)
	}
}

// A task file crew migrate can't read stops the run, so the project stays at
// its format rather than pass with that task's rounds unrecorded. Once the file
// can be read, crew migrate records every round once.
func TestMigrateRoundsStopsAtATaskFileItCantRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	f := newTestCrew(t, "git")
	ci := "- [ ] CI failed on aaa1111: test\n"
	readable := migrateTask(t, f.Crew, "p", "001-a", "### Round 1 — 2026-10-02 09:15 (PR #7)\n"+ci, 1)
	hidden := migrateTask(t, f.Crew, "p", "002-b", "### Round 1 — 2026-10-02 09:15 (PR #8)\n"+ci, 1)
	if err := os.Chmod(hidden.Path, 0); err != nil {
		t.Fatal(err)
	}

	if err := cmdMigrate(f.Crew, nil); err == nil || !strings.HasPrefix(err.Error(), "002-b: ") {
		t.Fatalf("crew migrate = %v, want it to stop at 002-b", err)
	}
	if format, _ := os.ReadFile(ledgerFormatPath(hidden.projectDir())); string(format) != "10\n" {
		t.Errorf("ledger-format = %q, want it left at 10", format)
	}
	if err := os.Chmod(hidden.Path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmdMigrate(f.Crew, nil); err != nil {
		t.Fatal(err)
	}
	for _, task := range []Task{readable, hidden} {
		recordedOnce(t, task, 1, nil)
	}
}

// A round crew migrate can't record is named even when a later task file it
// can't read stops the run, so the user can fix both before running it again.
func TestMigrateRoundsNamesARoundBeforeATaskFileStopsTheRun(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	f := newTestCrew(t, "git")
	ci := "- [ ] CI failed on aaa1111: test\n"
	broken := migrateTask(t, f.Crew, "p", "001-a", "### Round 1 — yesterday\n"+ci, 1)
	hidden := migrateTask(t, f.Crew, "p", "002-b", "### Round 1 — 2026-10-02 09:15 (PR #8)\n"+ci, 1)
	if err := os.Chmod(hidden.Path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(hidden.Path, 0o644) })

	said, err := runCrew(t, f.Crew, "migrate")
	if err == nil || !strings.HasPrefix(err.Error(), "002-b: ") {
		t.Fatalf("crew migrate = %v, want it to stop at 002-b", err)
	}
	if named := "p: can't record a review round of " + broken.Path + `: can't read the heading "### Round 1 — yesterday"`; !strings.Contains(said, named) {
		t.Errorf("crew migrate said\n%s\nwant it to name the round:\n%s", said, named)
	}
}

// migratedFromText takes the task's round records and the worker's words on
// red CI out, as if crew had written its rounds and marked their CI lines
// before it recorded them, and has crew migrate record them again. It marks
// the CI lines as crew did then: one whose head the worker said last its branch
// didn't cause ends with ciNotTheBranch. It fails the test unless the round
// records crew migrate makes hold what the ones crew made as it wrote the
// rounds did, at the same minute.
func (h *roundsHistory) migratedFromText(t *testing.T) {
	t.Helper()
	records, err := h.task.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	written := slices.DeleteFunc(slices.Clone(records), func(r Record) bool { return r.Round() == nil })
	lines := strings.Split(h.task.Section("## Review rounds"), "\n")
	words := ciWordsByHead(records)
	for i, l := range lines {
		head, ok := ciLineHead(l, ciFailedOn)
		if caused, said := words[head].latest(); ok && said && !caused {
			lines[i] = l + ciNotTheBranch
		}
	}
	if err := h.task.ReplaceSection("## Review rounds", strings.Join(lines, "\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(h.task.RecordsPath()); err != nil {
		t.Fatal(err)
	}
	if err := h.task.AddRecords(slices.DeleteFunc(records, func(r Record) bool { return r.Round() != nil || r.CICause() != nil })...); err != nil {
		t.Fatal(err)
	}
	writeFile(t, h.Crew, "10\n", "projects", "p", "ledger-format")
	copyTemplate(t, h.Crew)
	h.mustRun(t, "migrate")

	migrated := roundRecords(t, h.task)
	if len(migrated) != len(written) {
		t.Fatalf("crew migrate recorded %d rounds, and crew %d", len(migrated), len(written))
	}
	for i, r := range migrated {
		w := written[i]
		if !reflect.DeepEqual(r.Round(), w.Round()) || r.At.Format(logTime) != w.At.Format(logTime) || r.By != "crew migrate" {
			t.Errorf("crew migrate recorded\n%+v at %s by %s\nand crew\n%+v at %s", *r.Round(), r.At.Format(logTime), r.By, *w.Round(), w.At.Format(logTime))
		}
	}
}

// copyTemplate gives the crew this checkout's task template.
func copyTemplate(t *testing.T, c *Crew) {
	t.Helper()
	template, err := os.ReadFile("../../templates/task.md")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, c, string(template), "templates", "task.md")
}
