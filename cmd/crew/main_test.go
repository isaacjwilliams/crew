package main

import (
	"fmt"
	"os"
	"testing"
)

// TestMain keeps git from starting work in the background that outlives a test.
// A commit can start git's maintenance (maintenance.auto, gc.auto) or a hook
// (core.hooksPath). It keeps writing inside .git while Go removes the test's
// temp dir, which fails the test. The settings reach every git process the tests
// start, including crew's own ledger commits.
func TestMain(m *testing.M) {
	for i, setting := range [][2]string{
		{"maintenance.auto", "false"},
		{"gc.auto", "0"},
		{"core.hooksPath", os.DevNull},
	} {
		os.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i), setting[0])
		os.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i), setting[1])
	}
	os.Setenv("GIT_CONFIG_COUNT", "3")
	os.Exit(m.Run())
}

func TestParseText(t *testing.T) {
	var why string
	flags := func() map[string]*string { why = ""; return map[string]*string{"--why": &why} }
	text, err := parseText([]string{"two", "--why", "a reason", "words"}, flags(), "use")
	if err != nil || text != "two words" || why != "a reason" {
		t.Errorf("got %q, why %q, err %v; want the words joined and the flag set", text, why, err)
	}
	for _, args := range [][]string{
		{"title", "--project x --source y"}, // flags in one argument, as an unsplit shell variable passes them
		{"title", "--unknown", "value"},
		{"title", "--why"},
	} {
		if _, err := parseText(args, flags(), "use"); err == nil {
			t.Errorf("parseText(%q) succeeded; want a refusal", args)
		}
	}
}

func TestParseArgsSetsSwitches(t *testing.T) {
	var fork string
	var split, flipped bool
	words, err := parseArgs([]string{"a", "--split", "--fork", "f", "b"},
		map[string]*string{"--fork": &fork}, map[string]*bool{"--split": &split, "--flipped": &flipped}, "use")
	if err != nil || len(words) != 2 || words[0] != "a" || words[1] != "b" || fork != "f" || !split || flipped {
		t.Errorf("got %q, fork %q, split %v, flipped %v, err %v; want the words apart, the flag set and only --split on", words, fork, split, flipped, err)
	}
}
