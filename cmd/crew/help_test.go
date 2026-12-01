package main

import (
	"strings"
	"testing"
)

func TestHelpListsEachSectionsEntriesByOrderThenUsage(t *testing.T) {
	got := helpText([]helpEntry{
		{section: helpTasks, order: 20, usage: "crew later", text: "Third"},
		{section: helpSetup, order: 90, usage: "crew setup-thing", text: "Only in Setup"},
		{section: helpTasks, order: 10, usage: "crew zebra", text: "Second"},
		{section: helpTasks, order: 10, usage: "crew apple", text: "First"},
	})
	want := []string{
		"Setup",
		"  crew setup-thing                 Only in Setup",
		"",
		helpHeadings[helpTasks],
		"  crew apple                       First",
		"  crew zebra                       Second",
		"  crew later                       Third",
		"",
		helpHeadings[helpGoals],
	}
	if !strings.Contains(got, strings.Join(want, "\n")) {
		t.Errorf("help:\n%s\nwant it to hold:\n%s", got, strings.Join(want, "\n"))
	}
}

func TestHelpGivesAUsageTooLongForItsColumnALineOfItsOwn(t *testing.T) {
	got := helpText([]helpEntry{
		{section: helpOther, order: 10, usage: "crew fits TASK ITEM [--flag AB]", text: "Fits\nwrapped"},
		{section: helpOther, order: 20, usage: "crew too-long TASK ITEM [--flag]", text: "Below"},
		{section: helpOther, order: 30, usage: "crew two-lines TASK\n    [--more]", text: "Below too"},
	})
	want := strings.Join([]string{
		"  crew fits TASK ITEM [--flag AB]  Fits",
		"                                   wrapped",
		"  crew too-long TASK ITEM [--flag]",
		"                                   Below",
		"  crew two-lines TASK",
		"      [--more]",
		"                                   Below too",
	}, "\n") + "\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf("help:\n%s\nwant it to end:\n%s", got, want)
	}
}

func TestAddCommandRefusesANameTakenAlready(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("adding a second command named help succeeded; want a panic")
		}
	}()
	addCommand("help", cmdList)
}
