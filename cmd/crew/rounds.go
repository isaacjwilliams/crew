package main

// Writing review rounds: what crew feedback, crew send-back, crew review, crew
// ci-fix, crew catch-up and the driver (answerCommentsAndNotes) send a task's worker
// once it's handed over.
// Each round is recorded first (a Round record), then written into the task
// file from the record: its text, the review_rounds count and its Log line, in
// one write. A run that stops between the two writes leaves a recorded round
// whose number is past review_rounds. Each of those commands writes such
// rounds before it records one of its own (finishRounds), crew tick runs crew
// feedback for a task with a PR that has one, a driver writes them as it starts,
// and a task that finishes has them written first.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// text is the round as the task file shows it, written at time at.
func (r *Round) text(at time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### Round %d — %s", r.Number, at.Local().Format(logTime))
	if r.PR != "" {
		fmt.Fprintf(&b, " (PR #%s)", r.PR)
	}
	b.WriteString("\n\n")
	if !r.RedCI.IsZero() {
		fmt.Fprintf(&b, "- [ ] %s%s: %s\n\n", ciFailedOn, r.RedCI.Head, strings.Join(r.RedCI.Checks, ", "))
	}
	if !r.Conflict.IsZero() {
		fmt.Fprintf(&b, "- [ ] %s%s at %s\n\n", conflictsWith, r.Conflict.Base, r.Conflict.At)
	}
	for _, group := range []struct {
		kind  commentKind
		title string
	}{{reviewSummary, "Review summaries"}, {inlineComment, "Inline comments"}, {convoComment, "Conversation comments"}, {passedOn, "Passed on by the lead"}} {
		comments := slices.DeleteFunc(slices.Clone(r.Comments), func(cm UserComment) bool { return cm.Kind != group.kind })
		if len(comments) == 0 {
			continue
		}
		fmt.Fprintf(&b, "**%s**\n", group.title)
		for _, cm := range comments {
			fmt.Fprintf(&b, "- [ ] %s\n%s\n", cm.item(), quoted(cm.Text))
		}
		b.WriteString("\n")
	}
	for _, source := range r.ReviewRequests {
		fmt.Fprintf(&b, "- [ ] Automated review requested (%s)\n", source)
	}
	if len(r.ReviewRequests) > 0 {
		b.WriteString("\n")
	}
	if len(r.Notes) > 0 {
		b.WriteString("From the lead, not the user. `crew show` quotes it under \"Recorded by crew\", at the top of this section.\n\n")
	}
	return b.String()
}

// item is the comment's checklist item in its round: "review 7
// (changes_requested)", "`a.go:3` — comment 9 (in thread 8) — [link](u9)",
// "comment 10 — [link](u10)" or "note 1 — not on GitHub, …" for the user's
// words a lead passed on, which the worker has nothing to react or reply to.
func (cm UserComment) item() string {
	switch cm.Kind {
	case reviewSummary:
		return fmt.Sprintf("review %s (%s)", cm.ID, cm.State)
	case inlineComment:
		thread := ""
		if cm.Thread != "" {
			thread = " (in thread " + cm.Thread + ")"
		}
		return fmt.Sprintf("%s — comment %s%s — [link](%s)", place(cm.Path, cm.Line), cm.ID, thread, cm.URL)
	case passedOn:
		return "note " + cm.ID + " — not on GitHub, so there's nothing to react or reply to"
	}
	return fmt.Sprintf("comment %s — [link](%s)", cm.ID, cm.URL)
}

// name is how the comment's item in its round names it: "review 7" for a
// review summary, "note 1" for a note the lead passed on, and "comment 9" for
// an inline or a conversation comment.
func (cm UserComment) name() string {
	switch cm.Kind {
	case reviewSummary:
		return "review " + cm.ID
	case passedOn:
		return "note " + cm.ID
	}
	return "comment " + cm.ID
}

// place is an inline comment's place in the diff: `path:line`, with ? for a
// line GitHub didn't give.
func place(path string, line int) string {
	at := "?"
	if line > 0 {
		at = strconv.Itoa(line)
	}
	return "`" + path + ":" + at + "`"
}

// logMessage is what the task's Log says of the round.
func (r *Round) logMessage() string {
	switch {
	case !r.RedCI.IsZero():
		return fmt.Sprintf("review round %d recorded: CI failed on %s", r.Number, r.RedCI.Head)
	case !r.Conflict.IsZero():
		return fmt.Sprintf("review round %d recorded: conflicts with %s at %s", r.Number, r.Conflict.Base, r.Conflict.At)
	case r.crewReview():
		return fmt.Sprintf("review round %d recorded: a request for another automated review", r.Number)
	case len(r.Notes) > 0:
		return fmt.Sprintf("review round %d recorded: %s from the lead", r.Number, plural(len(r.Notes), "note"))
	}
	count := map[commentKind]int{}
	for _, cm := range r.Comments {
		count[cm.Kind]++
	}
	msg := fmt.Sprintf("review round %d recorded (%d reviews, %d inline, %d conversation)", r.Number, count[reviewSummary], count[inlineComment], count[convoComment])
	if count[passedOn] > 0 {
		msg += ", with a note passed on by the lead"
	}
	if len(r.ReviewRequests) > 0 {
		msg += ", with a request for another automated review"
	}
	return msg
}

// addRound records round as the task's next, by the command by, then writes
// it into the task file. Run it with the ledger lock held, after
// finishRounds, and commit. Before crew migrate it refuses, having written
// nothing.
func (t Task) addRound(by string, round Round) (Record, error) {
	records, err := t.Records()
	if err != nil {
		return Record{}, fmt.Errorf("can't record a review round on %s: %w", t.ID(), err)
	}
	round.Number = t.nextRound(records)
	if len(t.unwrittenRounds(records)) > 0 {
		return Record{}, fmt.Errorf("can't record review round %d on %s: a round from an earlier run isn't written yet", round.Number, t.ID())
	}
	r := newRecord(by, records)
	r.Payload = &round
	if err := t.AddRecords(r); err != nil {
		return Record{}, fmt.Errorf("can't record review round %d on %s: %w", round.Number, t.ID(), err)
	}
	return r, t.writeRound(r)
}

// writeRound writes a recorded round into the task file, before ## Log, counts
// it in review_rounds and logs it, in one write, so a write that fails, or a
// run that stops, never leaves one without the others.
func (t Task) writeRound(r Record) error {
	round := r.Round()
	ls, err := t.read()
	if err == nil {
		ls = setKey(insertBefore(ls, "## Log", round.text(r.At)), "review_rounds", strconv.Itoa(round.Number))
		err = t.writeLines(append(ls, logLine(round.logMessage())))
	}
	if err != nil {
		return fmt.Errorf("review round %d is recorded on %s, but can't be written to its file: %w. crew tries again on its own", round.Number, t.ID(), err)
	}
	return nil
}

// nextRound is the number of the round to record next, after those in records. The
// driver may record one while another isn't written yet, and then writes both in
// order (writeRounds). addRound refuses to.
func (t Task) nextRound(records []Record) int {
	return atoiOr0(t.Get("review_rounds")) + len(t.unwrittenRounds(records)) + 1
}

// unwrittenRounds are the rounds a stopped run recorded but didn't write into
// the task file, in order: those past review_rounds.
func (t Task) unwrittenRounds(records []Record) []Record {
	written := atoiOr0(t.Get("review_rounds"))
	var unwritten []Record
	for _, r := range records {
		if r.Round() != nil && r.Round().Number > written {
			unwritten = append(unwritten, r)
		}
	}
	slices.SortFunc(unwritten, func(a, b Record) int { return a.Round().Number - b.Round().Number })
	return unwritten
}

// finishRounds writes the rounds a stopped run recorded but didn't write, and
// gives back the task's records and the rounds it wrote. Every command that
// writes rounds calls it under the lock before it records a round of its own,
// so its round comes after them, and what it then reads from the file holds
// every round.
// Before crew migrate it refuses, having written nothing.
func (t Task) finishRounds() (records, written []Record, err error) {
	if records, err = t.Records(); err != nil {
		return nil, nil, fmt.Errorf("can't read the review rounds of %s: %w", t.ID(), err)
	}
	first := atoiOr0(t.Get("review_rounds")) + 1
	for i, r := range t.unwrittenRounds(records) {
		if r.Round().Number != first+i {
			return nil, written, fmt.Errorf("%s has review round %d recorded, but no round %d", t.ID(), r.Round().Number, first+i)
		}
		if err := t.writeRound(r); err != nil {
			return nil, written, err
		}
		written = append(written, r)
	}
	return records, written, nil
}

// finishRounds is Task.finishRounds, saying what it wrote and committing it.
// The command reports a task past MAX_REVIEW_ROUNDS once it's done, when these
// rounds or its own hold the user's feedback (feedbackIn).
func (c *Crew) finishRounds(p *Project, t Task) (records, written []Record, err error) {
	records, written, err = t.finishRounds()
	for _, r := range written {
		fmt.Printf("round %d, which a run that stopped recorded, is written now\n", r.Round().Number)
	}
	if len(written) > 0 {
		t.Touch()
		c.commit("review rounds " + p.Name + "/" + t.ID())
	}
	return records, written, err
}

// feedbackIn: one of the rounds holds the user's feedback, the kind of round
// MAX_REVIEW_ROUNDS limits.
func feedbackIn(rounds []Record) bool {
	return slices.ContainsFunc(rounds, func(r Record) bool { return r.Round().Feedback() })
}

// hasUnwrittenRounds: a stopped run recorded a round it didn't write into the
// task file. It's a filter for crew tick and the driver: a task whose records
// crew can't read has none here, and what either does next says why.
func (t Task) hasUnwrittenRounds() bool {
	records, err := t.Records()
	return err == nil && len(t.unwrittenRounds(records)) > 0
}

// key names the comment among all the task's: "review 7", "inline comment 9",
// "comment 10" or "note 1". Each kind has IDs of its own.
func (cm UserComment) key() string { return commentKey(cm.Kind, cm.ID) }

func commentKey(kind commentKind, id string) string { return string(kind) + " " + id }

// without is the round without the comments and requests in held.
func (r Round) without(held map[string]bool) Round {
	r.Comments = slices.DeleteFunc(slices.Clone(r.Comments), func(cm UserComment) bool { return held[cm.key()] })
	r.ReviewRequests = slices.DeleteFunc(slices.Clone(r.ReviewRequests), func(source string) bool { return held[source] })
	return r
}

// holdsPassedOn: the round holds these words of the user's, which a lead passed on.
func (r *Round) holdsPassedOn(text string) bool {
	return slices.ContainsFunc(r.Comments, func(cm UserComment) bool { return cm.Kind == passedOn && cm.Text == text })
}

// passedOnCount counts the comments in the task's rounds that a lead passed on.
func passedOnCount(records []Record) int {
	n := 0
	for _, r := range records {
		if round := r.Round(); round != nil {
			for _, cm := range round.Comments {
				if cm.Kind == passedOn {
					n++
				}
			}
		}
	}
	return n
}

// heldComments are the user's comments and review requests the task's rounds
// hold already, by their keys. A request names the conversation comment it
// came from the same way, "comment 10", or is "crew review".
func heldComments(records []Record) map[string]bool {
	held := map[string]bool{}
	for _, r := range records {
		if round := r.Round(); round != nil {
			for _, cm := range round.Comments {
				held[cm.key()] = true
			}
			for _, source := range round.ReviewRequests {
				held[source] = true
			}
		}
	}
	return held
}
