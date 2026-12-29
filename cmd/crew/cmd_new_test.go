package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// In a home that upgraded but hasn't run crew migrate, hand-over can't read the
// evidence recorded for the task, so it refuses, naming crew migrate, rather
// than take there to be none, or read the prose under ## Evidence instead.
func TestCheckEvidenceRefusesBeforeMigrate(t *testing.T) {
	task := learnTask(t, "## Acceptance criteria\n- one\n\n## Evidence\n### 1. one (on 0a1b2c3)\nok\n\n## Log\n")
	os.WriteFile(ledgerFormatPath(task.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644)
	err := checkEvidence(task, t.TempDir())
	if want := "can't read the evidence recorded for this task: p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("checkEvidence = %v; want %q", err, want)
	}
}

// Evidence that says a check failed is refused until newer evidence says it held.
func TestCheckEvidenceRefusesAFailedCheck(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAllButTheBody(t, task, sha)
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 2, Commit: sha, Ran: true, Failed: true, Shows: "go test: FAIL"}})
	if err := checkEvidence(task, f.repo); err == nil || !strings.HasPrefix(err.Error(), "the newest evidence for acceptance criteria 2 says the check failed") {
		t.Errorf("checkEvidence with criterion 2's check failed = %v; want it refused for 2", err)
	}
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 2, Commit: sha, Ran: true, Shows: "go test: ok"}})
	if err := checkEvidence(task, f.repo); err != nil {
		t.Errorf("checkEvidence once criterion 2's check held = %v; want it accepted", err)
	}
}

// crew check-base notes the merge of a first run's parent that crew sync hasn't
// seen yet, recording the change of status as its own. Before crew migrate it
// can't tell whether the task has been handed over, so it refuses and leaves
// the parent as it was.
func TestCheckBaseRecordsTheMergeOfAParent(t *testing.T) {
	f := newTestCrew(t, "git")
	parent := f.task(t, "status: pr-open", "pr: "+testPR)
	merged := prOpen()
	merged.State = "MERGED"
	f.fakes.gh.PRs = []fakePR{merged}
	g := gitRepo{t, f.repo}
	parentTip := g.git("rev-parse", "origin/"+testBranch)
	reportTask(t, f.Crew, "p", "002-child", false, "project: p", "status: working", "base: "+testBranch, "branch: agent/child", "base_sha: "+parentTip)
	checkBase := func() (string, error) {
		said := watchTerminal(t)
		err := cmdCheckBase(f.Crew, []string{"002-child"})
		f.unlock()
		return said(), err
	}

	if err := os.Remove(ledgerFormatPath(parent.projectDir())); err != nil {
		t.Fatal(err)
	}
	want := "can't tell whether 002-child has been handed over: p's ledger isn't migrated to this crew's records yet: run crew migrate"
	if _, err := checkBase(); err == nil || err.Error() != want {
		t.Errorf("check-base before crew migrate = %v; want %q", err, want)
	}
	if parent.Status() != PROpen {
		t.Errorf("the parent is %s; want it left pr-open", parent.Status())
	}

	if err := writeLedgerFormat(parent.projectDir()); err != nil {
		t.Fatal(err)
	}
	checkBase()
	checkBase()
	history, err := parent.StatusHistory()
	if err != nil || len(history) != 1 || history[0].StatusChanged().To != Merged || history[0].By != "crew check-base" {
		t.Errorf("the parent's status history %+v, %v; want merged by crew check-base, once", history, err)
	}
}

// When only the parent's PR can't be read, readTaskPRs gives the task's own
// beside the error, for a caller that can go on without the parent's.
func TestReadTaskPRsGivesTheTasksOwnWhenTheParentsCantBeRead(t *testing.T) {
	f := newTestCrew(t, "git")
	const parentPR = "https://github.com/o/r/pull/99" // GitHub has no such PR
	f.task(t, "status: pr-open", "pr: "+parentPR)
	reportTask(t, f.Crew, "p", "002-child", false, "project: p", "status: working", "base: "+testBranch, "branch: agent/child", "pr: "+testPR)
	f.fakes.gh.PRs = []fakePR{prOpen()}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	child, err := f.resolveTask("002-child")
	if err != nil {
		t.Fatal(err)
	}

	own, parents, err := f.readTaskPRs(p, child)
	if want := "couldn't read " + testTask + "'s PR: gh pr view " + parentPR + " failed"; err == nil || err.Error() != want {
		t.Errorf("readTaskPRs = %v, want %q", err, want)
	}
	if own == nil || own.State != "OPEN" || parents != nil {
		t.Errorf("readTaskPRs gave the task's PR %+v and the parent's %+v; want the task's open one, and none", own, parents)
	}
}

// Before crew migrate, hand-over can't read the records it decides from, such
// as whether this is the task's first hand-over, or record that the task moves
// to pr-open, so it refuses: the task stays the worker's, with no word it was
// handed over. A task whose reviews are still only text isn't taken to have
// none.
func TestHandOverRefusesAChangeItCantRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "pr_mode: none")
	g := gitRepo{t, f.worktree()}
	g.commit("the work", "work.txt", "the work")
	g.git("push", "-q", "origin", "HEAD")
	work := g.git("rev-parse", "--short", "HEAD")
	task.InsertBefore("## Log", "## Acceptance criteria\n- It works.\n\n## Evidence\n### 1. It works. (on "+work+")\nRan it: it works.\n\n"+
		"## Automated reviews\n### Automated review 1 — 2026-11-20 10:00\n- Reviewers: Claude reviewer\nNo findings.\n\n")
	if err := os.WriteFile(ledgerFormatPath(task.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644); err != nil {
		t.Fatal(err)
	}

	err := cmdHandOver(f.Crew, []string{testTask})
	if want := "can't tell whether this is " + testTask + "'s first hand-over: p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("hand-over before crew migrate = %v, want %q", err, want)
	}
	if st := task.Status(); st != Working {
		t.Errorf("hand-over left the task %s, want working", st)
	}
	if log := contents(t, task.Doc); strings.Contains(log, "handed over") {
		t.Errorf("hand-over logged that it handed the task over:\n%s", log)
	}
}

// evidenceCrew is a test crew with one high-risk task that has three
// acceptance criteria. It returns the task and a commit on the task's branch
// that holds the task's own work. The project is at the ledger format crew
// migrate leaves.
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

// prTask is evidenceCrew's task below high risk, so it needs no security
// review, with its branch pushed and an open PR whose body its worker wrote
// before crew wrote PR bodies: an Evidence list of the worker's own.
func prTask(t *testing.T) (testCrew, Task, string) {
	t.Helper()
	f, task, sha := evidenceCrew(t)
	gitRepo{t, f.worktree()}.git("push", "-q", "origin", "HEAD:"+testBranch)
	for k, v := range map[string]string{"risk": "medium", "pr": testPR} {
		if err := task.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	pr := prOpen()
	pr.Body = "Adds paging.\n\n## Evidence\n\n1. It pages. (on 0a1b2c3): typed by the worker\n"
	f.fakes.gh.PRs = []fakePR{pr}
	return f, task, sha
}

// recordAllEvidence records evidence on sha for each of evidenceCrew's three
// criteria: the third, a user check, as not run.
func recordAllEvidence(t *testing.T, task Task, sha, shows string) {
	t.Helper()
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 1, Commit: sha, Ran: true, Shows: shows}})
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 2, Commit: sha, Ran: true, Shows: shows}})
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 3, Commit: sha, Shows: "It needs a browser.\nTo try: open the list."}})
}

// crew hand-over decides from each criterion's newest evidence record, and
// from nothing typed under ## Evidence: an entry typed as not run refuses
// nothing when its criterion is recorded as ran. tests/crew-e2e.sh checks
// hand-over's other refusals.
func TestHandOverDecidesFromTheNewestEvidenceRecord(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	gitRepo{t, f.worktree()}.git("push", "-q", "origin", "HEAD:"+testBranch)
	// Below high risk, so it needs no security review.
	if err := task.Set("risk", "medium"); err != nil {
		t.Fatal(err)
	}
	if err := task.AppendToSection(evidenceHeading, "### 1. It pages. (on "+sha[:7]+")\nNot done. To try: page through it.\n"); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 3; n++ {
		add(t, task, Record{Payload: &CriterionEvidence{Criterion: n, Commit: sha, Ran: true, Shows: "go test: ok"}})
	}
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 2, Commit: sha, Shows: "CI was down."}})
	if err := cmdHandOver(f.Crew, []string{testTask}); err == nil || !strings.Contains(err.Error(), "evidence for acceptance criteria 2 is recorded as not run") {
		t.Errorf("hand-over with criterion 2 recorded as ran, then as not run = %v; want it refused for 2", err)
	}
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 2, Commit: sha, Ran: true, Shows: "go test: ok"}})
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over with every criterion's newest record ran, and 1 typed as not run = %v; want it handed over", err)
	}
	if st := task.Status(); st != PROpen {
		t.Errorf("hand-over left the task %s, want pr-open", st)
	}
}

// Each hand-over writes the whole PR body, in place of what the PR had: the
// worker's recorded part, then the Evidence list from the newest records.
func TestHandOverWritesThePRBodyFromTheRecords(t *testing.T) {
	f, task, sha := prTask(t)
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, "Adds paging.\n")}); err != nil {
		t.Fatal(err)
	}
	wantBody := func() string {
		t.Helper()
		records, err := task.Records()
		if err != nil {
			t.Fatal(err)
		}
		p, err := f.ledgerProject("p")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := prBody(p, task, records)
		return body
	}
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over: %v", err)
	}
	if got, want := f.fakes.gh.PRs[0].Body, wantBody(); got != want {
		t.Errorf("PR body after hand-over =\n%s\nwant\n%s", got, want)
	}

	// New work, and evidence for it: the next hand-over writes the list again.
	next := gitRepo{t, f.worktree()}.commit("more work", "b.go", "package a\n")
	gitRepo{t, f.worktree()}.git("push", "-q", "origin", "HEAD:"+testBranch)
	recordAllEvidence(t, task, next, "go test ./... -run Sort: ok")
	if err := task.SetStatus(AddressingFeedback, "test"); err != nil {
		t.Fatal(err)
	}
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over after new work: %v", err)
	}
	if got, want := f.fakes.gh.PRs[0].Body, wantBody(); got != want || strings.Contains(got, sha[:12]) {
		t.Errorf("PR body after the second hand-over =\n%s\nwant the newest records' list alone:\n%s", got, want)
	}
}

// A pr_body record crew pr-body wrote before the cutover reads as it did: hand-over
// writes its text to the PR, under the attribution line, and adds the Evidence list
// unless the project follows its repo's own PR conventions.
func TestHandOverWritesAPRBodyRecordedBeforeTheCutover(t *testing.T) {
	for convention, list := range map[string]func(sha string) string{
		"crew": func(sha string) string {
			on := " (on " + sha[:12] + ")\n\n   "
			return "\n\n## Evidence\n" +
				"\n1. It pages." + on + "go test ./...: ok\n" +
				"\n2. It sorts." + on + "go test ./...: ok\n" +
				"\n3. User check: it looks right." + on + "Not run here: for the reviewer to check.\n\n   It needs a browser.\n   To try: open the list."
		},
		"repo": func(string) string { return "" },
	} {
		t.Run(convention, func(t *testing.T) {
			f, task, sha := prTask(t)
			f.setting(t, "PR_CONVENTIONS="+convention)
			if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
				t.Fatal(err)
			}
			old := newRecord("crew pr-body", nil)
			old.Payload = &PRBody{Text: "Adds paging.\n"}
			if err := task.AddRecords(old); err != nil {
				t.Fatal(err)
			}
			recordAllEvidence(t, task, sha, "go test ./...: ok")
			if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
				t.Fatalf("hand-over: %v", err)
			}
			if got, want := f.fakes.gh.PRs[0].Body, attribution+"\n\nAdds paging."+list(sha)+"\n"; got != want {
				t.Errorf("PR body after hand-over = %q, want %q", got, want)
			}
		})
	}
}

// handOverReady is prTask with a PR body and evidence recorded for every
// criterion, so nothing refuses its hand-over.
func handOverReady(t *testing.T) (testCrew, Task) {
	t.Helper()
	f, task, sha := prTask(t)
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, "Adds paging.\n")}); err != nil {
		t.Fatal(err)
	}
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	return f, task
}

// While the evidence repo lacks a file crew published, crew hand-over leaves the PR and the
// task as they are. The next one, once the repo is back, sends it and hands over.
func TestHandOverWaitsForTheEvidenceRepo(t *testing.T) {
	f, task := handOverReady(t)
	remote, clone := f.evidenceRepo(t)
	f.setting(t, "EVIDENCE_REPO="+remote)
	shot := clone.commit(testTask+": shot.png", "shot.png", "PNG")
	was, status := f.fakes.gh.PRs[0].Body, task.Status()
	cutOff(clone)

	err := cmdHandOver(f.Crew, []string{testTask})
	if err == nil || !strings.HasPrefix(err.Error(), "links to p's evidence don't all open yet: ") {
		t.Errorf("hand-over with the evidence repo gone = %v, want it to say the links don't open yet", err)
	}
	if got := f.fakes.gh.PRs[0].Body; got != was || task.Status() != status {
		t.Errorf("the refused hand-over left the PR body %q and the task %s, want %q and %s", got, task.Status(), was, status)
	}

	clone.git("remote", "set-url", "origin", remote)
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over once the evidence repo is back: %v", err)
	}
	if !holds(remote, "main", shot) || task.Status() != PROpen {
		t.Errorf("hand-over left the task %s; want it pr-open, and the evidence repo to hold %s", task.Status(), shot)
	}
}

// While crew hand-over writes the PR body, another crew command takes the
// ledger lock at once, and what it writes stays.
func TestNoCrewCommandWaitsOnTheHandOversPRBody(t *testing.T) {
	f, task := handOverReady(t)
	var landed func()
	f.whileRuns([]string{"gh", "pr", "edit", testPR, "--body-file"}, func() { landed = f.logMeanwhile(t, task) })
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over: %v", err)
	}
	if landed == nil {
		t.Fatal("hand-over never wrote the PR body")
	}
	landed()
	if task.Status() != PROpen {
		t.Errorf("hand-over left the task %s, want pr-open", task.Status())
	}
}

// crew hand-over checks the task again once GitHub has taken the PR body: a
// task abandoned or set to another status meanwhile isn't handed over, nor one
// whose PR or body changed since crew wrote it, which the next hand-over writes
// again.
func TestHandOverChecksAgainOnceThePRBodyIsWritten(t *testing.T) {
	for _, c := range []struct {
		name      string
		meanwhile func(t *testing.T, f testCrew, task Task)
		refused   string
		status    Status // the task's after the refusal
	}{
		{"abandoned", func(t *testing.T, f testCrew, task Task) {
			if err := task.SetStatus(Abandoned, "test"); err != nil {
				t.Error(err)
			}
		}, "task is 'abandoned': only a task in flight, and not in pr-open, can be handed over", Abandoned},
		{"set to needs-input", func(t *testing.T, f testCrew, task Task) {
			if err := task.SetStatus(NeedsInput, "test"); err != nil {
				t.Error(err)
			}
		}, "the task became 'needs-input' while crew hand-over wrote its PR body, so it wasn't handed over: find out why it changed before you hand over again", NeedsInput},
		{"its body recorded again", func(t *testing.T, f testCrew, task Task) {
			other := f.another()
			defer other.unlock()
			if err := cmdPRBody(other, []string{testTask, bodyFile(t, "Adds paging, faster.\n")}); err != nil {
				t.Error(err)
			}
		}, "the task's PR or its body changed while crew hand-over wrote it: hand over again", Working},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task := handOverReady(t)
			f.whileRuns([]string{"gh", "pr", "edit", testPR, "--body-file"}, func() { c.meanwhile(t, f, task) })
			err := cmdHandOver(f.Crew, []string{testTask})
			f.unlock()
			if err == nil || err.Error() != c.refused {
				t.Errorf("hand-over = %v, want %q", err, c.refused)
			}
			if st := task.Status(); st != c.status {
				t.Errorf("hand-over left the task %s, want %s", st, c.status)
			}
		})
	}
}

// What crew sync records while crew hand-over writes the PR body stays: the
// check made again doesn't record the PR as GitHub had it before.
func TestHandOverKeepsWhatSyncRecordedWhileItWroteThePRBody(t *testing.T) {
	f, task := handOverReady(t)
	const newer = "2099-01-01T00:00:00Z"
	f.whileRuns([]string{"gh", "pr", "edit", testPR, "--body-file"}, func() {
		other := f.another()
		defer other.unlock()
		if err := other.lock(); err != nil {
			t.Error(err)
			return
		}
		if err := task.Set("pr_updated", newer); err != nil {
			t.Error(err)
		}
	})
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over: %v", err)
	}
	f.unlock()
	if got := task.Get("pr_updated"); got != newer {
		t.Errorf("pr_updated = %q after the hand-over, want %q, which crew sync recorded while it wrote the PR body", got, newer)
	}
}

// A spike hands over from the ledger alone: its report needs no clone of the
// project on this machine.
func TestASpikeHandsOverWithNoCloneHere(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "kind: spike")
	add(t, task, Record{By: "crew conclude", Payload: &Concluded{"yes, by cursor"}})
	if err := os.RemoveAll(f.repo); err != nil {
		t.Fatal(err)
	}
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over of a spike with no clone here: %v", err)
	}
	f.unlock()
	if task.Status() != Done {
		t.Errorf("hand-over left the spike %s, want done", task.Status())
	}
}

// One crew hand-over of a task runs at a time: a second one while the first
// writes the PR body waits, so no older body lands on the PR after a newer one.
func TestOneHandOverAtATimeWritesThePRBody(t *testing.T) {
	f, task := handOverReady(t)
	f.whileRuns([]string{"gh", "pr", "edit", testPR, "--body-file"}, func() {
		f.fakes.change(func() { f.fakes.onRun = nil }) // the second's write, if it makes one, goes through
		other := f.another()
		err := cmdHandOver(other, []string{testTask})
		other.unlock()
		var waits *exitError
		if want := "another crew command is working in 001-task's worktree; this one can run once it's done"; !errors.As(err, &waits) || waits.code != exitNotYet || err.Error() != want {
			t.Errorf("a second hand-over while the first writes the PR body = %v, want it to exit %d saying %q", err, exitNotYet, want)
		}
	})
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over: %v", err)
	}
	f.unlock()
	if task.Status() != PROpen {
		t.Errorf("hand-over left the task %s, want pr-open", task.Status())
	}
}

// A body GitHub didn't take refuses the hand-over, and the next one writes it.
func TestHandOverRefusesWhenThePRBodyCantBeWritten(t *testing.T) {
	f, task, sha := prTask(t)
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, "Adds paging.\n")}); err != nil {
		t.Fatal(err)
	}
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	f.fakes.gh.NoEdits = true
	err := cmdHandOver(f.Crew, []string{testTask})
	if want := "couldn't write the PR body: gh pr edit " + testPR + " failed"; err == nil || err.Error() != want {
		t.Errorf("hand-over when gh pr edit fails = %v, want %q", err, want)
	}
	if st := task.Status(); st == PROpen {
		t.Error("hand-over set pr-open with the PR body unwritten")
	}
	f.fakes.gh.NoEdits = false
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil || task.Status() != PROpen {
		t.Errorf("hand-over once GitHub takes the body = %v, status %s; want pr-open", err, task.Status())
	}
}

func TestHandOverRefusesAPRWithNoBodyRecorded(t *testing.T) {
	f, task, sha := prTask(t)
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	before := f.fakes.gh.PRs[0].Body
	err := cmdHandOver(f.Crew, []string{testTask})
	want := "no PR body recorded: write it from templates/pr-body.md, all but its Evidence, which crew hand-over adds, and record it with crew pr-body 001-task <file>, then hand over again"
	if err == nil || err.Error() != want {
		t.Errorf("hand-over with no PR body recorded = %v, want %q", err, want)
	}
	if st := task.Status(); st == PROpen {
		t.Error("hand-over with no PR body recorded set pr-open")
	}
	if got := f.fakes.gh.PRs[0].Body; got != before {
		t.Errorf("a refused hand-over wrote the PR body:\n%s", got)
	}
}

// draftToLearn is a home whose draft, testTask, has two items still to learn:
// open, which is open, and settled, which crew learned settled. Its records
// and its task template are committed.
func draftToLearn(t *testing.T) (r recorder, open, settled Record) {
	t.Helper()
	r = newRecorder(t, ledgerFormat)
	template, err := os.ReadFile("../../templates/task.md")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, r.Crew, string(template), "templates", "task.md")
	open = add(t, r.task, Record{Payload: &ToLearn{"Does the API page by cursor?"}})
	settled = add(t, r.task, Record{Payload: &ToLearn{"Which index?"}})
	add(t, r.task, Record{Payload: &Learned{Item: settled.ID, Answer: "The existing one."}})
	runIn(t, r.Home, "git", "add", "-A")
	runIn(t, r.Home, "git", "commit", "-qm", "the draft's items")
	return r, open, settled
}

// A spike opened for a draft's item is tied to it by a record in the draft's
// records, which leaves the item open.
func TestNewTiesASpikeToTheItemItAnswers(t *testing.T) {
	r, open, _ := draftToLearn(t)
	out, err := r.run(t, cmdNew, "Try cursor paging", "--project", "p", "--kind", "spike", "--informs", "001", "--answers", open.ID)
	spike := Task{Doc{r.path("projects", "p", "tasks", "002-try-cursor-paging.md")}}
	if err != nil || out != spike.Path+"\n" {
		t.Fatalf("crew new = %q, %v; want the spike's path", out, err)
	}
	items, err := r.task.StillToLearn()
	if err != nil {
		t.Fatal(err)
	}
	if s := items[0].FollowUps; len(s) != 1 || *s[0].SpikeOpened() != (SpikeOpened{Item: open.ID, Spike: spike.ID()}) || s[0].By != "crew new" || !items[0].Open() {
		t.Errorf("the item's follow-ups = %+v, open %v; want crew new's record of the spike opened for it, leaving it open", s, items[0].Open())
	}
	if got := spike.Get("informs"); got != testTask {
		t.Errorf("the spike informs %q, want %s", got, testTask)
	}
	if got, _ := git(r.Home, "status", "--porcelain", "--", "projects"); got != "" {
		t.Errorf("left the ledger with %q uncommitted", got)
	}
}

func TestNewRefusesASpikeWithoutAnOpenItemOfItsDraft(t *testing.T) {
	// Each case's args and message name the draft's items as {open} and
	// {settled}, and when the settled one was settled as {settled on}.
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{
			"a spike that informs a draft and names no item",
			[]string{"--kind", "spike", "--informs", "001"},
			`a spike that informs a draft answers one of its items still to learn: name it with --answers ITEM ` +
				`(crew show 001-task lists them, and crew to-learn 001-task "<item>" adds one)`,
		},
		{
			"an item the draft doesn't have",
			[]string{"--kind", "spike", "--informs", "001", "--answers", "deadbeef"},
			"001-task has no item deadbeef still to learn (crew show 001-task lists them)",
		},
		{
			"an item already settled",
			[]string{"--kind", "spike", "--informs", "001", "--answers", "{settled}"},
			"{settled} is already settled, on {settled on}",
		},
		{
			"an item with no draft named",
			[]string{"--kind", "spike", "--answers", "{open}"},
			"--answers names an item still to learn of the draft the spike informs: name the draft with --informs",
		},
		{
			"an item for a kind that answers none",
			[]string{"--answers", "{open}"},
			"a build task doesn't take --answers",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, open, settled := draftToLearn(t)
			items := strings.NewReplacer("{open}", open.ID, "{settled}", settled.ID, "{settled on}", settled.At.Local().Format(logTime))
			args := []string{"Try cursor paging", "--project", "p"}
			for _, a := range c.args {
				args = append(args, items.Replace(a))
			}
			before, err := os.ReadFile(r.task.RecordsPath())
			if err != nil {
				t.Fatal(err)
			}
			out, err := r.run(t, cmdNew, args...)
			if want := items.Replace(c.want); err == nil || err.Error() != want || out != "" {
				t.Errorf("got %q, %v; want nothing printed and %q", out, err, want)
			}
			if after, _ := os.ReadFile(r.task.RecordsPath()); string(after) != string(before) {
				t.Errorf("wrote the draft's records:\n%s", after)
			}
			if tasks := r.files("tasks", "p"); len(tasks) != 1 {
				t.Errorf("left tasks %q; want the draft alone", tasks)
			}
			if got, _ := git(r.Home, "status", "--porcelain", "--", "projects"); got != "" {
				t.Errorf("left the ledger with %q", got)
			}
			if got, _ := git(r.Home, "log", "-1", "--format=%s"); got != "the draft's items" {
				t.Errorf("committed %q", got)
			}
		})
	}
}

// When the record that ties a new spike to its item can't be written, crew new
// takes the spike back out, so a second try makes one spike, not two.
func TestNewLeavesNoSpikeWhenItsItemRecordCantBeWritten(t *testing.T) {
	t.Cleanup(func() { rename = os.Rename })
	r, open, _ := draftToLearn(t)
	before, err := os.ReadFile(r.task.RecordsPath())
	if err != nil {
		t.Fatal(err)
	}
	rename = func(old, new string) error {
		if new == r.task.RecordsPath() {
			return errors.New("the write didn't land")
		}
		return os.Rename(old, new)
	}
	args := []string{"Try cursor paging", "--project", "p", "--kind", "spike", "--informs", "001", "--answers", open.ID}

	if out, err := r.run(t, cmdNew, args...); err == nil || err.Error() != "the write didn't land" || out != "" {
		t.Errorf("crew new = %q, %v; want nothing printed and the failed write", out, err)
	}
	if after, _ := os.ReadFile(r.task.RecordsPath()); string(after) != string(before) {
		t.Errorf("wrote the draft's records:\n%s", after)
	}
	if got, _ := git(r.Home, "status", "--porcelain", "--", "projects"); got != "" {
		t.Errorf("left the ledger with %q", got)
	}

	rename = os.Rename
	if out, err := r.run(t, cmdNew, args...); err != nil || out != r.path("projects", "p", "tasks", "002-try-cursor-paging.md")+"\n" {
		t.Errorf("crew new again = %q, %v; want the spike made as 002", out, err)
	}
}

// crew hand-over refuses the same way whatever the project's PR_CONVENTIONS:
// the setting changes only the body's shape. Each case readies prTask's task
// for hand-over but for one thing, and is refused for that thing. The commit
// dates are fixed, so both settings' repos have the same commits, and a
// refusal that names one reads the same under both.
func TestHandOverRefusesTheSameUnderEitherPRConvention(t *testing.T) {
	t.Setenv("GIT_AUTHOR_DATE", "2026-12-08T10:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-12-08T10:00:00Z")
	userCheck := func(t *testing.T, f testCrew) {
		t.Helper()
		if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
			t.Fatal(err)
		}
	}
	recordBody := func(t *testing.T, f testCrew) {
		t.Helper()
		if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, "Adds paging.\n")}); err != nil {
			t.Fatal(err)
		}
	}
	ready := func(t *testing.T, f testCrew, task Task, sha string) {
		t.Helper()
		userCheck(t, f)
		recordBody(t, f)
		recordAllEvidence(t, task, sha, "go test ./...: ok")
	}
	set := func(t *testing.T, task Task, key, value string) {
		t.Helper()
		if err := task.Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, refusal string
		setUp         func(t *testing.T, f testCrew, task Task, sha string)
	}{
		{"no evidence recorded", "no evidence recorded for acceptance criteria", func(t *testing.T, f testCrew, task Task, sha string) {
			userCheck(t, f)
			recordBody(t, f)
		}},
		{"evidence recorded as not run", "is recorded as not run", func(t *testing.T, f testCrew, task Task, sha string) {
			recordBody(t, f)
			recordAllEvidence(t, task, sha, "go test ./...: ok")
		}},
		{"evidence on other work", "ran on other work than the branch has now", func(t *testing.T, f testCrew, task Task, sha string) {
			ready(t, f, task, sha)
			gitRepo{t, f.worktree()}.commit("more work", "b.go", "package a\n")
			gitRepo{t, f.worktree()}.git("push", "-q", "origin", "HEAD:"+testBranch)
		}},
		{"high risk with no security review", "high risk: run /security-review", func(t *testing.T, f testCrew, task Task, sha string) {
			ready(t, f, task, sha)
			set(t, task, "risk", "high")
		}},
		{"no automated review", "automated review hasn't run for this task", func(t *testing.T, f testCrew, task Task, sha string) {
			ready(t, f, task, sha)
			set(t, task, "auto_review", "")
		}},
		{"an automated review of other commits", "automated review 1 no longer covers your branch", func(t *testing.T, f testCrew, task Task, sha string) {
			ready(t, f, task, sha)
			set(t, task, "auto_review", "")
			recordReviews(t, task, testReview{"2026-12-08 10:00", nil, nil})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			refusal := map[string]string{}
			for _, convention := range []string{"crew", "repo"} {
				f, task, sha := prTask(t)
				f.setting(t, "PR_CONVENTIONS="+convention)
				c.setUp(t, f, task, sha)
				err := cmdHandOver(f.Crew, []string{testTask})
				if err == nil || task.Status() == PROpen || !strings.Contains(err.Error(), c.refusal) {
					t.Fatalf("with PR_CONVENTIONS=%s, hand-over = %v, status %s; want it refused with %q", convention, err, task.Status(), c.refusal)
				}
				refusal[convention] = err.Error()
			}
			if refusal["crew"] != refusal["repo"] {
				t.Errorf("hand-over refused with PR_CONVENTIONS=crew:\n%s\nand with repo:\n%s\nwant the same refusal", refusal["crew"], refusal["repo"])
			}
		})
	}
}

// Hand-over takes the evidence crew kept for the branch's work, and still refuses
// what it sent to run again.
func TestHandOverTakesOnlyTheOldEvidenceCrewKept(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	repo := gitRepo{t, f.worktree()}
	judged := &EvidenceJudged{Commit: repo.commit("more work", "b.go", "package a\n")}
	repo.git("push", "-q", "origin", "HEAD:"+testBranch)
	for n, r := range recordedEvidence(recordsAfter(t, task, 0)) {
		judged.Verdicts = append(judged.Verdicts, EvidenceVerdict{Criterion: n, Wording: "It works.", Evidence: r.ID, Kept: n != 1, Reason: "b.go isn't tested."})
	}
	add(t, task, Record{Payload: judged})

	err := cmdHandOver(f.Crew, []string{testTask})
	if want := "acceptance criteria 1 (on " + sha[:12] + ") ran on other work than the branch has now"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("hand-over = %v, want criterion 1's evidence alone refused: %s", err, want)
	}
}

// Where a project follows its repo's own PR conventions, hand-over takes a body
// in the repo's shape, an Evidence section of its own included, and writes it
// in that project's shape (prBody).
func TestHandOverWritesTheBodyInTheRepoShapeUnderRepoConventions(t *testing.T) {
	f, task, sha := prTask(t)
	f.setting(t, "PR_CONVENTIONS=repo")
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	body := "## What\n\nAdds paging.\n\n## Evidence\n\n- `go test ./...` passes.\n\nCloses #12\n\n"
	if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, body)}); err != nil {
		t.Fatal(err)
	}
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over: %v", err)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.ledgerProject("p")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := prBody(p, task, records)
	if got := f.fakes.gh.PRs[0].Body; got != want {
		t.Errorf("PR body after hand-over = %q, want %q", got, want)
	}
}

// With no body recorded, where the repo's own PR conventions hold, hand-over
// says to write it that way, not from crew's template.
func TestHandOverRefusesAPRWithNoBodyRecordedUnderRepoConventions(t *testing.T) {
	f, task, sha := prTask(t)
	f.setting(t, "PR_CONVENTIONS=repo")
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	err := cmdHandOver(f.Crew, []string{testTask})
	want := "no PR body recorded: write it the way the repo's own PRs are written, and record it with crew pr-body 001-task <file>, then hand over again"
	if err == nil || err.Error() != want {
		t.Errorf("hand-over with no PR body recorded = %v, want %q", err, want)
	}
	if st := task.Status(); st == PROpen {
		t.Error("hand-over with no PR body recorded set pr-open")
	}
}

// offBase tells a rebase crew can plan from a branch that holds commits its base
// lacks (astray), and from one with nowhere to go. The PR's own move is told
// beside astray.
func TestOffBase(t *testing.T) {
	r := newParentAndChild(t)
	r.git("update-ref", "refs/heads/agent/child", r.child)
	r.git("update-ref", "refs/remotes/origin/agent/grand", r.git("rev-parse", r.parent+"~1"))
	for _, c := range []struct {
		name                  string
		base, baseSHA, prBase string
		parent, grand         Status
		want                  offBase
	}{
		{"unstacked, on its base", "main", r.start, "main", Merged, Merged, offBase{}},
		{"unstacked, off its base", "main", r.parent, "main", Abandoned, PROpen, offBase{astray: true}},
		{"unstacked, off its base with its PR elsewhere", "main", r.parent, "agent/parent", Abandoned, PROpen, offBase{astray: true, retarget: "PR targets agent/parent, not main"}},
		{"on its parent", "agent/parent", r.parent, "agent/parent", PROpen, PROpen, offBase{}},
		{"moved off an abandoned parent onto that one's own", "agent/grand", r.parent, "agent/grand", Abandoned, PROpen, offBase{astray: true}},
		{"moved off a live parent onto that one's own, with its PR still there", "agent/grand", r.parent, "agent/parent", PROpen, PROpen, offBase{astray: true, retarget: "PR targets agent/parent, not agent/grand"}},
		{"on an abandoned parent", "agent/parent", r.parent, "agent/parent", Abandoned, PROpen, offBase{abandoned: "002-parent"}},
		{"on a parent that merged into an abandoned one", "agent/parent", r.parent, "agent/parent", Merged, Abandoned, offBase{abandoned: "001-grand"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			stackTask(t, dir, "001-grand", "status: "+string(c.grand), "base: main", "branch: agent/grand")
			stackTask(t, dir, "002-parent", "status: "+string(c.parent), "base: agent/grand", "branch: agent/parent")
			child := stackTask(t, dir, "003-child", "status: pr-open", "base: "+c.base, "branch: agent/child", "base_sha: "+c.baseSHA,
				"pr: https://github.com/o/r/pull/3", "pr_state: open", "pr_base: "+c.prBase)
			got, err := (&Crew{Home: dir}).offBase(&Project{Name: "p", Settings: Settings{"REPO": r.repo}}, child)
			if err != nil || got != c.want {
				t.Errorf("offBase = %+v, %v; want %+v", got, err, c.want)
			}
		})
	}
}

func TestFillInKeepsAKeyInsideAValue(t *testing.T) {
	got := fillIn("{{TASK}}: {{PLAN}}\n", map[string]string{"TASK": "001 {{PLAN}}", "PLAN": "try {{TASK}}"})
	if want := "001 {{PLAN}}: try {{TASK}}"; got != want {
		t.Errorf("fillIn = %q, want %q", got, want)
	}
}
