package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// filled is the template at path with its placeholders filled in, as for a new
// file.
func filled(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.NewReplacer("{{ID}}", "001-a", "{{TITLE}}", "A", "{{PROJECT}}", "p", "{{KIND}}", "build",
		"{{BASE}}", "main", "{{BRANCH}}", "agent/a", "{{PRE_PR_REVIEW}}", "yes", "{{PR_MODE}}", "draft",
		"{{SOURCE}}", "lead", "{{NOW}}", "2026-12-10T10:00:00-05:00").Replace(string(b))
}

// A file fresh from its template shows as its header and title: no section
// holds anything yet.
func TestShownFreshFiles(t *testing.T) {
	for template, want := range map[string]string{
		"task.md": "---\nid: 001-a\nproject: p\nstatus: draft\nkind: build\nbase: main\nbranch: agent/a\n" +
			"pre_pr_review: yes\npr_mode: draft\n---\n# A\n",
		"goal.md":     "---\nid: 001-a\nproject: p\nstatus: draft\n---\n# A\n",
		"proposal.md": "---\nid: 001-a\nproject: p\nstatus: open\nsource: lead\n---\n# A\n",
	} {
		if got, err := shownDoc(docWith(t, filled(t, "../../templates/"+template)).Path); err != nil || got != want {
			t.Errorf("%s shows as\n%s\nwant\n%s", template, got, want)
		}
	}
}

// The header holds the fields a reader acts on that have a value, and none of
// crew's bookkeeping, which crew get still reads.
func TestShownHeader(t *testing.T) {
	shown := []string{
		"id", "project", "status", "kind", "risk", "priority", "branch", "base", "pr", "depends_on", "go_ahead", "goal",
		"informs", "fixes", "missed_by", "model", "effort", "auto_review", "pre_pr_review", "pr_mode",
		"max_in_flight", "source", "revisit_when", "size", "task", "duplicate_of", "nits",
	}
	left := []string{
		"title", "base_sha", "earlier_base_shas", "restack_sent", "retarget_sent", "worktree", "pr_state", "pr_base",
		"pr_updated", "ci_state", "mergeable", "merge_state", "worker_name", "worker_job", "worker_session",
		"worker_fingerprint", "worker_model", "worker_effort", "review_rounds", "last_round_sent", "interrupted",
		"feedback_since", "report_sent", "created", "updated", "checkout", "lead_name", "lead_job", "lead_session",
		"lead_fingerprint", "unsent_notes",
	}
	text, want := "---\n", "---\n"
	for _, key := range shown {
		text += key + ": v-" + key + "\n"
		want += key + ": v-" + key + "\n"
	}
	for _, key := range left {
		text += key + ": v-" + key + "\n"
	}
	d := docWith(t, text+"---\n# A\n")
	if got, err := shownDoc(d.Path); err != nil || got != want+"---\n# A\n" {
		t.Errorf("shownDoc =\n%s\nwant the header\n%s", got, want)
	}
	empty := docWith(t, "---\nid: 001-a\nrisk:\nmodel: \"\"\n---\n# A\n")
	if got, _ := shownDoc(empty.Path); got != "---\nid: 001-a\n---\n# A\n" {
		t.Errorf("fields with no value show: %q", got)
	}
}

// The header has the status a driven task's step gives it, or unknown when crew
// can't tell, and never the one in its file.
func TestShownHeaderHasADrivenTasksStatus(t *testing.T) {
	task := learnTask(t, "---\nid: 001-a\nstatus: working\n---\n# A\n")
	add(t, task, Record{Payload: &Stepped{Step: "with-user", Move: "HandedOver"}})
	if got, err := shownTask(task.Path); err != nil || !strings.Contains(got, "\nstatus: pr-open\n") {
		t.Errorf("the task shows as\n%s (%v)\nwant status: pr-open", got, err)
	}

	_, stuck, _ := stuckTask(t)
	if got, err := shownTask(stuck.Path); err != nil || !strings.Contains(got, "\nstatus: unknown\n") {
		t.Errorf("the stuck task shows as\n%s (%v)\nwant status: unknown", got, err)
	}
}

// Of a driven task, only the file's own comments are left out. A <!-- that a
// person or the worker wrote in what crew recorded hides nothing, closed or not.
func TestShownDrivenTaskKeepsCommentsInRecords(t *testing.T) {
	task := learnTask(t, "---\nid: 001-a\n---\n# A\n<!-- Guidance. -->\n\n## Goal\nPage it. <!-- aside -->\n\n## Log\n- x\n")
	commented(t, task, 1, convo("5", "Is <!-- a --> read?"), convo("6", "Why?"))
	step := add(t, task, Record{Payload: &Stepped{Step: "answering", Move: "Comments", Round: 1}})
	call := add(t, task, Record{Payload: &Called{Step: step.ID, Role: "implementer", Session: "s", Fresh: true, Worker: true, Host: "here", Head: strings.Repeat("a", 40)}})
	add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callReturned, Turns: 1, Exited: true, Head: strings.Repeat("a", 40),
		Result: json.RawMessage(returning(worker.Answered{Replies: []worker.Reply{
			{Comment: "comment 5", Text: "It drops <!-- and the rest."}, {Comment: "comment 6", Text: "Renamed."}}}))}})

	got, err := shownTask(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# A\n\n## Goal\nPage it.\n",
		"    > Is <!-- a --> read?\n    - the worker's answer:\n      > It drops <!-- and the rest.\n",
		"    > Why?\n    - the worker's answer:\n      > Renamed.\n",
		"## Log\n- x\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the task shows as\n%s\nwant it to hold\n%s", got, want)
		}
	}
}

// With every section filled and every kind of record, crew show prints all that
// the file and the records say, less the comments and the bookkeeping.
func TestShownTaskWithEverything(t *testing.T) {
	const guide = "<!-- Guidance. -->\n"
	sections := ""
	for _, heading := range []string{
		"## Goal", "## Context", "## Still to learn", "## Plan", "## Acceptance criteria", "## Size", "## Out of scope",
		"## Open questions", "## Decisions", "## Evidence", "## Automated reviews", "## Review rounds",
	} {
		sections += heading + "\n" + guide + "- under " + heading + "\n\n"
	}
	task := learnTask(t, "---\nid: 001-a\nkind: spike\nworker_job: 12ab\n---\n# A\n\n"+sections+
		"## Report\n<!--\nTwo lines of\nguidance.\n-->\nFound it. <!-- aside -->\n\n## Log\n- x\n")
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	record := func(p Payload) string { return add(t, task, Record{At: at, Payload: p}).ID }
	item := record(&ToLearn{Text: "Does it page?"})
	record(&SpikeOpened{Item: item, Spike: "002-b"})
	record(&Learned{Item: item, Answer: "By cursor."})
	asked := record(&Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which way?"})
	record(&HandedOn{Question: asked, Why: "It's a product call."})
	record(&Answered{Question: asked, Text: "The first."})
	review := record(&AutomatedReview{Number: 1, Reviewers: []string{"claude"}, FindingCount: 1})
	finding := record(&Finding{Review: review, Number: 1, Title: "A typo", Severity: SeverityNitpick})
	record(&FindingOutcome{Finding: finding, Kind: OutcomeLeftForUser, Text: "left for the user"})
	record(&UserDecided{Finding: finding, Decision: "Leave it."})
	record(&CICause{Head: "abc1234", BranchCaused: true})
	for _, p := range []Payload{
		&Decided{Text: "The first.", Call: "user"},
		&CriterionEvidence{Criterion: 1, Commit: strings.Repeat("a", 40), Ran: true, Shows: "ok"},
		&SecurityReview{Findings: "none"},
		&UserCheck{Criterion: "under ## Acceptance criteria", Why: "needs a terminal"},
		&Round{Number: 1, PR: "12", RedCI: RedCI{Head: "abc1234", Checks: []string{"lint"}}},
		&StatusChanged{To: Working},
		&Concluded{Conclusion: "yes"},
		&NowLine{Line: "testing"},
		&Split{Pieces: []string{"002-b", "003-c"}},
	} {
		record(p)
	}
	full, err := taskWithRecords(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nid: 001-a\nkind: spike\n---\n" + strings.NewReplacer(
		guide, "",
		"<!--\nTwo lines of\nguidance.\n-->\n", "",
		" <!-- aside -->", "",
	).Replace(full[strings.Index(full, "# A\n"):])
	if got, err := shownTask(task.Path); err != nil || got != want {
		t.Errorf("shownTask =\n%s\nwant\n%s", got, want)
	}
}

// A ## line in a fenced block is code, not an empty section.
func TestShownTaskKeepsFencedHeadings(t *testing.T) {
	const block = "```md\n## Empty\n\n## Also empty\n```\n"
	task := learnTask(t, "## Plan\n"+block+"\n## Log\n- x\n")
	if got, err := shownTask(task.Path); err != nil || !strings.Contains(got, "## Plan\n"+block) {
		t.Errorf("shownTask = %v\n%s\nwant the fenced block whole", err, got)
	}
}
