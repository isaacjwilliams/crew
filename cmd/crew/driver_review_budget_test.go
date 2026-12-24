package main

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// passRecords are a task's moves and reviews, in the order they were made.
type passRecords struct {
	testRecords
	ran int // the reviews recorded so far
}

func (p *passRecords) move(t *testing.T, at time.Time, move string) {
	t.Helper()
	// A step this crew doesn't have still counts.
	p.add(t, at.Format(logTime), &Stepped{Step: "since-dropped", Move: move})
}

func (p *passRecords) review(t *testing.T, at time.Time) {
	t.Helper()
	p.ran++
	p.reviews(t, p.ran, testReview{at: at.Format(logTime)})
}

// The next review is counted from the move that started the pass, by the order
// of the records and not by their times. A pass the user or a judge asked for
// has at least one review.
func TestReviewBudget(t *testing.T) {
	noon := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	// Each case skews the clock on the earlier pass, or on the move that starts
	// this one. The reviews after that move are always timed at noon.
	clocks := map[string]struct{ earlier, start time.Duration }{
		"on time":                           {0, 0},
		"the start a minute ahead":          {0, time.Minute},
		"the start a day ahead":             {0, 24 * time.Hour},
		"an earlier pass's, a minute ahead": {time.Minute, 0},
		"an earlier pass's, a day ahead":    {24 * time.Hour, 0},
	}
	// Each review comes with a move in and out of it, neither of which starts a
	// pass.
	within := [][2]string{{"Found", "ReviewAgain"}, {"Fixed", "AllHeldForReview"}}
	for move, asked := range map[string]bool{moveOpened: false, moveReviewAsked: true, moveRefusedNoReview: false, moveNeedsReview: true} {
		for clock, ahead := range clocks {
			for ran := range 3 {
				t.Run(fmt.Sprintf("%s, %d run, %s", move, ran, clock), func(t *testing.T) {
					var p passRecords
					p.move(t, noon.Add(ahead.earlier), moveOpened)
					p.review(t, noon.Add(ahead.earlier))
					p.review(t, noon.Add(ahead.earlier))
					p.move(t, noon.Add(ahead.start), move)
					for _, moves := range within[:ran] {
						p.review(t, noon)
						p.move(t, noon, moves[0])
						p.move(t, noon, moves[1])
					}
					records := setAfter(nil, p.testRecords)
					leftOfTwo, leftWhenTurnedOff := ran < 2, asked && ran == 0
					for limit, left := range map[int]bool{2: leftOfTwo, 0: leftWhenTurnedOff} {
						if review, got := reviewBudget(records, limit); review != ran+1 || got != left {
							t.Errorf("AUTO_REVIEWS=%d: the next review is %d, left %t; want %d, %t", limit, review, got, ran+1, left)
						}
					}
				})
			}
		}
	}
}

// A review counts once all its findings are recorded, and once however often
// it was recorded.
func TestReviewBudgetCountsWholeReviews(t *testing.T) {
	const at = "2026-12-01 12:00"
	var p passRecords
	p.add(t, at, &Stepped{Step: worker.OpeningPR{}.Name(), Move: moveOpened})
	nextIs := func(want int) {
		t.Helper()
		if review, _ := reviewBudget(setAfter(nil, p.testRecords), 3); review != want {
			t.Errorf("the next review is %d, want %d", review, want)
		}
	}
	// record records the review of one finding, without the finding.
	record := func(replaces string) (review string) {
		return p.add(t, at, &AutomatedReview{Number: 1, From: "f1", Fork: "f1", Head: "h1", Reviewers: reviewers,
			FindingCount: 1, Replaces: replaces})
	}
	finding := func(review string) {
		p.add(t, at, &Finding{Review: review, Number: 1, Severity: SeverityNitpick, Title: "a finding"})
	}
	first := record("")
	nextIs(1) // its finding isn't recorded
	finding(first)
	nextIs(2)
	again := record(first)
	nextIs(1)
	finding(again)
	nextIs(2)
}

// The driver counts to the task's own AUTO_REVIEWS, and gives no count when it
// can't read the task's records.
func TestNextInPass(t *testing.T) {
	passTask := func(t *testing.T, keys ...string) (driver, Task) {
		f := newTestCrew(t, "git")
		f.setting(t, "AUTO_REVIEWS=2")
		task := f.task(t, keys...)
		if err := writeLedgerFormat(task.projectDir()); err != nil {
			t.Fatal(err)
		}
		return driver{Crew: f.Crew, task: task}, task
	}
	for name, c := range map[string]struct {
		keys   []string
		move   string // the one on record, with a review after it, if any
		review int
		left   bool
	}{
		"one of the project's two has run": {nil, moveOpened, 2, true},
		"the task's own count is none":     {[]string{"auto_review: no"}, moveOpened, 2, false},
		"no pass on record":                {nil, "", 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			d, task := passTask(t, c.keys...)
			if c.move != "" {
				add(t, task, Record{Payload: &Stepped{Step: worker.GatheringEvidence{}.Name(), Move: c.move}})
				add(t, task, Record{Payload: &AutomatedReview{Number: 1, From: "f1", Fork: "f1", Head: "h1", Reviewers: reviewers}})
			}
			if review, left, err := d.nextInPass(); err != nil || review != c.review || left != c.left {
				t.Errorf("nextInPass() = %d, %t, %v; want %d, %t", review, left, err, c.review, c.left)
			}
		})
	}
	t.Run("records crew can't read", func(t *testing.T) {
		d, task := passTask(t)
		if err := os.WriteFile(task.RecordsPath(), []byte("typed by hand\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if review, left, err := d.nextInPass(); err == nil || review != 0 || left {
			t.Errorf("nextInPass() = %d, %t, %v; want no count and an error", review, left, err)
		}
	})
}
