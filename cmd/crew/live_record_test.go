package main

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// installed makes the versions installed those given.
func (f testCrew) installed(t *testing.T, claude, crew string) {
	t.Helper()
	f.fakes.claude.Version = claude
	writeFile(t, f.Crew, crew+"\n", "VERSION")
}

func namesOf(checks []liveCheck) []string {
	var names []string
	for _, c := range checks {
		names = append(names, c.name)
	}
	return names
}

// status shows a check that failed first, in its text and in the live view, with
// why and how to run the checks again. A new version doesn't take it away, nor does
// a run that can't judge it: a run in which it passes does.
func TestStatusShowsACheckThatFailedFirstUntilItPasses(t *testing.T) {
	f := newTestCrew(t, "git")
	f.installed(t, "2.1.333", "0.41.0")
	const head = "1 of Claude Code's checks failed: crew doctor --with-agents runs them all again"
	// shows is what each status, opened anew, has on its first lines.
	shows := func() (text, live []string) {
		report := readReport(f.another(), "p")
		m := liveOn(report)
		m.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
		for _, l := range body(m)[:3] {
			live = append(live, words(unmarked(l)))
		}
		return strings.Split(plainText(report), "\n")[:3], live
	}
	quietText, quietLive := shows()

	checks := []liveCheck{passingCheck, failingCheck}
	for _, after := range []struct {
		what string
		run  func()
	}{
		{"it failed", func() { f.checkAgents(t.Context(), checks) }},
		{"a new version", func() {
			f.installed(t, "2.1.334", "0.41.0")
			f.changeLiveRecord(func(r *liveRecord) { r.reconcile(namesOf(checks), f.installedVersions()) })
		}},
		{"a run that couldn't judge it", func() { f.checkAgents(t.Context(), []liveCheck{passingCheck, {failingCheck.name, outageCheck.run}}) }},
	} {
		after.run()
		text, live := shows()
		if want := []string{head, "  fails", "    it broke"}; !slices.Equal(text, want) {
			t.Errorf("after %s, the text starts %q, want %q", after.what, text, want)
		}
		if want := []string{head, "fails", "it broke"}; !slices.Equal(live, want) {
			t.Errorf("after %s, the live view starts %q, want %q", after.what, live, want)
		}
	}

	f.checkAgents(t.Context(), []liveCheck{passingCheck, {failingCheck.name, passingCheck.run}})
	if text, live := shows(); !slices.Equal(text, quietText) || !slices.Equal(live, quietLive) {
		t.Errorf("after it passed, status starts %q and %q, want %q and %q", text, live, quietText, quietLive)
	}
}

// Only the machine that runs the crew shows what its checks found.
func TestStatusShowsNoLiveChecksWhereAnotherMachineRunsTheCrew(t *testing.T) {
	f := newTestCrew(t, "git")
	f.checkAgents(t.Context(), []liveCheck{failingCheck})
	writeFile(t, f.Crew, "there\n", "host")
	if text := plainText(readReport(f.Crew, "p")); strings.Contains(text, "Claude Code's checks") {
		t.Errorf("status shows:\n%s", text)
	}
}
