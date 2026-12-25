package main

// How the driver posts Answering's replies on the task's PR
// (plans/worker-state-machine.md, "Stops partway").

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// postReplies posts each of the replies that isn't on the task's PR yet, once
// origin has the branch's commits. It does nothing in a project whose
// REPLY_TO_THREADS is off. A reply that has to wait holds up none after it, and
// the next driver posts it.
func (d driver) postReplies(replies []worker.Reply) error {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	if p.Settings["REPLY_TO_THREADS"] != "yes" {
		return nil
	}
	if err := d.branchOnOrigin(); err != nil {
		return err
	}
	onPR, err := d.readPRComments()
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range replies {
		if !onPR.holdsReplyTo(r.Comment) {
			errs = append(errs, d.postReply(onPR, r))
		}
	}
	return errors.Join(errs...)
}

// prComments are a PR's reviews, inline comments and conversation comments.
type prComments struct {
	byKey map[string]prComment // by UserComment.key, which a reply names its comment with
	me    string               // the GitHub account crew posts from
}

// A prComment is a comment on a PR, with its kind.
type prComment struct {
	ghComment
	kind commentKind
}

// readPRComments reads every comment on the task's PR.
func (d driver) readPRComments() (prComments, error) {
	me, err := d.gh("api", "user", "--jq", ".login")
	if err != nil {
		return prComments{}, err
	}
	onPR := prComments{map[string]prComment{}, me}
	num := d.task.PRNumber()
	for kind, endpoint := range map[commentKind]string{
		reviewSummary: "repos/{owner}/{repo}/pulls/" + num + "/reviews",
		inlineComment: "repos/{owner}/{repo}/pulls/" + num + "/comments",
		convoComment:  "repos/{owner}/{repo}/issues/" + num + "/comments",
	} {
		out, err := d.gh("api", endpoint, "--paginate", "--jq", ".[]")
		if err != nil {
			return prComments{}, err
		}
		comments, err := commentsIn(endpoint, []byte(out))
		if err != nil {
			return prComments{}, err
		}
		for _, cm := range comments {
			onPR.byKey[cm.roundComment(kind).key()] = prComment{cm, kind}
		}
	}
	return onPR, nil
}

// holdsReplyTo says whether crew's reply to the comment with this key is on the
// PR.
func (onPR prComments) holdsReplyTo(key string) bool {
	for _, cm := range onPR.byKey {
		if cm.whose(onPR.me) == "me" && strings.Contains(cm.Body, replyTag(key)) {
			return true
		}
	}
	return false
}

// replyTag marks crew's reply to the comment with this key. It's hidden, and
// it's how a later driver finds the reply on the PR.
func replyTag(key string) string { return "<!-- crew reply: " + key + " -->" }

// postReply posts r where its comment is: in an inline comment's thread, or in
// the PR's conversation. It quotes the comment, since a thread can hold several.
// It gives up on a reply GitHub will never take, and says so in drive.log. Any
// other failure is a wait.
func (d driver) postReply(onPR prComments, r worker.Reply) error {
	giveUp := func(why string) error {
		d.noteUndone("crew gave up on posting the reply to "+r.Comment, errors.New(why))
		return nil
	}
	cm, there := onPR.byKey[r.Comment]
	if !there {
		return giveUp("the comment is no longer on the PR")
	}
	num := d.task.PRNumber()
	endpoint := "repos/{owner}/{repo}/issues/" + num + "/comments"
	if cm.kind == inlineComment {
		// Once the comment that opened the thread is deleted, GitHub has nothing to
		// take the reply under, so it goes in the conversation.
		root := UserComment{Kind: inlineComment, ID: cm.threadRoot()}
		if _, there := onPR.byKey[root.key()]; there {
			endpoint = "repos/{owner}/{repo}/pulls/" + num + "/comments/" + root.ID + "/replies"
		}
	}
	text := cm.linkedQuote(cm.kind) + "\n\n" + r.Text + d.changedIn(r.Commits)
	body := commentBody(text, replyTag(r.Comment))
	_, err := d.ghGiven(body, "api", "--silent", endpoint, "-F", "body=@-")
	if err == nil {
		return nil
	}
	if why := d.neverTaken(body, err); why != "" {
		return giveUp(why)
	}
	return err
}

// changedIn is the line under a reply that names the commits that settled its
// comment, empty when there are none. It leaves out a commit that origin's
// branch doesn't hold, as when the branch was rebased while the reply waited.
func (d driver) changedIn(commits []worker.Commit) string {
	var held []string
	for _, commit := range commits {
		if d.originHolds(string(commit)) {
			held = append(held, string(commit))
		}
	}
	if len(held) == 0 {
		return ""
	}
	return "\n\nChanged in " + strings.Join(held, ", ") + "."
}

// maxCommentLength is how many characters GitHub takes in a comment.
const maxCommentLength = 65536

// neverTaken is why GitHub will never take the comment body, which it refused
// with refusal. It's empty when GitHub may take it later, or crew can't tell.
func (d driver) neverTaken(body string, refusal error) string {
	said := refusal.Error()
	if length := utf8.RuneCountInString(body); strings.Contains(said, "(HTTP 422)") && length > maxCommentLength {
		return fmt.Sprintf("it's %d characters long, and GitHub takes %d", length, maxCommentLength)
	}
	// GitHub answers 403 to an account that has made too many requests too.
	if strings.Contains(said, "(HTTP 403)") && !strings.Contains(said, "rate limit") {
		locked, err := d.gh("api", "repos/{owner}/{repo}/issues/"+d.task.PRNumber(), "--jq", ".locked")
		if err == nil && locked == "true" {
			return "the PR's conversation is locked"
		}
	}
	return ""
}
