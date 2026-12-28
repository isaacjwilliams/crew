package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// reviewCrew is a crew with its task, whose branch holds four commits since it
// forked from main. It returns them after the fork point.
func reviewCrew(t *testing.T) (testCrew, Task, []string) {
	t.Helper()
	f := newTestCrew(t, "git")
	task := f.task(t)
	g := gitRepo{t, f.worktree()}
	commits := []string{g.git("rev-parse", "HEAD")}
	for i := range 4 {
		commits = append(commits, g.commit(fmt.Sprint("commit ", i+1)))
	}
	return f, task, commits
}

// recordedOf reads the task's reviews from its records.
func recordedOf(t *testing.T, task Task) []AutomatedReview {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	return recordedReviews(records)
}

// withoutRanges is the facts with each review's time and range left out.
func withoutRanges(facts []string) []string {
	out := make([]string, len(facts))
	for i, f := range facts {
		out[i] = reviewTimeAndRange.ReplaceAllString(f, "")
	}
	return out
}

var reviewTimeAndRange = regexp.MustCompile(` at [^,]*, \S+\.\.\S+ \(fork point \S*\),`)

// decidedReviews, recorded through crew's commands, read back as their
// records do, and crew prints the outcome and decision it recorded.
func TestReviewsRecordedThroughCrewReadBack(t *testing.T) {
	f, task, c := reviewCrew(t)
	reviews := decidedReviews()
	for i, r := range reviews {
		n := fmt.Sprint(i + 1)
		from, head := c[0], c[4] // review 5 reads the whole PR
		if i < 4 {
			from, head = c[i], c[i+1]
		}
		args := []string{"automated-review", testTask, n, from + ".." + head, "--fork", c[0],
			"--reviewers", "claude,codex", "--findings", fmt.Sprint(len(r.findings))}
		if len(r.failed) > 0 {
			args = append(args, "--failed", strings.Join(r.failed, ","))
		}
		crewPrints(t, f.Crew, args...)
		for k, fd := range r.findings {
			args := []string{"finding", testTask, string(fd.Severity), fd.Title}
			for label, on := range map[string]bool{"--split": fd.Split, "--flipped": fd.Flipped, "--pre-existing": fd.PreExisting} {
				if on {
					args = append(args, label)
				}
			}
			if got, want := crewPrints(t, f.Crew, args...), fmt.Sprintf("%s.%d", n, k+1); got != want {
				t.Errorf("crew finding printed %q, want %q", got, want)
			}
		}
		for k, fd := range r.findings {
			name := fmt.Sprintf("%s.%d", n, k+1)
			if fd.outcome == "" {
				continue
			}
			if got, want := crewPrints(t, f.Crew, "outcome", testTask, name, fd.outcome), "- Outcome: "+fd.outcome; got != want {
				t.Errorf("crew outcome %s printed %q, want %q", name, got, want)
			}
			if fd.decision == "" {
				continue
			}
			if got, want := crewPrints(t, f.Crew, "user-decided", testTask, name, fd.decision), name+": the user decided: "+fd.decision; got != want {
				t.Errorf("crew user-decided %s printed %q, want %q", name, got, want)
			}
		}
	}

	recorded := recordedOf(t, task)
	got := withoutRanges(reviewFacts(recorded))
	want := withoutRanges(reviewFacts(recordedOf(t, recordReviews(t, learnTask(t, "# A\n"), reviews...))))
	if !slices.Equal(got, want) {
		t.Errorf("recorded through crew:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(got) != 5+12 {
		t.Errorf("read back %d reviews and findings, want 5 and 12", len(got))
	}
	// Review 3 waits on the user for the flipped finding alone, and review 5
	// for its repeat.
	if got := []int{recorded[2].AwaitingUser(), recorded[4].AwaitingUser()}; !slices.Equal(got, []int{1, 1}) {
		t.Errorf("reviews 3 and 5 await the user on %v findings, want 1 each", got)
	}
}

func TestFindingRefusesAnUnknownSeverity(t *testing.T) {
	f, task, c := reviewCrew(t)
	crewPrints(t, f.Crew, "automated-review", testTask, "1", c[0]+".."+c[1], "--fork", c[0], "--reviewers", "claude", "--findings", "1")
	refuses(t, f, task, "'critical' isn't a severity crew knows", "finding", testTask, "critical", "a")
}

func TestFindingRefusesBeforeAReview(t *testing.T) {
	f, task, _ := reviewCrew(t)
	refuses(t, f, task, "has no automated review recorded", "finding", testTask, "nitpick", "a")
}

func TestAutomatedReviewRefusesARangeItCantResolve(t *testing.T) {
	f, task, c := reviewCrew(t)
	refuses(t, f, task, "can't find a commit 'nope'",
		"automated-review", testTask, "1", "nope.."+c[1], "--fork", c[0], "--reviewers", "claude", "--findings", "0")
}

func TestAutomatedReviewRefusesARangeOffTheBranch(t *testing.T) {
	f, task, c := reviewCrew(t)
	elsewhere := gitRepo{t, f.repo}.commit("on main")
	refuses(t, f, task, "isn't on "+testBranch,
		"automated-review", testTask, "1", c[0]+".."+elsewhere, "--fork", c[0], "--reviewers", "claude", "--findings", "0")
}

func TestAutomatedReviewRefusesAReviewerItDoesntKnow(t *testing.T) {
	f, task, c := reviewCrew(t)
	refuses(t, f, task, "'gemini' isn't a reviewer crew knows",
		"automated-review", testTask, "1", c[0]+".."+c[1], "--fork", c[0], "--reviewers", "claude,gemini", "--findings", "0")
}

func TestAutomatedReviewRefusesAFailedReviewerItDoesntKnow(t *testing.T) {
	f, task, c := reviewCrew(t)
	refuses(t, f, task, "'gemini' isn't a reviewer crew knows",
		"automated-review", testTask, "1", c[0]+".."+c[1], "--fork", c[0], "--reviewers", "claude", "--failed", "gemini", "--findings", "0")
}

func TestAutomatedReviewRefusesAFailedReviewerThatDidntRun(t *testing.T) {
	f, task, c := reviewCrew(t)
	refuses(t, f, task, "'codex' failed but isn't among the reviewers",
		"automated-review", testTask, "1", c[0]+".."+c[1], "--fork", c[0], "--reviewers", "claude", "--failed", "codex", "--findings", "0")
}

// The range is commits of the branch in order: the fork point, then FROM, then
// HEAD, with a commit between them.
func TestAutomatedReviewRefusesARangeOutOfOrder(t *testing.T) {
	f, task, c := reviewCrew(t)
	review := func(rng, fork string) []string {
		return []string{"automated-review", testTask, "1", rng, "--fork", fork, "--reviewers", "claude", "--findings", "0"}
	}
	refuses(t, f, task, "holds no commits", review(c[1]+".."+c[1], c[0])...)
	refuses(t, f, task, "doesn't come before", review(c[2]+".."+c[1], c[0])...)
	refuses(t, f, task, "the fork point "+c[2]+" doesn't come before", review(c[1]+".."+c[3], c[2])...)
}

// A review is the next one, or the newest recorded anew while the worker has
// recorded no outcome for it: the new record stands in for the old one,
// findings and all. The newest is recorded anew, not followed, while some of
// its findings aren't recorded. A review heading typed in the task file counts for
// nothing.
func TestAutomatedReviewNumbers(t *testing.T) {
	f, task, c := reviewCrew(t)
	review := func(n, from, head string, findings int) []string {
		return []string{"automated-review", testTask, n, from + ".." + head, "--fork", c[0], "--reviewers", "claude", "--findings", fmt.Sprint(findings)}
	}
	refuses(t, f, task, "next automated review is 1, not 2", review("2", c[0], c[1], 0)...)

	crewPrints(t, f.Crew, review("1", c[0], c[1], 2)...)
	crewPrints(t, f.Crew, "finding", testTask, "must fix", "a")
	// Recording stopped partway, and starts again under the same number.
	refuses(t, f, task, "review 1 of "+testTask+" has 1 of its 2 findings not recorded yet: record it again as review 1, not review 2", review("2", c[1], c[2], 0)...)
	crewPrints(t, f.Crew, review("1", c[0], c[1], 1)...)
	if got := crewPrints(t, f.Crew, "finding", testTask, "nitpick", "b"); got != "1.1" {
		t.Errorf("the review recorded anew numbers its finding %s, want 1.1", got)
	}
	refuses(t, f, task, "review 1 has all 1 of its findings recorded", "finding", testTask, "nitpick", "c")
	reviews := recordedOf(t, task)
	if len(reviews) != 1 || len(reviews[0].Findings) != 1 || reviews[0].Findings[0].Title != "b" {
		t.Errorf("recorded reviews = %+v, want review 1 recorded anew, with its one finding b", reviews)
	}
	refuses(t, f, task, "next automated review is 2, or 1 again to record it anew, not 3", review("3", c[1], c[2], 0)...)

	// Once the worker has acted on one of its findings, it stands.
	crewPrints(t, f.Crew, "outcome", testTask, "1.1", "recorded")
	refuses(t, f, task, "next automated review is 2, not 1", review("1", c[0], c[1], 0)...)

	if err := os.WriteFile(task.Path, []byte(strings.Replace(contents(t, task.Doc), "## Log\n",
		"## Automated reviews\n\n### Automated review 2 — 2026-11-30 10:00\n\nNo findings.\n\n## Log\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	crewPrints(t, f.Crew, review("2", c[1], c[2], 0)...)
}

// A finding as crew finding takes it.
type commandFinding struct{ severity, title, labels string }

// A review as the two commands record it, of the task's branch, numbered n.
type commandReview struct {
	n                int
	from, head, fork string
	findings         []commandFinding
}

func recordByCommand(t *testing.T, c *Crew, r commandReview) {
	t.Helper()
	crewPrints(t, c, "automated-review", testTask, fmt.Sprint(r.n), r.from+".."+r.head,
		"--fork", r.fork, "--reviewers", "claude", "--findings", fmt.Sprint(len(r.findings)))
	for _, f := range r.findings {
		crewPrints(t, c, append([]string{"finding", testTask, f.severity, f.title}, strings.Fields(f.labels)...)...)
	}
}

// A review recorded by the commands decides what crew decides from reviews:
// whether one is awaited, which is newest and whether the branch has moved on
// from it, the comments after it, and the range a miss reruns.
func TestRecordedReviewsDecideWhatCrewDoesNext(t *testing.T) {
	f, task, c := reviewCrew(t)
	if err := task.Set("pr", "https://github.com/o/r/pull/1"); err != nil {
		t.Fatal(err)
	}
	if awaited, err := task.AwaitsAutomatedReview("2"); !awaited || err != nil {
		t.Errorf("before any review: awaits one %v, %v; want true", awaited, err)
	}
	recordByCommand(t, f.Crew, commandReview{1, c[0], c[2], c[0], []commandFinding{
		{"must fix", "a", ""},
		{"should fix", "b", "--split --pre-existing"},
		{"must fix", "c", "--flipped"},
		{"withdrawn", "d", ""},
	}})
	recordByCommand(t, f.Crew, commandReview{2, c[2], c[3], c[0], nil})
	// A round after the reviews, and a rewrite of the branch's last commit.
	recordRounds(t, task, testRound{"2099-01-01 10:00", Round{Number: 1, PR: "1", Comments: []UserComment{convo("5", "Why?")}}})
	gitRepo{t, f.worktree()}.git("reset", "-q", "--hard", c[2])

	reviews := recordedOf(t, task)
	var findings []string
	for _, fd := range reviews[0].Findings {
		findings = append(findings, fd.Title+" at "+fd.agreed())
	}
	if want := []string{"a at must fix", "b at split: held at pre-existing: should fix", "c at flipped: must fix", "d at withdrawn"}; !slices.Equal(findings, want) {
		t.Errorf("review 1's findings = %q, want %q", findings, want)
	}
	awaited, err := task.AwaitsAutomatedReview("2")
	if err != nil {
		t.Fatal(err)
	}
	comments, err := task.CommentsAfterReview(reviews)
	if err != nil {
		t.Fatal(err)
	}
	newest := reviews[len(reviews)-1]
	var after []string
	for _, cm := range comments {
		after = append(after, fmt.Sprintf("round %d after review %d", cm.Round, cm.Review.Number))
	}
	got := fmt.Sprintf("awaits review %v, newest %d, stale %v, comments after a review %q",
		awaited, newest.Number, strings.Contains(staleReview(task, newest, f.repo), "your branch no longer holds"), after)
	if want := `awaits review false, newest 2, stale true, comments after a review ["round 1 after review 2"]`; got != want {
		t.Errorf("crew decides:\n%s\nwant:\n%s", got, want)
	}
}

// decisionFacts is what crew decides from a task's reviews: the merge check's
// count of findings left for the user, and the automated-review stats.
func decisionFacts(t *testing.T, task Task) string {
	t.Helper()
	s, err := statsOf(task, history{})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("merge check: %d left for the user; stats: %d reviews, clean after %d, %d fixed, %d set aside, %d left for the user",
		awaitingUser(recordedOf(t, task)), s.reviews, s.cleanAfter, s.fixed, s.setAside, s.leftForUser)
}

// Two reviews' outcomes and the user's decisions: the merge check counts the
// newest review's findings left for the user, and drops one once the user's
// decision on it is recorded; stats count what automated review couldn't
// settle on its own, decided or not. TestReviewsRecordedThroughCrewReadBack has
// every kind of outcome.
func TestOutcomesAndDecisionsSettleFindings(t *testing.T) {
	f, task, c := reviewCrew(t)
	recordByCommand(t, f.Crew, commandReview{1, c[0], c[1], c[0], []commandFinding{
		{"must fix", "a", ""},
		{"disputed", "b", ""},
		{"should fix", "g", "--split"},
	}})
	recordByCommand(t, f.Crew, commandReview{2, c[1], c[2], c[0], []commandFinding{
		{"disputed", "b", ""},
		{"must fix", "h", "--flipped"},
	}})
	for _, o := range []struct{ finding, outcome string }{
		{"1.1", "fixed in " + c[3]},
		{"1.2", "left for the user"},
		{"1.3", "not a defect: `g.go:3` checks it first"},
		{"2.1", "left for the user: still open from review 1"},
		{"2.2", "left for the user: verdict changed since review 1"},
	} {
		crewPrints(t, f.Crew, "outcome", testTask, o.finding, o.outcome)
	}
	stats := "stats: 2 reviews, clean after 2, 1 fixed, 2 set aside, 2 left for the user"
	if got, want := decisionFacts(t, task), "merge check: 2 left for the user; "+stats; got != want {
		t.Errorf("with every outcome, crew decides %q, want %q", got, want)
	}
	// The user decides b, left for them in review 1 and still open in review 2.
	for _, finding := range []string{"1.2", "2.1"} {
		crewPrints(t, f.Crew, "user-decided", testTask, finding, "no change")
	}
	if got, want := decisionFacts(t, task), "merge check: 1 left for the user; "+stats; got != want {
		t.Errorf("once the user decided b, crew decides %q, want %q", got, want)
	}
}
