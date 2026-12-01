package main

import (
	"os"
	"path/filepath"
	"testing"
)

// In a home that upgraded but hasn't run crew migrate, hand-over can't read
// which criteria are user checks, so it refuses, naming crew migrate, rather
// than take there to be none.
func TestCheckEvidenceRefusesBeforeMigrate(t *testing.T) {
	task := learnTask(t, "## Acceptance criteria\n- one\n\n## Evidence\n### 1. one (on 0a1b2c3)\nok\n\n## Log\n")
	os.WriteFile(ledgerFormatPath(filepath.Dir(filepath.Dir(task.Path))), []byte("4\n"), 0o644)
	err := checkEvidence(task, t.TempDir(), PREvidence("## Evidence\n\n1. one (on 0a1b2c3): ok\n"))
	if want := "can't tell which criteria are the user's to check: p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("checkEvidence = %v; want %q", err, want)
	}
}
