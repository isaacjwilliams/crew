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

// withOutcomesOf gives each recorded finding the outcome the text gives it, for
// a review recorded as the skill records it: the worker records outcomes, after
// the skill, and a review's Clean rests on them.
func withOutcomesOf(text, recorded []AutomatedReview) []AutomatedReview {
	for i := range min(len(text), len(recorded)) {
		for j := range min(len(text[i].Findings), len(recorded[i].Findings)) {
			f, from := &recorded[i].Findings[j], text[i].Findings[j]
			f.Outcome, f.StillOpenFrom, f.Decided = from.Outcome, from.StillOpenFrom, from.Decided
		}
	}
	return recorded
}

// reviewHeading matches the heading of an automated review in reviewedTask.
var reviewHeading = regexp.MustCompile(`### Automated review (\d+) — [^\n]*\n`)

// decidedReviewedTask is reviewedTask once the user decided two of the
// findings review 3 left for them, and a fifth review repeated two of them:
// the repeat of the one the user decided is decided too.
var decidedReviewedTask = strings.NewReplacer(
	"- Outcome: left for the user\n", "- Outcome: left for the user; decided by the user: no change\n",
	"- Outcome: left for the user: pre-existing, proposal 013-h.md\n", "- Outcome: left for the user: pre-existing, proposal 013-h.md; decided by the user: take it, fixed in fed4321\n",
	"## Review rounds", "### Automated review 5 — 2026-11-12 09:00\n\n- Reviewers: Claude reviewer\n\n"+
		"#### 1. [must fix] g — `g.go:7`\n- Earlier: repeat of review 3 #1\n- Agreed severity: disputed\n- Outcome: left for the user: still open from review 3; decided by the user: no change\n\n"+
		"#### 2. [must fix] i — `i.go:9`\n- Earlier: repeat of review 3 #3\n- Agreed severity: must fix\n- Outcome: left for the user: still open from review 3\n\n"+
		"## Review rounds",
).Replace(reviewedTask)

// decidedReviewedTask's reviews, recorded through crew with their findings'
// outcomes and the user's decisions, read back with the values the text gives
// once the skill and the worker write it in the lines crew prints, with the
// commits each review read.
func TestRecordedReviewsReadBackAsTheText(t *testing.T) {
	f, task, c := reviewCrew(t)
	type finding struct{ severity, title, labels, outcome, decision string }
	headings := map[string]string{}
	for _, r := range []struct {
		from, head int
		failed     string
		findings   []finding
	}{
		{0, 1, "", []finding{
			{"must fix", "a", "", "fixed in abc1234", ""},
			{"should fix", "b", "--split --pre-existing", "not a defect: `b.go:2` checks it first", ""},
			{"nitpick", "c", "", "recorded", ""},
			{"fix later", "d", "", "proposal 012-d.md", ""},
		}},
		{1, 2, "claude", []finding{{"nitpick", "e", "", "fixed in def5678", ""}, {"withdrawn", "f", "", "withdrawn in round 1", ""}}},
		{2, 3, "codex", []finding{
			{"disputed", "g", "", "left for the user", "no change"},
			{"must fix", "h", "--pre-existing", "left for the user: pre-existing, proposal 013-h.md", "take it, fixed in fed4321"},
			{"must fix", "i", "--flipped", "left for the user: verdict changed since review 2", ""},
			{"nitpick", "j", "", "", ""},
		}},
		{3, 4, "", nil},
		{0, 4, "", []finding{
			{"disputed", "g", "", "left for the user: still open from review 3", "no change"},
			{"must fix", "i", "", "left for the user: still open from review 3", ""},
		}},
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
		for i, fd := range r.findings {
			name := fmt.Sprintf("%s.%d", n, i+1)
			if fd.outcome == "" {
				continue
			}
			line := crewPrints(t, f.Crew, "outcome", testTask, name, fd.outcome)
			if fd.decision != "" {
				line = crewPrints(t, f.Crew, "user-decided", testTask, name, fd.decision)
			}
			if !strings.Contains(decidedReviewedTask, line+"\n") {
				t.Errorf("finding %s's line, %q, isn't the one the text has", name, line)
			}
		}
	}
	written := reviewHeading.ReplaceAllStringFunc(decidedReviewedTask, func(h string) string {
		return headings[reviewHeading.FindStringSubmatch(h)[1]]
	})
	text := Task{docWith(t, written)}.AutomatedReviews()

	got := reviewFacts(recordedOf(t, task))
	if want := reviewFacts(text); !slices.Equal(got, want) {
		t.Errorf("recorded:\n%s\nwant, as the text gives them:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(got) != 5+12 {
		t.Errorf("read back %d reviews and findings, want 5 and 12", len(got))
	}
	// Review 3 waits on the user for the flipped finding alone, and review 5
	// for its repeat.
	if got := []int{text[2].AwaitingUser(), text[4].AwaitingUser()}; !slices.Equal(got, []int{1, 1}) {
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

// crew outcome and crew user-decided refuse what crew doesn't know, and a
// finding it hasn't recorded.
func TestOutcomeAndDecisionRefusals(t *testing.T) {
	f, task, c := reviewCrew(t)
	crewPrints(t, f.Crew, "automated-review", testTask, "1", c[0]+".."+c[1], "--fork", c[0], "--reviewers", "claude", "--findings", "2")
	crewPrints(t, f.Crew, "finding", testTask, "disputed", "a")
	crewPrints(t, f.Crew, "finding", testTask, "nitpick", "b")
	crewPrints(t, f.Crew, "automated-review", testTask, "2", c[1]+".."+c[2], "--fork", c[0], "--reviewers", "claude", "--findings", "1")
	crewPrints(t, f.Crew, "finding", testTask, "disputed", "a")

	for _, r := range []struct{ name, finding, outcome, want string }{
		{"a misspelled kind", "1.1", "left for user", "'left for user' doesn't start with an outcome crew knows"},
		{"no kind", "1.1", "acted on at nitpick: fixed in abc1234", "doesn't start with an outcome crew knows"},
		{"a repeat with no review", "2.1", "left for the user: still open from review", "needs the number of the review it's still open from"},
		{"a repeat of a later review", "1.1", "left for the user: still open from review 2", "can only be still open from a review before 1"},
		{"the user's decision", "1.1", "left for the user; decided by the user: no change", "with crew user-decided"},
		{"a finding not recorded", "1.3", "recorded", "review 1 of " + testTask + " has no finding 3 recorded: it has 2"},
		{"a review not recorded", "3.1", "recorded", "has no automated review 3 recorded"},
		{"no finding named", "1", "recorded", "give the finding as REVIEW.FINDING"},
	} {
		t.Run(r.name, func(t *testing.T) {
			refuses(t, f, task, r.want, "outcome", testTask, r.finding, r.outcome)
		})
	}
	refuses(t, f, task, "finding 1.1 has no outcome recorded: record the one on its Outcome line first, with crew outcome "+testTask+" 1.1",
		"user-decided", testTask, "1.1", "no change")
	refuses(t, f, task, "review 1 of "+testTask+" has no finding 3 recorded", "user-decided", testTask, "1.3", "no change")
	refuses(t, f, task, "usage: crew user-decided TASK REVIEW.FINDING \"<the user's decision>\" | crew user-decided --undo TASK REVIEW.FINDING", "user-decided", "--undo", testTask, "1.1", "no change")
}

// An outcome or the user's decision recorded again in other words replaces the
// one before it, and the same words again record nothing. A decision goes on
// any outcome, one that leaves only part of the finding for the user too, and
// an undo takes it back. Each time, crew prints the line the text reader reads
// as the records do.
func TestOutcomeAndDecisionRecordedAgain(t *testing.T) {
	f, task, c := reviewCrew(t)
	crewPrints(t, f.Crew, "automated-review", testTask, "1", c[0]+".."+c[1], "--fork", c[0], "--reviewers", "claude", "--findings", "1")
	crewPrints(t, f.Crew, "finding", testTask, "should fix", "a")
	const partly = "fixed in abc1234 (2 instances); left for the user: also at the fork point, a.go:3"
	for _, step := range []struct{ command, value, line string }{
		{"outcome", "left for the user", "- Outcome: left for the user"},
		{"outcome", partly, "- Outcome: " + partly},
		{"user-decided", "no change", "- Outcome: " + partly + "; decided by the user: no change"},
		{"user-decided", "no change", "- Outcome: " + partly + "; decided by the user: no change"},
		{"user-decided", "take it, fixed in def5678", "- Outcome: " + partly + "; decided by the user: take it, fixed in def5678"},
		{"user-decided --undo", "", "- Outcome: " + partly},
		{"user-decided --undo", "", "- Outcome: " + partly},
		{"user-decided", "no change", "- Outcome: " + partly + "; decided by the user: no change"},
	} {
		args := append(strings.Fields(step.command), testTask, "1.1")
		if step.value != "" {
			args = append(args, step.value)
		}
		if got := crewPrints(t, f.Crew, args...); got != step.line {
			t.Errorf("crew %s %q printed %q, want %q", step.command, step.value, got, step.line)
		}
		var want Finding
		want.readOutcome(strings.TrimPrefix(step.line, "- Outcome: "))
		got := recordedOf(t, task)[0].Findings[0]
		if got.Outcome != want.Outcome || got.Decided != want.Decided {
			t.Errorf("after crew %s %q, the records read %q, decided %v; the text reads %q, decided %v",
				step.command, step.value, got.Outcome, got.Decided, want.Outcome, want.Decided)
		}
	}
	if records, _ := task.Records(); len(records) != 2+6 {
		t.Errorf("%d records, want the review, its finding, 2 outcomes, 3 decisions and an undo", len(records))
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
	refuses(t, f, task, "next automated review is 4, or 3 again to record it anew, not 2", review("2", c[0], c[1], 0)...)

	// Once the text has review 3, it's written, and isn't recorded again.
	if err := os.WriteFile(task.Path, []byte(strings.Replace(contents(t, task.Doc), "## Log\n",
		"### Automated review 3 — 2026-11-30 10:00\n\nNo findings.\n\n## Log\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	refuses(t, f, task, "next automated review is 4, not 3", review("3", c[1], c[2], 0)...)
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

// skillCommand is a crew command SKILL.md step 8 records a review with.
var skillCommand = regexp.MustCompile("`(crew (automated-review|finding) [^`]*)`")

// A finding as the skill records it: what it passes crew, and the line of
// the text that gives its agreed severity.
type skillFinding struct {
	severity, title, labels string
	agreed, outcome         string
}

// A review as the skill records it, of the task's branch.
type skillReview struct {
	from, head, fork string
	findings         []skillFinding
}

// recordAsSkill runs SKILL.md step 8 for the review, with the commands as
// written there, then appends the review's text in the template's form under
// the heading crew printed. It stops after its first stopAfter commands when
// stopAfter isn't -1, before the text, as a session cut short would. The
// review's number is one past the last heading in the task file.
func recordAsSkill(t *testing.T, c *Crew, task Task, r skillReview, stopAfter int) {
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
	n := task.NewestReview() + 1
	run := func(template string, values map[string]string, labels string) (string, bool) {
		if stopAfter == 0 {
			return "", false
		}
		if stopAfter > 0 {
			stopAfter--
		}
		values["<task>"] = testTask
		args := quotedWords(strings.TrimPrefix(template, "crew "), values)
		return crewPrints(t, c, append(args, strings.Fields(labels)...)...), true
	}
	heading, ok := run(templates["automated-review"], map[string]string{"<N>": fmt.Sprint(n),
		"<from sha>": r.from, "<HEAD sha>": r.head, "<fork sha>": r.fork, "<count>": fmt.Sprint(len(r.findings))}, "")
	if !ok {
		return
	}
	text := heading + "\n\n- Range: `" + r.from + ".." + r.head + "`, 1 commit on `" + testBranch +
		"` since `main` (fork point `" + r.fork + "`)\n- Reviewers: Claude reviewer\n\n"
	for _, f := range r.findings {
		number, ok := run(templates["finding"], map[string]string{"<severity>": f.severity, "<title>": f.title}, f.labels)
		if !ok {
			return
		}
		_, k, _ := strings.Cut(number, ".")
		text += fmt.Sprintf("#### %s. [%s] %s — `a.go:1`\n- Agreed severity: %s\n- Outcome: %s\n\n", k, f.severity, f.title, f.agreed, f.outcome)
	}
	if len(r.findings) == 0 {
		text += "No findings.\n\n"
	}
	if stopAfter != -1 {
		return
	}
	doc := contents(t, task.Doc)
	if !strings.Contains(doc, "## Automated reviews\n") {
		doc = strings.Replace(doc, "## Log\n", "## Automated reviews\n\n## Log\n", 1)
	}
	if err := os.WriteFile(task.Path, []byte(strings.Replace(doc, "## Log\n", text+"## Log\n", 1)), 0o644); err != nil {
		t.Fatal(err)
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

// A review recorded as the new SKILL.md says gives every decision crew makes
// from the text the answer it gave when the skill wrote the text alone, and its
// records agree with the text.
func TestSkillRecordsAReviewAsTheTextGivesIt(t *testing.T) {
	f, task, c := reviewCrew(t)
	if err := task.Set("pr", "https://github.com/o/r/pull/1"); err != nil {
		t.Fatal(err)
	}
	awaited := task.AwaitsAutomatedReview("2")
	recordAsSkill(t, f.Crew, task, skillReview{c[0], c[2], c[0], []skillFinding{
		{"must fix", "a", "", "must fix", "fixed in " + c[3]},
		{"should fix", "b", "--split --pre-existing", "split: held at pre-existing: should fix, Codex refutes", ""},
		{"must fix", "c", "--flipped", "flipped: must fix, was withdrawn in review 1", ""},
		{"withdrawn", "d", "", "withdrawn", ""},
	}}, -1)
	recordAsSkill(t, f.Crew, task, skillReview{c[2], c[3], c[0], nil}, -1)
	// A round after the reviews, and a rewrite of the branch's last commit.
	doc := strings.Replace(contents(t, task.Doc), "## Log\n", "## Review rounds\n### Round 1 — 2099-01-01 10:00 (PR #1)\n\n- [ ] comment 5 — [link](u5)\n  > Why?\n\n## Log\n", 1)
	if err := os.WriteFile(task.Path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRepo{t, f.worktree()}.git("reset", "-q", "--hard", c[2])

	// The text as the skill wrote it alone: its heading, with the time it wrote
	// it, in place of crew's.
	alone := Task{docWith(t, reviewHeading.ReplaceAllStringFunc(doc, func(h string) string {
		return "### Automated review " + reviewHeading.FindStringSubmatch(h)[1] + " — 2026-11-30 09:00\n"
	}))}
	decisions := func(task Task) string {
		var after []string
		for _, cm := range task.CommentsAfterReview() {
			after = append(after, fmt.Sprintf("round %d after review %d", cm.Round, cm.Review.Number))
		}
		last, ok := lastReviewedRange(task)
		return fmt.Sprintf("awaits review %v, newest %d, stale %q, comments after a review %q, last range %d %s..%s %v",
			task.AwaitsAutomatedReview("2"), task.NewestReview(), staleReview(task, f.repo), after, last.Number, last.Fork, last.Head, ok)
	}
	if got, want := decisions(task), decisions(alone); got != want {
		t.Errorf("recorded through crew: %s\nwant, as written alone: %s", got, want)
	}
	if !awaited || !strings.Contains(decisions(task), "awaits review false, newest 2, stale \"your branch no longer holds") ||
		!strings.Contains(decisions(task), `comments after a review ["round 1 after review 2"]`) {
		t.Errorf("the decisions don't follow the reviews: awaited %v before them, then %s", awaited, decisions(task))
	}

	text := task.AutomatedReviews()
	got := reviewFacts(withOutcomesOf(text, recordedOf(t, task)))
	if want := reviewFacts(text); !slices.Equal(got, want) {
		t.Errorf("recorded:\n%s\nwant, as the text gives them:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(got) != 2+4 {
		t.Errorf("read back %d reviews and findings, want 2 and 4", len(got))
	}
}

// A skill cut short in step 8 runs it again from the start: once it has, the
// records read as the text does. Until then, a review missing some of its
// findings isn't clean.
func TestSkillRecordsAReviewAgainAfterAStop(t *testing.T) {
	f, task, c := reviewCrew(t)
	findings := []skillFinding{
		{"nitpick", "a", "", "nitpick", ""},
		{"fix later", "b", "", "fix later", ""},
	}
	for i, stop := range []struct {
		name  string
		after int
	}{
		{"after the review", 1},
		{"after some findings", 2},
		{"after every record, before the text", 3},
	} {
		review := skillReview{c[i], c[i+1], c[0], findings}
		recordAsSkill(t, f.Crew, task, review, stop.after)
		recorded := recordedOf(t, task)
		if newest := recorded[len(recorded)-1]; len(newest.Findings) < len(findings) && newest.Clean() {
			t.Errorf("stopped %s: review %d is clean with %d of its findings recorded", stop.name, newest.Number, len(newest.Findings))
		}

		recordAsSkill(t, f.Crew, task, review, -1)
		text := task.AutomatedReviews()
		got := reviewFacts(withOutcomesOf(text, recordedOf(t, task)))
		if want := reviewFacts(text); !slices.Equal(got, want) {
			t.Errorf("stopped %s, then ran again: recorded\n%s\nwant, as the text gives them:\n%s", stop.name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if len(text) != i+1 {
			t.Errorf("stopped %s, then ran again: the text has %d reviews, want %d", stop.name, len(text), i+1)
		}
	}
}

// workerCommand is a crew command implementer.md has the worker record a
// finding's outcome, or the user's decision on it, with.
var workerCommand = regexp.MustCompile("`(crew (outcome|user-decided(?: --undo)?) [^`]*)`")

// What implementer.md's resume rests on: the worker empties a finding's
// Outcome line only to correct its outcome, and its resume rule compares a
// line's decision with the user's. resumeStep is that rule.
var (
	emptiesALine      = regexp.MustCompile("empty (?:its|the finding's|that finding's) (?:`- Outcome:` )?line")
	correctsAnOutcome = "To correct an outcome, empty its `- Outcome:` line first"
	resumesADecision  = "a finding whose `Outcome:` line doesn't end with the user's latest decision on it (for a line `still open from review <N>`, on the finding it's still open from) needs"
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
		{ID: "aaaaaaaa", At: at, AutomatedReview: &AutomatedReview{Number: 1}},
		{ID: "ffffffff", At: at, Finding: &Finding{Review: "aaaaaaaa", Number: 1, Severity: "disputed"}},
		{ID: "11111111", At: later, Outcome: &FindingOutcome{Finding: "ffffffff", Kind: OutcomeLeftForUser, Text: "left for the user"}},
		{ID: "22222222", At: at, Outcome: &FindingOutcome{Finding: "ffffffff", Kind: OutcomeFixed, Text: "fixed in abc1234"}},
		{ID: "33333333", At: later, UserDecided: &UserDecided{Finding: "ffffffff", Decision: "take it"}},
		{ID: "44444444", At: at, UserDecided: &UserDecided{Finding: "ffffffff", Decision: "no change"}},
	})[0].findings[0]
	if got.outcome.ID != "11111111" || got.decided.ID != "33333333" {
		t.Errorf("the outcome %s and decision %s stand, want 11111111 and 33333333, the ones made last", got.outcome.ID, got.decided.ID)
	}
}

// A worker's step, as implementer.md has it: an outcome or a decision for a
// finding, given as REVIEW.FINDING.
type workerStep struct{ command, finding, value string }

// recordAsWorker runs the step with implementer.md's command, as written
// there, then puts the line crew prints in place of the finding's Outcome line.
// With line false it stops before the line, as a session cut short would.
func recordAsWorker(t *testing.T, c *Crew, task Task, s workerStep, line bool) {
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
	args := quotedWords(strings.TrimPrefix(template, "crew "), map[string]string{
		"<task>": testTask, "<N>.<k>": s.finding, "<outcome>": s.value, "<their decision>": s.value})
	printed := crewPrints(t, c, args...)
	if line {
		setOutcomeLine(t, task, s.finding, printed)
	}
}

// setOutcomeLine puts line in place of finding REVIEW.FINDING's Outcome line
// in the task file.
func setOutcomeLine(t *testing.T, task Task, finding, line string) {
	t.Helper()
	doc, at, end := outcomeLineIn(t, task, finding)
	if err := os.WriteFile(task.Path, []byte(doc[:at]+line+doc[end:]), 0o644); err != nil {
		t.Fatal(err)
	}
}

// outcomeLine is finding REVIEW.FINDING's Outcome line in the task file.
func outcomeLine(t *testing.T, task Task, finding string) string {
	t.Helper()
	doc, at, end := outcomeLineIn(t, task, finding)
	return doc[at:end]
}

// outcomeLineIn is the task file, and where in it finding REVIEW.FINDING's
// Outcome line starts and ends.
func outcomeLineIn(t *testing.T, task Task, finding string) (doc string, at, end int) {
	t.Helper()
	review, k, _ := strings.Cut(finding, ".")
	doc = contents(t, task.Doc)
	at = strings.Index(doc, "### Automated review "+review+" — ")
	if at < 0 {
		t.Fatalf("the task file has no automated review %s", review)
	}
	at += strings.Index(doc[at:], "#### "+k+". ")
	at += strings.Index(doc[at:], "- Outcome:")
	return doc, at, at + strings.Index(doc[at:], "\n")
}

// oldWayLine is the Outcome line the worker wrote alone before crew recorded
// outcomes: the outcome, then the user's decision on it, if any.
func oldWayLine(outcome, decision string) string {
	if decision == "" {
		return "- Outcome: " + outcome
	}
	return "- Outcome: " + outcome + "; decided by the user: " + decision
}

// decisionFacts is what crew decides from a task's reviews: the merge check's
// count of findings left for the user, and the automated-review stats.
func decisionFacts(task Task) string {
	s := statsOf(task, history{})
	return fmt.Sprintf("merge check: %d left for the user; stats: %d reviews, clean after %d, %d fixed, %d set aside, %d left for the user",
		awaitingUser(task.AutomatedReviews()), s.reviews, s.cleanAfter, s.fixed, s.setAside, s.leftForUser)
}

// Two reviews as the skill records them, with every Outcome line empty, and
// the worker's outcomes for them: one fixed, one set aside, and a finding left
// for the user whose repeat is still open in the newest review, beside a new
// one left for the user there. TestRecordedReviewsReadBackAsTheText has every
// kind of outcome.
func reviewsForTheWorker(t *testing.T, f testCrew, task Task, c []string) []workerStep {
	t.Helper()
	recordAsSkill(t, f.Crew, task, skillReview{c[0], c[1], c[0], []skillFinding{
		{"must fix", "a", "", "must fix", ""},
		{"disputed", "b", "", "disputed", ""},
		{"should fix", "g", "--split", "split: held at should fix, Codex refutes", ""},
	}}, -1)
	recordAsSkill(t, f.Crew, task, skillReview{c[1], c[2], c[0], []skillFinding{
		{"disputed", "b", "", "disputed", ""},
		{"must fix", "h", "--flipped", "flipped: must fix, was not a defect in review 1", ""},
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

// Outcomes and a decision written as the new implementer.md says leave every
// decision crew makes from the text as it was when the worker wrote the text
// alone, and the records agree with the text.
func TestWorkerRecordsOutcomesAsTheTextGivesThem(t *testing.T) {
	f, task, c := reviewCrew(t)
	steps := reviewsForTheWorker(t, f, task, c)
	old := Task{docWith(t, contents(t, task.Doc))}
	outcomes := map[string]string{}
	compare := func(when string, awaiting int) {
		t.Helper()
		if got, want := decisionFacts(task), decisionFacts(old); got != want {
			t.Errorf("%s, recorded through crew: %s\nwant, as written alone: %s", when, got, want)
		}
		recorded := recordedOf(t, task)
		got := reviewFacts(recorded)
		if want := reviewFacts(task.AutomatedReviews()); !slices.Equal(got, want) {
			t.Errorf("%s, recorded:\n%s\nwant, as the text gives them:\n%s", when, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if got := awaitingUser(recorded); got != awaiting {
			t.Errorf("%s, the records leave %d findings of the newest review for the user, want %d", when, got, awaiting)
		}
	}

	for _, s := range steps {
		recordAsWorker(t, f.Crew, task, s, true)
		outcomes[s.finding] = s.value
		setOutcomeLine(t, old, s.finding, oldWayLine(s.value, ""))
	}
	// Review 2 leaves b and h for the user.
	compare("with every outcome", 2)

	for _, s := range userDecidesB {
		recordAsWorker(t, f.Crew, task, s, true)
		setOutcomeLine(t, old, s.finding, oldWayLine(outcomes[s.finding], s.value))
	}
	compare("once the user decided b", 1)
	if got, want := decisionFacts(task), "merge check: 1 left for the user; stats: 2 reviews, clean after 2, 1 fixed, 2 set aside, 2 left for the user"; got != want {
		t.Errorf("crew decides %q, want %q", got, want)
	}
}

// A worker stopped before or after a record resumes from the finding's
// Outcome line alone, as implementer.md's resume rule says: an empty line needs
// its outcome, and a line whose decision isn't the user's latest needs that
// decision, or the one there taken back. A line still open from an earlier
// finding takes the user's decision on that finding, so the worker records it
// on both. That holds for first records and for
// changes to a filled line: a corrected outcome, which implementer.md has the
// worker empty the line for first, the user's change of mind, and a decision
// taken back. Each stop is one the rule finds, and once resumed, the records
// read back as the text does and the line is the one wanted.
func TestWorkerRecordsAgainAfterAStop(t *testing.T) {
	f, task, c := reviewCrew(t)
	md := implementerMD(t)
	if n := len(emptiesALine.FindAllString(md, -1)); n != 1 || !strings.Contains(md, correctsAnOutcome) {
		t.Errorf("implementer.md has the worker empty an Outcome line %d times, want only %q", n, correctsAnOutcome)
	}
	if !strings.Contains(md, resumesADecision) {
		t.Errorf("implementer.md's resume rule doesn't say %q", resumesADecision)
	}
	// The user made no decision on 1.1: the worker records one there by mistake.
	mistake := workerStep{"user-decided", "1.1", "take it"}
	steps := slices.Concat(reviewsForTheWorker(t, f, task, c), userDecidesB, []workerStep{
		{"user-decided", "1.2", "take it"},      // the user's change of mind,
		{"user-decided", "2.1", "take it"},      // and on 2.1, still open from 1.2
		{"outcome", "1.3", "left for the user"}, // an outcome corrected
		mistake,
		{"user-decided --undo", "1.1", ""}, // and taken back
		{"user-decided", "2.2", "keep it"}, // the user's decision on a flipped finding
	})
	outcomes, decisions := map[string]string{}, map[string]string{}
	for i, s := range steps {
		if s == mistake {
			recordAsWorker(t, f.Crew, task, s, true)
			continue
		}
		if s.command == "outcome" {
			if outcomes[s.finding] != "" {
				setOutcomeLine(t, task, s.finding, "- Outcome:")
			}
			outcomes[s.finding] = s.value
		} else {
			decisions[s.finding] = s.value
		}
		w := wantedLine{outcomes[s.finding], decisions[s.finding]}
		when := "before"
		if i%2 == 0 {
			when = "after"
			recordAsWorker(t, f.Crew, task, s, false)
		}

		resumed := 0
		for ; ; resumed++ {
			next, ok := resumeStep(s.finding, outcomeLine(t, task, s.finding), w)
			if !ok {
				break
			}
			if resumed == 2 {
				t.Fatalf("step %d: resuming %s still needs crew %s after two steps", i+1, s.finding, next.command)
			}
			recordAsWorker(t, f.Crew, task, next, true)
		}
		if resumed == 0 {
			t.Errorf("step %d: stopped %s recording %s's %s, the resume rule passes over its line", i+1, when, s.finding, s.command)
		}
		got := reviewFacts(recordedOf(t, task))
		if want := reviewFacts(task.AutomatedReviews()); !slices.Equal(got, want) {
			t.Errorf("step %d: stopped %s recording %s's %s, then resumed: recorded\n%s\nwant, as the text gives them:\n%s",
				i+1, when, s.finding, s.command, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if line := outcomeLine(t, task, s.finding); line != w.line() {
			t.Errorf("step %d: %s's line is %q, want %q", i+1, s.finding, line, w.line())
		}
	}
}

// wantedLine is what a finding's Outcome line should say: the outcome the
// worker recorded, and the user's latest decision on it, if any.
type wantedLine struct{ outcome, decision string }

func (w wantedLine) line() string {
	if w.decision == "" {
		return "- Outcome: " + w.outcome
	}
	return "- Outcome: " + w.outcome + decidedByTheUser + ": " + w.decision
}

// resumeStep is the step implementer.md's resume rule finds for a finding from
// its Outcome line, if any: an empty line needs its outcome; a line whose
// decision isn't the user's latest needs it recorded, or, when the user made
// none, the one there taken back.
func resumeStep(finding, line string, w wantedLine) (workerStep, bool) {
	rest := strings.TrimSpace(strings.TrimPrefix(line, "- Outcome:"))
	_, decision, _ := strings.Cut(rest, decidedByTheUser+": ")
	switch {
	case rest == "":
		return workerStep{"outcome", finding, w.outcome}, true
	case decision == w.decision:
		return workerStep{}, false
	case w.decision == "":
		return workerStep{"user-decided --undo", finding, ""}, true
	default:
		return workerStep{"user-decided", finding, w.decision}, true
	}
}
