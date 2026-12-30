package main

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

func TestSuggestedEntry(t *testing.T) {
	day := time.Date(2026, 11, 9, 12, 0, 0, 0, time.Local)
	for _, why := range []string{"The user decided in 042", "The user decided in 042."} {
		s := Suggested{Fact: "Columns are unlimited", Why: why, Source: "worker:042-columns"}
		if got, want := s.entry(day), "**Columns are unlimited** The user decided in 042. (worker:042-columns, 2026-11-09)"; got != want {
			t.Errorf("entry with why %q:\n%s\nwant:\n%s", why, got, want)
		}
	}
}

func TestMemorySuggestionsComeFromRecordsAlone(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	writeFile(t, c, "# Memory suggestions: p\n\n- [ ] **Typed** by hand. (lead, 2026-11-09)\n- [x] **Ticked** by hand. (lead, 2026-11-09) → kept\n", "projects", "p", suggestionsFile)
	if _, err := c.memorySuggestions("p"); !errors.Is(err, errNotMigrated) {
		t.Errorf("before the migration: %v, want %v", err, errNotMigrated)
	}
	kept := suggestFact(t, c, "p", "Kept")
	suggestFact(t, c, "p", "Open")
	suggestFact(t, c, "p", "Declined")
	addSuggestionRecord(t, c, "p", Record{Payload: &Kept{Suggestion: kept}})
	all, err := c.memorySuggestions("p")
	if err != nil {
		t.Fatal(err)
	}
	var open []string
	for _, s := range all {
		if s.Open() {
			open = append(open, s.Suggested().Fact)
		}
	}
	if len(all) != 3 || !slices.Equal(open, []string{"Open", "Declined"}) {
		t.Errorf("suggestions = %+v; want three, Open and Declined open", all)
	}
	addSuggestionRecord(t, c, "p", Record{Payload: &Declined{Suggestion: all[2].ID, Reason: "Not true."}})
	if all, _ := c.memorySuggestions("p"); openItems(all) != 1 {
		t.Errorf("after a decline, %d open; want 1", openItems(all))
	}
}

func TestSessionMemoryIsSilentWithoutOneProjectsMemory(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	os.MkdirAll(c.path("projects", "p"), 0o755)
	os.MkdirAll(c.path("projects", "q"), 0o755)
	os.MkdirAll(c.path("projects", "all"), 0o755)
	for _, p := range []string{"p", "all"} {
		os.WriteFile(c.path("projects", p, "memory.md"), []byte("# Project memory: "+p+"\n\n- **Fact** why. (lead, 2026-11-09)\n"), 0o644)
	}
	for _, crewProject := range []string{"", "all", "q", "nope"} {
		if got := c.sessionMemory(crewProject); got != "" {
			t.Errorf("CREW_PROJECT=%q printed:\n%s", crewProject, got)
		}
	}
	got := c.sessionMemory("p")
	want := "Project memory for p (" + c.path("projects", "p", "memory.md") + "): facts the user approved.\n" + memoryRule +
		"\n\n# Project memory: p\n\n- **Fact** why. (lead, 2026-11-09)\n"
	if got != want {
		t.Errorf("CREW_PROJECT=p printed:\n%s\nwant:\n%s", got, want)
	}
}

// Claude Code passes on at most HookOutputCap characters of a hook's output, so
// a longer memory is replaced by an instruction to read it. Characters, not
// bytes: é is two bytes.
func TestSessionMemoryTooLongToLoad(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	os.MkdirAll(c.path("projects", "p"), 0o755)
	f := c.path("projects", "p", "memory.md")
	room := claudecode.HookOutputCap - utf8.RuneCountInString(memoryHeader("p", f))

	atCap := strings.Repeat("é", room-1) + "\n"
	os.WriteFile(f, []byte(atCap), 0o644)
	if got := c.sessionMemory("p"); got != memoryHeader("p", f)+atCap {
		t.Errorf("a memory of exactly %d characters, header included, wasn't printed whole", claudecode.HookOutputCap)
	}

	os.WriteFile(f, []byte("é"+atCap), 0o644)
	got := c.sessionMemory("p")
	if want := memoryHeader("p", f) + "This memory is too long to load at session start. Read " + f + " in full now, before anything else.\n"; got != want {
		t.Errorf("a memory one character over the cap printed:\n%.300s\nwant:\n%s", got, want)
	}
}
