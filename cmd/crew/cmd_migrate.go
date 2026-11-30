package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// crew migrate brings each project's ledger to the format this crew reads
// (ledgerFormat), once, after an upgrade that changes it. Until then crew
// refuses to decide from the project's records.
//
// Format 1 moves still-to-learn items from checkboxes in the task file into
// records: each item becomes a to_learn record and, once ticked, a learned
// record with its answer. The section keeps any line that wasn't part of an
// item, under the template's comment.
//
// Format 2 moves memory suggestions from checkboxes in memory-suggestions.md
// into records: each becomes a suggested record and, once ticked, a kept or
// declined record. The file keeps any line that wasn't a suggestion, under the
// head crew remember writes.
//
// Format 3 records each spike's conclusion, as crew read it from the spike's
// report before, in a concluded record. It leaves the report as it is.
//
// Format 4 records each review round a task file holds, as crew read it
// before, in a round record. It leaves the task file as it is.
func cmdMigrate(c *Crew, args []string) error {
	if len(args) != 0 {
		return usage("crew migrate")
	}
	if err := c.lock(); err != nil {
		return err
	}
	// Committed however the run ends, so what it moved before a project stopped
	// it, or before an earlier run was cut short, isn't left out of the ledger.
	// crew upgrade, which runs it, needs a clean home to run again. Each write
	// leaves its file whole, so a second run carries on from where this one
	// stopped.
	defer c.commit("migrate the ledger to format " + fmt.Sprint(ledgerFormat))
	template, err := Task{Doc{c.path("templates", "task.md")}}.read()
	if err != nil {
		return err
	}
	comment := sectionLines(template, learnHeading)
	migrated := 0
	for _, p := range c.projects("") {
		pdir := c.path("projects", p)
		have, err := projectLedgerFormat(pdir)
		if err != nil {
			return fail("%v", err)
		}
		if have > ledgerFormat {
			return fail("%v", checkLedgerFormat(pdir))
		}
		if have == ledgerFormat {
			continue
		}
		if have < 1 {
			items := 0
			for _, t := range c.tasks(p) {
				n, err := migrateStillToLearn(t, comment)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				items += n
			}
			fmt.Printf("%s: moved %d item(s) still to learn into records\n", p, items)
		}
		if have < 2 {
			n, err := migrateMemorySuggestions(c.suggestionsDoc(p), p)
			if err != nil {
				return fail("%s: %v", p, err)
			}
			fmt.Printf("%s: moved %d memory suggestion(s) into records\n", p, n)
		}
		if have < 3 {
			conclusions := 0
			for _, t := range c.tasks(p) {
				moved, err := migrateSpikeConclusion(t)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				if moved {
					conclusions++
				}
			}
			fmt.Printf("%s: recorded %d spike conclusion(s) from their reports\n", p, conclusions)
		}
		if have < 4 {
			rounds := 0
			for _, t := range c.tasks(p) {
				n, err := migrateRounds(t)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				rounds += n
			}
			fmt.Printf("%s: recorded %d review round(s) from their task files\n", p, rounds)
		}
		if err := writeLedgerFormat(pdir); err != nil {
			return err
		}
		migrated++
	}
	if migrated == 0 {
		fmt.Println("Every project's ledger is already migrated.")
	}
	return nil
}

// migrateStillToLearn moves the checkboxes under the task's Still to learn into
// records, and gives the section the template's comment, keeping any line that
// wasn't part of an item. It says how many items it moved.
//
// It writes the task's records in one go, and only then changes its file. A run
// stopped in between leaves both, so a task that has records crew migrate wrote
// has had its items moved already, and a second run only changes its file.
func migrateStillToLearn(t Task, comment []string) (int, error) {
	ls, err := t.read()
	if err != nil || !slices.Contains(ls, learnHeading) {
		return 0, err
	}
	items, rest := checkboxes(sectionLines(ls, learnHeading))
	var records []Record
	if len(items) > 0 {
		if records, err = t.readRecords(); err != nil {
			return 0, err
		}
	}
	if slices.ContainsFunc(records, func(r Record) bool { return r.By == "crew migrate" }) {
		items = nil
	}
	var moved []Record
	for _, i := range items {
		r := newRecord("crew migrate", records)
		r.ToLearn = &ToLearn{Text: i.text}
		records, moved = append(records, r), append(moved, r)
		if !i.ticked {
			continue
		}
		a := newRecord("crew migrate", records)
		a.Learned = &Learned{Item: r.ID, Answer: i.answer}
		records, moved = append(records, a), append(moved, a)
	}
	if len(moved) > 0 {
		if err := t.AddRecords(moved...); err != nil {
			return 0, err
		}
	}
	body := trimBlankEnd(comment)
	if len(rest) > 0 {
		body = slices.Concat(body, []string{""}, rest)
	}
	return len(items), t.ReplaceSection(learnHeading, strings.Join(body, "\n"))
}

// A checkbox is a still-to-learn item as a task file kept it before records.
type checkbox struct {
	text, answer string
	ticked       bool
}

// noAnswer settles a ticked item that had no answer written down.
const noAnswer = "Ticked in the task file, with no answer written."

// checkboxes splits a Still to learn section, as task files kept it before
// records, into its items and the lines that weren't part of one, without
// their comments. An item is a "- [ ]" or "- [x]" line. A ticked item's answer
// is the lines indented under it or, with none, what follows its first "? ":
// the lead wrote some answers on the item's own line, "Does it page? Yes: …".
// An open item has no answer, so any lines under it are kept.
func checkboxes(section []string) (items []checkbox, rest []string) {
	plain := uncommented(section)
	for i := 0; i < len(plain); i++ {
		line := strings.TrimRight(plain[i], " \t")
		text, ok := checklistItem(line)
		if !ok || strings.TrimSpace(text) == "" {
			if strings.TrimSpace(line) != "" {
				rest = append(rest, line)
			}
			continue
		}
		item := checkbox{text: strings.TrimSpace(text), ticked: !strings.HasPrefix(line, "- [ ]")}
		if !item.ticked {
			items = append(items, item)
			continue
		}
		var under []string
		for i+1 < len(plain) && (strings.TrimSpace(plain[i+1]) == "" || strings.HasPrefix(plain[i+1], " ") || strings.HasPrefix(plain[i+1], "\t")) {
			i++
			under = append(under, strings.TrimRight(plain[i], " \t"))
		}
		item.answer = answerFrom(trimBlankEnd(under))
		if item.answer == "" {
			question, answer, ok := strings.Cut(item.text, "? ")
			if ok {
				item.text, item.answer = question+"?", strings.TrimSpace(answer)
			} else {
				item.answer = noAnswer
			}
		}
		items = append(items, item)
	}
	return items, rest
}

// answerFrom is the answer the lines under a ticked item give: the lines
// without the indent they share, and a lone list item without its "- ".
func answerFrom(under []string) string {
	indent := -1
	for _, l := range under {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if n := len(l) - len(strings.TrimLeft(l, " \t")); indent < 0 || n < indent {
			indent = n
		}
	}
	var out []string
	for _, l := range under {
		if len(l) >= indent && indent >= 0 {
			l = l[indent:]
		}
		out = append(out, l)
	}
	if len(out) == 1 {
		return strings.TrimPrefix(out[0], "- ")
	}
	return strings.Join(out, "\n")
}

// migrateMemorySuggestions moves the suggestions in a project's
// memory-suggestions.md into records, and gives the file the head crew remember
// writes, keeping any line that wasn't a suggestion. It says how many it moved.
//
// Like migrateStillToLearn, it writes the records in one go before it changes
// the file, so a run stopped in between is safe to run again: when crew migrate
// has written records already, it only rewrites the file.
func migrateMemorySuggestions(d Doc, project string) (int, error) {
	ls, err := d.read()
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// Every checkbox line is a suggestion, as crew counted them before records,
	// read as it stands: crew remember wrote its text as given, "<!--" and all.
	var found []oldSuggestion
	others := slices.Clone(ls) // the file with its suggestions blanked out
	for i, l := range ls {
		l = strings.TrimRight(l, " \t")
		if _, ok := checklistItem(l); !ok {
			continue
		}
		o, err := readOldSuggestion(l)
		if err != nil {
			return 0, fmt.Errorf("%s:%d: %v", suggestionsFile, i+1, err)
		}
		found, others[i] = append(found, o), ""
	}
	// The other lines are kept, except the heading and comments. A comment is
	// looked for without the suggestions, so one's "<!--" can't hide a line.
	var rest []string
	for i, l := range uncommented(others) {
		if t := strings.TrimSpace(l); t != "" && t != "# Memory suggestions: "+project {
			rest = append(rest, ls[i])
		}
	}
	records, err := d.readRecords()
	if err != nil {
		return 0, err
	}
	if slices.ContainsFunc(records, func(r Record) bool { return r.By == "crew migrate" }) {
		found = nil
	}
	var moved []Record
	for _, o := range found {
		r := newRecord("crew migrate", records)
		r.At, r.Suggested = o.made, &o.Suggested
		records, moved = append(records, r), append(moved, r)
		if !o.kept && o.declined == "" {
			continue
		}
		settled := newRecord("crew migrate", records)
		if o.kept {
			settled.Kept = &Kept{Suggestion: r.ID}
		} else {
			settled.Declined = &Declined{Suggestion: r.ID, Reason: o.declined}
		}
		records, moved = append(records, settled), append(moved, settled)
	}
	if len(moved) > 0 {
		if err := d.AddRecords(moved...); err != nil {
			return 0, err
		}
	}
	body := suggestionsHead(project)
	if len(rest) > 0 {
		body += "\n" + strings.Join(rest, "\n") + "\n"
	}
	return len(found), replaceFile(d.Path, []byte(body))
}

// An oldSuggestion is a suggestion as memory-suggestions.md kept it before
// records: "- [ ] **<fact>** <why>. (<source>, <date>)", as crew remember wrote
// it, which the lead ticked "- [x]" with " → kept" or " → declined: <reason>"
// after it.
type oldSuggestion struct {
	Suggested
	made     time.Time // the date on the line
	kept     bool
	declined string // the reason, for one declined
}

var oldSuggestionLine = regexp.MustCompile(`^- \[([ xX])\] \*\*(.+?)\*\* (.+?)\. \(([^(),]+), (\d{4}-\d{2}-\d{2})\)(?: → (?:(kept)|declined: (.+)))?$`)

// readOldSuggestion reads a suggestion's line from before records.
func readOldSuggestion(line string) (oldSuggestion, error) {
	m := oldSuggestionLine.FindStringSubmatch(line)
	if m == nil {
		return oldSuggestion{}, fmt.Errorf("not a suggestion crew can read: %s", line)
	}
	o := oldSuggestion{Suggested: Suggested{Fact: m[2], Why: m[3], Source: m[4]}, kept: m[6] != "", declined: m[7]}
	if ticked := m[1] != " "; ticked != (o.kept || o.declined != "") {
		return o, fmt.Errorf("a ticked suggestion, and only a ticked one, ends \"→ kept\" or \"→ declined: <reason>\": %s", line)
	}
	var err error
	if o.made, err = time.ParseInLocation("2006-01-02", m[5], time.Local); err != nil {
		return o, fmt.Errorf("%v: %s", err, line)
	}
	return o, nil
}

// migrateSpikeConclusion records a spike's conclusion as crew read it before
// records (reportConclusion), and says whether it did. It leaves a spike that
// has a conclusion recorded already, by a run cut short or by crew conclude, and
// never changes the task file.
func migrateSpikeConclusion(t Task) (bool, error) {
	if t.Kind() != KindSpike {
		return false, nil
	}
	conclusion := reportConclusion(t)
	if conclusion == "" {
		return false, nil
	}
	records, err := t.readRecords()
	if err != nil {
		return false, err
	}
	if _, ok := lastConclusion(records); ok {
		return false, nil
	}
	r := newRecord("crew migrate", records)
	r.Concluded = &Concluded{Conclusion: conclusion}
	return true, t.AddRecords(r)
}

// reportConclusion is a spike's conclusion as crew read it before records: the
// first line of its ## Report, after "Answer:", or nothing when the report
// doesn't start with one.
func reportConclusion(t Task) string {
	first, _, _ := strings.Cut(t.Section("## Report"), "\n")
	conclusion, ok := strings.CutPrefix(first, "Answer:")
	if !ok {
		return ""
	}
	return strings.TrimSpace(conclusion)
}

// migrateRounds records each review round the task file holds, as crew read
// them before records, and says how many. It writes them in one go and never
// changes the task file, so a task that holds a round record has had its
// rounds recorded already, by a run cut short, and is left alone. That rule
// is its own: a task may hold records from crew migrate's other steps.
func migrateRounds(t Task) (int, error) {
	rounds, err := oldRounds(t)
	if err != nil || len(rounds) == 0 {
		return 0, err
	}
	records, err := t.readRecords()
	if err != nil {
		return 0, err
	}
	if slices.ContainsFunc(records, func(r Record) bool { return r.Round != nil }) {
		return 0, nil
	}
	var moved []Record
	for _, o := range rounds {
		r := newRecord("crew migrate", records)
		r.At, r.Round = o.at, &o.Round
		records, moved = append(records, r), append(moved, r)
	}
	return len(moved), t.AddRecords(moved...)
}

// An oldRound is a review round as a task file kept it before records, and
// when crew wrote it, from its heading.
type oldRound struct {
	Round
	at time.Time
}

var (
	oldRoundHeading = regexp.MustCompile(`^### Round ([0-9]+) — ([0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}) \(PR #([0-9]+)\)$`)
	oldInlineItem   = regexp.MustCompile("^`(.+):([0-9]+|\\?)` — comment ([0-9]+)(?: \\(in thread ([0-9]+)\\))?(?: — \\[link\\]\\((.*)\\))?$")
	oldConvoItem    = regexp.MustCompile(`^comment ([0-9]+)(?: — \[link\]\((.*)\))?$`)
	oldReviewItem   = regexp.MustCompile(`^review ([0-9]+) \((.+)\)$`)
)

// oldRounds reads the task's review rounds as crew wrote them before records,
// line by line as its readers did (ReviewRounds, FeedbackRounds, CIFailures,
// ConflictReported): a heading, then red CI, a conflict, the user's comments
// with their text quoted below them, and requests for another automated
// review. Any other line was typed in by hand, and crew never wrote it. A
// round numbered past review_rounds would be written again by the next
// command that adds one (finishRounds), so it's an error.
func oldRounds(t Task) ([]oldRound, error) {
	var rounds []oldRound
	var cm *PRComment // the comment whose quote the line may continue
	for _, l := range strings.Split(t.Section("## Review rounds"), "\n") {
		quote, isQuote := strings.CutPrefix(l, "  >")
		item, isItem := checklistItem(l)
		if strings.HasPrefix(l, "### Round ") {
			m := oldRoundHeading.FindStringSubmatch(l)
			if m == nil {
				return nil, fmt.Errorf("can't read the review round heading %q", l)
			}
			at, err := time.ParseInLocation(logTime, m[2], time.Local)
			if err != nil {
				return nil, fmt.Errorf("%q: %v", l, err)
			}
			rounds = append(rounds, oldRound{Round{Number: atoiOr0(m[1]), PR: m[3]}, at})
			cm = nil
			continue
		}
		if len(rounds) == 0 {
			continue
		}
		r := &rounds[len(rounds)-1].Round
		switch {
		case isQuote && cm != nil:
			if cm.Text != "" {
				cm.Text += "\n"
			}
			cm.Text += strings.TrimPrefix(quote, " ")
			continue
		case isItem && isComment(item):
			c, err := oldComment(item)
			if err != nil {
				return nil, fmt.Errorf("round %d: %v", r.Number, err)
			}
			r.Comments = append(r.Comments, c)
			cm = &r.Comments[len(r.Comments)-1]
			continue
		case isItem && strings.HasPrefix(item, ciFailedOn):
			head, _ := ciLineHead(l, ciFailedOn)
			_, checks, _ := strings.Cut(strings.TrimSuffix(item, ciNotTheBranch), ": ")
			if r.RedCI != nil {
				return nil, fmt.Errorf("round %d reports red CI twice", r.Number)
			}
			r.RedCI = &RedCI{Head: head, Checks: strings.Split(checks, ", ")}
		case isItem && strings.HasPrefix(item, conflictsWith):
			base, at, _ := strings.Cut(strings.TrimPrefix(item, conflictsWith), " at ")
			if r.Conflict != nil {
				return nil, fmt.Errorf("round %d reports a conflict twice", r.Number)
			}
			r.Conflict = &BaseConflict{Base: base, At: at}
		case isItem && strings.HasPrefix(item, "Automated review requested ("):
			source := strings.TrimSuffix(strings.TrimPrefix(item, "Automated review requested ("), ")")
			r.ReviewRequests = append(r.ReviewRequests, source)
		}
		cm = nil
	}
	written := atoiOr0(t.Get("review_rounds"))
	for i, r := range rounds {
		if err := r.check(); err != nil {
			return nil, fmt.Errorf("round %d: %v", r.Number, err)
		}
		switch {
		case r.Number > written:
			return nil, fmt.Errorf("round %d is past review_rounds (%d)", r.Number, written)
		case i > 0 && r.Number <= rounds[i-1].Number:
			return nil, fmt.Errorf("round %d comes after round %d", r.Number, rounds[i-1].Number)
		}
	}
	return rounds, nil
}

// oldComment reads the user's comment from its item in a round: "review 7
// (changes_requested)", "`a.go:3` — comment 9 (in thread 8) — [link](u9)" or
// "comment 10 — [link](u10)".
func oldComment(item string) (PRComment, error) {
	if m := oldReviewItem.FindStringSubmatch(item); m != nil {
		return PRComment{Kind: reviewSummary, ID: m[1], State: m[2]}, nil
	}
	if m := oldConvoItem.FindStringSubmatch(item); m != nil {
		return PRComment{Kind: convoComment, ID: m[1], URL: m[2]}, nil
	}
	if m := oldInlineItem.FindStringSubmatch(item); m != nil {
		return PRComment{Kind: inlineComment, ID: m[3], Path: m[1], Line: atoiOr0(m[2]), Thread: m[4], URL: m[5]}, nil
	}
	return PRComment{}, fmt.Errorf("can't read the comment %q", item)
}
