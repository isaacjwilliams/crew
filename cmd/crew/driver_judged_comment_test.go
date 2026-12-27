package main

import (
	"os"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// judgedOn records evidence for criterion 1 on then, and crew's keeping it for
// now.
func judgedOn(t *testing.T, task Task, then, now string) {
	t.Helper()
	evidence := add(t, task, Record{Payload: &CriterionEvidence{Criterion: 1, Commit: then, Ran: true, Shows: "ok"}})
	add(t, task, Record{Payload: &EvidenceJudged{Commit: now, Verdicts: []EvidenceVerdict{
		{Criterion: 1, Wording: "It pages.", Evidence: evidence.ID, Kept: true, Reason: "It only rewords the guide."}}}})
}

// Each judging is told on the PR once, by the criteria as they were judged, in a
// comment of its own that no later hand-over edits.
func TestEachJudgingHasAPRCommentOfItsOwn(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	later := strings.Repeat("b", 40)
	d := driver{Crew: f.Crew, task: task}
	tell := func(want int) {
		t.Helper()
		if news, err := d.tellOfJudgings(&Project{}); err != nil || len(news) != 0 {
			t.Fatalf("telling the PR gave %q, %v", news, err)
		}
		if n := len(f.fakes.gh.Comments); n != want {
			t.Fatalf("the PR has %d comments, want %d", n, want)
		}
	}

	judgedOn(t, task, sha, later)
	edited := strings.Replace(contents(t, task.Doc), "- It pages.\n", "- It scrolls.\n", 1)
	if err := os.WriteFile(task.Path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	tell(1)
	first := f.fakes.gh.Comments[0].Body
	if !strings.Contains(first, "**1.** It pages.\n") {
		t.Errorf("the PR is told\n%s\nwant criterion 1 as it was judged", first)
	}
	tell(1)
	judgedOn(t, task, sha, strings.Repeat("c", 40))
	tell(2)
	if got := f.fakes.gh.Comments[0].Body; got != first {
		t.Errorf("the first comment became\n%s\nwant it left as\n%s", got, first)
	}
	f.moves(t, task, moveHandedOver, worker.WithUser{})
	f.fakes.gh.Comments = nil // so only the records can say it was told
	tell(0)
}

// What the PR can't be told holds nothing up: the lead hears it instead.
func TestTheLeadHearsOfAJudgingThePRCantBeToldOf(t *testing.T) {
	for name, c := range map[string]struct{ conventions, refusal, want string }{
		"GitHub won't take it":                {"crew", "gh: Unable to create comment because issue is locked. (HTTP 403)", "locked"},
		"the project's PRs carry no evidence": {"repo", "", "its project keeps evidence off its PRs"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, sha := prTask(t)
			f.recordAll(t, task, sha)
			judgedOn(t, task, sha, sha)
			f.fakes.gh.Refuses = func(string) string { return c.refusal }
			p := &Project{Settings: Settings{"PR_CONVENTIONS": c.conventions}}
			news, err := driver{Crew: f.Crew, task: task}.tellOfJudgings(p)
			if err != nil || len(news) != 1 || !strings.Contains(news[0], c.want) || !strings.Contains(news[0], "It only rewords the guide.") {
				t.Errorf("telling the PR gave %q, %v, want news of it for the lead", news, err)
			}
			if n := len(f.fakes.gh.Comments); n != 0 {
				t.Errorf("the PR has %d comments, want none", n)
			}
		})
	}
}

// The comment names the commits, and gives every criterion judged with why. It
// notifies nobody, whatever the judge wrote.
func TestJudgingComment(t *testing.T) {
	const then, now = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	records := []Record{
		{ID: "aaaaaaaa", Payload: &CriterionEvidence{Criterion: 1, Commit: then, Ran: true, Shows: "ok"}},
		{ID: "bbbbbbbb", Payload: &CriterionEvidence{Criterion: 2, Commit: then, Ran: true, Shows: "ok"}},
		{ID: "cccccccc", Payload: &CriterionEvidence{Criterion: 3, Commit: now, Ran: true, Failed: true, Shows: "no"}},
	}
	kept := EvidenceVerdict{Criterion: 1, Wording: "It pages.\nTen rows a page.", Evidence: "aaaaaaaa", Kept: true, Reason: "It only changes the guide, as @sam asked. <!-- x -->"}
	again := EvidenceVerdict{Criterion: 2, Wording: "It sorts.", Evidence: "bbbbbbbb", Reason: "sort.go changed."}
	for name, c := range map[string]struct {
		verdicts []EvidenceVerdict
		want     string
	}{
		"some kept": {[]EvidenceVerdict{kept, again, {Criterion: 3, Wording: "It looks right.", Evidence: "cccccccc", Reason: "Its check failed."}}, `**Evidence after a change to the branch**, from ` + then + ` to ` + now + `.

Kept without running the check again, since the change can't affect what it showed:

- **1.** It pages.
  Evidence from ` + then + ". It only changes the guide, as @\u200bsam asked. &lt;!-- x -->" + `

Checks run on the changed branch:

- **2.** It sorts.
  Evidence from ` + then + `. sort.go changed.
- **3.** It looks right.
  Evidence from ` + now + `. Its check failed.

To have a kept check run again, say so in a comment.`},
		"none kept": {[]EvidenceVerdict{again}, `**Evidence after a change to the branch**, from ` + then + ` to ` + now + `.

Checks run on the changed branch:

- **2.** It sorts.
  Evidence from ` + then + `. sort.go changed.`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := (&EvidenceJudged{Commit: now, Verdicts: c.verdicts}).comment(records); got != c.want {
				t.Errorf("the comment is\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}
