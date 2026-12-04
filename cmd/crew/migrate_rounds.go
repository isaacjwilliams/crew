package main

// Format 11 of the ledger: each review round is a round record. crew records
// the rounds it writes now (rounds.go); crew migrate records the ones it wrote
// as text alone before, as crew's text readers read them until crew decided
// from the records.

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// migrateRounds records each round under the task's ## Review rounds that has
// no round record of its number yet, at the minute its heading gives, in one
// write, and says how many it recorded. It never changes the task file.
//
// A round is known by its number. The rounds crew recorded as it wrote them
// have records already, and so do those a run cut short recorded, so a second
// run records nothing twice.
//
// A task with a round it can't record gets no records at all, so the user can
// fix the file, renumbering rounds if need be, and run crew migrate again:
// cantRecord says why, a line for each such round.
func migrateRounds(t Task) (recorded int, cantRecord []string, err error) {
	lines, err := t.read()
	if err != nil {
		return 0, nil, err
	}
	rounds, cantRecord := oldRounds(section(lines, "## Review rounds"))
	cantRecord = append(cantRecord, unrecordable(rounds, atoiOr0(t.Get("review_rounds")))...)
	if len(rounds) == 0 || len(cantRecord) > 0 {
		return 0, cantRecord, nil
	}
	records, err := t.readRecords()
	if err != nil {
		return 0, nil, err
	}
	var added []Record
	for _, o := range rounds {
		if slices.ContainsFunc(records, func(r Record) bool { return r.Round() != nil && r.Round().Number == o.Number }) {
			continue
		}
		r := newRecord("crew migrate", records)
		r.At, r.Payload = o.at, &o.Round
		records, added = append(records, r), append(added, r)
	}
	if len(added) == 0 {
		return 0, nil, nil
	}
	return len(added), nil, t.AddRecords(added...)
}

// An oldRound is a review round as the task file holds it, and when crew wrote
// it, to the minute, from its heading.
type oldRound struct {
	Round
	at time.Time
}

var (
	oldRoundHeading = regexp.MustCompile(`^### Round ([0-9]+) — ([0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}) \(PR #([0-9]+)\)$`)
	oldReviewItem   = regexp.MustCompile(`^review ([0-9]+) \((.+)\)$`)
	oldConvoItem    = regexp.MustCompile(`^comment ([0-9]+) — \[link\]\((.*)\)$`)
	oldInlineItem   = regexp.MustCompile("^`(.+):([0-9]+|\\?)` — comment ([0-9]+)(?: \\(in thread ([0-9]+)\\))? — \\[link\\]\\((.*)\\)$")
	// The author crew feedback --all-authors named after each comment, until
	// that flag went on 2026-10-15.
	oldAuthor = regexp.MustCompile(` — @[^ ]+$`)
)

// oldRounds reads a task's ## Review rounds, line by line, as crew's text
// readers did: a heading, then red CI, a conflict, the user's comments with
// their text quoted below them, and requests for another automated review. Any
// other line was typed in by hand, crew never wrote it, and the round's record
// leaves it out.
//
// unread names each heading it can't read, and each line those readers took
// for a comment (isComment) that it can't read: they read a heading they
// couldn't parse as a round with no time, and such a comment as one with no
// ID, where a record needs both.
func oldRounds(section string) (rounds []oldRound, unread []string) {
	var r *oldRound   // the round the line is in; nil under a heading crew can't read
	var cm *PRComment // the comment whose quote the line may continue
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "### Round ") {
			r, cm = nil, nil
			m := oldRoundHeading.FindStringSubmatch(l)
			if m == nil {
				unread = append(unread, fmt.Sprintf("can't read the heading %q: write it as '### Round N — YYYY-MM-DD HH:MM (PR #N)'", l))
				continue
			}
			at, err := time.ParseInLocation(logTime, m[2], time.Local)
			if err != nil {
				unread = append(unread, fmt.Sprintf("can't read the time in the heading %q: %v", l, err))
				continue
			}
			rounds = append(rounds, oldRound{Round{Number: atoiOr0(m[1]), PR: m[3]}, at})
			r = &rounds[len(rounds)-1]
			continue
		}
		if r == nil {
			continue
		}
		if quote, ok := strings.CutPrefix(l, "  >"); ok && cm != nil {
			if cm.Text != "" {
				cm.Text += "\n"
			}
			cm.Text += strings.TrimPrefix(quote, " ")
			continue
		}
		cm = nil
		item, ok := checklistItem(l)
		switch {
		case !ok:
		case isComment(item):
			c, err := oldComment(item)
			if err != nil {
				unread = append(unread, fmt.Sprintf("round %d: %v", r.Number, err))
				continue
			}
			r.Comments = append(r.Comments, c)
			cm = &r.Comments[len(r.Comments)-1]
		case strings.HasPrefix(item, ciFailedOn):
			if !r.RedCI.IsZero() {
				unread = append(unread, fmt.Sprintf("round %d reports red CI twice", r.Number))
			}
			head, _ := ciHead(item, ciFailedOn)
			r.RedCI = RedCI{Head: head}
			if _, checks, _ := strings.Cut(strings.TrimSuffix(item, ciNotTheBranch), ": "); checks != "" {
				r.RedCI.Checks = strings.Split(checks, ", ")
			}
		case strings.HasPrefix(item, conflictsWith):
			if !r.Conflict.IsZero() {
				unread = append(unread, fmt.Sprintf("round %d reports a conflict twice", r.Number))
			}
			base, at, _ := strings.Cut(strings.TrimPrefix(item, conflictsWith), " at ")
			r.Conflict = BaseConflict{Base: base, At: at}
		case strings.HasPrefix(item, "Automated review requested ("):
			source := strings.TrimSuffix(strings.TrimPrefix(item, "Automated review requested ("), ")")
			r.ReviewRequests = append(r.ReviewRequests, source)
		}
	}
	return rounds, unread
}

// isComment: the checklist item in a review round is one of the user's
// comments: "review 7 (changes_requested)", "comment 10 — …" or
// "`a.go:3` — comment 9 — …".
func isComment(item string) bool {
	return strings.HasPrefix(item, "review ") || strings.HasPrefix(item, "comment ") || strings.Contains(item, " — comment ")
}

// unrecordable says why each round that a record can't stand for can't: one
// whose record would be invalid (red CI with no checks, say), a number another
// round has too, and a number past review_rounds (written), which the next
// command that writes rounds would write again (finishRounds).
func unrecordable(rounds []oldRound, written int) (why []string) {
	for i, r := range rounds {
		switch err := r.check(); {
		case err != nil:
			why = append(why, fmt.Sprintf("round %d: %v", r.Number, err))
		case r.Number > written:
			why = append(why, fmt.Sprintf("round %d is past review_rounds (%d)", r.Number, written))
		case slices.ContainsFunc(rounds[:i], func(o oldRound) bool { return o.Number == r.Number }):
			why = append(why, fmt.Sprintf("round %d comes twice", r.Number))
		}
	}
	return why
}

// oldComment reads the user's comment from its item in a round: "review 7
// (changes_requested)", "`a.go:3` — comment 9 (in thread 8) — [link](u9)" or
// "comment 10 — [link](u10)", each perhaps followed by its author, which the
// record leaves out: crew read every comment in a round as the user's.
func oldComment(item string) (PRComment, error) {
	named := oldAuthor.ReplaceAllString(item, "")
	if m := oldReviewItem.FindStringSubmatch(named); m != nil {
		return PRComment{Kind: reviewSummary, ID: m[1], State: m[2]}, nil
	}
	if m := oldConvoItem.FindStringSubmatch(named); m != nil {
		return PRComment{Kind: convoComment, ID: m[1], URL: m[2]}, nil
	}
	if m := oldInlineItem.FindStringSubmatch(named); m != nil {
		return PRComment{Kind: inlineComment, ID: m[3], Path: m[1], Line: atoiOr0(m[2]), Thread: m[4], URL: m[5]}, nil
	}
	return PRComment{}, fmt.Errorf("can't read the comment %q", item)
}
