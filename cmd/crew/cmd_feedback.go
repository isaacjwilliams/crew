package main

// PR comments: crew feedback reads them into the task, crew review asks for
// another automated review as a review round of its own, crew reply answers
// comments, crew react marks the ones a worker picked up or is acting on, and
// crew review-summary posts the summary of automated review.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// replyMarker tags the replies workers post, so crew feedback doesn't read them
// back as new feedback (they're posted under the user's own account).
const replyMarker = "<!-- crew -->"

// commentsLag is how long after its time a comment may still be missing from
// GitHub's list. A read reaches that far back before feedback_since, for what the
// read that moved it left out.
const commentsLag = 5 * time.Minute

// ghLogin is the GitHub login crew acts for.
func (c *Crew) ghLogin() (string, error) {
	if c.login == "" {
		out, err := c.tools.output(exec.Command("gh", "api", "user", "--jq", ".login"), ghLoginLimit)
		if err != nil || strings.TrimSpace(string(out)) == "" {
			return "", fail("gh can't sign in to GitHub: it's out of reach, or gh needs 'gh auth login'")
		}
		c.login = strings.TrimSpace(string(out))
	}
	return c.login, nil
}

// gh is the GitHub CLI, run in the project's clone, which tells it the repo.
func (p *Project) gh(args ...string) *exec.Cmd {
	cmd := exec.Command("gh", args...)
	cmd.Dir = p.Repo()
	return cmd
}

// ghOutput runs gh and returns its output, leaving its errors on crew's stderr.
func (p *Project) ghOutput(args ...string) ([]byte, error) {
	cmd := p.gh(args...)
	cmd.Stderr = os.Stderr
	return p.tools.output(cmd, ghLimitOf(args))
}

// ghQuiet is ghOutput for lookups that may fail: what gh said is in the error, and not
// shown.
func (p *Project) ghQuiet(args ...string) ([]byte, error) {
	var said bytes.Buffer
	cmd := p.gh(args...)
	cmd.Stderr = &said
	out, err := p.tools.output(cmd, ghLimitOf(args))
	if err != nil {
		return out, remoteError{said: whatGitSaid(said.String(), err), err: err}
	}
	return out, nil
}

// ghLimitOf is the limit of a gh call: longer for one that reads page after
// page.
func ghLimitOf(args []string) limit {
	if slices.Contains(args, "--paginate") {
		return ghPagesLimit
	}
	return ghLimit
}

// prOfBranch finds the URL of the PR whose head is branch, or nothing.
func (p *Project) prOfBranch(branch string) (string, error) {
	out, err := p.ghQuiet("pr", "list", "--head", branch, "--state", "all", "--json", "url", "--jq", ".[0].url // empty")
	return strings.TrimSpace(string(out)), err
}

// A review, an inline review comment or a conversation comment, as the GitHub
// REST API returns it.
type ghComment struct {
	ID     json.Number `json:"id"`
	NodeID string      `json:"node_id"` // its ID in GraphQL
	User   *struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
	AuthorAssociation string       `json:"author_association"`
	Body              string       `json:"body"`
	HTMLURL           string       `json:"html_url"`
	CreatedAt         string       `json:"created_at"`
	SubmittedAt       string       `json:"submitted_at"` // reviews
	State             string       `json:"state"`        // reviews
	Path              string       `json:"path"`
	Line              *json.Number `json:"line"`
	OriginalLine      *json.Number `json:"original_line"`
	InReplyTo         *json.Number `json:"in_reply_to_id"`
	ReviewID          *json.Number `json:"pull_request_review_id"`
	PullRequestURL    string       `json:"pull_request_url"`
	IssueURL          string       `json:"issue_url"`

	who string // "me" or "collaborator"
}

// who says whose a comment is: the user's ("me"), a collaborator's (someone with
// write access, not a bot), or anyone else's ("other").
func (cm ghComment) whose(me string) string {
	if cm.User == nil {
		return "other"
	}
	if cm.User.Login == me {
		return "me"
	}
	if cm.User.Type != "Bot" && (cm.AuthorAssociation == "OWNER" || cm.AuthorAssociation == "MEMBER" || cm.AuthorAssociation == "COLLABORATOR") {
		return "collaborator"
	}
	return "other"
}

// where is an inline comment's place in the diff: `path:line`.
func (cm ghComment) where() string { return place(cm.Path, cm.line()) }

// line is the line an inline comment is on, or was on before the diff moved
// on: 0 when GitHub gives neither.
func (cm ghComment) line() int {
	for _, l := range []*json.Number{cm.Line, cm.OriginalLine} {
		if l != nil {
			n, _ := l.Int64()
			return int(n)
		}
	}
	return 0
}

// threadRoot is the ID of the comment that opened an inline comment's thread.
// GitHub takes a reply to the thread only as a reply to that one.
func (cm ghComment) threadRoot() string {
	if cm.InReplyTo != nil {
		return cm.InReplyTo.String()
	}
	return cm.ID.String()
}

// linkedQuote quotes the first line of a comment's text after a link to it, so a
// reply posted apart from the comment shows which one it answers.
func (cm ghComment) linkedQuote(kind commentKind) string {
	first := ""
	for _, l := range strings.Split(strings.ReplaceAll(cm.Body, "\r", ""), "\n") {
		if strings.TrimSpace(l) != "" {
			first = l
			break
		}
	}
	if r := []rune(first); len(r) > 120 {
		first = string(r[:117]) + "…"
	}
	label := "Comment"
	if kind == reviewSummary {
		label = "Review"
	}
	return fmt.Sprintf("> [%s](%s): %s", label, cm.HTMLURL, first)
}

// roundComment is the comment as a review round holds it.
func (cm ghComment) roundComment(kind commentKind) UserComment {
	rc := UserComment{Kind: kind, ID: cm.ID.String(), Text: strings.Trim(strings.ReplaceAll(cm.Body, "\r", ""), "\n")}
	switch kind {
	case reviewSummary:
		rc.State = strings.ToLower(cm.State)
	case inlineComment:
		rc.Path, rc.Line, rc.URL = cm.Path, cm.line(), cm.HTMLURL
		if cm.InReplyTo != nil {
			rc.Thread = cm.InReplyTo.String()
		}
	case convoComment:
		rc.URL = cm.HTMLURL
	}
	return rc
}

// quoted is a comment's body as a Markdown quote, indented under a list item.
func quoted(body string) string {
	q := blockquote(body)
	if q == "" {
		return ""
	}
	return "  " + strings.ReplaceAll(q, "\n", "\n  ")
}

// blockquote is a comment's body as a Markdown quote.
func blockquote(body string) string {
	body = strings.ReplaceAll(body, "\r", "")
	if body == "" {
		return ""
	}
	return "> " + strings.ReplaceAll(body, "\n", "\n> ")
}

// collaboratorQuestion is a collaborator's comment as a question for the user:
// who did what, then the comment quoted.
func collaboratorQuestion(kind commentKind, cm ghComment, what string) Question {
	text := strings.TrimSuffix("@"+cm.User.Login+" "+what+"\n"+blockquote(cm.Body), "\n")
	return Question{Kind: QuestionCollaborator, Asker: "@" + cm.User.Login, For: "user", Text: text, Comment: commentKey(kind, cm.ID.String())}
}

// recordedComments holds, by commentKey, the PR comments the task has on record:
// the user's in its review rounds, and collaborators' in its questions. A
// question without its item under Open questions doesn't count, so that askOnce
// gets the comment again and writes it.
func (t Task) recordedComments() (map[string]bool, error) {
	records, err := t.Records()
	if err != nil {
		return nil, fmt.Errorf("can't read the review rounds of %s: %w", t.ID(), err)
	}
	held := heldComments(records)
	listed := t.listedQuestions()
	for _, q := range items(records, kindQuestion) {
		if listed[q.ID] {
			held[q.Question().Comment] = true
		}
	}
	return held, nil
}

// askOnce asks the questions in qs that the task doesn't have yet, and returns
// the records whose items it wrote under Open questions. A run of crew feedback
// that can't write its round stops after it has asked its collaborators'
// questions, and the next run reads the same comments again. Two questions about
// one comment are the same question. A question is on the task when its record
// has its item under Open questions, ticked or not. A run that stopped between
// ask's two writes left a record without its item: askOnce writes that item, so
// the question keeps its one record.
func (t Task) askOnce(by string, qs []Question) ([]Record, error) {
	if len(qs) == 0 {
		return nil, nil
	}
	questions, err := t.Questions()
	if err != nil {
		return nil, fmt.Errorf("can't open a question on %s: %w", t.ID(), err)
	}
	listed := t.listedQuestions()
	var fresh []Question
	var unfinished []Record
	for _, q := range qs {
		recorded := slices.DeleteFunc(slices.Clone(questions), func(i Item) bool { return i.Question().Comment != q.Comment })
		switch {
		case len(recorded) == 0:
			fresh = append(fresh, q)
		case !slices.ContainsFunc(recorded, func(i Item) bool { return listed[i.ID] }):
			unfinished = append(unfinished, recorded[0].Record)
		}
	}
	if len(unfinished) > 0 {
		var lines []string
		for _, r := range unfinished {
			lines = append(lines, r.questionItem()...)
		}
		if err := t.AppendToSection(questionsHeading, strings.Join(lines, "\n")+"\n"); err != nil {
			return nil, err
		}
	}
	if len(fresh) == 0 {
		return unfinished, nil
	}
	rs, err := t.ask(by, fresh...)
	return append(unfinished, rs...), err
}

// ghList reads every page of a list endpoint: one object per line, as
// `--paginate --jq '.[]'` prints them.
func (p *Project) ghList(endpoint string) ([]ghComment, error) {
	out, err := p.ghOutput("api", endpoint, "--paginate", "--jq", ".[]")
	if err != nil {
		return nil, quietly(err)
	}
	return commentsIn(endpoint, out)
}

// commentsIn reads what `gh api <endpoint> --paginate --jq '.[]'` printed.
func commentsIn(endpoint string, out []byte) ([]ghComment, error) {
	var all []ghComment
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	for {
		var cm ghComment
		if err := dec.Decode(&cm); err == io.EOF {
			return all, nil
		} else if err != nil {
			return nil, fmt.Errorf("can't read %s: %v", endpoint, err)
		}
		all = append(all, cm)
	}
}

// relevant keeps the user's and collaborators' comments, without workers' replies.
func relevant(cms []ghComment, me string, keep func(ghComment) bool) []ghComment {
	var out []ghComment
	for _, cm := range cms {
		cm.who = cm.whose(me)
		if cm.who != "other" && !strings.Contains(cm.Body, replyMarker) && keep(cm) {
			out = append(out, cm)
		}
	}
	return out
}

func byWho(cms []ghComment, who string) []ghComment {
	var out []ghComment
	for _, cm := range cms {
		if cm.who == who {
			out = append(out, cm)
		}
	}
	return out
}

func init() {
	addCommand("feedback", cmdFeedback)
	addHelp(helpEntry{
		section: helpTasks,
		order:   100,
		usage:   `crew feedback TASK [--since ISO]`,
		text: `Pull new PR comments: yours into a review round,
collaborators' under Open questions for you`,
	})
}

// crew feedback TASK [--since ISO]: pulls the PR comments newer than
// feedback_since. The user's own become a review round for the worker; a
// comment of theirs that says only `crew review` (isReviewRequest) asks it for
// another automated review.
// Collaborators' become questions for the user (Task.ask): they wait for the
// user to decide what to do, and no agent answers them on its own. Anyone else's
// are left alone. Exits 3 if there was nothing new.
func cmdFeedback(c *Crew, args []string) error {
	if err := c.tools.need("gh"); err != nil {
		return err
	}
	var arg, since string
	for len(args) > 0 {
		if args[0] == "--since" && len(args) > 1 {
			since, args = args[1], args[2:]
		} else {
			arg, args = args[0], args[1:]
		}
	}
	if arg == "" {
		return usage("crew feedback TASK")
	}
	t, err := c.resolveTask(arg)
	if err != nil {
		return err
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	_, err = c.feedback(p, t, since, "crew feedback", "")
	return err
}

// recordedFeedback is what a read of a PR's comments recorded on its task.
type recordedFeedback struct {
	rounds    []Record // the review rounds it wrote: any a stopped run recorded, then its own
	questions []Record // the collaborators' comments it put to the user
}

// commentsReadFile holds when crew last read t's PR comments. It's kept on this
// machine only, so that a read which finds nothing commits nothing.
func (c *Crew) commentsReadFile(t Task) string { return filepath.Join(c.runsDir(t), "comments-read") }

// commentsLastRead is when crew last read t's PR comments on this machine, or
// the zero time when it can't tell.
func (c *Crew) commentsLastRead(t Task) (at time.Time) {
	if readKept(c.commentsReadFile(t), &at) != nil {
		return time.Time{}
	}
	return at
}

// noteCommentsRead keeps at as when crew last read t's PR comments. When it
// can't, the next tick reads them again.
func (c *Crew) noteCommentsRead(t Task, at time.Time) {
	if err := keep(c.commentsReadFile(t), at); err != nil {
		c.warn("couldn't note that %s's comments were read: %v", t.ID(), err)
	}
}

// feedback pulls the PR comments newer than since, or feedback_since when it's
// "": the user's become a review round, with note, their words a lead passed
// on, if any, and collaborators' questions for the user. by is the command
// that records them. It exits 3 when there was nothing new, which never
// happens with a note: the note is new. It reports a task past
// MAX_REVIEW_ROUNDS, and returns with the ledger lock held.
func (c *Crew) feedback(p *Project, t Task, since, by, note string) (recordedFeedback, error) {
	var none recordedFeedback
	pr := t.PR()
	if pr == "" {
		found, err := p.prOfBranch(t.Branch())
		if err != nil {
			return none, fail("crew couldn't ask GitHub for %s's PR: %v", t.ID(), err)
		}
		if pr = found; pr == "" {
			return none, fail("%s has no PR yet", t.ID())
		}
	}
	_, num := splitLast(pr)
	// A --since given by the caller may skip comments, so that run doesn't count
	// as a read for crew tick.
	countsAsRead := since == ""
	if since == "" {
		since = t.Get("feedback_since")
	}
	if since == "" {
		since = "1970-01-01T00:00:00Z"
	}
	// from is how far back this read looks. A --since of the caller's is exact.
	from := since
	if at, err := time.Parse(time.RFC3339, since); err == nil && countsAsRead {
		from = at.Add(-commentsLag).UTC().Format("2006-01-02T15:04:05Z")
	}
	recorded, err := t.recordedComments()
	if err != nil {
		return none, fail("%v", err)
	}
	// What's after since is new. What's between from and since was read before,
	// unless the list left it out then, so only what isn't on record counts.
	isNew := func(at string, kind commentKind, cm ghComment) bool {
		return at > since || at > from && !recorded[commentKey(kind, cm.ID.String())]
	}
	me, err := c.ghLogin()
	if err != nil {
		return none, err
	}
	began := time.Now()
	stamp := began.UTC().Format("2006-01-02T15:04:05Z")

	allReviews, err := p.ghList("repos/{owner}/{repo}/pulls/" + num + "/reviews")
	if err != nil {
		return none, err
	}
	reviews := relevant(allReviews, me, func(r ghComment) bool { return r.Body != "" && isNew(r.SubmittedAt, reviewSummary, r) })
	reviewOf := map[string]ghComment{}
	for _, r := range allReviews {
		reviewOf[r.ID.String()] = r
	}
	allInline, err := p.ghList("repos/{owner}/{repo}/pulls/" + num + "/comments")
	if err != nil {
		return none, err
	}
	// An inline comment counts once its review is submitted, from that time; one
	// in a review still pending isn't the user's to send yet.
	inline := relevant(allInline, me, func(cm ghComment) bool {
		var r *ghComment
		if cm.ReviewID != nil {
			if rv, ok := reviewOf[cm.ReviewID.String()]; ok {
				r = &rv
			}
		}
		at := cm.CreatedAt
		if r != nil && r.SubmittedAt != "" {
			at = r.SubmittedAt
		}
		return (r == nil || r.State != "PENDING") && isNew(at, inlineComment, cm)
	})
	allConvo, err := p.ghList("repos/{owner}/{repo}/issues/" + num + "/comments")
	if err != nil {
		return none, err
	}
	convo := relevant(allConvo, me, func(cm ghComment) bool { return isNew(cm.CreatedAt, convoComment, cm) })

	round := Round{PR: num}
	for _, rv := range byWho(reviews, "me") {
		round.Comments = append(round.Comments, rv.roundComment(reviewSummary))
	}
	for _, cm := range byWho(inline, "me") {
		round.Comments = append(round.Comments, cm.roundComment(inlineComment))
	}
	for _, cm := range byWho(convo, "me") {
		if isReviewRequest(cm) {
			round.ReviewRequests = append(round.ReviewRequests, commentKey(convoComment, cm.ID.String()))
		} else {
			round.Comments = append(round.Comments, cm.roundComment(convoComment))
		}
	}
	theirReviews, theirInline, theirConvo := byWho(reviews, "collaborator"), byWho(inline, "collaborator"), byWho(convo, "collaborator")
	no := len(theirReviews) + len(theirInline) + len(theirConvo)

	var questions []Question
	for _, rv := range theirReviews {
		questions = append(questions, collaboratorQuestion(reviewSummary, rv, fmt.Sprintf("reviewed PR #%s (%s), review %s — [link](%s)", num, strings.ToLower(rv.State), rv.ID, rv.HTMLURL)))
	}
	for _, cm := range theirInline {
		questions = append(questions, collaboratorQuestion(inlineComment, cm, fmt.Sprintf("commented on %s in PR #%s, comment %s — [link](%s)", cm.where(), num, cm.ID, cm.HTMLURL)))
	}
	for _, cm := range theirConvo {
		questions = append(questions, collaboratorQuestion(convoComment, cm, fmt.Sprintf("commented on PR #%s, comment %s — [link](%s)", num, cm.ID, cm.HTMLURL)))
	}

	if err := c.lock(); err != nil {
		return none, err
	}
	// Rounds a stopped run recorded come first, and a comment one of them
	// holds isn't sent again: feedback_since may not have moved past it.
	// written: the rounds this run writes into the task file.
	records, written, err := c.finishRounds(p, t)
	if err != nil {
		return none, fail("%v", err)
	}
	// A run that stopped once it had recorded its round passed the note on
	// already, so running it again sends that round, not a second note. It
	// knows the note by its text.
	if note != "" && !slices.ContainsFunc(written, func(r Record) bool { return r.Round().holdsPassedOn(note) }) {
		round.Comments = append(round.Comments, UserComment{Kind: passedOn, ID: strconv.Itoa(passedOnCount(records) + 1), Text: note})
	}
	if !round.Feedback() && no == 0 && len(written) == 0 {
		if countsAsRead {
			c.noteCommentsRead(t, began)
		}
		c.printf("No new review feedback on PR #%s since %s.\n", num, since)
		return none, exitQuietly(3)
	}
	round = round.without(heldComments(records))
	// Asked before the round: when crew can't record them, nothing is written,
	// and the next run reads the comments again.
	rs, err := t.askOnce(by, questions)
	if err != nil {
		return none, fail("%v", err)
	}
	var asked []string
	for _, r := range rs {
		asked = append(asked, r.questionItem()...)
	}
	if len(rs) > 0 {
		t.Log(fmt.Sprintf("%d collaborator comment(s) recorded under Open questions for the user", len(rs)))
	}
	var added Record
	if round.Feedback() {
		if added, err = t.addRound(by, round); err != nil {
			return none, fail("%v", err)
		}
	}
	t.Set("pr", pr)
	t.Set("feedback_since", stamp)
	t.Touch()
	c.commit("feedback " + p.Name + "/" + t.ID())
	// Only now that what it read is recorded: a run that failed before here is
	// tried again by the next tick.
	if countsAsRead {
		c.noteCommentsRead(t, began)
	}
	if len(asked) > 0 {
		c.printf("For the user (under Open questions):\n%s\n", strings.Join(asked, "\n"))
	}
	if added.Round() != nil {
		c.printf("%s", added.Round().text(added.At))
		written = append(written, added)
	}
	if len(written) == 0 && no == 0 {
		// Every comment it read is in a round a stopped run recorded. It still
		// moved feedback_since past them, so crew tick stops asking.
		c.printf("No new review feedback on PR #%s since %s.\n", num, since)
		return none, exitQuietly(3)
	}
	if feedbackIn(written) {
		c.reportManyRounds(p, t)
	}
	return recordedFeedback{rounds: written, questions: rs}, nil
}

func init() {
	addCommand("review", cmdReview)
	addHelp(helpEntry{
		section: helpTasks,
		order:   160,
		usage:   `crew review TASK`,
		text: `Ask for another automated review of the task's open
PR, as a review round of its own. It starts at once on a
task that's handed over. A PR comment whose whole
text is "crew review" asks for one too, at the next
crew tick`,
	})
}

// crew review TASK: asks for another automated review pass on the task's open PR. The
// request is a review round, like the one the user's `crew review` comment on the PR
// makes, but it doesn't wait for a crew tick (sendRound).
func cmdReview(c *Crew, args []string) error {
	if err := c.tools.need("claude"); err != nil {
		return err
	}
	if len(args) != 1 {
		return usage("crew review TASK")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	// Rounds are only for tasks in flight.
	if !t.HasOpenPR() {
		return fail("%s has no open PR", t.ID())
	}
	if err := c.lock(); err != nil {
		return err
	}
	_, finished, err := c.finishRounds(p, t)
	if err != nil {
		return fail("%v", err)
	}
	// A crew review that stopped after recording its round asked for this
	// review already, so running it again sends that round, not a second one.
	var request Record
	if i := slices.IndexFunc(finished, func(r Record) bool { return r.Round().crewReview() }); i >= 0 {
		request = finished[i]
	} else {
		if request, err = t.addRound("crew review", Round{PR: t.PRNumber(), ReviewRequests: []string{"crew review"}}); err != nil {
			return fail("%v", err)
		}
		t.Touch()
		c.commit("review " + p.Name + "/" + t.ID())
	}
	c.unlock()
	c.reportManyRounds(p, t)
	c.sendRound(p, t, fmt.Sprintf("round %d asks for another automated review", request.Round().Number))
	return nil
}

// sendRound has the task's driver take on a round just written: it tells the one that
// runs, which may be about to exit, or starts one. A paused project's round waits for
// the first crew tick after the pause, and a stopped task's for its release. A task with
// no step on record has no driver, so nothing sends its round on: sendRound warns of
// that.
// what says what the round is for, and starts the line sendRound prints:
// "round 3 asks for another automated review".
// Run it once the round is written, without the ledger lock.
func (c *Crew) sendRound(p *Project, t Task, what string) {
	switch {
	case !t.stepStatus().driven:
		c.warn("%s, but %s has no step on record, so it has no driver to take it on: the round is only on record", what, t.ID())
		return
	case p.Paused():
		fmt.Printf("%s; %s is paused, so it waits until 'crew resume --project %s' lets the work go on\n", what, p.Name, p.Name)
		return
	}
	did, err := c.steer(t, nil, order{Do: doRound}) // no agent: the order touches no call
	if err != nil {
		c.warn("%s, and is on record, but crew can't say that %s's driver takes it on now: %v", what, t.ID(), err)
		return
	}
	fmt.Printf("%s; %s\n", what, did)
}

// isReviewRequest: the comment's whole text is "crew review", in any case. Like
// "@dependabot rebase", it's a command: the user asks for another automated
// review pass, rather than commenting on the change.
func isReviewRequest(cm ghComment) bool {
	return strings.EqualFold(strings.TrimSpace(cm.Body), "crew review")
}

// manyRounds says that a task has had more than MAX_REVIEW_ROUNDS rounds of the
// user's feedback, or "" when it hasn't. Rounds that only report red CI or a
// conflict don't count. If it can't read the task's records (the home isn't
// migrated yet, say), it warns about that instead.
func (c *Crew) manyRounds(p *Project, t Task) string {
	max, err := intSetting(p.Settings, "MAX_REVIEW_ROUNDS")
	if err != nil {
		return ""
	}
	n, err := t.FeedbackRounds()
	switch {
	case err != nil:
		c.warn("can't count %s's rounds of review against MAX_REVIEW_ROUNDS: %v", t.ID(), err)
	case n > max:
		return fmt.Sprintf("%s has had %d rounds of review (MAX_REVIEW_ROUNDS=%d); consider whether the brief or the design needs a rethink", t.ID(), n, max)
	}
	return ""
}

// reportManyRounds both warns of manyRounds and puts it in the lead's news. A
// command calls it once it has written a round of the user's feedback: its
// warning only reaches whoever ran it, and crew tick's timer runs it with nobody
// reading.
func (c *Crew) reportManyRounds(p *Project, t Task) {
	if m := c.manyRounds(p, t); m != "" {
		c.warn("%s", m)
		c.recordNews(p.Name, m)
	}
}

func atoiOr0(s string) int {
	n := 0
	fmt.Sscan(s, &n)
	return n
}

var commentID = regexp.MustCompile(`^[0-9]+$`)

// The kinds of comment a review round lists. Each value is the word crew's
// messages use for that kind.
type commentKind string

const (
	inlineComment commentKind = "inline comment"
	convoComment  commentKind = "comment"
	reviewSummary commentKind = "review"
	// passedOn is the user's words that a lead passed on with crew send-back.
	// It isn't on GitHub, so crew numbers it among the task's notes.
	passedOn commentKind = "note"
)

// prComment looks up comment or review id on PR #num: an inline review comment,
// a conversation comment or a review summary. It refuses an ID that isn't one
// of them, or is one on another PR.
func (p *Project) prComment(num, id string) (ghComment, commentKind, error) {
	if !commentID.MatchString(id) {
		return ghComment{}, "", fail("comment id must be a number, not '%s'", id)
	}
	for _, kind := range []commentKind{inlineComment, convoComment, reviewSummary} {
		cm, err := p.commentOfKind(kind, num, id)
		if err != nil {
			continue
		}
		if (kind == inlineComment && !strings.HasSuffix(cm.PullRequestURL, "/pulls/"+num)) ||
			(kind == convoComment && !strings.HasSuffix(cm.IssueURL, "/issues/"+num)) {
			return cm, "", fail("comment %s isn't on PR #%s", id, num)
		}
		return cm, kind, nil
	}
	return ghComment{}, "", fail("%s isn't a review comment, conversation comment or review on PR #%s", id, num)
}

// commentOfKind looks up a comment or review of a known kind by its ID. Only a
// review is looked up on PR #num: GitHub finds the others by their ID alone,
// whichever PR they're on.
func (p *Project) commentOfKind(kind commentKind, num, id string) (ghComment, error) {
	var endpoint string
	switch kind {
	case inlineComment:
		endpoint = "pulls/comments/" + id
	case convoComment:
		endpoint = "issues/comments/" + id
	case reviewSummary:
		endpoint = "pulls/" + num + "/reviews/" + id
	default:
		return ghComment{}, fmt.Errorf("a %s isn't on GitHub", kind)
	}
	var cm ghComment
	out, err := p.ghQuiet("api", "repos/{owner}/{repo}/"+endpoint)
	if err != nil {
		return cm, err
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	return cm, dec.Decode(&cm)
}

func init() {
	addCommand("reply", cmdReply)
	addHelp(helpEntry{
		section: helpTasks,
		order:   210,
		usage:   `crew reply TASK COMMENT_ID TEXT [--project P]`,
		text: `Reply to a review comment, conversation comment or
review summary on the task's PR (used by workers)`,
	})
}

// crew reply TASK COMMENT_ID TEXT [--project P]: replies to one of the review
// comments a round lists, on the task's own PR only. An inline comment gets a
// reply in its thread. A conversation comment or a review summary has no thread,
// so the reply is a new PR comment that quotes it first.
func cmdReply(c *Crew, args []string) error {
	if err := c.tools.need("gh"); err != nil {
		return err
	}
	const use = "crew reply TASK COMMENT_ID TEXT [--project P]"
	project, args, err := takeProject(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return usage(use)
	}
	t, err := c.resolveTaskIn(args[0], project)
	if err != nil {
		return err
	}
	if len(args) < 2 || args[1] == "" {
		return fail("comment id required")
	}
	cid, text := args[1], strings.Join(args[2:], " ")
	if text == "" {
		return fail("reply text required")
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	if v := p.Settings["REPLY_TO_THREADS"]; v != "yes" {
		return fail("REPLY_TO_THREADS is '%s'; not replying", v)
	}
	if t.PR() == "" {
		return fail("task has no PR")
	}
	num := t.PRNumber()
	cm, kind, err := p.prComment(num, cid)
	if err != nil {
		return err
	}
	if kind == inlineComment {
		if _, err := p.ghOutput("api", "--silent", "repos/{owner}/{repo}/pulls/"+num+"/comments/"+cm.threadRoot()+"/replies", "-f", "body="+commentBody(text)); err != nil {
			return quietly(err)
		}
		fmt.Printf("replied to comment %s in its thread\n", cid)
		return nil
	}
	if _, err := p.ghOutput("api", "--silent", "repos/{owner}/{repo}/issues/"+num+"/comments", "-f", "body="+commentBody(cm.linkedQuote(kind)+"\n\n"+text)); err != nil {
		return quietly(err)
	}
	fmt.Printf("replied to %s %s on PR #%s\n", kind, cid, num)
	return nil
}

// The reactions crew react adds: their names on the command line, and their
// GraphQL ReactionContent values.
var reactionContent = map[string]string{"eyes": "EYES", "rocket": "ROCKET"}

func init() {
	addCommand("react", cmdReact)
	addHelp(helpEntry{
		section: helpTasks,
		order:   220,
		usage:   `crew react TASK eyes|rocket COMMENT_ID...`,
		text: `React to your own review comments on the task's
PR: picked up, or being changed (used by workers)`,
	})
}

// crew react TASK eyes|rocket COMMENT_ID...: reacts to the user's own review
// comments that a round lists, on the task's own PR only. A worker adds 👀
// (eyes) to each one when it picks the round up, and 🚀 (rocket) to each one
// it is about to change code for. Rounds hold only the user's comments
// (collaborators' wait for the user), so crew reacts to no one else's. Every ID
// is checked before any reaction is added, so a bad ID changes nothing.
// Reacting twice is harmless: a person has at most one of each reaction on a
// comment.
func cmdReact(c *Crew, args []string) error {
	if err := c.tools.need("gh"); err != nil {
		return err
	}
	if len(args) < 3 {
		return usage("crew react TASK eyes|rocket COMMENT_ID...")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	name, ids := args[1], args[2:]
	content, ok := reactionContent[name]
	if !ok {
		return fail("the reaction must be eyes or rocket, not '%s'", name)
	}
	if t.PR() == "" {
		return fail("task has no PR")
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	me, err := c.ghLogin()
	if err != nil {
		return err
	}
	num := t.PRNumber()
	var comments []ghComment
	for _, id := range ids {
		cm, kind, err := p.prComment(num, id)
		if err != nil {
			return err
		}
		if cm.whose(me) != "me" {
			return fail("%s %s on PR #%s isn't by %s; crew reacts only to the user's own comments", kind, id, num, me)
		}
		comments = append(comments, cm)
	}
	for _, cm := range comments {
		if err := p.addReaction(cm, content); err != nil {
			return quietly(err)
		}
	}
	fmt.Printf("reacted %s to %d comment(s) on PR #%s\n", name, len(comments), num)
	return nil
}

// addReaction reacts to a comment of any kind that's on GitHub. It uses GraphQL,
// since REST has no reactions for a review summary.
func (p *Project) addReaction(cm ghComment, content string) error {
	const mutation = `mutation($subject: ID!, $content: ReactionContent!) { addReaction(input: {subjectId: $subject, content: $content}) { clientMutationId } }`
	_, err := p.ghOutput("api", "graphql", "--silent", "-f", "query="+mutation, "-f", "subject="+cm.NodeID, "-f", "content="+content)
	return err
}

// summaryMarker tags an automated-review summary on a PR with one of the reviews it
// covers, so crew can find it again: the newest in one a worker posts with crew
// review-summary, and the pass's first in one the driver posts (postSummary).
func summaryMarker(review int) string {
	return fmt.Sprintf("<!-- crew review-summary: review %d -->", review)
}

func init() {
	addCommand("review-summary", cmdReviewSummary)
	addHelp(helpEntry{
		section: helpTasks,
		order:   230,
		usage:   `crew review-summary TASK FILE`,
		text: `Post FILE as the automated-review summary on the
task's PR, or edit the one there; posts nothing when
the project's REVIEW_SUMMARY is no (used by workers)`,
	})
}

// crew review-summary TASK FILE: posts FILE on the task's own PR as the summary
// of its automated review, up to the newest review the task records. Each pass
// of automated review gets a summary of its own: when this GitHub account's
// summary for that same review is there already, it is edited to FILE instead.
// Earlier passes' summaries are left as they are. A project that turned the
// summaries off (PostsReviewSummary) gets none, so it needs no gh.
func cmdReviewSummary(c *Crew, args []string) error {
	if len(args) != 2 {
		return usage("crew review-summary TASK FILE")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	if !p.PostsReviewSummary() {
		fmt.Printf("posted nothing: %s's REVIEW_SUMMARY is no\n", p.Name)
		return nil
	}
	if err := c.tools.need("gh"); err != nil {
		return err
	}
	text, err := textForGitHub(args[1])
	if err != nil {
		return err
	}
	if t.PR() == "" {
		return fail("task has no PR")
	}
	reviews, err := t.AutomatedReviews()
	if err != nil {
		return fail("can't read %s's automated reviews: %v", t.ID(), err)
	}
	if len(reviews) == 0 {
		return fail("%s has no automated review recorded to summarize", t.ID())
	}
	review := reviews[len(reviews)-1].Number
	me, err := c.ghLogin()
	if err != nil {
		return err
	}
	num := t.PRNumber()
	edited, err := p.postOrEditComment(num, me, summaryMarker(review), text)
	if err != nil {
		return err
	}
	if edited {
		fmt.Printf("updated the automated-review summary on PR #%s\n", num)
	} else {
		fmt.Printf("posted the automated-review summary on PR #%s\n", num)
	}
	return nil
}

// textForGitHub is the text a worker wrote to a file for crew to put on its PR
// as a comment. It refuses a file it can't read, or one that
// holds no text.
func textForGitHub(path string) (string, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return "", fail("can't read %s: %v", path, err)
	}
	if strings.TrimSpace(string(text)) == "" {
		return "", fail("%s is empty", path)
	}
	return string(text), nil
}

// commentBody is text as crew posts it in a comment: beginning with the
// attribution line, and ending with any markers and replyMarker, which are
// hidden.
func commentBody(text string, markers ...string) string {
	return attributed(text) + "\n" + strings.Join(append(markers, replyMarker), "\n")
}

// markedComment is the ID of the comment this GitHub account (me) posted with
// marker, or "" when comments hold none.
func markedComment(comments []ghComment, me, marker string) string {
	for _, cm := range comments {
		if cm.whose(me) == "me" && strings.Contains(cm.Body, marker) {
			return cm.ID.String()
		}
	}
	return ""
}

// postOrEditComment posts text on PR #num, tagged with marker, which finds it
// again, and with replyMarker, which keeps crew feedback from reading it back as
// the user's feedback. When this GitHub account (me) has a comment with that
// marker there already, it edits that one to text instead, and says so.
func (p *Project) postOrEditComment(num, me, marker, text string) (edited bool, err error) {
	body := commentBody(text, marker)
	comments, err := p.ghList("repos/{owner}/{repo}/issues/" + num + "/comments")
	if err != nil {
		return false, err
	}
	if id := markedComment(comments, me, marker); id != "" {
		if _, err := p.ghOutput("api", "--silent", "--method", "PATCH", "repos/{owner}/{repo}/issues/comments/"+id, "-f", "body="+body); err != nil {
			return false, quietly(err)
		}
		return true, nil
	}
	if _, err := p.ghOutput("api", "--silent", "repos/{owner}/{repo}/issues/"+num+"/comments", "-f", "body="+body); err != nil {
		return false, quietly(err)
	}
	return false, nil
}
