package main

import "testing"

// doctor refuses what it doesn't know before it checks anything, so a
// mistyped --with-agents never ends in "Required checks passed.".
func TestDoctorRefusesAnOptionItDoesntKnow(t *testing.T) {
	f := newTestCrew(t, "git")
	for arg, want := range map[string]string{
		"--with-agent": "'--with-agent' isn't an option here; usage: crew doctor [--with-agents]",
		"agents":       "usage: crew doctor [--with-agents]",
	} {
		printed := watchTerminal(t)
		err := cmdDoctor(f.Crew, []string{arg})
		if out := printed(); out != "" {
			t.Errorf("crew doctor %s printed %q, want nothing", arg, out)
		}
		if err == nil || err.Error() != want {
			t.Errorf("crew doctor %s returned %v, want %q", arg, err, want)
		}
	}
}
