package main

import (
	"os"
	"strings"
	"testing"
)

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
