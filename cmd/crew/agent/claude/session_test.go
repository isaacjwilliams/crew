package claude

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// A session idle past an hour, with a context of 100k tokens or more, costs
// more to resume than to start fresh. Below either threshold it resumes.
func TestColdTakesASessionIdlePastAnHourWithABigContext(t *testing.T) {
	for _, c := range []struct {
		name   string
		idle   time.Duration
		tokens int
		want   bool
	}{
		{"idle for hours, with a big context", 9 * time.Hour, 143_201, true},
		{"just past the hour, at 100k", cacheLife + time.Second, coldContext, true},
		{"idle for hours, just under 100k", 9 * time.Hour, coldContext - 1, false},
		{"an hour to the second, with a big context", cacheLife, 143_201, false},
		{"recent, with a big context", 5 * time.Minute, 143_201, false},
	} {
		if got := new(Agent).Cold(c.idle, c.tokens); got != c.want {
			t.Errorf("%s: Cold = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestFingerprintCountsAMissingFileAsMissing(t *testing.T) {
	f := filepath.Join(t.TempDir(), "x.md")
	missing := Fingerprint([]string{"--agent", "x"}, f)
	os.WriteFile(f, nil, 0o644)
	empty := Fingerprint([]string{"--agent", "x"}, f)
	if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(missing) || missing == empty {
		t.Errorf("fingerprint with the file missing = %q, empty = %q", missing, empty)
	}
}

// Task and goal files record fingerprints, so the same flags and files hash as
// they always have: otherwise every worker and goal lead would start fresh
// after an upgrade. A change to any flag, a file's contents or the list of
// files changes it.
func TestFingerprintKeepsItsAnswerAndChangesWithEachInput(t *testing.T) {
	t.Chdir(t.TempDir()) // the files' paths are hashed, so they're the same on every run
	write := func(name, text string) {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("implementer.md", "You are an implementer.")
	write("reviewer.md", "You are a reviewer.")
	args := []string{"--agent", "implementer", "--settings", `{"a":1}`}
	files := []string{"implementer.md", "reviewer.md"}
	before := Fingerprint(args, files...)
	if want := "e8956b58ae3e"; before != want {
		t.Errorf("fingerprint = %s, want %s, as crew has always hashed these", before, want)
	}
	changed := map[string]string{
		"a flag":       Fingerprint([]string{"--agent", "implementer", "--settings", `{"a":2}`}, files...),
		"a file fewer": Fingerprint(args, "implementer.md"),
	}
	write("reviewer.md", "You are a careful reviewer.")
	changed["a file's contents"] = Fingerprint(args, files...)
	for change, after := range changed {
		if after == before {
			t.Errorf("%s left the fingerprint at %s", change, before)
		}
	}
}

// Settings that hold something of the user's own setup come with what counts
// in their place, so only a change to that moves the fingerprint.
func TestAnAgentsFingerprintCountsCountedSettingsInPlaceOfSettings(t *testing.T) {
	fingerprint := func(settings, counted string) string {
		return New(Config{Roles: map[agent.Role]Options{
			agent.Implementer: {Settings: settings, CountedSettings: counted},
		}}).Fingerprint(agent.Implementer)
	}
	before := fingerprint(`{"crews":1,"yours":1}`, `{"crews":1}`)
	if after := fingerprint(`{"crews":1,"yours":2}`, `{"crews":1}`); after != before {
		t.Errorf("a change to Settings alone moved the fingerprint from %s to %s", before, after)
	}
	if after := fingerprint(`{"crews":2,"yours":1}`, `{"crews":2}`); after == before {
		t.Errorf("a change to CountedSettings left the fingerprint at %s", before)
	}
}

// An agent's fingerprint for a role changes when the role's profile, a
// subagent's profile or the flags every call starts with (its settings, say)
// change. A call's model and effort aren't the agent's to hash: they come in
// each call's spec.
func TestAnAgentsFingerprintChangesWithEachProfileAndItsRolesOptions(t *testing.T) {
	for _, role := range []agent.Role{agent.Implementer, agent.Observer} {
		profiles := t.TempDir()
		write := func(name, text string) {
			if err := os.WriteFile(filepath.Join(profiles, name+".md"), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		// The implementer never runs as a subagent, and a role isn't its own, so
		// each change below has a file of its own.
		var subagents []string
		for _, name := range []string{"implementer", "casual-observer", "reviewer"} {
			write(name, "You are the "+name+".")
			if name != "implementer" && name != string(role) {
				subagents = append(subagents, name)
			}
		}
		options := func(settings string) map[agent.Role]Options {
			return map[agent.Role]Options{role: {Profile: string(role), Settings: settings}}
		}
		config := Config{Roles: options(`{"a":1}`), Profiles: profiles, Subagents: subagents}
		type change struct {
			what  string
			apply func()
		}
		changes := []change{
			{"its own profile", func() { write(string(role), "You are the "+string(role)+", and careful.") }},
			{"its settings", func() { config.Roles = options(`{"a":2}`) }},
		}
		for _, s := range subagents {
			changes = append(changes, change{s + "'s profile", func() { write(s, "You are the "+s+", and thorough.") }})
		}
		before := New(config).Fingerprint(role)
		for _, change := range changes {
			change.apply()
			after := New(config).Fingerprint(role)
			if after == before {
				t.Errorf("%s: a change to %s left the fingerprint at %s", role, change.what, before)
			}
			before = after
		}
	}
}
