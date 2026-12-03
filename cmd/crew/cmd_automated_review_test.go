package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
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
	printed := watchTerminal(t)
	err := commands[args[0]](c, args[1:])
	return printed(), err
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
		lines = append(lines, fmt.Sprintf("review %d at %s, %s..%s (fork point %s), Claude reported %v, clean %v, awaiting the user %d",
			r.Number, r.At.Local().Format(logTime), r.From, r.Head, r.Fork, r.ClaudeReported(), r.Clean(), r.AwaitingUser()))
		for _, f := range r.Findings {
			lines = append(lines, fmt.Sprintf("  %d.%d %s split %v flipped %v pre-existing %v must or should fix %v: %q, still open from %d, decided %v, set aside %v",
				r.Number, f.Number, f.Severity, f.Split, f.Flipped, f.PreExisting, f.mustOrShouldFix(), f.Outcome, f.StillOpenFrom, f.Decided, f.SetAside()))
		}
	}
	return lines
}

// decidedReviews are reviewedReviews once the user decided two of the findings
// review 3 left for them, and a fifth review, of the whole PR, repeated two of
// them: the repeat of the one the user decided is decided too.
func decidedReviews() []testReview {
	reviews := slices.Clone(reviewedReviews)
	decided := slices.Clone(reviews[2].findings)
	decided[0].decision, decided[1].decision = "no change", "take it, fixed in fed4321"
	reviews[2].findings = decided
	return append(reviews, testReview{"2026-11-12 09:00", nil, []testFinding{
		{Finding{Severity: SeverityDisputed, Title: "g"}, "left for the user: still open from review 3", "no change"},
		{Finding{Severity: SeverityMustFix, Title: "i"}, "left for the user: still open from review 3", ""},
	}})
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
	// The skill stopped before it finished, and starts its step 8 again,
	// under the same number.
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

// skillCommand is a crew command SKILL.md step 8 records a review with.
var skillCommand = regexp.MustCompile("`(crew (automated-review|finding) [^`]*)`")

// A finding as the skill records it: what it passes crew.
type skillFinding struct{ severity, title, labels string }

// A review as the skill records it, of the task's branch, numbered n.
type skillReview struct {
	n                int
	from, head, fork string
	findings         []skillFinding
}

// recordAsSkill runs SKILL.md step 8 for the review, with the commands as
// written there. It stops after its first stopAfter commands when stopAfter
// isn't -1, as a session cut short would.
func recordAsSkill(t *testing.T, c *Crew, r skillReview, stopAfter int) {
	t.Helper()
	b, err := os.ReadFile("../../.claude/skills/pr-review/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	templates := map[string]string{}
	for _, m := range skillCommand.FindAllStringSubmatch(string(b), -1) {
		if _, seen := templates[m[2]]; !seen {
			templates[m[2]] = m[1]
		}
	}
	for _, name := range []string{"automated-review", "finding"} {
		if templates[name] == "" {
			t.Fatalf("SKILL.md gives no crew %s command", name)
		}
	}
	run := func(template string, values map[string]string, labels string) bool {
		if stopAfter == 0 {
			return false
		}
		if stopAfter > 0 {
			stopAfter--
		}
		values["<task>"] = testTask
		args := quotedWords(strings.TrimPrefix(template, "crew "), values)
		crewPrints(t, c, append(args, strings.Fields(labels)...)...)
		return true
	}
	if !run(templates["automated-review"], map[string]string{"<N>": fmt.Sprint(r.n),
		"<from sha>": r.from, "<HEAD sha>": r.head, "<fork sha>": r.fork, "<count>": fmt.Sprint(len(r.findings))}, "") {
		return
	}
	for _, f := range r.findings {
		if !run(templates["finding"], map[string]string{"<severity>": f.severity, "<title>": f.title}, f.labels) {
			return
		}
	}
}

// quotedWords puts each placeholder's value in a command, and splits it at
// its spaces outside double quotes. A quoted placeholder is one word, spaces
// and all.
func quotedWords(command string, values map[string]string) []string {
	var words []string
	for i, part := range strings.Split(command, `"`) {
		if i%2 == 1 {
			words = append(words, values[part])
			continue
		}
		for placeholder, v := range values {
			part = strings.ReplaceAll(part, placeholder, v)
		}
		words = append(words, strings.Fields(part)...)
	}
	return words
}

// A review recorded as SKILL.md says decides what crew decides from reviews:
// whether one is awaited, which is newest and whether the branch has moved on
// from it, the comments after it, and the range a miss reruns.
func TestSkillRecordsAReview(t *testing.T) {
	f, task, c := reviewCrew(t)
	if err := task.Set("pr", "https://github.com/o/r/pull/1"); err != nil {
		t.Fatal(err)
	}
	if awaited, err := task.AwaitsAutomatedReview("2"); !awaited || err != nil {
		t.Errorf("before any review: awaits one %v, %v; want true", awaited, err)
	}
	recordAsSkill(t, f.Crew, skillReview{1, c[0], c[2], c[0], []skillFinding{
		{"must fix", "a", ""},
		{"should fix", "b", "--split --pre-existing"},
		{"must fix", "c", "--flipped"},
		{"withdrawn", "d", ""},
	}}, -1)
	recordAsSkill(t, f.Crew, skillReview{2, c[2], c[3], c[0], nil}, -1)
	// A round after the reviews, and a rewrite of the branch's last commit.
	doc := strings.Replace(contents(t, task.Doc), "## Log\n", "## Review rounds\n### Round 1 — 2099-01-01 10:00 (PR #1)\n\n- [ ] comment 5 — [link](u5)\n  > Why?\n\n## Log\n", 1)
	if err := os.WriteFile(task.Path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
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
	comments := task.CommentsAfterReview(reviews)
	newest := reviews[len(reviews)-1]
	var after []string
	for _, cm := range comments {
		after = append(after, fmt.Sprintf("round %d after review %d", cm.Round, cm.Review.Number))
	}
	last, _ := lastReviewedRange(reviews)
	got := fmt.Sprintf("awaits review %v, newest %d, stale %v, comments after a review %q, last range %d %s..%s",
		awaited, newest.Number, strings.Contains(staleReview(task, newest, f.repo), "your branch no longer holds"), after, last.Number, last.Fork, last.Head)
	if want := fmt.Sprintf(`awaits review false, newest 2, stale true, comments after a review ["round 1 after review 2"], last range 2 %s..%s`, c[0], c[3]); got != want {
		t.Errorf("crew decides:\n%s\nwant:\n%s", got, want)
	}
}

// reviewRecordFor is the record of review n, with two findings, as crew
// automated-review writes it; findingRecordFor that of its finding n.
func reviewRecordFor(id string, n int) Record {
	return Record{ID: id, By: "crew automated-review", Payload: &AutomatedReview{Number: n, Reviewers: []string{"claude"}, FindingCount: 2}}
}

func findingRecordFor(id, review string, n int) Record {
	return Record{ID: id, By: "crew finding", Payload: &Finding{Review: review, Number: n, Title: id, Severity: SeverityNitpick}}
}

// Reviews and their findings read back in the order of their numbers, in
// whatever order they were recorded: crew migrate records a review from the
// text after the ones recorded since.
func TestReviewRecordsInNumberOrder(t *testing.T) {
	var got []string
	for _, r := range reviewRecords([]Record{reviewRecordFor("r2", 2), findingRecordFor("f22", "r2", 2), findingRecordFor("f21", "r2", 1), reviewRecordFor("r1", 1), findingRecordFor("f12", "r1", 2), findingRecordFor("f11", "r1", 1)}) {
		for _, f := range r.findings {
			got = append(got, fmt.Sprintf("%d.%d", r.AutomatedReview().Number, f.Finding().Number))
		}
	}
	if want := []string{"1.1", "1.2", "2.1", "2.2"}; !slices.Equal(got, want) {
		t.Errorf("findings read back as %q, want %q", got, want)
	}
}

// A review counts once all its findings are recorded: with none or only some
// of them, recordedReviews leaves it out and keeps the whole review before it.
func TestRecordedReviewsCountOnlyWholeReviews(t *testing.T) {
	whole := []Record{reviewRecordFor("r1", 1), findingRecordFor("f11", "r1", 1), findingRecordFor("f12", "r1", 2), reviewRecordFor("r2", 2)}
	for _, c := range []struct {
		name    string
		records []Record
		want    []int
	}{
		{"no findings recorded", whole, []int{1}},
		{"some findings recorded", append(slices.Clone(whole), findingRecordFor("f21", "r2", 1)), []int{1}},
		{"every finding recorded", append(slices.Clone(whole), findingRecordFor("f21", "r2", 1), findingRecordFor("f22", "r2", 2)), []int{1, 2}},
	} {
		var got []int
		for _, r := range recordedReviews(c.records) {
			got = append(got, r.Number)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: reviews %v count, want %v", c.name, got, c.want)
		}
	}
}

// A skill cut short in step 8 runs it again from the start: once it has, the
// review is recorded once, with all its findings. Until then, a review missing
// some of its findings doesn't count, so the first one is still awaited.
func TestSkillRecordsAReviewAgainAfterAStop(t *testing.T) {
	f, task, c := reviewCrew(t)
	if err := task.Set("pr", "https://github.com/o/r/pull/1"); err != nil {
		t.Fatal(err)
	}
	findings := []skillFinding{{"nitpick", "a", ""}, {"fix later", "b", ""}}
	for i, stop := range []struct {
		name   string
		after  int
		counts bool // the review counts before it's recorded again
	}{
		{"after the review", 1, false},
		{"after some findings", 2, false},
		{"after every record", 3, true},
	} {
		review := skillReview{i + 1, c[i], c[i+1], c[0], findings}
		recordAsSkill(t, f.Crew, review, stop.after)
		awaited, err := task.AwaitsAutomatedReview("2")
		if err != nil {
			t.Fatal(err)
		}
		want := i
		if stop.counts {
			want++
		}
		if got := len(recordedOf(t, task)); got != want || awaited != (want == 0) {
			t.Errorf("stopped %s: %d reviews count, awaits review %v; want %d, %v", stop.name, got, awaited, want, want == 0)
		}

		recordAsSkill(t, f.Crew, review, -1)
		recorded := recordedOf(t, task)
		newest := recorded[len(recorded)-1]
		var titles []string
		for _, fd := range newest.Findings {
			titles = append(titles, fd.Title)
		}
		if len(recorded) != i+1 || newest.Number != i+1 || !slices.Equal(titles, []string{"a", "b"}) || !newest.Clean() {
			t.Errorf("stopped %s, then ran again: %d reviews, the newest %d with findings %q, clean %v; want %d, the newest %d with a and b, clean",
				stop.name, len(recorded), newest.Number, titles, newest.Clean(), i+1, i+1)
		}
	}
}

// workerCommand is a crew command implementer.md has the worker record a
// finding's outcome, or the user's decision on it, with.
var workerCommand = regexp.MustCompile("`(crew (outcome|user-decided(?: --undo)?) [^`]*)`")

// What implementer.md's resume rests on: crew show lists a review whose
// findings aren't all recorded, which the skill records again before any
// outcome (crew outcome refuses one until then), a finding with no outcome yet,
// and the decision recorded on it, and the worker compares that with the
// user's. resumeStep is the rule for a finding.
var (
	resumesAReview   = "a review `crew show <task>` lists with findings `not recorded yet` needs step 8 of the `pr-review` skill again, before any outcome"
	resumesAnOutcome = "a finding listed with `no outcome yet` needs step 2"
	resumesADecision = "a finding whose `the user decided` line in `crew show <task>` isn't the user's latest decision on it (for a repeat `still open from review <N>`, on the finding it's still open from) needs"
)

// implementerMD is agents/implementer.md, as a worker reads it.
func implementerMD(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../agents/implementer.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A merge may put a finding's outcome or decision after one made later: the
// one made last stands, whatever its line.
func TestTheOutcomeAndDecisionMadeLastStand(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	later := at.Add(time.Minute)
	got := reviewRecords([]Record{
		{ID: "aaaaaaaa", At: at, Payload: &AutomatedReview{Number: 1}},
		{ID: "ffffffff", At: at, Payload: &Finding{Review: "aaaaaaaa", Number: 1, Severity: "disputed"}},
		{ID: "11111111", At: later, Payload: &FindingOutcome{Finding: "ffffffff", Kind: OutcomeLeftForUser, Text: "left for the user"}},
		{ID: "22222222", At: at, Payload: &FindingOutcome{Finding: "ffffffff", Kind: OutcomeFixed, Text: "fixed in abc1234"}},
		{ID: "33333333", At: later, Payload: &UserDecided{Finding: "ffffffff", Decision: "take it"}},
		{ID: "44444444", At: at, Payload: &UserDecided{Finding: "ffffffff", Decision: "no change"}},
	})[0].findings[0]
	if got.outcome.ID != "11111111" || got.decided.ID != "33333333" {
		t.Errorf("the outcome %s and decision %s stand, want 11111111 and 33333333, the ones made last", got.outcome.ID, got.decided.ID)
	}
}

// A worker's step, as implementer.md has it: an outcome or a decision for a
// finding, given as REVIEW.FINDING.
type workerStep struct{ command, finding, value string }

// recordAsWorker runs the step with implementer.md's command, as written
// there.
func recordAsWorker(t *testing.T, c *Crew, s workerStep) {
	t.Helper()
	var template string
	for _, m := range workerCommand.FindAllStringSubmatch(implementerMD(t), -1) {
		if m[2] == s.command {
			template = m[1]
			break
		}
	}
	if template == "" {
		t.Fatalf("implementer.md gives no crew %s command", s.command)
	}
	crewPrints(t, c, quotedWords(strings.TrimPrefix(template, "crew "), map[string]string{
		"<task>": testTask, "<N>.<k>": s.finding, "<outcome>": s.value, "<their decision>": s.value})...)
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

// Two reviews as the skill records them, and the worker's outcomes for them:
// one fixed, one set aside, and a finding left for the user whose repeat is
// still open in the newest review, beside a new one left for the user there.
// TestReviewsRecordedThroughCrewReadBack has every kind of outcome.
func reviewsForTheWorker(t *testing.T, f testCrew, c []string) []workerStep {
	t.Helper()
	recordAsSkill(t, f.Crew, skillReview{1, c[0], c[1], c[0], []skillFinding{
		{"must fix", "a", ""},
		{"disputed", "b", ""},
		{"should fix", "g", "--split"},
	}}, -1)
	recordAsSkill(t, f.Crew, skillReview{2, c[1], c[2], c[0], []skillFinding{
		{"disputed", "b", ""},
		{"must fix", "h", "--flipped"},
	}}, -1)
	return []workerStep{
		{"outcome", "1.1", "fixed in " + c[3]},
		{"outcome", "1.2", "left for the user"},
		{"outcome", "1.3", "not a defect: `g.go:3` checks it first"},
		{"outcome", "2.1", "left for the user: still open from review 1"},
		{"outcome", "2.2", "left for the user: verdict changed since review 1"},
	}
}

// The user decides finding 1.2, left for them, and so its repeat 2.1 in the
// newest review: implementer.md has the worker record it on both.
var userDecidesB = []workerStep{{"user-decided", "1.2", "no change"}, {"user-decided", "2.1", "no change"}}

// Outcomes and decisions recorded as implementer.md says: the merge check
// counts the newest review's findings left for the user, and drops one once
// the user's decision on it is recorded; stats count what automated review
// couldn't settle on its own, decided or not.
func TestWorkerRecordsOutcomesAndDecisions(t *testing.T) {
	f, task, c := reviewCrew(t)
	steps := reviewsForTheWorker(t, f, c)
	for _, s := range steps {
		recordAsWorker(t, f.Crew, s)
	}
	stats := "stats: 2 reviews, clean after 2, 1 fixed, 2 set aside, 2 left for the user"
	if got, want := decisionFacts(t, task), "merge check: 2 left for the user; "+stats; got != want {
		t.Errorf("with every outcome, crew decides %q, want %q", got, want)
	}
	for _, s := range userDecidesB {
		recordAsWorker(t, f.Crew, s)
	}
	if got, want := decisionFacts(t, task), "merge check: 1 left for the user; "+stats; got != want {
		t.Errorf("once the user decided b, crew decides %q, want %q", got, want)
	}
}

// A worker stopped before a record resumes from crew show alone, as
// implementer.md's resume rule says: a finding with no outcome yet needs its
// outcome, and one whose decision isn't the user's latest needs that decision,
// or the one there taken back. A repeat still open from an earlier finding
// takes the user's decision on that finding, so the worker records it on both.
// That holds for first records and for the user's change of mind and a
// decision taken back. Each stop is one the rule finds, and once resumed, the
// finding is recorded as wanted.
func TestWorkerRecordsAgainAfterAStop(t *testing.T) {
	f, task, c := reviewCrew(t)
	md := implementerMD(t)
	for _, rule := range []string{resumesAReview, resumesAnOutcome, resumesADecision} {
		if !strings.Contains(md, rule) {
			t.Errorf("implementer.md's resume rule doesn't say %q", rule)
		}
	}
	// The user made no decision on 1.1: the worker records one there by mistake.
	mistake := workerStep{"user-decided", "1.1", "take it"}
	steps := slices.Concat(reviewsForTheWorker(t, f, c), userDecidesB, []workerStep{
		{"user-decided", "1.2", "take it"}, // the user's change of mind,
		{"user-decided", "2.1", "take it"}, // and on 2.1, still open from 1.2
		mistake,
		{"user-decided --undo", "1.1", ""}, // and taken back
		{"user-decided", "2.2", "keep it"}, // the user's decision on a flipped finding
	})
	outcomes, decisions := map[string]string{}, map[string]string{}
	for i, s := range steps {
		if s == mistake {
			recordAsWorker(t, f.Crew, s)
			continue
		}
		if s.command == "outcome" {
			outcomes[s.finding] = s.value
		} else {
			decisions[s.finding] = s.value
		}
		w := wanted{outcomes[s.finding], decisions[s.finding]}
		resumed := 0
		for ; ; resumed++ {
			next, ok := resumeStep(s.finding, shownFinding(t, task, s.finding), w)
			if !ok {
				break
			}
			if resumed == 2 {
				t.Fatalf("step %d: resuming %s still needs crew %s after two steps", i+1, s.finding, next.command)
			}
			recordAsWorker(t, f.Crew, next)
		}
		if resumed == 0 {
			t.Errorf("step %d: stopped before recording %s's %s, the resume rule passes over it", i+1, s.finding, s.command)
		}
		if got := shownFinding(t, task, s.finding); got != w {
			t.Errorf("step %d: crew show lists %s with %+v, want %+v", i+1, s.finding, got, w)
		}
	}
}

// wanted is how a finding stands: its outcome, and the user's latest decision
// on it, if any.
type wanted struct{ outcome, decision string }

// shownFinding is how crew show lists finding REVIEW.FINDING: its outcome,
// empty when it has none yet, and the user's decision.
func shownFinding(t *testing.T, task Task, finding string) wanted {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	lines := reviewLines(reviewRecords(records))
	for i, line := range lines {
		rest, ok := strings.CutPrefix(line, "  - "+finding+" [")
		if !ok {
			continue
		}
		// After the severity, which may hold ": ", comes "<title>: <outcome>".
		_, rest, _ = strings.Cut(rest, "] ")
		_, outcome, _ := strings.Cut(rest, ": ")
		if outcome == "no outcome yet" {
			outcome = ""
		}
		var decision string
		if i+1 < len(lines) {
			decision, _ = strings.CutPrefix(lines[i+1], "    - the user decided: ")
			if decision == lines[i+1] {
				decision = ""
			}
		}
		return wanted{outcome, decision}
	}
	t.Fatalf("crew show lists no finding %s", finding)
	return wanted{}
}

// resumeStep is the step implementer.md's resume rule finds for a finding from
// how crew show lists it, if any: one with no outcome yet needs its outcome;
// one whose decision isn't the user's latest needs it recorded, or, when the
// user made none, the one there taken back.
func resumeStep(finding string, shown, w wanted) (workerStep, bool) {
	switch {
	case shown.outcome == "":
		return workerStep{"outcome", finding, w.outcome}, true
	case shown.decision == w.decision:
		return workerStep{}, false
	case w.decision == "":
		return workerStep{"user-decided --undo", finding, ""}, true
	default:
		return workerStep{"user-decided", finding, w.decision}, true
	}
}
