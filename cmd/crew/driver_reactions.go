package main

import (
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// besideTheCall runs work in the background, and the call doesn't wait for it.
// Tests swap it, to know when the work is done.
var besideTheCall = func(work func()) { go work() }

// react shows the user, on the PR, what the call about to run at p does with their
// comments: 👀 on each one it answers, and 👀 then 🚀 on each one that asked for the
// review it's part of. It returns at once and reacts in the background. Nothing
// waits for a reaction, so one that fails is skipped, and any still to come when
// crew exits are lost. Each call reacts again, which changes nothing: a person has
// at most one of each on a comment.
func (d driver) react(p taskPlace) {
	var comments []UserComment
	var reactions []string
	switch p.step.(type) {
	case worker.Answering:
		comments, reactions = commentsInHand(p.records), []string{"eyes"}
	case worker.Reviewing:
		comments, reactions = requestsInHand(p.records), []string{"eyes", "rocket"}
	}
	if len(comments) == 0 {
		return
	}
	project, err := d.loadProject(d.task.Project())
	if err != nil {
		return
	}
	num := d.task.PRNumber()
	// ghLogin keeps the login it finds on its Crew. The driver goes on using d's
	// meanwhile, so the background work gets a Crew of its own.
	own := &Crew{tools: d.tools, login: d.login}
	besideTheCall(func() {
		me, err := own.ghLogin()
		if err != nil {
			return
		}
		for _, cm := range comments {
			found, err := project.commentOfKind(cm.Kind, num, cm.ID)
			if err != nil || found.whose(me) != "me" {
				continue
			}
			for _, reaction := range reactions {
				project.addReaction(found, reactionContent[reaction])
			}
		}
	})
}

// requestsInHand are the PR comments that asked for the newest pass the user asked
// for, oldest round first. A crew review has no comment.
func requestsInHand(records []Record) []UserComment {
	var comments []UserComment
	for _, r := range roundsInHand(records, worker.Reviewing{}) {
		for _, source := range r.ReviewRequests {
			if id, onPR := strings.CutPrefix(source, commentKey(convoComment, "")); onPR {
				comments = append(comments, UserComment{Kind: convoComment, ID: id})
			}
		}
	}
	return comments
}
