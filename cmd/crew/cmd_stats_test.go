package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestStatsOfWaits(t *testing.T) {
	at := func(s string) time.Time {
		tm, _ := time.ParseInLocation(logTime, s, time.Local)
		return tm
	}

	// Each record's ID is its time of day, "q0950" for a question at 09:50.
	status := func(when string, to Status) Record {
		return Record{ID: "s" + when[11:13] + when[14:], At: at(when), By: "crew set", Payload: &StatusChanged{To: to}}
	}
	question := func(when string, kind QuestionKind, asker, waitsOn string) Record {
		q := &Question{Kind: kind, Asker: asker, For: waitsOn, Text: "Which?"}
		if kind == QuestionRedCI {
			q.Head = "abc1234"
		}
		return Record{ID: "q" + when[11:13] + when[14:], At: at(when), By: "test", Payload: q}
	}
	handedOn := func(when, question string) Record {
		return Record{ID: "h" + when[11:13] + when[14:], At: at(when), By: "crew hand-on", Payload: &HandedOn{Question: question, Why: "theirs"}}
	}
	// elsewhere is r written on a machine five hours behind this one: the same
	// clock time, in another zone, as its Log lines would read.
	elsewhere := func(r Record) Record {
		_, offset := r.At.Zone()
		t := r.At
		r.At = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.FixedZone("elsewhere", offset-5*60*60))
		return r
	}
	later := func(r Record, d time.Duration) Record {
		r.At = r.At.Add(d)
		return r
	}
	const task, goalTask = "---\ngoal:\n---\n## Log\n", "---\ngoal: 001-g\n---\n## Log\n"
	for _, c := range []struct {
		name, task           string
		records              []Record
		merged               time.Time
		prWait, questionWait time.Duration
	}{
		{"a task's waits run from one change of its status to the next", task,
			[]Record{
				status("2026-11-10 09:00", Working), status("2026-11-10 10:00", NeedsInput), status("2026-11-10 12:00", Working),
				status("2026-11-10 13:00", PROpen), status("2026-11-10 16:00", AddressingFeedback), status("2026-11-10 17:30", PROpen),
				status("2026-11-10 19:30", Merged),
			},
			at("2026-11-10 19:30"), 5 * time.Hour, 2 * time.Hour},
		{"a goal task's question waits on the user only once the goal lead hands it on, and its parked draft's not at all", goalTask,
			[]Record{
				question("2026-11-10 08:00", QuestionParked, "goal-lead", "user"),
				question("2026-11-10 09:50", QuestionWorker, "worker", "goal-lead"),
				question("2026-11-10 09:55", QuestionWorker, "worker", "goal-lead"),
				status("2026-11-10 10:00", NeedsInput),
				handedOn("2026-11-10 10:30", "q0950"),
				handedOn("2026-11-10 11:00", "q0955"),
				status("2026-11-10 14:30", Working), status("2026-11-10 15:00", Merged),
			},
			at("2026-11-10 15:00"), 0, 4 * time.Hour},
		{"a goal task's collaborator comment waits on the user from when it's recorded until the task moves on", goalTask,
			[]Record{
				status("2026-11-10 10:00", PROpen), question("2026-11-10 11:00", QuestionCollaborator, "@bob", "user"),
				status("2026-11-10 11:03", NeedsInput), status("2026-11-10 14:00", PROpen), status("2026-11-10 15:00", Merged),
			},
			at("2026-11-10 15:00"), 2*time.Hour + 3*time.Minute, 3 * time.Hour},
		{"a goal task's collaborator comment still waits while the worker handles a round sent with it", goalTask,
			[]Record{
				status("2026-11-10 10:00", PROpen), question("2026-11-10 11:00", QuestionCollaborator, "@bob", "user"),
				status("2026-11-10 11:00", AddressingFeedback), status("2026-11-10 12:00", PROpen),
				status("2026-11-10 12:03", NeedsInput), status("2026-11-10 15:00", PROpen), status("2026-11-10 16:00", Merged),
			},
			at("2026-11-10 16:00"), 2*time.Hour + 3*time.Minute, 4 * time.Hour},
		{"so does a goal task's red CI past MAX_CI_FIXES", goalTask,
			[]Record{
				status("2026-11-10 10:00", PROpen), question("2026-11-10 11:00", QuestionRedCI, "crew", "user"),
				status("2026-11-10 11:03", NeedsInput), status("2026-11-10 13:00", Working), status("2026-11-10 15:00", Merged),
			},
			at("2026-11-10 15:00"), time.Hour + 3*time.Minute, 2 * time.Hour},
		{"a question opened for the user on a machine in another zone is timed by its clock, as the Log is", goalTask,
			[]Record{
				status("2026-11-10 10:00", NeedsInput), elsewhere(question("2026-11-10 10:00", QuestionCollaborator, "@bob", "user")),
				status("2026-11-10 12:00", Working), status("2026-11-10 13:00", Merged),
			},
			at("2026-11-10 13:00"), 0, 2 * time.Hour},
		{"so is a question handed on to the user there", goalTask,
			[]Record{
				elsewhere(question("2026-11-10 09:50", QuestionWorker, "worker", "goal-lead")), status("2026-11-10 09:50", NeedsInput),
				elsewhere(handedOn("2026-11-10 10:00", "q0950")),
				status("2026-11-10 12:00", Working), status("2026-11-10 13:00", Merged),
			},
			at("2026-11-10 13:00"), 0, 2 * time.Hour},
		{"and so is a change of status, to the minute, as crew migrate reads one from the Log", task,
			[]Record{
				later(status("2026-11-10 10:00", PROpen), 40*time.Second), later(elsewhere(status("2026-11-10 12:00", Merged)), 59*time.Second),
			},
			later(elsewhere(status("2026-11-10 12:00", Merged)), 59*time.Second).At, 2 * time.Hour, 0},
		{"a goal task's Log lines that once said a question was put to the user start no wait without its records",
			goalTask + "- 2026-11-10 09:30 — 1 collaborator comment(s) recorded under Open questions for the user\n" +
				"- 2026-11-10 10:00 — CI still red on abc1234 after 2 CI rounds the branch caused; recorded under Open questions for the user\n" +
				"- 2026-11-10 10:30 — For the user: which name?\n",
			[]Record{status("2026-11-10 09:00", NeedsInput), status("2026-11-10 12:00", Working), status("2026-11-10 13:00", Merged)},
			at("2026-11-10 13:00"), 0, 0},
		{"a wait the merge didn't end isn't counted", task, []Record{status("2026-11-01 10:00", NeedsInput)}, time.Time{}, 0, 0},
	} {
		task := learnTask(t, c.task)
		if err := task.AddRecords(c.records...); err != nil {
			t.Fatal(err)
		}
		s, err := statsOf(task, history{})
		if err != nil {
			t.Fatal(err)
		}
		if !s.merged.Equal(c.merged) || s.prWait != c.prWait || s.questionWait != c.questionWait {
			t.Errorf("%s: merged %v, PR waited %v, questions waited %v; want %v, %v, %v",
				c.name, s.merged, s.prWait, s.questionWait, c.merged, c.prWait, c.questionWait)
		}
	}
}

// A driven task keeps its step's status while a question about its PR is open, so
// the question's own records say when it waited on the user, in place of the PR.
func TestStatsOfADrivenTasksWaits(t *testing.T) {
	moved := func(clock, move string, step worker.Step) Record { return movedAt(t, clock, move, step) }
	ask := func(clock string, q Question) Record { q.Text = "Which?"; return timed(t, clock, "test", &q) }
	comment := Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user"}
	redCI := Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: "abc1234"}
	answer := func(clock, question string) Record {
		return timed(t, clock, "crew answer", &Answered{Question: question, Text: "Leave it."})
	}
	answeredAtOnce := answer("11:00", "11:00")
	answeredAtOnce.ID = "11:00, once asked"
	handedOver := moved("10:00", "HandedOver", worker.WithUser{})
	merged := timed(t, "15:00", "crew sync", &StatusChanged{To: Merged})
	const task, goalTask = "---\ngoal:\n---\n## Log\n", "---\ngoal: 001-g\n---\n## Log\n"
	either := []string{task, goalTask}
	for _, c := range []struct {
		name                 string
		tasks                []string
		records              []Record
		prWait, questionWait time.Duration
	}{
		{"its worker's question, then its PR until a round and after it", []string{task},
			[]Record{
				moved("08:00", "dispatch", worker.Implementing{}),
				ask("08:10", Question{Kind: QuestionWorker, Asker: "worker", For: "user"}), moved("08:11", "Asked", worker.Asked(worker.Implementing{}, "08:10")),
				answer("08:40", "08:10"), moved("08:41", moveAnswered, worker.Implementing{}),
				handedOver, moved("12:00", "Comments", worker.Answering{}), moved("12:30", "HandedOver", worker.WithUser{}),
				merged, moved("15:20", "Merged", worker.Delivered{}),
			},
			4*time.Hour + 30*time.Minute, 31 * time.Minute},
		{"a worker's question from when the goal lead hands it on", []string{goalTask},
			[]Record{
				moved("08:00", "dispatch", worker.Implementing{}),
				ask("08:10", Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead"}), moved("08:11", "Asked", worker.Asked(worker.Implementing{}, "08:10")),
				timed(t, "08:30", "crew hand-on", &HandedOn{Question: "08:10", Why: "theirs"}),
				answer("08:40", "08:10"), moved("08:41", moveAnswered, worker.Implementing{}),
				handedOver, merged,
			},
			5 * time.Hour, 10 * time.Minute},
		{"a comment answered while the goal lead has the worker's question", []string{goalTask},
			[]Record{
				handedOver, ask("11:00", comment), moved("11:10", "Comments", worker.Answering{}),
				ask("11:20", Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead"}), moved("11:21", "Asked", worker.Asked(worker.Answering{}, "11:20")),
				answer("11:40", "11:00"), answer("13:00", "11:20"), moved("13:01", moveAnswered, worker.Answering{}),
				moved("14:00", "HandedOver", worker.WithUser{}), merged,
			},
			2 * time.Hour, 40 * time.Minute},
		{"a comment whose answer starts no round", either,
			[]Record{handedOver, ask("11:00", comment), answer("13:00", "11:00"), merged},
			3 * time.Hour, 2 * time.Hour},
		{"a comment answered within the minute", either,
			[]Record{handedOver, ask("11:00", comment), answeredAtOnce, merged},
			5 * time.Hour, 0},
		{"red CI whose answer starts a round", either,
			[]Record{
				handedOver, ask("11:00", redCI), answer("13:00", "11:00"),
				moved("13:05", "Comments", worker.Answering{}), moved("14:00", "HandedOver", worker.WithUser{}), merged,
			},
			2*time.Hour + 5*time.Minute, 2 * time.Hour},
		{"two questions, until neither is open", either,
			[]Record{handedOver, ask("11:00", comment), ask("12:00", redCI), answer("13:00", "11:00"), answer("14:00", "12:00"), merged},
			2 * time.Hour, 3 * time.Hour},
		{"a question open through a round sent with it", either,
			[]Record{
				handedOver, ask("11:00", comment),
				moved("11:01", "Comments", worker.Answering{}), moved("12:00", "HandedOver", worker.WithUser{}), answer("13:00", "11:00"), merged,
			},
			3 * time.Hour, 2 * time.Hour},
		{"a question the merge left open", either,
			[]Record{handedOver, ask("11:00", comment), merged, moved("15:20", "Merged", worker.Delivered{})},
			time.Hour, 4 * time.Hour},
	} {
		for _, text := range c.tasks {
			task := learnTask(t, text)
			if err := task.AddRecords(c.records...); err != nil {
				t.Fatal(err)
			}
			s, err := statsOf(task, history{})
			if err != nil {
				t.Fatal(err)
			}
			if !s.merged.Equal(merged.At) || s.prWait != c.prWait || s.questionWait != c.questionWait {
				t.Errorf("%s, in goal %q: merged %v, PR waited %v, questions waited %v; want %v, %v, %v",
					c.name, task.Goal(), s.merged, s.prWait, s.questionWait, merged.At, c.prWait, c.questionWait)
			}
		}
	}
}

// Before crew migrate, stats can't read a merged task's status history or its
// rounds, so it refuses rather than report fewer tasks, waits or rounds unsaid.
func TestStatsRefusesBeforeCrewMigrate(t *testing.T) {
	f := newTestCrew(t, "git")
	task := reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: merged")
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	err := cmdStats(f.Crew, []string{"--project", "p"})
	if want := testTask + ": p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("crew stats before crew migrate = %v, want %q", err, want)
	}
}

func TestStatsOfReview(t *testing.T) {
	// reviewedReviews (reviews_and_rounds_test.go): four reviews, clean from the
	// third, and a fifth that repeats two findings still left for the user, one
	// of them disputed, with one review round of two comments.
	roundTask := func() Task {
		return recordRounds(t, learnTask(t, "## Log\n"), testRound{"2026-11-10 16:00", Round{Number: 1, Comments: []UserComment{
			{Kind: reviewSummary, ID: "7", State: "commented", Text: "see inline"},
			{Kind: inlineComment, ID: "9", Path: "a.go", Line: 3, URL: "u9", Text: "why?"},
		}}})
	}
	reviews := append(slices.Clone(reviewedReviews), testReview{"2026-11-12 09:00", nil, []testFinding{
		{Finding{Severity: SeverityMustFix, Title: "h"}, "left for the user: still open from review 3", ""},
		{Finding{Severity: SeverityDisputed, Title: "g"}, "left for the user: still open from review 3", ""},
	}})
	s, _ := statsOf(recordReviews(t, roundTask(), reviews...), history{})
	got := []int{s.rounds, s.comments, s.reviews, s.cleanAfter, s.fixed, s.setAside, s.leftForUser}
	if want := []int{1, 2, 5, 3, 2, 2, 3}; !slices.Equal(got, want) {
		t.Errorf("rounds, comments, reviews, clean after, fixed, set aside, left for the user = %v, want %v", got, want)
	}

	// The user later decided what review 3 left for them, the repeats included:
	// stats still counts what automated review couldn't settle on its own.
	decided := make([]testReview, len(reviews))
	n := 0
	for i, r := range reviews {
		decided[i] = r
		decided[i].findings = slices.Clone(r.findings)
		for k, f := range decided[i].findings {
			if strings.HasPrefix(f.outcome, string(OutcomeLeftForUser)) && i >= 2 {
				decided[i].findings[k].decision = "no change"
				n++
			}
		}
	}
	if n != 5 {
		t.Fatalf("decided %d findings, want 5", n)
	}
	s, _ = statsOf(recordReviews(t, roundTask(), decided...), history{})
	got = []int{s.rounds, s.comments, s.reviews, s.cleanAfter, s.fixed, s.setAside, s.leftForUser}
	if want := []int{1, 2, 5, 3, 2, 2, 3}; !slices.Equal(got, want) {
		t.Errorf("with the findings decided: rounds, comments, reviews, clean after, fixed, set aside, left for the user = %v, want %v", got, want)
	}

	// Only the first review, which needed fixes: it never came back clean.
	if s, _ := statsOf(recordReviews(t, learnTask(t, "## Log\n"), reviewedReviews[0]), history{}); s.reviews != 1 || s.cleanAfter != 0 {
		t.Errorf("a task never clean: reviews %d, clean after %d", s.reviews, s.cleanAfter)
	}
}

func TestRoughly(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "-", 40 * time.Minute: "40m", 90 * time.Minute: "2h", 36 * time.Hour: "36h",
		47*time.Hour + 20*time.Minute: "47h", 60 * time.Hour: "3d", 10 * 24 * time.Hour: "10d",
	} {
		if got := roughly(d); got != want {
			t.Errorf("roughly(%v) = %s, want %s", d, got, want)
		}
	}
}

func TestMedian(t *testing.T) {
	h := time.Hour
	for _, c := range []struct {
		ds   []time.Duration
		want time.Duration
	}{{nil, 0}, {[]time.Duration{5 * h, 0, 1 * h}, 1 * h}, {[]time.Duration{4 * h, 0, 2 * h, 9 * h}, 3 * h}} {
		if got := median(c.ds); got != c.want {
			t.Errorf("median(%v) = %v, want %v", c.ds, got, c.want)
		}
	}
}

// taskFile is a task with the given ID and file, in a project whose ledger is
// in this crew's format.
func taskFile(t *testing.T, id, content string) Task {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "projects", "p")
	if err := os.MkdirAll(filepath.Join(dir, "tasks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeLedgerFormat(dir); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "tasks", id+".md")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return Task{Doc{p}}
}

// recordStatus records a change of the task's status to s at the time given,
// as SetStatus does.
func recordStatus(t *testing.T, task Task, s Status, at time.Time) {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	r := newRecord("crew set", records)
	r.At, r.Payload = at, &StatusChanged{To: s}
	if err := task.AddRecords(r); err != nil {
		t.Fatal(err)
	}
}

// migrateFromText records the task's status history from its Log, and its
// automated reviews from their text, as crew migrate does for a task older
// than their records.
func migrateFromText(t *testing.T, task Task) {
	t.Helper()
	if recorded, err := migrateStatusHistory(task); err != nil || !recorded {
		t.Fatalf("migrateStatusHistory = %v, %v; want the task's history recorded", recorded, err)
	}
	if _, err := migrateReviews(task, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, cantRecord, err := migrateRounds(task); cantRecord != nil || err != nil {
		t.Fatalf("migrateRounds = %q, %v; want the task's rounds recorded", cantRecord, err)
	}
}

func TestRevertedPRs(t *testing.T) {
	sha := func(id string) string { return strings.Repeat(id, 40/len(id)) }
	commit := func(id string, at int, subject, body string, parents ...string) string {
		for i, p := range parents {
			parents[i] = sha(p)
		}
		return fmt.Sprintf("%s\x00%s\x00%d\x00%s\x00%s\x1e\n", sha(id), strings.Join(parents, " "), at, subject, body)
	}
	// GitHub's revert button on revert PRs: #41 reverted #39 and was merged with a
	// merge commit, #42 reverted #37 and was squashed; then each was reverted.
	// #43 reverted #38 with a merge commit whose body repeats the revert's line.
	// #47 reverted #46, was renamed, merged and reverted. #48's squash body
	// carries a revert of one of its own commits, and #48 was reverted.
	log := commit("cd", 2300, "Bring the export back", "This reverts commit "+sha("ce")+".\n") +
		commit("ce", 2200, "Merge pull request #47 from me/disable", "Disable export until follow-up", "cf", "da") +
		commit("da", 2100, "Disable the export", "This reverts commit "+sha("db")+".\n") +
		commit("db", 2050, "Merge pull request #46 from me/export", "") +
		commit("dc", 2000, `Revert "Fees, again (#48)"`, "This reverts commit "+sha("df")+".\n") +
		commit("df", 1950, "Fees, again (#48)", "* wip\n\n* Revert \"wip\"\n\nThis reverts commit "+sha("de")+".\n") +
		commit("a", 1900, "Revert the revert of #39", "This reverts commit "+sha("b")+".\n") +
		commit("b", 1800, "Merge pull request #41 from me/revert-39", `Revert "Fees (#39)"`, "ab", "c") +
		commit("c", 1700, `Revert "Fees (#39)"`, "This reverts commit "+sha("ab")+".\n") +
		commit("ab", 1650, "Fees (#39)", "") +
		commit("d", 1600, `Revert "Revert "Export (#37)"" (#44)`, "This reverts commit "+sha("e")+".\n") +
		commit("e", 1500, `Revert "Export (#37)" (#42)`, "This reverts commit "+sha("f")+".\n") +
		commit("f", 1400, "Export (#37)", "") +
		commit("0", 1300, "Merge pull request #43 from me/revert-38", "Revert totals\n\nThis reverts commit "+sha("9")+".\n") +
		commit("9", 1200, "Merge pull request #38 from me/totals", "") +
		commit("1", 900, `Revert "Revert "Merge pull request #35 from me/two""`, "This reverts commit "+sha("5")+".\n") +
		commit("2", 800, "Revert the tidy", "This reverts commit "+sha("8")+".\n") +
		commit("3", 700, "Back out totals", "This reverts commit "+sha("7")+".\n") +
		commit("4", 650, "Mention a revert", "This reverts commit 777777, but only in passing.\n") +
		commit("5", 600, `Revert "Merge pull request #35 from me/two"`, "This reverts commit "+sha("6")+", reversing\nchanges made to "+sha("9")+".\n") +
		commit("6", 500, "Merge pull request #35 from me/two", "Two") +
		commit("7", 400, "Round totals to the cent (#36)", "") +
		commit("8", 300, "Tidy the README", "") +
		commit("2", 290, "Back out the totals", "This reverts commit "+sha("9")+".\n")
	var got []string
	for _, c := range revertedPRs(log) {
		got = append(got, fmt.Sprintf("#%s at %d", c.pr, c.at.Unix()))
	}
	// A revert of a revert, merged (renamed or not) or squashed or not a PR's,
	// of an unrelated commit, or of a short SHA isn't a PR's revert; nor is a
	// second commit that says it reverts a commit already reverted.
	if want := []string{"#46 at 2100", "#48 at 2000", "#39 at 1700", "#37 at 1500", "#38 at 1300", "#36 at 700", "#35 at 600"}; !slices.Equal(got, want) {
		t.Errorf("revertedPRs = %v,\nwant %v: a merge commit's and a squash commit's reverts, whatever their subject, each once", got, want)
	}
}

func TestHistoryTracesFixesToTheirTask(t *testing.T) {
	cause := taskFile(t, "031-cause", "---\nrisk: low\npr: https://github.com/o/r/pull/35\n---\n## Log\n")
	fix := taskFile(t, "040-fix", "---\nkind: fix\nfixes: 031-cause\nmissed_by: tests\nstatus: merged\n---\n## Log\n")
	untraced := taskFile(t, "041-fix", "---\nkind: fix\nfixes: unknown\nmissed_by: ci\nstatus: merged\n---\n## Log\n")
	unmerged := taskFile(t, "042-fix", "---\nkind: fix\nfixes: 031-cause\nstatus: working\n---\n## Log\n")
	for _, task := range []Task{cause, fix, untraced} {
		recordStatus(t, task, Merged, time.Date(2026, 11, 7, 12, 0, 0, 0, time.Local))
	}
	h, err := historyOf(&Project{Name: "p", Settings: Settings{}}, []Task{cause, fix, untraced, unmerged})
	if err != nil {
		t.Fatal(err)
	}

	var lines []string
	for _, c := range h.corrections {
		lines = append(lines, c.String())
	}
	if want := []string{"040-fix fixes 031-cause (low risk), missed by tests", "041-fix fixes an unknown task, missed by ci"}; !slices.Equal(lines, want) {
		t.Errorf("corrections = %q, want the merged fixes only, %q", lines, want)
	}
	if h.unchecked != "no clone of the project on this machine" {
		t.Errorf("unchecked = %q, want it to say there's no clone", h.unchecked)
	}

	h.corrections = append(h.corrections, correction{pr: "35", cause: &cause})
	if s, _ := statsOf(cause, h); s.laterFixes != 1 || s.reverts != 1 {
		t.Errorf("the cause's later fixes, reverts = %d, %d; want 1, 1", s.laterFixes, s.reverts)
	}
	if s, _ := statsOf(fix, h); s.laterFixes != 0 || s.reverts != 0 {
		t.Errorf("the fix's later fixes, reverts = %d, %d; want none", s.laterFixes, s.reverts)
	}
	if got := h.corrections[2].String(); got != "revert of #35 → 031-cause (low risk)" {
		t.Errorf("a revert's line = %q", got)
	}
}

// tiered is a merged task's stats with the tier, review rounds and comments.
func tiered(t *testing.T, risk string, rounds, comments int) taskStats {
	return taskStats{task: Task{docWith(t, "---\nrisk: "+risk+"\n---\n")}, rounds: rounds, comments: comments}
}

func TestTierRows(t *testing.T) {
	low, untiered := tiered(t, "low", 1, 2), tiered(t, "", 0, 1)
	merged := byTier([]taskStats{low, tiered(t, "medium", 3, 1), tiered(t, "medium", 1, 0), untiered},
		func(s taskStats) Risk { return s.task.Risk() })
	corrections := []correction{
		{fix: &low.task, cause: &low.task}, {pr: "35", cause: &untiered.task}, {fix: &low.task},
	}
	want := [][]string{
		{"low", "1", "1", "2", "1", "0"},
		{"medium", "2", "2", "0.5", "0", "0"},
		{"high", "0", "-", "-", "0", "0"},
		{"no risk tier", "1", "0", "1", "0", "1"},
	}
	if got := tierRows(merged, corrections); !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("tierRows = %q,\nwant %q: an untiered task in the last row, and an untraced fix in none", got, want)
	}
}

func TestLowDrawsMoreComments(t *testing.T) {
	for _, c := range []struct {
		name  string
		tasks []taskStats
		want  bool
	}{
		{"low-risk tasks drew more comments per task", []taskStats{tiered(t, "low", 1, 3), tiered(t, "medium", 1, 1), tiered(t, "medium", 1, 2)}, true},
		{"low-risk tasks drew as many", []taskStats{tiered(t, "low", 1, 2), tiered(t, "medium", 1, 2)}, false},
		{"low-risk tasks drew fewer", []taskStats{tiered(t, "low", 1, 0), tiered(t, "medium", 1, 2)}, false},
		{"no medium-risk task to compare with", []taskStats{tiered(t, "low", 1, 2), tiered(t, "high", 1, 0)}, false},
	} {
		if got := lowDrawsMoreComments(byTier(c.tasks, func(s taskStats) Risk { return s.task.Risk() })); got != c.want {
			t.Errorf("%s: lowDrawsMoreComments = %v, want %v", c.name, got, c.want)
		}
	}
}

// A finding whose fix left something for the user counts as fixed and as left
// for them.
func TestStatsCountWhatAFixLeft(t *testing.T) {
	h := inCommits("abc1234")
	h.LeftUndone.Why = "also at the fork point, f.go:9"
	task := recordReviews(t, learnTask(t, "## Log\n"), testReview{"2026-11-12 09:00", nil, []testFinding{
		handled(Finding{Severity: SeverityMustFix, Title: "h"}, OutcomeFixed, h),
	}})
	s, err := statsOf(task, history{})
	if err != nil || s.fixed != 1 || s.leftForUser != 1 {
		t.Errorf("statsOf: %d fixed, %d left for the user, %v; want 1 and 1", s.fixed, s.leftForUser, err)
	}
}

// Two findings the author matched count as one defect, in how many were fixed and
// left for the user and in whether a review came back clean.
func TestStatsCountAMatchedDefectOnce(t *testing.T) {
	left := handled(Finding{Severity: SeverityMustFix, Title: "a rename"}, OutcomeLeftForUser, worker.Handling{Why: "its fix is large"})
	lowered := fixed(SeverityNitpick, "a name")
	lowered.Finding.Severity = SeverityMustFix
	task := recordReviews(t, learnTask(t, "## Log\n"),
		testReview{"2026-11-12 09:00", nil, []testFinding{fixed(SeverityMustFix, "a leak"), left, fixed(SeverityMustFix, "the leak").sameAs(1), left.sameAs(2)}},
		testReview{"2026-11-12 10:00", nil, []testFinding{lowered, lowered.sameAs(1)}})
	s, err := statsOf(task, history{})
	got := []int{s.fixed, s.leftForUser, s.cleanAfter}
	if want := []int{2, 1, 2}; err != nil || !slices.Equal(got, want) {
		t.Errorf("fixed, left for the user, clean after = %v, %v; want %v", got, err, want)
	}
}
