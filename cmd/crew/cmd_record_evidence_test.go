package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// evidenceCrew is a test crew whose task, high risk, has three acceptance
// criteria and a commit of its own on its branch, which it returns, in a
// project at the format crew migrate leaves.
func evidenceCrew(t *testing.T) (testCrew, Task, string) {
	t.Helper()
	f := newTestCrew(t, "git")
	task := f.task(t, "risk: high", "pr_mode: none", "auto_review: no")
	body := strings.Replace(contents(t, task.Doc), "## Log\n", "## Acceptance criteria\n- It pages.\n- It sorts.\n- User check: it looks right.\n\n## Log\n", 1)
	if err := os.WriteFile(task.Path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeLedgerFormat(task.projectDir()); err != nil {
		t.Fatal(err)
	}
	runIn(t, f.Home, "git", "add", "-A")
	runIn(t, f.Home, "git", "commit", "-qm", "task")
	sha := gitRepo{t, f.worktree()}.commit("work", "a.go", "package a\n")
	return f, task, sha
}

func TestRecordedEvidenceReadsBackAsRecorded(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	link := "![the list](https://github.com/o/evidence/blob/abc/001/list.png?raw=true)"
	for _, args := range [][]string{
		{"1", "--on", sha[:7], "--ran", "go test ./...: ok"},
		{"3", "--on", sha, "--not-run", "It needs a browser.\nTo try: open the list."},
		{"1", "--on", sha, "--ran", "go test ./...: ok\n" + link},
	} {
		if err := cmdRecordEvidence(f.Crew, append([]string{testTask}, args...)); err != nil {
			t.Fatalf("record-evidence %q: %v", args, err)
		}
	}
	if err := cmdRecordSecurityReview(f.Crew, []string{testTask, "One finding: a token in a log line; removed it."}); err != nil {
		t.Fatal(err)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	evidence := recordedEvidence(records)
	if len(evidence) != 2 {
		t.Fatalf("evidence for criteria %v; want 1 and 3", evidence)
	}
	for n, want := range map[int]CriterionEvidence{
		1: {Criterion: 1, Commit: sha, Ran: true, Shows: "go test ./...: ok\n" + link}, // the newest of two
		3: {Criterion: 3, Commit: sha, Ran: false, Shows: "It needs a browser.\nTo try: open the list."},
	} {
		if got := *evidence[n].Evidence(); got != want {
			t.Errorf("criterion %d's evidence = %+v; want %+v", n, got, want)
		}
	}
	review, ok := securityReviewRecord(records)
	if !ok || review.SecurityReview().Findings != "One finding: a token in a log line; removed it." {
		t.Errorf("security review = %+v, %v; want its findings and what was done", review.SecurityReview(), ok)
	}
	if got := (gitRepo{t, f.Home}).git("log", "-1", "--format=%s"); got != "record-security-review "+testTask {
		t.Errorf("the ledger's last commit = %q; want the security review's", got)
	}
}

// A commit named relative to a checkout, such as HEAD, is the one the worker
// has in the task's worktree, not the one the repo's own checkout has.
func TestRecordEvidenceResolvesHEADInTheTaskWorktree(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	if err := cmdRecordEvidence(f.Crew, []string{testTask, "1", "--on", "HEAD", "--ran", "ok"}); err != nil {
		t.Fatal(err)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	if got := recordedEvidence(records)[1].Evidence().Commit; got != sha {
		t.Errorf("--on HEAD recorded %s; want the worktree's HEAD, %s", got, sha)
	}
}

// Evidence crew can't record is refused with what's wrong, and the ledger is
// left as it was.
func TestRecordEvidenceRefuses(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	offBranch := gitRepo{t, f.repo}.commit("on main", "b.go", "package b\n")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"a criterion past the brief's", []string{"4", "--on", sha, "--ran", "ok"}, "has acceptance criteria 1 to 3, not 4"},
		{"criterion 0", []string{"0", "--on", sha, "--ran", "ok"}, "not 0"},
		{"not a number", []string{"one", "--on", sha, "--ran", "ok"}, "not one"},
		{"a commit off the branch", []string{"1", "--on", offBranch, "--ran", "ok"}, "isn't on the task's branch " + testBranch},
		{"a commit the branch only has from its base", []string{"1", "--on", sha + "~", "--ran", "ok"}, "holds none of the task's own work, only what its branch has from main"},
		{"no commit at all", []string{"1", "--on", "deadbeef", "--ran", "ok"}, "deadbeef isn't a commit"},
		{"no commit named", []string{"1", "--ran", "ok"}, "name the commit the check ran on"},
		{"no word on whether it ran", []string{"1", "--on", sha}, "say whether the check ran"},
		{"both words", []string{"1", "--on", sha, "--ran", "ok", "--not-run", "no"}, "say whether the check ran"},
		{"ran, saying nothing", []string{"1", "--on", sha, "--ran", "  "}, "--ran is empty"},
		{"not run, saying nothing", []string{"3", "--on", sha, "--not-run", ""}, "--not-run is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := cmdRecordEvidence(f.Crew, append([]string{testTask}, tc.args...))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("record-evidence %q = %v; want it refused: %q", tc.args, err, tc.want)
			}
			assertNothingRecorded(t, f, task)
		})
	}
	if err := cmdRecordSecurityReview(f.Crew, []string{testTask, " \n "}); err == nil || !strings.Contains(err.Error(), "say what the security review found") {
		t.Errorf("record-security-review with nothing to say = %v; want it refused", err)
	}
	assertNothingRecorded(t, f, task)
}

// A commit before the one crew recorded the task's work starting from is the
// parent's, even once the parent's rebase leaves it off origin/<base>.
func TestRecordEvidenceRefusesACommitBeforeTheRecordedBase(t *testing.T) {
	f, task, _ := evidenceCrew(t)
	g := gitRepo{t, f.worktree()}
	parent := g.commit("parent's first", "p1.go", "package p\n")
	cut := g.commit("parent's second", "p2.go", "package p\n")
	g.commit("own work", "c.go", "package c\n")
	task.Set("base_sha", cut)
	runIn(t, f.Home, "git", "commit", "-qam", "task")
	err := cmdRecordEvidence(f.Crew, []string{testTask, "1", "--on", parent, "--ran", "ok"})
	if err == nil || !strings.Contains(err.Error(), "holds none of the task's own work") {
		t.Errorf("record-evidence on a commit before base_sha = %v; want it refused", err)
	}
	assertNothingRecorded(t, f, task)
}

// assertNothingRecorded: the task has no records file, and the ledger has no
// changes since the task was written.
func assertNothingRecorded(t *testing.T, f testCrew, task Task) {
	t.Helper()
	if _, err := os.Stat(task.RecordsPath()); !os.IsNotExist(err) {
		t.Errorf("a records file was written: %v", err)
	}
	if got := (gitRepo{t, f.Home}).git("log", "-1", "--format=%s"); got != "task" {
		t.Errorf("the ledger's last commit = %q; want none since the task's", got)
	}
	if changed := f.ledgerChanges(); len(changed) > 0 {
		t.Errorf("the ledger changed: %q", changed)
	}
}

// Before crew migrate, each command refuses, naming it, and writes nothing.
func TestRecordEvidenceBeforeMigrate(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	if err := os.WriteFile(ledgerFormatPath(task.projectDir()), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runIn(t, f.Home, "git", "commit", "-qam", "task")
	for name, err := range map[string]error{
		"record-evidence":        cmdRecordEvidence(f.Crew, []string{testTask, "1", "--on", sha, "--ran", "ok"}),
		"record-security-review": cmdRecordSecurityReview(f.Crew, []string{testTask, "Nothing found."}),
	} {
		if err == nil || !strings.Contains(err.Error(), "run crew migrate") {
			t.Errorf("%s before crew migrate = %v; want it to say to run crew migrate", name, err)
		}
	}
	assertNothingRecorded(t, f, task)
}

// A home that crew migrate brought to the current format, with records from
// before these were added, reads and writes them as it is, beside the records
// it already has: they add no format of their own.
func TestEvidenceRecordsNeedNoMigrate(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	learn := newRecord("crew migrate", nil)
	learn.Payload = &ToLearn{Text: "Does it page?"}
	if err := task.AddRecords(learn); err != nil {
		t.Fatal(err)
	}
	if err := cmdRecordEvidence(f.Crew, []string{testTask, "1", "--on", sha, "--ran", "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdRecordSecurityReview(f.Crew, []string{testTask, "Nothing found."}); err != nil {
		t.Fatal(err)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	if _, reviewed := securityReviewRecord(records); len(records) != 3 || len(recordedEvidence(records)) != 1 || !reviewed {
		t.Errorf("records = %+v; want the item to learn, the evidence and the security review", records)
	}
}

// crew hand-over decides from the evidence and security review recorded
// through crew, and from nothing typed under ## Evidence: each criterion's
// newest record counts, and one recorded as not run is refused unless it's a
// user check.
func TestHandOverDecidesFromEvidenceRecords(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	gitRepo{t, f.worktree()}.git("push", "-q", "origin", "HEAD:"+testBranch)
	// What's typed is for people: an entry for each criterion, the first saying
	// its check wasn't run, and a security review, none of them recorded.
	short := sha[:7]
	if err := task.AppendToSection(evidenceHeading, "### 1. It pages. (on "+short+")\nNot done. To try: page through it.\n\n"+
		"### 2. It sorts. (on "+short+")\nok\n\n### 3. User check: it looks right. (on "+short+")\nok\n\n"+securityReview+"\nNothing found.\n"); err != nil {
		t.Fatal(err)
	}
	record := func(n, flag, shows string) {
		t.Helper()
		if err := cmdRecordEvidence(f.Crew, []string{testTask, n, "--on", sha, flag, shows}); err != nil {
			t.Fatal(err)
		}
	}
	handOver := func(refused, want string) {
		t.Helper()
		if err := cmdHandOver(f.Crew, []string{testTask}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("hand-over with %s = %v; want it refused with %q", refused, err, want)
		}
	}

	handOver("evidence typed but not recorded", "no evidence recorded for acceptance criteria 1, 2, 3 of 3: run each one's check, and record it with crew record-evidence "+testTask+" <n> --on <sha>")
	record("1", "--ran", "go test: ok")
	record("2", "--ran", "go test: ok")
	record("3", "--not-run", "It needs a browser. To try: open it.")
	handOver("a criterion recorded as not run", "evidence for acceptance criteria 3 is recorded as not run")
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only a browser shows it."}); err != nil {
		t.Fatal(err)
	}
	record("2", "--not-run", "CI was down.")
	handOver("a criterion recorded as ran, then as not run", "evidence for acceptance criteria 2 is recorded as not run")
	record("2", "--ran", "go test: ok")
	handOver("its security review typed but not recorded", "high risk: run /security-review, act on its findings, record them with crew record-security-review "+testTask)
	if err := cmdRecordSecurityReview(f.Crew, []string{testTask, "Nothing found."}); err != nil {
		t.Fatal(err)
	}
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over with every criterion recorded as ran, but the user check, and its security review = %v; want it handed over", err)
	}
	if st := task.Status(); st != PROpen {
		t.Errorf("hand-over left the task %s, want pr-open", st)
	}
}

// Until the PR body's Evidence goes, hand-over still checks it has an item for
// each criterion, naming a commit whose work is the branch's now. What its
// items say about the checks decides nothing.
func TestHandOverChecksThePRBodysEvidence(t *testing.T) {
	f, task, stale := evidenceCrew(t)
	head := gitRepo{t, f.worktree()}.commit("more work", "a.go", "package a // more\n")
	gitRepo{t, f.worktree()}.git("push", "-q", "origin", "HEAD:"+testBranch)
	// Below high risk, so it needs no automated review or security review.
	for _, field := range []string{"risk: medium", "pr_mode: draft", "pr: " + testPR} {
		k, v, _ := strings.Cut(field, ": ")
		if err := task.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"1", "2", "3"} {
		if err := cmdRecordEvidence(f.Crew, []string{testTask, n, "--on", head, "--ran", "go test: ok"}); err != nil {
			t.Fatal(err)
		}
	}
	f.fakes.gh.PRs = []fakePR{prOpen()}
	for _, c := range []struct{ name, items, want string }{
		{"no item for a criterion", "1. It pages. (on " + head[:7] + "): ok\n3. User check: it looks right. (on " + head[:7] + "): ok\n",
			"the PR body's Evidence has no item for acceptance criteria 2 of 3"},
		{"an item on work the branch no longer has", "1. It pages. (on " + head[:7] + "): ok\n2. It sorts. (on " + stale[:7] + "): ok\n3. User check: it looks right. (on " + head[:7] + "): ok\n",
			"evidence ran on other work than the branch has now, here and on origin, in the PR body: 2 (on " + stale[:7] + ")"},
	} {
		f.fakes.gh.PRs[0].Body = "## Evidence\n\n" + c.items
		if err := cmdHandOver(f.Crew, []string{testTask}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("hand-over with %s in the PR body = %v; want it refused with %q", c.name, err, c.want)
		}
	}
	f.fakes.gh.PRs[0].Body = "## Evidence\n\n1. It pages. (on " + head[:7] + "): Not done. To try: page through it.\n" +
		"2. It sorts. (on " + head[:7] + "): ok\n3. User check: it looks right. (on " + head[:7] + "): ok\n"
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Errorf("hand-over with a PR body item that says its check wasn't run, for a criterion recorded as ran = %v; want it handed over", err)
	}
}

// proseEvidence is a task whose evidence is typed under ## Evidence, for
// people to read: crew decides nothing from it.
const proseEvidence = "# A\n\n## Evidence\n<!-- One entry for each criterion. -->\n" +
	"### 1. It pages (on abc1234)\n```\n$ go test\n  ## not a heading\nok\n```\n\nIt ran.\n\n" +
	"### Security review\nNothing found.\n\n## Log\n- x\n"

// crew show gives the evidence typed under ## Evidence as it's written, and
// above it the evidence and security review recorded through crew: each
// criterion's newest record, and the newest review.
func TestShownTaskEvidence(t *testing.T) {
	task := learnTask(t, proseEvidence)
	if got, _ := shownTask(task.Path); got != proseEvidence {
		t.Errorf("shownTask of a task with prose evidence =\n%s\nwant the file as it is", got)
	}

	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	sha := strings.Repeat("abc1234", 5) + "abcde"
	criteria := "## Acceptance criteria\n- It pages.\n  Check: go test.\n- User check: it looks right.\n\n"
	task = learnTask(t, "# A\n\n"+criteria+strings.TrimPrefix(proseEvidence, "# A\n\n"))
	for _, r := range []Record{
		{ID: "aaaaaaaa", At: at, By: "crew record-evidence", Payload: &CriterionEvidence{Criterion: 1, Commit: sha, Ran: true, Shows: "go test: FAIL"}},
		{ID: "bbbbbbbb", At: at, By: "crew record-evidence", Payload: &CriterionEvidence{Criterion: 2, Commit: sha, Shows: "It needs a browser.\nTo try: open the list."}},
		{ID: "cccccccc", At: at.Add(time.Hour), By: "crew record-evidence", Payload: &CriterionEvidence{Criterion: 1, Commit: sha, Ran: true, Shows: "go test: ok\n![the list](https://example.com/list.png)"}},
		{ID: "dddddddd", At: at, By: "crew record-evidence", Payload: &CriterionEvidence{Criterion: 3, Commit: sha, Ran: true, Shows: "ok"}},
		{ID: "eeeeeeee", At: at, By: "crew record-security-review", Payload: &SecurityReview{"Nothing found."}},
	} {
		if err := task.AddRecords(r); err != nil {
			t.Fatal(err)
		}
	}
	want := "# A\n\n" + criteria + "## Evidence\n<!-- One entry for each criterion. -->\n" +
		"### 1. It pages. (on abc1234abc12)\nRan; recorded 2026-11-25 11:00 by crew record-evidence:\ngo test: ok\n![the list](https://example.com/list.png)\n\n" +
		"### 2. User check: it looks right. (on abc1234abc12)\nNot run; recorded 2026-11-25 10:00 by crew record-evidence:\nIt needs a browser.\nTo try: open the list.\n\n" +
		"### 3. (a criterion the brief no longer has) (on abc1234abc12)\nRan; recorded 2026-11-25 10:00 by crew record-evidence:\nok\n\n" +
		"### Security review\nRecorded 2026-11-25 10:00 by crew record-security-review:\nNothing found.\n\n" +
		strings.TrimPrefix(proseEvidence, "# A\n\n## Evidence\n<!-- One entry for each criterion. -->\n")
	if got, _ := shownTask(task.Path); got != want {
		t.Errorf("shownTask of a task with evidence records =\n%s\nwant\n%s", got, want)
	}

	noSection := learnTask(t, "# C\n\n## Log\n- x\n")
	if err := noSection.AddRecords(Record{ID: "eeeeeeee", At: at, By: "crew record-security-review", Payload: &SecurityReview{"Nothing found."}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := shownTask(noSection.Path); got != "# C\n\n## Evidence\n### Security review\nRecorded 2026-11-25 10:00 by crew record-security-review:\nNothing found.\n\n## Log\n- x\n" {
		t.Errorf("shownTask of a task with records and no section = %q; want the section before Log", got)
	}
	if err := os.WriteFile(noSection.RecordsPath(), []byte("oops\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := shownTask(noSection.Path); !strings.Contains(got, "## Evidence\ncrew can't read the evidence recorded through crew: 001-a.records.jsonl:1: not a record crew can read") {
		t.Errorf("shownTask with an unreadable records file = %q; want the Evidence section to say so", got)
	}
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	if got, _ := shownTask(task.Path); !strings.Contains(got, "## Evidence\n<!-- One entry for each criterion. -->\n### 1. It pages (on abc1234)") {
		t.Errorf("shownTask before crew migrate = %q; want its Evidence as written", got)
	}
}
