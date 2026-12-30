package main

// ShorteningEvidence, the step that rewrites what a PR says of its evidence when the
// PR's body has no room for all of it. The call only writes the words. crew checks that
// they keep the links and what's left for a person to try, and that the list then fits.
// Whether they still say what each check showed, crew can't check.

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

const moveEvidenceTooLong = "EvidenceTooLong"

// An evidenceFit is how long the Evidence list is in a PR's body, and how much room the
// body has for it, in characters.
type evidenceFit struct{ length, room int }

func (f evidenceFit) tooLong() bool { return f.length > f.room }

// why is what crew says of a list that's too long.
func (f evidenceFit) why() string {
	return fmt.Sprintf("the PR's Evidence list is %d characters long, %d more than its body has room for", f.length, f.length-f.room)
}

// evidenceFitIn is how the Evidence list of t's PR fits a body that also tells of
// unread. The PR's text always counts as maxPRText at least, so a new text never makes
// a list that fitted too long. Nor does the first text, which isn't on record until the
// PR opens.
func evidenceFitIn(p *Project, t Task, records []Record, unread unreadWork) evidenceFit {
	if p.FollowsRepoPRConventions() {
		return evidenceFit{} // its PRs have no list
	}
	body := recordedPRBody(records)
	textLength := body.lengthWithoutEvidence(unreadWork{}, p, t)
	withUnread := body.lengthWithoutEvidence(unread, p, t)
	unreadLength := withUnread - textLength
	wholeLength := utf8.RuneCountInString(body.whole(unread, p, t, records))
	return evidenceFit{
		length: wholeLength - withUnread,
		room:   max(0, maxBodyLength-max(maxPRText, textLength)-unreadLength),
	}
}

// evidenceFit is evidenceFitIn for the task as records have it.
func (d driver) evidenceFit(records []Record) (evidenceFit, error) {
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return evidenceFit{}, err
	}
	unread, err := unreadIn(d.task, records)
	if err != nil {
		return evidenceFit{}, err
	}
	return evidenceFitIn(p, d.task, records, unread), nil
}

// evidenceTold gives ShorteningEvidence's call the evidence on the PR's list, whole, and
// how far over its room the list is.
func evidenceTold(p *Project, t Task) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	unread, err := unreadIn(t, records)
	if err != nil {
		return "", err
	}
	told := []string{"As it stands, " + evidenceFitIn(p, t, records, unread).why() + "."}
	for _, item := range evidenceListed(t, records) {
		e := item.record.Evidence()
		ran := "Its check ran."
		if !e.Ran {
			ran = "Its check wasn't run: it's left for the reviewer."
		}
		told = append(told,
			fmt.Sprintf("## %d. %s", item.number, item.criterion),
			fmt.Sprintf("%s What's on record of it, in %d characters:", ran, utf8.RuneCountInString(e.Shows)),
			fmt.Sprintf("<evidence id=%q>\n%s\n</evidence>", item.record.ID, e.Shows))
		if item.shows != e.Shows {
			told = append(told, fmt.Sprintf("What the PR says instead, from an earlier call of this step:\n\n<shorter id=%q>\n%s\n</shorter>", item.record.ID, item.shows))
		}
	}
	return strings.Join(told, "\n\n"), nil
}

// readShortened reads the return of step's call: what the PR is to say of the evidence.
func readShortened(step worker.ShorteningEvidence) reading {
	read := readResult(checkShortened, func(got *returned, r worker.EvidenceShortened) {
		got.next = func(driver) (stepMove, []Payload, error) {
			return stepMove{"Shortened", step.Shortened(r)}, shortenedPayloads(r), nil
		}
	})
	return func(b json.RawMessage) (returned, error) {
		got, err := read(b)
		// The step's calls ask once. After the answer, a call has to do what it says, so
		// crew refuses another question.
		if got.question != "" {
			got.stepCheck = func(_ driver, records []Record) error {
				if leadHasAnswered(records) {
					return errors.New("it asks a question, but an earlier call's question has its answer: do what that says, and return a result")
				}
				return nil
			}
		}
		return got, err
	}
}

// leadHasAnswered says whether a call's question about the evidence has been answered
// since the task came to the step. crew asks questions of its own here too, after an
// outage say, and an answer to one needn't be about the evidence, so it doesn't count.
func leadHasAnswered(records []Record) bool {
	return slices.ContainsFunc(sinceItCame(records), func(entry Record) bool {
		question, _ := questionOf(records, entry) // with no ID when it waits on none
		q, answer := answerTo(records, question.ID)
		return answer != nil && q.Kind == QuestionWorker
	})
}

// shortenedPayloads are the records r becomes. Each names the evidence its text was
// written from, so the PR never shows it for evidence recorded since.
func shortenedPayloads(r worker.EvidenceShortened) []Payload {
	var payloads []Payload
	for _, e := range r.Evidence {
		payloads = append(payloads, &EvidenceShortened{Evidence: e.ID, Shows: e.Shows})
	}
	return payloads
}

// checkShortened checks that each shorter text can take its evidence's place on the PR's
// list, and that the list then fits.
func checkShortened(d driver, records []Record, r worker.EvidenceShortened) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	listed := map[string]listedEvidence{}
	for _, item := range evidenceListed(d.task, records) {
		listed[item.record.ID] = item
	}
	// Any answer to a call's question lets the next one drop links and steps to try. crew
	// doesn't decide from an answer's words, so it can't tell "drop it" from "keep it": the
	// call is told to do what the answer says.
	mayDrop := leadHasAnswered(records)
	given := map[string]bool{}
	for _, e := range r.Evidence {
		item, ok := listed[e.ID]
		switch {
		case !ok:
			refuse("it shortens the evidence %q, which isn't on the PR's list: shorten only what crew gives you with this", e.ID)
			continue
		case given[e.ID]:
			refuse("it shortens criterion %d's evidence more than once", item.number)
			continue
		}
		given[e.ID] = true
		errs = append(errs, item.checkShorter(e.Shows, mayDrop))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	after := slices.Clone(records)
	for _, p := range shortenedPayloads(r) {
		shortened := newRecord(byCrewDrive, after)
		shortened.Payload = p
		after = append(after, shortened)
	}
	fit, err := d.evidenceFit(after)
	if err != nil {
		return err
	}
	if fit.tooLong() {
		return fmt.Errorf("it leaves the evidence too long: %s", fit.why())
	}
	return nil
}

// checkShorter checks shows, the shorter text for the item's evidence. It has to keep
// every web address, in code or not, and to end with the steps of a check left for the
// reviewer, unless the lead has answered a call's question (mayDrop).
func (item listedEvidence) checkShorter(shows string, mayDrop bool) error {
	var errs []error
	refuse := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("criterion %d's shorter text (shows) "+format, append([]any{item.number}, args...)...))
	}
	if strings.TrimSpace(shows) == "" {
		refuse("is blank")
		return errors.Join(errs...)
	}
	e := item.record.Evidence()
	if utf8.RuneCountInString(shows) >= utf8.RuneCountInString(e.Shows) {
		refuse("isn't shorter than what's on record: leave the criterion out to show that as it is")
	}
	if endsInFence(shows) {
		refuse("never closes a code block")
	}
	if mayDrop {
		return errors.Join(errs...)
	}
	dropped := linksMissing(e.Shows, shows)
	for _, link := range dropped {
		refuse("drops or changes the link %q: keep it exactly as it is, with all that touches it", link)
	}
	if len(dropped) == 0 {
		for _, link := range linksMissing(outsideCode(e.Shows), outsideCode(shows)) {
			refuse("has the link %q only in code, or indented as code is: keep it outside", link)
		}
	}
	// Some evidence gives no steps to try, and then there are none to keep.
	if steps := stepsToTry(e.Shows); !e.Ran && steps != "" && !strings.HasSuffix(strings.TrimSpace(shows), steps) {
		refuse("changes what's left for the reviewer: keep it word for word, from %q to the end", toTry)
	}
	return errors.Join(errs...)
}

// webLink finds each link to a web page as it's written: what marks where its address starts
// (Markdown's ](, a link definition's ]:, or an HTML attribute's =), then the address and all
// that touches it, up to the next space. One in angle brackets or quotes may hold spaces, so
// it goes on to the end of those.
var webLink = regexp.MustCompile(`(?i)(?:(?:\]\(|\]:|=)\s*)?` +
	`(?:<https?://(?:\\.|[^>\\])*>|"https?://[^"]*"|'https?://[^']*'|https?://\S*)`)

// linksMissing are the links in from that shorter doesn't have as they're written. crew
// doesn't work out where a link leads: two that lead to the same page may differ here, but
// two that lead to different pages always do.
func linksMissing(from, shorter string) []string {
	kept := webLink.FindAllString(shorter, -1)
	return slices.DeleteFunc(webLink.FindAllString(from, -1), func(link string) bool { return slices.Contains(kept, link) })
}

var (
	indentedLine = regexp.MustCompile(`(?m)^(?: {4}|\t).*$`)
	codeMark     = regexp.MustCompile("`+|~{3,}")
	blankLine    = regexp.MustCompile(`\n[ \t\r]*\n`)
)

// outsideCode is text without what GitHub may show as code: a line indented by four spaces
// or more, and what's between two marks alike. A mark shorter than three opens a code span,
// which a blank line ends. It's no whole reading of Markdown. Where it's wrong about the
// evidence, a link may move into code, but linksMissing still sees one that's gone.
func outsideCode(text string) string {
	text = indentedLine.ReplaceAllString(text, "")
	var outside strings.Builder
	for at := codeMark.FindStringIndex(text); at != nil; at = codeMark.FindStringIndex(text) {
		mark := text[at[0]:at[1]]
		outside.WriteString(text[:at[0]] + " ")
		text = text[at[1]:]
		reach := text
		if len(mark) < 3 {
			reach = blankLine.Split(text, 2)[0]
		}
		for _, end := range codeMark.FindAllStringIndex(reach, -1) {
			if reach[end[0]:end[1]] == mark {
				text = text[end[1]:]
				break
			}
		}
	}
	return outside.String() + text
}

// toTry is what evidence of a check that didn't run puts before the steps it leaves
// for the reviewer. prompts/gathering-evidence.md and prompts/shortening-evidence.md
// say so.
const toTry = "To try:"

// stepsToTry is the part of text from toTry on, or "" when it has none.
func stepsToTry(text string) string {
	at := 0
	for l, fenced := range markdownLines(text) {
		if i := strings.Index(l, toTry); i >= 0 && !fenced {
			return strings.TrimSpace(text[at+i:])
		}
		at += len(l) + 1
	}
	return ""
}
