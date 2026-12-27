package main

// How the driver posts Answering's replies on the task's PR
// (plans/worker-state-machine.md, "Stops partway").

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// postReplies posts each of r's replies that isn't on the task's PR yet, once
// origin has the branch's commits. It does nothing when there are none, as for a
// task without a PR, or in a project whose REPLY_TO_THREADS is off. A reply that has
// to wait holds up none after it, and the next driver posts it.
func (d driver) postReplies(r worker.Answered) error {
	if len(r.Replies) == 0 {
		return nil
	}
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
	for _, reply := range r.Replies {
		if _, there := onPR.replyTo(reply.Comment); !there {
			errs = append(errs, d.postReply(onPR, reply.Comment, answerText(r, reply.Comment, d.onOrigin)))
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
		comments, err := d.ghList(endpoint)
		if err != nil {
			return prComments{}, err
		}
		for _, cm := range comments {
			onPR.byKey[commentKey(kind, cm.ID.String())] = prComment{cm, kind}
		}
	}
	return onPR, nil
}

// madeAt is when the comment was made, as GitHub has it. A review is made once it's
// submitted. An inline comment is made when it's drafted, even in a review submitted
// later, since what it says goes on what its author could see then.
func (cm prComment) madeAt() time.Time {
	at, _ := time.Parse(time.RFC3339, cmp.Or(cm.SubmittedAt, cm.CreatedAt))
	return at
}

// replyTo is crew's reply to the comment with this key, and whether it's on the PR.
func (onPR prComments) replyTo(key string) (reply prComment, there bool) {
	for _, cm := range onPR.byKey {
		if cm.whose(onPR.me) == "me" && strings.Contains(cm.Body, replyTag(key)) {
			return cm, true
		}
	}
	return prComment{}, false
}

// replyTag marks crew's reply to the comment with this key. It's hidden, and
// it's how a later driver finds the reply on the PR.
func replyTag(key string) string { return "<!-- crew reply: " + key + " -->" }

// postReply posts text, the answer to the comment with this key, where the comment is:
// in an inline comment's thread, or in the PR's conversation. It quotes the comment,
// since a thread can hold several.
// It gives up on a reply GitHub will never take, and says so in drive.log. Any
// other failure is a wait.
func (d driver) postReply(onPR prComments, key, text string) error {
	giveUp := func(why string) error {
		d.note("crew gave up on posting the reply to "+key, why)
		return nil
	}
	cm, there := onPR.byKey[key]
	if !there {
		return giveUp("the comment is no longer on the PR")
	}
	endpoint := d.conversation()
	if cm.kind == inlineComment {
		// Once the comment that opened the thread is deleted, GitHub has nothing to
		// take the reply under, so it goes in the conversation.
		root := cm.threadRoot()
		if _, there := onPR.byKey[commentKey(inlineComment, root)]; there {
			endpoint = "repos/{owner}/{repo}/pulls/" + d.task.PRNumber() + "/comments/" + root + "/replies"
		}
	}
	body := commentBody(cm.linkedQuote(cm.kind)+"\n\n"+text, replyTag(key))
	never, err := d.postComment(endpoint, "", body)
	if never != "" {
		return giveUp(never)
	}
	return err
}

// conversation is the endpoint of the PR's conversation comments.
func (d driver) conversation() string {
	return "repos/{owner}/{repo}/issues/" + d.task.PRNumber() + "/comments"
}

// readConversation reads the PR's conversation comments, and the GitHub account
// crew posts from.
func (d driver) readConversation() (comments []ghComment, me string, err error) {
	if me, err = d.gh("api", "user", "--jq", ".login"); err != nil {
		return nil, "", err
	}
	comments, err = d.ghList(d.conversation())
	return comments, me, err
}

// postComment posts body at endpoint. With a commentID, it has that comment of the
// conversation say body instead. never is why GitHub will never take it.
// Any other failure is a wait, which is why this isn't postOrEditComment.
func (d driver) postComment(endpoint, commentID, body string) (never string, err error) {
	args := []string{"api", "--silent", endpoint}
	if commentID != "" {
		args = []string{"api", "--silent", "--method", "PATCH", "repos/{owner}/{repo}/issues/comments/" + commentID}
	}
	if _, err = d.ghWithStdin(body, append(args, "-F", "body=@-")...); err == nil {
		return "", nil
	}
	if never = neverTaken(body, err); never != "" {
		return never, nil
	}
	return "", err
}

// onOrigin are those of commits that origin's branch holds. It lacks one when
// the branch was rebased while the reply waited, say.
func (d driver) onOrigin(commits []worker.Commit) []worker.Commit {
	var held []worker.Commit
	for _, commit := range commits {
		if d.originHolds(string(commit)) {
			held = append(held, commit)
		}
	}
	return held
}

// changedIn is the line under a reply that names the commits that settled its
// comment, empty when there are none.
func changedIn(commits []worker.Commit) string {
	if len(commits) == 0 {
		return ""
	}
	var shas []string
	for _, commit := range commits {
		shas = append(shas, string(commit))
	}
	return "\n\nChanged in " + strings.Join(shas, ", ") + "."
}

// maxBodyLength is how many characters GitHub takes in the body of a comment or a PR.
const maxBodyLength = 65536

// tooLong says how long body is when that's more than GitHub takes, and is empty
// otherwise.
func tooLong(body string) string {
	if length := utf8.RuneCountInString(body); length > maxBodyLength {
		return fmt.Sprintf("%d characters long, and GitHub takes %d", length, maxBodyLength)
	}
	return ""
}

// neverTaken is why GitHub will never take the comment body, which it refused
// with refusal. It's empty when GitHub may take it later, or crew can't tell.
func neverTaken(body string, refusal error) string {
	said := refusal.Error()
	if long := tooLong(body); long != "" && strings.Contains(said, "(HTTP 422)") {
		return "it's " + long
	}
	// GitHub answers 403 to a token that can't post, and to too many requests,
	// too. Only its words tell a locked conversation from those.
	if strings.Contains(said, "(HTTP 403)") && strings.Contains(said, "issue is locked") {
		return "the PR's conversation is locked"
	}
	return ""
}
