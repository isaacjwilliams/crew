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

// The comment gives each criterion judged, as kept or gathered again, with the commit
// its evidence is from and why. It says no check ran, since a user check may not have.
// It says how to overrule crew when anything was kept. It notifies nobody, whatever the
// judge wrote.
func TestJudgingComment(t *testing.T) {
	then, now := strings.Repeat("1", 40), strings.Repeat("2", 40)
	records := []Record{
		{ID: "aaaaaaaa", Payload: &CriterionEvidence{Criterion: 1, Commit: then, Ran: true, Shows: "ok"}},
		{ID: "bbbbbbbb", Payload: &CriterionEvidence{Criterion: 2, Commit: now, Shows: "To try: open the list."}},
	}
	kept := EvidenceVerdict{Criterion: 1, Wording: "It pages.\nTen rows a page.", Evidence: "aaaaaaaa", Kept: true, Reason: "It only changes the guide, as @sam asked. <!-- x -->"}
	again := EvidenceVerdict{Criterion: 2, Wording: "User check: it looks right.", Evidence: "bbbbbbbb", Reason: "sort.go changed."}
	comment := func(verdicts ...EvidenceVerdict) string {
		return (&EvidenceJudged{Commit: now, Verdicts: verdicts}).comment(records)
	}

	both := comment(kept, again)
	keptPart, againPart, _ := strings.Cut(both, "Gathered again on the changed branch")
	for part, holds := range map[string][]string{
		keptPart:  {now, "a model judged", "It pages.", then, "It only changes the guide, as @\u200bsam asked. &lt;!-- x -->"},
		againPart: {"User check: it looks right.", now, "sort.go changed.", "To have kept evidence gathered again, say so in a comment."},
	} {
		for _, want := range holds {
			if !strings.Contains(part, want) {
				t.Errorf("the comment is\n%s\nwant this part\n%s\nto hold %q", both, part, want)
			}
		}
	}
	if none := comment(again); strings.Contains(strings.ToLower(none), "kept") {
		t.Errorf("the comment is\n%s\nwant nothing about kept evidence", none)
	}
}
