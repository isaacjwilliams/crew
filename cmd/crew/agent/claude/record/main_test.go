package main

import (
	"os/exec"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

func TestRunRefusesAModelOtherThanHaikuBeforeStartingAnything(t *testing.T) {
	t.Chdir("../../../../..") // the repo's root, whose agents/ the check reads
	for _, tc := range []struct {
		name string
		rc   recordedCase
		want string
	}{
		{"the case's own", recordedCase{name: "c", role: agent.Implementer, model: "sonnet", calls: []callCase{{}}},
			`c runs on "sonnet": recordings run on Haiku only`},
		{"its role's", recordedCase{name: "c", role: agent.Observer, model: "haiku", calls: []callCase{{}}},
			`c's role casual-observer runs on "sonnet", as agents/casual-observer.md pins it: recordings run on Haiku only`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A case that would run first, to show nothing starts before every case is checked.
			todo := []recordedCase{caseNamed(t, "new-session"), tc.rc}
			err := run(todo, func(*exec.Cmd) error {
				t.Fatal("started claude")
				return nil
			})
			if err == nil || err.Error() != tc.want {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}
