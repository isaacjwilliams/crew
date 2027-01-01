package main

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fishCompletes returns the words fish offers for the command line typed so far,
// with crew's completions loaded and crew itself a function that prints nothing,
// so no ID comes from a real ledger. It skips the test where fish isn't installed.
func fishCompletes(t *testing.T, line string) []string {
	t.Helper()
	allOnPath(t)
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish isn't installed")
	}
	out, err := exec.Command(fish, "--no-config", "-c", "function crew; end; source ../../fish/completions/crew.fish; complete -C $argv[1]", line).Output()
	if err != nil {
		t.Fatalf("fish completing %q: %v", line, err)
	}
	var words []string
	for l := range strings.Lines(string(out)) {
		word, _, _ := strings.Cut(strings.TrimSuffix(l, "\n"), "\t")
		words = append(words, word)
	}
	slices.Sort(words)
	return words
}

// A subcommand named like a crew command offers only its own flags, never that
// command's: crew goal new refuses crew new's --branch, crew goal followup takes
// none of crew followup's, and crew mcp sync none of crew sync's.
func TestFishCompletesASubcommandsFlagsNotTheCommandsOfTheSameName(t *testing.T) {
	for _, c := range []struct {
		command, subcommand string
		flags               []string
	}{
		{"crew new", "crew goal new", []string{"--max-in-flight", "--project"}},
		{"crew followup", "crew goal followup", nil},
		{"crew sync", "crew mcp sync", nil},
	} {
		refused := func(flag string) bool { return !slices.Contains(c.flags, flag) }
		if got := fishCompletes(t, c.command+" --"); !slices.ContainsFunc(got, refused) {
			t.Errorf("%s offers no flag %s refuses, so the check of it shows nothing", c.command, c.subcommand)
		}
		if got := fishCompletes(t, c.subcommand+" --"); !slices.Equal(got, c.flags) {
			t.Errorf("%s offers %q, want %q", c.subcommand, got, c.flags)
		}
	}
}

// fishCompletionsFileNames returns the names of the files in
// fish/completions/crew/, without .fish, sorted.
func fishCompletionsFileNames(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../../fish/completions/crew/*.fish")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, strings.TrimSuffix(filepath.Base(f), ".fish"))
	}
	slices.Sort(names)
	return names
}

// crew TAB offers the name of each file in fish/completions/crew/ as a command.
func TestFishOffersEachCompletionsFileNameAsACommand(t *testing.T) {
	if got, want := fishCompletes(t, "crew "), fishCompletionsFileNames(t); !slices.Equal(got, want) {
		t.Errorf("crew TAB offers %q, want %q", got, want)
	}
}

// fish offers the names of the files in fish/completions/crew/ as crew's
// commands, so every command a user types has its file there, named for it,
// and every file there names a command.
func TestEveryCommandHasItsFishCompletionsFile(t *testing.T) {
	completed := map[string]bool{}
	for _, name := range fishCompletionsFileNames(t) {
		completed[name] = true
	}
	// run, in main.go, handles version, guard and contract before it looks in
	// commands. Fish leaves out guard, which only hooks run, and the aliases of
	// help and list.
	typed := map[string]bool{"version": true, "contract": true}
	for name := range commands {
		typed[name] = true
	}
	delete(typed, "-h")
	delete(typed, "--help")
	delete(typed, "ls")
	for name := range typed {
		if !completed[name] {
			t.Errorf("crew %s has no fish/completions/crew/%s.fish", name, name)
		}
	}
	for name := range completed {
		if !typed[name] {
			t.Errorf("fish/completions/crew/%s.fish names no crew command", name)
		}
	}
}

// crew costs offers --project, like crew stats.
func TestFishCompletesCostsProject(t *testing.T) {
	if got := fishCompletes(t, "crew costs --"); !slices.Contains(got, "--project") {
		t.Errorf("crew costs -- offers %q, want it to offer --project", got)
	}
}
