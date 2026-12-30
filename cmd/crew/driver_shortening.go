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
		// The step asks once. After the answer, a call has to do what it says, so crew
		// refuses another question.
		if got.question != "" {
			got.stepCheck = func(_ driver, records []Record) error {
				if leadHasAnswered(records) {
					return errors.New("it asks a question, but this step's question has its answer: do what that says, and return a result")
				}
				return nil
			}
		}
		return got, err
	}
}

// leadHasAnswered says whether a question about shortening the evidence has been answered
// since the task came to the step: a call's own, or crew's after it refused a return.
// crew also asks when calls only failed or died, as in an outage. An answer to that says
// nothing of the evidence.
func leadHasAnswered(records []Record) bool {
	return slices.ContainsFunc(sinceItCame(records), func(entry Record) bool {
		question, _ := questionOf(records, entry) // with no ID when it waits on none
		q, answer := answerTo(records, question.ID)
		if answer == nil {
			return false
		}
		if q.Kind == QuestionRetryLimit {
			askedFrom, _ := stepBefore(records, entry)
			return triesAt(records, askedFrom, reviewRange{}).refused != ""
		}
		return q.Kind == QuestionWorker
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
	// Any answer lets the call drop links and steps to try. crew doesn't decide from an
	// answer's words, so it can't tell "drop it" from "keep it": the call is told to do
	// what the answer says. The answer to crew's own question, after too many refusals,
	// counts too. If it didn't, a call told to drop a link would be refused for that again.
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
// every link, and to end with the steps of a check left for the reviewer, unless the lead
// has answered the step's question (mayDrop).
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
	kept := linksIn(shows)
	for _, link := range linksIn(e.Shows) {
		if !slices.Contains(kept, link) {
			refuse("drops the link to %s", link)
		}
	}
	// Some evidence gives no steps to try, and then there are none to keep.
	if steps := stepsToTry(e.Shows); !e.Ran && steps != "" && !strings.HasSuffix(strings.TrimSpace(shows), steps) {
		refuse("changes what's left for the reviewer: keep it word for word, from %q to the end", toTry)
	}
	return errors.Join(errs...)
}

// webAddress finds where a web page's address starts, with what marks it as a link's
// whole destination, if anything does: Markdown's ](, a link definition's ]:, angle
// brackets, or an HTML attribute's quote. GitHub links to an address on its own too.
var webAddress = regexp.MustCompile(`(\]\(\s*|\]:\s*|<|=")?(https?://)`)

// linksIn are the addresses text links to, outside its code.
func linksIn(text string) []string {
	var links []string
	for l, fenced := range markdownLines(text) {
		if fenced {
			continue
		}
		l = inlineCode.ReplaceAllString(l, "")
		for at := webAddress.FindStringSubmatchIndex(l); at != nil; at = webAddress.FindStringSubmatchIndex(l) {
			mark, rest := strings.TrimSpace(l[at[0]:at[4]]), l[at[4]:]
			address := addressAfter(mark, rest)
			links, l = append(links, address), rest[len(address):]
		}
	}
	return links
}

// addressAfter is the address that text starts with, given the mark that webAddress
// found before it. A marked address ends where its mark says, and every character of it
// counts. One on its own ends at a character no address holds, or where the text of a
// Markdown link does, and leaves out the punctuation around it, as on GitHub.
func addressAfter(mark, text string) string {
	const space = " \t\r" // a line may end in CRLF
	upTo := func(ends string) string {
		if i := strings.IndexAny(text, ends); i >= 0 {
			return text[:i]
		}
		return text
	}
	switch mark {
	case "](":
		return beforeClosing(upTo(space))
	case "]:":
		return upTo(space)
	case "<":
		return upTo(">")
	case `="`:
		return upTo(`"`)
	}
	address, _, _ := strings.Cut(upTo(space + `<>"|`), "](")
	for {
		trimmed := strings.TrimRight(address, ".,;:!?*_~'")
		for _, pair := range []string{"()", "[]"} {
			if strings.HasSuffix(trimmed, pair[1:]) && strings.Count(trimmed, pair[1:]) > strings.Count(trimmed, pair[:1]) {
				trimmed = trimmed[:len(trimmed)-1]
			}
		}
		if trimmed == address {
			return address
		}
		address = trimmed
	}
}

// beforeClosing is text up to the first closing parenthesis that it doesn't open.
func beforeClosing(text string) string {
	open := 0
	for i, c := range text {
		switch c {
		case '(':
			open++
		case ')':
			if open == 0 {
				return text[:i]
			}
			open--
		}
	}
	return text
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
