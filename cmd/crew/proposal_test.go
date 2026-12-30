package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// writeProposal writes the proposal id in dir with these front matter lines,
// and returns it.
func writeProposal(t *testing.T, dir, id string, fields ...string) Proposal {
	t.Helper()
	front := append([]string{"id: " + id, "title: \"" + id + "\"", "project: p"}, fields...)
	p := Proposal{Doc{Path: filepath.Join(dir, id+".md")}}
	if err := os.WriteFile(p.Path, []byte("---\n"+strings.Join(front, "\n")+"\n---\n# "+id+"\n\n## Why it matters\nIt reads better.\n\n## Log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A cleanup's nits are the proposals beside it that its nits line names, in
// its order; an ordinary proposal has none.
func TestProposalNits(t *testing.T) {
	dir := t.TempDir()
	writeProposal(t, dir, "2026-11-30-a")
	writeProposal(t, dir, "2026-11-30-b")
	cleanup := writeProposal(t, dir, "2026-12-01-cleanup", "nits: 2026-11-30-b 2026-11-30-a")
	nits, err := cleanup.Nits()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, nit := range nits {
		ids = append(ids, nit.ID())
	}
	if got := strings.Join(ids, " "); got != "2026-11-30-b 2026-11-30-a" {
		t.Errorf("the cleanup's nits are %q, want 2026-11-30-b 2026-11-30-a", got)
	}

	for _, line := range []string{"nits:", "title: no nits line"} {
		if nits, err := writeProposal(t, dir, "2026-12-01-ordinary", line).Nits(); len(nits) != 0 || err != nil {
			t.Errorf("with %q, Nits = %v, %v; want none", line, nits, err)
		}
	}
}

// A cleanup naming a nit with no proposal beside it, or one given by a path
// that leads elsewhere, is refused, saying which.
func TestProposalNitsRefusesOneThatIsntAProposalBesideIt(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "proposals")
	if err := os.MkdirAll(filepath.Join(root, "tasks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tasks", "009-other.md"), []byte("---\nstatus: draft\n---\n## Log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProposal(t, dir, "2026-11-30-a")
	for _, missing := range []string{"2026-11-30-gone", "../tasks/009-other"} {
		_, err := writeProposal(t, dir, "2026-12-01-cleanup", "nits: 2026-11-30-a "+missing).Nits()
		if want := "proposal 2026-12-01-cleanup names the nit " + missing + ", which isn't a proposal beside it: correct its nits line, then promote it again"; err == nil || err.Error() != want {
			t.Errorf("Nits = %v, want %q", err, want)
		}
	}
}

// A cleanup naming a nit twice is refused: promote would take it up, then
// find it settled and tell the task to leave its change out.
func TestProposalNitsRefusesOneNamedTwice(t *testing.T) {
	dir := t.TempDir()
	writeProposal(t, dir, "2026-11-30-a")
	writeProposal(t, dir, "2026-11-30-b")
	_, err := writeProposal(t, dir, "2026-12-01-cleanup", "nits: 2026-11-30-a 2026-11-30-b 2026-11-30-a").Nits()
	if want := "proposal 2026-12-01-cleanup names the nit 2026-11-30-a twice: correct its nits line, then promote it again"; err == nil || err.Error() != want {
		t.Errorf("Nits = %v, want %q", err, want)
	}
}

// A proposal's duplicate is the proposal beside it that its duplicate_of line
// names, there or not; one with an empty line, or none, has no duplicate.
func TestProposalDuplicateOf(t *testing.T) {
	dir := t.TempDir()
	repeat := writeProposal(t, dir, "2026-12-01-b", "duplicate_of: 2026-11-30-a")
	if dup, ok := repeat.DuplicateOf(); !ok || dup.Path != filepath.Join(dir, "2026-11-30-a.md") {
		t.Errorf("DuplicateOf = %q, %v; want 2026-11-30-a beside it", dup.Path, ok)
	}

	for _, line := range []string{"duplicate_of:", "title: no duplicate_of line"} {
		if dup, ok := writeProposal(t, dir, "2026-12-01-c", line).DuplicateOf(); ok {
			t.Errorf("with %q, DuplicateOf = %q; want none", line, dup.Path)
		}
	}
}

// The gardener closes a proposal and names a repeat with the lines its prompt
// shows, in proposals written from the template. Proposal reads the closed one
// as obsolete, the status the docs give it, and the repeat's duplicate as the
// proposal the line names: so the prompt, the template and crew agree.
func TestProposalReadsWhatTheGardenerWrites(t *testing.T) {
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
	dir := t.TempDir()
	// write writes proposal id from the template, with its line from changed
	// to to, as the gardener edits it.
	write := func(id, from, to string) Proposal {
		text := strings.NewReplacer("{{ID}}", id, "{{TITLE}}", id, "{{PROJECT}}", "p", "{{SOURCE}}", "user", "{{NOW}}", "2026-11-20T09:00:00-05:00").Replace(string(template))
		if !strings.Contains(text, "\n"+from+"\n") {
			t.Fatalf("templates/proposal.md has no line %q for the gardener to change", from)
		}
		p := Proposal{Doc{Path: filepath.Join(dir, id+".md")}}
		if err := os.WriteFile(p.Path, []byte(strings.Replace(text, "\n"+from+"\n", "\n"+to+"\n", 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// The repeat names a proposal as the prompt's Write step names one,
	// <YYYY-MM-DD>-<short-slug>.
	older := regexp.MustCompile(`[0-9]{4}-[0-9]{2}-[0-9]{2}-[a-z0-9-]*[a-z0-9]`).FindString(repeatLine)
	if older == "" {
		t.Fatalf("the prompt's line %q names no proposal", repeatLine)
	}

	if st := write("2026-11-20-done-already", "status: open", closeLine).Get("status"); st != "obsolete" {
		t.Errorf("the prompt's line %q closes a proposal as %q, want obsolete", closeLine, st)
	}
	if dup, ok := write("2026-12-01-the-same-again", "duplicate_of:", repeatLine).DuplicateOf(); !ok || dup.ID() != older {
		t.Errorf("the prompt's line %q names the duplicate %q, %v; want %s", repeatLine, dup.ID(), ok, older)
	}
}

// takeUp accepts each nit still open or deferred for the task, with a Log line
// naming the cleanup, and leaves an accepted or rejected one as it was.
func TestProposalTakeUpAcceptsTheNitsStillToDo(t *testing.T) {
	dir := t.TempDir()
	open := writeProposal(t, dir, "2026-11-30-a", "status: open")
	deferred := writeProposal(t, dir, "2026-11-30-b", "status: deferred")
	accepted := writeProposal(t, dir, "2026-11-30-c", "status: accepted", "task: 009-other")
	rejected := writeProposal(t, dir, "2026-11-30-d", "status: rejected")
	cleanup := writeProposal(t, dir, "2026-12-01-cleanup", "status: accepted", "task: 012-cleanup")
	settled := map[Proposal]string{accepted: contents(t, accepted.Doc), rejected: contents(t, rejected.Doc)}

	took, left, err := cleanup.takeUp([]Proposal{open, accepted, deferred, rejected}, "012-cleanup")

	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(took, ", "); got != "2026-11-30-a, 2026-11-30-b" {
		t.Errorf("took up %q, want 2026-11-30-a, 2026-11-30-b", got)
	}
	if got := strings.Join(left, ", "); got != "2026-11-30-c (accepted for 009-other), 2026-11-30-d (rejected)" {
		t.Errorf("left %q, want 2026-11-30-c (accepted for 009-other), 2026-11-30-d (rejected)", got)
	}
	for _, nit := range []Proposal{open, deferred} {
		if st, task := nit.Get("status"), nit.Get("task"); st != "accepted" || task != "012-cleanup" {
			t.Errorf("%s is %s for task %q, want accepted for 012-cleanup", nit.ID(), st, task)
		}
		log := nit.LogEntries()
		if want := "taken up in task 012-cleanup, with the cleanup 2026-12-01-cleanup"; len(log) == 0 || log[len(log)-1].msg != want {
			t.Errorf("%s's Log is %v, want it to end %q", nit.ID(), log, want)
		}
	}
	for nit, was := range settled {
		if now := contents(t, nit.Doc); now != was {
			t.Errorf("%s changed:\n%s\nwas:\n%s", nit.ID(), now, was)
		}
	}
}

// A nit takeUp can't write doesn't stop the others, and its error names it.
// The nit it couldn't write stays open: its status and task land together.
func TestProposalTakeUpWritesEveryNitItCan(t *testing.T) {
	t.Cleanup(func() { rename = os.Rename })
	dir := t.TempDir()
	a := writeProposal(t, dir, "2026-11-30-a", "status: open")
	b := writeProposal(t, dir, "2026-11-30-b", "status: open")
	c := writeProposal(t, dir, "2026-11-30-c", "status: open")
	cleanup := writeProposal(t, dir, "2026-12-01-cleanup", "status: accepted", "task: 012-cleanup")
	rename = func(old, new string) error {
		if new == b.Path {
			return errors.New("the write didn't land")
		}
		return os.Rename(old, new)
	}

	took, _, err := cleanup.takeUp([]Proposal{a, b, c}, "012-cleanup")
	rename = os.Rename

	if want := "2026-11-30-b: the write didn't land"; err == nil || err.Error() != want {
		t.Errorf("takeUp = %v, want %q", err, want)
	}
	if got := strings.Join(took, ", "); got != "2026-11-30-a, 2026-11-30-c" {
		t.Errorf("took up %q, want 2026-11-30-a, 2026-11-30-c", got)
	}
	if st, task := b.Get("status"), b.Get("task"); st != "open" || task != "" {
		t.Errorf("the nit it couldn't write is %s for task %q, want it open with no task", st, task)
	}
}

func TestProposalAuthor(t *testing.T) {
	for source, want := range map[string]string{
		"gardener": "the gardener", "misses": "the misses agent", "user": "the user", "lead": "a lead",
		"worker:007-saved-filters": "the worker on 007-saved-filters", "": "", "bob": "",
	} {
		pr := Proposal{docWith(t, "---\nsource: "+source+"\n---\n## Log\n")}
		if got := pr.Author(); got != want {
			t.Errorf("Author for source %q = %q, want %q", source, got, want)
		}
	}
}

func TestProposalTaskContext(t *testing.T) {
	short := Proposal{docWith(t, "---\nsource: user\nrevisit_when: a second rule varies by place\n---\n# T\n\n"+
		"## Evidence\n<!-- bullets -->\n\n## Why it matters\nRules vary by place.\n\n## Proposal\n<!-- target -->\n\n## First step\n\n## Log\n")}
	want := "From proposal `001-a.md` (" + short.Path + "), written by the user. Run normal intake: confirm the objective and its gates with the user.\n" +
		"\nRevisit when: a second rule varies by place\n" +
		"\nWhy it matters:\nRules vary by place.\n"
	if got := short.TaskContext(); got != want {
		t.Errorf("a short proposal's context:\n%s\nwant:\n%s", got, want)
	}

	full := Proposal{docWith(t, "---\nid: 1\n---\n# T\n\n## Why it matters\nw\n\n## Proposal\np\n\n## First step\nf\n\n## Log\n")}
	want = "From proposal `001-a.md` (" + full.Path + "). Run normal intake: confirm the objective and its gates with the user.\n" +
		"\nWhy it matters:\nw\n\nProposal:\np\n\nFirst step:\nf\n"
	if got := full.TaskContext(); got != want {
		t.Errorf("a proposal without a source:\n%s\nwant:\n%s", got, want)
	}
}

func TestProposalCheckSetKeepsAnAcceptedProposalOnItsTask(t *testing.T) {
	for _, c := range []struct {
		status, task, key, value string
		refused                  bool
	}{
		{"accepted", "047-a", "task", "048-b", true},
		{"accepted", "047-a", "task", "", true},
		{"accepted", "047-a", "status", "open", true},
		{"accepted", "047-a", "task", "047-a", false},
		{"accepted", "047-a", "status", "accepted", false},
		{"accepted", "047-a", "size", "S", false},
		{"accepted", "", "status", "open", false},
		{"open", "047-a", "task", "048-b", false},
		{"open", "", "status", "accepted", false},
		{"obsolete", "", "status", "open", false},
	} {
		pr := Proposal{docWith(t, "---\nstatus: "+c.status+"\ntask: "+c.task+"\n---\n## Log\n")}
		err := pr.CheckSet(c.key, c.value)
		if (err != nil) != c.refused {
			t.Errorf("CheckSet(%s, %q) on a proposal %s for task %q = %v, want refused %v", c.key, c.value, c.status, c.task, err, c.refused)
		}
		if err != nil && !strings.Contains(err.Error(), "accepted for task 047-a,") {
			t.Errorf("the refusal doesn't name the task: %v", err)
		}
	}
}
