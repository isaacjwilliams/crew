package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// fullStatusLedger is statusLedger with what's left to show: a goal lead, a
// task's model and effort, an open proposal and a memory suggestion in p, and a
// third project, r, with a task that asks.
func fullStatusLedger(t *testing.T) *Crew {
	t.Helper()
	c := statusLedger(t)
	fakesOf(c).claude.Jobs = append(fakesOf(c).claude.Jobs, fakeJob{ID: "g1", State: "idle", Open: true})
	writeFile(t, c, "---\nid: 001-launch\nstatus: running\nlead_job: g1\n---\n# launch\n\n## Log\n", "projects", "p", "goals", "001-launch.md")
	reportTask(t, c, "p", "010-parent", false, "status: working", "branch: agent/parent", "model: sonnet", "effort: high")
	writeFile(t, c, "---\nstatus: open\n---\n# An idea\n", "projects", "p", "proposals", "an-idea.md")
	suggestFact(t, c, "p", "B")
	writeFile(t, c, "", "projects", "r", "project.env")
	reportTask(t, c, "r", "001-also-asks", true, "status: ready")
	return c
}

// plainText is what printReport prints for r.
func plainText(r statusReport) string {
	var b strings.Builder
	printReport(&b, r)
	return b.String()
}

func TestPrintReport(t *testing.T) {
	r := readReport(fullStatusLedger(t), "p")
	r.ReadOnlyOn = "laptop"
	want := `read-only: crew runs on laptop
workers running: 1/3
awaiting review in p: #5 low, #12 low, #9 high (no security review yet)
memory suggestions in p: 1  (crew show memory-suggestions --project p)
open proposals in p: 1  (crew proposals --project p)

p
  task               status   worker            PR   model   effort  notes
  goal 001-launch    running  idle                                   0 of 9 task(s) merged, 1/2 in flight
    in flight
      001-in-flight  working  call running <1m                       implementing, <1m
    next, in dispatch order
      1  002-next    ready                                           dispatch by hand
      2  003-next    ready                                           dispatch by hand
      3  004-next    ready                                           dispatch by hand
      4  005-next    ready                                           dispatch by hand
      5  006-next    ready                                           dispatch by hand
      … (2 more)
    parked
         009-parked  draft                                           1 open question(s)
  010-parent         working                         sonnet  high
    └ 011-child      draft                                           1 open question(s)  after 010's hand-over
  013-risky          pr-open                    #9                   not yet: no security review yet (couldn't read GitHub; as of the last sync)  high
  014-later          pr-open                    #12                  not yet: couldn't read the PR on GitHub, and crew sync hasn't recorded it yet  low: approve from the evidence
  015-earlier        pr-open                    #5                   not yet: couldn't read the PR on GitHub, and crew sync hasn't recorded it yet  low: approve from the evidence
  1 draft(s)  (crew list --project p --status draft)

in other projects  (crew status --all)
  q: 1 task(s) with open questions, 1 PR(s) awaiting review, 1 memory suggestion(s)
  r: 1 task(s) with open questions
`
	if got := plainText(r); got != want {
		t.Errorf("plain text:\n%s\nwant:\n%s", got, want)
	}
}

func TestPrintReportLeavesFoldedRowsOutOfItsColumns(t *testing.T) {
	c := fullStatusLedger(t)
	reportTask(t, c, "p", "016-an-idea-with-a-longer-name-than-any-row-printed", false, "status: draft")
	writeFile(t, c, "", "projects", "s", "project.env")
	reportTask(t, c, "s", "001-idea", false, "status: draft")
	var b strings.Builder
	printReport(&b, readReport(c, "p"))
	if want := "\n  task               status   worker"; !strings.Contains(b.String(), want) {
		t.Errorf("a folded draft widens the columns: want %q in\n%s", want, b.String())
	}
	b.Reset()
	printReport(&b, readReport(c, "s"))
	if strings.Contains(b.String(), "  task  ") {
		t.Errorf("headings over a project whose rows are all folded:\n%s", b.String())
	}
}

func TestPrintReportWithoutProjects(t *testing.T) {
	got := plainText(statusReport{ReadOnlyOn: "no machine"})
	if want := "read-only: crew runs on no machine\nNo projects registered. Run 'crew project add' in a repo.\n"; got != want {
		t.Errorf("plain text = %q, want %q", got, want)
	}
}

// A task that one in another project waits on is listed where the plain text
// would only count it: a draft outside a goal, and a goal's next task past the
// first few. Its row is where its project's status shows the wait.
func TestReportLinesListATaskWaitedOnFromAnotherProject(t *testing.T) {
	c := fullStatusLedger(t)
	reportTask(t, c, "q", "020-after-idea", false, "status: ready", "depends_on: p/012-idea")
	reportTask(t, c, "q", "021-after-next", false, "status: ready", "go_ahead: p/007-next merged")
	parents, _ := treeOf(asPrinted(reportLines(readReport(c, "p"))))
	for text, under := range map[string]string{
		"012-idea":    "p",
		"6  007-next": "next, in dispatch order",
	} {
		if got, ok := parents[text]; !ok {
			t.Errorf("%q isn't printed", text)
		} else if got != under {
			t.Errorf("%q is under %q, want %q", text, got, under)
		}
	}
}

// treeOf maps each line of the tree to the line it's under ("" at the top) by
// their heads, and lists every line's key in order.
func treeOf(lines []statusLine) (parents map[string]string, keys []string) {
	parents = map[string]string{}
	var walk func(lines []statusLine, parent string)
	walk = func(lines []statusLine, parent string) {
		for _, l := range lines {
			parents[l.head] = parent
			keys = append(keys, l.key)
			walk(l.kids, l.head)
		}
	}
	walk(lines, "")
	return parents, keys
}

// Under --all, the counts of PRs awaiting review, memory suggestions and open
// proposals sit above every project, each naming its project, and none is
// among a project's goals and tasks.
func TestPrintReportCountsEachProjectAboveTheProjects(t *testing.T) {
	text := plainText(readReport(fullStatusLedger(t), "p", "q", "r"))
	counts, projects, _ := strings.Cut(text, "\n\n")
	want := `workers running: 1/3
awaiting review in p: #5 low, #12 low, #9 high (no security review yet)
memory suggestions in p: 1  (crew show memory-suggestions --project p)
open proposals in p: 1  (crew proposals --project p)
awaiting review in q: #3 no risk tier
memory suggestions in q: 1  (crew show memory-suggestions --project q)`
	if counts != want {
		t.Errorf("the counts read\n%s\nwant\n%s", counts, want)
	}
	for _, count := range []string{"awaiting review", "memory suggestions", "open proposals"} {
		if strings.Contains(projects, count) {
			t.Errorf("the projects hold %q:\n%s", count, projects)
		}
	}
}

// When GitHub doesn't answer, crew status stops its reads at 4 seconds and
// answers within 5, showing the PRs as of the last sync: the reads of the PRs,
// and, on a machine that doesn't run the crew, the pull of the ledger. A read
// that ignores TERM is ended by the KILL in time too.
func TestStatusAnswersWithin5sWhenGitHubDoesntAnswer(t *testing.T) {
	c := statusLedger(t)
	fakes := fakesOf(c)
	fakes.change(func() { fakes.gh.Down, fakes.hungPastTERM = false, true })
	fakes.hang("gh", "pr", "view")
	writeFile(t, c, "REPO="+t.TempDir()+"\n", "projects", "p", "project.env")
	writeFile(t, c, "laptop\n", "host")
	runIn(t, c.Home, "git", "init", "-q", "-b", "main")
	runIn(t, c.Home, "git", "remote", "add", "origin", "http://"+silentServer(t)+"/ledger.git")
	runIn(t, c.Home, "git", "config", "branch.main.remote", "origin")
	runIn(t, c.Home, "git", "config", "branch.main.merge", "refs/heads/main")

	said := watchTerminal(t)
	started := time.Now()
	err := cmdStatus(c, []string{"--plain", "--project", "p"})
	took := time.Since(started)
	out := said()
	t.Logf("crew status took %s, and said:\n%s", took.Round(time.Millisecond), out)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if took > 5*time.Second {
		t.Errorf("crew status took %s, want it within 5s", took)
	}
	for _, want := range []string{
		"crew: stopped 'git pull -q --ff-only': it ran past its 4s limit\n",
		"crew: stopped 'gh pr view https://github.com/o/r/pull/9",
		"(couldn't read GitHub; as of the last sync)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("crew status said\n%s\nwant it to say %q", out, want)
		}
	}
}

// When claude agents can't list the goal leads, a line above the projects says
// they're unknown, and warns, and the goal's lead is unknown rather than blank. The
// workers are counted all the same.
func TestReportLinesSayTheGoalLeadsAreUnknownWhileClaudeCantListThem(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			c := fullStatusLedger(t)
			b.breaks(fakesOf(c))
			lines := reportLines(readReport(c, "p"))
			if want := "goal leads: unknown, since crew " + b.says; lines[1].head != want || lines[1].kind != lineWarning {
				t.Errorf("the second line = %q (kind %v), want the warning %q", lines[1].head, lines[1].kind, want)
			}
			if want := "workers running: 1/3"; lines[0].head != want {
				t.Errorf("the first line = %q, want %q", lines[0].head, want)
			}
			text := plainText(readReport(c, "p"))
			if !regexp.MustCompile(`goal 001-launch +running +unknown`).MatchString(text) {
				t.Errorf("the goal's lead isn't unknown:\n%s", text)
			}
		})
	}
}

func TestReportLines(t *testing.T) {
	c := fullStatusLedger(t)
	parents, keys := treeOf(reportLines(readReport(c, "p")))
	drafts := "1 draft(s)  (crew list --project p --status draft)"
	for text, under := range map[string]string{
		"workers running: 1/3":    "",
		"p":                       "",
		"goal 001-launch":         "p",
		"in flight":               "goal 001-launch",
		"001-in-flight":           "in flight",
		"next, in dispatch order": "goal 001-launch",
		"1  002-next":             "next, in dispatch order",
		"… (2 more)":              "next, in dispatch order",
		"6  007-next":             "… (2 more)", // counted, not listed
		"7  008-next":             "… (2 more)",
		"parked":                  "goal 001-launch",
		"   009-parked":           "parked",
		"010-parent":              "p",
		"└ 011-child":             "010-parent",
		drafts:                    "p",
		"012-idea":                drafts, // counted, not listed
		"awaiting review in p: #5 low, #12 low, #9 high (no security review yet)": "",
		"memory suggestions in p: 1  (crew show memory-suggestions --project p)":  "",
		"open proposals in p: 1  (crew proposals --project p)":                    "",
		elsewhereHeading:                   "",
		"r: 1 task(s) with open questions": elsewhereHeading,
	} {
		if got, ok := parents[text]; !ok {
			t.Errorf("no line %q in the tree", text)
		} else if got != under {
			t.Errorf("%q is under %q, want %q", text, got, under)
		}
	}

	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			t.Errorf("two lines have the key %q", k)
		}
		seen[k] = true
	}
	if _, again := treeOf(reportLines(readReport(c, "p"))); !slices.Equal(again, keys) {
		t.Errorf("building the report again changed the keys:\n%q\nwant:\n%q", again, keys)
	}
}

// everyNoteLedger is a home whose project p has a row for every note crew
// status can show, each under a task named for it: a pr-open task for each
// reason its merge check gives, a task of another status for each note about
// its PR, branches or questions, ready tasks for each note on what they wait
// for, drafts that are still learning, and goals that are full or whose cap
// isn't a number. Its reads are GitHub's answer for the pr-open PRs and the
// workers as listed, with two stacked tasks' branches not read yet.
func everyNoteLedger(t *testing.T) (*Crew, statusReads) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	repo := stackRepo(t, "agent/merged-parent", "agent/open-parent", "agent/108", "agent/207", "agent/206", "release", "agent/old")
	c := &Crew{Home: t.TempDir(), Host: "here", Settings: Settings{"MAX_WORKERS": "9", "GOAL_MAX_IN_FLIGHT": "3", "AUTO_REVIEWS": "2", "DEFAULT_BRANCH": "main"}}
	writeFile(t, c, "here\n", "host")
	writeFile(t, c, "REPO="+repo+"\n", "projects", "p", "project.env")
	if err := writeLedgerFormat(c.path("projects", "p")); err != nil {
		t.Fatal(err)
	}
	// task writes a task in p, based on main, from front matter lines that
	// add to those or replace them; one with no value takes its key out.
	task := func(name, body string, fields ...string) {
		t.Helper()
		front := []string{"id: " + name, "project: p", "base: main"}
		for _, f := range fields {
			key, value, _ := strings.Cut(f, ":")
			front = slices.DeleteFunc(front, func(g string) bool { return strings.HasPrefix(g, key+":") })
			if strings.TrimSpace(value) != "" {
				front = append(front, f)
			}
		}
		writeFile(t, c, "---\n"+strings.Join(front, "\n")+"\n---\n# "+name+"\n\n"+body+"## Log\n", "projects", "p", "tasks", name+".md")
	}
	// reviewed records an automated review of the task, with no findings
	// unless it's given some.
	clean := testReview{"2026-11-20 10:00", nil, nil}
	leftForUser := testReview{"2026-11-20 10:00", nil, []testFinding{
		{Finding{Severity: SeverityShouldFix, Title: "f1"}, "left for the user", ""},
		{Finding{Severity: SeverityShouldFix, Title: "f2"}, "left for the user", ""},
	}}
	reviewed := func(name string, review testReview) {
		t.Helper()
		recordReviews(t, Task{Doc{c.path("projects", "p", "tasks", name+".md")}}, review)
	}
	// asks opens a question on the task, for the user.
	asks := func(name string) {
		t.Helper()
		task := Task{Doc{c.path("projects", "p", "tasks", name+".md")}}
		opened(t, task, Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Which way?"})
	}
	prs := map[string]prRead{}
	// prURL is the URL of the PR numbered as the task is.
	prURL := func(name string) string { return "https://github.com/o/r/pull/" + name[:3] }
	// prOpenWith writes a pr-open task with review recorded, if any, whose PR
	// GitHub answers as clean and passing, changed by pr.
	prOpenWith := func(name, body string, review *testReview, pr func(*gitHubPR), fields ...string) {
		t.Helper()
		url := prURL(name)
		read := gitHubPR{State: "OPEN", Base: "main", CI: ciPassing, MergeState: "CLEAN"}
		if pr != nil {
			pr(&read)
		}
		prs[url] = prRead{pr: read}
		task(name, body, slices.Concat([]string{"status: pr-open", "risk: low", "branch: agent/" + name[:3], "pr: " + url, "pr_state: open"}, fields)...)
		if review != nil {
			reviewed(name, *review)
		}
	}
	// prOpen writes such a task with a review that found nothing.
	prOpen := func(name, body string, pr func(*gitHubPR), fields ...string) {
		t.Helper()
		prOpenWith(name, body, &clean, pr, fields...)
	}
	// unread writes a pr-open task whose PR GitHub didn't answer for.
	unread := func(name string, fields ...string) {
		t.Helper()
		prOpen(name, "", nil, fields...)
		prs[prURL(name)] = prRead{err: errors.New("gh: no answer")}
	}

	// The tasks others wait on, stack on or name.
	task("090-merged-parent", "", "status: merged", "branch: agent/merged-parent")
	task("091-open-parent", "", "status: pr-open", "risk: low", "branch: agent/open-parent", "pr: https://github.com/o/r/pull/91", "pr_state: open")
	reviewed("091-open-parent", clean)
	prs["https://github.com/o/r/pull/91"] = prRead{pr: gitHubPR{State: "OPEN", Base: "main", CI: ciPassing, MergeState: "CLEAN"}}
	task("092-abandoned", "", "status: abandoned")

	// A pr-open task for each thing its merge check says.
	prOpen("101-merge-now", "", nil)
	prOpenWith("102-findings-left", "", &leftForUser, nil, "risk: medium")
	prOpen("103-worker-busy", "", nil)
	runsACall(t, c, Task{Doc{c.path("projects", "p", "tasks", "103-worker-busy.md")}}, worker.WithUser{})
	prOpen("104-round-not-sent", "", nil, "review_rounds: 2", "last_round_sent: 1")
	prOpen("105-checking-conflicts", "", func(p *gitHubPR) { p.Mergeable = mergeableUnknown })
	prOpen("106-ci-running", "", func(p *gitHubPR) { p.CI = ciRunning })
	prOpenWith("107-not-reviewed", "", nil, nil)
	prOpen("108-restack", "", func(p *gitHubPR) { p.Base = "agent/merged-parent" }, "base: agent/merged-parent")
	prOpen("109-retarget", "", func(p *gitHubPR) { p.Base = "agent/old" })
	prOpen("110-stacked", "", func(p *gitHubPR) { p.Base = "agent/open-parent" }, "base: agent/open-parent")
	prOpen("111-based-elsewhere", "", func(p *gitHubPR) { p.Base = "release" }, "base: release")
	prOpen("112-conflicts", "", func(p *gitHubPR) { p.Mergeable = conflicting })
	prOpen("113-ci-failing", "", func(p *gitHubPR) { p.CI = ciFailing })
	prOpen("114-draft", "", func(p *gitHubPR) { p.Draft = true })
	prOpen("115-no-security-review", "", nil, "risk: high")
	prOpen("116-behind", "", func(p *gitHubPR) { p.MergeState = "BEHIND" })
	prOpen("117-ci-cancelled", "", func(p *gitHubPR) { p.CI = ciCancelled })
	prOpen("118-changes-requested", "", func(p *gitHubPR) { p.ReviewDecision = "CHANGES_REQUESTED" })
	prOpen("119-review-required", "", func(p *gitHubPR) { p.ReviewDecision, p.MergeState = "REVIEW_REQUIRED", "BLOCKED" })
	prOpen("120-asks", "", nil)
	asks("120-asks")
	prOpen("121-blocked", "", func(p *gitHubPR) { p.MergeState = "BLOCKED" })
	prOpen("122-merged", "", func(p *gitHubPR) { p.State = "MERGED" })
	prOpen("123-closed", "", func(p *gitHubPR) { p.State = "CLOSED" })
	unread("124-last-sync", "pr_state: open, changes requested", "ci_state: failing")
	unread("125-never-synced", "pr_state:")
	task("126-not-asked", "", "status: pr-open", "risk: low", "pr: https://github.com/o/r/pull/126", "pr_state: open")
	reviewed("126-not-asked", clean)
	task("127-no-pr", "", "status: pr-open", "risk: low")
	reviewed("127-no-pr", clean)
	prOpen("128-branches-unread", "", func(p *gitHubPR) { p.Base = "agent/open-parent" }, "base: agent/open-parent")
	prOpen("129-no-risk-tier", "", nil, "risk:")
	prOpen("130-secured", "", nil, "risk: high")
	secured := newRecord("crew record-security-review", nil)
	secured.Payload = &SecurityReview{Findings: "Nothing found."}
	if err := (Task{Doc{c.path("projects", "p", "tasks", "130-secured.md")}}).AddRecords(secured); err != nil {
		t.Fatal(err)
	}

	// Tasks of other statuses, with a PR crew sync recorded, a branch to
	// move, or a question.
	task("201-changes-requested", "", "status: working", "pr: https://github.com/o/r/pull/201", "pr_state: open, changes requested", "ci_state: failing")
	task("202-draft", "", "status: working", "pr: https://github.com/o/r/pull/202", "pr_state: draft", "ci_state: running", "mergeable: conflicting", "merge_state: behind")
	task("203-closed", "", "status: needs-input", "pr: https://github.com/o/r/pull/203", "pr_state: closed")
	task("204-approved", "", "status: addressing-feedback", "pr: https://github.com/o/r/pull/204", "pr_state: open, approved", "ci_state: passing", "merge_state: blocked")
	task("205-review-required", "", "status: addressing-feedback", "pr: https://github.com/o/r/pull/205", "pr_state: open, review required", "ci_state: cancelled", "mergeable: unknown")
	task("206-no-pr-yet", "", "status: working", "branch: agent/206")
	task("207-restack", "", "status: working", "base: agent/merged-parent", "branch: agent/207")
	task("208-retarget", "", "status: working", "pr: https://github.com/o/r/pull/208", "pr_state: open", "pr_base: agent/old")
	task("209-branches-unread", "", "status: working", "base: agent/open-parent", "branch: agent/209")
	task("210-asks", "", "status: needs-input")
	asks("210-asks")
	task("211-interrupted", "", "status: working", "interrupted: 2026-11-27T10:00:00Z")
	task("212-review-off", "", "status: working", "auto_review: no")
	task("213-merged-pr", "", "status: addressing-feedback", "pr: https://github.com/o/r/pull/213", "pr_state: merged")

	// Drafts that are still learning, and the spikes they learn from: 221 and
	// 222 from before crew kept the item a spike answers, 223 and 224 tied to
	// theirs, and 225 to a draft whose records can't be read.
	task("220-learning", "", "status: draft")
	learning := Task{Doc{c.path("projects", "p", "tasks", "220-learning.md")}}
	pages := add(t, learning, Record{Payload: &ToLearn{"Does it page?"}})
	fast := add(t, learning, Record{Payload: &ToLearn{"How fast is a full scan of the largest table, cold?"}})
	task("221-spike", "", "status: working", "kind: spike", "informs: 220-learning")
	task("222-spike-done", "", "status: done", "kind: spike", "informs: 220-learning")
	task("223-spike-answers", "", "status: done", "kind: spike", "informs: 220-learning")
	add(t, learning, Record{Payload: &SpikeOpened{Item: pages.ID, Spike: "223-spike-answers"}})
	task("224-spike-scans", "", "status: working", "kind: spike", "informs: 220-learning")
	add(t, learning, Record{Payload: &SpikeOpened{Item: fast.ID, Spike: "224-spike-scans"}})
	task("225-spike-unread", "", "status: working", "kind: spike", "informs: 226-records-unread")
	task("226-records-unread", "", "status: draft")
	writeFile(t, c, "not json\n", "projects", "p", "tasks", "226-records-unread.records.jsonl")

	// Ready tasks outside a goal, and what they wait for.
	task("230-by-hand", "", "status: ready")
	task("231-bad-go-ahead", "", "status: ready", "go_ahead: nothing")
	task("232-go-ahead-lost", "", "status: ready", "go_ahead: 092-abandoned merged")
	task("233-go-ahead-met", "", "status: ready", "go_ahead: 090-merged-parent merged", "priority: 2")
	task("234-go-ahead-once", "", "status: ready", "go_ahead: 206-no-pr-yet pr-open", "priority: x")
	task("235-bad-dependency", "", "status: ready", "depends_on: 999")
	task("236-after", "", "status: ready", "depends_on: 206, 211")
	task("237-after-abandoned", "", "status: ready", "depends_on: 092")
	task("238-after-many", "", "status: ready", "depends_on: 092, 201, 202, 206, 211")
	task("239-on-parent", "", "status: ready", "base: agent/206")

	// Goals: one full, one whose cap isn't a number, and two finished ones
	// whose caps still hold their ready tasks.
	goal := func(name, status, maxInFlight string) {
		writeFile(t, c, "---\nid: "+name+"\nstatus: "+status+"\nmax_in_flight: "+maxInFlight+"\n---\n# "+name+"\n\n## Log\n", "projects", "p", "goals", name+".md")
	}
	goal("001-full", "running", "1")
	task("301-in-flight", "", "status: working", "goal: 001-full")
	task("302-next", "", "status: ready", "goal: 001-full", "priority: 1")
	goal("002-bad-cap", "running", "x")
	task("303-next", "", "status: ready", "goal: 002-bad-cap")
	goal("003-done-full", "done", "1")
	task("311-in-flight", "", "status: working", "goal: 003-done-full")
	task("312-goal-full", "", "status: ready", "goal: 003-done-full")
	goal("004-done-bad-cap", "done", "y")
	task("313-goal-bad-cap", "", "status: ready", "goal: 004-done-bad-cap")

	branches := c.readBranches([]string{"p"})
	for _, name := range []string{"128-branches-unread", "209-branches-unread"} {
		delete(branches, c.path("projects", "p", "tasks", name+".md"))
	}
	return c, statusReads{prs: prReads{"p": prs}, leads: &sessionList{}, branches: branches}
}

// everyNoteText is what crew status prints for everyNoteLedger.
const everyNoteText = `workers running: 1/9
awaiting review in p: 127 low, #91 low, #101 low, #103 low, #104 low, #105 low, #106 low, #107 low, #108 low, #109 low, #110 low, #111 low, #112 low, #113 low, #114 low, #116 low, #117 low, #118 low, #119 low, #120 low, #121 low, #122 low, #123 low, #124 low, #125 low, #126 low, #128 low, #102 medium, #115 high (no security review yet), #130 high, #129 no risk tier
spikes to read or dismiss in p: 222, 223 on "Does it page?"

p
  task                     status               worker            PR    model  effort  notes
  goal 001-full            running                                                     0 of 2 task(s) merged, 1/1 in flight: full
    in flight
      301-in-flight        working
    next, in dispatch order
      1  302-next          ready                                                       priority 1
  goal 002-bad-cap         running                                                     0 of 1 task(s) merged, 0/? in flight  goal 002-bad-cap: max_in_flight must be a whole number, not 'x' (set it with 'crew goal cap')
    next, in dispatch order
      1  303-next          ready
  091-open-parent          pr-open                                #91                  can merge  low: approve from the evidence
    └ 110-stacked          pr-open                                #110                 not yet: stacked on 091  low: approve from the evidence
    └ 128-branches-unread  pr-open                                #128                 not yet: branches not read yet; stacked on 091  low: approve from the evidence
    └ 209-branches-unread  working                                                     branches not read yet
  101-merge-now            pr-open                                #101                 can merge  low: approve from the evidence
  102-findings-left        pr-open                                #102                 can merge, 2 finding(s) left for you  medium: read the diff
  103-worker-busy          pr-open              call running <1m  #103                 not yet: worker busy  with you, <1m  low: approve from the evidence
  104-round-not-sent       pr-open                                #104                 not yet: round 2 not sent yet  low: approve from the evidence
  105-checking-conflicts   pr-open                                #105                 not yet: GitHub still checking for conflicts  low: approve from the evidence
  106-ci-running           pr-open                                #106                 not yet: CI running  low: approve from the evidence
  107-not-reviewed         pr-open                                #107                 not yet: no automated review yet  low: approve from the evidence
  108-restack              pr-open                                #108                 not yet: needs restack: 090-merged-parent merged; PR targets agent/merged-parent, not main  low: approve from the evidence
  109-retarget             pr-open                                #109                 not yet: PR targets agent/old, not main  low: approve from the evidence
  111-based-elsewhere      pr-open                                #111                 not yet: based on release, not main  low: approve from the evidence
  112-conflicts            pr-open                                #112                 not yet: conflicts with main  low: approve from the evidence
  113-ci-failing           pr-open                                #113                 not yet: CI failing  low: approve from the evidence
  114-draft                pr-open                                #114                 not yet: draft  low: approve from the evidence
  115-no-security-review   pr-open                                #115                 not yet: no security review yet  high
  116-behind               pr-open                                #116                 not yet: behind main  low: approve from the evidence
  117-ci-cancelled         pr-open                                #117                 not yet: CI cancelled  low: approve from the evidence
  118-changes-requested    pr-open                                #118                 not yet: changes requested  low: approve from the evidence
  119-review-required      pr-open                                #119                 not yet: review required  low: approve from the evidence
  120-asks                 pr-open                                #120                 not yet: 1 open question(s)  low: approve from the evidence
  121-blocked              pr-open                                #121                 not yet: blocked by a branch rule on GitHub  low: approve from the evidence
  122-merged               pr-open                                #122                 merged on GitHub  low: approve from the evidence
  123-closed               pr-open                                #123                 closed on GitHub  low: approve from the evidence
  124-last-sync            pr-open                                #124                 not yet: CI failing; changes requested (couldn't read GitHub; as of the last sync)  low: approve from the evidence
  125-never-synced         pr-open                                #125                 not yet: couldn't read the PR on GitHub, and crew sync hasn't recorded it yet  low: approve from the evidence
  126-not-asked            pr-open                                #126                 not yet: PR not read on GitHub yet  low: approve from the evidence
  127-no-pr                pr-open                                                     not yet: no PR  low: approve from the evidence
  129-no-risk-tier         pr-open                                #129                 can merge  no risk tier: read the diff
  130-secured              pr-open                                #130                 can merge  high: read the diff; security review ran
  201-changes-requested    working                                #201                 (open, changes requested)
  202-draft                working                                #202                 (draft)
  203-closed               needs-input                            #203                 (closed)
  204-approved             addressing-feedback                    #204                 (open, approved)
  205-review-required      addressing-feedback                    #205                 (open, review required)
  206-no-pr-yet            working
  207-restack              working                                                     needs restack: 090-merged-parent merged
  208-retarget             working                                #208                 (open)  PR targets agent/old, not main
  210-asks                 needs-input                                                 1 open question(s)
  211-interrupted          working                                                     interrupted by a pause
  212-review-off           working                                                     automated review off
  213-merged-pr            addressing-feedback                    #213                 (merged)
  220-learning             draft                                                       2 to learn; 221 working, 222 done, 223 done on "Does it page?", 224 working on "How fast is a full scan of the largest …"
  221-spike                working                                                     informs 220
  222-spike-done           done                                                        informs 220  report to read, then crew dismiss 222-spike-done
  223-spike-answers        done                                                        informs 220 on "Does it page?"  report to read, then crew dismiss 223-spike-answers
  224-spike-scans          working                                                     informs 220 on "How fast is a full scan of the largest …"
  225-spike-unread         working                                                     informs 226; can't read which of 226-records-unread's items 225-spike-unread answers: 226-records-unread.records.jsonl:1: not a record crew can read: invalid character 'o' in literal null (expecting 'u')
  226-records-unread       draft                                                       questions: 226-records-unread.records.jsonl:1: not a record crew can read: invalid character 'o' in literal null (expecting 'u')  to learn: 226-records-unread.records.jsonl:1: not a record crew can read: invalid character 'o' in literal null (expecting 'u'); 225 working
  230-by-hand              ready                                                       dispatch by hand
  231-bad-go-ahead         ready                                                       go_ahead 'nothing' doesn't name a task and a status  dispatch by hand
  232-go-ahead-lost        ready                                                       go-ahead never met: 092 abandoned  dispatch by hand
  233-go-ahead-met         ready                                                       priority 2  go-ahead met: 090 reached merged
  234-go-ahead-once        ready                                                       priority ?  go-ahead once 206 is pr-open
  235-bad-dependency       ready                                                       235-bad-dependency depends on '999', which doesn't match exactly one task in p  dispatch by hand
  236-after                ready                                                       after 206, 211  dispatch by hand
  237-after-abandoned      ready                                                       after 092 (abandoned)  dispatch by hand
  238-after-many           ready                                                       after 5 tasks, 092 abandoned  dispatch by hand
  239-on-parent            ready                                                       on 206  after 206's hand-over  dispatch by hand
  311-in-flight            working
  312-goal-full            ready                                                       goal 003-done-full full  dispatch by hand
  313-goal-bad-cap         ready                                                       goal 004-done-bad-cap: max_in_flight must be a whole number, not 'y' (set it with 'crew goal cap')  dispatch by hand
`

func TestPrintReportWordsEveryNote(t *testing.T) {
	c, reads := everyNoteLedger(t)
	if got := plainText(buildReport(c, []string{"p"}, othersWaiting, false, reads)); got != everyNoteText {
		t.Errorf("plain text:\n%s\nwant:\n%s", got, everyNoteText)
	}
}

// rowText is the task's row as the plain text prints it, with its runs of
// spaces made two.
func rowText(t *testing.T, r statusReport, id string) string {
	t.Helper()
	for _, line := range strings.Split(plainText(r), "\n") {
		if strings.Contains(line, " "+id+" ") {
			return regexp.MustCompile(`   +`).ReplaceAllString(line, "  ")
		}
	}
	t.Fatalf("no row for %s", id)
	return ""
}

// waitingReport is fullStatusLedger's report with 001-in-flight's call and
// the goal's lead each idle while the background commands run.
func waitingReport(t *testing.T, commands ...string) statusReport {
	return waitingOn(t, commandsOnly(commands...)...)
}

// waitingOn is fullStatusLedger's report with 001-in-flight's call and the
// goal's lead each idle while the pieces of background work run.
func waitingOn(t *testing.T, pieces ...backgroundPiece) statusReport {
	r := readReport(fullStatusLedger(t), "p")
	g := &r.Projects[slices.IndexFunc(r.Projects, func(p projectReport) bool { return p.Name == "p" })].Goals[0]
	waits := Agent{State: "working", PID: true, TurnEnded: true, Background: backgroundWork{running: pieces}}
	g.Lead, g.Groups[0].Rows[0].Call = waits, taskCall{state: callIdle, background: waits.Background}
	return r
}

// waitsInTheBackground has the lead of fullStatusLedger's goal wait on the
// background work its transcript started.
func waitsInTheBackground(t *testing.T, c *Crew, transcript string) {
	t.Helper()
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	fakesOf(c).claude.Jobs = []fakeJob{{ID: "g1", State: "working", Open: true, SessionID: "g1-s"}}
	writeTranscript(t, config, "projects/-work/g1-s.jsonl", transcript)
}

// undescribed is a transcript's Bash call of command, run in the background
// with no description.
func undescribed(id, command string) string {
	return bashCall(id, fmt.Sprintf(`"command":%q`, command), `"run_in_background":true,`)
}

// Plain crew status makes no summary call: it names a background command that
// came with no description by the command, in full, as it always has.
func TestPlainStatusNamesAnUndescribedCommandWithoutASummary(t *testing.T) {
	c := fullStatusLedger(t)
	waitsInTheBackground(t, c, undescribed("b1", "bin/rails server")+turnEnd)
	f := fakesOf(c)
	f.onRun = func(args []string) {
		if args[0] == "claude" && slices.Contains(args, "-p") {
			t.Errorf("plain crew status ran %q", args)
		}
	}
	t.Setenv("CREW_PROJECT", "p")
	out := regexp.MustCompile(`   +`).ReplaceAllString(crewPrints(t, c, "status", "--plain"), "  ")
	if !strings.Contains(out, " goal 001-launch  running  idle, 1 bg task  0 of 9 task(s) merged, 1/2 in flight  in the background: bin/rails server\n") {
		t.Errorf("plain crew status doesn't name the command in the goal's notes:\n%s", out)
	}
}

// longCommand is a background command of 300 characters, with no description
// to name it by.
var longCommand = "bin/rails runner '" + strings.Repeat("x", 300-len("bin/rails runner ''")) + "'"

// A worker or goal lead idle while background commands it started run says so
// in the worker column, with how many, and names each in its row's notes.
func TestPrintReportShowsWhatAWorkerWaitsOnInTheBackground(t *testing.T) {
	for _, c := range []struct {
		commands     []string
		worker, more string
	}{
		{[]string{"bin/rails server"}, "idle, 1 bg task", "in the background: bin/rails server"},
		{[]string{"bin/rails server", longCommand}, "idle, 2 bg tasks", "in the background: bin/rails server  in the background: " + longCommand},
	} {
		r := waitingReport(t, c.commands...)
		for id, want := range map[string]string{
			"001-in-flight": "  001-in-flight  working  " + c.worker + "  implementing, <1m  " + c.more,
			"001-launch":    "  goal 001-launch  running  " + c.worker + "  0 of 9 task(s) merged, 1/2 in flight  " + c.more,
		} {
			if got := rowText(t, r, id); got != want {
				t.Errorf("%s's row = %q, want %q", id, got, want)
			}
		}
	}
}

// nowLedger is a home with one working task in project p, for its worker's
// lines, and reportOn builds p's report without asking GitHub or the workers.
func nowLedger(t *testing.T) (*Crew, Task) {
	t.Helper()
	c := &Crew{Home: t.TempDir(), Host: "here"}
	writeFile(t, c, "here\n", "host")
	writeFile(t, c, "", "projects", "p", "project.env")
	return c, reportTask(t, c, "p", "001-task", false, "project: p", "status: working", "base: main")
}

func reportOn(c *Crew) statusReport {
	return buildReport(c, []string{"p"}, othersWaiting, false, statusReads{})
}

// A driven task's row, plain and live, says which step the task is in and for how
// long, and what crew sees of its call.
func TestStatusRowHasADrivenTasksStepAndCall(t *testing.T) {
	reviewing := worker.Reviewing{Review: 2}
	enteredAgo := func(t *testing.T, task Task, d time.Duration, step worker.Step) {
		data, err := worker.Data(step)
		if err != nil {
			t.Fatal(err)
		}
		add(t, task, Record{At: time.Now().Add(-d), Payload: &Stepped{Step: step.Name(), Move: "dispatch", Data: data}})
	}
	for _, tc := range []struct {
		name string
		does func(t *testing.T, f testCrew, task Task)
		want []string // what the row says after the task's ID
	}{
		{"a call running", func(t *testing.T, f testCrew, task Task) {
			enteredAgo(t, task, 9*time.Minute, reviewing)
			f.holdDriverLock(t, task)
			f.startCall(t, task, "s", time.Now().Add(-6*time.Minute))
		}, []string{"working", "call running 6m", "reviewing, review 2, 9m"}},
		{"a call that ended its turn while background work runs", func(t *testing.T, f testCrew, task Task) {
			f.writes(t, runsACall(t, f.Crew, task, reviewing).ID+".jsonl", startsATurn+servesTheApp+endsItsTurn)
		}, []string{"working", "idle, 1 bg task", "reviewing, review 2, <1m", "in the background: Serve the app"}},
		{"between calls", func(t *testing.T, f testCrew, task Task) {
			enteredAgo(t, task, 3*time.Hour, reviewing)
		}, []string{"working", "reviewing, review 2, 3h"}},
		{"stopped by the user", func(t *testing.T, f testCrew, task Task) {
			enteredAgo(t, task, 3*time.Hour, worker.Stopped{Then: reviewing})
		}, []string{"needs-input", "stopped by you, 3h"}},
		{"a call on another machine", func(t *testing.T, f testCrew, task Task) {
			runsACall(t, f.Crew, task, reviewing)
			f.Host = "laptop"
		}, []string{"working", "call can't be seen from this machine", "reviewing, review 2, <1m"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, task := nowLedger(t)
			tc.does(t, testCrew{Crew: c}, task)
			r := reportOn(c)
			if got, want := words(rowText(t, r, "001-task")), "001-task "+strings.Join(tc.want, " "); got != want {
				t.Errorf("the plain row is %q, want %q", got, want)
			}
			m := liveOn(r)
			m.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
			goTo(t, m, "001-task")
			live := words(ansi.Strip(strings.Join(screen(m), " ")))
			for _, want := range tc.want {
				if !strings.Contains(live, want) {
					t.Errorf("the live view doesn't say %q:\n%s", want, live)
				}
			}
		})
	}
}

// The count of workers takes in the tasks with a call running, and not one that
// has none, and says how many calls only another machine can see.
func TestStatusCountsTheTasksWithACallRunning(t *testing.T) {
	c, task := nowLedger(t)
	c.Settings = Settings{"MAX_WORKERS": "3"}
	runsACall(t, c, task, worker.Implementing{})
	testCrew{Crew: c}.moves(t, reportTask(t, c, "p", "002-between-calls", false, "project: p"), "dispatch", worker.Implementing{})
	if got, want := workersLine(reportOn(c)).head, "workers running: 1/3"; got != want {
		t.Errorf("here, status says %q, want %q", got, want)
	}
	c.Host = "laptop"
	if got, want := workersLine(reportOn(c)).head, "workers running: 0/3, and 1 call can't be seen from this machine"; got != want {
		t.Errorf("on another machine, status says %q, want %q", got, want)
	}
}

// A driven task's row has the status its step gives it, not the one in its file.
func TestStatusRowHasADrivenTasksStatus(t *testing.T) {
	c, task := nowLedger(t)
	add(t, task, Record{Payload: &Stepped{Step: "with-user", Move: "HandedOver"}})
	stuck, _, _ := stuckTask(t)
	for want, c := range map[string]*Crew{"pr-open": c, "unknown": stuck} {
		if row := rowText(t, reportOn(c), "001-task"); !strings.Contains(row, "001-task  "+want) {
			t.Errorf("001's row = %q, want its status to be %s", row, want)
		}
	}
}

// A task's row says what its worker last said it's doing, and how long ago:
// in its notes in the plain text, and in the live view only in the strip, when
// the cursor is on it.
func TestStatusShowsTheWorkersLatestLineWithItsAge(t *testing.T) {
	c, task := nowLedger(t)
	recordNow(t, task, "running the gates on a59f8f5", time.Now().Add(-9*time.Minute))
	recordNow(t, task, "waiting for CI on dda4dd9e (about 20m), then checking gate 2", time.Now().Add(-4*time.Minute))
	r := reportOn(c)
	note := "now: waiting for CI on dda4dd9e (about 20m), then checking gate 2 (4m ago)"
	if row := rowText(t, r, "001-task"); !strings.HasSuffix(row, "  "+note) || strings.Contains(row, "a59f8f5") {
		t.Errorf("001's row = %q, want it to end with only the latest line: %q", row, note)
	}

	m := liveOn(r)
	openAll(m)
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 60})
	goTo(t, m, "001-task")
	if strip := stripSays(m); strip != note {
		t.Errorf("on 001 the strip says %q, want %q", strip, note)
	}
	if row := words(strings.Join(m.shown[m.cursor].drawn, " ")); strings.Contains(row, "now:") {
		t.Errorf("001's row in the live view = %q, want the line left to the strip", row)
	}
}

// A line recorded before the task's status changed is from an earlier stage,
// so the row leaves it out: once the task is handed over, say.
func TestStatusLeavesOutALineFromBeforeTheStatusChanged(t *testing.T) {
	c, task := nowLedger(t)
	recordNow(t, task, "running the gates", time.Now().Add(-4*time.Minute))
	if row := rowText(t, reportOn(c), "001-task"); !strings.HasSuffix(row, "now: running the gates (4m ago)") {
		t.Fatalf("001's row while working = %q, want it to end with the line", row)
	}
	if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	if row := rowText(t, reportOn(c), "001-task"); strings.Contains(row, "now:") {
		t.Errorf("001's row once handed over = %q, want no line from before", row)
	}
}

// However long a background command is, the plain text's worker column is as
// wide as with a short one: the notes name it instead.
func TestPrintReportKeepsTheWorkerColumnShortForALongBackgroundCommand(t *testing.T) {
	heading := func(commands ...string) string {
		for _, line := range strings.Split(plainText(waitingReport(t, commands...)), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "task ") {
				return line
			}
		}
		t.Fatal("no headings")
		return ""
	}
	if short, long := heading("bin/rails server"), heading(longCommand); long != short {
		t.Errorf("with a 300-character command the headings read\n%q\nwith a short one\n%q", long, short)
	}
}

// The plain text asks GitHub only about the PRs of the projects in its scope,
// and git only about their branches: with --project, with the default project,
// and with --all, which takes in every project.
func TestPlainStatusReadsOnlyTheProjectsInItsScope(t *testing.T) {
	c := statusLedger(t)
	calls := logCalls(t, fakesOf(c))
	writeFile(t, c, "", "config", "defaults.env")
	prsOf := map[string]string{"p": "https://github.com/o/r/", "q": "https://github.com/o/q/"} // as statusLedger names them
	repos := map[string]string{}
	for _, p := range []string{"p", "q"} {
		repos[p] = stackRepo(t, "agent/"+p+"-parent", "agent/"+p+"-stacked")
		writeFile(t, c, "REPO="+repos[p]+"\n", "projects", p, "project.env")
		reportTask(t, c, p, "030-parent", false, "status: working", "base: main", "branch: agent/"+p+"-parent")
		reportTask(t, c, p, "031-stacked", false, "status: working", "base: agent/"+p+"-parent", "branch: agent/"+p+"-stacked")
	}
	stdout := os.Stdout
	t.Cleanup(func() { os.Stdout = stdout })
	var err error
	os.Stdout, err = os.Create(t.TempDir() + "/stdout")
	if err != nil {
		t.Fatal(err)
	}
	// read is which projects a crew status asked GitHub and git about.
	read := func(project string, args ...string) (github, branches []string) {
		t.Helper()
		t.Setenv("CREW_PROJECT", project)
		calls.skip(t)
		if err := cmdStatus(c, append([]string{"--plain"}, args...)); err != nil {
			t.Fatal(err)
		}
		for _, call := range calls.next(t) {
			for _, p := range []string{"p", "q"} {
				if strings.HasPrefix(call, "gh pr view "+prsOf[p]) && !slices.Contains(github, p) {
					github = append(github, p)
				}
				if strings.HasPrefix(call, "git -C "+repos[p]+" ") && !slices.Contains(branches, p) {
					branches = append(branches, p)
				}
			}
		}
		slices.Sort(github)
		slices.Sort(branches)
		return github, branches
	}
	for _, tc := range []struct {
		project string
		args    []string
		want    []string
	}{
		{"", []string{"--project", "q"}, []string{"q"}},
		{"p", nil, []string{"p"}},
		{"q", nil, []string{"q"}},
		{"p", []string{"--all"}, []string{"p", "q"}},
	} {
		github, branches := read(tc.project, tc.args...)
		if !slices.Equal(github, tc.want) || !slices.Equal(branches, tc.want) {
			t.Errorf("crew status --plain %v, with CREW_PROJECT %q, read GitHub for %v and the branches of %v, want %v for both", tc.args, tc.project, github, branches, tc.want)
		}
	}
}

// Each task's line, and each line stacked under it, carries its own task, the
// one the live view's s shows.
func TestRowLinesCarryEachLinesOwnTask(t *testing.T) {
	parent := Task{Doc: Doc{Path: "/ledger/projects/p/tasks/010-parent.md"}}
	child := Task{Doc: Doc{Path: "/ledger/projects/p/tasks/011-child.md"}}
	l := rowLines(taskRow{Task: parent, Kids: []taskRow{{Task: child}}}, "")
	if l.task == nil || l.task.Path != parent.Path {
		t.Errorf("the parent's line carries %v, want %s", l.task, parent.Path)
	}
	if len(l.kids) != 1 || l.kids[0].task == nil || l.kids[0].task.Path != child.Path {
		t.Errorf("the line under it carries %v, want %s", l.kids, child.Path)
	}
}
