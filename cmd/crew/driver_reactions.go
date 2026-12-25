package main

import "github.com/isaacjwilliams/crew/cmd/crew/worker"

// reactPickedUp shows the user, on the PR, that the call about to run at p has
// picked up their comments: it reacts 👀 to each one the call answers. A
// reaction is a courtesy, so nothing waits on it: it returns at once and reacts
// while the call runs, and a reaction that fails is skipped. Each call reacts
// again, which changes nothing: a person has at most one 👀 on a comment.
func (d driver) reactPickedUp(p taskPlace) {
	if _, answers := p.step.(worker.Answering); !answers {
		return
	}
	project, err := d.loadProject(d.task.Project())
	if err != nil {
		return
	}
	comments, num := commentsInHand(p.records), d.task.PRNumber()
	// ghLogin keeps the login it finds on its Crew, and the driver goes on using
	// d's meanwhile, so this has a Crew of its own.
	own := &Crew{tools: d.tools, login: d.login}
	go func() {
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
	}()
}
