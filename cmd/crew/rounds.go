package main

// Review rounds: what crew feedback, crew review, crew ci-fix and crew
// catch-up send a task's worker once its PR is handed over. Each round is a
// record (Round), written first, then its text under ## Review rounds, which
// is written from the record. The text, the review_rounds count and the
// round's Log line are one write. So a run that stops between the two writes
// leaves a recorded round whose number is past review_rounds; the next of
// those commands writes its text before anything else (finishRounds).

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// text is the round as the task file shows it, written at time at.
func (r Round) text(at time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### Round %d — %s (PR #%s)\n\n", r.Number, at.In(time.Local).Format(logTime), r.PR)
	if r.RedCI != nil {
		fmt.Fprintf(&b, "- [ ] %s%s: %s\n\n", ciFailedOn, r.RedCI.Head, strings.Join(r.RedCI.Checks, ", "))
	}
	if r.Conflict != nil {
		fmt.Fprintf(&b, "- [ ] %s%s at %s\n\n", conflictsWith, r.Conflict.Base, r.Conflict.At)
	}
	for _, kind := range []struct {
		kind  commentKind
		title string
	}{{reviewSummary, "Review summaries"}, {inlineComment, "Inline comments"}, {convoComment, "Conversation comments"}} {
		title := "**" + kind.title + "**\n"
		for _, cm := range r.Comments {
			if cm.Kind == kind.kind {
				fmt.Fprintf(&b, "%s- [ ] %s\n%s\n", title, cm.item(), quoted(cm.Text))
				title = ""
			}
		}
		if title == "" {
			b.WriteString("\n")
		}
	}
	for _, source := range r.ReviewRequests {
		fmt.Fprintf(&b, "- [ ] Automated review requested (%s)\n", source)
	}
	if len(r.ReviewRequests) > 0 {
		b.WriteString("\n")
	}
	return b.String()
}

// item is the comment's checklist item in its round: "review 7
// (changes_requested)", "`a.go:3` — comment 9 (in thread 8) — [link](u9)" or
// "comment 10 — [link](u10)".
func (cm PRComment) item() string {
	switch cm.Kind {
	case reviewSummary:
		return fmt.Sprintf("review %s (%s)", cm.ID, cm.State)
	case inlineComment:
		thread := ""
		if cm.Thread != "" {
			thread = " (in thread " + cm.Thread + ")"
		}
		return fmt.Sprintf("%s — comment %s%s — [link](%s)", place(cm.Path, cm.Line), cm.ID, thread, cm.URL)
	}
	return fmt.Sprintf("comment %s — [link](%s)", cm.ID, cm.URL)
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

// logMessage is what the task's Log says of the round, which the command by
// recorded.
func (r Round) logMessage(by string) string {
	switch {
	case r.RedCI != nil:
		return fmt.Sprintf("review round %d recorded: CI failed on %s", r.Number, r.RedCI.Head)
	case r.Conflict != nil:
		return fmt.Sprintf("review round %d recorded: conflicts with %s at %s", r.Number, r.Conflict.Base, r.Conflict.At)
	case by == "crew review":
		return fmt.Sprintf("review round %d recorded: a request for another automated review", r.Number)
	}
	count := map[commentKind]int{}
	for _, cm := range r.Comments {
		count[cm.Kind]++
	}
	msg := fmt.Sprintf("review round %d recorded (%d reviews, %d inline, %d conversation)", r.Number, count[reviewSummary], count[inlineComment], count[convoComment])
	if len(r.ReviewRequests) > 0 {
		msg += ", with a request for another automated review"
	}
	return msg
}

// Feedback: the round holds the user's feedback, comments or a request for
// another automated review, rather than only crew's report of red CI or a
// conflict. MAX_REVIEW_ROUNDS limits these.
func (r Round) Feedback() bool { return len(r.Comments)+len(r.ReviewRequests) > 0 }

// addRound records round as the task's next, by the command by, then writes
// it into the task file. Run it with the ledger lock held, after
// finishRounds, and commit. It refuses before crew migrate, having written
// nothing.
func (t Task) addRound(by string, round Round) (Record, error) {
	records, err := t.Records()
	if err != nil {
		return Record{}, fmt.Errorf("can't record a review round on %s: %w", t.ID(), err)
	}
	round.Number = atoiOr0(t.Get("review_rounds")) + 1
	if slices.ContainsFunc(records, func(r Record) bool { return r.Round != nil && r.Round.Number >= round.Number }) {
		return Record{}, fmt.Errorf("can't record review round %d on %s: a round from an earlier run isn't written yet", round.Number, t.ID())
	}
	r := newRecord(by, records)
	r.Round = &round
	if err := t.AddRecords(r); err != nil {
		return Record{}, fmt.Errorf("can't record review round %d on %s: %w", round.Number, t.ID(), err)
	}
	return r, t.writeRound(r)
}

// writeRound writes a recorded round at the end of the task file's ## Review
// rounds, counts it in review_rounds and logs it, in one write, so a write
// that fails, or a run that stops, never leaves one without the others.
func (t Task) writeRound(r Record) error {
	ls, err := t.read()
	if err == nil {
		ls = setKey(appendToSection(ls, "## Review rounds", r.Round.text(r.At)), "review_rounds", strconv.Itoa(r.Round.Number))
		err = t.writeLines(append(ls, logLine(r.Round.logMessage(r.By))))
	}
	if err != nil {
		return fmt.Errorf("review round %d is recorded on %s, but can't be written to its file: %w. The next crew feedback, review, ci-fix or catch-up on it writes it", r.Round.Number, t.ID(), err)
	}
	return nil
}

// finishRounds writes the rounds a stopped run recorded but didn't write, and
// gives back the task's records and how many it wrote. Every command that
// writes rounds calls it under the lock before it decides anything, so it
// decides with every round in the file, and its own round comes after them.
// It refuses before crew migrate, having written nothing.
func (t Task) finishRounds() ([]Record, int, error) {
	records, err := t.Records()
	if err != nil {
		return nil, 0, fmt.Errorf("can't read the review rounds of %s: %w", t.ID(), err)
	}
	written := atoiOr0(t.Get("review_rounds"))
	var unwritten []Record
	for _, r := range records {
		if r.Round != nil && r.Round.Number > written {
			unwritten = append(unwritten, r)
		}
	}
	slices.SortFunc(unwritten, func(a, b Record) int { return a.Round.Number - b.Round.Number })
	for i, r := range unwritten {
		if r.Round.Number != written+1+i {
			return nil, i, fmt.Errorf("%s has review round %d recorded, but no round %d", t.ID(), r.Round.Number, written+1+i)
		}
		if err := t.writeRound(r); err != nil {
			return nil, i, err
		}
	}
	return records, len(unwritten), nil
}

// finishRounds is Task.finishRounds, committing the rounds it wrote.
func (c *Crew) finishRounds(p *Project, t Task) ([]Record, int, error) {
	records, n, err := t.finishRounds()
	if n > 0 {
		t.Touch()
		c.commit("review rounds " + p.Name + "/" + t.ID())
		fmt.Printf("%d review round(s) a stopped run recorded are written now; crew tick sends them to the worker\n", n)
	}
	return records, n, err
}

// key names the comment among all the PR's: "review 7", "inline comment 9" or
// "comment 10". Each kind has IDs of its own.
func (cm PRComment) key() string { return string(cm.Kind) + " " + cm.ID }

// without is the round without the comments and requests in held.
func (r Round) without(held map[string]bool) Round {
	r.Comments = slices.DeleteFunc(slices.Clone(r.Comments), func(cm PRComment) bool { return held[cm.key()] })
	r.ReviewRequests = slices.DeleteFunc(slices.Clone(r.ReviewRequests), func(source string) bool { return held[source] })
	return r
}

// heldComments are the user's comments and review requests the task's rounds
// hold already, by their keys. A request names the conversation comment it
// came from the same way, "comment 10", or is "crew review".
func heldComments(records []Record) map[string]bool {
	held := map[string]bool{}
	for _, r := range records {
		if r.Round == nil {
			continue
		}
		for _, cm := range r.Round.Comments {
			held[cm.key()] = true
		}
		for _, source := range r.Round.ReviewRequests {
			held[source] = true
		}
	}
	return held
}
