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

// The task may have moved to another parent while GitHub was read. What the old
// parent's PR said isn't recorded on the new one.
func TestNoteBasesRecordsNothingOfAnotherTasksPR(t *testing.T) {
	f := newTestCrew(t, "git")
	parent := f.task(t, "status: pr-open", "pr: https://github.com/o/r/pull/99")
	reportTask(t, f.Crew, "p", "002-child", false, "project: p", "status: working", "base: "+testBranch, "branch: agent/child")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	child, err := f.resolveTask("002-child")
	if err != nil {
		t.Fatal(err)
	}
	read := gitHubPR{URL: testPR, State: "MERGED"}
	before := contents(t, parent.Doc)
	if err := f.noteBases(p, child, nil, &read); err != nil {
		t.Fatal(err)
	}
	if got := contents(t, parent.Doc); got != before || parent.Status() != PROpen {
		t.Errorf("the other parent is %s and its file\n%s\nwant pr-open, and\n%s", parent.Status(), got, before)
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

// recordPRBody records text as the body of the task's PR, as a worker wrote it.
func recordPRBody(t *testing.T, task Task, text string) {
	t.Helper()
	add(t, task, Record{Payload: &PRBody{Text: text}})
}

// recordAllEvidence records evidence on sha for each of evidenceCrew's three
// criteria: the third, a user check, as not run.
func recordAllEvidence(t *testing.T, task Task, sha, shows string) {
	t.Helper()
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 1, Commit: sha, Ran: true, Shows: shows}})
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 2, Commit: sha, Ran: true, Shows: shows}})
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 3, Commit: sha, Shows: "It needs a browser.\nTo try: open the list."}})
}

// checkEvidence decides from each criterion's newest evidence record, and from
// nothing typed under ## Evidence: an entry typed as not run refuses nothing
// when its criterion is recorded as ran.
func TestCheckEvidenceDecidesFromTheNewestRecord(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	gitRepo{t, f.worktree()}.git("push", "-q", "origin", "HEAD:"+testBranch)
	if err := task.AppendToSection(evidenceHeading, "### 1. It pages. (on "+sha[:7]+")\nNot done. To try: page through it.\n"); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 3; n++ {
		add(t, task, Record{Payload: &CriterionEvidence{Criterion: n, Commit: sha, Ran: true, Shows: "go test: ok"}})
	}
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 2, Commit: sha, Shows: "CI was down."}})
	if err := checkEvidence(task, f.repo); err == nil || !strings.Contains(err.Error(), "evidence for acceptance criteria 2 is recorded as not run") {
		t.Errorf("checkEvidence with criterion 2 recorded as ran, then as not run = %v; want it refused for 2", err)
	}
	add(t, task, Record{Payload: &CriterionEvidence{Criterion: 2, Commit: sha, Ran: true, Shows: "go test: ok"}})
	if err := checkEvidence(task, f.repo); err != nil {
		t.Errorf("checkEvidence with every criterion's newest record ran, and 1 typed as not run = %v; want it accepted", err)
	}
}

// recordOlderPRBody records text as the task's PR body as an older crew's command
// did: under its name, with crew's attribution line kept in the text.
func recordOlderPRBody(t *testing.T, task Task, text string) {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	old := newRecord("crew pr-body", records)
	old.Payload = &PRBody{Text: attributed(text)}
	if err := task.AddRecords(old); err != nil {
		t.Fatal(err)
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
	spike := Task{Doc{Path: r.path("projects", "p", "tasks", "002-try-cursor-paging.md")}}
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

// checkEvidence takes the evidence crew kept for the branch's work, and still refuses
// what it sent to run again.
func TestCheckEvidenceTakesOnlyTheOldEvidenceCrewKept(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	repo := gitRepo{t, f.worktree()}
	judged := &EvidenceJudged{Commit: repo.commit("more work", "b.go", "package a\n")}
	repo.git("push", "-q", "origin", "HEAD:"+testBranch)
	for n, r := range recordedEvidence(recordsAfter(t, task, 0)) {
		judged.Verdicts = append(judged.Verdicts, EvidenceVerdict{Criterion: n, Wording: "It works.", Evidence: r.ID, Kept: n != 1, Reason: "b.go isn't tested."})
	}
	add(t, task, Record{Payload: judged})

	err := checkEvidence(task, f.repo)
	if want := "acceptance criteria 1 (on " + sha[:12] + ") ran on other work than the branch has now"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("checkEvidence = %v, want criterion 1's evidence alone refused: %s", err, want)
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
