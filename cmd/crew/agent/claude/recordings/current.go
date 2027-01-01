package recordings

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// Record has the tests make each recording that's missing or out of date with
// real Claude Code. No test or suite passes it (CLAUDE.md): a test whose
// recording needs making fails, and says how.
var Record = flag.Bool("record", false, "record, with real Claude Code, each case whose recording is missing or out of date")

// Current is the recordings in dir. stale says why they aren't current. When
// they aren't and remake is set, makeRecording makes them again, replacing dir,
// with none of the environment's CLAUDE* variables but the account's
// (withoutSession). Without remake, the error says why, and names the command
// that records them: t's test in pkg, a path from the repo's root, with -record.
func Current(t *testing.T, pkg, dir string, stale Staleness, makeRecording func() error, remake bool) ([]Call, error) {
	if stale.Why != "" {
		if !remake {
			advice := "If that's intended, record it again"
			if stale.Missing {
				advice = "Record it"
			}
			return nil, fmt.Errorf("%s: %s\n%s, from the repo's root, with:\n  go test %s -run '^%s$' -record",
				dir, stale.Why, advice, pkg, strings.ReplaceAll(t.Name(), "/", "$/^")) // go test matches each subtest's name on its own
		}
		withoutSession(t)
		if err := makeRecording(); err != nil {
			return nil, fmt.Errorf("recording %s: %w", dir, err)
		}
	}
	return Read(dir)
}

// withoutSession unsets the environment's CLAUDE* variables until t ends,
// but for the account's, so claude starts as crew's tick would start it, not
// as part of the Claude Code session go test may run in: that session's
// variables would carry its settings into the calls, and so into the
// recordings.
func withoutSession(t *testing.T) {
	for _, e := range os.Environ() {
		if name, value, _ := strings.Cut(e, "="); strings.HasPrefix(name, "CLAUDE") && !slices.Contains(account, name) {
			t.Setenv(name, value) // which puts it back once t ends
			os.Unsetenv(name)
		}
	}
}

// account are the CLAUDE* variables that choose the account Claude Code runs
// as: its config directory and a login token.
var account = []string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN"}

// A Staleness says why a recording isn't current. Its zero value says it is.
type Staleness struct {
	Why string
	// Missing says there's no recording to compare with: it's missing, or can't
	// be read. Any other recording was made by a crew that sent what it holds.
	Missing bool
}

// ToJudge is the recording in dir, for a case to judge whether it's current.
// When there's none to judge, it says why.
func ToJudge(dir string) ([]Call, Staleness) {
	recorded, err := Read(dir)
	switch {
	case err != nil:
		return nil, Staleness{Why: fmt.Sprintf("can't be read: %v", err), Missing: true}
	case len(recorded) == 0:
		return nil, Staleness{Why: "has no recording", Missing: true}
	}
	return recorded, Staleness{}
}

// WrongCount says that a recording holds another number of calls than its case
// has: has says how the case came by its number.
func WrongCount(held int, has string, calls int) Staleness {
	return Staleness{Why: fmt.Sprintf("the recording holds %d calls, and %s %d", held, has, calls)}
}
