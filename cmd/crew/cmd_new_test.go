package main

import (
	"os"
	"strings"
	"testing"
)

// crew check-base notes the merge of a first run's parent that crew sync hasn't
// seen yet, recording the change of status as its own. Before crew migrate it
// can't record it, so it refuses and leaves the parent as it was.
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
	if _, err := checkBase(); err == nil || !strings.Contains(err.Error(), "001-task merged, but crew can't record it: ") || !strings.Contains(err.Error(), "run crew migrate") {
		t.Errorf("check-base before crew migrate = %v; want it to refuse, naming crew migrate", err)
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
	if err != nil || len(history) != 1 || history[0].Status.To != Merged || history[0].By != "crew check-base" {
		t.Errorf("the parent's status history %+v, %v; want merged by crew check-base, once", history, err)
	}
}
