package main

// What the driver does with a call of Answering, the step that works through the
// user's comments in a review round.

import (
	"errors"
	"fmt"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// commentsInHand are the comments Answering has to answer, oldest round first.
func commentsInHand(records []Record) []UserComment {
	var comments []UserComment
	for _, r := range roundsInHand(records, worker.Answering{}) {
		comments = append(comments, r.Comments...)
	}
	return comments
}

// commentsTold lists the comments Answering's call has to answer, as their
// rounds list them in the task file. It fails for a note the lead passed on,
// which isn't on GitHub: crew has no way to answer one yet. The task then stays
// in Answering, as it does in any step crew can't run yet.
func commentsTold(t Task) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	var told []string
	for _, cm := range commentsInHand(records) {
		if cm.Kind == leadNote {
			return "", fail("crew can't run %s's step %s yet for a round that holds a note the lead passed on", t.ID(), worker.Answering{}.Name())
		}
		told = append(told, strings.TrimRight("- "+cm.item()+"\n"+quoted(cm.Text), "\n"))
	}
	return strings.Join(told, "\n"), nil
}

// checkAnswered checks that a return replies once to each comment in hand, and
// to no other. Whether a reply is right is the agent's to say. It refuses the
// fields crew does nothing with yet, so what the user asked for isn't lost there.
func checkAnswered(_ driver, records []Record, r worker.Answered) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	comments := commentsInHand(records)
	replied := map[string]bool{} // each comment in hand, by ID, and whether it has a reply yet
	for _, cm := range comments {
		replied[cm.ID] = false
	}
	for _, reply := range r.Replies {
		id := reply.Comment
		already, inHand := replied[id]
		if !inHand {
			refuse("it replies to %q, which isn't the ID of a comment this step was given", id)
			continue
		}
		if already {
			refuse("it replies to comment %s more than once", id)
			continue
		}
		replied[id] = true
		if strings.TrimSpace(reply.Text) == "" {
			refuse("its reply to comment %s is empty (text)", id)
		}
	}
	for _, cm := range comments {
		if !replied[cm.ID] {
			refuse("it has no reply to %s", cm.shownName())
		}
	}
	if len(r.Decided) > 0 {
		refuse("it sets decided, which crew does nothing with yet. Record the user's decision with crew user-decided, and leave decided out")
	}
	if r.Split != nil || r.SplitChosen {
		refuse("it sets split or split_chosen, which crew does nothing with yet. Return a question about the split instead")
	}
	return errors.Join(errs...)
}
