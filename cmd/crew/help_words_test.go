package main

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// Every value in crew's lists has a row in its section of crew help that says
// what it means, so one can't be added and left out.
func TestHelpSaysWhatEveryListedValueMeans(t *testing.T) {
	var kindWords []string
	for _, k := range kinds {
		kindWords = append(kindWords, string(k.kind))
	}
	help := helpText(helpEntries)
	for section, words := range map[helpSection][]string{
		helpTaskStatuses: asStrings(taskStatuses),
		helpGoalStatuses: asStrings(goalStatuses),
		helpKinds:        kindWords,
		helpRisks:        asStrings(risks),
		helpMissedBy:     missedBy,
	} {
		_, rows, _ := strings.Cut(help, "\n"+helpHeadings[section]+"\n")
		rows, _, _ = strings.Cut(rows, "\n\n")
		for _, w := range words {
			// A tier's row opens with its look, which crew has for any tier.
			row := `(?m)^  ` + regexp.QuoteMeta(w) + ` +\S.*$`
			if section == helpRisks {
				row = fmt.Sprintf(`(?m)^  %s +\S.*\n {%d}\S`, regexp.QuoteMeta(w), helpTextColumn)
			}
			if !regexp.MustCompile(row).MatchString(rows) {
				t.Errorf("crew help's %q doesn't say what %q means:\n%s", helpHeadings[section], w, rows)
			}
		}
	}
}

func asStrings[T ~string](values []T) []string {
	var w []string
	for _, v := range values {
		w = append(w, string(v))
	}
	return w
}
