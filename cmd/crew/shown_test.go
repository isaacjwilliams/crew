package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// fromTemplate is a new file of crew's template of that name, filled in.
func fromTemplate(t *testing.T, name string) Doc {
	t.Helper()
	b, err := os.ReadFile("../../templates/" + name)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("{{ID}}", "001-a", "{{TITLE}}", "A", "{{PROJECT}}", "p", "{{KIND}}", "build",
		"{{BASE}}", "main", "{{BRANCH}}", "agent/a", "{{PRE_PR_REVIEW}}", "yes", "{{PR_MODE}}", "draft",
		"{{SOURCE}}", "lead", "{{NOW}}", "2026-12-10T10:00:00-05:00").Replace(string(b))
	return docWith(t, text)
}

// A file fresh from its template shows as its header and title: the guidance is
// all comments, and no section holds anything yet.
func TestShownFreshFiles(t *testing.T) {
	for template, want := range map[string]string{
		"task.md": "---\nid: 001-a\nproject: p\nstatus: draft\nkind: build\nbase: main\nbranch: agent/a\n" +
			"pre_pr_review: yes\npr_mode: draft\n---\n# A\n",
		"goal.md":     "---\nid: 001-a\nproject: p\nstatus: draft\n---\n# A\n",
		"proposal.md": "---\nid: 001-a\nproject: p\nstatus: open\nsource: lead\n---\n# A\n",
	} {
		if got, err := shownDoc(fromTemplate(t, template).Path); err != nil || got != want {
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
	for _, key := range left {
		if got := d.Get(key); got != "v-"+key {
			t.Errorf("Get(%q) = %q", key, got)
		}
	}

	empty := docWith(t, "---\nid: 001-a\nrisk:\nmodel: \"\"\n---\n# A\n")
	if got, _ := shownDoc(empty.Path); got != "---\nid: 001-a\n---\n# A\n" {
		t.Errorf("fields with no value show: %q", got)
	}
}

// With every section filled and every kind of record, crew show prints all that
// the file and the records say, less the comments, the empty sections and the
// bookkeeping.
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
		"## Report\n<!--\n\nTwo lines of guidance.\n-->\nFound it. <!-- aside -->\n\n## Log\n- x\n")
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
	today, err := taskWithRecords(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nid: 001-a\nkind: spike\n---\n" + strings.NewReplacer(
		guide, "",
		"<!--\n\nTwo lines of guidance.\n-->\n", "",
		" <!-- aside -->", "",
	).Replace(today[strings.Index(today, "# A\n"):])
	if got, err := shownTask(task.Path); err != nil || got != want {
		t.Errorf("shownTask =\n%s\nwant\n%s", got, want)
	}
}

// What's in a code block or a code span is shown as written, in the file and in
// a record, headings and all.
func TestShownTaskKeepsCode(t *testing.T) {
	const (
		span  = "Run `sed '/<!--/,/-->/d'` first.\n"
		block = "```md\n## Empty\n\n## Also empty\n<!-- Appended by the worker. -->\n```\n"
	)
	task := learnTask(t, "## Context\n"+span+"\n## Plan\n"+block+"\n## Log\n- x\n")
	for _, p := range []Payload{
		&Decided{Text: "Keep `<!-- this -->`.", Call: "user"},
		&CriterionEvidence{Criterion: 1, Commit: strings.Repeat("a", 40), Ran: true, Shows: block},
	} {
		add(t, task, Record{Payload: p})
	}
	got, err := shownTask(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## Context\n" + span, "## Plan\n" + block, "Keep `<!-- this -->`.", "Ran; recorded ", ":\n" + block} {
		if !strings.Contains(got, want) {
			t.Errorf("shownTask lacks %q:\n%s", want, got)
		}
	}
}
