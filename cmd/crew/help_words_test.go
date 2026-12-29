package main

import (
	"regexp"
	"strings"
	"testing"
)

// Every value in crew's lists has a row in its section of crew help that says
// what it means, so one can't be added and left out.
func TestHelpSaysWhatEveryListedValueMeans(t *testing.T) {
	var statuses, goals, kindWords, tiers []string
	for _, s := range taskStatuses {
		statuses = append(statuses, string(s))
	}
	for _, s := range goalStatuses {
		goals = append(goals, string(s))
	}
	for _, k := range kinds {
		kindWords = append(kindWords, string(k.kind))
	}
	for _, r := range risks {
		tiers = append(tiers, string(r))
	}
	help := helpText(helpEntries)
	for section, words := range map[helpSection][]string{
		helpTaskStatuses: statuses,
		helpGoalStatuses: goals,
		helpKinds:        kindWords,
		helpRisks:        tiers,
		helpMissedBy:     missedBy,
	} {
		_, rows, _ := strings.Cut(help, "\n"+helpHeadings[section]+"\n")
		rows, _, _ = strings.Cut(rows, "\n\n")
		for _, w := range words {
			// A tier's row opens with its look, which crew has for any tier.
			row := `(?m)^  ` + regexp.QuoteMeta(w) + ` +\S.*$`
			if section == helpRisks {
				row = `(?m)^  ` + regexp.QuoteMeta(w) + ` +\S.*\n {35}\S`
			}
			if !regexp.MustCompile(row).MatchString(rows) {
				t.Errorf("crew help's %q doesn't say what %q means:\n%s", helpHeadings[section], w, rows)
			}
		}
	}
}
