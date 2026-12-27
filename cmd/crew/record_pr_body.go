package main

import (
	"errors"
	"fmt"
	"strings"
)

// PRBody, a pr_body record, is the PR body its worker wrote. crew pr-body records
// the one in the file it's given, and the driver records the one a call of
// AddressingReview returns, each as the worker wrote it. The driver also records one
// as it leaves OpeningPR, from what its call returned. A later record replaces it.
// Each time crew writes it to the PR, it takes out Claude Code's line, puts the
// task's current risk tier in TierLine's place, adds the Evidence list from the
// evidence records (unless the project follows its repo's own PR conventions) and
// begins the body with the attribution line.
type PRBody struct {
	Text string `json:"text"`
	// TierLine is the sentence in Text that crew wrote, which gives the task's risk
	// tier (Risk.PRLine). It's empty when the worker wrote the whole body.
	TierLine string `json:"tier_line,omitempty"`
}

func init() { registerPayload("pr_body", &PRBody{}) }

func (r Record) PRBody() *PRBody { p, _ := r.Payload.(*PRBody); return p }

func (b *PRBody) check() error {
	if strings.TrimSpace(b.Text) == "" {
		return errors.New("a pr_body record needs its text")
	}
	if !strings.Contains(b.Text, b.TierLine) {
		return errors.New("a pr_body record's text has to hold its tier_line")
	}
	return nil
}

// workersPart is the body without the attribution line and without Claude Code's,
// since either may be in the recorded text. Where crew wrote the tier, it's now.
func (b *PRBody) workersPart(now Risk) string {
	text := unattributed(withoutClaudeCodeLine(b.Text))
	if b.TierLine != "" {
		text = strings.ReplaceAll(text, b.TierLine, now.PRLine())
	}
	return text
}

// replacedBy is text as the body that replaces b. Where crew wrote b's tier, text
// has to hold it too, as it's now.
func (b *PRBody) replacedBy(text string, now Risk) *PRBody {
	next := &PRBody{Text: text}
	if b.TierLine != "" {
		next.TierLine = now.PRLine()
	}
	return next
}

// prBodyRecord is the newest PR body recorded through crew, if there is one.
func prBodyRecord(records []Record) (Record, bool) {
	return newest(records, func(r Record) bool { return r.PRBody() != nil })
}

// prBody is the task's whole PR body, as crew hand-over writes it, from the body on
// record. It's false when no body is recorded.
func prBody(p *Project, t Task, records []Record) (string, bool) {
	r, ok := prBodyRecord(records)
	if !ok {
		return "", false
	}
	return r.PRBody().whole(p, t, records), true
}

// whole is the body as crew writes it to the task's PR: the attribution line, then
// the body, then the Evidence list from the evidence records. A project that follows
// its repo's own PR conventions gets no list, which would look foreign there.
func (b *PRBody) whole(p *Project, t Task, records []Record) string {
	// The worker may record the same file again, which then has the line
	// already. workersPart takes it off, so attributed adds the only one.
	body := b.workersPart(t.Risk())
	if !p.FollowsRepoPRConventions() {
		body += "\n\n" + prEvidenceList(t, records)
	}
	return attributed(body)
}

// prEvidenceList is the Evidence section crew hand-over writes at the end of a
// task's PR body: for each acceptance criterion, in order, an item with the
// criterion and the commit its newest evidence record names, and what that
// record shows indented under it. A check that didn't run says so first. A
// criterion with no evidence, or whose check failed, gets no item: the PR never
// shows a failed check's output. Hand-over refuses a task with either, so only
// the reviewers' briefing can lack one. The PR is for the user's collaborators
// too, so the list names nothing of crew's.
func prEvidenceList(t Task, records []Record) string {
	evidence := recordedEvidence(records)
	var b strings.Builder
	b.WriteString(evidenceHeading + "\n")
	for i, criterion := range t.AcceptanceCriteria() {
		r, ok := evidence[i+1]
		if !ok || r.Evidence().Failed {
			continue
		}
		e := r.Evidence()
		marker := fmt.Sprintf("%d. ", i+1)
		fmt.Fprintf(&b, "\n%s%s (on %s)\n\n", marker, criterion, cut(e.Commit, 12))
		shows := e.Shows
		if !e.Ran {
			shows = "Not run here: for the reviewer to check.\n\n" + shows
		}
		// Indented to the item's text, so a fence or a heading in it stays in
		// the item.
		indent := strings.Repeat(" ", len(marker))
		for _, l := range strings.Split(strings.TrimRight(shows, "\n"), "\n") {
			if strings.TrimSpace(l) != "" {
				l = indent + l
			}
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}
