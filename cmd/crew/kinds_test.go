package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestTaskKind(t *testing.T) {
	for kind, want := range map[string]Kind{"": KindBuild, "build": KindBuild, "spike": KindSpike, "fix": KindFix, "refine": KindRefine, "drill": "drill"} {
		task := Task{docWith(t, "---\nkind: "+kind+"\n---\n## Log\n")}
		if got := task.Kind(); got != want {
			t.Errorf("kind %q: Kind() = %q, want %q", kind, got, want)
		}
		if _, err := task.rules(); (err == nil) != (kind != "drill") {
			t.Errorf("kind %q: rules() error = %v", kind, err)
		}
	}
	if got := kindNames(); got != "build, spike, fix or refine" {
		t.Errorf("kindNames() = %q", got)
	}
}

// A build's brief sets an objective, its gates and a size, and leaves the design
// to the worker. A spike's brief has a plan, what to try, but no size; it
// informs a draft, and ends done rather than with a PR for the user. A fix is a
// build that also names the merged task it fixes, or unknown, and the check that
// missed the defect. A refine is a build by another name.
func TestKindRules(t *testing.T) {
	build, _ := KindBuild.rules()
	spike, _ := KindSpike.rules()
	fix, _ := KindFix.rules()
	refine, _ := KindRefine.rules()
	if !slices.Contains(build.brief, "## Size") || !slices.Contains(build.design, "## Plan") || !slices.Contains(build.design, "## Structure") ||
		!build.pr || build.keys != nil || build.link != "" || build.handedOver != PROpen {
		t.Errorf("build's rules: %+v", build)
	}
	if !slices.Contains(spike.brief, "## Plan") || slices.Contains(spike.brief, "## Size") || spike.design != nil ||
		spike.pr || spike.keys != nil || spike.link != "informs" || spike.linkTo != Draft || spike.linkUnknown || spike.handedOver != Done {
		t.Errorf("spike's rules: %+v", spike)
	}
	if !slices.Equal(fix.brief, build.brief) || !slices.Equal(fix.design, build.design) || !fix.pr || !slices.Equal(fix.keys, []string{"fixes", "missed_by"}) ||
		fix.link != "fixes" || fix.linkTo != Merged || !fix.linkUnknown || fix.handedOver != PROpen {
		t.Errorf("fix's rules: %+v", fix)
	}
	if !slices.Equal(refine.brief, build.brief) || !slices.Equal(refine.design, build.design) || !refine.pr || refine.keys != nil || refine.link != "" || refine.handedOver != PROpen {
		t.Errorf("refine's rules: %+v", refine)
	}
}

// A brief that says how to meet its objective is refused, naming every section
// that says it; one whose design sections hold only comments, as older files
// do, isn't.
func TestDesignInBrief(t *testing.T) {
	notes := Task{docWith(t, "---\nid: 001-a\nkind: build\n---\n## Structure\n<!-- where the code lives -->\n\n## Plan\n\n## Size\nAbout 40 lines.\n")}
	if err := notes.DesignInBrief(); err != nil {
		t.Errorf("comments only: %v", err)
	}
	old := "---\nid: 001-a\nkind: %s\n---\n## Structure\nA cache package.\n\n## Plan\n1. Add it.\n\n## Constraints and conventions\nNo Redis.\n"
	err := Task{docWith(t, fmt.Sprintf(old, "refine"))}.DesignInBrief()
	if err == nil || !strings.Contains(err.Error(), "001-a's brief still says how to meet its objective, under Structure, Plan and Constraints and conventions") ||
		!strings.Contains(err.Error(), "then run crew ready 001-a") {
		t.Errorf("old-shape brief: %v", err)
	}
	if err := (Task{docWith(t, fmt.Sprintf(old, "spike"))}).DesignInBrief(); err != nil {
		t.Errorf("a spike's plan: %v", err)
	}
}

// The task template has every section any kind's brief needs. It has none that
// a kind must leave empty, except Plan, which a spike's brief needs.
func TestTemplateHasTheBriefSections(t *testing.T) {
	b, err := os.ReadFile("../../templates/task.md")
	if err != nil {
		t.Fatal(err)
	}
	headings := strings.Split(string(b), "\n")
	for _, r := range kinds {
		for _, h := range r.brief {
			if !slices.Contains(headings, h) {
				t.Errorf("%s's brief needs %s, which the template lacks", r.kind, h)
			}
		}
		for _, h := range r.design {
			if h != "## Plan" && slices.Contains(headings, h) { // a spike's brief needs a Plan
				t.Errorf("%s's brief leaves %s empty, yet the template has it", r.kind, h)
			}
		}
	}
}

// LEDGER.md lists exactly the checks a fix's missed_by can name, in order.
func TestMissedByMatchesLedgerDoc(t *testing.T) {
	b, err := os.ReadFile("../../LEDGER.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(b), "## Fixes\n")
	rest, _, _ = strings.Cut(rest, "\n## ")
	var documented []string
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z-]+)` \\|").FindAllStringSubmatch(rest, -1) {
		documented = append(documented, m[1])
	}
	if !slices.Equal(documented, missedBy) {
		t.Errorf("missed_by checks in LEDGER.md %q, in crew %q", documented, missedBy)
	}
}

// LEDGER.md lists exactly crew's kinds of task, in order.
func TestKindsMatchLedgerDoc(t *testing.T) {
	b, err := os.ReadFile("../../LEDGER.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(b), "## Kinds of task\n")
	rest, _, _ = strings.Cut(rest, "\n## ")
	var documented, known []string
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z]+)` \\|").FindAllStringSubmatch(rest, -1) {
		documented = append(documented, m[1])
	}
	for _, r := range kinds {
		known = append(known, string(r.kind))
	}
	if !slices.Equal(documented, known) {
		t.Errorf("kinds in LEDGER.md %q, in crew %q", documented, known)
	}
}
