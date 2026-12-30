package main

// The new body a call's return gives the open PR (pr_body), when a comment or a finding
// asks for one or the step's work makes something in the old one untrue. Every step that
// can return one is told the same of it, has it checked the same, and puts it on record
// with its move (returned.leaves). The next hand-over writes it to the PR.

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// newPRBody is what a refusal calls the new body a return gives.
const newPRBody = "the PR's new body (pr_body)"

// prBodyTold gives a call that may return a new body for the PR the one it starts
// from, and what a new one has to keep.
func prBodyTold(t Task) (string, error) {
	if t.PR() == "" {
		return "The PR isn't open yet, so leave `pr_body` out: crew refuses one.", nil
	}
	rules, err := sharedPrompt("pr-body.md")
	if err != nil {
		return "", err
	}
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	body := "The PR has no body on record. Start a new one from the PR's own on GitHub, without the parts named at the end of this section."
	if r, ok := prBodyRecord(records); ok {
		body = "This is the PR's body on record, each line quoted with `> `. Start a new one from it, without the `> `:\n\n" + blockquote(r.PRBody().workersPart(t.Risk()))
	}
	return fillIn(rules, map[string]string{"BODY": body, "TASK": t.ID(), "MAX_LENGTH": strconv.Itoa(maxPRText)}), nil
}

// recordedPRBody is the body on record for the PR, an empty one when there's none.
func recordedPRBody(records []Record) *PRBody {
	if on, ok := prBodyRecord(records); ok {
		return on.PRBody()
	}
	return &PRBody{}
}

// checkNewBody checks text, the new body a return gives the PR. The PR has to be open,
// and the body has to change what's on record and be one crew takes (checkPRBody).
func (d driver) checkNewBody(records []Record, text string) error {
	if d.task.PR() == "" {
		return errors.New("it gives the PR a new body (pr_body), but the PR isn't open yet: the step that opens it writes one")
	}
	if strings.TrimSpace(text) == "" {
		return errors.New(newPRBody + " is blank: give the whole body, or leave it out")
	}
	on, tier := recordedPRBody(records), d.task.Risk()
	body := on.replacedBy(text)
	if on.workersPart(tier) == body.workersPart(tier) {
		return errors.New(newPRBody + " is the one already on record, so it fixes nothing: change it, or settle what it was for without one")
	}
	if on.TierLine != "" && body.TierLine == "" {
		return fmt.Errorf("%s leaves out crew's sentence on the task's risk tier: open its Risk section with %q", newPRBody, tier.PRLine())
	}
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return err
	}
	return p.checkPRBody(newPRBody, body, d.task)
}

// maxPRText is how many characters of a PR's body crew lets the part without evidence
// take: its text, and crew's own lines around it. The rest is the Evidence list's, so a
// new text never leaves the list on record too long. Projects that follow their repo's own
// PR conventions have no list, but the limit is theirs too: it's far more than a PR's text
// needs, and one limit is simpler than two.
const maxPRText = maxBodyLength / 4

// checkPRBody refuses a body for t's PR that's longer than maxPRText, or that has an
// Evidence section of its own. That would stay beside crew's list, and go stale as
// the evidence changes. Where the repo's conventions hold, crew adds no list, and
// the body is the worker's to shape. name is what the refusal calls the body.
func (p *Project) checkPRBody(name string, body *PRBody, t Task) error {
	var errs []error
	if !p.FollowsRepoPRConventions() && hasHeading(body.Text, evidenceHeading) {
		errs = append(errs, fmt.Errorf("%s has an %s section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence", name, evidenceHeading))
	}
	if length := body.lengthWithoutEvidence(unreadWork{}, p, t); length > maxPRText {
		errs = append(errs, fmt.Errorf("%s is %d characters long with crew's own lines, and crew takes %d: shorten it", name, length, maxPRText))
	}
	return errors.Join(errs...)
}
