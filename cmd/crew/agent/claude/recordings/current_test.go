package recordings

import (
	"testing"
)

// The command names one case alone, when each case is a subtest.
func TestCurrentNamesTheCommandThatRecordsASubtestsCase(t *testing.T) {
	t.Run("one-case", func(t *testing.T) {
		_, err := Current(t, "./cmd/crew", "testdata/one-case", Staleness{Why: "has no recording", Missing: true}, nil, false)
		want := `testdata/one-case: has no recording
Record it, from the repo's root, with:
  go test ./cmd/crew -run '^TestCurrentNamesTheCommandThatRecordsASubtestsCase$/^one-case$' -record`
		if err == nil || err.Error() != want {
			t.Errorf("got:\n%v\nwant:\n%s", err, want)
		}
	})
}
