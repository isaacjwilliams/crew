package main

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// claudeSaying is a recorded call of Claude Code's that answers with text.
func claudeSaying(t *testing.T, text string) string {
	t.Helper()
	inJSON, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(recordedSummary(t), summaryRecorded, strings.Trim(string(inJSON), `"`))
}

// The judge gets the criterion, its evidence and the whole change, and nothing to
// act on them with: no tools, no saved session, no customizations and no repo.
func TestTheJudgeOnlyReadsWhatItsGiven(t *testing.T) {
	f := newTestCrew(t, "git")
	claude := &f.fakes.claude
	claude.StreamSays = claudeSaying(t, `{"decision": "SKIP", "reason": "It only\nrewords the guide."}`)
	change := workChange{commits: "1a2b3c4 Reword the guide", diff: "+Pages are sorted.\n", diffIs: "What the diff compares."}
	keep, reason, err := f.judgeEvidence(context.Background(), "It pages.", "go test -run Page: ok", change)
	if !keep || reason != "It only rewords the guide." || err != nil {
		t.Errorf("the judge's answer reads as %v, %q, %v", keep, reason, err)
	}
	args := claude.Prints[0]
	want := []string{"--model", "sonnet", "--tools", "", "--disallowedTools", "mcp__*", "--strict-mcp-config", "--safe-mode", "--no-session-persistence"}
	if options := args[slices.Index(args, "--session-id")+2:]; !slices.Equal(options, want) {
		t.Errorf("the judge ran with %q, want %q", options, want)
	}
	if dir := claude.PrintDirs[0]; dir != os.TempDir() {
		t.Errorf("the judge ran in %s, want %s, away from any repo", dir, os.TempDir())
	}
	prompt := claude.prompt(t)
	for _, given := range []string{"It pages.", "go test -run Page: ok", change.commits, change.diff, change.diffIs} {
		if !strings.Contains(prompt, "\n\n"+strings.TrimSpace(given)+"\n") {
			t.Errorf("the prompt doesn't hold %q", given)
		}
	}
}

// Only a decision with its reason counts as a judgement.
func TestReadJudgement(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		keep   bool
		reason string // "" when it's no judgement
	}{
		"kept":                {`{"decision": "SKIP", "reason": "It's untouched."}`, true, "It's untouched."},
		"to run again":        {`{"decision": "RERUN", "reason": "Its test changed."}`, false, "Its test changed."},
		"in a code block":     {"```json\n{\"decision\": \"SKIP\", \"reason\": \"It's untouched.\"}\n```", true, "It's untouched."},
		"no reason":           {`{"decision": "SKIP", "reason": " "}`, false, ""},
		"another decision":    {`{"decision": "MAYBE", "reason": "It's hard to say."}`, false, ""},
		"no JSON":             {"SKIP", false, ""},
		"braces out of order": {"} SKIP {", false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			keep, reason, err := readJudgement(c.answer)
			if keep != c.keep || reason != c.reason || (err == nil) != (c.reason != "") {
				t.Errorf("readJudgement = %v, %q, %v, want %v, %q", keep, reason, err, c.keep, c.reason)
			}
		})
	}
}

// Part of a change is no ground for a judgement, so a diff past the limit isn't
// put to the judge.
func TestTheJudgeIsntAskedAboutPartOfAChange(t *testing.T) {
	f := newTestCrew(t, "git")
	_, _, err := f.judgeEvidence(context.Background(), "It pages.", "ok", workChange{diff: strings.Repeat("+", judgedDiffLimit+1)})
	if want := "the diff is 400001 bytes long, and the judge is given at most 400000"; err == nil || err.Error() != want {
		t.Errorf("judgeEvidence = %v, want %q", err, want)
	}
	if n := len(f.fakes.claude.Prints); n != 0 {
		t.Errorf("claude ran %d times, want none", n)
	}
}

// The judge is given the change to the branch's own work, whatever its base did
// meanwhile, unless git can't take the two apart.
func TestChangeSinceIsTheBranchsOwn(t *testing.T) {
	for name, c := range map[string]struct {
		theirs, ours []string // files the base and the branch change, each with its text
		diff         []string // the files the diff names
		diffIs       string
	}{
		"on the same base": {nil, []string{"b.go", "package a // ours\n"}, []string{"b.go"},
			"The branch is on the same base at A and at B."},
		"on a newer base": {[]string{"theirs.go", "package a\n"}, []string{"b.go", "package a // ours\n"}, []string{"b.go"},
			"The branch's base moved between A and B. The diff holds only what the branch itself changed, and leaves out what its base did."},
		"on a base that conflicts": {[]string{"a.go", "package a // theirs\n"}, nil, []string{"c.go"},
			"The branch's base moved between A and B, and the diff holds what the base changed too."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, sha := prTask(t)
			wt := gitRepo{t, f.worktree()}
			if c.theirs != nil {
				wt.git("checkout", "-q", "--detach", "origin/main")
				wt.commit("theirs", append(c.theirs, "c.go", "package a\n")...)
				wt.git("push", "-q", "origin", "HEAD:main")
				wt.git("fetch", "-q", "origin")
				wt.git("checkout", "-q", testBranch)
				wt.git("merge", "-q", "--no-edit", "-X", "ours", "origin/main")
			}
			if c.ours != nil {
				wt.commit("ours", c.ours...)
			}
			then, err := workIn(task, wt.repo, sha)
			if err != nil {
				t.Fatal(err)
			}
			now, err := workIn(task, wt.repo, "refs/heads/"+testBranch)
			if err != nil {
				t.Fatal(err)
			}
			change, err := now.changeSince(wt.repo, then)
			if err != nil {
				t.Fatal(err)
			}
			var files []string
			for line := range strings.Lines(change.diff) {
				if name, ok := strings.CutPrefix(line, "+++ b/"); ok {
					files = append(files, strings.TrimSpace(name))
				}
			}
			if !slices.Equal(files, c.diff) || change.diffIs != c.diffIs {
				t.Errorf("the change is to %q (%s), want %q (%s)", files, change.diffIs, c.diff, c.diffIs)
			}
			if strings.Contains(change.commits, "theirs") || strings.Contains(change.commits, " ours") != (c.ours != nil) {
				t.Errorf("the commits are\n%s\nwant the branch's own, and none of its base's", change.commits)
			}
		})
	}
}
