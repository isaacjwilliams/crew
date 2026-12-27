package main

import "testing"

func TestEvidenceJudgedRecordRefusals(t *testing.T) {
	const sha = "0a1b2c30a1b2c30a1b2c30a1b2c30a1b2c30a1b2"
	checkPayloadRefusals(t, map[string]string{
		`"evidence_judged":{"commit":"0a1b2c3","verdicts":[{"criterion":1,"wording":"It pages.","reason":"It moved."}]}`:                            "an evidence_judged record needs its commit in full and its verdicts",
		`"evidence_judged":{"commit":"` + sha + `","verdicts":[]}`:                                                                                  "an evidence_judged record needs its commit in full and its verdicts",
		`"evidence_judged":{"commit":"` + sha + `","verdicts":[{"criterion":1,"reason":"It's docs."}]}`:                                             "an evidence_judged record's verdict needs its criterion, its words and its reason",
		`"evidence_judged":{"commit":"` + sha + `","verdicts":[{"criterion":1,"wording":"It pages.","reason":" "}]}`:                                "an evidence_judged record's verdict needs its criterion, its words and its reason",
		`"evidence_judged":{"commit":"` + sha + `","verdicts":[{"criterion":1,"wording":"It pages.","kept":true,"reason":"It's docs."}]}`:           "an evidence_judged record keeps criterion 1's evidence without naming it",
		`"evidence_judged":{"commit":"` + sha + `","verdicts":[{"criterion":1,"wording":"It pages.","evidence":"aaaaaaaa","reason":"It's docs."}]}`: "it judges aaaaaaaa, which isn't evidence for criterion 1",
	})
}
