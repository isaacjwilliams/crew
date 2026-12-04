package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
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
	dir := f.path("projects", "p", "proposals")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return writeProposal(t, dir, id, fields...)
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

// Promoting a cleanup takes up its nits for the new task, says which it took
// up and which it left, and tells the task to leave out the ones it left.
func TestPromoteTakesUpACleanupsNits(t *testing.T) {
	f := promoteCrew(t)
	open := proposal(t, f, "2026-11-30-a", "status: open")
	proposal(t, f, "2026-11-30-d", "status: rejected")
	cleanup := proposal(t, f, "2026-12-01-cleanup", "status: open", "nits: 2026-11-30-a 2026-11-30-d")

	out := crewPrints(t, f.Crew, "promote", cleanup.ID())

	task := Task{Doc{f.path("projects", "p", "tasks", "001-2026-12-01-cleanup.md")}}
	if want := "Took up its nits: 2026-11-30-a.\n" +
		"Left as they were: 2026-11-30-d (rejected).\n" + task.Path; out != want {
		t.Errorf("crew promote printed:\n%s\nwant:\n%s", out, want)
	}
	for _, p := range []Proposal{cleanup, open} {
		if st, tk := p.Get("status"), p.Get("task"); st != "accepted" || tk != task.ID() {
			t.Errorf("%s is %s for task %q, want accepted for %s", p.ID(), st, tk, task.ID())
		}
	}
	if want := "\nNot taken up, as they were settled already: 2026-11-30-d (rejected). Leave their changes out."; !strings.HasSuffix(task.Section("## Context"), want) {
		t.Errorf("the task's Context is:\n%s\nwant it to end %q", task.Section("## Context"), want)
	}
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

// A cleanup naming a nit that isn't there is refused before anything is
// written, so no nit is taken up without it.
func TestPromoteRefusesACleanupNamingAMissingNit(t *testing.T) {
	f := promoteCrew(t)
	nit := proposal(t, f, "2026-11-30-a", "status: open")
	cleanup := proposal(t, f, "2026-12-01-cleanup", "status: open", "nits: 2026-11-30-a 2026-11-30-gone")
	before := snapshot(t, nit, cleanup)

	if _, err := runCrew(t, f.Crew, "promote", cleanup.ID()); err == nil {
		t.Error("crew promote took up a cleanup naming a missing nit, want it refused")
	}
	if tasks, _ := filepath.Glob(f.path("projects", "p", "tasks", "*.md")); len(tasks) != 0 {
		t.Errorf("crew promote wrote %v, want no task", tasks)
	}
	unchanged(t, before)
}

// When a write fails partway, crew promote says which, rather than reporting
// the cleanup's nits taken up.
func TestPromoteSaysWhichWritesFailed(t *testing.T) {
	t.Cleanup(func() { rename = os.Rename })
	f := promoteCrew(t)
	proposal(t, f, "2026-11-30-a", "status: open")
	b := proposal(t, f, "2026-11-30-b", "status: open")
	cleanup := proposal(t, f, "2026-12-01-cleanup", "status: open", "nits: 2026-11-30-a 2026-11-30-b")
	rename = func(old, new string) error {
		if new == b.Path {
			return errors.New("the write didn't land")
		}
		return os.Rename(old, new)
	}

	_, err := runCrew(t, f.Crew, "promote", cleanup.ID())

	if want := "promoted 2026-12-01-cleanup to task 001-2026-12-01-cleanup, but these writes failed (the rest are committed):\n2026-11-30-b: the write didn't land"; err == nil || err.Error() != want {
		t.Errorf("crew promote = %v, want %q", err, want)
	}
}

// A cleanup the gardener writes, from the proposal template with the nits line
// its prompt shows, is one whose nits crew promote takes up: so the prompt, the
// template and Proposal.Nits agree on the key and how it lists the nits.
func TestPromoteTakesUpTheNitsOfACleanupTheGardenerWrites(t *testing.T) {
	prompt, err := os.ReadFile("../../agents/gardener.md")
	if err != nil {
		t.Fatal(err)
	}
	shown := regexp.MustCompile(`(?m)^ *(nits: .+)$`).FindSubmatch(prompt)
	if shown == nil {
		t.Fatal("agents/gardener.md shows no nits line for a cleanup")
	}
	nitsLine := string(shown[1])

	// The nits are proposals named as the prompt's step 5 names a proposal,
	// <YYYY-MM-DD>-<short-slug>, found in the line by that shape alone: so a
	// line that lists them another way, say with commas, names files promote
	// can't find.
	f := promoteCrew(t)
	var nits []Proposal
	for _, id := range regexp.MustCompile(`[0-9]{4}-[0-9]{2}-[0-9]{2}-[a-z0-9-]*[a-z0-9]`).FindAllString(nitsLine, -1) {
		nits = append(nits, proposal(t, f, id, "status: open"))
	}
	template, err := os.ReadFile("../../templates/proposal.md")
	if err != nil {
		t.Fatal(err)
	}
	cleanup := strings.NewReplacer("{{ID}}", "2026-12-07-clean-up", "{{TITLE}}", "Clean up names in sync", "{{PROJECT}}", "p",
		"{{SOURCE}}", "gardener", "{{NOW}}", "2026-12-07T06:00:00-05:00", "\nnits:\n", "\n"+nitsLine+"\n").Replace(string(template))
	if !strings.Contains(cleanup, "\n"+nitsLine+"\n") {
		t.Fatalf("templates/proposal.md has no empty nits line for the gardener to fill in:\n%s", template)
	}
	writeFile(t, f.Crew, cleanup, "projects", "p", "proposals", "2026-12-07-clean-up.md")

	crewPrints(t, f.Crew, "promote", "2026-12-07-clean-up")

	if len(nits) < 2 {
		t.Errorf("the prompt's nits line %q names %d nits, want a group of two or more", nitsLine, len(nits))
	}
	for _, nit := range nits {
		if st, task := nit.Get("status"), nit.Get("task"); st != "accepted" || task != "001-clean-up-names-in-sync" {
			t.Errorf("%s is %s for task %q, want it taken up with the cleanup", nit.ID(), st, task)
		}
	}
}

// crew proposals shows a proposal's duplicate under it, with how the
// duplicate stands, so a lead sees the pair to settle, or that the other half
// was settled already.
func TestProposalsShowsTheProposalEachRepeats(t *testing.T) {
	f := promoteCrew(t)
	proposal(t, f, "2026-11-25-count-busy", "status: open")
	proposal(t, f, "2026-11-26-busy-sessions", "status: open", "duplicate_of: 2026-11-25-count-busy")
	proposal(t, f, "2026-11-27-retry", "status: open", "duplicate_of: 2026-11-20-retry-twice")
	proposal(t, f, "2026-11-28-names", "status: open", "duplicate_of: 2026-11-29-tidy-names")
	proposal(t, f, "2026-11-29-tidy-names", "status: rejected")

	out := crewPrints(t, f.Crew, "proposals", "--project", "p")

	if got, want := notesUnder(out, "duplicate of: "), map[string]string{
		"2026-11-26-busy-sessions": "2026-11-25-count-busy (open)",
		"2026-11-27-retry":         "2026-11-20-retry-twice (no such proposal)",
		"2026-11-28-names":         "2026-11-29-tidy-names (rejected)",
	}; !maps.Equal(got, want) {
		t.Errorf("crew proposals printed:\n%s\nwant these duplicates under each proposal: %v", out, want)
	}
}

// notesUnder reads crew proposals' output: for each proposal with a note line
// starting prefix under it, the rest of that line.
func notesUnder(out, prefix string) map[string]string {
	notes := map[string]string{}
	var id string
	for _, l := range strings.Split(out, "\n") {
		if note, ok := strings.CutPrefix(strings.TrimSpace(l), prefix); ok {
			notes[id] = note
		} else if fields := strings.Fields(l); len(fields) > 0 {
			id = fields[0]
		}
	}
	return notes
}

// The gardener closes a proposal and names a repeat with the lines its prompt
// shows, in proposals written from the template. crew proposals and crew status
// read the closed one as obsolete and the repeat as a pair for the lead, and
// crew set reopens the closed one: so the prompt, the template and crew's
// readers agree.
func TestProposalsReadWhatTheGardenerWrites(t *testing.T) {
	prompt, err := os.ReadFile("../../agents/gardener.md")
	if err != nil {
		t.Fatal(err)
	}
	shown := func(key string) string {
		m := regexp.MustCompile(`(?m)^ *(` + key + `: .+)$`).FindSubmatch(prompt)
		if m == nil {
			t.Fatalf("agents/gardener.md shows no %s line", key)
		}
		return string(m[1])
	}
	closeLine, repeatLine := shown("status"), shown("duplicate_of")
	template, err := os.ReadFile("../../templates/proposal.md")
	if err != nil {
		t.Fatal(err)
	}
	f := promoteCrew(t)
	// write writes proposal id from the template, with its line from changed
	// to to, as the gardener edits it.
	write := func(id, from, to string) Proposal {
		text := strings.NewReplacer("{{ID}}", id, "{{TITLE}}", id, "{{PROJECT}}", "p", "{{SOURCE}}", "user", "{{NOW}}", "2026-11-20T09:00:00-05:00").Replace(string(template))
		if !strings.Contains(text, "\n"+from+"\n") {
			t.Fatalf("templates/proposal.md has no line %q for the gardener to change", from)
		}
		writeFile(t, f.Crew, strings.Replace(text, "\n"+from+"\n", "\n"+to+"\n", 1), "projects", "p", "proposals", id+".md")
		return Proposal{Doc{f.path("projects", "p", "proposals", id+".md")}}
	}
	// The repeat names a proposal as step 6 of the prompt names one,
	// <YYYY-MM-DD>-<short-slug>.
	older := regexp.MustCompile(`[0-9]{4}-[0-9]{2}-[0-9]{2}-[a-z0-9-]*[a-z0-9]`).FindString(repeatLine)
	if older == "" {
		t.Fatalf("the prompt's line %q names no proposal", repeatLine)
	}
	write(older, "status: open", "status: open")
	repeat := write("2026-12-01-the-same-again", "duplicate_of:", repeatLine)
	closed := write("2026-11-20-done-already", "status: open", closeLine)
	listed := func(args ...string) map[string]string {
		out := crewPrints(t, f.Crew, append([]string{"proposals", "--project", "p"}, args...)...)
		t.Logf("crew proposals %s:\n%s", strings.Join(args, " "), out)
		statuses := map[string]string{}
		for _, l := range strings.Split(out, "\n") {
			if fields := strings.Fields(l); len(fields) > 1 && !strings.HasPrefix(l, " ") {
				statuses[fields[0]] = fields[1]
			}
		}
		if dup := notesUnder(out, "duplicate of: ")[repeat.ID()]; dup != older+" (open)" {
			t.Errorf("crew proposals %s shows %s as a duplicate of %q, want %q", strings.Join(args, " "), repeat.ID(), dup, older+" (open)")
		}
		return statuses
	}
	counted := func() int {
		return buildReport(f.Crew, []string{"p"}, othersWaiting, false, statusReads{}).Projects[0].OpenProposals
	}

	if st, ok := listed()[closed.ID()]; ok {
		t.Errorf("crew proposals lists %s, closed by the gardener, as %s; want it left out", closed.ID(), st)
	}
	if st := listed("--any-status")[closed.ID()]; st != "obsolete" {
		t.Errorf("crew proposals --any-status lists %s as %q, want obsolete", closed.ID(), st)
	}
	if n := counted(); n != 2 {
		t.Errorf("crew status counts %d open proposals, want the pair's 2 and not the closed one", n)
	}

	crewPrints(t, f.Crew, "set", closed.Path, "status", "open")

	if st := listed()[closed.ID()]; st != "open" {
		t.Errorf("crew proposals lists %s, reopened, as %q, want open", closed.ID(), st)
	}
	if n := counted(); n != 3 {
		t.Errorf("crew status counts %d open proposals, want 3 with the reopened one", n)
	}
}
