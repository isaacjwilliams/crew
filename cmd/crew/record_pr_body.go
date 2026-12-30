package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// PRBody, a pr_body record, is the PR body its worker wrote. The driver records one as
// it leaves OpeningPR, from what its call returned, and records the new one a call
// returns for an open PR as the worker wrote it (driver_new_body.go). A later record
// replaces it.
// Each time crew writes it to the PR, it takes out Claude Code's line, puts the
// task's current risk tier in TierLine's place and begins the body with the
// attribution line. Unless the project follows its repo's own PR conventions, it also
// adds the commits no automated review has read (unreadIn), and the Evidence list from
// the evidence records, shortened where that wouldn't fit (EvidenceShortened).
type PRBody struct {
	Text string `json:"text"`
	// TierLine is the sentence crew wrote, which opens Text's Risk section with the
	// task's risk tier (Risk.PRLine). It's empty when the worker wrote the whole body.
	TierLine string `json:"tier_line,omitempty"`
}

func init() { registerPayload("pr_body", &PRBody{}) }

func (r Record) PRBody() *PRBody { p, _ := r.Payload.(*PRBody); return p }

func (b *PRBody) check() error {
	if strings.TrimSpace(b.Text) == "" {
		return errors.New("a pr_body record needs its text")
	}
	if b.TierLine != "" && !strings.HasPrefix(b.Text[riskSection(b.Text):], b.TierLine) {
		return errors.New("a pr_body record's Risk section has to open with its tier_line")
	}
	return nil
}

// workersPart is the body without the attribution line and without Claude Code's,
// since either may be in the recorded text. Where crew wrote the tier, it's now.
func (b *PRBody) workersPart(now Risk) string {
	text := unattributed(withoutClaudeCodeLine(b.Text))
	at := riskSection(text)
	if rest, crews := strings.CutPrefix(text[at:], b.TierLine); crews && b.TierLine != "" {
		return text[:at] + now.PRLine() + rest
	}
	return text
}

// replacedBy is text as the body that replaces b. Where crew wrote b's tier, crew's
// sentence is the one that opens text's Risk section, whichever tier it gives: the
// task's may have changed since text was written. TierLine is empty when none does.
func (b *PRBody) replacedBy(text string) *PRBody {
	next := &PRBody{Text: text}
	for _, tier := range append(slices.Clip(risks), "") {
		if b.TierLine != "" && strings.HasPrefix(text[riskSection(text):], tier.PRLine()) {
			next.TierLine = tier.PRLine()
		}
	}
	return next
}

// riskHeading heads the section of a PR body that opens with the task's tier.
const riskHeading = "## Risk"

// riskSection is where the words under a PR body's Risk heading start, or the end of
// text when it has none.
func riskSection(text string) int {
	at, inRisk := 0, false
	for l, fenced := range markdownLines(text) {
		if inRisk && strings.TrimSpace(l) != "" {
			return at
		}
		inRisk = inRisk || !fenced && isHeading(l, riskHeading)
		at += len(l) + 1
	}
	return len(text)
}

// prBodyRecord is the newest PR body recorded through crew, if there is one.
func prBodyRecord(records []Record) (Record, bool) {
	return newest(records, func(r Record) bool { return r.PRBody() != nil })
}

// prBody is the task's PR body as its reviewers are given it: all that a hand-over
// writes but the commits no review has read, so they read those as cold as the rest.
// It's false when no body is recorded.
func prBody(p *Project, t Task, records []Record) (string, bool) {
	return handOverBody(unreadWork{}, p, t, records)
}

// handOverBody is the task's whole PR body, as crew hand-over writes it, from the body
// on record and what unread tells of. It's false when no body is recorded.
func handOverBody(unread unreadWork, p *Project, t Task, records []Record) (string, bool) {
	r, ok := prBodyRecord(records)
	if !ok {
		return "", false
	}
	return r.PRBody().whole(unread, p, t, records), true
}

// whole is the body as crew writes it to the task's PR: the attribution line, then
// the body, then what unread tells of, if anything, and the Evidence list from the
// evidence records. A project that follows its repo's own PR conventions gets neither
// of those two, which would look foreign there.
func (b *PRBody) whole(unread unreadWork, p *Project, t Task, records []Record) string {
	// The recorded text may have the line already, as older crews' records do.
	// workersPart takes it off, so attributed adds the only one.
	body := b.workersPart(t.Risk())
	if !p.FollowsRepoPRConventions() { // as unreadPlaceFor says
		if unread.any() {
			body += "\n\n## " + unreadHeading + "\n\n" + unread.markdown()
		}
		body += "\n\n" + prEvidenceList(t, records)
	}
	return attributed(body)
}

// lengthWithoutEvidence is how many characters whole has with no item on its Evidence
// list, whose heading still counts.
func (b *PRBody) lengthWithoutEvidence(unread unreadWork, p *Project, t Task) int {
	return utf8.RuneCountInString(b.whole(unread, p, t, nil))
}

// A listedEvidence is one item of the PR's Evidence list: a criterion of the brief, and
// the evidence recorded for it.
type listedEvidence struct {
	number    int // the criterion's place in the brief, from 1
	criterion string
	record    Record
	shows     string // what the item says the check showed (shownOnPR)
}

// evidenceListed are the items of the PR's Evidence list, in the brief's order. A
// criterion with no evidence, or whose check failed, gets none: the PR never shows a
// failed check's output. Hand-over refuses a task with either, so only the reviewers'
// briefing can lack one.
func evidenceListed(t Task, records []Record) []listedEvidence {
	evidence := recordedEvidence(records)
	var listed []listedEvidence
	for i, criterion := range t.AcceptanceCriteria() {
		if r, ok := evidence[i+1]; ok && !r.Evidence().Failed {
			listed = append(listed, listedEvidence{i + 1, criterion, r, shownOnPR(records, r)})
		}
	}
	return listed
}

// prEvidenceList is the Evidence section crew hand-over writes at the end of a
// task's PR body: for each piece of evidence, an item with the criterion and the
// commit its check ran on, and what the check showed indented under it. A check that
// didn't run says so first. The PR is for the user's collaborators too, so the list
// names nothing of crew's.
func prEvidenceList(t Task, records []Record) string {
	var b strings.Builder
	b.WriteString(evidenceHeading + "\n")
	for _, item := range evidenceListed(t, records) {
		e, shows := item.record.Evidence(), item.shows
		marker := fmt.Sprintf("%d. ", item.number)
		fmt.Fprintf(&b, "\n%s%s (on %s)\n\n", marker, item.criterion, cut(e.Commit, 12))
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
