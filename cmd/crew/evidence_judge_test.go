package main

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// judgement is what claude writes when the evidence judge answers with decision
// and reason.
func judgement(decision, reason string) string {
	return resultLine(map[string]any{"subtype": "success", "num_turns": 1, "terminal_reason": "completed",
		"structured_output": worker.Judgement{Decision: decision, Reason: reason}})
}

// The judge gets the criterion, its evidence and the whole change, and nothing to
// act on them with: no tools, no saved session, no customizations and no repo.
func TestTheJudgeOnlyReadsWhatItsGiven(t *testing.T) {
	f := newTestCrew(t, "git")
	claude := &f.fakes.claude
	claude.StreamSays = judgement("SKIP", "It only\nrewords the guide.")
	change := workChange{commits: "1a2b3c4 Reword the guide", diff: "+Pages are sorted.\n", diffIs: "What the diff compares."}
	keep, reason, err := f.judgeEvidence(context.Background(), "It pages.", "go test -run Page: ok", change)
	if !keep || reason != "It only rewords the guide." || err != nil {
		t.Errorf("the judge's answer reads as %v, %q, %v", keep, reason, err)
	}
	args := claude.Prints[0]
	if at := slices.Index(args, "--json-schema"); at < 0 || args[at+1] != string(worker.JudgementSchema()) {
		t.Errorf("the judge ran with %q, want its answer held to JudgementSchema", args)
	}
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
func TestAJudgementNeedsItsReason(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ says, want string }{
		"no reason": {judgement("SKIP", "placeholder"), `the judge gave no reason, only "placeholder"`},
		"no answer": {turnEnds("I can't tell."), agent.ErrNoResult.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.claude.StreamSays = c.says
			keep, _, err := f.judgeEvidence(context.Background(), "It pages.", "ok", workChange{})
			if keep || err == nil || err.Error() != c.want {
				t.Errorf("judgeEvidence = %v, %v, want no judgement: %s", keep, err, c.want)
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
			for _, m := range regexp.MustCompile(`(?m)^\+\+\+ b/(.+)$`).FindAllStringSubmatch(change.diff, -1) {
				files = append(files, m[1])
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
