package main

import "github.com/isaacjwilliams/crew/cmd/crew/worker"

// besideTheCall runs work in the background, and the call doesn't wait for it.
// Tests swap it, to know when the work is done.
var besideTheCall = func(work func()) { go work() }

// reactEyes shows the user, on the PR, that the call about to run at p has
// picked up their comments: it reacts 👀 to each one the call answers. It returns
// at once and reacts in the background. Nothing waits for a reaction, so one that
// fails is skipped, and any still to come when crew exits are lost. Each call
// reacts again, which changes nothing: a person has at most one 👀 on a comment.
func (d driver) reactEyes(p taskPlace) {
	if _, answers := p.step.(worker.Answering); !answers {
		return
	}
	project, err := d.loadProject(d.task.Project())
	if err != nil {
		return
	}
	comments, num := commentsInHand(p.records), d.task.PRNumber()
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
			if err == nil && found.whose(me) == "me" {
				project.addReaction(found, reactionContent["eyes"])
			}
		}
	})
}
