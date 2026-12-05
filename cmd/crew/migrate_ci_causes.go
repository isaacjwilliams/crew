package main

// Format 12 of the ledger: the worker's word on red CI is a ci_cause record.
// crew ci-summary records the words it's given now (CICause); crew migrate
// records the ones it gave before as a mark on the round's CI line alone.

import "strings"

// An older crew ci-summary --not-the-branch ended the round's CI line with
// ciNotTheBranch: the worker's word that its branch didn't cause the red CI.
const ciNotTheBranch = " (the branch didn't cause it)"

// migrateCICauses records, in one write, the word each of the task's rounds'
// CI lines gives on its head, where the records don't give it already, and
// says how many it recorded. A line marked ciNotTheBranch gives the word that
// the branch didn't cause the red CI; an unmarked one gives no word unless the
// records give another, since crew counts a round the worker said nothing on
// as one its branch caused. It never changes the task file.
//
// A run cut short either recorded the task's words or didn't, and the words it
// recorded match the lines, so a second run records nothing twice.
func migrateCICauses(t Task) (int, error) {
	lines, err := t.read()
	if err != nil {
		return 0, err
	}
	records, err := t.readRecords()
	if err != nil {
		return 0, err
	}
	words := ciWordsByHead(records)
	var added []Record
	for _, l := range strings.Split(section(lines, "## Review rounds"), "\n") {
		head, ok := ciLineHead(l, ciFailedOn)
		if !ok {
			continue
		}
		caused := !strings.HasSuffix(l, ciNotTheBranch)
		// Record the line's word unless crew counts the head that way already:
		// with no word, as one the branch caused.
		if words[head].countsTowardCIFixes() == caused {
			continue
		}
		r := newRecord("crew migrate", records)
		r.Payload = &CICause{Head: head, BranchCaused: caused}
		records, added = append(records, r), append(added, r)
		words[head] = append(words[head], caused)
	}
	if len(added) == 0 {
		return 0, nil
	}
	return len(added), t.AddRecords(added...)
}
