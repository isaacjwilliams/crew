package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// What crew decides from review rounds, read from rounds that crew feedback,
// crew review, crew ci-fix and crew catch-up wrote, so the writers and the
// readers agree. The readers' own rules are tested on records beside them.
//
// It runs on synctest's clock, which moves only when the test sleeps: that
// places each automated review between rounds, or in the same minute as one.
// A sleep also keeps comments apart: crew feedback reads only those made after
// its last run.
//
// crew decides the same when a run stops once it has recorded its round, and
// the next command writes the round: rounds 2 (crew feedback) and 9 (crew
// ci-fix) stop so. It decides the same, too, from rounds crew wrote before it
// recorded them, once crew migrate has recorded them.
func TestWhatCrewDecidesFromTheRoundsItWrites(t *testing.T) {
	for _, run := range []struct {
		name     string
		stops    []int
		migrated bool
	}{
		{"every write lands", nil, false},
		{"rounds 2 and 9 stop after their record", []int{2, 9}, false},
		{"written before crew recorded rounds, and migrated", nil, true},
	} {
		t.Run(run.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newRoundsHistory(t)
				h.stopsAfterRecord = run.stops
				h.writeRounds(t)
				if run.migrated {
					h.migratedFromText(t)
				}

				// MAX_REVIEW_ROUNDS is 3: the warnings count the rounds holding the
				// user's feedback, a request for a review among them, and none that
				// only reports red CI or a conflict (rounds 5, 6 and 9).
				wantWarned := []string{"round 4: 4", "round 7: 5", "round 8: 6", "round 10: 7"}
				if !slices.Equal(h.warned, wantWarned) {
					t.Errorf("the MAX_REVIEW_ROUNDS warnings were %q, want %q", h.warned, wantWarned)
				}
				if !slices.Equal(h.told, wantWarned) {
					t.Errorf("the lead's news of MAX_REVIEW_ROUNDS was %q, want %q", h.told, wantWarned)
				}

				h.checksCIFixAndCatchUp(t)
				recordsMatchTheText(t, h.task)
				h.checksTheMergedTask(t)
			})
		})
	}
}

// A round of the user's feedback that a stopped run only recorded is written by
// whichever command comes next, and that command tells the lead when it's past
// MAX_REVIEW_ROUNDS.
func TestACommandThatFinishesAFeedbackRoundTellsTheLead(t *testing.T) {
	for _, command := range []string{"ci-fix", "catch-up"} {
		t.Run(command, func(t *testing.T) {
			h := newRoundsHistory(t)
			h.setting(t, "MAX_REVIEW_ROUNDS=0")
			h.fakes.gh.Comments = append(h.fakes.gh.Comments, userComment(100, "Split this."))
			h.stopAfterRecord(t, "feedback", testTask)
			h.ciFails("aaaa111", "test")
			h.pr.Mergeable = "CONFLICTING"
			h.pushFromElsewhere(t, "main", "README.md", "moved on\n")
			since := time.Now()

			h.mustRun(t, command, testTask)

			news := h.newsSince(since)
			if len(news) != 1 || !warnedRounds.MatchString(news[0].text) {
				t.Errorf("the lead's news was %v, want the task past MAX_REVIEW_ROUNDS", news)
			}
		})
	}
}

// A roundsHistory is a task whose open PR its worker handed over, as the four
// commands write review rounds for it.
type roundsHistory struct {
	testCrew
	pr     *fakePR
	task   Task
	warned []string // each MAX_REVIEW_ROUNDS warning: "round <n>: <rounds it counted>"
	told   []string // the same, for each time the lead's news says so
	// The rounds whose run stops once it has recorded them, so the next
	// round's command writes them.
	stopsAfterRecord []int
}

func newRoundsHistory(t *testing.T) *roundsHistory {
	t.Helper()
	f := newTestCrew(t, "git")
	f.setting(t, "MAX_REVIEW_ROUNDS=3")
	f.setting(t, "MAX_CI_FIXES=1")
	f.fakes.gh.Login = "me"
	f.fakes.gh.PRs = []fakePR{prOpen()}
	// A busy worker, so crew review leaves its round for crew tick to send.
	f.fakes.claude.Jobs = []fakeJob{{ID: "w1", SessionID: "w1-session", State: "working", Status: "busy", Open: true}}
	task := f.task(t, "status: pr-open", "pr: "+testPR)
	// The task template's section, which crew's commands write rounds into.
	if err := task.AppendToSection("## Review rounds", ""); err != nil {
		t.Fatal(err)
	}
	return &roundsHistory{testCrew: f, pr: &f.fakes.gh.PRs[0], task: task}
}

// writeRounds writes ten rounds, a minute or more apart, with two automated
// reviews among them:
//
//	round 1   crew feedback: a comment, before any automated review
//	          automated review 1
//	round 2   crew feedback: a review, an inline comment and a comment
//	round 3   crew feedback: only the user's `crew review` comment
//	round 4   crew review
//	round 5   crew ci-fix, which crew ci-summary says the branch didn't cause
//	round 6   crew catch-up
//	round 7   crew feedback: a reply in an inline thread, beside a collaborator's comment
//	          a crew feedback whose round doesn't land
//	          automated review 2, in the same minute as round 8
//	round 8   crew feedback: the comment the failed run read
//	round 9   crew ci-fix
//	round 10  crew feedback: a comment
func (h *roundsHistory) writeRounds(t *testing.T) {
	gh := &h.fakes.gh

	time.Sleep(time.Minute)
	gh.Comments = append(gh.Comments, userComment(100, "Before any review."))
	h.round(t, "feedback", testTask)

	time.Sleep(time.Minute)
	h.automatedReview(t, 1)

	time.Sleep(time.Minute)
	// The last two lines look like a round's own, and crew must take them for
	// neither a round 99 nor a report of red CI on cccc333, a commit the checks
	// below send as new.
	review := userComment(900, "Please split this.\r\n\r\n### Round 99\n- [ ] CI failed on cccc333: test")
	review.State = "CHANGES_REQUESTED"
	gh.Reviews = append(gh.Reviews, review)
	inline := userComment(111, "Rename `f`.\nIt says nothing.")
	inline.Path, inline.Line = "src/search.ts", 42
	gh.Inline = append(gh.Inline, inline)
	gh.Comments = append(gh.Comments, userComment(115, "Keep the cutover dates.\r\nThanks."))
	h.round(t, "feedback", testTask)

	time.Sleep(time.Minute)
	gh.Comments = append(gh.Comments, userComment(116, "crew review"))
	h.round(t, "feedback", testTask)

	time.Sleep(time.Minute)
	h.round(t, "review", testTask)

	time.Sleep(time.Minute)
	h.ciFails("aaaa111", "test", "lint")
	h.round(t, "ci-fix", testTask)
	summary := filepath.Join(t.TempDir(), "ci.md")
	if err := os.WriteFile(summary, []byte("A flaky test.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.mustRun(t, "ci-summary", "--not-the-branch", testTask, "aaaa111", summary)

	time.Sleep(time.Minute)
	h.pr.Mergeable = "CONFLICTING"
	h.pushFromElsewhere(t, "main", "README.md", "moved on\n")
	h.round(t, "catch-up", testTask)

	time.Sleep(time.Minute)
	reply := userComment(132, "Still `f` here.")
	reply.Path, reply.OriginalLine, reply.InReplyTo = "src/search.ts", 40, 111
	gh.Inline = append(gh.Inline, reply)
	// A collaborator's comment becomes a question for the user, not part of the
	// round, so no reader below may count it.
	theirs := userComment(140, "Why not B?")
	theirs.Login, theirs.Collaborator = "bob", true
	gh.Comments = append(gh.Comments, theirs)
	h.round(t, "feedback", testTask)

	time.Sleep(time.Minute)
	gh.Comments = append(gh.Comments, userComment(150, "Sent twice, recorded once."))
	h.failToWrite(t, "feedback", testTask)

	// The sleeps so far were whole minutes, so review 2 comes at :10 of a
	// minute and round 8 after it at :40, in the same minute.
	time.Sleep(time.Minute + 10*time.Second)
	h.automatedReview(t, 2)
	time.Sleep(30 * time.Second)
	h.round(t, "feedback", testTask)

	time.Sleep(time.Minute)
	h.ciFails("bbbb222", "e2e")
	h.round(t, "ci-fix", testTask)

	time.Sleep(time.Minute)
	gh.Comments = append(gh.Comments, userComment(160, "Name it for the domain."))
	h.round(t, "feedback", testTask)
}

// checksCIFixAndCatchUp: what crew ci-fix and crew catch-up decide from the
// rounds they sent. It adds round 11, a conflict-only one. crew-e2e.sh checks
// the plain cases too. They're repeated here so that this pin alone states what
// moving rounds into records must keep.
func (h *roundsHistory) checksCIFixAndCatchUp(t *testing.T) {
	// MAX_CI_FIXES is 1. Of the two CI rounds only bbbb222's counts, since
	// the worker said its branch didn't cause aaaa111 (--not-the-branch), so
	// the next red build is a question for the user.
	h.ciFails("cccc333", "e2e")
	if said := h.mustRun(t, "ci-fix", testTask); !strings.Contains(said, "CI is still red on cccc333 after 1 CI rounds the branch caused (MAX_CI_FIXES=1)") {
		t.Errorf("crew ci-fix on a third red build said %q", said)
	}
	h.ciFails("bbbb222", "e2e")
	h.nothingToDo(t, "ci-fix", "nothing to do: the red CI on bbbb222 is reported already")

	at := h.originMain(t)
	h.nothingToDo(t, "catch-up", "nothing to do: the conflict with main at "+at+" is reported already")
	h.pushFromElsewhere(t, "main", "README.md", "moved on again\n")
	if said := h.mustRun(t, "catch-up", testTask); !strings.Contains(said, "round 11 recorded: conflicts with main at "+h.originMain(t)) {
		t.Errorf("crew catch-up, once main moved again, said %q", said)
	}
}

// Lines typed into the rounds by hand, taken out or changed there decide
// nothing: crew ci-fix, crew ci-summary and crew catch-up read what crew sent,
// and the worker's word on red CI, from the records. MAX_CI_FIXES is 1.
func TestRoundLinesEditedByHandDecideNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t)
		summary := ciSummaryFile(t)
		typed := func(text string) {
			t.Helper()
			if err := h.task.AppendToSection("## Review rounds", text); err != nil {
				t.Fatal(err)
			}
		}
		edited := func(old, new string) {
			t.Helper()
			text := h.task.Section("## Review rounds")
			if !strings.Contains(text, old) {
				t.Fatalf("the rounds have no %q to edit:\n%s", old, text)
			}
			if err := h.task.ReplaceSection("## Review rounds", strings.ReplaceAll(text, old, new)); err != nil {
				t.Fatal(err)
			}
		}

		// A CI line and a Conflicts line typed by hand send nothing, so crew
		// sends the red CI and the conflict they name.
		h.pushFromElsewhere(t, "main", "README.md", "moved on\n")
		at := h.originMain(t)
		conflict := "- [ ] Conflicts with main at " + at + "\n"
		typed("- [ ] CI failed on aaaa111: test\n" + conflict)
		h.ciFails("aaaa111", "test")
		h.round(t, "ci-fix", testTask)
		h.pr.Mergeable = "CONFLICTING"
		h.round(t, "catch-up", testTask)

		// With every line naming them taken out, they're still sent.
		edited("- [ ] CI failed on aaaa111: test\n", "")
		edited(conflict, "")
		h.nothingToDo(t, "ci-fix", "the red CI on aaaa111 is reported already")
		h.nothingToDo(t, "catch-up", "the conflict with main at "+at+" is reported already")
		h.mustRun(t, "ci-summary", testTask, "aaaa111", summary)

		// The worker said its branch caused aaaa111, so its round counts, whatever
		// a line typed back, ticked and marked otherwise, says.
		line := "- [x] CI failed on aaaa111: test" + ciNotTheBranch
		typed(line + "\n")
		h.ciFails("bbbb222", "lint")
		if said := h.mustRun(t, "ci-fix", testTask); !strings.Contains(said, "CI is still red on bbbb222 after 1 CI rounds the branch caused") {
			t.Fatalf("with aaaa111's line marked by hand, crew ci-fix said %q", said)
		}

		// The worker says its branch didn't cause aaaa111 after all, so its round
		// doesn't count, with the line's mark taken off by hand: the next red
		// build is a round.
		h.mustRun(t, "ci-summary", "--not-the-branch", testTask, "aaaa111", summary)
		edited(line, "- [x] CI failed on aaaa111: test")
		h.ciFails("cccc333", "e2e")
		h.round(t, "ci-fix", testTask)
	})
}

// checksTheMergedTask: what crew stats, the misses agent and crew review-eval
// read from the task's rounds once its PR has merged.
func (h *roundsHistory) checksTheMergedTask(t *testing.T) {
	if err := h.task.SetStatus(Merged, "crew sync"); err != nil {
		t.Fatal(err)
	}

	stats, err := statsOf(h.task, history{})
	if err != nil {
		t.Fatal(err)
	}
	// Rounds 1 to 4, 7, 8 and 10 hold feedback, and 7 comments among them.
	if stats.rounds != 7 || stats.comments != 7 {
		t.Errorf("crew stats counts %d rounds of feedback and %d comments, want 7 and 7", stats.rounds, stats.comments)
	}

	// tasksToSort leaves a task merged in the current minute for its next run.
	time.Sleep(time.Minute)
	picked, _, err := tasksToSort([]Task{h.task}, time.Time{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var sorted []string
	for _, p := range picked {
		for _, cm := range p.comments {
			sorted = append(sorted, fmt.Sprintf("round %d, after review %d: %s", cm.Round, cm.Review.Number, cm.Comment.name()))
			// The misses agent finds the comment by its name, on its line in the round.
			if !itemNames(t, h.task, cm.Round, cm.Comment.name()) {
				t.Errorf("round %d has no line naming %s", cm.Round, cm.Comment.name())
			}
		}
	}
	// Round 1 came before any review. Round 8 came 30 seconds after review 2,
	// in its minute; a migrated round 8 knows only that minute, and counts as
	// after the review too.
	wantSorted := []string{
		"round 2, after review 1: review 900",
		"round 2, after review 1: comment 111",
		"round 2, after review 1: comment 115",
		"round 7, after review 1: comment 132",
		"round 8, after review 2: comment 150",
		"round 10, after review 2: comment 160",
	}
	if !slices.Equal(sorted, wantSorted) {
		t.Errorf("the misses agent gets\n%q\nwant\n%q", sorted, wantSorted)
	}

	cases, err := evalCases([]Task{h.task})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cases {
		got = append(got, fmt.Sprintf("%s, review %d: %s", c.id, c.review.Number, c.miss))
	}
	wantCases := []string{
		"001-task/round-2/review-900, review 1: Please split this.\n\n### Round 99\n- [ ] CI failed on cccc333: test",
		"001-task/round-2/comment-111, review 1: On `src/search.ts:42`: Rename `f`.\nIt says nothing.",
		"001-task/round-2/comment-115, review 1: Keep the cutover dates.\nThanks.",
		"001-task/round-7/comment-132, review 1: On `src/search.ts:40`: Still `f` here.",
		"001-task/round-8/comment-150, review 2: Sent twice, recorded once.",
		"001-task/round-10/comment-160, review 2: Name it for the domain.",
	}
	if !slices.Equal(got, wantCases) {
		t.Errorf("crew review-eval's cases are\n%q\nwant\n%q", got, wantCases)
	}

	// A review's briefing quotes the comments of the rounds before it, by the
	// same rule: review 1 came between rounds 1 and 2, and review 2 between
	// rounds 7 and 8.
	reviews, err := h.task.AutomatedReviews()
	if err != nil {
		t.Fatal(err)
	}
	round1 := "#### Round 1\n\n> Before any review."
	wantQuoted := []string{
		round1,
		round1 + "\n\n" +
			"#### Round 2\n\n> Please split this.\n> \n> ### Round 99\n> - [ ] CI failed on cccc333: test\n\n" +
			"> Rename `f`.\n> It says nothing.\n\n> Keep the cutover dates.\n> Thanks.\n\n" +
			"#### Round 7\n\n> Still `f` here.",
	}
	for i, want := range wantQuoted {
		briefing, err := evalBriefing(h.task, reviews[i], "/root", 1, "commits")
		if err != nil {
			t.Fatal(err)
		}
		_, quoted, _ := strings.Cut(briefing, "### The user's review comments\n\n")
		quoted, _, _ = strings.Cut(quoted, "\n\n### Commits")
		if quoted != want {
			t.Errorf("review %d's briefing quotes\n%q\nwant\n%q", reviews[i].Number, quoted, want)
		}
	}
}

// itemNames: round n's text in the task file has a checklist item that
// names the comment as name does, "comment 9 — …" or "`a.go:3` — comment 9 —
// …", say.
func itemNames(t *testing.T, task Task, n int, name string) bool {
	t.Helper()
	_, round, _ := strings.Cut(task.Section("## Review rounds"), fmt.Sprintf("### Round %d — ", n))
	round, _, _ = strings.Cut(round, "\n### ")
	for _, l := range strings.Split(round, "\n") {
		item, ok := checklistItem(l)
		if ok && (strings.HasPrefix(item, name+" ") || strings.Contains(item, " — "+name+" ")) {
			return true
		}
	}
	return false
}

// userComment is a comment of the user's, made now.
func userComment(id int, body string) fakeComment {
	return fakeComment{ID: id, Login: "me", Body: body, At: time.Now()}
}

// run runs a crew command as its process would, releasing the ledger lock as
// the process's exit does, and gives back what it said and its error.
func (h *roundsHistory) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	said, err := runCrew(t, h.Crew, args...)
	h.unlock()
	return said, err
}

func (h *roundsHistory) mustRun(t *testing.T, args ...string) string {
	t.Helper()
	said, err := h.run(t, args...)
	if err != nil {
		t.Fatalf("%q: %v\n%s", args, err, said)
	}
	return said
}

var warnedRounds = regexp.MustCompile(`has had (\d+) rounds of review`)

// round runs a command that writes the task's next round, and notes any
// MAX_REVIEW_ROUNDS warning it gave. A round in stopsAfterRecord is recorded
// but not written: the next round's command writes it.
func (h *roundsHistory) round(t *testing.T, args ...string) {
	t.Helper()
	n := h.rounds() + 1
	if slices.Contains(h.stopsAfterRecord, n) {
		h.stopAfterRecord(t, args...)
		if got := h.rounds(); got != n {
			t.Fatalf("round %d wasn't recorded, and the last round recorded is %d", n, got)
		}
		return
	}
	before := len(h.newsSince(time.Unix(0, 0)))
	said := h.mustRun(t, args...)
	for _, item := range h.newsSince(time.Unix(0, 0))[before:] {
		if m := warnedRounds.FindStringSubmatch(item.text); m != nil {
			h.told = append(h.told, fmt.Sprintf("round %d: %s", n, m[1]))
		}
	}
	if got := atoiOr0(h.task.Get("review_rounds")); got != n {
		t.Fatalf("round %d wasn't written, and review_rounds is %d:\n%s", n, got, said)
	}
	if m := warnedRounds.FindStringSubmatch(said); m != nil {
		h.warned = append(h.warned, fmt.Sprintf("round %d: %s", n, m[1]))
	}
}

// rounds is the number of the task's last round, written or only recorded.
func (h *roundsHistory) rounds() int {
	n := atoiOr0(h.task.Get("review_rounds"))
	records, _ := h.task.Records()
	for _, r := range records {
		if r.Round() != nil {
			n = max(n, r.Round().Number)
		}
	}
	return n
}

// stopAfterRecord runs a command that stops once it has written its round's
// record: none of its writes to the ledger after that one land.
func (h *roundsHistory) stopAfterRecord(t *testing.T, args ...string) {
	t.Helper()
	recorded := false
	h.stopWhen(t, func(_ int, path string) bool {
		stop := recorded
		recorded = strings.HasSuffix(path, ".records.jsonl")
		return stop
	}, args...)
}

// nothingToDo runs a command on the task that must find nothing to do, saying
// want.
func (h *roundsHistory) nothingToDo(t *testing.T, command, want string) {
	t.Helper()
	said, err := h.run(t, command, testTask)
	if err == nil || !strings.Contains(said, want) {
		t.Errorf("said %q, %v; want %q", said, err, want)
	}
}

// failToWrite runs a command none of whose writes to the ledger land, so its
// round isn't written.
func (h *roundsHistory) failToWrite(t *testing.T, args ...string) {
	t.Helper()
	rename = func(_, _ string) error { return errors.New("the write didn't land") }
	defer func() { rename = os.Rename }()
	if said, err := h.run(t, args...); err == nil {
		t.Fatalf("the write didn't land, yet the command succeeded:\n%s", said)
	}
}

// automatedReview records the task's automated review n, made now, as the
// pr-review skill does through crew: one with no findings.
func (h *roundsHistory) automatedReview(t *testing.T, n int) {
	t.Helper()
	add(t, h.task, Record{Payload: &AutomatedReview{Number: n, From: "aaaaaaa", Fork: "aaaaaaa", Head: "bbbbbbb", Reviewers: reviewers}})
}

// ciFails moves the PR's head to the commit, whose checks named failed.
func (h *roundsHistory) ciFails(head string, failed ...string) {
	h.pr.Head, h.pr.Failed = head, failed
}

// originMain is main's tip on origin, as a round names it.
func (h *roundsHistory) originMain(t *testing.T) string {
	t.Helper()
	return shortSHA(gitOut(t, h.origin, "rev-parse", "main"))
}
