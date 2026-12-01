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

// A subcommand named like a crew command takes only its own flags, not that
// command's: crew goal followup refuses crew followup's, and crew mcp sync
// crew sync's.
func TestFishCompletesASubcommandsFlagsNotTheCommandsOfTheSameName(t *testing.T) {
	for _, c := range []struct{ command, subcommand string }{{"crew followup", "crew goal followup"}, {"crew sync", "crew mcp sync"}} {
		if got := fishCompletes(t, c.command+" --"); len(got) == 0 {
			t.Errorf("%s offers no flags, so the check of %s shows nothing", c.command, c.subcommand)
		}
		if got := fishCompletes(t, c.subcommand+" --"); len(got) != 0 {
			t.Errorf("%s offers %q, flags it refuses", c.subcommand, got)
		}
	}
}

// fish offers the names of the files in fish/completions/crew/ as crew's
// commands, so every command a user types has its file there, named for it,
// and every file there names a command.
func TestEveryCommandHasItsFishCompletionsFile(t *testing.T) {
	files, err := filepath.Glob("../../fish/completions/crew/*.fish")
	if err != nil {
		t.Fatal(err)
	}
	completed := map[string]bool{}
	for _, f := range files {
		completed[strings.TrimSuffix(filepath.Base(f), ".fish")] = true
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
