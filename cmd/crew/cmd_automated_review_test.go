package main

import (
	"fmt"
	"io"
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

// runCrew runs a crew command and returns what it printed.
func runCrew(t *testing.T, c *Crew, args ...string) (string, error) {
	t.Helper()
	stdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	err = commands[args[0]](c, args[1:])
	os.Stdout = stdout
	w.Close()
	out, _ := io.ReadAll(r)
	r.Close()
	return string(out), err
}

// crewPrints runs a crew command that must succeed, and returns what it printed.
func crewPrints(t *testing.T, c *Crew, args ...string) string {
	t.Helper()
	out, err := runCrew(t, c, args...)
	if err != nil {
		t.Fatalf("crew %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out)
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

// reviewFacts is each review, then each of its findings, as a line of the facts
// crew decides from.
func reviewFacts(reviews []AutomatedReview) []string {
	var lines []string
	for _, r := range reviews {
		lines = append(lines, fmt.Sprintf("review %d at %s, %s..%s (fork point %s), Claude reported %v, clean %v",
			r.Number, r.At.Local().Format(logTime), r.From, r.Head, r.Fork, r.ClaudeReported(), r.Clean()))
		for _, f := range r.Findings {
			lines = append(lines, fmt.Sprintf("  %d.%d %s split %v flipped %v pre-existing %v must or should fix %v",
				r.Number, f.Number, f.Severity, f.Split, f.Flipped, f.PreExisting, f.mustOrShouldFix()))
		}
	}
	return lines
}

// withOutcomesOf gives each recorded finding the outcome the text gives it:
// crew doesn't record outcomes yet, and a review's Clean rests on them.
func withOutcomesOf(text, recorded []AutomatedReview) []AutomatedReview {
	for i := range min(len(text), len(recorded)) {
		for j := range min(len(text[i].Findings), len(recorded[i].Findings)) {
			recorded[i].Findings[j].Outcome = text[i].Findings[j].Outcome
		}
	}
	return recorded
}

// reviewHeading matches the heading of an automated review in reviewedTask.
var reviewHeading = regexp.MustCompile(`### Automated review (\d+) — [^\n]*\n`)

// reviewedTask's reviews, recorded through crew, read back with the values the
// text gives once the skill writes it under crew's headings, with the commits
// each review read.
func TestRecordedReviewsReadBackAsTheText(t *testing.T) {
	f, task, c := reviewCrew(t)
	type finding struct{ severity, title, labels string }
	headings := map[string]string{}
	for _, r := range []struct {
		from, head int
		failed     string
		findings   []finding
	}{
		{0, 1, "", []finding{{"must fix", "a", ""}, {"should fix", "b", "--split --pre-existing"}, {"nitpick", "c", ""}, {"fix later", "d", ""}}},
		{1, 2, "claude", []finding{{"nitpick", "e", ""}, {"withdrawn", "f", ""}}},
		{2, 3, "codex", []finding{{"disputed", "g", ""}, {"must fix", "h", "--pre-existing"}, {"must fix", "i", "--flipped"}, {"nitpick", "j", ""}}},
		{3, 4, "", nil},
	} {
		n := fmt.Sprint(len(headings) + 1)
		args := []string{"automated-review", testTask, n, c[r.from] + ".." + c[r.head], "--fork", c[0],
			"--reviewers", "claude,codex", "--findings", fmt.Sprint(len(r.findings))}
		if r.failed != "" {
			args = append(args, "--failed", r.failed)
		}
		headings[n] = crewPrints(t, f.Crew, args...) + "\n\n- Range: `" + c[r.from] + ".." + c[r.head] +
			"`, 1 commit on `" + testBranch + "` (fork point `" + c[0] + "`)\n"
		for i, fd := range r.findings {
			args := append([]string{"finding", testTask, fd.severity, fd.title}, strings.Fields(fd.labels)...)
			if got, want := crewPrints(t, f.Crew, args...), fmt.Sprintf("%s.%d", n, i+1); got != want {
				t.Errorf("crew finding printed %q, want %q", got, want)
			}
		}
	}
	written := reviewHeading.ReplaceAllStringFunc(reviewedTask, func(h string) string {
		return headings[reviewHeading.FindStringSubmatch(h)[1]]
	})
	text := Task{docWith(t, written)}.AutomatedReviews()

	got := reviewFacts(withOutcomesOf(text, recordedOf(t, task)))
	if want := reviewFacts(text); !slices.Equal(got, want) {
		t.Errorf("recorded:\n%s\nwant, as the text gives them:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(got) != 4+10 {
		t.Errorf("read back %d reviews and findings, want 4 and 10", len(got))
	}
}

// refuses runs a crew command that must refuse, saying want, and leave the
// ledger as it was.
func refuses(t *testing.T, f testCrew, task Task, want string, args ...string) {
	t.Helper()
	records, _ := os.ReadFile(task.RecordsPath())
	head := gitOut(t, f.Home, "rev-parse", "HEAD")
	_, err := runCrew(t, f.Crew, args...)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("crew %s: %v; want it to refuse, saying %q", strings.Join(args, " "), err, want)
	}
	if after, _ := os.ReadFile(task.RecordsPath()); string(after) != string(records) {
		t.Errorf("crew %s changed the records:\n%s", strings.Join(args, " "), after)
	}
	if after := gitOut(t, f.Home, "rev-parse", "HEAD"); after != head {
		t.Errorf("crew %s committed to the ledger", strings.Join(args, " "))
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

// A review is the next one, after those in the text and those recorded, or the
// newest recorded one recorded anew, which stands in for it, findings and all.
func TestAutomatedReviewNumbers(t *testing.T) {
	f, task, c := reviewCrew(t)
	if err := os.WriteFile(task.Path, []byte(strings.Replace(contents(t, task.Doc), "## Log\n",
		"## Automated reviews\n\n### Automated review 1 — 2026-11-10 10:00\n\nNo findings.\n\n## Log\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	review := func(n, from, head string, findings int) []string {
		return []string{"automated-review", testTask, n, from + ".." + head, "--fork", c[0], "--reviewers", "claude", "--findings", fmt.Sprint(findings)}
	}
	refuses(t, f, task, "next automated review is 2, not 1", review("1", c[0], c[1], 0)...)
	refuses(t, f, task, "next automated review is 2, not 3", review("3", c[0], c[1], 0)...)

	crewPrints(t, f.Crew, review("2", c[0], c[1], 2)...)
	crewPrints(t, f.Crew, "finding", testTask, "must fix", "a")
	// The skill stopped before the text, and starts its step 8 again.
	crewPrints(t, f.Crew, review("2", c[0], c[1], 1)...)
	if got := crewPrints(t, f.Crew, "finding", testTask, "nitpick", "b"); got != "2.1" {
		t.Errorf("the review recorded anew numbers its finding %s, want 2.1", got)
	}
	refuses(t, f, task, "review 2 has all 1 of its findings recorded", "finding", testTask, "nitpick", "c")

	reviews := recordedOf(t, task)
	if len(reviews) != 1 || len(reviews[0].Findings) != 1 || reviews[0].Findings[0].Title != "b" {
		t.Errorf("recorded reviews = %+v, want review 2 recorded anew, with its one finding b", reviews)
	}
	crewPrints(t, f.Crew, review("3", c[1], c[2], 0)...)
	refuses(t, f, task, "next automated review is 4, not 2", review("2", c[0], c[1], 0)...)
}

// A recorded review isn't clean until all of its findings are recorded.
func TestCleanWaitsForEveryFinding(t *testing.T) {
	r := AutomatedReview{FindingCount: 2, Findings: []Finding{{Severity: SeverityNitpick}}}
	if r.Clean() {
		t.Error("a review with one of its two findings recorded is clean")
	}
	r.Findings = append(r.Findings, Finding{Severity: SeverityNitpick})
	if !r.Clean() {
		t.Error("a review with both its nitpicks recorded isn't clean")
	}
}

// A finding's labels go on a severity a reviewer holds it at, and flipped goes
// alone, on must fix or should fix.
func TestFindingRefusesLabelsItsSeverityCantCarry(t *testing.T) {
	for _, c := range []struct {
		f    Finding
		want string
	}{
		{Finding{Severity: SeverityWithdrawn, Split: true}, "a withdrawn finding isn't held"},
		{Finding{Severity: SeverityDisputed, PreExisting: true}, "a disputed finding isn't held"},
		{Finding{Severity: SeverityMustFix, Flipped: true, PreExisting: true}, "goes on its Verdict line"},
		{Finding{Severity: SeverityNitpick, Flipped: true}, "not one at nitpick"},
	} {
		c.f.Review, c.f.Number, c.f.Title = "aaaaaaaa", 1, "a"
		if err := c.f.check(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.f, err, c.want)
		}
	}
	for _, f := range []Finding{
		{Severity: SeverityShouldFix, Split: true, PreExisting: true},
		{Severity: SeverityShouldFix, Flipped: true},
	} {
		f.Review, f.Number, f.Title = "aaaaaaaa", 1, "a"
		if err := f.check(); err != nil {
			t.Errorf("%+v: %v", f, err)
		}
	}
}
