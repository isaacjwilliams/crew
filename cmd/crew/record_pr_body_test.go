package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestPRBodyRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"pr_body":{"text":" \n"}`: "a pr_body record needs its text",
		`"pr_body":{"text":"Low risk: approve from the evidence.\n\n## Risk\n\nNone.","tier_line":"Low risk: approve from the evidence."}`: "a pr_body record's Risk section has to open with its tier_line",
	})
}

// The PR body is the attribution line, the worker's recorded part, its trailing
// blank lines aside, then a blank line and the Evidence list. A part that has
// the line already doesn't get a second, and Claude Code's line is left out.
func TestPRBodyIsTheRecordedPartThenTheEvidenceList(t *testing.T) {
	task := learnTask(t, "## Acceptance criteria\n- It pages.\n\n## Log\n")
	part := attribution + "\n\nAdds paging.\n\n## Risk\n\nLow.\n\n🤖 Generated with [Claude Code](https://claude.com/claude-code)\n"
	var records []Record
	for _, p := range []Payload{
		&PRBody{Text: part},
		&CriterionEvidence{Criterion: 1, Commit: strings.Repeat("0a1b2c3d", 5), Ran: true, Shows: "ok"},
	} {
		r := newRecord("test", records)
		r.Payload = p
		records = append(records, r)
	}
	want := attribution + "\n\nAdds paging.\n\n## Risk\n\nLow.\n\n" + strings.TrimRight(prEvidenceList(task, records), "\n") + "\n"
	crewShaped := &Project{Settings: Settings{"PR_CONVENTIONS": "crew"}}
	if got, ok := prBody(crewShaped, task, records); !ok || got != want {
		t.Errorf("prBody = %q, %v; want %q", got, ok, want)
	}
	if _, ok := prBody(crewShaped, task, records[1:]); ok {
		t.Error("prBody with no body recorded is ok")
	}
}

// The tier crew wrote in a body follows the task's, which can be raised after the
// body is recorded. A sentence the worker wrote stays as it is, even in crew's words.
func TestPRBodyGivesTheTiersOfCrewsSentenceNow(t *testing.T) {
	quotes := "Shows \"Medium risk: read the diff.\"\n\n```\n## Risk\n\nMedium risk: read the diff.\n```\n\n"
	was := quotes + "## Risk\n\nMedium risk: read the diff.\n\nMedium risk: read the diff."
	now := quotes + "## Risk\n\nHigh risk: read the diff; security review ran.\n\nMedium risk: read the diff."
	for name, c := range map[string]struct {
		body *PRBody
		want string
	}{
		"crew's":       {&PRBody{Text: was, TierLine: RiskMedium.PRLine()}, now},
		"the worker's": {&PRBody{Text: was}, was},
	} {
		if got := c.body.workersPart(RiskHigh); got != c.want {
			t.Errorf("%s: workersPart = %q, want %q", name, got, c.want)
		}
	}
}

// A body that replaces one with crew's sentence keeps the tier true too, whichever
// tier it was written with.
func TestABodyThatReplacesAnotherKeepsCrewsSentence(t *testing.T) {
	was := &PRBody{Text: "Pages.\n\n## Risk\n\nLow risk: approve from the evidence.", TierLine: RiskLow.PRLine()}
	now := "Pages, 50 at a time.\n\n## Risk\n\nHigh risk: read the diff; security review ran."
	for _, text := range []string{now, "Pages, 50 at a time.\n\n## Risk\n\nLow risk: approve from the evidence."} {
		if got := was.replacedBy(text).workersPart(RiskHigh); got != now {
			t.Errorf("the body that gives the text\n%s\nis written as\n%s\nwant\n%s", text, got, now)
		}
	}
}

// Where a project follows its repo's own PR conventions, the PR body is the
// attribution line, then the worker's recorded body, its trailing blank lines
// aside, with no Evidence list.
func TestPRBodyHasNoEvidenceListUnderRepoConventions(t *testing.T) {
	task := learnTask(t, "## Acceptance criteria\n- It pages.\n\n## Log\n")
	body := "## Summary\n\nAdds paging.\n\n## Evidence\n\n- `go test ./...` passes.\n\n"
	var records []Record
	for _, p := range []Payload{
		&PRBody{Text: body},
		&CriterionEvidence{Criterion: 1, Commit: strings.Repeat("0a1b2c3d", 5), Ran: true, Shows: "ok"},
	} {
		r := newRecord("test", records)
		r.Payload = p
		records = append(records, r)
	}
	repoShaped := &Project{Settings: Settings{"PR_CONVENTIONS": "repo"}}
	want := attribution + "\n\n" + strings.TrimRight(body, "\n") + "\n"
	if got, ok := prBody(repoShaped, task, records); !ok || got != want {
		t.Errorf("prBody = %q, %v; want %q", got, ok, want)
	}
}

// The commits no automated review has read go between the worker's body and the Evidence
// list, and only where a project's PRs follow crew's conventions.
func TestPRBodyNamesTheUnreadCommits(t *testing.T) {
	task := learnTask(t, "## Acceptance criteria\n- It pages.\n\n## Log\n")
	r := newRecord("test", nil)
	r.Payload = &PRBody{Text: "Adds paging."}
	records := []Record{r}
	unread := unreadWork{review: 1, commits: []unreadCommit{{commit: "abc12345", subject: "Guard it"}}}
	for conventions, after := range map[string]string{
		"crew": "\n\n## What automated review may not have read\n\n" + unread.markdown() + "\n\n" + strings.TrimRight(prEvidenceList(task, records), "\n"),
		"repo": "",
	} {
		p := &Project{Settings: Settings{"PR_CONVENTIONS": conventions}}
		want := attribution + "\n\nAdds paging." + after + "\n"
		if got, ok := handOverBody(unread, p, task, records); !ok || got != want {
			t.Errorf("with PR_CONVENTIONS=%s the body is %q, %v; want %q", conventions, got, ok, want)
		}
	}
}

// Each criterion with a record gets an item: its number and words, the commit,
// then what the record shows, indented to the item's text so a fence or a
// blank line in it stays in the item, and so does a published file's link.
// One that didn't run says so first, and one whose check failed isn't listed.
func TestPREvidenceListHasAnItemForEachCriterionRecorded(t *testing.T) {
	var criteria strings.Builder
	for n := 1; n <= 10; n++ {
		fmt.Fprintf(&criteria, "- Criterion %d.\n", n)
	}
	task := learnTask(t, "## Acceptance criteria\n"+criteria.String()+"\n## Log\n")
	sha := strings.Repeat("0a1b2c3d", 5)
	shot := "![list.png](https://github.com/o/evidence/blob/0a1b2c3/001-task/list.png?raw=true)"
	var records []Record
	for _, e := range []CriterionEvidence{
		{Criterion: 10, Commit: sha, Ran: true, Shows: "ok"},
		{Criterion: 1, Commit: sha, Ran: true, Shows: "go test:\n\n```\nok\n```\n"},
		{Criterion: 2, Commit: sha, Shows: "It needs a browser.\nTo try: open the list.\n" + shot},
		{Criterion: 3, Commit: sha, Ran: true, Failed: true, Shows: "go test: FAIL"},
	} {
		r := newRecord("test", records)
		r.Payload = &e
		records = append(records, r)
	}
	want := "## Evidence\n" +
		"\n1. Criterion 1. (on 0a1b2c3d0a1b)\n\n   go test:\n\n   ```\n   ok\n   ```\n" +
		"\n2. Criterion 2. (on 0a1b2c3d0a1b)\n\n   Not run here: for the reviewer to check.\n\n   It needs a browser.\n   To try: open the list.\n   " + shot + "\n" +
		"\n10. Criterion 10. (on 0a1b2c3d0a1b)\n\n    ok\n"
	if got := prEvidenceList(task, records); got != want {
		t.Errorf("prEvidenceList =\n%s\nwant\n%s", got, want)
	}
}

// The PR is for the user's collaborators too, so the words crew adds around
// the evidence, run or not, name nothing of crew's.
func TestPREvidenceListNamesNothingOfCrews(t *testing.T) {
	task := learnTask(t, "## Acceptance criteria\n- It pages.\n- It looks right.\n\n## Log\n")
	sha := strings.Repeat("0a1b2c3d", 5)
	var records []Record
	for n, ran := range map[int]bool{1: true, 2: false} {
		r := newRecord("test", records)
		r.Payload = &CriterionEvidence{Criterion: n, Commit: sha, Ran: ran, Shows: "It showed it."}
		records = append(records, r)
	}
	list := prEvidenceList(task, records)
	for _, word := range []string{"crew", "task", "ledger", "agent", "worker", "record"} {
		if strings.Contains(strings.ToLower(list), word) {
			t.Errorf("the PR's Evidence list says %q:\n%s", word, list)
		}
	}
}

// A PR body may not have an Evidence section of its own, since crew adds the list,
// unless the project follows its repo's own PR conventions. A heading in a fenced
// block is an example, not a section.
func TestCheckPRBodyRefusesAnEvidenceSectionOfItsOwn(t *testing.T) {
	const refusal = "the body has an ## Evidence section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence"
	for _, c := range []struct {
		name, convention, body, want string
	}{
		{"a section", "crew", "Adds paging.\n\n## Evidence \n\n1. It pages.\n", refusal},
		{"with CRLF lines", "crew", "Adds paging.\r\n\r\n## Evidence\r\n1. It pages.\r\n", refusal},
		{"a fenced heading", "crew", "Adds paging.\n\n```\n## Evidence\n```\n", ""},
		{"under repo conventions", "repo", "Adds paging.\n\n## Evidence\n\n- It passes.\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &Project{Settings: map[string]string{"PR_CONVENTIONS": c.convention}}
			got := ""
			if err := p.checkPRBody("the body", c.body); err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Errorf("checkPRBody = %q, want %q", got, c.want)
			}
		})
	}
}
