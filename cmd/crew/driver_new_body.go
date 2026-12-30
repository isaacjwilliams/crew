package main

// The new body a call's return gives the open PR (pr_body), when a comment or a finding
// asks for one or the step's work makes something in the old one untrue. Every step that
// can return one is told the same of it, has it checked the same, and puts it on record
// with its move (returned.leaves). The next hand-over writes it to the PR.

import (
	"errors"
	"fmt"
	"slices"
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
	return fillIn(rules, map[string]string{"BODY": body, "TASK": t.ID(), "MAX_LENGTH": strconv.Itoa(maxBodyLength)}), nil
}

// recordedPRBody is the body on record for the PR, an empty one when there's none.
func recordedPRBody(records []Record) *PRBody {
	if on, ok := prBodyRecord(records); ok {
		return on.PRBody()
	}
	return &PRBody{}
}

// checkNewBody checks text, the new body a return gives the PR. The PR has to be open,
// and the body has to change what's on record and have no Evidence section of its own
// (checkPRBody).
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
	return p.checkPRBody(newPRBody, text)
}

// checkPRBody refuses text as the body of one of the project's PRs when it has an
// Evidence section of its own. That would stay beside crew's list, and go stale as
// the evidence changes. Where the repo's conventions hold, crew adds no list, and
// the body is the worker's to shape. name is what the refusal calls the text.
func (p *Project) checkPRBody(name, text string) error {
	if p.FollowsRepoPRConventions() {
		return nil
	}
	if hasHeading(text, evidenceHeading) {
		return fmt.Errorf("%s has an %s section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence", name, evidenceHeading)
	}
	return nil
}

// checkNewBodyFits checks that GitHub would take the PR's body as the next hand-over would
// write it from got, the return of the call that ended. It goes by what the return puts on
// record, its evidence say, so got has to have passed every other check.
func (d driver) checkNewBodyFits(records []Record, ended CallEnded, got returned) error {
	move, results, err := got.leaves(d)("")
	if err != nil {
		return err
	}
	stepped, err := steppedTo(move, ended.Head)
	if err != nil {
		return err
	}
	records = slices.Clip(records)
	// In the order driver.leave records them.
	for _, payload := range slices.Concat([]Payload{&ended}, results, []Payload{stepped}) {
		r := newRecord(byCrewDrive, records)
		r.Payload = payload
		records = append(records, r)
	}
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return err
	}
	var starts []string
	if got.onto != "" { // recordResolved records it only once the return is taken
		starts = append(starts, d.branches(p.Name).startFrom(d.task, string(got.onto), p.Repo()))
	}
	unread, err := unreadIn(d.task, records, starts...)
	if err != nil {
		return err
	}
	return checkBodyFits(newPRBody, recordedPRBody(records), unread, p, d.task, records)
}

// checkBodyFits refuses body, which a call returned and the refusal calls name, when GitHub
// wouldn't take what crew makes of it. No later try would put that right.
func checkBodyFits(name string, body *PRBody, unread unreadWork, p *Project, t Task, records []Record) error {
	if long := tooLong(body.whole(unread, p, t, records)); long != "" {
		return fmt.Errorf("with what crew adds to it, %s makes a body %s: shorten it, or ask a question when the recorded evidence leaves it too little room", name, long)
	}
	return nil
}
