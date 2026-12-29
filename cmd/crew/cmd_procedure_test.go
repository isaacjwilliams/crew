package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// procedureHome is a home with a procedure for the lead alone and a shared one.
func procedureHome(t *testing.T) *Crew {
	c := &Crew{Home: t.TempDir()}
	writeFile(t, c, "# Goals\n", "procedures/goals.md")
	writeFile(t, c, "# Splitting\n", "procedures/shared/splitting.md")
	return c
}

func TestProcedurePrintsEachOneNamedInTheirOrder(t *testing.T) {
	c := procedureHome(t)
	said := watchTerminal(t)
	err := cmdProcedure(c, []string{"splitting", "goals"})
	if out, want := said(), "# Splitting\n\n# Goals\n"; err != nil || out != want {
		t.Errorf("crew procedure splitting goals printed %q, %v; want %q", out, err, want)
	}
}

func TestProcedureRefusesANameItDoesntKnowAndPrintsNothing(t *testing.T) {
	c := procedureHome(t)
	said := watchTerminal(t)
	err := cmdProcedure(c, []string{"goals", "shared/splitting"})
	if out, want := said(), "no procedure is called 'shared/splitting': there's goals, splitting"; err == nil || err.Error() != want || out != "" {
		t.Errorf("crew procedure printed %q, %v; want only the error %q", out, err, want)
	}
}

// Claude Code cuts the output of a shell command short at 30,000 characters, so a
// row of names has to print less than that. A goal lead is only ever sent to the
// shared procedures: a change to another doesn't start it fresh (agentFiles).
func TestProfilesNameProceduresThatPrintWhole(t *testing.T) {
	const shellOutputCap = 30000
	home := &Crew{Home: "../.."}
	texts := map[string]string{}
	add := func(files []string) (names []string) {
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			texts[procedureName(f)] = string(b)
			names = append(names, procedureName(f))
		}
		return names
	}
	shared := add(home.sharedProcedures())
	all := append(add(home.leadProcedures()), shared...)

	// A row of a profile's table of procedures, "| `intake briefing` | When … |".
	row := regexp.MustCompile("(?m)^ *\\| `([a-z -]+)` \\|")
	for profile, uses := range map[string][]string{"lead": all, "goal-lead": shared} {
		b, err := os.ReadFile(filepath.Join("../../agents", profile+".md"))
		if err != nil {
			t.Fatal(err)
		}
		var named []string
		for _, m := range row.FindAllStringSubmatch(string(b), -1) {
			size := 0
			for _, name := range strings.Fields(m[1]) {
				named = append(named, name)
				size += utf8.RuneCountInString(texts[name]) + 1
			}
			if size >= shellOutputCap {
				t.Errorf("%s.md loads %s in one command, which prints %d characters; want under %d", profile, m[1], size, shellOutputCap)
			}
		}
		slices.Sort(named)
		slices.Sort(uses)
		if !slices.Equal(named, uses) {
			t.Errorf("%s.md's table names %v; want each of its procedures once, %v", profile, named, uses)
		}
	}
}
