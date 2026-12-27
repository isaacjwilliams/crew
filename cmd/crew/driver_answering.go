package main

// What the driver does with a call of Answering, the step that works through the
// user's comments in a review round.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// commentsInHand are the comments Answering has to address, oldest round first.
func commentsInHand(records []Record) []UserComment {
	var comments []UserComment
	for _, r := range roundsInHand(records, worker.Answering{}) {
		comments = append(comments, r.Comments...)
	}
	return comments
}

// commentsToAnswer are the comments in hand that are on GitHub, so each gets a
// reaction and a reply. The user's words a lead passed on get neither.
func commentsToAnswer(records []Record) []UserComment {
	return slices.DeleteFunc(commentsInHand(records), func(cm UserComment) bool { return cm.Kind == passedOn })
}

// commentsTold lists the comments Answering's call has to address, each as its round
// lists it in the task file. One that needs a reply comes after its key, which the
// reply names. There are none when the lead's own notes are all the round holds: the
// call is told those as it is any note (notesTold).
func commentsTold(t Task) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	var told []string
	for _, cm := range commentsInHand(records) {
		name := "`" + cm.key() + "`: "
		if cm.Kind == passedOn {
			name = ""
		}
		told = append(told, strings.TrimRight("- "+name+cm.item()+"\n"+quoted(cm.Text), "\n"))
	}
	if len(told) == 0 {
		return "None.", nil
	}
	return strings.Join(told, "\n"), nil
}

// answersByComment is what Answering's calls said was done about each comment, or
// why nothing was, with the commits that settled it, by the comment's key. It
// reads the returns crew took, which are on record before the move they lead to,
// and before any reply is posted.
func answersByComment(records []Record) map[string]string {
	answers := map[string]string{}
	for _, taken := range answersTaken(records) {
		for _, reply := range taken.Replies {
			answers[reply.Comment] = answerText(taken.Answered, reply.Comment, asReturned)
		}
		if taken.Split != nil { // the words a lead passed on may ask for it, and get no reply
			answers[taken.Split.Comment] = answerText(taken.Answered, taken.Split.Comment, asReturned)
		}
	}
	return answers
}

// An answersReturn is what a call of Answering returned, and the record of the call's
// end that holds it.
type answersReturn struct {
	worker.Answered
	end Record
}

// answersTaken are the returns of Answering's calls that crew took, oldest first,
// less those that asked a question.
func answersTaken(records []Record) []answersReturn {
	var taken []answersReturn
	calls := callsOfStep(records, worker.Answering{})
	for _, r := range inOrder(records) {
		ended := r.CallEnded()
		if ended == nil || !calls[ended.Call] || ended.Outcome != callReturned {
			continue
		}
		// crew parsed the result before it took the return. It's nil for a question.
		if ret, err := worker.ParseReturn[worker.Answered](ended.Result); err == nil && ret.Result != nil {
			taken = append(taken, answersReturn{*ret.Result, r})
		}
	}
	return taken
}

// answerText is what r answers the comment with this key: its reply, with the commits
// that settled the comment, and the pieces r proposes when that comment asked for them.
// named picks which of its commits it may name.
func answerText(r worker.Answered, comment string, named func([]worker.Commit) []worker.Commit) string {
	var text []string
	for _, reply := range r.Replies {
		if reply.Comment == comment {
			text = append(text, reply.Text+changedIn(named(reply.Commits)))
		}
	}
	if r.Split != nil && r.Split.Comment == comment {
		text = append(text, proposalText(r.Split.SplitPlan, named))
	}
	return strings.Join(text, "\n\n")
}

// asReturned names every commit a return does, for text no one follows to origin.
func asReturned(commits []worker.Commit) []worker.Commit { return commits }

// findingsWaiting lists the defects that wait on the user, for Answering's call to
// tell whether a comment decides one. Each has all the findings that a decision on it
// goes on (userDecisions), oldest first and the later ones under the first, so the
// last says how the defect stands.
func findingsWaiting(t Task) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	var told []string
	for _, history := range defectHistories(wholeReviews(records)) {
		if !history.awaitsUser() {
			continue
		}
		indent := ""
		for _, f := range history.decidable() {
			told = append(told, fmt.Sprintf("%s- `%s` %s: %s", indent, f.name(), f.Finding().Title, f.outcome.Outcome().sentence()))
			indent = "  "
		}
	}
	if len(told) == 0 {
		return "None.", nil
	}
	return strings.Join(told, "\n"), nil
}

// userDecisions are the records of the decisions a return gives or takes back. Each
// goes on every finding of the defect that a decision can be on, so they all stand
// alike, whichever the return names. It fails with every reason to refuse one. The
// move asks again, so no reason may rest on the decisions on record: crew user-decided
// can change those while the replies wait on GitHub. checkTakenBack has the one
// that does.
func userDecisions(t Task, records []Record, decided []worker.Decided) ([]Payload, error) {
	var payloads []Payload
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	reviews := wholeReviews(records)
	decidedAs := map[string]string{} // a finding's ID → the finding by which the return decides its defect
	for _, d := range decided {
		named, err := findingRecord(t, reviews, d.Finding)
		if err != nil {
			refuse("it decides a finding crew can't find: %w", err)
			continue
		}
		switch {
		case named.outcome == nil:
			refuse("it decides finding %s, which has no outcome recorded", d.Finding)
			continue
		case !named.decidable():
			refuse("it decides finding %s, which was wholly fixed: %s", d.Finding, named.outcome.Outcome().sentence())
			continue
		case decidedAs[named.ID] != "":
			refuse("it decides one defect twice, as finding %s and as finding %s", decidedAs[named.ID], d.Finding)
			continue
		}
		decision := oneLine(d.Decision)
		findings := historyOfDefect(reviews, named.ID).decidable()
		switch { // a refused entry still counts below, so a second one for the defect is refused too
		case d.Undone && decision != "":
			refuse("it both decides finding %s and takes its decision back (undone)", d.Finding)
		case !d.Undone && decision == "":
			refuse("its decision on finding %s is empty (decision)", d.Finding)
		}
		for _, f := range findings {
			decidedAs[f.ID] = d.Finding
			payloads = append(payloads, &UserDecided{Finding: f.ID, Decision: decision, Undone: d.Undone})
		}
	}
	return payloads, errors.Join(errs...)
}

// checkTakenBack fails when a return takes back the decision on a defect that has
// none: it may have named the wrong finding, and the mistaken decision would stand.
// It leaves a finding that can't be decided to userDecisions.
func checkTakenBack(t Task, records []Record, decided []worker.Decided) error {
	var errs []error
	reviews := wholeReviews(records)
	for _, d := range decided {
		named, err := findingRecord(t, reviews, d.Finding)
		if !d.Undone || err != nil || !named.decidable() {
			continue
		}
		hasDecision := func(f recordedFinding) bool { return f.decided != nil }
		if !slices.ContainsFunc(historyOfDefect(reviews, named.ID).decidable(), hasDecision) {
			errs = append(errs, fmt.Errorf("it takes back the decision on finding %s, which has none", d.Finding))
		}
	}
	return errors.Join(errs...)
}

// checkAnswered checks that a return replies once to each comment to answer, and
// to no other, and that crew can record each decision it gives. Whether a reply is
// right is the agent's to say. checkSplitAnswers has the checks of a split.
func checkAnswered(d driver, records []Record, r worker.Answered) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	comments := commentsToAnswer(records)
	replied := map[string]bool{} // each comment to answer, by key, and whether it has a reply yet
	for _, cm := range comments {
		replied[cm.key()] = false
	}
	for _, reply := range r.Replies {
		already, toAnswer := replied[reply.Comment]
		if !toAnswer {
			refuse("it replies to %q, which isn't the name of a comment that needs a reply", reply.Comment)
			continue
		}
		if already {
			refuse("it replies to %s more than once", reply.Comment)
			continue
		}
		replied[reply.Comment] = true
		if strings.TrimSpace(reply.Text) == "" {
			refuse("its reply to %s is empty (text)", reply.Comment)
		}
	}
	for _, cm := range comments {
		if !replied[cm.key()] {
			refuse("it has no reply to %s", cm.key())
		}
	}
	_, err := userDecisions(d.task, records, r.Decided)
	errs = append(errs, err, checkTakenBack(d.task, records, r.Decided), checkSplitAnswers(d, records, r))
	return errors.Join(errs...)
}
