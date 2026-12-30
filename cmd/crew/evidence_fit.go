package main

// Whether the Evidence list fits the body of a task's PR. GatheringEvidence refuses a
// return that would make it too long, so evidence is kept short by the call that ran the
// checks. Before crew opens the PR or hands the task over, it measures the list again,
// and a list that's too long by then sends the task back to GatheringEvidence.

import (
	"fmt"
	"unicode/utf8"
)

// moveEvidenceTooLong goes back to the evidence step from a PR whose body has no room
// for the list.
const moveEvidenceTooLong = "EvidenceTooLong"

// An evidenceFit is how long the Evidence list is in a PR's body, and how much room the
// body has for it, in characters.
type evidenceFit struct {
	length, room int
	// overShare are the criteria whose items take more than an equal share of the room.
	// A list that's too long has at least one, and with each cut to its share, it fits.
	overShare []int
	share     int
}

func (f evidenceFit) tooLong() bool { return f.length > f.room }

// why is what crew says of a list that's too long.
func (f evidenceFit) why() string {
	return fmt.Sprintf("the PR's Evidence list is %d characters long, %d more than its body has room for. An equal share of the room is %d for each criterion, and these take more: %s",
		f.length, f.length-f.room, f.share, numberList(f.overShare))
}

// evidenceFitIn is how the Evidence list of t's PR fits a body that also tells of
// unread. The PR's text always counts as maxPRText at least, so a new text never makes
// a list that fitted too long. Nor does the first text, which isn't on record until the
// PR opens.
func evidenceFitIn(p *Project, t Task, records []Record, unread unreadWork) evidenceFit {
	if p.FollowsRepoPRConventions() || t.PR() == "" && t.Get("pr_mode") == "none" {
		return evidenceFit{} // no PR of the task's has a list
	}
	body := recordedPRBody(records)
	text := body.lengthWithoutEvidence(unreadWork{}, p, t)
	unreadLength := body.lengthWithoutEvidence(unread, p, t) - text
	fit := evidenceFit{room: max(0, maxBodyLength-max(maxPRText, text)-unreadLength)}
	items := evidenceItems(t, records)
	for _, item := range items {
		fit.length += utf8.RuneCountInString(item.text)
	}
	if !fit.tooLong() {
		return fit
	}
	fit.share = fit.room / len(items)
	for _, item := range items {
		if utf8.RuneCountInString(item.text) > fit.share {
			fit.overShare = append(fit.overShare, item.criterion)
		}
	}
	return fit
}

// evidenceFitNow is evidenceFitIn for the task as records have it and its branch as it is
// here.
func evidenceFitNow(p *Project, t Task, records []Record) (evidenceFit, error) {
	unread, err := unreadIn(t, records)
	if err != nil {
		return evidenceFit{}, err
	}
	return evidenceFitIn(p, t, records, unread), nil
}
