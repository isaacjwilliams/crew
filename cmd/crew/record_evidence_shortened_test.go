package main

import "testing"

func TestEvidenceShortenedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"evidence_shortened":{"evidence":"aaaaaaaa","shows":" \n"}`: "an evidence_shortened record needs its evidence and what it shows",
		`"evidence_shortened":{"shows":"ok"}`:                        "an evidence_shortened record needs its evidence and what it shows",
		`"evidence_shortened":{"evidence":"aaaaaaaa","shows":"ok"}`:  "it shortens aaaaaaaa, which isn't evidence",
	})
}

// The newest shorter text for the evidence is what the PR shows, and evidence recorded
// again for the criterion starts without one.
func TestShownOnPR(t *testing.T) {
	evidence := func(id, shows string) Record {
		return Record{ID: id, Payload: &CriterionEvidence{Criterion: 1, Ran: true, Shows: shows}}
	}
	shortened := func(shows string) Record {
		return Record{Payload: &EvidenceShortened{Evidence: "first", Shows: shows}}
	}
	first, again := evidence("first", "41 passed, with its log"), evidence("again", "42 passed, with its log")
	for name, c := range map[string]struct {
		records []Record
		of      Record
		want    string
	}{
		"never shortened":    {[]Record{first}, first, "41 passed, with its log"},
		"shortened twice":    {[]Record{first, shortened("41 passed, cut"), shortened("41 passed")}, first, "41 passed"},
		"recorded again":     {[]Record{first, shortened("41 passed"), again}, again, "42 passed, with its log"},
		"shortened too late": {[]Record{first, again, shortened("41 passed")}, again, "42 passed, with its log"},
	} {
		if got := shownOnPR(c.records, c.of); got != c.want {
			t.Errorf("%s: the PR shows %q, want %q", name, got, c.want)
		}
	}
}
