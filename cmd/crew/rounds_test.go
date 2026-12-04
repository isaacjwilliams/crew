package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// roundRecords is the task's round records, in the order recorded.
func roundRecords(t *testing.T, task Task) []Record {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(records, func(r Record) bool { return r.Round() == nil })
}

// olderRounds is what the text readers read from rounds crew wrote before it
// recorded them, which have no record.
type olderRounds struct {
	n, feedback int
	ci          []string
}

func olderRoundsOf(task Task) olderRounds {
	return olderRounds{len(task.ReviewRounds()), task.FeedbackRounds(), task.CIFailures()}
}

// recordsMatchTheText fails the test unless the task's round records say what
// the text readers read from its rounds: one record for each round after the
// older ones, under its own number, and the same time, comments, feedback, red
// CI and conflict.
func recordsMatchTheText(t *testing.T, task Task, older olderRounds) {
	t.Helper()
	records, text := roundRecords(t, task), task.ReviewRounds()
	var recorded, want []int
	for _, r := range records {
		recorded = append(recorded, r.Round().Number)
	}
	for n := older.n + 1; n <= len(text); n++ {
		want = append(want, n)
	}
	if !slices.Equal(recorded, want) || atoiOr0(task.Get("review_rounds")) != len(text) {
		t.Fatalf("rounds %v are recorded, %d are in the file and review_rounds is %s; want rounds %v recorded, one for each round after the %d older ones",
			recorded, len(text), task.Get("review_rounds"), want, older.n)
	}
	feedback, ci := older.feedback, older.ci
	for _, r := range records {
		round, written := r.Round(), text[r.Round().Number-1]
		if got, want := r.At.Local().Format(logTime), written.At.Format(logTime); written.Number != round.Number || got != want {
			t.Errorf("round %d's record is at %s, and its text is round %d at %s", round.Number, got, written.Number, want)
		}
		var comments []RoundComment
		for _, cm := range round.Comments {
			comments = append(comments, RoundComment{cm.item(), cm.Text})
		}
		if !slices.Equal(comments, written.Comments) {
			t.Errorf("round %d's record holds the comments\n%q\nand its text\n%q", round.Number, comments, written.Comments)
		}
		if round.Feedback() {
			feedback++
		}
		if !round.RedCI.IsZero() {
			ci = append(ci, round.RedCI.Head)
		}
		if c := round.Conflict; !c.IsZero() && !task.ConflictReported(c.At) {
			t.Errorf("round %d's record holds a conflict at %s, which its text doesn't report", round.Number, c.At)
		}
	}
	if got := task.FeedbackRounds(); got != feedback {
		t.Errorf("the records hold %d rounds of feedback, and the text %d", feedback, got)
	}
	if got := task.CIFailures(); !slices.Equal(got, ci) {
		t.Errorf("the records report red CI on %v, and the text on %v", ci, got)
	}
}

// A review round's record comes first, then its text, its count and its Log
// line in one write. When a write fails, or the run stops between them, the
// next finishRounds writes what's missing, so the task ends up with the round
// once, or not at all: one record, one text, one Log line, and review_rounds 1.
func TestReviewRoundLandsWithItsRecord(t *testing.T) {
	t.Cleanup(func() { rename = os.Rename })
	const once, none = `1 records, 1 texts, 1 Log lines, review_rounds "1"`, `0 records, 0 texts, 0 Log lines, review_rounds ""`
	for _, c := range []struct {
		name  string
		lands func(write int) bool
		want  string
	}{
		{"the record's write fails", func(write int) bool { return write != 1 }, none},
		{"the text's write fails", func(write int) bool { return write != 2 }, once},
		{"the run stops after the record", func(write int) bool { return write < 2 }, once},
		{"nothing fails", func(int) bool { return true }, once},
	} {
		task := learnTask(t, "---\nid: 001-a\n---\n\n## Review rounds\n\n## Log\n")
		writes := 0
		rename = func(old, new string) error {
			if writes++; !c.lands(writes) {
				return errors.New("the write didn't land")
			}
			return os.Rename(old, new)
		}
		_, err := task.addRound("crew review", Round{PR: "7", ReviewRequests: []string{"crew review"}})
		rename = os.Rename
		if (err == nil) != (c.name == "nothing fails") {
			t.Errorf("when %s, addRound returned %v", c.name, err)
		}
		if _, _, err := task.finishRounds(); err != nil {
			t.Fatalf("when %s, finishRounds: %v", c.name, err)
		}

		records, _ := task.Records()
		text := contents(t, task.Doc)
		got := fmt.Sprintf("%d records, %d texts, %d Log lines, review_rounds %q",
			len(records), strings.Count(text, "### Round 1 "), strings.Count(text, "review round 1 recorded"), task.Get("review_rounds"))
		if got != c.want {
			t.Errorf("when %s, the task has %s; want %s", c.name, got, c.want)
		}
	}
}

// A roundWriter is one of the four commands that write rounds, and what makes
// it write one.
type roundWriter struct {
	command string
	// news gives the task's PR what makes the command's i-th round, and
	// records it as crew sync does: a comment of the user's, a red head or a
	// commit on main. It gives back how to tell that round.
	news func(t *testing.T, h *roundsHistory, i int) func(*Round) bool
}

var roundWriters = []roundWriter{
	{"feedback", func(t *testing.T, h *roundsHistory, i int) func(*Round) bool {
		id := 200 + i
		h.fakes.gh.Comments = append(h.fakes.gh.Comments, userComment(id, fmt.Sprintf("Note %d.", i)))
		h.synced(t, "pr_updated", time.Now().UTC().Format("2006-01-02T15:04:05Z"))
		return func(r *Round) bool {
			return slices.ContainsFunc(r.Comments, func(cm PRComment) bool { return cm.ID == strconv.Itoa(id) })
		}
	}},
	{"review", func(*testing.T, *roundsHistory, int) func(*Round) bool {
		return (*Round).crewReview
	}},
	{"ci-fix", func(t *testing.T, h *roundsHistory, i int) func(*Round) bool {
		head := strings.Repeat(strconv.Itoa(i), 7)
		h.ciFails(head, "test")
		h.synced(t, "ci_state", string(ciFailing))
		return func(r *Round) bool { return r.RedCI.Head == head }
	}},
	{"catch-up", func(t *testing.T, h *roundsHistory, i int) func(*Round) bool {
		h.pr.Mergeable = "CONFLICTING"
		h.pushFromElsewhere(t, "main", "README.md", fmt.Sprintf("moved on %d\n", i))
		h.synced(t, "mergeable", conflicting)
		at := h.originMain(t)
		return func(r *Round) bool { return r.Conflict.At == at }
	}},
}

// synced sets what crew sync records of the task's PR.
func (h *roundsHistory) synced(t *testing.T, key, value string) {
	t.Helper()
	if err := h.task.Set(key, value); err != nil {
		t.Fatal(err)
	}
}

// stopWhen runs the command, which stops at the first write to the ledger
// that stops names, by its count and the path it writes: that write and every
// one after it don't land. It gives back the command's error and the writes it
// made.
func (h *roundsHistory) stopWhen(t *testing.T, stops func(write int, path string) bool, args ...string) (error, int) {
	t.Helper()
	writes, stopped := 0, false
	rename = func(old, new string) error {
		writes++
		if stopped = stopped || stops(writes, new); stopped {
			return errors.New("the run stopped")
		}
		return os.Rename(old, new)
	}
	defer func() { rename = os.Rename }()
	_, err := h.run(t, args...)
	return err, writes
}

// stopAt runs the command, which stops at its write-th write to the ledger.
// 0 lets every write land.
func (h *roundsHistory) stopAt(t *testing.T, write int, args ...string) (error, int) {
	t.Helper()
	return h.stopWhen(t, func(n int, _ string) bool { return write > 0 && n >= write }, args...)
}

// tick runs crew tick, and the steps it runs that write rounds.
func (h *roundsHistory) tick(t *testing.T) {
	t.Helper()
	steps := recordSteps(t)
	if said, err := h.run(t, "tick"); err != nil {
		t.Fatalf("crew tick: %v\n%s", err, said)
	}
	for _, step := range steps() {
		if args := strings.Fields(step); slices.Contains([]string{"feedback", "ci-fix", "catch-up"}, args[0]) {
			h.run(t, args...)
		}
	}
}

// sendRounds sends the worker the rounds it hasn't had, as crew tick does once
// it's free, and hands the PR over again, as the worker does once it has
// addressed them, though it's busy again: the next rounds wait for it. It gives back the rounds it sent.
func (h *roundsHistory) sendRounds(t *testing.T) []int {
	t.Helper()
	if h.task.Get("review_rounds") == h.task.Get("last_round_sent") {
		return nil
	}
	h.workers("done", false)
	launches := len(h.fakes.claude.Launches)
	if _, _, err := h.followupInProcess(t, h.task, followupWith{}); err != nil {
		t.Fatalf("followup: %v", err)
	}
	h.fakes.claude.Jobs = []fakeJob{{ID: h.task.WorkerJob(), SessionID: h.task.Get("worker_session"), State: "working", Status: "busy", Open: true}}
	h.synced(t, "status", string(PROpen))
	var sent []int
	for _, l := range h.fakes.claude.Launches[launches:] {
		m := sentRounds.FindStringSubmatch(l[len(l)-1])
		if m == nil {
			t.Fatalf("the worker was sent %q, which names no rounds", l[len(l)-1])
		}
		for n := atoiOr0(m[1]); n <= atoiOr0(cmp.Or(m[2], m[1])); n++ {
			sent = append(sent, n)
		}
	}
	return sent
}

var sentRounds = regexp.MustCompile(`New review feedback is in rounds? ([0-9]+)(?: to ([0-9]+))? under`)

// sentOnce fails the test unless the worker was sent rounds 1 to review_rounds,
// each once, and the task's rounds after the older ones each have one record,
// and each of the user's comments is in one round.
func (h *roundsHistory) sentOnce(t *testing.T, sent []int, older olderRounds) {
	t.Helper()
	var want []int
	for n := older.n + 1; n <= atoiOr0(h.task.Get("review_rounds")); n++ {
		want = append(want, n)
	}
	if !slices.Equal(sent, want) {
		t.Errorf("the worker was sent rounds %v, want %v", sent, want)
	}
	recordsMatchTheText(t, h.task, older)
	rounds := map[string][]int{}
	for _, r := range roundRecords(t, h.task) {
		for _, cm := range r.Round().Comments {
			rounds[cm.ID] = append(rounds[cm.ID], r.Round().Number)
		}
	}
	for _, cm := range h.fakes.gh.Comments {
		if id := strconv.Itoa(cm.ID); len(rounds[id]) != 1 {
			t.Errorf("comment %d is in rounds %v, want one", cm.ID, rounds[id])
		}
	}
}

// holding counts the task's rounds that holds tells.
func holding(t *testing.T, task Task, holds func(*Round) bool) int {
	t.Helper()
	n := 0
	for _, r := range roundRecords(t, task) {
		if holds(r.Round()) {
			n++
		}
	}
	return n
}

// A run of any of the four commands that stops at any of its writes loses
// nothing and sends nothing twice, whatever runs next: another of the four,
// with a round of its own, or, with nothing new, crew tick or the same command
// again; then crew tick, which reads what is new since. The worker is sent each
// round once, under its own number, each round has its record, and each
// comment is in one round. A run whose record didn't land says so.
//
// With nothing new after it, crew tick or the same command again writes the
// stopped run's round, once. crew tick doesn't run crew review, so a review
// request whose record didn't land waits for the user to ask again.
func TestAStoppedRoundIsSentOnce(t *testing.T) {
	const again = "the same command again"
	type next struct {
		name string
		run  func(t *testing.T, h *roundsHistory, stopped roundWriter)
	}
	nexts := []next{
		{"crew tick", func(t *testing.T, h *roundsHistory, _ roundWriter) { h.tick(t) }},
		{again, func(t *testing.T, h *roundsHistory, stopped roundWriter) { h.run(t, stopped.command, testTask) }},
	}
	for _, w := range roundWriters {
		nexts = append(nexts, next{"crew " + w.command, func(t *testing.T, h *roundsHistory, _ roundWriter) {
			w.news(t, h, 2)
			h.mustRun(t, w.command, testTask)
		}})
	}

	for _, stopped := range roundWriters {
		var writes int
		synctest.Test(t, func(t *testing.T) {
			h := newRoundsHistory(t)
			stopped.news(t, h, 1)
			_, writes = h.stopAt(t, 0, stopped.command, testTask)
		})
		for write := 1; write <= writes; write++ {
			for _, then := range nexts {
				t.Run(fmt.Sprintf("crew %s stops at write %d of %d, then %s", stopped.command, write, writes, then.name), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						h := newRoundsHistory(t)
						h.resumable(t, h.task)
						// crew feedback has read the PR since its last change.
						read := time.Now().UTC().Format("2006-01-02T15:04:05Z")
						h.synced(t, "feedback_since", read)
						h.synced(t, "pr_updated", read)
						time.Sleep(time.Minute)
						holds := stopped.news(t, h, 1)
						err, _ := h.stopAt(t, write, stopped.command, testTask)
						recorded := len(roundRecords(t, h.task)) > 0
						written := h.task.Get("review_rounds") == "1"
						if !recorded && err == nil {
							t.Fatalf("crew %s recorded no round, and didn't say so", stopped.command)
						}

						time.Sleep(time.Minute)
						sent := h.sendRounds(t)
						then.run(t, h, stopped)
						sent = append(sent, h.sendRounds(t)...)
						time.Sleep(time.Minute)
						h.tick(t)
						sent = append(sent, h.sendRounds(t)...)
						h.sentOnce(t, sent, olderRounds{})
						if then.name != "crew tick" && then.name != again {
							return
						}
						want := 1
						switch {
						case stopped.command == "review" && then.name == "crew tick" && !recorded:
							want = 0
						case stopped.command == "review" && then.name == again && written:
							want = 2 // its round was written: the user asked twice
						}
						if got := holding(t, h.task, holds); got != want {
							t.Errorf("crew %s's round is in %d rounds, want %d", stopped.command, got, want)
						}
					})
				})
			}
		}
	}
}

// A round leaves out the comments and review requests an earlier round holds.
// A comment is the same one only when its kind matches as well as its ID, since
// each kind has IDs of its own. A request is held by the conversation comment
// that made it, or by "crew review".
func TestARoundLeavesOutWhatEarlierRoundsHold(t *testing.T) {
	earlier := []Record{{Payload: &Round{Number: 1, PR: "7",
		Comments: []PRComment{
			{Kind: reviewSummary, ID: "7", Text: "T"},
			{Kind: inlineComment, ID: "8", Path: "a.go", Text: "T"},
			{Kind: convoComment, ID: "9", Text: "T"},
		},
		ReviewRequests: []string{"comment 10", "crew review"},
	}}}
	round := Round{Number: 2, PR: "7",
		Comments: []PRComment{
			{Kind: reviewSummary, ID: "7", Text: "T"},
			{Kind: inlineComment, ID: "7", Path: "a.go", Text: "T"},
			{Kind: convoComment, ID: "8", Text: "T"},
			{Kind: inlineComment, ID: "8", Path: "a.go", Text: "T"},
			{Kind: convoComment, ID: "9", Text: "T"},
		},
		ReviewRequests: []string{"comment 10", "comment 11", "crew review"},
	}

	got := round.without(heldComments(earlier))

	var kept []string
	for _, cm := range got.Comments {
		kept = append(kept, cm.key())
	}
	if want := []string{"inline comment 7", "comment 8"}; !slices.Equal(kept, want) {
		t.Errorf("the round keeps comments %q, want %q", kept, want)
	}
	if want := []string{"comment 11"}; !slices.Equal(got.ReviewRequests, want) {
		t.Errorf("the round keeps review requests %q, want %q", got.ReviewRequests, want)
	}
}

// A task that finishes while a stopped run's round is recorded but not written
// gets the round written as it finishes, since no command writes a finished
// task's rounds: whether crew sync marks its PR merged or the task is
// abandoned. Its worker isn't sent the round.
func TestAStoppedRoundIsWrittenAsTheTaskFinishes(t *testing.T) {
	for _, finish := range []struct {
		name string
		run  func(t *testing.T, h *roundsHistory)
	}{
		{"its PR merges", func(t *testing.T, h *roundsHistory) {
			h.pr.State = "MERGED"
			h.mustRun(t, "sync", "--quiet", "--all")
		}},
		{"it's abandoned", func(t *testing.T, h *roundsHistory) {
			h.mustRun(t, "set", testTask, "status", string(Abandoned))
		}},
	} {
		for _, w := range roundWriters {
			t.Run(fmt.Sprintf("crew %s stops after its record, then %s", w.command, finish.name), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					h := newRoundsHistory(t)
					h.resumable(t, h.task)
					w.news(t, h, 1)
					h.stopAfterRecord(t, w.command, testTask)
					if h.task.Get("review_rounds") != "" {
						t.Fatalf("crew %s wrote its round, though it stopped after recording it", w.command)
					}
					launches := len(h.fakes.claude.Launches)

					finish.run(t, h)
					h.tick(t)

					if !h.task.Status().Finished() {
						t.Fatalf("the task is %s, not finished", h.task.Status())
					}
					recordsMatchTheText(t, h.task, olderRounds{})
					if got := len(roundRecords(t, h.task)); got != 1 {
						t.Errorf("the task has %d rounds recorded, want 1", got)
					}
					if got := len(h.fakes.claude.Launches) - launches; got != 0 {
						t.Errorf("the worker of a finished task was started or resumed %d times", got)
					}
				})
			})
		}
	}
}

// writtenBeforeRecords writes two rounds as crew wrote them before it recorded
// rounds, a comment and red CI on aaaa111, and the worker has had both.
func (h *roundsHistory) writtenBeforeRecords(t *testing.T) {
	t.Helper()
	text := "### Round 1 — 2026-11-20 10:00 (PR #12)\n\n" +
		"**Conversation comments**\n- [ ] comment 100 — [link](u100)\n  > Before the upgrade.\n\n" +
		"### Round 2 — 2026-11-20 11:00 (PR #12)\n\n- [ ] CI failed on aaaa111: test\n"
	if err := h.task.AppendToSection("## Review rounds", text); err != nil {
		t.Fatal(err)
	}
	h.synced(t, "review_rounds", "2")
	h.synced(t, "last_round_sent", "2")
}

// The rounds of their own, in the order written, that the commands recorded.
func roundsBy(t *testing.T, task Task) []string {
	t.Helper()
	var by []string
	for _, r := range roundRecords(t, task) {
		by = append(by, fmt.Sprintf("%d by %s", r.Round().Number, r.By))
	}
	return by
}

// A task's rounds from before crew recorded them keep their text and get no
// record, and each round after them is recorded. crew decides from all of
// them as it did: the older red CI is reported already and counts toward
// MAX_CI_FIXES, and the older round of feedback counts toward
// MAX_REVIEW_ROUNDS.
func TestNewRoundsAreRecordedAfterOlderOnes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t)
		h.resumable(t, h.task)
		h.writtenBeforeRecords(t)
		older, text := olderRoundsOf(h.task), h.task.Section("## Review rounds")

		h.ciFails("aaaa111", "test")
		h.nothingToDo(t, "ci-fix", "nothing to do: the red CI on aaaa111 is reported already")
		// MAX_CI_FIXES is 1, and the older CI round is that one.
		h.ciFails("bbbb222", "test")
		if said := h.mustRun(t, "ci-fix", testTask); !strings.Contains(said, "CI is still red on bbbb222 after 1 CI rounds the branch caused (MAX_CI_FIXES=1)") {
			t.Errorf("crew ci-fix on a second red head said %q", said)
		}
		h.setting(t, "MAX_CI_FIXES=2")
		for i, w := range append(roundWriters, roundWriters[0]) {
			time.Sleep(time.Minute)
			w.news(t, h, i+1)
			h.round(t, w.command, testTask)
		}

		if got := h.task.Section("## Review rounds"); !strings.HasPrefix(got, text) {
			t.Errorf("the older rounds changed: the rounds are\n%s", got)
		}
		want := []string{"3 by crew feedback", "4 by crew review", "5 by crew ci-fix", "6 by crew catch-up", "7 by crew feedback"}
		if got := roundsBy(t, h.task); !slices.Equal(got, want) {
			t.Errorf("the rounds recorded are %q, want %q", got, want)
		}
		// MAX_REVIEW_ROUNDS is 3: rounds 1, 3, 4 and 7 hold feedback.
		if want := []string{"round 7: 4"}; !slices.Equal(h.warned, want) {
			t.Errorf("the MAX_REVIEW_ROUNDS warnings were %q, want %q", h.warned, want)
		}
		h.sentOnce(t, h.sendRounds(t), older)
	})
}

// In a home upgraded to this crew whose ledger isn't migrated yet, the four
// commands refuse, naming crew migrate, and write nothing, whether run by hand
// or by crew tick. Once crew migrate has run, crew tick writes the rounds they
// held back, the user asks for the review again, and the worker is sent each
// once. crew-e2e.sh checks that tick's other steps go on meanwhile.
func TestRoundsHeldBackUntilMigrateAreSentOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t)
		h.resumable(t, h.task)
		h.writtenBeforeRecords(t)
		h.setting(t, "MAX_CI_FIXES=2")
		h.unmigrated(t, h.task)
		older, text := olderRoundsOf(h.task), h.task.Section("## Review rounds")

		for i, w := range roundWriters {
			time.Sleep(time.Minute)
			w.news(t, h, i+1)
			said, err := h.run(t, w.command, testTask)
			if err == nil || !strings.HasSuffix(err.Error(), "p's ledger isn't migrated to this crew's records yet: run crew migrate") {
				t.Errorf("crew %s before crew migrate said %q, %v; want it to refuse, naming crew migrate", w.command, said, err)
			}
		}
		h.tick(t)
		if got := h.task.Section("## Review rounds"); got != text || h.task.Get("review_rounds") != "2" {
			t.Fatalf("before crew migrate, review_rounds is %s and the rounds are\n%s", h.task.Get("review_rounds"), got)
		}

		if err := cmdMigrate(h.Crew, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		h.tick(t)
		h.mustRun(t, "review", testTask)
		sent := h.sendRounds(t)
		time.Sleep(time.Minute)
		h.tick(t)
		sent = append(sent, h.sendRounds(t)...)

		want := []string{"3 by crew feedback", "4 by crew ci-fix", "5 by crew catch-up", "6 by crew review"}
		if got := roundsBy(t, h.task); !slices.Equal(got, want) {
			t.Errorf("the rounds recorded are %q, want %q", got, want)
		}
		h.sentOnce(t, sent, older)
	})
}
