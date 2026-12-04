package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// promoteCrew is a crew whose project p can take new tasks from crew promote.
func promoteCrew(t *testing.T) testCrew {
	t.Helper()
	f := newTestCrew(t, "git")
	template, err := os.ReadFile("../../templates/task.md")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.Crew, string(template), "templates", "task.md")
	return f
}

// proposal writes project p's proposal id with these front matter lines, and
// returns it.
func proposal(t *testing.T, f testCrew, id string, fields ...string) Proposal {
	t.Helper()
	front := append([]string{"id: " + id, "title: \"" + id + "\"", "project: p"}, fields...)
	writeFile(t, f.Crew, "---\n"+strings.Join(front, "\n")+"\n---\n# "+id+"\n\n## Why it matters\nIt reads better.\n\n## Log\n", "projects", "p", "proposals", id+".md")
	return Proposal{Doc{f.path("projects", "p", "proposals", id+".md")}}
}

// snapshot is what each proposal's file holds now.
func snapshot(t *testing.T, proposals ...Proposal) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, p := range proposals {
		files[p.Path] = contents(t, p.Doc)
	}
	return files
}

// unchanged fails the test if any file in the snapshot holds something else now.
func unchanged(t *testing.T, before map[string]string) {
	t.Helper()
	for path, was := range before {
		if now := contents(t, Doc{path}); now != was {
			t.Errorf("%s changed:\n%s\nwas:\n%s", filepath.Base(path), now, was)
		}
	}
}

// Promoting a cleanup proposal accepts each of its nits still open or deferred
// for the same task, and leaves those already settled as they were.
func TestPromoteTakesUpACleanupsOpenAndDeferredNits(t *testing.T) {
	f := promoteCrew(t)
	open := proposal(t, f, "2026-11-30-a", "status: open")
	deferred := proposal(t, f, "2026-11-30-b", "status: deferred")
	accepted := proposal(t, f, "2026-11-30-c", "status: accepted", "task: 009-other")
	rejected := proposal(t, f, "2026-11-30-d", "status: rejected")
	sibling := proposal(t, f, "2026-11-30-e", "status: open")
	cleanup := proposal(t, f, "2026-12-01-cleanup", "status: open", "source: gardener",
		"nits: 2026-11-30-a 2026-11-30-b 2026-11-30-c 2026-11-30-d")
	settled := snapshot(t, accepted, rejected, sibling)

	out := crewPrints(t, f.Crew, "promote", cleanup.ID())

	task := "001-2026-12-01-cleanup"
	if want := "Took up its nits: 2026-11-30-a, 2026-11-30-b.\n" +
		"Left its nits already accepted or rejected as they were: 2026-11-30-c (accepted), 2026-11-30-d (rejected).\n" +
		f.path("projects", "p", "tasks", task+".md"); out != want {
		t.Errorf("crew promote printed:\n%s\nwant:\n%s", out, want)
	}
	for _, nit := range []Proposal{open, deferred} {
		if st, tk := nit.Get("status"), nit.Get("task"); st != "accepted" || tk != task {
			t.Errorf("%s is %s for task %q, want accepted for %s", nit.ID(), st, tk, task)
		}
		log := nit.LogEntries()
		if want := "taken up in task " + task + ", with the cleanup 2026-12-01-cleanup"; len(log) == 0 || log[len(log)-1].msg != want {
			t.Errorf("%s's Log is %v, want it to end %q", nit.ID(), log, want)
		}
	}
	if st, tk := cleanup.Get("status"), cleanup.Get("task"); st != "accepted" || tk != task {
		t.Errorf("the cleanup is %s for task %q, want accepted for %s", st, tk, task)
	}
	unchanged(t, settled)
}

// An ordinary proposal names no nits, so promoting it changes no other proposal.
func TestPromoteOfAnOrdinaryProposalLeavesTheOthersAlone(t *testing.T) {
	f := promoteCrew(t)
	others := snapshot(t, proposal(t, f, "2026-11-30-a", "status: open"), proposal(t, f, "2026-11-30-b", "status: deferred"))
	ordinary := proposal(t, f, "2026-12-01-retry", "status: open", "nits:")

	out := crewPrints(t, f.Crew, "promote", ordinary.ID())

	if want := f.path("projects", "p", "tasks", "001-2026-12-01-retry.md"); out != want {
		t.Errorf("crew promote printed %q, want only the task's path %q", out, want)
	}
	unchanged(t, others)
}

// A cleanup that names a nit with no proposal is refused before anything
// changes, so no nit is taken up without it.
func TestPromoteRefusesACleanupNamingAMissingNit(t *testing.T) {
	f := promoteCrew(t)
	nit := proposal(t, f, "2026-11-30-a", "status: open")
	cleanup := proposal(t, f, "2026-12-01-cleanup", "status: open", "nits: 2026-11-30-a 2026-11-30-gone")
	before := snapshot(t, nit, cleanup)

	_, err := runCrew(t, f.Crew, "promote", cleanup.ID())

	if want := "proposal 2026-12-01-cleanup names the nit 2026-11-30-gone, which isn't a proposal beside it: correct its nits line, then promote it again"; err == nil || err.Error() != want {
		t.Errorf("crew promote = %v, want %q", err, want)
	}
	if tasks, _ := filepath.Glob(f.path("projects", "p", "tasks", "*.md")); len(tasks) != 0 {
		t.Errorf("crew promote wrote %v, want no task", tasks)
	}
	unchanged(t, before)
}
